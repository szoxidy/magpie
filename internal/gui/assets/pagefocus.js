// Keyboard focus across a redraw of the window's pages. The Plugins page
// and editors have their own keepers. Watch only the page with the focus,
// and only while it is on a control we can find again.
const actions = ["quota-more", "quota-acct-fold", "quota-n", "auto-reset", "use-credits", "credits-first", "credits-last"];
const visible = (n) => n?.getClientRects().length && !n.closest("[inert]");

// Several accounts may sit on one card, even in one bound provider. Each
// account's name precedes its meters and switches. A percentage changes on
// the next reading, so use the window's name, never the figure or row index.
function quotaKey(n) {
  const card = n.closest(".subscription-card");
  const part = n.closest(".subscription-acct") || card;
  let line = n;
  while (line.parentElement !== part) line = line.parentElement;
  while (line && !line.dataset.card) line = line.previousElementSibling;
  return JSON.stringify([card.dataset.provider, part.dataset.bound, line?.dataset.card,
    n.dataset.case, n.closest(".quota")?.querySelector(".quota-name")?.textContent]);
}

function place(n, page) {
  if (n.matches("#pvSelect, .pv-done")) return () => page.querySelector("#pvSelect:not([hidden]), #pvSel .pv-done");
  if (n.matches(".guide-x")) return () => page.querySelector(".guide-x") || page.querySelector("#agents");
  if (n.matches(".sm-trash-btn, .sm-select")) {
    const selector = n.matches(".sm-trash-btn") ? ".sm-trash-btn" : ".sm-select";
    return () => page.querySelector(selector);
  }
  if (n.matches("#wallFolderPick, #usageReload")) return () => page.querySelector("#" + n.id);
  if (n.matches("#accentPick [data-accent]")) {
    const accent = n.dataset.accent;
    return () => [...page.querySelectorAll("#accentPick [data-accent]")].find((b) => b.dataset.accent === accent);
  }
  if (n.matches(".segs > .opt[data-seg]")) {
    const group = n.parentElement, id = group.closest("[id]").id;
    const { seg } = n.dataset, { kind } = group.dataset;
    const groups = (home) => [...home.querySelectorAll(".segs")].filter((g) => g.dataset.kind === kind);
    const index = group.id ? -1 : groups(document.getElementById(id)).indexOf(group);
    return () => {
      const home = document.getElementById(id);
      if (!page.contains(home)) return;
      const current = index < 0 ? home : groups(home)[index];
      return current && [...current.children].find((b) => b.dataset.seg === seg);
    };
  }
  if (n.closest(".subscription-card")) {
    const action = actions.find((c) => n.classList.contains(c));
    if (!action) return;
    const key = quotaKey(n), provider = n.closest(".subscription-card").dataset.provider;
    const selector = `.subscription-card[data-provider="${CSS.escape(provider)}"] .${action}`;
    return () => [...page.querySelectorAll(selector)].find((b) => quotaKey(b) === key);
  }
}

let kept;
const observer = new MutationObserver(() => restore());
function forget() {
  observer.disconnect();
  kept = null;
}
function remember(n) {
  forget();
  const page = n.closest("#view-usage, #view-settings, #view-agents, #view-providers, #view-sessions");
  const find = page && place(n, page);
  if (!find) return;
  kept = { page, find, node: n };
  observer.observe(page, { childList: true, subtree: true, attributes: true, attributeFilter: ["hidden", "disabled"] });
}

function restore(late = false) {
  if (!kept) return;
  const { page, find, node, waiting } = kept;
  if (page.hidden || !page.isConnected) return forget();
  const active = document.activeElement;
  if (active !== node && active !== document.body) return forget();
  if (!waiting && active === node && !node.disabled && !node.hidden) return;
  if (document.querySelector("#modal:not([hidden]), dialog[open], .pop:not([hidden])")) return forget();
  const control = find();
  if (!visible(control)) return forget();
  const next = control.disabled ? control.closest(".row, .subscription-acct, .subscription-card, .usage-refresh") : control;
  if (!next || next === active) return;
  // keyboardFocus in app.js brings a new target into sight for two frames.
  // Giving back the old place, even partly clipped, must not move the page.
  if (!late && cutOff(next, page)) {
    const before = kept;
    requestAnimationFrame(() => requestAnimationFrame(() => requestAnimationFrame(() => {
      if (kept === before) restore(true);
    })));
    return;
  }
  if (!next.matches("button, [tabindex]")) {
    next.tabIndex = -1;
    next.classList.add("focus-rest");
  }
  kept = { page, find, node: next, waiting: !!control.disabled };
  next.focus({ preventScroll: true, focusVisible: true });
}

document.addEventListener("pointerdown", forget, true);
document.addEventListener("focusin", (e) => {
  if (e.target === kept?.node) return;
  // Older Safari has no :focus-visible. Enter and Space still work below.
  if (CSS.supports("selector(:focus-visible)") && e.target.matches(":focus-visible")) remember(e.target);
  else forget();
}, true);
document.addEventListener("focusout", (e) => {
  // Chromium can send this before removing the old control. Only a
  // deliberate blur leaves it connected, visible and usable afterwards.
  const old = kept;
  if (old?.node === e.target) queueMicrotask(() => {
    if (kept === old && document.activeElement === document.body && !old.node.disabled && visible(old.node)) forget();
  });
}, true);
document.addEventListener("keydown", (e) => {
  if (e.key === "Tab" || e.code === "Tab") forget();
  else if (!e.repeat && (e.key === "Enter" || e.key === " ")) remember(e.target);
}, true);
