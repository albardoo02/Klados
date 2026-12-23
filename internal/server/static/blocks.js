// ブロックの編集画面。
// 部品の一覧（doc.nodes）だけを手元で変え、本文と見た目はサーバーに作ってもらう。
// 部品は場所（"0.2.1" = 0 番目の中の 2 番目の中の 1 番目）で指す。
(() => {
  const form = document.querySelector("form.be");
  if (!form) return;
  const canvas = form.querySelector(".be-canvas"), side = form.querySelector(".be-side"), status = form.querySelector(".toolbar-status");
  const kinds = new Map(JSON.parse(form.dataset.blocks).map((b) => [b.name, b]));
  let doc = JSON.parse(form.dataset.view); // {head, meta, nodes, source, html, issues}
  let selected = null, editing = false, dirty = false;
  const past = [], future = [];

  const copy = (v) => JSON.parse(JSON.stringify(v));
  function el(tag, props = {}, ...children) {
    const e = Object.assign(document.createElement(tag), props);
    e.append(...children.filter((c) => c !== null && c !== undefined));
    return e;
  }

  // ---- 場所 ----
  const parts = (id) => id.split(".").map(Number);
  const parentOf = (id) => (id.includes(".") ? id.slice(0, id.lastIndexOf(".")) : "");
  const join = (parent, i) => (parent ? parent + "." : "") + i;
  const get = (id) => { let n = { children: doc.nodes }; for (const i of parts(id)) n = n?.children?.[i]; return n; };
  const listOf = (parent) => (parent === "" ? doc.nodes : (get(parent).children ||= []));
  const within = (id, outer) => id === outer || id.startsWith(outer + ".");
  const kindOf = (n) => (n.name ? kinds.get(n.name) || { name: n.name, title: n.name, container: n.container, attrs: [], label: "ラベル", unknown: true } : null);
  const titleOf = (n) => (n.name ? kindOf(n).title : "文章");
  // parent（場所。"" は最上位）の中に n を置けるか
  function fits(parent, n) {
    const outer = parent === "" ? null : kindOf(get(parent));
    if (outer?.child && outer.child !== n.name) return false;
    const need = n.name && kinds.get(n.name)?.parent;
    return !need || outer?.name === need;
  }

  // ---- 変更と描画 ----
  const state = () => copy({ head: doc.head, meta: doc.meta, nodes: doc.nodes });
  let lastSaved = JSON.stringify(state()), before = state(), ticket = 0;

  // 変えたあとに呼ぶ。select は次に選ぶ部品の場所
  async function changed(select = selected, { record = true, panel = true } = {}) {
    if (record) { past.push(before); if (past.length > 200) past.shift(); future.length = 0; }
    before = state();
    dirty = JSON.stringify(before) !== lastSaved;
    selected = select;
    const mine = ++ticket;
    status.textContent = "…";
    try {
      const res = await fetch("/blocks-render", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(state()) });
      const out = await res.json();
      if (mine !== ticket) return; // もっと新しい変更がある
      if (!res.ok) { status.textContent = out.error; return; }
      doc = out;
      before = state();
      if (selected !== null && !get(selected)) selected = null;
      draw(panel);
    } catch { if (mine === ticket) status.textContent = "サーバーに接続できません"; }
  }
  function travel(from, to) {
    if (!from.length) return;
    to.push(state());
    Object.assign(doc, copy(from.pop()));
    changed(null, { record: false });
  }

  function draw(panel = true) {
    canvas.innerHTML = doc.html || "";
    canvas.classList.toggle("is-blank", !doc.nodes.length);
    // 編集中に押しても移動しないようにし、埋め込みは押すと選べるように覆いをかける
    for (const f of canvas.querySelectorAll("iframe")) f.style.pointerEvents = "none";
    for (const d of canvas.querySelectorAll("details")) d.open = true;
    for (const x of canvas.querySelectorAll(".k-form :is(input, textarea, select, button)")) { x.tabIndex = -1; x.style.pointerEvents = "none"; }
    for (const e of canvas.querySelectorAll(".be-empty")) e.textContent = "ここに追加";
    const n = doc.issues?.length || 0;
    status.textContent = n ? `確認が必要: ${doc.issues[0].message}${n > 1 ? `（ほか ${n - 1} 件）` : ""}` : "";
    status.classList.toggle("bad", n > 0);
    form.querySelector("[data-be=undo]").disabled = !past.length;
    form.querySelector("[data-be=redo]").disabled = !future.length;
    mark();
    if (panel) drawSide();
  }
  const nodeEl = (id) => canvas.querySelector(`[data-id="${CSS.escape(id)}"]`);
  function mark() {
    canvas.querySelector(".be-tools")?.remove();
    for (const e of canvas.querySelectorAll(".be-on")) e.classList.remove("be-on");
    if (selected === null) return;
    const e = nodeEl(selected);
    if (!e) return;
    e.classList.add("be-on");
    if (editing) return;
    const n = get(selected), parent = parentOf(selected), i = parts(selected).at(-1), list = listOf(parent);
    const b = (text, title, onclick, disabled = false) => { const x = el("button", { type: "button", className: "mini", textContent: text, title, onclick, disabled }); x.setAttribute("aria-label", title); return x; };
    const grip = el("span", { className: "be-grip", textContent: "⠿ " + titleOf(n), title: "つかんで動かす" });
    grip.addEventListener("pointerdown", startDrag);
    const tools = el("div", { className: "be-tools" }, grip,
      parent !== "" ? b("⬑", "外側の「" + titleOf(get(parent)) + "」を選ぶ", () => select(parent)) : null,
      b("↑", "前へ", () => step(-1), i === 0), b("↓", "後ろへ", () => step(1), i === list.length - 1),
      n.name ? null : b("✎", "書き直す（ダブルクリック）", () => editText(selected)),
      b("複製", "同じものを後ろに加える", duplicate), b("✕", "消す（Delete）", remove));
    canvas.append(tools);
    const box = e.getBoundingClientRect(), base = canvas.getBoundingClientRect();
    tools.style.top = Math.max(0, box.top - base.top - tools.offsetHeight - 4) + "px";
    tools.style.left = Math.max(0, Math.min(box.left - base.left, base.width - tools.offsetWidth)) + "px";
  }
  function select(id) {
    if (editing) return;
    selected = id;
    mark();
    drawSide();
  }

  // ---- 部品の操作 ----
  function step(by) {
    const parent = parentOf(selected), i = parts(selected).at(-1), list = listOf(parent);
    if (i + by < 0 || i + by >= list.length) return;
    [list[i], list[i + by]] = [list[i + by], list[i]];
    changed(join(parent, i + by));
  }
  function duplicate() {
    const parent = parentOf(selected), i = parts(selected).at(-1);
    listOf(parent).splice(i + 1, 0, copy(get(selected)));
    changed(join(parent, i + 1));
  }
  function remove() {
    const parent = parentOf(selected), i = parts(selected).at(-1), list = listOf(parent);
    list.splice(i, 1);
    changed(list.length ? join(parent, Math.min(i, list.length - 1)) : parent || null);
  }
  // 選んでいる部品に合う場所（中か、すぐ後ろ）に加える。合う場所が無ければ最後に加える
  function add(n) {
    let parent = "", i = doc.nodes.length;
    if (selected !== null) {
      const now = get(selected);
      if (now.name && kindOf(now).container && fits(selected, n)) { parent = selected; i = listOf(selected).length; }
      else for (let id = selected; ; id = parentOf(id)) {
        if (fits(parentOf(id), n)) { parent = parentOf(id); i = parts(id).at(-1) + 1; break; }
        if (!id.includes(".")) break;
      }
    }
    if (!fits(parent, n)) { status.textContent = `「${titleOf(n)}」は「${kinds.get(kinds.get(n.name).parent).title}」の中に置いてください`; return; }
    listOf(parent).splice(i, 0, n);
    const id = join(parent, i);
    changed(id).then(() => {
      nodeEl(id)?.scrollIntoView({ block: "nearest", behavior: "smooth" });
      if (!n.name) editText(id);
    });
  }

  // ---- 文章を直す ----
  function editText(id) {
    const e = nodeEl(id), n = get(id);
    if (!e || n.name || editing) return;
    selected = id;
    editing = true;
    mark();
    const area = el("textarea", { className: "be-area", value: n.text || "", spellcheck: false });
    area.setAttribute("aria-label", "文章（Markdown）");
    const wrap = (a, b, sample) => {
      const s = area.selectionStart, t = area.value.slice(s, area.selectionEnd) || sample;
      area.setRangeText(a + t + b, s, area.selectionEnd, "end");
      area.setSelectionRange(s + a.length, s + a.length + t.length);
      area.focus();
      fit();
    };
    const lines = (prefix) => {
      const s = area.value.lastIndexOf("\n", area.selectionStart - 1) + 1;
      const body = area.value.slice(s, area.selectionEnd).split("\n").map((l) => prefix + l.replace(/^(#{1,6} |- )/, "")).join("\n");
      area.setRangeText(body, s, area.selectionEnd, "end");
      area.focus();
      fit();
    };
    const t = (text, title, onclick) => el("button", { type: "button", className: "mini", textContent: text, title, onclick });
    const tools = el("div", { className: "be-texttools" },
      t("大見出し", "大きい見出し", () => lines("## ")), t("小見出し", "小さい見出し", () => lines("### ")), t("太字", "太字（Ctrl+B）", () => wrap("**", "**", "太字")),
      t("強調", "マーカー", () => wrap("==", "==", "強調")), t("ページ", "ページへのリンク", () => wrap("[[", "]]", "ページ名")),
      t("リンク", "外部へのリンク", () => wrap("[", "](https://)", "表示名")), t("・", "箇条書き", () => lines("- ")),
      el("button", { type: "button", textContent: "できた", title: "Esc か Ctrl+Enter", onclick: () => finish() }));
    const fit = () => { area.style.height = "auto"; area.style.height = area.scrollHeight + 2 + "px"; };
    let done = false;
    function finish() {
      if (done) return;
      done = true;
      editing = false;
      const text = area.value.replace(/^\n+|\s+$/g, "");
      if (text === (n.text || "") && text) { draw(); return; }
      if (text) { n.text = text; changed(id); } else { selected = id; remove(); }
    }
    area.addEventListener("input", fit);
    area.addEventListener("keydown", (ev) => {
      ev.stopPropagation();
      const mod = ev.ctrlKey || ev.metaKey;
      if (ev.key === "Escape" && !ev.isComposing || mod && ev.key === "Enter") { ev.preventDefault(); finish(); }
      if (mod && ev.key === "b") { ev.preventDefault(); wrap("**", "**", "太字"); }
      if (mod && ev.key === "s") { ev.preventDefault(); finish(); save(); }
    });
    const box = el("div", { className: "be-writing" }, tools, area);
    box.finish = finish;
    e.replaceChildren(box);
    fit();
    area.focus();
    area.setSelectionRange(area.value.length, area.value.length);
  }
  const finishText = () => canvas.querySelector(".be-writing")?.finish();

  // ---- つかんで動かす ----
  function startDrag(e) {
    e.preventDefault();
    const from = selected, n = get(from), source = nodeEl(from);
    source.classList.add("be-moving");
    canvas.querySelector(".be-tools").style.visibility = "hidden";
    const line = el("div", { className: "be-line" });
    canvas.append(line);
    let place = null;
    const move = (ev) => {
      if (ev.clientY < 110) scrollBy(0, -14);
      if (ev.clientY > innerHeight - 40) scrollBy(0, 14);
      place = null;
      line.hidden = true;
      const hit = document.elementFromPoint(ev.clientX, ev.clientY);
      if (!hit || !canvas.contains(hit)) return;
      const empty = hit.closest(".be-empty");
      let t = hit.closest("[data-id]");
      if (empty && t && !within(t.dataset.id, from) && fits(t.dataset.id, n)) {
        place = { parent: t.dataset.id, i: 0 };
        show(empty.getBoundingClientRect(), false, true);
        return;
      }
      // 置けるところまで外側へたどる
      while (t && (within(t.dataset.id, from) || !fits(parentOf(t.dataset.id), n))) t = t.parentElement.closest("[data-id]");
      if (!t) return;
      const r = t.getBoundingClientRect(), id = t.dataset.id;
      const sideBySide = /^(grid|flex)$/.test(getComputedStyle(t.parentElement).display) && t.parentElement !== canvas;
      const after = sideBySide ? ev.clientX > r.left + r.width / 2 : ev.clientY > r.top + r.height / 2;
      place = { parent: parentOf(id), i: parts(id).at(-1) + (after ? 1 : 0) };
      show(r, sideBySide, false, after);
    };
    const show = (r, vertical, whole, after) => {
      const b = canvas.getBoundingClientRect();
      const s = whole ? [r.left, r.top, r.width, r.height] : vertical ? [(after ? r.right : r.left) - 2, r.top, 4, r.height] : [r.left, (after ? r.bottom : r.top) - 2, r.width, 4];
      Object.assign(line.style, { left: s[0] - b.left + "px", top: s[1] - b.top + "px", width: s[2] + "px", height: s[3] + "px" });
      line.classList.toggle("whole", whole);
      line.hidden = false;
    };
    const end = (ev) => {
      removeEventListener("pointermove", move);
      removeEventListener("pointerup", end);
      removeEventListener("pointercancel", end);
      if (ev.type !== "pointerup" || !place) { draw(false); return; }
      moveTo(from, place.parent, place.i);
    };
    addEventListener("pointermove", move);
    addEventListener("pointerup", end);
    addEventListener("pointercancel", end);
  }
  function moveTo(from, parent, i) {
    const src = parentOf(from), k = parts(from).at(-1);
    const [n] = listOf(src).splice(k, 1);
    if (src === parent) { if (k < i) i--; } else {
      // 抜いたことで、置き先の番号がずれることがある
      const a = src === "" ? [] : parts(src), b = parent === "" ? [] : parts(parent);
      if (b.length > a.length && a.every((v, x) => v === b[x]) && b[a.length] > k) { b[a.length]--; parent = b.join("."); }
    }
    listOf(parent).splice(i, 0, n);
    changed(join(parent, i));
  }

  // ---- 右の欄 ----
  const text = (t) => ({ text: t });
  const block = (name, extra = {}) => ({ name, container: !!kinds.get(name)?.container, ...extra });
  const col = (t) => block("column", { children: [text(t)] });
  const card = (label) => block("card", { label, children: [text("説明を書きます。")] });
  const entry = (label, type, required = false, options = "") => block("field", { label, attrs: [{ key: "type", value: type }, ...(options ? [{ key: "options", value: options }] : []), ...(required ? [{ key: "required", value: "", flag: true }] : [])] });
  const form1 = (label, name, fields) => block("form", { label, attrs: [{ key: "name", value: name }], children: fields.map((f) => entry(...f)) });
  const palette = [
    ["文章", [["見出し", () => text("## 見出し")], ["文章", () => text("ここに文章を書きます。")], ["箇条書き", () => text("- 項目\n- 項目")], ["表", () => text("| 見出し | 見出し |\n|---|---|\n| 内容 | 内容 |")], ["区切り線", () => text("---")]]],
    ["画像と動画", [["画像", "image"], ["ギャラリー", () => block("gallery", { children: [] })], ["動画", () => block("embed", { attrs: [{ key: "src", value: "" }] })]]],
    ["配置", [["表紙", () => block("hero", { attrs: [{ key: "height", value: "lg" }], children: [text("# ここに題"), text("ひとことの説明を書きます。"), block("button", { label: "くわしく見る", attrs: [{ key: "href", value: "/" }] })] })],
      ["セクション", () => block("section", { attrs: [{ key: "bg", value: "muted" }, { key: "pad", value: "md" }], children: [text("## 見出し"), text("文章を書きます。")] })],
      ["2 段組み", () => block("columns", { children: [col("左"), col("右")] })], ["3 段組み", () => block("columns", { attrs: [{ key: "ratio", value: "1:1:1" }], children: [col("左"), col("中"), col("右")] })],
      ["カード一覧", () => block("cards", { children: [card("カード 1"), card("カード 2"), card("カード 3")] })], ["余白", () => block("spacer")]]],
    ["部品", [["ボタン", () => block("button", { label: "ボタン", attrs: [{ key: "href", value: "/" }] })], ["注意書き", () => block("note", { attrs: [{ key: "type", value: "note" }], children: [text("内容を書きます。")] })],
      ["折りたたみ", () => block("details", { label: "見出し", children: [text("中身を書きます。")] })], ["目次", () => block("toc")], ["記事の一覧", () => block("posts")]]],
    ["フォーム", [["お問い合わせ", () => form1("お問い合わせ", "contact", [["お名前", "text"], ["メールアドレス", "email", true], ["内容", "textarea", true]])],
      ["申し込み", () => form1("申し込み", "apply", [["お名前", "text", true], ["メールアドレス", "email", true], ["希望日", "date"], ["人数", "number"], ["連絡事項", "textarea"]])],
      ["アンケート", () => form1("アンケート", "survey", [["満足度", "radio", true, "とても良い,良い,ふつう,良くない"], ["気に入ったところ", "checkbox", false, "内容,見た目,速さ"], ["ご意見", "textarea"]])], ["項目を 1 つ", () => entry("項目", "text")]]],
  ];
  const many = (attrs, ...children) => block("section", { attrs: Object.entries(attrs).map(([key, value]) => ({ key, value })), children });
  palette.push(["ひとまとまり", [
    ["呼びかけ", () => many({ bg: "accent", pad: "lg", align: "center" }, text("## はじめてみませんか"), text("ひとことの説明を書きます。"), block("button", { label: "くわしく見る", attrs: [{ key: "href", value: "/" }] }))],
    ["特徴 3 つ", () => many({ pad: "lg" }, text("## 特徴"), block("cards", { children: [card("特徴 1"), card("特徴 2"), card("特徴 3")] }))],
    ["画像と文章", () => block("columns", { children: [block("column", { children: [block("image", { attrs: [{ key: "src", value: "" }] })] }), block("column", { children: [text("## 見出し"), text("画像の説明や、伝えたいことを書きます。")] })] })],
    ["料金表", () => many({ pad: "md" }, text("## 料金"), text("| 内容 | 料金 |\n|---|---:|\n| 項目 A | 1,000 円 |\n| 項目 B | 2,000 円 |"))],
    ["よくある質問", () => many({ pad: "md" }, text("## よくある質問"), block("details", { label: "質問 1", children: [text("答えを書きます。")] }), block("details", { label: "質問 2", children: [text("答えを書きます。")] }))],
    ["新しい記事", () => many({ pad: "md" }, text("## お知らせ"), block("posts", { attrs: [{ key: "limit", value: "3" }] }))]]]);
  const known = new Set(["image", "gallery", "embed", "hero", "section", "columns", "column", "cards", "card", "spacer", "button", "note", "details", "toc", "posts", "form", "field"]);
  const extra = [...kinds.values()].filter((k) => !known.has(k.name)); // 拡張が加えたブロック
  if (extra.length) palette.push(["拡張", extra.map((k) => [k.title, () => block(k.name)])]);

  async function addImage() {
    const name = await klados.pickImage();
    if (name) add(block("image", { attrs: [{ key: "src", value: "media/" + name }] }));
  }
  function drawPalette() {
    const inside = selected !== null && kinds.get(get(selected).name);
    const child = inside && inside.child && kinds.get(inside.child);
    return el("div", { className: "be-palette" }, el("h2", { textContent: "ブロックを加える" }),
      el("p", { className: "meta", textContent: selected === null ? "ページの最後に入ります" : inside?.container ? `「${inside.title}」の中に入ります` : "選んでいるブロックの後ろに入ります" }),
      child ? el("button", { type: "button", textContent: `${child.title}を加える`, onclick: () => add(inside.child === "card" ? card("カード") : inside.child === "column" ? col("段") : block(inside.child)) }) : null,
      ...palette.map(([title, items]) => el("section", {}, el("h3", { textContent: title }),
        el("div", { className: "be-items" }, ...items.map(([name, make]) => el("button", { type: "button", className: "mini", textContent: name, onclick: () => (make === "image" ? addImage() : add(make())) }))))));
  }

  const labels = { left: "左", center: "中央", right: "右", none: "なし", sm: "小", md: "中", lg: "大", surface: "白", muted: "淡い灰色", accent: "基調の色", thumb: "枠つき（小）", frame: "枠つき", frameless: "枠なし", border: "細い線",
    note: "メモ", tip: "ヒント", important: "重要", warning: "警告", caution: "注意", primary: "塗り", secondary: "線だけ",
    text: "1 行の文", textarea: "長い文", email: "メールアドレス", tel: "電話番号", url: "URL", number: "数字", date: "日付", select: "一覧から選ぶ", radio: "1 つ選ぶ", checkbox: "チェック（いくつでも）" };
  let wait;
  const later = (fn) => { clearTimeout(wait); wait = setTimeout(fn, 350); };

  function field(title, input) { return el("label", { className: "be-field" }, el("span", { textContent: title }), input); }
  function drawAttrs(n, k) {
    n.attrs ||= [];
    const id = selected;
    const now = (name) => { const a = n.attrs.find((x) => x.key === name); return a ? (a.flag ? "true" : a.value) : ""; };
    const put = (a, value, soon = true) => {
      const list = get(id).attrs ||= [];
      const i = list.findIndex((x) => x.key === a.name);
      if (value === "" || value === "false" && a.kind === "bool") { if (i >= 0) list.splice(i, 1); }
      else {
        const v = a.kind === "bool" ? { key: a.name, value: "", flag: true } : { key: a.name, value };
        if (i >= 0) list[i] = v; else list.push(v);
      }
      if (soon) changed(id); else later(() => changed(id, { panel: false }));
    };
    const out = [];
    if (k.label) {
      const x = el("input", { type: "text", value: n.label || "", autocomplete: "off" });
      x.addEventListener("input", () => { get(id).label = x.value; later(() => changed(id, { panel: false })); });
      out.push(field(k.label, x));
    }
    for (const a of k.attrs) {
      if (n.name === "field" && a.name === "options" && !/^(select|radio|checkbox)$/.test(now("type")) || n.name === "field" && a.name === "rows" && now("type") !== "textarea") continue; // 種類に合わない設定は出さない
      if (n.name === "note" && a.name === "title" && !now("title")) continue; // ラベルと同じ役目なので出さない
      if (a.kind === "enum") {
        const x = el("select", {}, ...(a.default ? [] : [el("option", { value: "", textContent: "指定しない" })]), ...a.values.map((v) => el("option", { value: v, textContent: labels[v] || v })));
        x.value = now(a.name) || a.default;
        x.addEventListener("change", () => put(a, x.value));
        out.push(field(a.title, x));
      } else if (a.kind === "bool") {
        const x = el("input", { type: "checkbox", checked: now(a.name) === "true" });
        x.addEventListener("change", () => put(a, String(x.checked)));
        out.push(el("label", { className: "be-check" }, x, el("span", { textContent: a.title })));
      } else if (a.kind === "src" && n.name !== "embed") {
        const v = now(a.name);
        const url = v.startsWith("media/") ? "/media/" + encodeURIComponent(v.slice(6)) : v;
        out.push(el("div", { className: "be-field" }, el("span", { textContent: a.title }), v ? el("img", { src: url, alt: "" }) : null,
          el("div", { className: "be-row" }, el("button", { type: "button", className: "secondary", textContent: v ? "選び直す" : "画像を選ぶ", onclick: async () => { const m = await klados.pickImage(); if (m) put(a, "media/" + m); } }),
            v && !a.required ? el("button", { type: "button", className: "secondary", textContent: "外す", onclick: () => put(a, "") }) : null)));
      } else {
        const x = el("input", { type: a.kind === "int" ? "number" : "text", value: now(a.name), autocomplete: "off", placeholder: a.default || (a.kind === "href" ? "/ページ名 か https://…" : "") });
        if (a.kind === "int" && (a.min || a.max)) { x.min = a.min; x.max = a.max; }
        x.setAttribute("data-1p-ignore", "");
        x.addEventListener("input", () => put(a, x.value.trim(), false));
        out.push(field(a.title, x));
      }
    }
    return out;
  }
  function drawMeta() {
    const m = doc.meta;
    const input = (key, title, max) => {
      const x = el("input", { type: "text", value: m[key], maxLength: max, autocomplete: "off" });
      x.setAttribute("data-1p-ignore", "");
      x.addEventListener("input", () => { doc.meta[key] = x.value; later(() => changed(selected, { panel: false })); });
      return field(title, x);
    };
    const check = (key, title) => {
      const x = el("input", { type: "checkbox", checked: m[key] });
      x.addEventListener("change", () => { doc.meta[key] = x.checked; changed(); });
      return el("label", { className: "be-check" }, x, el("span", { textContent: title }));
    };
    return el("section", { className: "be-meta" }, el("h2", { textContent: "ページの設定" }), input("title", "題", 200), input("description", "説明（共有や一覧に出ます）", 300),
      check("landing", "全幅で見せる（題や目次を出さない）"), check("draft", "下書きにする"));
  }
  function drawSide() {
    canvas.classList.toggle("is-landing", !!doc.meta.landing);
    if (selected === null) { side.replaceChildren(drawPalette(), drawMeta()); return; }
    const n = get(selected), k = kindOf(n);
    // 外側の部品をたどって選べるようにする
    const trail = el("nav", { className: "be-trail" }, el("button", { type: "button", className: "link", textContent: "ページ", onclick: () => select(null) }));
    const ids = [];
    for (let id = selected; id !== ""; id = parentOf(id)) ids.unshift(id);
    for (const id of ids) trail.append(" › ", id === selected ? el("strong", { textContent: titleOf(get(id)) }) : el("button", { type: "button", className: "link", textContent: titleOf(get(id)), onclick: () => select(id) }));
    const body = k ? drawAttrs(n, k) : [el("button", { type: "button", textContent: "文章を書き直す", onclick: () => editText(selected) }), el("p", { className: "meta", textContent: "文章をダブルクリックしても直せます。" })];
    if (k?.unknown) body.push(el("p", { className: "error", textContent: "このサーバーには無いブロックです。内容は残しますが、設定はできません。" }));
    side.replaceChildren(el("section", { className: "be-settings" }, trail, ...body), drawPalette());
  }

  // ---- 全体の操作 ----
  canvas.addEventListener("click", (e) => {
    if (e.target.closest(".be-tools, .be-writing")) return;
    e.preventDefault(); // リンクで移動しない
    if (editing) finishText();
    const t = e.target.closest("[data-id]");
    const id = t ? t.dataset.id : null;
    if (id === null || get(id)) select(id);
  });
  canvas.addEventListener("dblclick", (e) => {
    const t = e.target.closest(".be-text");
    if (t && !e.target.closest(".be-tools, .be-writing")) editText(t.dataset.id);
  });
  addEventListener("resize", () => { if (!editing) mark(); });
  canvas.addEventListener("load", () => { if (!editing) mark(); }, true); // 画像が読み込まれると位置がずれる
  addEventListener("keydown", (e) => {
    const typing = e.target.closest?.("input, textarea, select, dialog");
    const mod = e.ctrlKey || e.metaKey, key = e.key.toLowerCase();
    if (mod && key === "s") { e.preventDefault(); finishText(); save(); return; }
    if (typing) return;
    if (mod && key === "z") { e.preventDefault(); e.shiftKey ? travel(future, past) : travel(past, future); return; }
    if (mod && key === "y") { e.preventDefault(); travel(future, past); return; }
    if (selected === null) return;
    if (e.key === "Escape") select(parentOf(selected) || null);
    if (e.key === "Delete" || e.key === "Backspace") { e.preventDefault(); remove(); }
    if (e.key === "Enter" && !get(selected).name && !e.target.closest("button, a")) { e.preventDefault(); editText(selected); }
  });
  form.querySelector("[data-be=undo]").addEventListener("click", () => travel(past, future));
  form.querySelector("[data-be=redo]").addEventListener("click", () => travel(future, past));
  form.querySelector("[data-be=phone]").addEventListener("click", (e) => {
    const on = form.classList.toggle("phone");
    e.currentTarget.setAttribute("aria-pressed", String(on));
    mark();
  });

  // 送る前に、最後の変更まで反映した本文を受け取る
  async function save() {
    finishText();
    clearTimeout(wait);
    await changed(selected, { record: false, panel: false });
    if (JSON.stringify(before) !== JSON.stringify(state()) || status.textContent === "サーバーに接続できません") return;
    form.elements.source.value = doc.source;
    dirty = false;
    form.submit();
  }
  form.addEventListener("submit", (e) => { e.preventDefault(); save(); });
  form.addEventListener("keydown", (e) => { if (e.key === "Enter" && e.target.matches("input")) e.preventDefault(); });
  addEventListener("beforeunload", (e) => { if (dirty || editing) e.preventDefault(); });
  draw();
})();
