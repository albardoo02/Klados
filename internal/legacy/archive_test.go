package legacy

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeZip(t *testing.T, dir, name string, files map[string]string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for n, body := range files {
		w, err := zw.Create(n)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestImport(t *testing.T) {
	dir := t.TempDir()
	pages := writeZip(t, dir, "site-export.zip", map[string]string{
		"README.md":      "---\ntitle: \"トップ\"\nstatus: \"published\"\n---\n\n![](klados-media:id-1)\n",
		"Skills/hoge.md": "[[File:My Pic.png|thumb]]\n[[Category:技]]\n",
		"../evil.md":     "x",
		"notes.txt":      "ignored",
	})
	media := writeZip(t, dir, "site-media-export.zip", map[string]string{
		"manifest.json": `[{"id":"id-1","filename":"aaa.png","original_name":"My Pic.png","storage_key":"sites/s/aaa.png"},
		                  {"id":"id-2","filename":"gone.png","original_name":"gone.png"}]`,
		"aaa.png": "PNG",
	})
	out := filepath.Join(dir, "out")

	report, err := Import(Options{PagesZip: pages, MediaZip: media, OutDir: out})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Pages) != 2 || report.Pages[0].Output != "content/Skills/hoge.md" || report.Pages[1].Output != "content/index.md" {
		t.Fatalf("pages = %+v", report.Pages)
	}
	if len(report.Media) != 1 || report.Media[0] != "media/aaa.png" {
		t.Errorf("media = %v", report.Media)
	}
	if len(report.Warnings) != 3 {
		t.Errorf("want warnings for ../evil.md, the missing media file and the missing categories: %v", report.Warnings)
	}

	read := func(p string) string {
		b, err := os.ReadFile(filepath.Join(out, p))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if got := read("content/index.md"); !strings.Contains(got, "title: トップ\nslug: index\n") || !strings.Contains(got, "![](media/aaa.png)") {
		t.Errorf("index.md:\n%s", got)
	}
	if got := read("content/Skills/hoge.md"); !strings.Contains(got, `::image[]{src="media/aaa.png" frame="thumb"}`) || !strings.Contains(got, "- 技") {
		t.Errorf("hoge.md:\n%s", got)
	}
	if read("media/aaa.png") != "PNG" {
		t.Error("media file not copied")
	}
	if _, err := os.Stat(filepath.Join(dir, "evil.md")); !os.IsNotExist(err) {
		t.Error("zip slip: file written outside the output directory")
	}

	// 空でない出力先には書かない
	if _, err := Import(Options{PagesZip: pages, OutDir: out}); err == nil {
		t.Error("non-empty output directory must be refused")
	}
}

func TestImportDryRunWritesNothing(t *testing.T) {
	dir := t.TempDir()
	pages := writeZip(t, dir, "site-export.zip", map[string]string{"a.md": "[[b]]"})
	out := filepath.Join(dir, "out")
	report, err := Import(Options{PagesZip: pages, OutDir: out, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Pages) != 1 {
		t.Errorf("pages = %+v", report.Pages)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Error("dry run must not create the output directory")
	}
}
