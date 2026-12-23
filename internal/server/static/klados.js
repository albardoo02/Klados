// 編集画面: プレビューと Ctrl+S での保存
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
    // Tab で字下げ（Shift+Tab は通常どおりフォーカス移動）
    if (e.key === "Tab" && !e.shiftKey && !e.isComposing) {
      e.preventDefault();
      source.setRangeText("  ", source.selectionStart, source.selectionEnd, "end");
    }
  });
  form.addEventListener("submit", () => { dirty = false; });
  window.addEventListener("beforeunload", (e) => { if (dirty) e.preventDefault(); });
  preview();
})();
