// Package render はページの木構造（markup.Document）を HTML にする。
//
// Markdown 断片は goldmark で描画してから許可リストでサニタイズし、
// ブロックディレクティブは登録されたブロック定義（blocks.go）が描画する。
package render

import (
	"bytes"
	"fmt"
	"html/template"
	"net/url"
	"strings"
	"unicode"

	"github.com/albardoo02/klados/internal/markup"
	"github.com/microcosm-cc/bluemonday"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	gext "github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	ghtml "github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/text"
)

// Links は Wiki リンクの対象を URL に解決する
type Links interface {
	// Resolve はページ名から URL と、ページが存在するかを返す
	Resolve(target string) (href string, exists bool)
}

// Options は描画の設定
type Options struct {
	Links Links
	// MediaURL はメディアライブラリの名前（media/ の後ろ）から URL を作る
	MediaURL func(name string) string
}

// Heading は目次用の見出し
type Heading struct {
	Level int
	ID    string
	Text  string
}

// Result は描画結果
type Result struct {
	HTML     template.HTML
	Issues   []markup.Issue
	Links    []string // Wiki リンクの対象（被リンクの計算に使う）
	Headings []Heading
}

// Renderer はページを HTML にする。複数の goroutine から同時に使える。
type Renderer struct {
	opts   Options
	md     goldmark.Markdown
	policy *bluemonday.Policy
	blocks map[string]*Block
	inline map[string]*InlineBlock
}

// New は組み込みのブロックを登録した Renderer を作る
func New(opts Options) *Renderer {
	if opts.Links == nil {
		opts.Links = defaultLinks{}
	}
	if opts.MediaURL == nil {
		opts.MediaURL = func(name string) string { return "/media/" + escapePath(name) }
	}
	r := &Renderer{opts: opts, policy: newPolicy(), blocks: map[string]*Block{}, inline: map[string]*InlineBlock{}}
	r.md = goldmark.New(
		goldmark.WithExtensions(gext.GFM, gext.Footnote, extension{r}),
		goldmark.WithParserOptions(parser.WithAutoHeadingID()),
		goldmark.WithRendererOptions(ghtml.WithUnsafe()),
	)
	registerBuiltins(r)
	describeBuiltins(r)
	registerForms(r)
	return r
}

type defaultLinks struct{}

func (defaultLinks) Resolve(target string) (string, bool) { return "/wiki/" + escapePath(target), true }

// state は 1 回の描画の作業領域
type state struct {
	r        *Renderer
	marks    map[markup.Node]string // 編集画面で部品に付ける印。普段は nil
	links    Links
	ids      *headingIDs
	parsed   map[*markup.Markdown]ast.Node
	issues   []markup.Issue
	targets  []string
	seen     map[string]bool
	headings []Heading
}

// Render はページを描画する
func (r *Renderer) Render(doc *markup.Document) Result { return r.RenderWith(doc, r.opts.Links) }

// RenderWith は Wiki リンクの解決方法を指定して描画する（保存中のトランザクションから引くときなど）
func (r *Renderer) RenderWith(doc *markup.Document, links Links) Result {
	return r.render(doc, links, nil)
}

func (r *Renderer) render(doc *markup.Document, links Links, marks map[markup.Node]string) Result {
	if links == nil {
		links = r.opts.Links
	}
	st := &state{marks: marks, r: r, links: links, ids: newHeadingIDs(), parsed: map[*markup.Markdown]ast.Node{}, seen: map[string]bool{}}
	// 1 周目: Markdown を解析し、見出しとリンクを集める（目次ブロックが全体の見出しを使うため）
	st.prepare(doc.Body)
	// 2 周目: 描画
	var b strings.Builder
	st.renderNodes(&b, doc.Body)
	return Result{HTML: template.HTML(b.String()), Issues: st.issues, Links: st.targets, Headings: st.headings}
}

func (st *state) prepare(nodes []markup.Node) {
	for _, n := range nodes {
		switch t := n.(type) {
		case *markup.Markdown:
			src := []byte(t.Source)
			ctx := parser.NewContext(parser.WithIDs(st.ids))
			root := st.r.md.Parser().Parse(text.NewReader(src), parser.WithContext(ctx))
			st.resolveNodes(root, 0)
			_ = ast.Walk(root, func(an ast.Node, entering bool) (ast.WalkStatus, error) {
				if v, ok := an.(*ast.Heading); ok && entering {
					id, _ := v.AttributeString("id")
					idStr, _ := id.([]byte)
					st.headings = append(st.headings, Heading{Level: v.Level, ID: string(idStr), Text: plainText(v, src)})
				}
				return ast.WalkContinue, nil
			})
			st.parsed[t] = root
		case *markup.Directive:
			st.prepare(t.Children)
		}
	}
}

// resolveNodes はリンク先と、文中のブロックのラベルを描画の前に決める
func (st *state) resolveNodes(root ast.Node, depth int) {
	_ = ast.Walk(root, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch v := n.(type) {
		case *WikiLink:
			st.resolve(v)
		case *ast.Image:
			v.Destination = st.r.mediaDest(v.Destination)
		case *ast.Link:
			v.Destination = st.r.mediaDest(v.Destination)
		case *TextDirective:
			if b, ok := st.r.inline[v.Name]; ok && b.Markup {
				v.HTML, v.Plain = st.renderLabel(v.Label, depth)
			}
		}
		return ast.WalkContinue, nil
	})
}

func (st *state) resolve(l *WikiLink) {
	target := strings.TrimSpace(l.Target)
	frag := ""
	if l.Fragment != "" {
		frag = "#" + slugify(l.Fragment)
	}
	if target == "" {
		l.Href, l.Exists = frag, true
		return
	}
	href, exists := st.links.Resolve(target)
	l.Href, l.Exists = href+frag, exists
	if !st.seen[target] {
		st.seen[target] = true
		st.targets = append(st.targets, target)
	}
}

func (st *state) renderNodes(b *strings.Builder, nodes []markup.Node) {
	for _, n := range nodes {
		switch t := n.(type) {
		case *markup.Markdown:
			var buf bytes.Buffer
			if err := st.r.md.Renderer().Render(&buf, []byte(t.Source), st.parsed[t]); err != nil {
				st.issue(t.Line, "Markdown を描画できません: "+err.Error())
				continue
			}
			b.WriteString(st.mark(t, string(st.r.policy.SanitizeBytes(buf.Bytes()))))
		case *markup.Directive:
			var one strings.Builder
			st.renderDirective(&one, t)
			b.WriteString(st.mark(t, one.String()))
		}
	}
}

func (st *state) renderChildren(nodes []markup.Node) template.HTML {
	if st.marks != nil && len(nodes) == 0 {
		return `<div class="be-empty"></div>` // 編集画面で、空の入れ物にも置けるようにする
	}
	var b strings.Builder
	st.renderNodes(&b, nodes)
	return template.HTML(b.String())
}

func (st *state) issue(line int, msg string) {
	st.issues = append(st.issues, markup.Issue{Line: line, Message: msg})
}

// renderDirective はブロックを描画する。知らないブロックは中身を残したまま警告枠で囲む。
func (st *state) renderDirective(b *strings.Builder, d *markup.Directive) {
	blk, ok := st.r.blocks[d.Name]
	if !ok || blk.Container != d.Container {
		if ok {
			st.issue(d.Line, fmt.Sprintf("%s は%sとして書いてください", d.Name, map[bool]string{true: "コンテナ（:::）", false: "リーフ（::）"}[blk.Container]))
		} else {
			st.issue(d.Line, "知らないブロックです: "+d.Name)
		}
		b.WriteString(`<div class="k-unknown"><p class="k-unknown-title">`)
		b.WriteString(template.HTMLEscapeString(directiveHead(d)))
		b.WriteString("</p>\n")
		b.WriteString(string(st.renderChildren(d.Children)))
		b.WriteString("</div>\n")
		return
	}
	vals, errs := blk.Attrs.validate(d.Attrs)
	for _, e := range errs {
		st.issue(d.Line, d.Name+": "+e)
	}
	ctx := &Context{st: st, Directive: d, Attrs: vals}
	html, err := blk.Render(ctx)
	if err != nil {
		st.issue(d.Line, d.Name+": "+err.Error())
		return
	}
	b.WriteString(string(html))
	b.WriteByte('\n')
}

func (r *Renderer) renderInline(n *TextDirective) (string, bool) {
	blk, ok := r.inline[n.Name]
	if !ok {
		return "", false
	}
	vals, errs := blk.Attrs.validate(n.Attrs)
	if len(errs) > 0 {
		return "", false
	}
	label := n.Label
	if blk.Markup {
		label = string(n.HTML)
	}
	html, err := blk.Render(label, vals, r)
	if err != nil {
		return "", false
	}
	return string(html), true
}

func directiveHead(d *markup.Directive) string {
	colons := "::"
	if d.Container {
		colons = ":::"
	}
	s := colons + d.Name
	if d.HasLabel {
		s += "[" + d.Label + "]"
	}
	return s + d.Attrs.String()
}

// mediaDest は Markdown の画像・リンク先の media/<name> をメディアの URL にする
func (r *Renderer) mediaDest(dest []byte) []byte {
	s := string(dest)
	if !strings.HasPrefix(s, "media/") {
		return dest
	}
	name, err := url.PathUnescape(strings.TrimPrefix(s, "media/"))
	if err != nil {
		return dest
	}
	return []byte(r.opts.MediaURL(name))
}

// plainText は見出しなどの文字だけを取り出す
func plainText(n ast.Node, src []byte) string {
	var b strings.Builder
	_ = ast.Walk(n, func(c ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch t := c.(type) {
		case *ast.Text:
			b.Write(t.Segment.Value(src))
		case *ast.String:
			b.Write(t.Value)
		case *WikiLink:
			b.WriteString(t.Label)
		case *TextDirective:
			if t.Plain != "" {
				b.WriteString(t.Plain)
			} else {
				b.WriteString(t.Label)
			}
		}
		return ast.WalkContinue, nil
	})
	return b.String()
}

// headingIDs は見出しの id を作る。日本語の見出しもそのまま id にする。
type headingIDs struct{ used map[string]bool }

func newHeadingIDs() *headingIDs { return &headingIDs{used: map[string]bool{}} }

func (h *headingIDs) Generate(value []byte, _ ast.NodeKind) []byte {
	base := slugify(string(value))
	id := base
	for i := 1; h.used[id]; i++ {
		id = fmt.Sprintf("%s-%d", base, i)
	}
	h.used[id] = true
	return []byte(id)
}

func (h *headingIDs) Put(value []byte) { h.used[string(value)] = true }

// slugify は見出しの文字から id を作る（文字と数字は残し、空白は - にする）
func slugify(s string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		switch {
		case unicode.IsLetter(r) || unicode.IsNumber(r) || r == '_' || r == '-':
			b.WriteRune(r)
			dash = false
		case unicode.IsSpace(r):
			if !dash && b.Len() > 0 {
				b.WriteByte('-')
				dash = true
			}
		}
	}
	out := strings.TrimRight(b.String(), "-")
	if out == "" {
		return "section"
	}
	return out
}

func escapePath(p string) string {
	segs := strings.Split(p, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return strings.Join(segs, "/")
}
