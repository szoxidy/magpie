// Run with Node's test runner and Playwright on the module path; see README.md.
// (jasonidae on X) A skill the project keeps in its own folder stays under
// "Project's own" and is the project's: Use everywhere on that one skill is
// the only way it goes to the agents user-wide. A skill the library has by
// that name, or one in a folder no agent here reads, has no button. In every
// language and at a narrow width the button stays on its row. (Take over
// beside it: project-own-skill-takeover.test.cjs.)
// No backend: the API is faked here.
const assert = require("node:assert/strict");
const fs = require("node:fs/promises");
const path = require("node:path");
const { test } = require("node:test");
const { chromium, webkit } = require("playwright");
const { press } = require("./reader.cjs");
const { checkActions } = require("./project-skill-row.cjs");

const assets = path.resolve(__dirname, "../assets");
const HOME = "/Users/emo";
const DIR = HOME + "/code/app";
const agent = (id, name, more = {}) => ({ id, name, icon: "", skills: `${HOME}/.${id}/skills`, mcp: `${HOME}/.${id}/mcp.json`, ...more });
const skill = (name, agents) => ({ name, description: "", agents, files: ["SKILL.md"] });
const lib = (raised) => ({
  dir: `${HOME}/.magpie/library`, backups: `${HOME}/.magpie/backups`, home: HOME,
  agents: [
    agent("claude", "Claude Code", { projectSkills: ".claude/skills" }),
    agent("pi", "Pi", { projectSkills: ".agents/skills" }),
  ],
  instructions: { agents: [] }, servers: [], subagents: [], foundServers: [], foundSkills: [], hooks: [], hookAgents: [], plugins: [],
  skills: [skill("pdf", []), ...(raised ? [skill("mine", ["claude"])] : [])],
  projects: [{
    dir: DIR, name: "app", copy: false, skills: {}, placed: [], servers: {}, subagents: {}, plugins: {}, hooks: {}, wrote: {},
    own: { skills: [
      { name: "mine", path: ".claude/skills/mine", description: "Mine", ...(raised ? { library: "other" } : {}) },
      { name: "pdf", path: ".agents/skills/pdf", library: "other" },
      { name: "loose", path: ".omp/skills/loose" },
    ] },
  }],
});

function server(lang, posts) {
  let raised = false;
  return async (route) => {
    const req = route.request(), url = new URL(req.url());
    if (url.pathname === "/boot.js") return route.fulfill({ contentType: "text/javascript", body: `window.bootPrefs = {lang:"${lang}",theme:"light",web:true};` });
    if (url.pathname === "/wails/runtime.js") return route.fulfill({ contentType: "text/javascript", body: "export const Window = {};" });
    if (url.pathname === "/api/state") return route.fulfill({ json: { agents: [], profiles: [], settings: { lang, theme: "light" } } });
    if (url.pathname === "/api/library") return route.fulfill({ json: lib(raised) });
    if (url.pathname.startsWith("/api/library/") && req.method() === "POST") {
      posts.push({ path: url.pathname, body: req.postDataJSON() });
      if (url.pathname === "/api/library/projects/skill-everywhere") raised = true;
      return route.fulfill({ json: { ...lib(raised), result: { changed: [], problems: [] } } });
    }
    if (url.pathname === "/api/library/native") return route.fulfill({ json: [] });
    if (url.pathname === "/api/plugins") return route.fulfill({ json: { plugins: [] } });
    if (url.pathname === "/api/usage/quotas") return route.fulfill({ json: [] });
    if (url.pathname === "/api/groups") return route.fulfill({ json: { groups: [] } });
    if (url.pathname === "/api/providers") return route.fulfill({ json: { providers: [], gateway: { running: true } } });
    if (url.pathname.startsWith("/api/")) return route.fulfill({ json: {} });
    const file = path.join(assets, url.pathname === "/" ? "index.html" : url.pathname);
    const contentType = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css", ".svg": "image/svg+xml", ".png": "image/png" }[path.extname(file)];
    await route.fulfill({ body: await fs.readFile(file), contentType });
  };
}

const words = {
  en: "Use everywhere", zh: "在所有项目中使用", "zh-TW": "在所有專案中使用",
  ja: "すべてのプロジェクトで使う", de: "Überall verwenden", ko: "전체에서 사용",
};

for (const engine of (process.env.BROWSER ? [process.env.BROWSER] : ["chromium", "webkit"])) {
  test(engine + ": a project's own skill goes everywhere only by its button", async (t) => {
    const browser = await (engine === "webkit" ? webkit.launch() : chromium.launch({ channel: "chromium" }));
    const errors = [];
    t.after(async () => {
      if (errors.length) console.log(errors);
      await browser.close();
    });
    for (const lang of Object.keys(words)) {
      for (const width of [860, 420]) {
        await t.test(`${lang} at ${width}px`, async (t) => {
          const posts = [];
          const ctx = await browser.newContext({ viewport: { width, height: 760 } });
          t.after(() => ctx.close());
          await ctx.addInitScript(() => { try { localStorage.setItem("magpie.libTab", "skills"); localStorage.setItem("magpie.skillPart", "library"); } catch {} });
          const page = await ctx.newPage();
          page.setDefaultTimeout(5000);
          page.setDefaultNavigationTimeout(60000);
          page.on("pageerror", (e) => errors.push(e.message));
          await page.route("**/*", server(lang, posts));
          await page.goto("http://magpie.test/");
          await page.locator('button[data-view="library"]').click();
          const card = page.locator("#view-library .lib-project");
          await card.waitFor();
          await press(page, card.locator(".lib-projhead"));
          const rows = card.locator(".lib-projownrow");
          await rows.first().waitFor();
          assert.equal(await rows.count(), 3);
          assert.deepEqual(posts, [], "opening the card raises nothing");
          const mine = card.locator('.lib-projownrow[data-path=".claude/skills/mine"]');
          const go = mine.locator("button", { hasText: words[lang] });
          assert.equal(await go.count(), 1);
          assert.equal((await go.textContent()).trim(), words[lang]);
          assert.equal(await card.locator(".lib-projownrow button").count(), 2, "mine's Take over and Use everywhere; pdf (the library has another) and loose (no agent reads it) have none");
          await checkActions(page, mine, go);
          await press(page, go);
          await page.waitForFunction(() => !document.querySelector('.lib-projownrow[data-path=".claude/skills/mine"] button'));
          assert.deepEqual(posts, [{ path: "/api/library/projects/skill-everywhere", body: { dir: DIR, path: ".claude/skills/mine" } }]);
          assert.equal(await rows.count(), 3, "the project keeps it as its own");
        });
      }
    }
    assert.deepEqual(errors, []);
  });
}
