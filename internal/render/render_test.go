package render

import (
	"fmt"
	"strings"
	"testing"

	"github.com/albardoo02/klados/internal/markup"
)

type fakeLinks map[string]bool

func (f fakeLinks) Resolve(target string) (string, bool) {
	return "/wiki/" + escapePath(target), f[target]
}

func render(t *testing.T, src string) Result {
	t.Helper()
	doc, issues := markup.Parse(src)
	if len(issues) != 0 {
		t.Fatalf("parse issues: %+v", issues)
	}
	return New(Options{Links: fakeLinks{"ある": true}}).Render(doc)
}

func contains(t *testing.T, html string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(html, w) {
			t.Errorf("missing %q in:\n%s", w, html)
		}
	}
}

func lacks(t *testing.T, html string, bads ...string) {
	t.Helper()
	for _, b := range bads {
		if strings.Contains(html, b) {
			t.Errorf("must not contain %q in:\n%s", b, html)
		}
	}
}

func TestInlineSyntax(t *testing.T) {
	res := render(t, "[[ある]] [[ない|表示]] [[ある#節 一]] [[#見出し]] ==強調== :span[赤]{color=\"red\" underline} :span[青]{bg=\"#00f\"} :nope[x]{a=\"b\"} 12:30 https://example.com\n")
	contains(t, string(res.HTML),
		`<a class="wikilink" href="/wiki/%E3%81%82%E3%82%8B">ある</a>`,
		`<a class="wikilink wikilink-new" href="/wiki/%E3%81%AA%E3%81%84">表示</a>`,
		`href="/wiki/%E3%81%82%E3%82%8B#%E7%AF%80-%E4%B8%80"`,
		`<a class="wikilink" href="#%E8%A6%8B%E5%87%BA%E3%81%97">#見出し</a>`,
		`<mark>強調</mark>`,
		`<span class="k-c-red k-underline">赤</span>`,
		`<span style="background-color: #00f">青</span>`,
		`<span class="k-unknown">:nope[x]{a=&#34;b&#34;}</span>`,
		`12:30`,
		`<a href="https://example.com">https://example.com</a>`,
	)
	if fmt.Sprint(res.Links) != "[ある ない]" {
		t.Errorf("links = %v", res.Links)
	}
}

func TestAlertsAndHeadings(t *testing.T) {
	res := render(t, "::toc\n\n# 概要\n## 使い方 と 例\n## 使い方 と 例\n\n> [!WARNING]\n> 消えます **注意**\n\n> 普通の引用\n")
	html := string(res.HTML)
	contains(t, html,
		`<h1 id="概要">概要</h1>`,
		`<h2 id="使い方-と-例">`,
		`<h2 id="使い方-と-例-1">`,
		`<div class="k-note k-note-warning"><p class="k-note-title">警告</p>`,
		`<p>消えます <strong>注意</strong></p>`,
		`<blockquote>`,
		`<li class="k-toc-2"><a href="#%e4%bd%bf%e3%81%84%e6%96%b9-%e3%81%a8-%e4%be%8b-1">使い方 と 例</a></li>`,
	)
	lacks(t, html, "[!WARNING]")
}

func TestBlocks(t *testing.T) {
	src := strings.Join([]string{
		`::::columns{ratio="2:1"}`,
		`:::column`,
		`本文`,
		`:::`,
		`:::column`,
		`::image[サーバー室]{src="media/room 1.jpg" align="right" width="300"}`,
		`:::`,
		`::::`,
		`:::note{type="tip"}`,
		`- 箇条書き`,
		`:::`,
		`:::details[開く]{open}`,
		`中身`,
		`:::`,
		`::embed[動画]{src="https://youtu.be/dQw4w9WgXcQ"}`,
		`::button[参加する]{href="/wiki/参加方法"}`,
		"",
	}, "\n")
	res := render(t, src)
	if len(res.Issues) != 0 {
		t.Errorf("issues = %+v", res.Issues)
	}
	contains(t, string(res.HTML),
		`<div class="k-columns k-columns-2-1">`,
		`<div class="k-column">`,
		`<figure class="k-image k-align-right"><img src="/media/room%201.jpg" alt="サーバー室" width="300" loading="lazy"><figcaption>サーバー室</figcaption></figure>`,
		`<div class="k-note k-note-tip"><p class="k-note-title">ヒント</p>`,
		`<li>箇条書き</li>`,
		`<details class="k-details" open><summary>開く</summary>`,
		`src="https://www.youtube-nocookie.com/embed/dQw4w9WgXcQ"`,
		`<a class="k-button k-button-primary" href="/wiki/%e5%8f%82%e5%8a%a0%e6%96%b9%e6%b3%95">参加する</a>`,
	)
}

func TestBlockErrorsAreReported(t *testing.T) {
	src := "::image{src=\"javascript:alert(1)\"}\n:::mystery{a=\"b\"}\n中身は残る\n:::\n::section\n::spacer{size=\"huge\" extra}\n::embed{src=\"https://evil.example/x\"}\n"
	res := render(t, src)
	html := string(res.HTML)
	lacks(t, html, "javascript:", "evil.example")
	contains(t, html,
		`<div class="k-unknown"><p class="k-unknown-title">:::mystery{a=&#34;b&#34;}</p>`,
		`<p>中身は残る</p>`,
		`<div class="k-spacer k-spacer-md"`,
	)
	var msgs []string
	for _, is := range res.Issues {
		msgs = append(msgs, fmt.Sprintf("%d:%s", is.Line, is.Message))
	}
	joined := strings.Join(msgs, "\n")
	for _, want := range []string{"1:image: src=", "1:image: 画像がありません", "2:知らないブロックです: mystery", "5:section はコンテナ", "6:spacer: size=", "6:spacer: 知らない属性です: extra", "7:embed: 埋め込めるのは"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing issue %q in:\n%s", want, joined)
		}
	}
}

func TestSanitizesRawHTML(t *testing.T) {
	res := render(t, strings.Join([]string{
		`<script>alert(1)</script>`,
		``,
		`<img src="x" onerror="alert(1)"> <a href="javascript:alert(1)">x</a> <span style="position:fixed">y</span>`,
		``,
		`<details><summary>s</summary>ok</details>`,
		``,
		`[a](javascript:alert(1)) :span[z]{color="red;background:url(x)"}`,
		``,
		`- [x] done`,
		``,
	}, "\n"))
	html := string(res.HTML)
	lacks(t, html, "<script", "onerror", "javascript:", "position:fixed", "style=")
	contains(t, html, "<details><summary>s</summary>ok</details>", `<input checked="" disabled="" type="checkbox"`)
}

func TestTextDirectiveLabelIsSanitized(t *testing.T) {
	res := render(t, `:span[<b onclick=alert(1)>x</b><script>y</script>]{color="red"}`+"\n")
	contains(t, string(res.HTML), `<span class="k-c-red"><b>x</b></span>`)
}

func TestMarkdownMediaPaths(t *testing.T) {
	res := render(t, "![図](media/a%20b.png) [資料](media/x.pdf)\n")
	contains(t, string(res.HTML), `<img src="/media/a%20b.png" alt="図">`, `<a href="/media/x.pdf">資料</a>`)
}

func TestWikiLinkInTable(t *testing.T) {
	doc, _ := markup.Parse("| a | b |\n|---|---|\n| [[X\\|ラベル]] | y |\n")
	got := string(New(Options{}).RenderWith(doc, nil).HTML)
	if !strings.Contains(got, `href="/wiki/X">ラベル</a></td>`) {
		t.Errorf("escaped pipe in a table:\n%s", got)
	}
}

func TestJapaneseTextRendering(t *testing.T) {
	for in, want := range map[string]string{
		"ルールにおける**「迷惑」**とみなす":                                                 "ルールにおける<strong>「迷惑」</strong>とみなす",
		"スポーンは**/spawn**と打つ":                                                  "スポーンは<strong>/spawn</strong>と打つ",
		"**「A」**なのか**「B」**なのか":                                                "<strong>「A」</strong>なのか<strong>「B」</strong>なのか",
		"これは==「重要」==です":                                                       "これは<mark>「重要」</mark>です",
		"foo**(bar)**baz":                                                     "foo**(bar)**baz", // 英文は CommonMark のまま
		"/msg <player> [件名]":                                                  "/msg &lt;player&gt; [件名]",
		"a<script>x</script>b<br>":                                            "ab<br>",
		":span[**太字** <img src=x onerror=alert(1)> [[X]]]{color=\"#ef4444\"}": `<span style="color: #ef4444"><strong>太字</strong> <img src="x"> <a class="wikilink" href="/wiki/X">X</a></span>`,
		":span[# 1 & 2]{underline}":                                           `<span class="k-underline"># 1 &amp; 2</span>`,
	} {
		doc, _ := markup.Parse(in + "\n")
		got := strings.TrimSpace(string(New(Options{}).RenderWith(doc, nil).HTML))
		if got != "<p>"+want+"</p>" {
			t.Errorf("%s\n got  %s\n want <p>%s</p>", in, got, want)
		}
	}
}

func TestHeadingTextWithSpan(t *testing.T) {
	doc, _ := markup.Parse("## 「:span[**a.net**]{color=\"red\"}」を入力\n")
	res := New(Options{}).RenderWith(doc, nil)
	if len(res.Headings) != 1 || res.Headings[0].Text != "「a.net」を入力" {
		t.Errorf("headings = %+v", res.Headings)
	}
}
