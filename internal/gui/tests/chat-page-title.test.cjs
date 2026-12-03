// Run with Node's test runner and Playwright on the module path; see README.md.
// Use the gateway's embedded release so the desktop and mobile titles come from the page itself.
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const zlib = require("node:zlib");
const { test } = require("node:test");
const { chromium, webkit } = require("playwright");

const dir = path.join(__dirname, "..", "..", "gateway", "chatpage");
const MAIN = "static/js/main.9820cd3a.js";
const BASE = "magpie chat";
const ORIGIN = "http://127.0.0.1:3999";

// Read the release the same way the history menu test does.
function unzip(buf) {
  let end = buf.length - 22;
  while (end >= 0 && buf.readUInt32LE(end) !== 0x06054b50) end--;
  assert(end >= 0, "the chat page's zip has no end record");
  const count = buf.readUInt16LE(end + 10);
  let at = buf.readUInt32LE(end + 16);
  const files = new Map();
  for (let i = 0; i < count; i++) {
    assert.equal(buf.readUInt32LE(at), 0x02014b50);
    const method = buf.readUInt16LE(at + 10), size = buf.readUInt32LE(at + 20);
    const nameLen = buf.readUInt16LE(at + 28), extraLen = buf.readUInt16LE(at + 30), commentLen = buf.readUInt16LE(at + 32);
    const local = buf.readUInt32LE(at + 42);
    const name = buf.toString("utf8", at + 46, at + 46 + nameLen);
    at += 46 + nameLen + extraLen + commentLen;
    if (name.endsWith("/")) continue;
    const start = local + 30 + buf.readUInt16LE(local + 26) + buf.readUInt16LE(local + 28);
    const data = buf.subarray(start, start + size);
    files.set(path.posix.normalize(name), method === 8 ? zlib.inflateRawSync(data) : Buffer.from(data));
  }
  return files;
}

// Match the gateway's edits and script order.
function pageFiles() {
  const zip = fs.readdirSync(dir).find((n) => /^chat-demo-v.*\.zip$/.test(n));
  const files = unzip(fs.readFileSync(path.join(dir, zip)));
  const main = files.get(MAIN).toString("utf8");
  const origin = 'let m="https://api.deepseek.com"';
  assert.equal(main.split(origin).length, 2, "the page's script names its API origin once");
  files.set(MAIN, Buffer.from(main.replace(origin, 'let m=location.origin+"/deepseek-chat"')
    .replace('appName:"API 使用 demo"', 'appName:"magpie chat"')
    .replace('appName:"API usage demo"', 'appName:"magpie chat"')));
  const index = files.get("index.html").toString("utf8");
  const tag = `<script defer src="${MAIN}`;
  assert(index.includes(tag));
  files.set("index.html", Buffer.from(index.replace("<title>API 使用 demo</title>", `<title>${BASE}</title>`)
    .replace(tag, `<script defer src="magpie.js"></script>${tag}`)));
  files.set("magpie.js", fs.readFileSync(path.join(dir, "magpie.js")));
  return files;
}

const TYPES = { ".html": "text/html; charset=utf-8", ".js": "text/javascript; charset=utf-8", ".css": "text/css; charset=utf-8",
  ".woff2": "font/woff2", ".woff": "font/woff", ".ttf": "font/ttf", ".svg": "image/svg+xml", ".png": "image/png" };
const files = pageFiles();

function reply(title) {
  const ev = (type, data) => `event: ${type}\ndata: ${JSON.stringify({ type, ...data })}\n\n`;
  return ev("message_start", { message: { id: "msg_1", type: "message", role: "assistant", model: "deep/deepseek-flash", content: [], stop_reason: null, usage: { input_tokens: 3, output_tokens: 0 } } }) +
    ev("content_block_start", { index: 0, content_block: { type: "text", text: "" } }) +
    ev("content_block_delta", { index: 0, delta: { type: "text_delta", text: "Hello there." } }) +
    ev("content_block_stop", { index: 0 }) +
    ev("message_delta", { delta: { stop_reason: "end_turn", stop_sequence: null, title }, usage: { output_tokens: 2 } }) +
    ev("message_stop", {});
}

async function serve(route) {
  const req = route.request(), url = new URL(req.url());
  if (url.origin !== ORIGIN) return route.abort();
  const rest = url.pathname.replace(/^\/deepseek-chat\//, "");
  if (rest === "models") {
    return route.fulfill({ json: { object: "list", data: [{ id: "deep/deepseek-flash", object: "model", display_name: "DeepSeek Flash" }], default: "deep/deepseek-flash" } });
  }
  if (rest === "anthropic/v1/messages" && req.method() === "POST") {
    const messages = req.postDataJSON().messages;
    const last = messages[messages.length - 1];
    const title = typeof last.content === "string" ? last.content : last.content[0].text;
    return route.fulfill({ contentType: "text/event-stream", body: reply(title) });
  }
  const name = rest || "index.html";
  if (req.method() === "GET" && files.has(name)) {
    return route.fulfill({ contentType: TYPES[path.extname(name)] || "application/octet-stream", body: files.get(name) });
  }
  return route.fulfill({ status: 404 });
}

async function startChat(page, text) {
  const input = page.locator("textarea").first();
  await input.fill(text);
  await input.press("Enter");
  await page.getByText("Hello there.").waitFor();
}

for (const engine of (process.env.BROWSER ? [process.env.BROWSER] : ["chromium", "webkit"])) {
  for (const locale of ["en-US", "zh-CN"]) {
    test(`${engine} ${locale}: the tab follows the active conversation on desktop and mobile`, async (t) => {
      const browser = await (engine === "webkit" ? webkit.launch() : chromium.launch({ channel: "chromium" }));
      t.after(() => browser.close());
      const page = await browser.newPage({ viewport: { width: 1100, height: 760 }, locale, reducedMotion: "reduce" });
      page.setDefaultTimeout(8000);
      page.setDefaultNavigationTimeout(60000);
      const errors = [];
      page.on("pageerror", (e) => errors.push(e.message));
      await page.route("**/*", serve);
      await page.goto(`${ORIGIN}/deepseek-chat/`);

      const desktopTitle = page.locator(".title-_5fa77");
      const mobileTitle = page.locator(".title-cf83dc");
      const title = desktopTitle.or(mobileTitle);
      async function welcome() {
        await title.waitFor({ state: "detached" });
        assert.equal(await page.title(), BASE);
      }
      async function active(heading, name) {
        await heading.filter({ hasText: name }).waitFor();
        assert.equal(await page.title(), `${name} · ${BASE}`);
      }

      await welcome();
      await startChat(page, "Say hello");
      await active(desktopTitle, "Say hello");
      await page.locator(".top-ac14ac button").click();
      await active(page.locator(".title-_5fa77.withCollapsedSider-_5fa77"), "Say hello");
      await page.locator(".collapsedGroup-ac14ac button").first().click();

      const row = page.locator(".item-ff6fc9");
      const menu = page.locator(".menu-_5f384").getByRole("menuitem");
      await row.locator(".action-ff6fc9 button").click();
      await menu.first().click();
      const rename = page.locator(".renameInput-ff6fc9");
      await rename.fill("Renamed conversation");
      await rename.press("Enter");
      await active(desktopTitle, "Renamed conversation");

      await page.locator(".newChat-ac14ac").click();
      await welcome();
      await row.click();
      await active(desktopTitle, "Renamed conversation");
      await row.locator(".action-ff6fc9 button").click();
      await menu.last().click();
      await page.getByRole("dialog").locator("button").last().click();
      await row.waitFor({ state: "detached" });
      await welcome();

      await page.setViewportSize({ width: 420, height: 760 });
      await startChat(page, "Mobile conversation");
      await active(mobileTitle, "Mobile conversation");
      await page.locator(".header-cf83dc button").last().click();
      await welcome();
      assert.deepEqual(errors, []);
    });
  }
}
