// Package markup は Klados のページ記法（docs/syntax.md）を扱う。
//
// ページは Markdown の断片とブロックディレクティブからなる木構造として読み込む。
// Markdown の断片は元のテキストのまま保持するので、木構造を書き戻しても
// ディレクティブ以外の部分は 1 バイトも変わらない。
package markup

import (
	"regexp"
	"strings"
)

// Node は Markdown 断片（*Markdown）かブロックディレクティブ（*Directive）
type Node interface{ node() }

// Markdown はディレクティブを含まない Markdown のテキスト（行末の改行を含む）
type Markdown struct {
	Source string
	Line   int // 開始行（ファイル先頭から 1 始まり）
}

// Directive は ::name（リーフ）または :::name ... :::（コンテナ）
type Directive struct {
	Name      string
	Label     string
	HasLabel  bool
	Attrs     Attrs
	Container bool
	Children  []Node
	Line      int
	// Colons は読み込んだときのコロンの数。0 なら書き戻すときに入れ子の深さから決める
	Colons int
}

func (*Markdown) node()  {}
func (*Directive) node() {}

// Document は 1 ページ分の木構造
type Document struct {
	// Frontmatter は先頭の --- から --- まで（区切り行と直後の空行を含む）の元のテキスト
	Frontmatter string
	Body        []Node
}

// Issue は読み込み時に見つかった記法の誤り
type Issue struct {
	Line    int    `json:"line"`
	Message string `json:"message"`
}

var (
	nameRe   = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]*`)
	closerRe = regexp.MustCompile(`^(:{3,})[ \t]*$`)
)

// Parse はページのテキストを木構造にする。記法の誤りがあっても読み込みは止めず、
// 誤りを Issue として返す（閉じていないコンテナは文書末尾で閉じる）。
func Parse(src string) (*Document, []Issue) {
	doc := &Document{}
	body := src
	line := 1
	if fm, rest, ok := cutFrontmatter(src); ok {
		doc.Frontmatter = fm
		body = rest
		line += strings.Count(fm, "\n")
	}

	type frame struct {
		dir    *Directive
		colons int
		nodes  []Node
	}
	root := &frame{}
	stack := []*frame{root}
	var issues []Issue

	var pending strings.Builder
	pendingLine := line
	flush := func() {
		if pending.Len() > 0 {
			top := stack[len(stack)-1]
			top.nodes = append(top.nodes, &Markdown{Source: pending.String(), Line: pendingLine})
			pending.Reset()
		}
	}
	closeTop := func() {
		top := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		top.dir.Children = top.nodes
		parent := stack[len(stack)-1]
		parent.nodes = append(parent.nodes, top.dir)
	}
	addText := func(l string, n int) {
		if pending.Len() == 0 {
			pendingLine = n
		}
		pending.WriteString(l)
	}

	// コードブロックはそれを囲むコンテナの閉じ行で終わる（CommonMark の引用やリストと同じ扱い）。
	// コンテナの外のコードブロックの中は一切解釈しない。
	var fence fenceState
	fenceDepth := 0
	closesEnclosing := func(content string) bool {
		m := closerRe.FindStringSubmatch(content)
		if m == nil {
			return false
		}
		for i := fenceDepth; i > 0; i-- {
			if stack[i].colons == len(m[1]) {
				return true
			}
		}
		return false
	}
	for _, l := range splitLines(body) {
		n := line
		line++
		content := strings.TrimRight(l, "\r\n")
		if fence.open() && closesEnclosing(content) {
			fence = fenceState{}
		} else {
			wasOpen := fence.open()
			if fence.feed(l) {
				if !wasOpen {
					fenceDepth = len(stack) - 1
				}
				addText(l, n)
				continue
			}
		}

		if m := closerRe.FindStringSubmatch(content); m != nil {
			colons := len(m[1])
			idx := -1
			for i := len(stack) - 1; i > 0; i-- {
				if stack[i].colons == colons {
					idx = i
					break
				}
			}
			if idx < 0 {
				issues = append(issues, Issue{n, "対応するコンテナのない閉じ行です"})
				addText(l, n)
				continue
			}
			flush()
			for len(stack)-1 > idx {
				issues = append(issues, Issue{stack[len(stack)-1].dir.Line, ":::" + stack[len(stack)-1].dir.Name + " が閉じられていません"})
				closeTop()
			}
			closeTop()
			continue
		}

		if d, colons, ok := parseDirectiveLine(content); ok {
			d.Line, d.Colons = n, colons
			flush()
			if colons == 2 {
				top := stack[len(stack)-1]
				top.nodes = append(top.nodes, d)
			} else {
				d.Container = true
				stack = append(stack, &frame{dir: d, colons: colons})
			}
			continue
		} else if colons > 0 {
			issues = append(issues, Issue{n, "ディレクティブとして読めない行です（属性の書き方を確認してください）"})
		}
		addText(l, n)
	}
	flush()
	for len(stack) > 1 {
		issues = append(issues, Issue{stack[len(stack)-1].dir.Line, ":::" + stack[len(stack)-1].dir.Name + " が閉じられていません"})
		closeTop()
	}
	doc.Body = root.nodes
	return doc, issues
}

// parseDirectiveLine は行全体が ::name[label]{attrs} か :::name[label]{attrs} なら読み取る。
// ディレクティブらしい行（コロン 2 個以上 + 名前）だが読めなかったときは ok=false, colons>0 を返す。
func parseDirectiveLine(s string) (d *Directive, colons int, ok bool) {
	for colons < len(s) && s[colons] == ':' {
		colons++
	}
	if colons < 2 {
		return nil, 0, false
	}
	rest := s[colons:]
	name := nameRe.FindString(rest)
	if name == "" {
		return nil, 0, false
	}
	d = &Directive{Name: name}
	rest = rest[len(name):]
	if strings.HasPrefix(rest, "[") {
		end := matchBracket(rest)
		if end < 0 {
			return nil, colons, false
		}
		d.Label, d.HasLabel = unescapeLabel(rest[1:end]), true
		rest = rest[end+1:]
	}
	if strings.HasPrefix(rest, "{") {
		attrs, n, err := parseAttrs(rest)
		if err != nil {
			return nil, colons, false
		}
		d.Attrs = attrs
		rest = rest[n:]
	}
	if strings.TrimSpace(rest) != "" {
		return nil, colons, false
	}
	return d, colons, true
}

// matchBracket は s[0]=='[' に対応する ']' の位置を返す（入れ子と \ エスケープに対応）
func matchBracket(s string) int {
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
		}
	}
	return -1
}

func unescapeLabel(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) && (s[i+1] == '[' || s[i+1] == ']' || s[i+1] == '\\') {
			i++
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func escapeLabel(s string) string {
	return strings.NewReplacer(`\`, `\\`, `[`, `\[`, `]`, `\]`).Replace(s)
}

// fenceState はフェンスコードブロックの中かどうかを追う。中のディレクティブ風の行は解釈しない。
type fenceState struct {
	char byte
	n    int
}

func (f *fenceState) open() bool { return f.char != 0 }

// feed は行を受け取り、その行がコード（開き・閉じのフェンス行を含む）なら true を返す
func (f *fenceState) feed(line string) bool {
	trimmed := strings.TrimLeft(line, " ")
	indent := len(line) - len(trimmed)
	if f.char == 0 {
		if indent <= 3 && len(trimmed) >= 3 && (trimmed[0] == '`' || trimmed[0] == '~') {
			c := runLen(trimmed, trimmed[0])
			if c >= 3 && (trimmed[0] == '~' || !strings.Contains(trimmed[c:], "`")) {
				f.char, f.n = trimmed[0], c
				return true
			}
		}
		return false
	}
	if indent <= 3 {
		c := runLen(trimmed, f.char)
		if c >= f.n && strings.TrimSpace(trimmed[c:]) == "" {
			f.char = 0
		}
	}
	return true
}

func runLen(s string, c byte) int {
	n := 0
	for n < len(s) && s[n] == c {
		n++
	}
	return n
}

// splitLines は改行を残したまま行に分ける
func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	lines := strings.SplitAfter(s, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// cutFrontmatter は先頭の YAML frontmatter（区切り行と直後の空行を含む）を切り出す
func cutFrontmatter(src string) (fm, rest string, ok bool) {
	if !strings.HasPrefix(src, "---\n") {
		return "", src, false
	}
	i := strings.Index(src[len("---\n")-1:], "\n---\n")
	if i < 0 {
		return "", src, false
	}
	end := len("---\n") - 1 + i + len("\n---\n")
	for end < len(src) && src[end] == '\n' {
		end++
	}
	return src[:end], src[end:], true
}
