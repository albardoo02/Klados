package markup

import (
	"fmt"
	"strings"
	"testing"
)

// dump は行番号を除いた木構造を文字列にする（構造の比較用）
func dump(nodes []Node) string { return dumpWith(nodes, false) }

// dumpLoose は断片末尾の改行の有無を無視する（書き戻しで改行を補うため）
func dumpLoose(nodes []Node) string { return dumpWith(nodes, true) }

func dumpWith(nodes []Node, loose bool) string {
	var b strings.Builder
	var walk func([]Node, int)
	walk = func(ns []Node, depth int) {
		for _, n := range ns {
			pad := strings.Repeat("  ", depth)
			switch t := n.(type) {
			case *Markdown:
				src := t.Source
				if loose {
					src = strings.TrimSuffix(src, "\n")
				}
				fmt.Fprintf(&b, "%smd %q\n", pad, src)
			case *Directive:
				fmt.Fprintf(&b, "%sdir %s label=%v:%q attrs=%v container=%v\n", pad, t.Name, t.HasLabel, t.Label, t.Attrs, t.Container)
				walk(t.Children, depth+1)
			}
		}
	}
	walk(nodes, 0)
	return b.String()
}

const sample = `---
title: お知らせ
---

前書き

::::section{bg="surface" pad="lg"}
:::columns
:::column
## 見出し
本文は **Markdown**。
:::
:::column
::image[サーバー室]{src="media/room.jpg" align="right" width="300"}
:::
:::
::::

` + "```md" + `
::image{src="x"}
:::
` + "```" + `

::posts{type="news" limit="5"}
後書き
`

func TestParseStructure(t *testing.T) {
	doc, issues := Parse(sample)
	if len(issues) != 0 {
		t.Fatalf("issues = %+v", issues)
	}
	if doc.Frontmatter != "---\ntitle: お知らせ\n---\n\n" {
		t.Errorf("frontmatter = %q", doc.Frontmatter)
	}
	want := `md "前書き\n\n"
dir section label=false:"" attrs={bg="surface" pad="lg"} container=true
  dir columns label=false:"" attrs= container=true
    dir column label=false:"" attrs= container=true
      md "## 見出し\n本文は **Markdown**。\n"
    dir column label=false:"" attrs= container=true
      dir image label=true:"サーバー室" attrs={src="media/room.jpg" align="right" width="300"} container=false
md "\n` + "```md\\n::image{src=\\\"x\\\"}\\n:::\\n```" + `\n\n"
dir posts label=false:"" attrs={type="news" limit="5"} container=false
md "後書き\n"
`
	if got := dump(doc.Body); got != want {
		t.Errorf("structure:\n%s\nwant:\n%s", got, want)
	}
	sec := doc.Body[1].(*Directive)
	if sec.Line != 7 {
		t.Errorf("section line = %d", sec.Line)
	}
	if v, _ := sec.Attrs.Get("pad"); v != "lg" {
		t.Errorf("pad = %q", v)
	}
}

func TestWriteIsExactForCanonicalText(t *testing.T) {
	doc, _ := Parse(sample)
	if got := doc.String(); got != sample {
		t.Errorf("round trip changed the text:\n%s", got)
	}
}

func TestWriteNormalizesDirectives(t *testing.T) {
	in := ":::note{type=warning  title='a \"b\"'}\n本文\n:::   \n::image[a\\]b]{src=x.png flag}\n"
	doc, issues := Parse(in)
	if len(issues) != 0 {
		t.Fatalf("issues = %+v", issues)
	}
	want := ":::note{type=\"warning\" title=\"a &quot;b&quot;\"}\n本文\n:::\n::image[a\\]b]{src=\"x.png\" flag}\n"
	if got := doc.String(); got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	img := doc.Body[1].(*Directive)
	if img.Label != "a]b" || !img.Attrs.Has("flag") {
		t.Errorf("image = %+v", img)
	}
}

func TestNewContainersGetMoreColonsOutside(t *testing.T) {
	inner := &Directive{Name: "column", Container: true, Children: []Node{&Markdown{Source: "x"}}}
	cols := &Directive{Name: "columns", Container: true, Children: []Node{inner}}
	sec := &Directive{Name: "section", Container: true, Children: []Node{cols}}
	doc := &Document{Body: []Node{&Markdown{Source: "前"}, sec}}
	want := "前\n:::::section\n::::columns\n:::column\nx\n:::\n::::\n:::::\n"
	if got := doc.String(); got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	// 改行が無かった断片には改行を補うので、比較は書き戻したもの同士で行う
	again, issues := Parse(want)
	if len(issues) != 0 || again.String() != want || len(again.Body) != 2 {
		t.Errorf("reparse differs: %+v\n%s", issues, dump(again.Body))
	}
}

func TestParseRecoversFromErrors(t *testing.T) {
	in := "::::outer\n:::inner\n本文\n::::\n:::\n::broken{a=\"x}\n:::open\n"
	doc, issues := Parse(in)
	got := dump(doc.Body)
	want := `dir outer label=false:"" attrs= container=true
  dir inner label=false:"" attrs= container=true
    md "本文\n"
md ":::\n::broken{a=\"x}\n"
dir open label=false:"" attrs= container=true
`
	if got != want {
		t.Errorf("structure:\n%s\nwant:\n%s", got, want)
	}
	var lines []int
	for _, is := range issues {
		lines = append(lines, is.Line)
	}
	// inner が閉じられていない(2), 対応しない閉じ行(5), 読めない属性(6), open が閉じられていない(7)
	if fmt.Sprint(lines) != "[2 5 6 7]" {
		t.Errorf("issues = %+v", issues)
	}
}

func TestPlainColonsAreText(t *testing.T) {
	for _, s := range []string{"時刻 12:30\n", ":単独\n", "::\n", "https://example.com\n", "  ::image{src=\"x\"}\n"} {
		doc, issues := Parse(s)
		if len(issues) != 0 || len(doc.Body) != 1 {
			t.Errorf("%q: %+v %s", s, issues, dump(doc.Body))
			continue
		}
		if _, ok := doc.Body[0].(*Markdown); !ok {
			t.Errorf("%q must stay Markdown", s)
		}
	}
}

func FuzzRoundTrip(f *testing.F) {
	for _, s := range []string{sample, "::a\n", ":::a\nx\n", "::::a\n:::b\n::::\n:::\n", "```\n:::a\n", ":::a[x\\]]{k='v' f}\n:::\n", "---\n---\n:::a\n"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, src string) {
		doc, _ := Parse(src)
		out := doc.String()
		again, _ := Parse(out)
		if dumpLoose(again.Body) != dumpLoose(doc.Body) || again.Frontmatter != doc.Frontmatter {
			t.Fatalf("round trip changed the structure\nsrc: %q\nout: %q\n%s\n---\n%s", src, out, dump(doc.Body), dump(again.Body))
		}
		if again.String() != out {
			t.Fatalf("writing is not stable: %q -> %q", out, again.String())
		}
	})
}
