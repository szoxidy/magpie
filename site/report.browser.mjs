// node site/report.browser.mjs with Playwright on NODE_PATH. Exercise the
// script the worker serves, including the case where Copy is refused.
import assert from "node:assert/strict";
import { createRequire } from "node:module";
import { api, page } from "./groups.js";
import { d1 } from "./d1stub.mjs";

const pw = createRequire(import.meta.url)("playwright");
const env = { SHARES_DB: d1() };
const group = { magpie: "routing-group", version: 2, group: { id: "coding", name: "Coding", members: ["a/b"] } };
const saved = await api(new Request("https://usemagpie.ai/api/groups", {
  method: "POST", headers: { "CF-Connecting-IP": "198.51.100.7" },
  body: JSON.stringify({ title: "Coding", public: true, group }),
}), env, { waitUntil() {} });
assert.equal(saved.status, 201);
const { url } = await saved.json();

for (const engine of process.env.BROWSER ? [process.env.BROWSER] : ["chromium", "webkit"]) {
  const browser = await pw[engine].launch();
  try {
    for (const [lang, copy, done] of [["en", "Copy", "Copied"], ["zh", "复制", "已复制"], ["ja", "コピー", "コピーしました"]]) {
      const p = await browser.newPage({ viewport: { width: 360, height: 640 }, colorScheme: lang === "en" ? "light" : "dark" });
      await p.route("**/*", async (route) => {
        if (route.request().url() !== url) return route.abort();
        const r = await page(new Request(url + "?lang=" + lang), env);
        return route.fulfill({ body: await r.text(), headers: Object.fromEntries(r.headers) });
      });
      await p.goto(url);
      const box = p.locator(".report-box"), field = box.locator("input");
      assert.equal(await field.isVisible(), false);
      await box.locator("summary").click();
      await field.waitFor();
      assert.equal(await field.inputValue(), "yetoneful@gmail.com");
      const link = new URL(await box.locator("a").getAttribute("href"));
      assert.equal(link.protocol, "mailto:");
      assert.ok(link.searchParams.get("body").startsWith(url + "\n"));
      await p.evaluate(() => Object.defineProperty(navigator, "clipboard", { value: {
        async writeText(text) {
          if (window.copied) throw new Error("clipboard refused");
          window.copied = text;
        },
      } }));
      await box.getByRole("button", { name: copy }).click();
      await box.getByRole("button", { name: done }).click();
      assert.equal(await p.evaluate(() => window.copied), "yetoneful@gmail.com");
      assert.equal(await field.evaluate((f) => f.value.slice(f.selectionStart, f.selectionEnd)), "yetoneful@gmail.com");
      await box.locator("summary").click();
      assert.equal(await field.isVisible(), false);
      await p.close();
    }
  } finally {
    await browser.close();
  }
}
