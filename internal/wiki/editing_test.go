package wiki

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/albardoo02/klados/internal/markup"
)

// sameLook は、ブロックで開いて何も変えずに保存したときに見た目が変わらないことを確かめる
func sameLook(t *testing.T, s *Service, src string) {
	t.Helper()
	ctx := context.Background()
	d, err := ParseEdit(src)
	if err != nil {
		t.Fatal(err)
	}
	v, err := s.Edit(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := s.Preview(ctx, src)
	b, _ := s.Preview(ctx, v.Source)
	gap := regexp.MustCompile(`\s+`)
	if x, y := gap.ReplaceAllString(strings.TrimSpace(string(a)), " "), gap.ReplaceAllString(strings.TrimSpace(string(b)), " "); x != y {
		t.Errorf("look changed\nsource:\n%s\nsaved:\n%s\nbefore: %s\nafter:  %s", src, v.Source, x, y)
	}
	again, err := s.Edit(ctx, v.EditDoc)
	if err != nil || again.Source != v.Source {
		t.Errorf("not stable:\n%q\n%q %v", v.Source, again.Source, err)
	}
}

var editSamples = []string{
	"", "a\n\nb\n\n\n\nc\n", "# 見出し\n本文\n- a\n\n- b\n\n  続き\n\n1. x\n\n2. y\n", "```\na\n\nb\n:::note\n```\n\n~~~\nx\n\n~~~\n",
	"<details>\n<summary>s</summary>\n\n中身\n\n- a\n\n</details>\n\n後\n", "- a\n\n      code\n\n段落\n\n    code\n\n    code2\n", "> 引用\n>\n> 続き\n\n> 別\n",
	"::::columns{ratio=\"1:2\"}\n:::column\nA\n\nB\n:::\n:::column\n::image[c \\] d]{src=\"media/a.png\" alt=\"x &quot;y&quot;\"}\n:::\n::::\n後\n",
	"::unknown{a=1 flag}\n:::nothing\nx\n:::\n", "| a | b |\n|---|---|\n| 1 | 2 |\n\n[x]: https://e.com\n\n[x] と [^1]\n\n[^1]: 注\n",
	"---\ntitle: T # 覚え書き\nfoo: [1, 2]\n---\n:::section\n:::section\n:::\n:::\n",
}

func TestEditKeepsLook(t *testing.T) {
	s := newService(t)
	for _, src := range editSamples {
		sameLook(t, s, src)
	}
	// 手元に実際の Wiki の本文があれば、それでも確かめる
	if dir := os.Getenv("KLADOS_TEST_CONTENT"); dir != "" {
		files, _ := filepath.Glob(filepath.Join(dir, "*.md"))
		for _, f := range files {
			b, _ := os.ReadFile(f)
			t.Run(filepath.Base(f), func(t *testing.T) { sameLook(t, s, string(b)) })
		}
		t.Logf("%d files", len(files))
	}
}

func FuzzEdit(f *testing.F) {
	for _, src := range editSamples {
		f.Add(src)
	}
	f.Fuzz(func(t *testing.T, src string) {
		if strings.ContainsAny(src, "\r\x00") {
			return
		}
		d, err := ParseEdit(src)
		if err != nil {
			return
		}
		once := d.document(nil).String()
		d2, err := ParseEdit(once)
		if err != nil {
			t.Skip()
		}
		if twice := d2.document(nil).String(); twice != once {
			t.Errorf("not stable\n%q\n%q\n%q", src, once, twice)
		}
	})
}

func TestEditMarksAndMeta(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	d, err := ParseEdit("---\n# 残す\ntitle: 旧\nfoo: 1 # これも\ncategories: [a]\n---\n本文\n\n:::section\n::image\n\n中\n:::\n\n::posts\n\n:::columns\n:::column\n:::\n:::\n")
	if err != nil {
		t.Fatal(err)
	}
	d.Meta = EditMeta{Title: "新: 題", Description: "説明", Draft: true, Landing: true}
	v, err := s.Edit(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`<div class="be-text" data-id="0">`, `<section data-id="1" class="k-section"`, `<div class="be-missing" data-id="1.0">画像`, `data-id="1.1"><p>中`, `<div data-id="2">`, `data-id="3.0"`, "be-empty"} {
		if !strings.Contains(v.HTML, want) {
			t.Errorf("missing %s in\n%s", want, v.HTML)
		}
	}
	for _, want := range []string{"# 残す\n", "title: '新: 題'\n", "foo: 1 # これも\n", "categories: [a]\n", "draft: true\n", "layout: landing\n", "description: 説明\n"} {
		if !strings.Contains(v.Source, want) {
			t.Errorf("missing %q in\n%s", want, v.Source)
		}
	}
	v.Meta = EditMeta{Title: "新: 題"}
	if v, err = s.Edit(ctx, v.EditDoc); err != nil || strings.Contains(v.Source, "draft") || strings.Contains(v.Source, "layout") || strings.Contains(v.Source, "description") {
		t.Errorf("unset: %v\n%s", err, v.Source)
	}
	// 文章の中に書いた空行と記法で、部品が分かれる
	v, err = s.Edit(ctx, EditDoc{Nodes: []EditNode{{Text: "一\n\n二\n::toc"}, {Name: "note", Container: true, Label: "a]\nb", Attrs: []EditAttr{{Key: "type", Value: "tip"}, {Key: "title"}}}}})
	b, _ := json.Marshal(v.Nodes)
	if err != nil || len(v.Nodes) != 4 || v.Source != "一\n\n二\n\n::toc\n\n:::note[a\\] b]{type=\"tip\"}\n:::\n" {
		t.Errorf("split: %v %s\n%s", err, b, v.Source)
	}
	if _, issues := markup.Parse(v.Source); len(issues) != 0 {
		t.Errorf("issues: %v", issues)
	}
}
