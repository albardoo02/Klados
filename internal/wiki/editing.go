package wiki

import (
	"context"
	"regexp"
	"strconv"
	"strings"

	"github.com/albardoo02/klados/internal/markup"
	"gopkg.in/yaml.v3"
)

// EditNode はブロックの編集画面で扱う 1 つの部品。Text か Name のどちらかを使う
type EditNode struct {
	Text string `json:"text,omitempty"` // Markdown の 1 段落など

	Name      string     `json:"name,omitempty"`
	Label     string     `json:"label,omitempty"`
	Attrs     []EditAttr `json:"attrs,omitempty"`
	Container bool       `json:"container,omitempty"`
	Children  []EditNode `json:"children,omitempty"`
}

// EditAttr はブロックの属性
type EditAttr struct {
	Key   string `json:"key"`
	Value string `json:"value"`
	Flag  bool   `json:"flag,omitempty"`
}

// EditMeta は編集画面で変えられるページの設定
type EditMeta struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	Draft       bool   `json:"draft"`
	Landing     bool   `json:"landing"`
}

// EditDoc はブロックの編集画面で扱うページ
type EditDoc struct {
	Head  string     `json:"head"` // frontmatter の元のテキスト
	Meta  EditMeta   `json:"meta"`
	Nodes []EditNode `json:"nodes"`
}

// EditView は編集画面に返す描画の結果
type EditView struct {
	EditDoc
	Source string         `json:"source"`
	HTML   string         `json:"html"`
	Issues []markup.Issue `json:"issues"`
}

// ParseEdit は本文を編集画面で扱う形にする
func ParseEdit(source string) (EditDoc, error) {
	doc, _ := markup.Parse(strings.ReplaceAll(source, "\r\n", "\n"))
	m, err := parseMeta(doc.Frontmatter)
	return EditDoc{
		Head: doc.Frontmatter, Nodes: editNodes(doc.Body),
		Meta: EditMeta{Title: m.Title, Description: m.Description, Draft: m.Draft, Landing: m.Layout == "landing"},
	}, err
}

func editNodes(nodes []markup.Node) []EditNode {
	out := []EditNode{}
	for _, n := range nodes {
		switch t := n.(type) {
		case *markup.Markdown:
			for _, p := range splitText(t.Source) {
				out = append(out, EditNode{Text: p})
			}
		case *markup.Directive:
			e := EditNode{Name: t.Name, Label: t.Label, Container: t.Container}
			for _, a := range t.Attrs {
				e.Attrs = append(e.Attrs, EditAttr{Key: a.Key, Value: a.Value, Flag: a.Flag})
			}
			if t.Container {
				e.Children = editNodes(t.Children)
			}
			out = append(out, e)
		}
	}
	return out
}

var (
	fenceRe    = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})")
	listRe     = regexp.MustCompile(`^ {0,3}(?:[-*+]|[0-9]{1,9}[.)])(?: |$)`)
	htmlOpenRe = regexp.MustCompile(`(?i)<(details|div|section|table|figure|ul|ol|blockquote|center|p)\b[^>]*>`)
	htmlEndRe  = regexp.MustCompile(`(?i)</(details|div|section|table|figure|ul|ol|blockquote|center|p)\s*>`)
)

// splitText は Markdown を段落などのまとまりに分ける。空行で分けるだけで中身は変えないので、
// 空行を挟んでつなぎ直せば、元と同じ意味の本文に戻る
func splitText(src string) []string {
	var out []string
	var cur []string
	fence := ""
	open := 0 // 閉じていない HTML の要素。<details> の中の空行では分けない
	flush := func() {
		for len(cur) > 0 && strings.TrimSpace(cur[len(cur)-1]) == "" {
			cur = cur[:len(cur)-1]
		}
		if len(cur) > 0 {
			out = append(out, strings.Join(cur, "\n"))
		}
		cur = nil
	}
	lines := strings.Split(src, "\n")
	for i, l := range lines {
		if fence != "" {
			cur = append(cur, l)
			if t := strings.TrimSpace(l); strings.HasPrefix(t, fence) && strings.Trim(t, fence[:1]) == "" {
				fence = ""
			}
			continue
		}
		if m := fenceRe.FindStringSubmatch(l); m != nil {
			fence = m[1]
			cur = append(cur, l)
			continue
		}
		if strings.TrimSpace(l) != "" {
			cur = append(cur, l)
			open = max(0, open+len(htmlOpenRe.FindAllString(l, -1))-len(htmlEndRe.FindAllString(l, -1)))
			continue
		}
		if len(cur) == 0 {
			continue
		}
		next := ""
		for _, n := range lines[i+1:] {
			if strings.TrimSpace(n) != "" {
				next = n
				break
			}
		}
		inList := listRe.MatchString(cur[0]) && (listRe.MatchString(next) || strings.HasPrefix(next, "  ") || strings.HasPrefix(next, "\t"))
		if open > 0 || inList || strings.HasPrefix(next, "    ") || strings.HasPrefix(next, "\t") {
			cur = append(cur, l)
			continue
		}
		flush()
	}
	flush()
	return out
}

// document は編集画面の内容を記法の木に戻す。ids には、部品の場所（"0.2.1" など）を入れて返す
func (d EditDoc) document(ids map[markup.Node]string) *markup.Document {
	return &markup.Document{Frontmatter: d.Head, Body: markupNodes(d.Nodes, "", ids)}
}

func markupNodes(nodes []EditNode, prefix string, ids map[markup.Node]string) []markup.Node {
	var out []markup.Node
	for i, e := range nodes {
		id := prefix + strconv.Itoa(i)
		var n markup.Node
		if e.Name == "" {
			n = &markup.Markdown{Source: strings.Trim(e.Text, "\n") + "\n"}
		} else {
			d := &markup.Directive{Name: e.Name, Label: strings.Join(strings.Fields(e.Label), " "), Container: e.Container}
			d.HasLabel = d.Label != ""
			for _, a := range e.Attrs {
				if a.Flag || a.Value != "" {
					d.Attrs = append(d.Attrs, markup.Attr{Key: a.Key, Value: strings.ReplaceAll(a.Value, "\n", " "), Flag: a.Flag})
				}
			}
			if e.Container {
				d.Children = markupNodes(e.Children, id+".", ids)
				d.Colons = colonsFor(d.Children)
			}
			n = d
		}
		if ids != nil {
			ids[n] = id
		}
		if len(out) > 0 { // 部品の間には必ず空行を入れる
			out = append(out, &markup.Markdown{Source: "\n"})
		}
		out = append(out, n)
	}
	return out
}

var colonLineRe = regexp.MustCompile(`(?m)^(:{3,})[ \t]*$`)

// colonsFor は入れ物を閉じるコロンの数を決める。中の入れ物より多くし、
// 文章に「:::」だけの行があっても、それが閉じる行と取り違えられないようにする
func colonsFor(children []markup.Node) int {
	n := 3
	for _, c := range children {
		switch t := c.(type) {
		case *markup.Directive:
			if t.Container {
				n = max(n, t.Colons+1)
			}
		case *markup.Markdown:
			for _, m := range colonLineRe.FindAllStringSubmatch(t.Source, -1) {
				n = max(n, len(m[1])+1)
			}
		}
	}
	return n
}

// Edit は編集画面の内容から、保存する本文と、印を付けた見た目を作る。
// 文章に書かれた空行やブロックの記法に合わせて、部品の分け方も直して返す
func (s *Service) Edit(ctx context.Context, d EditDoc) (*EditView, error) {
	head, err := d.head()
	if err != nil {
		return nil, err
	}
	d.Head = head
	source := d.document(nil).String()
	fresh, err := ParseEdit(source)
	if err != nil {
		return nil, err
	}
	source = fresh.document(nil).String()
	ids := map[markup.Node]string{}
	res := s.renderer.RenderEditing(fresh.document(ids), &links{ctx: ctx, q: s.db, cache: map[string]bool{}}, ids)
	html, err := s.Expand(ctx, res.HTML)
	if err != nil {
		return nil, err
	}
	// 誤りの行番号は、保存する本文のものを出す
	_, issues := s.Preview(ctx, source)
	return &EditView{EditDoc: fresh, Source: source, HTML: string(html), Issues: issues}, nil
}

// head はページの設定を frontmatter に反映する。変えていない項目と、知らない項目はそのまま残す
func (d EditDoc) head() (string, error) {
	old, err := parseMeta(d.Head)
	if err != nil {
		return "", err
	}
	d.Meta.Title, d.Meta.Description = strings.TrimSpace(d.Meta.Title), strings.Join(strings.Fields(d.Meta.Description), " ")
	if (EditMeta{Title: old.Title, Description: old.Description, Draft: old.Draft, Landing: old.Layout == "landing"}) == d.Meta {
		return d.Head, nil
	}
	body := strings.TrimSuffix(strings.TrimRight(d.Head, "\n"), "---")
	body = strings.TrimPrefix(body, "---\n")
	var root yaml.Node
	if strings.TrimSpace(body) != "" {
		if err := yaml.Unmarshal([]byte(body), &root); err != nil {
			return "", err
		}
	}
	if len(root.Content) == 0 {
		root = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}
	}
	m := root.Content[0]
	set := func(key, value, tag string) {
		for i := 0; i+1 < len(m.Content); i += 2 {
			if m.Content[i].Value != key {
				continue
			}
			if value == "" {
				m.Content = append(m.Content[:i], m.Content[i+2:]...)
			} else {
				v := m.Content[i+1]
				*v = yaml.Node{Kind: yaml.ScalarNode, Tag: tag, Value: value, LineComment: v.LineComment}
			}
			return
		}
		if value != "" {
			m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, &yaml.Node{Kind: yaml.ScalarNode, Tag: tag, Value: value})
		}
	}
	if d.Meta.Title != old.Title {
		set("title", d.Meta.Title, "!!str")
	}
	if d.Meta.Description != old.Description {
		set("description", d.Meta.Description, "!!str")
	}
	if d.Meta.Draft != old.Draft {
		set("draft", map[bool]string{true: "true"}[d.Meta.Draft], "!!bool")
	}
	if d.Meta.Landing != (old.Layout == "landing") {
		set("layout", map[bool]string{true: "landing"}[d.Meta.Landing], "!!str")
	}
	if len(m.Content) == 0 {
		return "", nil
	}
	var b strings.Builder
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(&root); err != nil {
		return "", err
	}
	return "---\n" + b.String() + "---\n\n", nil
}
