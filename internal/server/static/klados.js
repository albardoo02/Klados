// どの画面でも使う操作
(() => {
  const root = document.documentElement;
  const isDark = () => root.dataset.theme ? root.dataset.theme === "dark" : matchMedia("(prefers-color-scheme: dark)").matches;
  const nav = document.querySelector("[data-action=nav]");
  const setNav = (open) => { root.classList.toggle("nav-open", open); nav?.setAttribute("aria-expanded", String(open)); };

  document.addEventListener("click", async (e) => {
    // 開いているメニューは、外側を押したら閉じる
    for (const m of document.querySelectorAll("details.menu[open], .site-nav > ul > li > details[open]")) if (!m.contains(e.target)) m.open = false;
    if (root.classList.contains("nav-open") && !e.target.closest(".site-side, .site-nav, [data-action=nav]")) setNav(false);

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

// 画像を選ぶ画面。klados.pickImage() は選んだ画像の名前を、やめたら null を返す
const klados = (() => {
  const mediaURL = (name) => "/media/" + encodeURIComponent(name);

  async function upload(file) {
    const body = new FormData();
    body.append("file", file);
    // 貼り付けた画像はどれも image.png という名前になるので、日時を付ける
    if (/^image\.\w+$/.test(file.name)) body.append("name", file.name.replace("image", "image-" + new Date().toISOString().replace(/\D/g, "").slice(0, 17)));
    const res = await fetch("/special/media", { method: "POST", body, headers: { Accept: "application/json" } });
    let out = {};
    try { out = await res.json(); } catch { /* JSON でない応答は下で失敗にする */ }
    if (!res.ok || !out.name) throw new Error(out.error || "送れませんでした");
    return out.name;
  }

  function el(tag, props = {}, ...children) {
    const e = Object.assign(document.createElement(tag), props);
    e.append(...children);
    return e;
  }

  function pickImage() {
    return new Promise((resolve) => {
      let picked = null;
      const search = el("input", { type: "search", placeholder: "名前で絞り込む" });
      const file = el("input", { type: "file", accept: "image/png,image/jpeg,image/gif,image/webp", hidden: true });
      const status = el("p", { className: "picker-status", role: "status", textContent: "読み込んでいます…" });
      const grid = el("div", { className: "picker-grid" });
      const box = el("dialog", { className: "picker" }, el("div", { className: "picker-in" },
        el("div", { className: "picker-bar" }, search,
          el("button", { type: "button", textContent: "新しい画像を送る", onclick: () => file.click() }),
          el("button", { type: "button", className: "secondary", textContent: "閉じる", onclick: () => box.close() }), file),
        status, grid));
      const choose = (name) => { picked = name; box.close(); };
      const send = async (f) => {
        status.textContent = `${f.name} を送っています…`;
        try { choose(await upload(f)); } catch (err) { status.textContent = `${f.name}: ${err.message}`; }
      };
      search.addEventListener("input", () => {
        const q = search.value.toLowerCase();
        for (const b of grid.children) b.hidden = !b.title.toLowerCase().includes(q);
      });
      search.addEventListener("keydown", (e) => { if (e.key === "Enter") e.preventDefault(); });
      file.addEventListener("change", () => { if (file.files[0]) send(file.files[0]); });
      box.addEventListener("dragover", (e) => e.preventDefault());
      box.addEventListener("drop", (e) => { e.preventDefault(); if (e.dataTransfer.files[0]) send(e.dataTransfer.files[0]); });
      box.addEventListener("close", () => { box.remove(); resolve(picked); });
      document.body.append(box);
      box.showModal();
      fetch("/special/media?format=json").then((r) => (r.ok ? r.json() : Promise.reject())).then((names) => {
        status.textContent = names.length ? "" : "画像はまだありません。「新しい画像を送る」から加えてください。";
        grid.append(...names.map((name) => el("button", { type: "button", title: name, onclick: () => choose(name) },
          el("img", { src: mediaURL(name), alt: "", loading: "lazy" }), el("span", { textContent: name }))));
      }).catch(() => { status.textContent = "一覧を読み込めませんでした"; });
    });
  }

  // <label data-pick> の中の入力欄を、見本とボタンに置き換える
  for (const label of document.querySelectorAll("label[data-pick]")) {
    const input = label.querySelector("input");
    const view = el("div", { className: "pick" });
    const wrap = el("div", { className: label.className });
    const show = () => {
      const remove = el("button", { type: "button", className: "secondary", textContent: "外す", onclick: () => { input.value = ""; show(); } });
      view.replaceChildren(
        input.value ? el("img", { src: mediaURL(input.value), alt: input.value }) : el("span", { className: "none", textContent: "選んでいません" }),
        el("button", { type: "button", textContent: "画像を選ぶ", onclick: async () => { const n = await pickImage(); if (n) { input.value = n; show(); } } }),
        ...(input.value ? [remove] : []));
    };
    input.hidden = true;
    // label のままだと、文字を押しただけでボタンが反応する
    wrap.append(...label.childNodes, view);
    label.replaceWith(wrap);
    show();
  }
  return { upload, pickImage };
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

  // execCommand は古い方法だが、Ctrl+Z で元に戻せる挿入はほかに無い
  // 先頭の設定（--- で囲んだ部分）の中では書式を使えないので、本文の先頭へ移す
  function leaveFrontmatter() {
    const head = /^---\n[\s\S]*?\n---\n*/.exec(source.value);
    if (head && source.selectionStart < head[0].length) source.setSelectionRange(head[0].length, head[0].length);
  }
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
    leaveFrontmatter();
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
    image: async () => { const name = await klados.pickImage(); if (name) insertImage(name); },
  };
  for (const b of form.querySelectorAll("button[data-insert]")) b.addEventListener("click", () => { leaveFrontmatter(); actions[b.dataset.insert](); });
  form.querySelector("select[data-insert=color]").addEventListener("change", (e) => {
    leaveFrontmatter();
    const t = selected() || "文字";
    if (e.target.value) insert(`:span[${label(t)}]{color="${e.target.value}"}`);
    e.target.value = "";
  });

  // ---- 画像 ----
  const insertImage = (name) => block(`::image[]{src="media/${name.replace(/&/g, "&amp;")}"}`);
  async function upload(files) {
    for (const f of files) {
      status.textContent = `${f.name} を送っています…`;
      try {
        insertImage(await klados.upload(f));
        status.textContent = "";
      } catch (err) {
        status.textContent = `${f.name}: ${err.message}`;
        return;
      }
    }
  }
  const images = (list) => [...list].filter((f) => f.type.startsWith("image/"));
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

// 左メニューの編集画面。項目は深さ付きの一列で持ち、深い項目は直前の浅い項目の中にあるとみなす
(() => {
  const form = document.querySelector("form.menu-editor");
  if (!form) return;
  const sections = JSON.parse(form.dataset.menu) || [];
  for (const s of sections) s.items ||= [];
  const list = form.querySelector(".menu-sections");
  const view = form.querySelector(".menu-preview .side-tree");
  const status = form.querySelector(".toolbar-status");
  const titles = new Map(), slugs = new Set();
  for (const o of form.querySelectorAll("#menu-pages option")) { slugs.add(o.value); titles.set(o.value, o.textContent); }
  const byTitle = new Map([...titles].map(([slug, title]) => [title, slug]));
  const maxDepth = 5;
  let dirty = false, timer, drag = null;

  function el(tag, props = {}, ...children) {
    const e = Object.assign(document.createElement(tag), props);
    e.append(...children);
    return e;
  }
  const mini = (text, label, onclick, disabled = false) => {
    const b = el("button", { type: "button", className: "mini", textContent: text, title: label, onclick, disabled });
    b.setAttribute("aria-label", label);
    return b;
  };
  // i 番目の項目と、その中の項目の終わり
  const end = (items, i) => { let j = i + 1; while (j < items.length && items[j].depth > items[i].depth) j++; return j; };
  // 深さが飛ばないようにそろえる
  const tidy = (items) => { let d = -1; for (const it of items) d = it.depth = Math.max(0, Math.min(it.depth, d + 1, maxDepth)); };

  function changed(redraw = true) {
    dirty = true;
    if (redraw) draw();
    clearTimeout(timer);
    timer = setTimeout(preview, 400);
  }
  async function preview() {
    const body = new URLSearchParams({ action: "preview", menu: JSON.stringify(sections) });
    try {
      const res = await fetch(form.action, { method: "POST", body });
      const text = await res.text();
      if (res.ok) view.innerHTML = text;
      status.textContent = res.ok ? "" : text;
    } catch { status.textContent = "見本を作れません。サーバーに接続できません"; }
  }

  function shift(items, i, by) {
    const j = end(items, i);
    for (let k = i; k < j; k++) items[k].depth += by;
    tidy(items);
    changed();
  }
  function moveItem(items, i, up) {
    const block = items.slice(i, end(items, i)), d = items[i].depth;
    let to;
    if (up) {
      to = i - 1;
      while (to > 0 && items[to].depth > d) to--;
      if (to < 0 || items[to].depth !== d) return;
      items.splice(i, block.length);
    } else {
      const next = i + block.length;
      if (next >= items.length || items[next].depth !== d) return;
      to = end(items, next) - block.length;
      items.splice(i, block.length);
    }
    items.splice(to, 0, ...block);
    changed();
  }

  // ---- つかんで動かす（マウスでも指でも同じ） ----
  function dropPlace(x, y) {
    const row = document.elementFromPoint(x, y)?.closest(".menu-row, .menu-end");
    return row && list.contains(row) ? row : null;
  }
  function startDrag(e, s, i) {
    e.preventDefault();
    drag = { s, i, n: end(sections[s].items, i) - i, over: null };
    const rows = list.children[s].querySelectorAll(".menu-row");
    for (let k = i; k < i + drag.n; k++) rows[k].classList.add("moving");
    const move = (ev) => {
      const over = dropPlace(ev.clientX, ev.clientY);
      drag.over?.classList.remove("drop");
      drag.over = over && !over.classList.contains("moving") ? over : null;
      drag.over?.classList.add("drop");
      if (ev.clientY < 90) scrollBy(0, -12);
      if (ev.clientY > innerHeight - 70) scrollBy(0, 12);
    };
    const finish = (ev) => {
      removeEventListener("pointermove", move);
      removeEventListener("pointerup", finish);
      removeEventListener("pointercancel", finish);
      const d = drag;
      drag = null;
      if (ev.type === "pointercancel" || !d.over) { draw(); return; }
      const ts = +d.over.dataset.s;
      let ti = +d.over.dataset.i;
      const from = sections[d.s].items, to = sections[ts].items;
      const depth = to[ti]?.depth ?? 0;
      const block = from.splice(d.i, d.n);
      if (ts === d.s && ti > d.i) ti -= d.n;
      const by = depth - block[0].depth;
      for (const it of block) it.depth += by;
      to.splice(ti, 0, ...block);
      tidy(from);
      tidy(to);
      changed();
    };
    addEventListener("pointermove", move);
    addEventListener("pointerup", finish);
    addEventListener("pointercancel", finish);
  }

  function drawRow(s, i) {
    const items = sections[s].items, it = items[i];
    const title = el("input", { type: "text", value: it.title, placeholder: "名前", maxLength: 200, autocomplete: "off" });
    const target = el("input", { type: "text", value: it.target, placeholder: "ページ名か https://…（空なら文字だけ）", autocomplete: "off" });
    title.setAttribute("aria-label", "名前");
    target.setAttribute("aria-label", "リンク先");
    target.setAttribute("list", "menu-pages");
    for (const x of [title, target]) x.setAttribute("data-1p-ignore", "");
    title.addEventListener("input", () => { it.title = title.value; changed(false); });
    target.addEventListener("input", () => { it.target = target.value; changed(false); });
    target.addEventListener("change", () => {
      const v = target.value.trim();
      if (!slugs.has(v) && byTitle.has(v)) it.target = target.value = byTitle.get(v); // 題で書かれたら、ページ名に直す
      if (!it.title && titles.has(it.target)) it.title = title.value = titles.get(it.target);
      changed(false);
    });
    const grip = el("span", { className: "menu-grip", textContent: "⠿", title: "つかんで動かす" });
    grip.addEventListener("pointerdown", (e) => startDrag(e, s, i));
    const row = el("div", { className: "menu-row" }, grip, title, target,
      mini("↑", "上へ", () => moveItem(items, i, true)),
      mini("↓", "下へ", () => moveItem(items, i, false)),
      mini("←", "外に出す", () => shift(items, i, -1), it.depth === 0),
      mini("→", "上の項目の中に入れる", () => shift(items, i, 1), i === 0 || it.depth > items[i - 1].depth || it.depth >= maxDepth),
      mini("＋", "この中に項目を加える", () => { items.splice(end(items, i), 0, { title: "", target: "", depth: it.depth + 1 }); tidy(items); changed(); focusRow(s, end(items, i) - 1); }, it.depth >= maxDepth),
      mini("✕", "消す", () => {
        const n = end(items, i) - i;
        if (n > 1 && !confirm(`「${it.title}」と、その中の ${n - 1} 個の項目を消しますか？`)) return;
        items.splice(i, n);
        changed();
      }));
    row.style.setProperty("--depth", it.depth);
    row.dataset.s = s;
    row.dataset.i = i;
    return row;
  }
  function focusRow(s, i) { list.children[s].querySelectorAll(".menu-row")[i]?.querySelector("input").focus(); }

  function drawSection(s) {
    const sec = sections[s];
    const name = el("input", { type: "text", value: sec.title, placeholder: "セクションの名前", maxLength: 200, autocomplete: "off" });
    name.setAttribute("aria-label", "セクションの名前");
    name.addEventListener("input", () => { sec.title = name.value; changed(false); });
    const swap = (a, b) => { [sections[a], sections[b]] = [sections[b], sections[a]]; changed(); };
    const last = el("div", { className: "menu-end" });
    last.dataset.s = s;
    last.dataset.i = sec.items.length;
    return el("section", { className: "menu-section" },
      el("div", { className: "menu-section-head" }, name,
        mini("↑", "セクションを上へ", () => swap(s, s - 1), s === 0),
        mini("↓", "セクションを下へ", () => swap(s, s + 1), s === sections.length - 1),
        mini("✕", "セクションを消す", () => {
          if (sec.items.length && !confirm(`「${sec.title}」と、その中の ${sec.items.length} 個の項目を消しますか？`)) return;
          sections.splice(s, 1);
          changed();
        })),
      ...sec.items.map((_, i) => drawRow(s, i)), last,
      el("button", { type: "button", className: "mini", textContent: "＋ 項目を加える", onclick: () => { sec.items.push({ title: "", target: "", depth: 0 }); changed(); focusRow(s, sec.items.length - 1); } }));
  }
  function draw() { list.replaceChildren(...sections.map((_, s) => drawSection(s))); }

  form.querySelector("[data-menu-add]").addEventListener("click", () => {
    sections.push({ title: "", level: 2, items: [] });
    changed();
    list.lastElementChild.querySelector("input").focus();
  });
  form.addEventListener("submit", () => { form.elements.menu.value = JSON.stringify(sections); dirty = false; });
  // 入力欄で Enter を押しただけで保存されないようにする
  form.addEventListener("keydown", (e) => { if (e.key === "Enter" && e.target.matches("input")) e.preventDefault(); });
  window.addEventListener("beforeunload", (e) => { if (dirty) e.preventDefault(); });
  draw();
  preview();
})();

// デザインの組み合わせ。押すと欄に入るだけで、保存するまで変わらない
(() => {
  const box = document.querySelector(".presets");
  if (!box) return;
  const f = box.closest("form").elements;
  const plain = { accent: "", background: "", text_color: "", radius: "", width: "", space: "", headings: "", header: "", font: "" };
  box.addEventListener("click", (e) => {
    const b = e.target.closest("[data-preset]");
    if (!b) return;
    const v = { ...plain, ...JSON.parse(b.dataset.preset) };
    f.use_accent.checked = !!v.accent;
    f.use_colors.checked = !!(v.background || v.text_color);
    for (const [k, x] of Object.entries(v)) if (x || !/^(accent|background|text_color)$/.test(k)) f[k].value = x;
    for (const x of box.querySelectorAll("button")) x.setAttribute("aria-pressed", String(x === b));
  });
})();
