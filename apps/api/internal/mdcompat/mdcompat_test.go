package mdcompat

import (
	"strings"
	"testing"
)

func TestParseFrontmatter(t *testing.T) {
	meta, body, ok := ParseFrontmatter("---\ntitle: 火球\ncategories: [魔法, 攻撃]\ndraft: true\nposition: 3\n---\n\n# H\n")
	if !ok || meta.Title != "火球" || !meta.Draft || len(meta.Categories) != 2 || meta.Position == nil || *meta.Position != 3 {
		t.Fatalf("meta = %+v ok=%v", meta, ok)
	}
	if body != "# H\n" {
		t.Fatalf("body = %q", body)
	}

	// Klados のエクスポート形式と Jekyll の published を解釈できる
	if m, _, _ := ParseFrontmatter("---\nstatus: \"draft\"\n---\nx"); !m.Draft {
		t.Error("status: draft")
	}
	if m, _, _ := ParseFrontmatter("---\npublished: false\n---\nx"); !m.Draft {
		t.Error("published: false")
	}
	if m, _, _ := ParseFrontmatter("---\ncategory: 単一\n---\nx"); len(m.Categories) != 1 {
		t.Error("category string")
	}

	// frontmatter なし・閉じていない・水平線は本文のまま
	for _, in := range []string{"# plain\n", "---\nnot closed\n", "text\n---\nmore\n---\n"} {
		_, body, ok := ParseFrontmatter(in)
		if !ok || body != in {
			t.Errorf("ParseFrontmatter(%q) body=%q ok=%v", in, body, ok)
		}
	}

	// 不正な YAML は本文として残す
	bad := "---\n: : :\n  - [\n---\nbody\n"
	if _, body, ok := ParseFrontmatter(bad); ok || body != bad {
		t.Errorf("invalid yaml: body=%q ok=%v", body, ok)
	}

	// BOM と CRLF
	if m, body, _ := ParseFrontmatter("\xef\xbb\xbf---\r\ntitle: T\r\n---\r\nB\r\n"); m.Title != "T" || body != "B\n" {
		t.Errorf("bom/crlf: %+v %q", m, body)
	}
}

func TestFirstHeadingIgnoresCode(t *testing.T) {
	if got := FirstHeading("```\n# not a heading\n```\n\n# Real\n"); got != "Real" {
		t.Errorf("got %q", got)
	}
}

func TestLintSkipsCodeAndFindsCustomSyntax(t *testing.T) {
	body := strings.Join([]string{
		"# Title",                        // 1
		"",                               // 2
		"[[Category:魔法]]",                // 3
		"[[Skills/hoge|ほげ]] と ==強調==",    // 4
		"[赤]{color:red}",                 // 5
		"[[File:a.png|thumb|300px]]",     // 6
		"![x](media:1234)",               // 7
		"`[[inline code]] ==no==`",       // 8
		"```",                            // 9
		"[[fenced]] ==no== [x]{color:r}", // 10
		"```",                            // 11
		"[通常のリンク](a.md) <mark>ok</mark>",     // 12
		"![thumb|right|300px](images/a.png)", // 13
	}, "\n")
	findings := Lint(body)
	got := map[string]int{}
	for _, f := range findings {
		got[f.Code] = f.Line
		if f.Line >= 8 {
			t.Errorf("false positive in code or portable syntax: %+v", f)
		}
		if f.Suggestion == "" {
			t.Errorf("missing suggestion: %+v", f)
		}
	}
	want := map[string]int{"category": 3, "wikilink": 4, "highlight": 4, "attr_span": 5, "file_embed": 6, "media_ref": 7}
	for code, line := range want {
		if got[code] != line {
			t.Errorf("%s: line %d, want %d (all: %+v)", code, got[code], line, findings)
		}
	}
	if Lint("# 標準的な Markdown\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\n- [ ] task\n") != nil {
		t.Error("plain markdown must be clean")
	}
}

func TestToGitHubSafe(t *testing.T) {
	in := strings.Join([]string{
		"[[Category:魔法]]",
		"[[カテゴリ:攻撃|ソート]]",
		"[[Mobs/fuga]] [[Mobs/fuga|フガ]] [[ラベル>Skills/other#節]] [[#見出し]]",
		"[[https://example.com|外部]] [[index]]",
		"==強調== [赤]{color:red} [青]{#00f} [帯]{bg:#fff} [線]{u} [未知]{foo}",
		"[[File:my image.png|thumb|right|300px|説明]] [[:File:a.pdf|資料]]",
		"`[[Skills/keep]] ==keep==`",
		"```",
		"[[Skills/keep]] ==keep==",
		"```",
	}, "\n")
	out, cats := ToGitHubSafe(in, "Skills/hoge")
	if len(cats) != 2 || cats[0] != "魔法" || cats[1] != "攻撃" {
		t.Fatalf("cats = %v", cats)
	}
	for _, want := range []string{
		"[Mobs/fuga](../Mobs/fuga.md)",
		"[フガ](../Mobs/fuga.md)",
		"[ラベル](other.md#節)",
		"[#見出し](#見出し)",
		"[外部](https://example.com)",
		"[index](../README.md)",
		"<mark>強調</mark>",
		`<span style="color:red">赤</span>`,
		`<span style="color:#00f">青</span>`,
		`<span style="background-color:#fff">帯</span>`,
		"<u>線</u>",
		"[未知]{foo}",
		"![thumb|right|300px|説明](my%20image.png)",
		"[資料](a.pdf)",
		"`[[Skills/keep]] ==keep==`",
		"```\n[[Skills/keep]] ==keep==\n```",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Category:") || strings.Contains(out, "カテゴリ:") {
		t.Errorf("category tags must be removed:\n%s", out)
	}
	if remaining := Lint(out); len(remaining) != 0 {
		t.Errorf("converted text still has findings: %+v\n%s", remaining, out)
	}
}

func TestToGitHubSafeRejectsUnsafeStyle(t *testing.T) {
	in := `[x]{color:red"onclick="alert(1)}`
	if out, _ := ToGitHubSafe(in, "a"); out != in {
		t.Errorf("unsafe color must be left as is: %q", out)
	}
}

func TestUpdateFrontmatter(t *testing.T) {
	title, draftOn, draftOff := "新: 題", true, false
	cats := []string{"a", "b"}
	none := []string{}

	got, err := UpdateFrontmatter("---\n# comment\nkeep: 1\ntitle: old\ndraft: true\n---\n\n", FrontmatterChange{Title: &title, Draft: &draftOff})
	if err != nil {
		t.Fatal(err)
	}
	if got != "---\n# comment\nkeep: 1\ntitle: '新: 題'\n---\n\n" {
		t.Errorf("update: %q", got)
	}

	if got, _ := UpdateFrontmatter("", FrontmatterChange{Draft: &draftOn, Categories: &cats}); got != "---\ncategories:\n  - a\n  - b\ndraft: true\n---\n\n" {
		t.Errorf("create: %q", got)
	}

	// 全部消えたら frontmatter ごと外す
	if got, _ := UpdateFrontmatter("---\ndraft: true\ncategories: [x]\n---\n\n", FrontmatterChange{Draft: &draftOff, Categories: &none}); got != "" {
		t.Errorf("empty: %q", got)
	}
	// 公開時に published / status も取り除く
	if got, _ := UpdateFrontmatter("---\npublished: false\nstatus: draft\nk: v\n---\n", FrontmatterChange{Draft: &draftOff}); got != "---\nk: v\n---\n" {
		t.Errorf("published: %q", got)
	}
	// BOM を保つ
	if got, _ := UpdateFrontmatter("\xef\xbb\xbf---\nk: v\n---\n", FrontmatterChange{Draft: &draftOn}); !strings.HasPrefix(got, "\xef\xbb\xbf---\n") {
		t.Errorf("bom: %q", got)
	}
	// 値がマッピング以外なら壊さずエラー
	if _, err := UpdateFrontmatter("---\n- a\n---\n", FrontmatterChange{Draft: &draftOn}); err == nil {
		t.Error("sequence frontmatter must fail")
	}
}

func TestRawHeaderRoundTrip(t *testing.T) {
	for _, in := range []string{
		"# plain\n",
		"---\ntitle: T\n---\n\n\nbody\n",
		"---\r\ntitle: T\r\n---\r\n\r\nbody\r\n",
		"\xef\xbb\xbf---\nk: v\n---\nbody",
		"\xef\xbb\xbfplain",
		"---\n---\nbody",
	} {
		meta, body, ok := ParseFrontmatter(in)
		if !ok {
			t.Fatalf("parse %q", in)
		}
		if got := string(JoinDocument(meta.RawHeader, body, meta.CRLF)); got != in {
			t.Errorf("round trip %q -> %q", in, got)
		}
	}
}
