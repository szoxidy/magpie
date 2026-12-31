// Run with Node's test runner and Playwright on the module path; see README.md.
// #11441. A key redraws the page, a quiet read does too. Keep the reader's
// place, never a stale index in a list that may have changed order.
const assert = require("node:assert/strict");
const { test } = require("node:test");
const pw = require("playwright");
const { server } = require("./app-pages.cjs");
const { reach, settled } = require("./reader.cjs");

async function open(t, browser, lang, view) {
  const page = await browser.newPage({ viewport: { width: 1200, height: 900 }, reducedMotion: "reduce" });
  page.setDefaultTimeout(5000);
  page.setDefaultNavigationTimeout(60000);
  const errors = [];
  page.on("pageerror", (e) => errors.push(e.message));
  t.after(async () => { await page.close(); assert.deepEqual(errors, []); });
  const serve = server(lang), settings = { lang, theme: "light", tray: "panel", currency: "usd" };
  const providers = ["zai", "relay"].map((id) => ({ id, name: id, icon: "generic", models: [], agents: [], key: { set: true } }));
  await page.route("**/*", (route) => {
    const req = route.request(), path = new URL(req.url()).pathname;
    if (path === "/api/settings") {
      if (req.method() === "POST") Object.assign(settings, req.postDataJSON());
      return route.fulfill({ json: settings });
    }
    if (path === "/api/settings/guide") return route.fulfill({ json: { ...settings, guideHidden: true } });
    if (path === "/api/settings/codex-credits") {
      const { user, first, last, on } = req.postDataJSON();
      settings.codexCreditsFirst = first ? [user] : [];
      settings.codexCreditsLast = last ? [user] : [];
      settings.codexNoCredits = on ? [] : [user];
      return route.fulfill({ json: settings });
    }
    if (path === "/api/settings/codex-auto-reset") {
      const { user, when } = req.postDataJSON();
      settings.codexAutoReset = [user];
      settings.codexAutoResetOnly = { [user]: when };
      return route.fulfill({ json: settings });
    }
    if (path === "/api/settings/quota-left") {
      settings.quotaLeft = req.postDataJSON().on;
      return route.fulfill({ json: settings });
    }
    if (path === "/api/providers" && view === "providers") return route.fulfill({ json: {
      providers, presets: [], excluded: [], plugins: [], gateway: { running: true, window: true },
    } });
    if (path === "/api/sessions/manage") return route.fulfill({ json: {
      agents: [{ agent: "claude", name: "Claude Code", count: 0 }], agent: "claude", sessions: [], trash: [],
    } });
    return serve(route);
  });
  await page.goto("http://magpie.test/?view=" + view);
  await page.locator("#view-" + view).waitFor();
  return page;
}

async function key(page, selector, key = "Space") {
  const button = page.locator(selector);
  await reach(page, button);
  await page.keyboard.press("Shift");
  await button.focus();
  await page.keyboard.press(key);
}
async function kept(page, selector) {
  await page.waitForFunction((s) => document.activeElement.matches(s), selector);
  assert.ok(await page.evaluate(() => document.activeElement.matches(":focus-visible")), selector + " shows a keyboard ring");
}

for (const engine of process.env.BROWSER ? [process.env.BROWSER] : ["chromium", "webkit"]) {
  test(engine + ": a page redraw keeps the keyboard on its control", async (t) => {
    const browser = await pw[engine].launch();
    t.after(() => browser.close());
    for (const lang of ["en", "zh"]) {
      await t.test(lang + " Settings choices, swatches and focus during a folder read", async (t) => {
        const page = await open(t, browser, lang, "settings");
        await page.locator("#view-settings:not(.set-wait) #themeSegs .opt").first().waitFor();
        const dark = '#themeSegs [data-seg="dark"]';
        await key(page, dark);
        await page.evaluate(() => prefsQueue);
        await kept(page, dark + ".on");
        const accent = await page.locator("#accentPick [data-accent]:not(.on)").first().getAttribute("data-accent");
        const swatch = `#accentPick [data-accent="${accent}"]`;
        await key(page, swatch, "Enter");
        await page.evaluate(() => prefsQueue);
        await kept(page, swatch + ".on");

        // Hold the native folder picker open, then cancel it.
        let finish;
        const picker = new Promise((resolve) => { finish = resolve; });
        await page.route("**/api/appearance/folder", async (route) => {
          await picker;
          await route.fulfill({ json: { folder: {} } });
        });
        try {
          await key(page, "#wallFolderPick");
          await kept(page, "#wallpaperRow");
        } finally { finish(); }
        await kept(page, "#wallFolderPick:enabled");
        await page.locator('#themeSegs [data-seg="light"]').click();
        await page.evaluate(() => prefsQueue);
        assert.equal(await page.locator("#themeSegs :focus-visible").count(), 0, "a pointer starts no keyboard hold");
      });

      await t.test(lang + " Usage choices, accounts, refresh and a menu scrolled away", async (t) => {
        const page = await open(t, browser, lang, "usage");
        const card = '#subscriptionUsage [data-provider="codex"]';
        await page.locator(card + " .quota-more").waitFor();
        for (const target of ['#period [data-seg="today"]', '#usageVia [data-seg="through"]', '#quotaMode [data-seg="left"]']) {
          await key(page, target);
          await page.locator("#view-usage:not(.loading)").waitFor();
          await kept(page, target + ".on");
        }
        const more = card + " .quota-more";
        if (await page.locator(more).getAttribute("aria-expanded") === "false") {
          await key(page, more);
          await kept(page, more + '[aria-expanded="true"]');
        }
        const second = card + ' .subscription-acct:has([data-card="codex|c2@example.com"])';
        for (const action of ['.auto-reset[data-case="expiring"]', ".credits-first", ".credits-last"]) {
          const target = second + " " + action;
          await key(page, target);
          await kept(page, target + '[aria-checked="true"]:enabled');
        }
        await key(page, second + " .use-credits");
        await kept(page, second + ' .use-credits[aria-checked="false"]:enabled');
        const figure = second + " .quota:nth-child(2) .quota-n";
        await key(page, figure);
        await kept(page, figure);
        const top = await page.locator("#view-usage").evaluate((v) => v.scrollTop);
        // Change the account order under the keyboard as a quiet read can.
        await page.evaluate(() => { quotas = [...quotas].reverse(); renderQuotas(); });
        await settled(page);
        await kept(page, figure);
        assert.equal(await page.locator("#view-usage").evaluate((v) => v.scrollTop), top);
        await key(page, "#usageReload");
        await page.evaluate(() => usageFlight);
        await kept(page, "#usageReload:not(.busy)");
        for (const choice of ["table", "cards"]) {
          const target = `#quotaView [data-seg="${choice}"]`;
          await key(page, target);
          await kept(page, target + ".on");
        }
        await key(page, "#usageEvery");
        await page.locator(".proto-menu").waitFor();
        await page.mouse.move(340, 300);
        await page.mouse.wheel(0, 220);
        await page.locator(".proto-menu").waitFor({ state: "detached" });
        await kept(page, "#usageEvery");
      });
    }
    await t.test("a late save respects the reader's new place", async (t) => {
      const page = await open(t, browser, "en", "settings");
      await page.locator("#view-settings:not(.set-wait) #accentPick [data-accent]").first().waitFor();
      let finish;
      const write = new Promise((resolve) => { finish = resolve; });
      await page.route("**/api/settings", async (route) => {
        if (route.request().method() === "POST") await write;
        await route.fallback();
      });
      try {
        await key(page, '#themeSegs [data-seg="dark"]');
        await page.locator('button[data-view="usage"]').focus();
      } finally { finish(); }
      await page.evaluate(() => prefsQueue);
      await kept(page, 'button[data-view="usage"]');
    });
    for (const [view, button, after] of [["agents", ".guide-x", "#agents"], ["sessions", ".sm-trash-btn", '.sm-trash-btn[aria-pressed="true"]'], ["providers", "#pvSelect", ".pv-done"]]) {
      await t.test(view + " keeps a place after the press", async (t) => {
        const page = await open(t, browser, "en", view);
        await key(page, button);
        await kept(page, after);
        if (view === "providers") {
          await key(page, after);
          await kept(page, button);
        }
      });
    }
  });
}
