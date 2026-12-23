package legacy

import (
	"strings"
	"testing"
)

// 旧 Klados の mdcompat_test.go と同じ入力で、新しい記法への対応を確かめる
func TestConvertBodyLegacySyntax(t *testing.T) {
	in := strings.Join([]string{
		"[[Category:魔法]]",
		"[[カテゴリ:攻撃|ソート]]",
		"[[Mobs/fuga]] [[Mobs/fuga|フガ]] [[ラベル>Skills/other#節]] [[#見出し]]",
		"[[https://example.com|外部]] [[index]] [[www.example.org]]",
		"==強調== [赤]{color:red} [青]{#00f} [帯]{bg:#fff} [線]{u} [未知]{foo}",
		"[[File:my image.png|thumb|right|300px|説明]] [[:File:a.pdf|資料]] [[:Category:魔法|魔法一覧]]",
		"`[[Skills/keep]] ==keep== [x]{red}`",
		"```",
		"[[Skills/keep]] [[Category:keep]]",
		"```",
		"",
	}, "\n")
	res := ConvertBody(in, nil)

	if got := strings.Join(res.Categories, ","); got != "魔法,攻撃" {
		t.Fatalf("categories = %q", got)
	}
	if len(res.Issues) != 0 {
		t.Errorf("unexpected issues: %+v", res.Issues)
	}
	for _, want := range []string{
		"[[Mobs/fuga]] [[Mobs/fuga|フガ]] [[Skills/other#節|ラベル]] [[#見出し]]",
		"[外部](https://example.com) [[index]] [www.example.org](https://www.example.org)",
		`==強調== :span[赤]{color="red"} :span[青]{color="#00f"} :span[帯]{bg="#fff"} :span[線]{underline} [未知]{foo}`,
		`:image[説明]{src="media/my image.png" align="right" width="300" frame="thumb"}`,
		"[資料](media/a.pdf)",
		"[[Category:魔法|魔法一覧]]",
		"`[[Skills/keep]] ==keep== [x]{red}`",
		"```\n[[Skills/keep]] [[Category:keep]]\n```",
	} {
		if !strings.Contains(res.Body, want) {
			t.Errorf("missing %q in:\n%s", want, res.Body)
		}
	}
	// カテゴリタグだけの行は行ごと消える
	if !strings.HasPrefix(res.Body, "[[Mobs/fuga]]") {
		t.Errorf("category-only lines must be removed:\n%s", res.Body)
	}
}

func TestConvertBodyBlockImage(t *testing.T) {
	res := ConvertBody("前\n\n[[画像:a.png|left|200x100px|alt=代替|説明]] [[Category:x]]\n\n後\n", nil)
	want := "前\n\n::image[説明]{src=\"media/a.png\" alt=\"代替\" align=\"left\" width=\"200\" height=\"100\"}\n\n後\n"
	if res.Body != want {
		t.Errorf("got  %q\nwant %q", res.Body, want)
	}
}

func TestConvertBodyKeepsUnsafeStyleAndReportsLine(t *testing.T) {
	in := "[[Category:a]]\n\n[x]{color:red\"onclick=\"alert(1)}\n"
	res := ConvertBody(in, nil)
	if !strings.Contains(res.Body, `[x]{color:red"onclick="alert(1)}`) {
		t.Errorf("unsafe style must be left as is: %q", res.Body)
	}
	if len(res.Issues) != 1 || res.Issues[0].Code != "unsafe_style" || res.Issues[0].Line != 3 {
		t.Errorf("issues = %+v", res.Issues)
	}
}

func TestConvertBodyResolvesMedia(t *testing.T) {
	idx := MediaIndex{}
	idx.add("0b6c-uuid", "media/0b6c.png")
	idx.add("my image.png", "media/0b6c.png")
	in := "![a](klados-media:0b6c-uuid)\n[[File:my_image.png]]\n![b](media:missing)\n"
	res := ConvertBody(in, idx)
	for _, want := range []string{"![a](media/0b6c.png)", `::image[]{src="media/0b6c.png"}`, "![b](media/missing)"} {
		if !strings.Contains(res.Body, want) {
			t.Errorf("missing %q in:\n%s", want, res.Body)
		}
	}
	if len(res.Issues) != 1 || res.Issues[0].Code != "media_missing" || res.Issues[0].Line != 3 {
		t.Errorf("issues = %+v", res.Issues)
	}
}

func TestConvertBodyReportsDroppedImageOption(t *testing.T) {
	res := ConvertBody("[[File:a.png|謎|説明]]", nil)
	if len(res.Issues) != 1 || res.Issues[0].Code != "image_option" {
		t.Errorf("issues = %+v", res.Issues)
	}
}

func TestConvertDocumentRawExport(t *testing.T) {
	raw := "---\ntitle: \"技一覧\"\nslug: \"Skills/hoge\"\nstatus: \"draft\"\nposition: 3\ncreated_at: \"2026-01-02T03:04:05Z\"\nupdated_at: \"2026-02-03T04:05:06Z\"\n---\n\n[[Category:魔法]]\n本文 [x]{color:red\"y}\n"
	doc, err := ConvertDocument(raw, "ignored", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	m := doc.Meta
	if m.Title != "技一覧" || m.Slug != "Skills/hoge" || !m.Draft || m.Position != 3 ||
		m.Created != "2026-01-02T03:04:05Z" || m.Updated != "2026-02-03T04:05:06Z" ||
		strings.Join(m.Categories, ",") != "魔法" {
		t.Errorf("meta = %+v", m)
	}
	if doc.Body != "本文 [x]{color:red\"y}\n" {
		t.Errorf("body = %q", doc.Body)
	}
	// 行番号はファイル先頭から数える
	if len(doc.Issues) != 1 || doc.Issues[0].Line != 11 {
		t.Errorf("issues = %+v", doc.Issues)
	}
	out, err := doc.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	want := "---\ntitle: 技一覧\nslug: Skills/hoge\ndraft: true\nposition: 3\ncategories:\n    - 魔法\ncreated: \"2026-01-02T03:04:05Z\"\nupdated: \"2026-02-03T04:05:06Z\"\n---\n\n本文 [x]{color:red\"y}\n"
	if string(out) != want {
		t.Errorf("output:\n%s\nwant:\n%s", out, want)
	}
}

func TestConvertDocumentGitHubExportAndFallbacks(t *testing.T) {
	raw := "\uFEFF---\r\ntitle: ホーム\r\ncategories: [a, B]\r\nicon: star\r\n---\r\n\r\n[[Category:b]][[Category:c]]\r\n"
	doc, err := ConvertDocument(raw, "index", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Meta.Slug != "index" || doc.Meta.Draft || strings.Join(doc.Meta.Categories, ",") != "a,B,c" {
		t.Errorf("meta = %+v", doc.Meta)
	}
	if doc.Meta.Extra["icon"] != "star" {
		t.Errorf("unknown keys must be kept: %+v", doc.Meta.Extra)
	}
	if doc.Body != "" {
		t.Errorf("body = %q", doc.Body)
	}

	doc, err = ConvertDocument("```\n# not title\n```\n# 本当の題\n", "p", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Meta.Title != "本当の題" {
		t.Errorf("title = %q", doc.Meta.Title)
	}
}

func TestConvertBodyCallouts(t *testing.T) {
	res := ConvertBody(":::info ヒント\n本文\n:::\n:::danger\nx\n:::\n\n$$\na^2\n$$\n", nil)
	want := ":::note[ヒント]{type=\"note\"}\n本文\n:::\n:::note{type=\"caution\"}\nx\n:::\n\n$$\na^2\n$$\n"
	if res.Body != want {
		t.Errorf("got  %q\nwant %q", res.Body, want)
	}
	if len(res.Issues) != 2 || res.Issues[0].Code != "math" || res.Issues[0].Line != 8 {
		t.Errorf("issues = %+v", res.Issues)
	}
}
