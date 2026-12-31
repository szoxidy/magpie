const assert = require("node:assert/strict");
const { reach } = require("./reader.cjs");

// Project rows use content-visibility and a Library read can replace them.
// Bring the skill into view, then find and measure the row and both actions
// in one browser call. The first button is Take over, not Use everywhere.
exports.checkActions = async (page, row, action) => {
  await reach(page, action);
  const [r, ...buttons] = await row.evaluateAll(([row]) =>
    [row, ...row.querySelectorAll("button")].map((e) => e.getBoundingClientRect().toJSON()));
  assert.equal(buttons.length, 2);
  for (const b of buttons) {
    assert.ok(b.width > 0 && b.height > 0 && b.left >= r.left - 0.5 && b.right <= r.right + 0.5 &&
      b.top >= r.top - 0.5 && b.bottom <= r.bottom + 0.5, `a button leaves its row: ${JSON.stringify({ r, b })}`);
  }
  assert.ok(await page.evaluate(() => document.scrollingElement.scrollWidth <= document.scrollingElement.clientWidth), "the page doesn't scroll sideways");
};
