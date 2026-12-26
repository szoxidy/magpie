const path = require("node:path");

// Number pages as they open. A failed assertion can leave a page for
// the browser hook even when later subtests have already saved theirs.
function pageScreenshots(t, browser, prefix) {
  const pending = new Map();
  let next = 0;

  async function save(page) {
    const i = pending.get(page);
    pending.delete(page);
    if (process.env.ARTIFACT_DIR) {
      await page.screenshot({ path: path.join(process.env.ARTIFACT_DIR, `${prefix}-${i}.png`) });
    }
  }

  t.after(async () => {
    try {
      for (const page of pending.keys()) await save(page);
    } finally {
      await browser.close();
    }
  });

  return {
    add(page) { pending.set(page, next++); },
    save,
  };
}

module.exports = { pageScreenshots };
