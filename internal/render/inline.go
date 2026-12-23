package render

import (
	"bytes"
	"html/template"
	"regexp"

	"github.com/albardoo02/klados/internal/markup"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// ---- AST ノード ----

// WikiLink は [[対象|表示名]]
type WikiLink struct {
	ast.BaseInline
	Target   string // ページ名（# より前）
	Fragment string // # より後
	Label    string
	Href     string // 描画前に解決する
	Exists   bool
}

// Mark は ==強調==
type Mark struct{ ast.BaseInline }

// TextDirective は :name[内容]{属性}
type TextDirective struct {
	ast.BaseInline
	Name  string
	Label string
	Attrs markup.Attrs
	Raw   string
	// 定義の Markup が true のとき、描画の前に入れる
	HTML  template.HTML
	Plain string
}

// Alert は GitHub 式の注意書き（> [!NOTE]）
type Alert struct {
	ast.BaseBlock
	AlertType string
}

var (
	KindWikiLink      = ast.NewNodeKind("WikiLink")
	KindMark          = ast.NewNodeKind("Mark")
	KindTextDirective = ast.NewNodeKind("TextDirective")
	KindAlert         = ast.NewNodeKind("Alert")
)

func (n *WikiLink) Kind() ast.NodeKind      { return KindWikiLink }
func (n *Mark) Kind() ast.NodeKind          { return KindMark }
func (n *TextDirective) Kind() ast.NodeKind { return KindTextDirective }
func (n *Alert) Kind() ast.NodeKind         { return KindAlert }

func (n *WikiLink) Dump(src []byte, level int)      { ast.DumpHelper(n, src, level, nil, nil) }
func (n *Mark) Dump(src []byte, level int)          { ast.DumpHelper(n, src, level, nil, nil) }
func (n *TextDirective) Dump(src []byte, level int) { ast.DumpHelper(n, src, level, nil, nil) }
func (n *Alert) Dump(src []byte, level int)         { ast.DumpHelper(n, src, level, nil, nil) }

// ---- パーサ ----

type wikiLinkParser struct{}

func (wikiLinkParser) Trigger() []byte { return []byte{'['} }

func (wikiLinkParser) Parse(_ ast.Node, block text.Reader, _ parser.Context) ast.Node {
	line, _ := block.PeekLine()
	if !bytes.HasPrefix(line, []byte("[[")) {
		return nil
	}
	end := bytes.Index(line[2:], []byte("]]"))
	if end <= 0 {
		return nil
	}
	inner := line[2 : 2+end]
	if bytes.ContainsAny(inner, "[]\n") {
		return nil
	}
	target, label := string(inner), ""
	if i := bytes.IndexByte(inner, '|'); i >= 0 {
		// 表の中では | がセルの区切りになるので、\| とも書ける（GitHub の Wiki などと同じ）
		target, label = string(bytes.TrimSuffix(inner[:i], []byte(`\`))), string(inner[i+1:])
	}
	n := &WikiLink{Target: target, Label: label}
	if i := bytes.IndexByte([]byte(target), '#'); i >= 0 {
		n.Target, n.Fragment = target[:i], target[i+1:]
	}
	if n.Target == "" && n.Fragment == "" {
		return nil
	}
	if n.Label == "" {
		n.Label = target
	}
	block.Advance(end + 4)
	return n
}

type markDelimiter struct{}

func (markDelimiter) IsDelimiter(b byte) bool { return b == '=' }
func (markDelimiter) CanOpenCloser(o, c *parser.Delimiter) bool {
	return o.Char == c.Char
}
func (markDelimiter) OnMatch(int) ast.Node { return &Mark{} }

type markParser struct{}

func (markParser) Trigger() []byte { return []byte{'='} }

func (markParser) Parse(_ ast.Node, block text.Reader, pc parser.Context) ast.Node {
	before := block.PrecendingCharacter()
	line, segment := block.PeekLine()
	d := scanDelimiter(line, before, 2, markDelimiter{})
	if d == nil || d.OriginalLength != 2 || before == '=' {
		return nil
	}
	d.Segment = segment.WithStop(segment.Start + d.OriginalLength)
	block.Advance(d.OriginalLength)
	pc.PushDelimiter(d)
	return d
}

var textDirectiveNameRe = regexp.MustCompile(`^:([a-zA-Z][a-zA-Z0-9_-]*)\[`)

type textDirectiveParser struct{}

func (textDirectiveParser) Trigger() []byte { return []byte{':'} }

func (textDirectiveParser) Parse(_ ast.Node, block text.Reader, _ parser.Context) ast.Node {
	before := block.PrecendingCharacter()
	if before == ':' || util.IsAlphaNumeric(byte(before)) && before < 0x80 {
		return nil
	}
	line, _ := block.PeekLine()
	m := textDirectiveNameRe.FindSubmatch(line)
	if m == nil {
		return nil
	}
	pos := len(m[0]) - 1
	end := matchBracket(line[pos:])
	if end < 0 {
		return nil
	}
	n := &TextDirective{Name: string(m[1]), Label: unescapeLabel(string(line[pos+1 : pos+end]))}
	pos += end + 1
	if pos < len(line) && line[pos] == '{' {
		attrs, used, err := markup.ParseAttrs(string(line[pos:]))
		if err != nil {
			return nil
		}
		n.Attrs = attrs
		pos += used
	}
	n.Raw = string(line[:pos])
	block.Advance(pos)
	return n
}

func matchBracket(s []byte) int {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 {
				return i
			}
		case '\n':
			return -1
		}
	}
	return -1
}

func unescapeLabel(s string) string {
	var b []byte
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) && (s[i+1] == '[' || s[i+1] == ']' || s[i+1] == '\\') {
			i++
		}
		b = append(b, s[i])
	}
	return string(b)
}

// ---- GitHub 式の注意書き ----

var alertRe = regexp.MustCompile(`^\[!(NOTE|TIP|IMPORTANT|WARNING|CAUTION)\][ \t]*$`)

type alertTransformer struct{}

func (alertTransformer) Transform(doc *ast.Document, reader text.Reader, _ parser.Context) {
	src := reader.Source()
	var quotes []*ast.Blockquote
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if q, ok := n.(*ast.Blockquote); ok && entering {
			quotes = append(quotes, q)
		}
		return ast.WalkContinue, nil
	})
	for _, q := range quotes {
		p, ok := q.FirstChild().(*ast.Paragraph)
		if !ok || p.Lines().Len() == 0 {
			continue
		}
		first := p.Lines().At(0)
		m := alertRe.FindSubmatch(bytes.TrimRight(first.Value(src), "\r\n"))
		if m == nil {
			continue
		}
		// 1 行目（[!NOTE] と改行）にあたるインラインを取り除く
		for c := p.FirstChild(); c != nil; {
			t, ok := c.(*ast.Text)
			if !ok || t.Segment.Start >= first.Stop {
				break
			}
			next := c.NextSibling()
			p.RemoveChild(p, c)
			c = next
		}
		if p.ChildCount() == 0 {
			q.RemoveChild(q, p)
		}
		alert := &Alert{AlertType: string(bytes.ToLower(m[1]))}
		for c := q.FirstChild(); c != nil; {
			next := c.NextSibling()
			alert.AppendChild(alert, c)
			c = next
		}
		q.Parent().ReplaceChild(q.Parent(), q, alert)
	}
}

// ---- 描画 ----

type inlineRenderer struct{ r *Renderer }

func (ir inlineRenderer) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	reg.Register(KindWikiLink, ir.wikiLink)
	reg.Register(KindMark, ir.mark)
	reg.Register(KindTextDirective, ir.textDirective)
	reg.Register(KindAlert, ir.alert)
	reg.Register(ast.KindRawHTML, ir.rawHTML)
}

func (ir inlineRenderer) wikiLink(w util.BufWriter, _ []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	n := node.(*WikiLink)
	class := "wikilink"
	if !n.Exists {
		class += " wikilink-new"
	}
	_, _ = w.WriteString(`<a class="` + class + `" href="`)
	_, _ = w.Write(util.EscapeHTML([]byte(n.Href)))
	_, _ = w.WriteString(`">`)
	_, _ = w.Write(util.EscapeHTML([]byte(n.Label)))
	_, _ = w.WriteString(`</a>`)
	return ast.WalkSkipChildren, nil
}

func (inlineRenderer) mark(w util.BufWriter, _ []byte, _ ast.Node, entering bool) (ast.WalkStatus, error) {
	if entering {
		_, _ = w.WriteString("<mark>")
	} else {
		_, _ = w.WriteString("</mark>")
	}
	return ast.WalkContinue, nil
}

func (ir inlineRenderer) textDirective(w util.BufWriter, _ []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	n := node.(*TextDirective)
	html, ok := ir.r.renderInline(n)
	if !ok {
		html = `<span class="k-unknown">` + string(util.EscapeHTML([]byte(n.Raw))) + `</span>`
	}
	_, _ = w.WriteString(html)
	return ast.WalkSkipChildren, nil
}

var alertTitles = map[string]string{
	"note": "メモ", "tip": "ヒント", "important": "重要", "warning": "警告", "caution": "注意",
}

func (inlineRenderer) alert(w util.BufWriter, _ []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	n := node.(*Alert)
	if entering {
		_, _ = w.WriteString(`<div class="k-note k-note-` + n.AlertType + `"><p class="k-note-title">` + alertTitles[n.AlertType] + "</p>\n")
	} else {
		_, _ = w.WriteString("</div>\n")
	}
	return ast.WalkContinue, nil
}

type extension struct{ r *Renderer }

func (e extension) Extend(m goldmark.Markdown) {
	m.Parser().AddOptions(
		parser.WithInlineParsers(
			util.Prioritized(wikiLinkParser{}, 199),
			util.Prioritized(emphasisParser{}, 499), // 標準の強調（500）より先
			util.Prioritized(markParser{}, 500),
			util.Prioritized(textDirectiveParser{}, 500),
		),
		parser.WithASTTransformers(util.Prioritized(alertTransformer{}, 100)),
	)
	m.Renderer().AddOptions(renderer.WithNodeRenderers(util.Prioritized(inlineRenderer{e.r}, 500)))
}
