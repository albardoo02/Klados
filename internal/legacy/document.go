package legacy

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Frontmatter は新しい Klados のページ先頭に置く YAML
type Frontmatter struct {
	Title      string         `yaml:"title"`
	Slug       string         `yaml:"slug,omitempty"`
	Draft      bool           `yaml:"draft,omitempty"`
	Position   int            `yaml:"position,omitempty"`
	Categories []string       `yaml:"categories,omitempty"`
	Created    string         `yaml:"created,omitempty"`
	Updated    string         `yaml:"updated,omitempty"`
	Extra      map[string]any `yaml:",inline"`
}

// Document は変換後の 1 ページ
type Document struct {
	Meta   Frontmatter
	Body   string
	Issues []Issue
	// GitHubFormat は GitHub 形式（?format=github）のエクスポートと思われるとき true
	GitHubFormat bool
}

// Bytes は frontmatter 付きの Markdown を返す
func (d Document) Bytes() ([]byte, error) {
	fm, err := yaml.Marshal(d.Meta)
	if err != nil {
		return nil, err
	}
	return []byte("---\n" + string(fm) + "---\n\n" + d.Body), nil
}

// 旧エクスポートの frontmatter で意味を知っているキー。これ以外は Extra に残す
var knownKeys = map[string]bool{
	"title": true, "slug": true, "status": true, "draft": true, "published": true,
	"position": true, "categories": true, "category": true, "created_at": true, "updated_at": true,
}

var h1Re = regexp.MustCompile(`(?m)^#[ \t]+(.+?)[ \t]*#*[ \t]*$`)

// ConvertDocument は旧 Klados がエクスポートした .md 1 ファイルを変換する。
// fileSlug は ZIP 内のパスから求めたスラッグで、frontmatter に slug が無いときに使う。
// pages は同じ ZIP にあるページで、.md への相対リンクの行き先を決めるのに使う（nil でもよい）。
func ConvertDocument(raw, fileSlug string, media MediaResolver, pages map[string]bool) (Document, error) {
	text := strings.TrimPrefix(raw, "\uFEFF")
	text = strings.ReplaceAll(text, "\r\n", "\n")

	fm, body, fmLines, err := splitFrontmatter(text)
	if err != nil {
		return Document{}, err
	}

	// 通常形式には必ず slug と status がある。どちらも無く title があれば GitHub 形式
	_, hasTitle := fm["title"]
	github := hasTitle && fm["slug"] == nil && fm["status"] == nil
	body = convertMDLinks(body, fileSlug, github, pages)

	res := ConvertBody(body, media)
	for i := range res.Issues {
		res.Issues[i].Line += fmLines
	}

	meta := Frontmatter{Extra: map[string]any{}}
	meta.Title = str(fm["title"])
	meta.Slug = str(fm["slug"])
	if meta.Slug == "" {
		meta.Slug = fileSlug
	}
	if meta.Title == "" {
		if m := h1Re.FindStringSubmatch(blankCode(body)); m != nil {
			meta.Title = strings.TrimSpace(m[1])
		} else {
			meta.Title = meta.Slug
		}
	}
	if s := strings.ToLower(str(fm["status"])); s != "" && s != "published" {
		meta.Draft = true
	}
	if b, ok := fm["draft"].(bool); ok && b {
		meta.Draft = true
	}
	if b, ok := fm["published"].(bool); ok && !b {
		meta.Draft = true
	}
	meta.Position = toInt(fm["position"])
	meta.Categories = mergeCategories(stringList(fm["categories"]), stringList(fm["category"]), res.Categories)
	meta.Created = str(fm["created_at"])
	meta.Updated = str(fm["updated_at"])
	for k, v := range fm {
		if !knownKeys[k] {
			meta.Extra[k] = v
		}
	}
	return Document{Meta: meta, Body: res.Body, Issues: res.Issues, GitHubFormat: github}, nil
}

// splitFrontmatter は先頭の YAML を取り出す。本文が何行目から始まるかも返す。
func splitFrontmatter(text string) (map[string]any, string, int, error) {
	if !strings.HasPrefix(text, "---\n") {
		return map[string]any{}, text, 0, nil
	}
	rest := text[len("---\n"):]
	var yamlPart, body string
	switch {
	case strings.HasPrefix(rest, "---\n"):
		body = rest[len("---\n"):]
	case rest == "---":
	default:
		i := strings.Index(rest, "\n---\n")
		if i < 0 {
			if !strings.HasSuffix(rest, "\n---") {
				// 閉じていない frontmatter は本文として扱う
				return map[string]any{}, text, 0, nil
			}
			i = len(rest) - len("\n---")
			yamlPart = rest[:i]
		} else {
			yamlPart, body = rest[:i], rest[i+len("\n---\n"):]
		}
	}
	fm := map[string]any{}
	if err := yaml.Unmarshal([]byte(yamlPart), &fm); err != nil {
		// 旧エクスポートは題の \ をエスケープしないので、YAML として読めないことがある
		if fm = looseFrontmatter(yamlPart); fm == nil {
			return nil, "", 0, fmt.Errorf("frontmatter を読めません: %w", err)
		}
	}
	if fm == nil {
		fm = map[string]any{}
	}
	consumed := len(text) - len(body)
	trimmed := strings.TrimLeft(body, "\n")
	consumed += len(body) - len(trimmed)
	return fm, trimmed, strings.Count(text[:consumed], "\n"), nil
}

var looseLineRe = regexp.MustCompile(`^(title|slug|status|position|created_at|updated_at): (?:"(.*)"|(\d+))$`)

// looseFrontmatter は旧エクスポートが書き出した決まった形の行だけを読む。違う形の行があれば nil
func looseFrontmatter(text string) map[string]any {
	fm := map[string]any{}
	for _, l := range strings.Split(text, "\n") {
		m := looseLineRe.FindStringSubmatch(l)
		if m == nil {
			return nil
		}
		fm[m[1]] = strings.ReplaceAll(m[2], `\"`, `"`) + m[3]
	}
	return fm
}

func str(v any) string {
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t)
	case nil:
		return ""
	default:
		return strings.TrimSpace(fmt.Sprint(t))
	}
}

func toInt(v any) int {
	switch t := v.(type) {
	case int:
		return t
	case float64:
		return int(t)
	case string:
		n, _ := strconv.Atoi(strings.TrimSpace(t))
		return n
	}
	return 0
}

func stringList(v any) []string {
	switch t := v.(type) {
	case string:
		var out []string
		for _, s := range strings.Split(t, ",") {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
		return out
	case []any:
		var out []string
		for _, e := range t {
			if s := str(e); s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func mergeCategories(lists ...[]string) []string {
	seen := map[string]bool{}
	var out []string
	for _, l := range lists {
		for _, s := range l {
			if k := strings.ToLower(s); !seen[k] {
				seen[k] = true
				out = append(out, s)
			}
		}
	}
	return out
}

// blankCode はコード部分を空白にする（見出しの検出でコード内を無視するため）
func blankCode(text string) string {
	b := []byte(text)
	for _, sp := range codeSpans(text) {
		for i := sp[0]; i < sp[1]; i++ {
			if b[i] != '\n' {
				b[i] = ' '
			}
		}
	}
	return string(b)
}
