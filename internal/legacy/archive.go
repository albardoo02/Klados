package legacy

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

const (
	maxPageBytes  = 16 << 20
	maxMediaBytes = 512 << 20
)

// Options は旧エクスポートの取り込み設定
type Options struct {
	PagesZip string // サイトのエクスポート（*-export.zip）
	// GitHubZip は同じサイトの GitHub 形式のエクスポート。通常形式に無いカテゴリを補う。省略可
	GitHubZip string
	MediaZip  string // メディアのエクスポート（*-media-export.zip）。省略可
	OutDir    string // 出力先。存在しないか空のディレクトリ
	DryRun    bool   // true なら何も書き込まない
}

// PageReport は 1 ページ分の結果
type PageReport struct {
	Source string  `json:"source"`
	Output string  `json:"output"`
	Issues []Issue `json:"issues,omitempty"`
}

// Report は取り込み全体の結果
type Report struct {
	Pages    []PageReport `json:"pages"`
	Media    []string     `json:"media"`
	Warnings []string     `json:"warnings,omitempty"`
	// Notes は確認のいらない、自動で直したことの記録
	Notes []string `json:"notes,omitempty"`
}

// IssueCount は全ページの Issue 数を返す
func (r *Report) IssueCount() int {
	n := 0
	for _, p := range r.Pages {
		n += len(p.Issues)
	}
	return n
}

// manifestItem は旧 Klados の manifest.json の 1 要素
type manifestItem struct {
	ID           string `json:"id"`
	Filename     string `json:"filename"`
	OriginalName string `json:"original_name"`
	StorageKey   string `json:"storage_key"`
}

// MediaIndex は旧メディアの参照名から新しいパスへの対応表
type MediaIndex map[string]string

// Resolve は ID・保存名・元のファイル名のどれでも引けるようにする。
// MediaWiki の習慣に合わせ、空白と _ の違いは無視する。
func (m MediaIndex) Resolve(key string) (string, bool) {
	key = strings.TrimSpace(key)
	for _, k := range []string{key, strings.ToLower(key), strings.ReplaceAll(key, " ", "_"), strings.ReplaceAll(key, "_", " ")} {
		if p, ok := m[k]; ok {
			return p, true
		}
		if p, ok := m[strings.ToLower(k)]; ok {
			return p, true
		}
	}
	return "", false
}

func (m MediaIndex) add(key, value string) {
	key = strings.TrimSpace(key)
	if key == "" {
		return
	}
	for _, k := range []string{key, strings.ToLower(key)} {
		if _, exists := m[k]; !exists {
			m[k] = value
		}
	}
}

// Import は旧 Klados のエクスポートを読み、新しい記法のファイル群を OutDir に書き出す。
//
//	<OutDir>/content/<slug>.md
//	<OutDir>/media/<name>
func Import(opt Options) (*Report, error) {
	if !opt.DryRun {
		if err := ensureEmptyDir(opt.OutDir); err != nil {
			return nil, err
		}
	}
	report := &Report{}
	var index MediaIndex

	if opt.MediaZip != "" {
		var err error
		index, err = importMedia(opt, report)
		if err != nil {
			return nil, err
		}
	}

	zr, err := zip.OpenReader(opt.PagesZip)
	if err != nil {
		return nil, fmt.Errorf("ページの ZIP を開けません: %w", err)
	}
	defer zr.Close()

	var resolver MediaResolver
	if index != nil {
		resolver = index
	}
	extra, err := readCategories(opt.GitHubZip, report)
	if err != nil {
		return nil, err
	}

	pages := map[string]bool{}
	for _, f := range zr.File {
		if slug, ok := slugFromPath(f.Name); ok && isMarkdown(f) {
			pages[slug] = true
		}
	}

	type item struct {
		source, slug string
		doc          Document
	}
	var items []*item
	used := map[string]*item{}
	github, noCategories := 0, 0
	for _, f := range zr.File {
		if !isMarkdown(f) {
			continue
		}
		slug, ok := slugFromPath(f.Name)
		if !ok {
			report.Warnings = append(report.Warnings, fmt.Sprintf("%s: 安全でないパスなので読み飛ばしました", f.Name))
			continue
		}
		raw, err := readEntry(f, maxPageBytes)
		if err != nil {
			report.Warnings = append(report.Warnings, fmt.Sprintf("%s: %v", f.Name, err))
			continue
		}
		doc, err := ConvertDocument(string(raw), slug, resolver, pages)
		if err != nil {
			report.Warnings = append(report.Warnings, fmt.Sprintf("%s: %v", f.Name, err))
			continue
		}
		if doc.GitHubFormat {
			github++
		}
		outSlug, ok := cleanSlug(doc.Meta.Slug)
		if !ok {
			report.Warnings = append(report.Warnings, fmt.Sprintf("%s: frontmatter の slug %q が使えないので %q にしました", f.Name, doc.Meta.Slug, slug))
			outSlug = slug
		}
		if prev, dup := used[outSlug]; dup {
			if prev.doc.Body == doc.Body && prev.doc.Meta.Title == doc.Meta.Title {
				report.Notes = append(report.Notes, fmt.Sprintf("%s: 同じ名前・同じ内容のページが重複していたので 1 つにまとめました", f.Name))
			} else {
				report.Warnings = append(report.Warnings, fmt.Sprintf("%s: slug %q が %s と重なり、内容も違います。後のほうを読み飛ばしました", f.Name, outSlug, prev.source))
			}
			continue
		}
		if extra != nil {
			cats, ok := extra[categoryKey(slug)]
			if !ok {
				noCategories++
			}
			doc.Meta.Categories = mergeCategories(cats, doc.Meta.Categories)
		}
		used[outSlug] = &item{source: f.Name, slug: outSlug, doc: doc}
		items = append(items, used[outSlug])
	}

	slugs, titles := map[string]bool{}, map[string]string{}
	for _, it := range items {
		slugs[linkKey(it.slug)] = true
		title := linkKey(it.doc.Meta.Title)
		if _, dup := titles[title]; dup {
			titles[title] = ""
		} else {
			titles[title] = it.slug
		}
	}
	fixed := 0
	for _, it := range items {
		var n int
		it.doc.Body, n = linkByTitle(linkPlainPages(it.doc.Body, slugs, titles), slugs, titles)
		fixed += n
	}
	if fixed > 0 {
		report.Notes = append(report.Notes, fmt.Sprintf("ページの題で書かれたリンク %d 件を、そのページへのリンクに直しました", fixed))
	}

	// 旧 Klados は home や readme もトップページとして扱っていた。index に移し、元の名前には転送を残す
	if _, ok := used["index"]; !ok {
		for _, it := range items {
			if !isHomeSlug(it.slug) {
				continue
			}
			items = append(items, &item{source: it.source, slug: it.slug, doc: Document{
				Meta: Frontmatter{Title: it.doc.Meta.Title, Extra: map[string]any{"redirect": "index"}},
			}})
			it.slug = "index"
			break
		}
	}

	switch {
	case github > 0:
		report.Warnings = append(report.Warnings, fmt.Sprintf("%d 件のページが GitHub 形式です。画像の配置・ページの日時・並び順は GitHub 形式に含まれません。通常形式の ZIP を渡し、GitHub 形式は -github で指定してください", github))
	case opt.GitHubZip == "" && len(items) > 0:
		report.Warnings = append(report.Warnings, "通常形式の ZIP には、本文の外で付けたカテゴリが含まれません。GitHub 形式の ZIP を -github で渡すと補えます")
	case noCategories > 0:
		report.Warnings = append(report.Warnings, fmt.Sprintf("%d 件のページが GitHub 形式の ZIP に見つからず、カテゴリを補えませんでした", noCategories))
	}

	for _, it := range items {
		it.doc.Meta.Slug = it.slug
		out := path.Join("content", it.slug+".md")
		report.Pages = append(report.Pages, PageReport{Source: it.source, Output: out, Issues: it.doc.Issues})
		if opt.DryRun {
			continue
		}
		data, err := it.doc.Bytes()
		if err != nil {
			return nil, err
		}
		if err := writeFile(filepath.Join(opt.OutDir, filepath.FromSlash(out)), data); err != nil {
			return nil, err
		}
	}
	sort.Slice(report.Pages, func(i, j int) bool { return report.Pages[i].Output < report.Pages[j].Output })
	return report, nil
}

func isMarkdown(f *zip.File) bool {
	ext := strings.ToLower(path.Ext(f.Name))
	return !f.FileInfo().IsDir() && (ext == ".md" || ext == ".markdown")
}

// isHomeSlug は旧 Klados がトップページとして扱っていた名前かを返す
func isHomeSlug(slug string) bool {
	switch strings.ToLower(slug) {
	case "index", "home", "readme":
		return true
	}
	return false
}

// categoryKey は 2 つの形式の ZIP で同じページを指すキー（GitHub 形式ではトップページが README.md になる）
func categoryKey(slug string) string {
	if isHomeSlug(slug) {
		return "index"
	}
	return slug
}

// readCategories は GitHub 形式の ZIP からページごとのカテゴリだけを読む
func readCategories(name string, report *Report) (map[string][]string, error) {
	if name == "" {
		return nil, nil
	}
	zr, err := zip.OpenReader(name)
	if err != nil {
		return nil, fmt.Errorf("GitHub 形式の ZIP を開けません: %w", err)
	}
	defer zr.Close()
	out := map[string][]string{}
	for _, f := range zr.File {
		slug, ok := slugFromPath(f.Name)
		if !ok || !isMarkdown(f) {
			continue
		}
		raw, err := readEntry(f, maxPageBytes)
		if err == nil {
			var fm map[string]any
			if fm, _, _, err = splitFrontmatter(strings.ReplaceAll(string(raw), "\r\n", "\n")); err == nil {
				out[categoryKey(slug)] = stringList(fm["categories"])
				continue
			}
		}
		report.Warnings = append(report.Warnings, fmt.Sprintf("GitHub 形式の %s: %v", f.Name, err))
	}
	return out, nil
}

func importMedia(opt Options, report *Report) (MediaIndex, error) {
	zr, err := zip.OpenReader(opt.MediaZip)
	if err != nil {
		return nil, fmt.Errorf("メディアの ZIP を開けません: %w", err)
	}
	defer zr.Close()

	entries := map[string]*zip.File{}
	var manifestFile *zip.File
	for _, f := range zr.File {
		if f.Name == "manifest.json" {
			manifestFile = f
		} else if !f.FileInfo().IsDir() {
			entries[f.Name] = f
		}
	}
	if manifestFile == nil {
		return nil, errors.New("メディアの ZIP に manifest.json がありません")
	}
	data, err := readEntry(manifestFile, maxPageBytes)
	if err != nil {
		return nil, err
	}
	var items []manifestItem
	if err := json.Unmarshal(data, &items); err != nil {
		return nil, fmt.Errorf("manifest.json を読めません: %w", err)
	}

	index := MediaIndex{}
	usedNames := map[string]bool{}
	for _, it := range items {
		entryName := it.Filename
		if entryName == "" {
			entryName = it.ID
		}
		f, ok := entries[entryName]
		if !ok {
			report.Warnings = append(report.Warnings, fmt.Sprintf("メディア %s（%s）のファイルが ZIP にありません", it.ID, it.OriginalName))
			continue
		}
		name, ok := safeName(entryName)
		if !ok {
			report.Warnings = append(report.Warnings, fmt.Sprintf("メディア %q: 安全でない名前なので読み飛ばしました", entryName))
			continue
		}
		if usedNames[name] {
			name = it.ID + "-" + name
		}
		usedNames[name] = true
		target := "media/" + name
		for _, k := range []string{it.ID, it.Filename, it.OriginalName, it.StorageKey, path.Base(it.StorageKey)} {
			index.add(k, target)
		}
		report.Media = append(report.Media, target)
		if opt.DryRun {
			continue
		}
		body, err := readEntry(f, maxMediaBytes)
		if err != nil {
			return nil, err
		}
		if err := writeFile(filepath.Join(opt.OutDir, "media", name), body); err != nil {
			return nil, err
		}
	}
	sort.Strings(report.Media)
	return index, nil
}

// slugFromPath は ZIP 内のパスからスラッグを作る。README / index はトップページにする。
func slugFromPath(name string) (string, bool) {
	s := strings.TrimSuffix(strings.TrimSuffix(name, path.Ext(name)), "/")
	if strings.EqualFold(path.Base(s), "README") {
		s = path.Join(path.Dir(s), "index")
	}
	return cleanSlug(s)
}

// cleanSlug は ZIP スリップや絶対パスにならないスラッグだけを通す
func cleanSlug(s string) (string, bool) {
	s = strings.ReplaceAll(strings.TrimSpace(s), `\`, "/")
	s = strings.Trim(s, "/")
	if s == "" {
		return "index", true
	}
	for _, seg := range strings.Split(s, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.Contains(seg, "\x00") {
			return "", false
		}
	}
	return s, true
}

func safeName(name string) (string, bool) {
	base := path.Base(strings.ReplaceAll(name, `\`, "/"))
	if base == "" || base == "." || base == ".." || base == "/" || strings.Contains(base, "\x00") {
		return "", false
	}
	return base, true
}

func readEntry(f *zip.File, limit int64) ([]byte, error) {
	if f.UncompressedSize64 > uint64(limit) {
		return nil, fmt.Errorf("%s が大きすぎます", f.Name)
	}
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s が大きすぎます", f.Name)
	}
	return data, nil
}

func ensureEmptyDir(dir string) error {
	if dir == "" {
		return errors.New("出力先を指定してください")
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return os.MkdirAll(dir, 0o755)
	}
	if err != nil {
		return err
	}
	if len(entries) > 0 {
		return fmt.Errorf("出力先 %s は空ではありません（上書きを避けるため中止しました）", dir)
	}
	return nil
}

func writeFile(p string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, data, 0o644)
}
