package legacy

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConvertMDLinks(t *testing.T) {
	pages := map[string]bool{"index": true, "Mobs/fuga": true, "Skills/hoge": true}
	in := "[フガ](../Mobs/fuga.md) [節](hoge.md#%E7%AF%80) [トップ](../README.md) [外](https://example.com/a.md) ![x](a.md) `[a](b.md)`"
	want := "[[Mobs/fuga|フガ]] [[Skills/hoge#節|節]] [[index|トップ]] [外](https://example.com/a.md) ![x](a.md) `[a](b.md)`"
	if got := convertMDLinks(in, "Skills/hoge", true, pages); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	// 通常形式は最上位が基準。無ければページの場所を基準にする
	if got := convertMDLinks("[a](Mobs/fuga.md) [b](hoge.md)", "Skills/x", false, pages); got != "[[Mobs/fuga|a]] [[Skills/hoge|b]]" {
		t.Errorf("root relative: %s", got)
	}
}

func TestEscapeTablePipes(t *testing.T) {
	in := "[[a|b]] | x\n\n| [[h|H]] | n |\n|:--|---|\n| [[X|ラベル]] [[Y]] | `[[a|b]]` |\n| [[Z\\|z]] | 1 |\n\n[[a|b]]\n\n```\n| [[a|b]] | c |\n|---|---|\n```\n[[a|b]]\n"
	want := "[[a|b]] | x\n\n| [[h\\|H]] | n |\n|:--|---|\n| [[X\\|ラベル]] [[Y]] | `[[a|b]]` |\n| [[Z\\|z]] | 1 |\n\n[[a|b]]\n\n```\n| [[a|b]] | c |\n|---|---|\n```\n[[a|b]]\n"
	if got := ConvertBody(in, nil).Body; got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

func TestImportMergesGitHubCategoriesAndMovesHome(t *testing.T) {
	dir := t.TempDir()
	raw := func(slug, title, body string) string {
		return "---\ntitle: \"" + title + "\"\nslug: \"" + slug + "\"\nstatus: \"published\"\nposition: 2\ncreated_at: \"2026-01-02T03:04:05Z\"\nupdated_at: \"2026-01-02T03:04:05Z\"\n---\n\n" + body
	}
	pages := writeZip(t, dir, "raw.zip", map[string]string{
		"home.md":   raw("home", `C:\Users \"x\"`, "[[a]]\n"),
		"a.md":      raw("a", "A", "[[Category:本文]]\n[[home]]\n"),
		"orphan.md": raw("orphan", "O", "x\n"),
	})
	gh := writeZip(t, dir, "gh.zip", map[string]string{
		"README.md": "---\ncategories:\n    - 案内\ntitle: x\n---\n\n",
		"a.md":      "---\ncategories:\n    - 外側\n    - 本文\ntitle: A\n---\n\n",
	})
	out := filepath.Join(dir, "out")
	rep, err := Import(Options{PagesZip: pages, GitHubZip: gh, OutDir: out})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Warnings) != 1 || !strings.Contains(rep.Warnings[0], "1 件") {
		t.Errorf("warnings = %v", rep.Warnings)
	}
	for file, wants := range map[string][]string{
		"index.md": {`title: C:\Users "x"`, "slug: index", "- 案内", "position: 2", "[[a]]"},
		"home.md":  {"redirect: index", "slug: home"},
		"a.md":     {"- 外側\n    - 本文\n", "[[home]]"},
	} {
		b, err := os.ReadFile(filepath.Join(out, "content", file))
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range wants {
			if !strings.Contains(string(b), w) {
				t.Errorf("%s: missing %q in\n%s", file, w, b)
			}
		}
	}
}

func TestImportWarnsAboutGitHubFormat(t *testing.T) {
	dir := t.TempDir()
	gh := writeZip(t, dir, "gh.zip", map[string]string{"a/b.md": "---\ntitle: B\n---\n\n[C](../c.md)\n"})
	rep, err := Import(Options{PagesZip: gh, OutDir: filepath.Join(dir, "out")})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Warnings) != 1 || !strings.Contains(rep.Warnings[0], "GitHub 形式") {
		t.Errorf("warnings = %v", rep.Warnings)
	}
}
