package render

import (
	"html/template"
	"regexp"
	"strings"

	"github.com/albardoo02/klados/internal/markup"
)

// RenderEditing はブロックの編集画面用に描画する。ids に入れた印を、対応する部分の要素に data-id として付ける。
// 表示に使う HTML と同じものから作るので、編集画面の見た目は実際のページと同じになる。
func (r *Renderer) RenderEditing(doc *markup.Document, links Links, ids map[markup.Node]string) Result {
	return r.render(doc, links, ids)
}

var firstTagRe = regexp.MustCompile(`^\s*<[a-zA-Z][a-zA-Z0-9-]*`)

// mark は描画した 1 ブロック分の HTML に印を付ける
func (st *state) mark(n markup.Node, html string) string {
	id, ok := st.marks[n]
	if !ok {
		return html
	}
	attr := ` data-id="` + template.HTMLEscapeString(id) + `"`
	d, isBlock := n.(*markup.Directive)
	if !isBlock {
		return `<div class="be-text"` + attr + `>` + html + "</div>\n"
	}
	if strings.TrimSpace(html) == "" {
		return `<div class="be-missing"` + attr + `>` + template.HTMLEscapeString(st.r.BlockTitle(d.Name)) + "：右の設定で内容を決めてください</div>\n"
	}
	if loc := firstTagRe.FindStringIndex(html); loc != nil {
		return html[:loc[1]] + attr + html[loc[1]:]
	}
	return `<div` + attr + `>` + html + "</div>\n"
}

// BlockTitle はブロックの表示名を返す
func (r *Renderer) BlockTitle(name string) string {
	if b, ok := r.blocks[name]; ok && b.Title != "" {
		return b.Title
	}
	return name
}

// 組み込みのブロックの、編集画面での説明
var builtinHelp = map[string]struct {
	title, label, child, parent string
	attrs                       map[string]string
}{
	"section": {title: "セクション", attrs: map[string]string{"bg": "背景", "pad": "余白", "align": "文字の寄せ"}},
	"columns": {title: "段組み", child: "column", attrs: map[string]string{"ratio": "幅の比"}},
	"column":  {title: "段", parent: "columns"},
	"hero":    {title: "表紙", attrs: map[string]string{"image": "背景の画像", "height": "高さ", "align": "文字の寄せ"}},
	"cards":   {title: "カード一覧", child: "card", attrs: map[string]string{"cols": "列の数"}},
	"card":    {title: "カード", label: "題", parent: "cards", attrs: map[string]string{"image": "画像", "href": "リンク先"}},
	"gallery": {title: "ギャラリー", attrs: map[string]string{"cols": "列の数"}},
	"image": {title: "画像", label: "説明文", attrs: map[string]string{"src": "画像", "alt": "代わりの文（読み上げ用）", "align": "位置", "width": "幅（px）",
		"height": "高さ（px）", "frame": "枠", "link": "リンク先"}},
	"note":    {title: "注意書き", label: "題", attrs: map[string]string{"type": "種類", "title": "題（上と同じ）"}},
	"details": {title: "折りたたみ", label: "見出し", attrs: map[string]string{"open": "最初から開く"}},
	"toc":     {title: "目次", attrs: map[string]string{"depth": "見出しの深さ"}},
	"spacer":  {title: "余白", attrs: map[string]string{"size": "大きさ"}},
	"button":  {title: "ボタン", label: "文字", attrs: map[string]string{"href": "リンク先", "style": "見た目"}},
	"embed":   {title: "動画（YouTube）", label: "題", attrs: map[string]string{"src": "動画の URL"}},
}

func describeBuiltins(r *Renderer) {
	for name, h := range builtinHelp {
		b := r.blocks[name]
		b.Title, b.LabelHint, b.Child, b.Parent = h.title, h.label, h.child, h.parent
		attrs := append(Schema(nil), b.Attrs...) // 画像の定義は文中の :image と共有しているので写す
		for i := range attrs {
			attrs[i].Title = h.attrs[attrs[i].Name]
		}
		b.Attrs = attrs
	}
}
