// A static artifact runs no script. The address and the letter are both
// there in plain HTML, even where a click on a mailto link does nothing.
const address = "yetoneful@gmail.com";

export function reportLink(label, subject, url, lang = "en") {
  const mail = { en: "Open mail app", zh: "打开邮件软件", ja: "メールアプリを開く" }[lang];
  const href = `mailto:${address}?subject=${encodeURIComponent(subject)}&amp;body=${encodeURIComponent(url + "\n\nWhat's wrong with it:\n")}`;
  return `<details class="report-box"><summary class="report">${label}</summary><div>
<input readonly aria-label="${label}" value="${address}"><a href="${href}">${mail}</a>
</div></details>`;
}

export const REPORT_STYLE = `
.report-box { border: 0; margin: 0; padding: 0; font-size: 13px; }
.report-box summary { cursor: pointer; font-size: inherit; color: var(--ink2, var(--mute)); }
.report-box div { display: flex; align-items: center; flex-wrap: wrap; justify-content: center; gap: 8px; padding: 10px; }
.report-box input { width: 20ch; max-width: 100%; font: 13px monospace; text-align: center; color: inherit; background: transparent; border: 0; padding: 0; -webkit-user-select: all; user-select: all; }
.report-box button { font: inherit; background: transparent; color: inherit; border: 1px solid var(--line); border-radius: 6px; padding: 3px 8px; cursor: pointer; }
.report-box a { text-decoration: underline; }
`;

// Runs in the page, under its script nonce. A denied clipboard leaves the
// whole address selected for the browser's own Copy command.
export function reportCopy(lang) {
  const box = document.querySelector(".report-box");
  const [copy, copied, mail] = {
    en: ["Copy", "Copied", "Open mail app"],
    zh: ["复制", "已复制", "打开邮件软件"],
    "zh-tw": ["複製", "已複製", "打開郵件軟體"],
    ja: ["コピー", "コピーしました", "メールアプリを開く"],
    de: ["Kopieren", "Kopiert", "Mail-App öffnen"],
  }[lang];
  const field = box.querySelector("input");
  field.setAttribute("aria-label", box.querySelector("summary").textContent);
  box.querySelector("a").textContent = mail;
  const button = document.createElement("button");
  button.type = "button";
  button.textContent = copy;
  field.after(button);
  box.addEventListener("toggle", () => { button.textContent = copy; });
  button.addEventListener("click", async () => {
    try {
      await navigator.clipboard.writeText(field.value);
      button.textContent = copied;
    } catch {
      button.textContent = copy;
      field.focus();
      field.select();
    }
  });
}
