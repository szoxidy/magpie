// Run with Node's test runner and Playwright on the module path; see README.md.
// A provider's balance, as the Usage page reads it, is a quiet figure on its
// row in Providers too (lyj1115 on X: magpie found the relay's balance, and
// the row showed only the API key). Pay-as-you-go accounts follow the same
// rule as keys; a subscription's credits aren't a pay-as-you-go balance.
const assert = require("node:assert/strict");
const fs = require("node:fs/promises");
const path = require("node:path");
const { test } = require("node:test");
const { chromium, webkit } = require("playwright");

const assets = path.resolve(process.env.MAGPIE_ASSETS || path.join(__dirname, "../assets"));
const base = {
  icon: "generic", chat: "", responses: "", anthropic: "", catalog: "",
  models: [{ id: "model-a", name: "Model A", on: true }], agents: [], fallback: [], headers: {},
  key: { set: true, masked: "sk-…one" }, keyList: [{ id: "a", masked: "sk-…one", active: true, on: true }],
  balanceURL: "", balancePath: "", balanceToken: { takes: false, set: false },
};
const relay = { ...base, id: "relay", name: "Relay", host: "relay.example.com", chat: "https://relay.example.com/v1", balanceProbe: true, balanceFound: "https://relay.example.com/v1/usage", balanceFoundField: "$remaining" };
const many = { ...base, id: "many", name: "Many", host: "many.example.com", key: { set: true, masked: "sk-…aaa" },
  keyList: [{ id: "a", name: "work", masked: "sk-…aaa", active: true, on: true }, { id: "b", masked: "sk-…bbb", on: true }] };
const broke = { ...base, id: "broke", name: "Broke", host: "broke.example.com" };
const none = { ...base, id: "none", name: "Nothing", host: "none.example.com" };
const acct = { ...base, id: "acct", name: "Acct", host: "acct.example.com", key: { set: false, masked: "" }, keyList: [], account: { user: "me@example.com", agentName: "Codex", plan: "Plus", logins: [] } };
function payg(id, name, ...users) {
  return { ...acct, id, name, host: "", billingKind: "payg", account: { agent: "plugin:" + id, agentName: name, user: users[0],
    logins: users.map((user, i) => ({ user, on: true, active: i === 0 })) } };
}
const xingchi = payg("xingchi", "Xingchi", "wallet");
const router = payg("agentrouter", "AgentRouter", "work", "spare", "reserve");
const brokenPayg = payg("payg-broke", "Payg broke", "broke@example.com");
const plan = { ...acct, id: "plan", billingKind: "plan" };
const quotas = [
  { provider: "relay", name: "Relay", icon: "generic", windows: [], balance: "$10472.14" },
  { provider: "many", name: "Many", icon: "generic", user: "work", windows: [], balance: "$12.50" },
  { provider: "many", name: "Many", icon: "generic", user: "sk-…bbb", windows: [], balance: "$7.50" },
  { provider: "broke", name: "Broke", icon: "generic", windows: [], error: "401 invalid key", balance: "$1.00" },
  { provider: "acct", name: "Acct", icon: "generic", windows: [], balance: "$3.00" },
  { provider: "plan", user: acct.account.user, windows: [], balance: "$3.00" },
  { provider: "xingchi", name: "Xingchi", user: "wallet", windows: [], balance: "$43.77" },
  { provider: "agentrouter", name: "AgentRouter", user: "spare", windows: [], balance: "$7.50" },
  { provider: "agentrouter", name: "AgentRouter", user: "work", windows: [], balance: "$12.50" },
  { provider: "payg-broke", name: "Payg broke", user: "broke@example.com", windows: [], error: "401 invalid account", balance: "$1.00" },
];

function server(lang, featuresOff, asked, cards = quotas) {
  const providers = { providers: [relay, many, broke, none, acct, plan, xingchi, router, brokenPayg], presets: [], excluded: [], gateway: { running: true, window: true } };
  return async (route) => {
    const url = new URL(route.request().url());
    const json = (data) => route.fulfill({ json: data });
    if (url.pathname === "/boot.js") return route.fulfill({ contentType: "text/javascript", body: `window.bootPrefs = ${JSON.stringify({ lang, theme: "light", web: true, featuresOff })};` });
    if (url.pathname === "/wails/runtime.js") return route.fulfill({ contentType: "text/javascript", body: "export const Window = {};" });
    if (url.pathname === "/api/state") return json({ agents: [], profiles: [], settings: { lang, theme: "light" } });
    if (url.pathname === "/api/providers") return json(providers);
    if (url.pathname === "/api/groups") return json({ groups: [] });
    if (url.pathname === "/api/usage/quotas") { asked.push(url.search); return json(cards); }
    if (url.pathname.startsWith("/api/usage/quotas/history")) return json([]);
    if (url.pathname.startsWith("/api/")) return json({});
    const file = path.join(assets, url.pathname === "/" ? "index.html" : url.pathname);
    const contentType = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css", ".svg": "image/svg+xml", ".png": "image/png" }[path.extname(file)];
    await route.fulfill({ body: await fs.readFile(file), contentType });
  };
}

for (const engine of (process.env.BROWSER ? [process.env.BROWSER] : ["chromium", "webkit"])) {
  test(engine + ": a provider's balance shows on its row in Providers", async (t) => {
    const browser = await (engine === "webkit" ? webkit.launch() : chromium.launch({ channel: "chromium" }));
    t.after(() => browser.close());
    for (const width of [900, 420]) {
      for (const lang of ["en", "zh", "zh-TW", "ja", "de"]) {
        await t.test(`${width}px ${lang}`, async (t) => {
          const context = await browser.newContext({ viewport: { width, height: 760 }, reducedMotion: "reduce" });
          t.after(() => context.close());
          const page = await context.newPage();
          page.setDefaultTimeout(5000);
          page.setDefaultNavigationTimeout(60000);
          const errors = [];
          page.on("pageerror", (e) => errors.push(e.message));
          const asked = [], cards = structuredClone(quotas);
          await page.route("**/*", server(lang, [], asked, cards));
          await page.goto("http://magpie.test/?view=providers");
          const row = (id) => page.locator(`#providers .row.provider[data-id="${id}"]`);
          const bal = (id) => row(id).locator(".who > .sub > .pv-bal");
          await bal("relay").waitFor();
          const tr = (k, v) => page.evaluate(([k, v]) => t(k, v), [k, v]);

          const balance = await tr("Balance"), signedIn = await tr("signed in as {user}", { user: "wallet" });
          const models = await tr("{n} model", { n: 1 });
          for (const [id, amount, who] of [["xingchi", "$43.77", signedIn], ["relay", "$10472.14", relay.host]]) {
            assert.deepEqual(await bal(id).allTextContents(), [" · " + amount], id);
            assert.equal(await bal(id).getAttribute("title"), balance + " " + amount);
            assert.equal(await row(id).locator(".who > .sub").textContent(), `${who} · ${models} · ${amount}`);
            const look = await bal(id).evaluate((b) => {
              const sub = b.parentElement, s = getComputedStyle(sub), c = getComputedStyle(b);
              return { color: s.color === c.color, size: s.fontSize === c.fontSize,
                oneLine: sub.scrollHeight <= parseFloat(s.lineHeight || "16") * 1.6 + 2 || sub.getClientRects().length === 1,
                fits: sub.scrollWidth <= sub.clientWidth + 1 && document.documentElement.scrollWidth <= innerWidth };
            });
            assert.deepEqual(look, { color: true, size: true, oneLine: true, fits: true }, id);
          }
          const sum = await page.evaluate(() => balanceAmount({ balance: "$12.50" }, 20)); // "$20,00" in German
          assert.match(sum, /^\$20[.,]00$/);
          for (const id of ["many", "agentrouter"]) assert.deepEqual(await bal(id).allTextContents(), [" · " + sum], id);
          for (const id of ["broke", "none", "acct", "plan", "payg-broke"]) assert.equal(await bal(id).count(), 0, id);
          await page.evaluate(() => renderProviders());
          await page.evaluate(() => loadQuotas());
          for (const id of ["relay", "xingchi", "agentrouter"]) assert.equal(await row(id).locator(".pv-bal").count(), 1, id);

          cards.find((q) => q.provider === "xingchi").error = "balance unavailable";
          const active = cards.find((q) => q.provider === "agentrouter" && q.user === "work");
          active.balance = "€4.00";
          await page.evaluate(() => loadQuotas());
          assert.equal(await bal("xingchi").count(), 0);
          assert.deepEqual(await bal("agentrouter").allTextContents(), [" · €4.00"]);
          active.user = "reserve"; // both currencies are still reported, but neither is the active account's
          await page.evaluate(() => loadQuotas());
          assert.equal(await bal("agentrouter").count(), 0);
          assert(asked.length >= 1 && asked.every((s) => !s.includes("asked")), "asked: " + asked.join(","));
          assert.deepEqual(errors, []);
        });
      }
    }
    await t.test("Usage turned off: no balance, nothing read", async () => {
      const context = await browser.newContext({ viewport: { width: 900, height: 760 } });
      const page = await context.newPage();
      const asked = [];
      await page.route("**/*", server("en", ["usage"], asked));
      await page.goto("http://magpie.test/?view=providers");
      await page.locator('#providers .row.provider[data-id="relay"]').waitFor();
      // show() asks for Usage's read before the list is drawn, so none was asked
      assert.equal(await page.evaluate(() => quotas === null && !quotasLoading), true);
      assert.equal(await page.locator("#providers .pv-bal").count(), 0);
      assert.deepEqual(asked, []);
      await context.close();
    });
  });
}
