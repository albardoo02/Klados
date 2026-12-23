package markup

import "strings"

// String は木構造をページのテキストに書き戻す。
// Markdown 断片はそのまま、ディレクティブは正規形（属性は key="value"）で書く。
func (d *Document) String() string {
	var b strings.Builder
	b.WriteString(d.Frontmatter)
	writeNodes(&b, d.Body, false)
	return b.String()
}

func writeNodes(b *strings.Builder, nodes []Node, inContainer bool) {
	for i, n := range nodes {
		switch t := n.(type) {
		case *Markdown:
			b.WriteString(t.Source)
			if (inContainer || i < len(nodes)-1) && !strings.HasSuffix(t.Source, "\n") {
				b.WriteByte('\n')
			}
		case *Directive:
			colons := t.colons()
			b.WriteString(strings.Repeat(":", colons))
			b.WriteString(t.Name)
			if t.HasLabel {
				b.WriteString("[" + escapeLabel(t.Label) + "]")
			}
			b.WriteString(t.Attrs.String())
			b.WriteByte('\n')
			if t.Container {
				writeNodes(b, t.Children, true)
				b.WriteString(strings.Repeat(":", colons))
				b.WriteByte('\n')
			}
		}
	}
}

// colons は書き戻すときのコロンの数。新しく作ったコンテナは外側ほど多くする
func (d *Directive) colons() int {
	if !d.Container {
		return 2
	}
	if d.Colons >= 3 {
		return d.Colons
	}
	return 3 + d.height()
}

func (d *Directive) height() int {
	h := 0
	for _, c := range d.Children {
		if cd, ok := c.(*Directive); ok && cd.Container {
			if ch := cd.height() + 1; ch > h {
				h = ch
			}
		}
	}
	return h
}
