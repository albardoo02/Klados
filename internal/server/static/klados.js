// どの画面でも使う操作
(() => {
  const root = document.documentElement;
  const isDark = () => root.dataset.theme ? root.dataset.theme === "dark" : matchMedia("(prefers-color-scheme: dark)").matches;
  const nav = document.querySelector("[data-action=nav]");
  const setNav = (open) => { root.classList.toggle("nav-open", open); nav?.setAttribute("aria-expanded", String(open)); };

  document.addEventListener("click", async (e) => {
    // 開いているメニューは、外側を押したら閉じる
    for (const m of document.querySelectorAll("details.menu[open]")) if (!m.contains(e.target)) m.open = false;
    if (root.classList.contains("nav-open") && !e.target.closest(".site-side, [data-action=nav]")) setNav(false);

    const img = e.target.closest(".content img");
    if (img && !img.closest("a") && !img.classList.contains("k-inline-image")) {
      const box = document.createElement("dialog");
      box.className = "lightbox";
      const big = new Image();
      big.src = img.src;
      big.alt = img.alt;
      box.append(big);
      box.addEventListener("click", () => box.close());
      box.addEventListener("close", () => box.remove());
      document.body.append(box);
      box.showModal();
      return;
    }
    const b = e.target.closest("[data-action]");
    if (!b) return;
    if (b.dataset.action === "nav") setNav(!root.classList.contains("nav-open"));
    if (b.dataset.action === "print") { b.closest("details").open = false; print(); }
    if (b.dataset.action === "theme") {
      root.dataset.theme = isDark() ? "light" : "dark";
      try { localStorage.setItem("klados-theme", root.dataset.theme); } catch { /* 保存できなくても、この画面では切り替わる */ }
    }
    if (b.dataset.action === "copy-url") {
      const text = b.textContent;
      try { await navigator.clipboard.writeText(new URL(b.dataset.url, location.href).href); b.textContent = "コピーしました"; }
      catch { b.textContent = "コピーできませんでした"; }
      setTimeout(() => { b.textContent = text; }, 1500);
    }
  });
  document.addEventListener("keydown", (e) => {
    if (e.key === "Escape") setNav(false);
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "k") {
      const q = document.querySelector(".site-search input[type=search]");
      if (q) { e.preventDefault(); q.focus(); q.select(); }
    }
  });
})();

// 編集画面: プレビュー、ツールバー、画像の貼り付け、Ctrl+S での保存
(() => {
  const form = document.querySelector("form.editor");
  if (!form) return;
  const source = form.querySelector("textarea[name=source]");
  const pane = form.querySelector(".editor-preview");
  const button = form.querySelector("[data-action=preview]");
  let dirty = false;

  async function preview() {
    const body = new URLSearchParams({ source: source.value });
    pane.classList.add("loading");
    try {
      const res = await fetch(form.dataset.preview, { method: "POST", body });
      pane.innerHTML = res.ok ? await res.text() : "<p class=\"error\">プレビューできませんでした</p>";
    } catch {
      pane.innerHTML = "<p class=\"error\">サーバーに接続できません</p>";
    } finally {
      pane.classList.remove("loading");
    }
  }

  let timer;
  source.addEventListener("input", () => {
    dirty = true;
    clearTimeout(timer);
    timer = setTimeout(preview, 800);
  });
  button.addEventListener("click", preview);
  source.addEventListener("keydown", (e) => {
    if ((e.ctrlKey || e.metaKey) && e.key === "s") {
      e.preventDefault();
      dirty = false;
      form.requestSubmit();
    }
    if ((e.ctrlKey || e.metaKey) && e.key === "b") {
      e.preventDefault();
      actions.bold();
    }
    // Tab で字下げ（Shift+Tab は通常どおりフォーカス移動）
    if (e.key === "Tab" && !e.shiftKey && !e.isComposing) {
      e.preventDefault();
      source.setRangeText("  ", source.selectionStart, source.selectionEnd, "end");
    }
  });

  // ---- ツールバー ----
  const status = form.querySelector(".toolbar-status");
  const picker = form.querySelector(".toolbar input[type=file]");

  // execCommand は古い方法だが、Ctrl+Z で元に戻せる挿入はほかに無い
  function insert(text, from, to) {
    source.focus();
    const start = source.selectionStart;
    if (!document.execCommand("insertText", false, text)) source.setRangeText(text, start, source.selectionEnd, "end");
    if (from !== undefined) source.setSelectionRange(start + from, start + to);
    source.dispatchEvent(new Event("input"));
  }
  const selected = () => source.value.slice(source.selectionStart, source.selectionEnd);
  function wrap(before, after, sample) {
    const t = selected() || sample;
    insert(before + t + after, before.length, before.length + t.length);
  }
  // 行の途中なら改行してから、ブロックを入れる
  function block(text) {
    const before = source.value.slice(0, source.selectionStart);
    const lead = before === "" || before.endsWith("\n\n") ? "" : before.endsWith("\n") ? "\n" : "\n\n";
    insert(lead + text + "\n");
  }
  const label = (s) => s.replace(/[\\[\]]/g, "\\$&");
  const actions = {
    heading: () => block("## " + (selected() || "見出し") + "\n"),
    bold: () => wrap("**", "**", "太字"),
    mark: () => wrap("==", "==", "強調"),
    wikilink: () => wrap("[[", "]]", "ページ名"),
    link: () => { const t = selected() || "表示名"; insert(`[${t}](https://)`, t.length + 3, t.length + 11); },
    list: () => block((selected() || "項目 1\n項目 2").split("\n").map((l) => "- " + l).join("\n")),
    table: () => block("| 見出し | 見出し |\n|---|---|\n| 内容 | 内容 |"),
    note: () => block(`:::note{type="warning"}\n${selected() || "注意書き"}\n:::`),
    details: () => block(`:::details[見出し]\n${selected() || "中身"}\n:::`),
    image: () => picker.click(),
  };
  for (const b of form.querySelectorAll("button[data-insert]")) b.addEventListener("click", () => actions[b.dataset.insert]());
  form.querySelector("select[data-insert=color]").addEventListener("change", (e) => {
    const t = selected() || "文字";
    if (e.target.value) insert(`:span[${label(t)}]{color="${e.target.value}"}`);
    e.target.value = "";
  });

  // ---- 画像 ----
  async function upload(files) {
    for (const f of files) {
      status.textContent = `${f.name} を送っています…`;
      const body = new FormData();
      body.append("file", f);
      // 貼り付けた画像はどれも image.png という名前になるので、日時を付ける
      if (/^image\.\w+$/.test(f.name)) body.append("name", f.name.replace("image", "image-" + new Date().toISOString().replace(/\D/g, "").slice(0, 17)));
      try {
        const res = await fetch(form.dataset.upload, { method: "POST", body, headers: { Accept: "application/json" } });
        const out = await res.json();
        if (!res.ok) throw new Error(out.error);
        block(`::image[]{src="media/${out.name.replace(/&/g, "&amp;")}"}`);
        status.textContent = "";
      } catch (err) {
        status.textContent = `${f.name}: ${err.message || "送れませんでした"}`;
        return;
      }
    }
  }
  const images = (list) => [...list].filter((f) => f.type.startsWith("image/"));
  picker.addEventListener("change", async () => { await upload(images(picker.files)); picker.value = ""; });
  source.addEventListener("paste", (e) => {
    const files = images(e.clipboardData.files);
    if (files.length && !e.clipboardData.types.includes("text/plain")) { e.preventDefault(); upload(files); }
  });
  source.addEventListener("dragover", (e) => { if (e.dataTransfer.types.includes("Files")) { e.preventDefault(); source.classList.add("drop"); } });
  source.addEventListener("dragleave", () => source.classList.remove("drop"));
  source.addEventListener("drop", (e) => {
    source.classList.remove("drop");
    if (e.dataTransfer.files.length) { e.preventDefault(); upload(images(e.dataTransfer.files)); }
  });
  form.addEventListener("submit", () => { dirty = false; });
  window.addEventListener("beforeunload", (e) => { if (dirty) e.preventDefault(); });
  preview();
})();
