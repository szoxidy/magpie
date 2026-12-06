// A card whose plan's usage is told only to a web sign-in, one click from
// its notice (@Mon01759765219 on X: the tray panel's 「需要登录千问 AI
// 平台」 could not be clicked, and only the editor's small link signed in).
// app.js's quotaFixAt imports this for a card whose error may be one:
// the Usage page's card gets the button beside its words, and the tray
// panel's, full or Minimal, its words turned into the button, so the card
// keeps its size. A Qwen AI platform plan's sign-in starts at once, the
// one the editor's link starts (qianwenplan.js), and the card is read
// again when it ends. A Baidu Cloud console's or a StepFun sign-in is
// brought by a bookmarklet and pasted in the editor, so those open the
// provider's editor, in the main window from the panel. An access-key
// notice opens the same editor with Advanced expanded.
const QWEN = /^(this plan's usage is told only to a sign-in on|signed out of) the Qwen AI platform/;
const BROUGHT = /^signed out of the Baidu Cloud console|^signed out of StepFun|sign in to StepFun in the provider's settings$/;

// On the Usage page the action follows the notice, before its refresh.
// In the panel the notice itself works by pointer and keyboard.
window.quotaFix = (q, e, page) => {
  const id = q.provider, err = q.error || "";
  if (!e.isConnected) return;
  const qwen = id && QWEN.test(err);
  const brought = id && BROUGHT.test(err);
  // A missing Qwen web sign-in also sets needsAccessKey.
  const key = id && q.needsAccessKey && !qwen && !brought;
  if (!qwen && !brought && !key) {
    if (!page || !q.seeAt) return;
    const go = el("button", "quota-fix", t("Open the console ↗"));
    go.type = "button";
    go.onclick = (ev) => { ev.stopPropagation(); api("open", { url: q.seeAt }).catch(() => {}); };
    return void at(e, go);
  }
  const b = page ? el("button", "quota-fix", t(qwen ? "Sign in" : "Open settings")) : e;
  if (page) b.type = "button";
  else {
    b.classList.add("pq-fix");
    b.setAttribute("role", "button");
    b.tabIndex = 0;
    b.onkeydown = (ev) => {
      if (ev.key !== "Enter" && ev.key !== " ") return;
      ev.preventDefault();
      b.click();
    };
  }
  b.title = qwen ? t("Sign in to the Qwen AI platform ↗") : t("Open settings");
  const busy = (on) => page ? (b.disabled = on) : b.setAttribute("aria-disabled", on);
  const wait = () => { busy(true); b.textContent = t("Approve the sign-in in your browser…"); };
  if (qwen && window.qianwenPending?.(id)) wait();
  b.onclick = async (ev) => {
    ev.stopPropagation();
    if (b.getAttribute("aria-disabled") === "true") return;
    if (!qwen) {
      if (page) openProvider(id, { advanced: key });
      else api("window/main?view=providers&edit=" + encodeURIComponent(id) + (key ? "&advanced=1" : ""), {}).catch(statusErr);
      return;
    }
    busy(true);
    try {
      await import("./qianwenplan.js");
      // read again when it ends: signed in, the windows; else the notice
      await qianwenSignIn(id, () => quotaRefresh(q).click());
      wait();
    } catch (err) {
      busy(false);
      statusErr(err);
    }
  };
  if (page) at(e, b);
};

// at puts the Usage page's button b after its notice's words, before its
// refresh
const at = (e, b) => {
  e.insertBefore(b, e.querySelector(".quota-refresh"));
  b.before(" ");
};
