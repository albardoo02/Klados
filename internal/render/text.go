package render

import (
	"bytes"
	"html/template"
	"regexp"
	"strings"
	"unicode"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// ---- 日本語の中の強調 ----

// scanDelimiter は CommonMark の規則に加え、日本語・中国語・韓国語の文字に接した記号でも強調を開閉できるようにする。
// 元の規則では、空白で区切らない文章の「は**「強調」**と」が強調にならないため。
func scanDelimiter(line []byte, before rune, minimum int, p parser.DelimiterProcessor) *parser.Delimiter {
	d := parser.ScanDelimiter(line, before, minimum, p)
	if d == nil || d.Char == '_' {
		return d
	}
	after := ' '
	if d.OriginalLength < len(line) {
		after = util.ToRune(line, d.OriginalLength)
	}
	if !util.IsSpaceRune(after) && isCJK(before) {
		d.CanOpen = true
	}
	if !util.IsSpaceRune(before) && isCJK(after) {
		d.CanClose = true
	}
	return d
}

func isCJK(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul, unicode.Bopomofo) ||
		r >= 0x3000 && r <= 0x303F || // 、。「」など
		r >= 0xFF00 && r <= 0xFFEF // 全角の記号
}

type emphasisDelimiter struct{}

func (emphasisDelimiter) IsDelimiter(b byte) bool                   { return b == '*' || b == '_' }
func (emphasisDelimiter) CanOpenCloser(o, c *parser.Delimiter) bool { return o.Char == c.Char }
func (emphasisDelimiter) OnMatch(n int) ast.Node                    { return ast.NewEmphasis(n) }

type emphasisParser struct{}

func (emphasisParser) Trigger() []byte { return []byte{'*', '_'} }

func (emphasisParser) Parse(_ ast.Node, block text.Reader, pc parser.Context) ast.Node {
	before := block.PrecendingCharacter()
	line, segment := block.PeekLine()
	d := scanDelimiter(line, before, 1, emphasisDelimiter{})
	if d == nil {
		return nil
	}
	d.Segment = segment.WithStop(segment.Start + d.OriginalLength)
	block.Advance(d.OriginalLength)
	pc.PushDelimiter(d)
	return d
}

// ---- HTML に無いタグ ----

var tagNameRe = regexp.MustCompile(`^</?([a-zA-Z][a-zA-Z0-9-]*)`)

var htmlTags = func() map[string]bool {
	m := map[string]bool{}
	for _, t := range strings.Fields(`a abbr acronym address applet area article aside audio b base basefont bdi bdo bgsound big blink
		blockquote body br button canvas caption center cite code col colgroup command content data datalist dd del details dfn dialog
		dir div dl dt element em embed fieldset figcaption figure font footer form frame frameset h1 h2 h3 h4 h5 h6 head header hgroup
		hr html i iframe image img input ins isindex kbd keygen label legend li link listing main map mark marquee math menu menuitem
		meta meter multicol nav nextid nobr noembed noframes noscript object ol optgroup option output p param picture plaintext portal
		pre progress q rb rp rt rtc ruby s samp script search section select shadow slot small source spacer span strike strong style
		sub summary sup svg table tbody td template textarea tfoot th thead time title tr track tt u ul var video wbr xmp`) {
		m[t] = true
	}
	return m
}()

// isPlaceholder は <player> のような、HTML のタグではない書き方かを返す
func isPlaceholder(raw []byte) bool {
	m := tagNameRe.FindSubmatch(raw)
	return m != nil && !htmlTags[strings.ToLower(string(m[1]))]
}

// rawHTML は HTML に無いタグを文字のまま出す。黙って消えると /msg <player> のような説明が欠けるため。
func (inlineRenderer) rawHTML(w util.BufWriter, src []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if entering {
		var b bytes.Buffer
		segs := node.(*ast.RawHTML).Segments
		for i := 0; i < segs.Len(); i++ {
			seg := segs.At(i)
			b.Write(seg.Value(src))
		}
		if isPlaceholder(b.Bytes()) {
			_, _ = w.Write(util.EscapeHTML(b.Bytes()))
		} else {
			_, _ = w.Write(b.Bytes())
		}
	}
	return ast.WalkSkipChildren, nil
}

// ---- ラベルの中の Markdown ----

const maxLabelDepth = 8

// renderLabel は文中のブロックのラベルを Markdown として描画し、HTML と文字だけを返す
func (st *state) renderLabel(label string, depth int) (template.HTML, string) {
	plain := template.HTML(template.HTMLEscapeString(label))
	if depth > maxLabelDepth {
		return plain, label
	}
	src := []byte(label)
	root := st.r.md.Parser().Parse(text.NewReader(src))
	p, ok := root.FirstChild().(*ast.Paragraph)
	if !ok || p.NextSibling() != nil {
		return plain, label // 「# 1」のように、文中の文字ではなくブロックに見えるもの
	}
	st.resolveNodes(p, depth+1)
	var b bytes.Buffer
	for c := p.FirstChild(); c != nil; c = c.NextSibling() {
		if err := st.r.md.Renderer().Render(&b, src, c); err != nil {
			return plain, label
		}
	}
	return template.HTML(st.r.policy.SanitizeBytes(b.Bytes())), plainText(p, src)
}
