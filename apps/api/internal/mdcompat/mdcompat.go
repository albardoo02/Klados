// Package mdcompat は Klados の Markdown と GitHub の Markdown プレビューの互換性を扱う。
//
// 方針: ファイルは .md のまま、GitHub 上でも意味が通る記法（標準 Markdown / 許可された HTML /
// YAML frontmatter）を正式な書き方とする。Klados 独自記法は引き続き描画できるが、同期時に
// 警告を出し、エクスポート時には GitHub で崩れない記法へ変換する。
package mdcompat

import (
	"bytes"
	"errors"
	"net/url"
	"path"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// Meta はファイル先頭の YAML frontmatter から読み取るページ情報
type Meta struct {
	Title      string
	Categories []string
	Draft      bool
	Position   *int
	// RawHeader は本文より前の部分（BOM・frontmatter・直後の空行）。書き戻しに使う
	RawHeader string
	// CRLF は元のファイルの改行が CRLF だったことを示す
	CRLF bool
}

// ParseFrontmatter は frontmatter を分離して Meta と本文を返す。
// YAML として解釈できない場合は通常の本文として扱い、ok=false を返す。
func ParseFrontmatter(raw string) (meta Meta, body string, ok bool) {
	text := strings.TrimPrefix(raw, bom)
	bomPrefix := raw[:len(raw)-len(text)]
	crlf := strings.Contains(text, "\r\n")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	meta.RawHeader, meta.CRLF = bomPrefix, crlf
	if !strings.HasPrefix(text, "---\n") {
		return meta, text, true
	}
	rest := text[len("---\n"):]
	end := -1
	if strings.HasPrefix(rest, "---\n") || rest == "---" {
		end = 0
	} else if idx := strings.Index(rest, "\n---\n"); idx >= 0 {
		end = idx + 1
	} else if strings.HasSuffix(rest, "\n---") {
		end = len(rest) - len("---")
	}
	if end < 0 {
		return meta, text, true
	}

	var fm map[string]any
	if err := yaml.Unmarshal([]byte(rest[:end]), &fm); err != nil {
		return meta, text, false
	}
	body = strings.TrimPrefix(rest[end:], "---")
	body = strings.TrimPrefix(body, "\n")
	body = strings.TrimLeft(body, "\n")
	meta.RawHeader = bomPrefix + text[:len(text)-len(body)]

	if s, isStr := fm["title"].(string); isStr {
		meta.Title = strings.TrimSpace(s)
	}
	meta.Categories = stringList(fm["categories"])
	if len(meta.Categories) == 0 {
		meta.Categories = stringList(fm["category"])
	}
	if d, isBool := fm["draft"].(bool); isBool && d {
		meta.Draft = true
	}
	if p, isBool := fm["published"].(bool); isBool && !p {
		meta.Draft = true
	}
	if s, isStr := fm["status"].(string); isStr && strings.EqualFold(strings.TrimSpace(s), "draft") {
		meta.Draft = true
	}
	switch p := fm["position"].(type) {
	case int:
		meta.Position = &p
	}
	return meta, body, true
}

const bom = "\xef\xbb\xbf"

// FrontmatterChange は frontmatter への変更。nil の項目には触れない。
type FrontmatterChange struct {
	Title      *string
	Categories *[]string
	Draft      *bool
}

// IsEmpty は変更がないことを返す
func (c FrontmatterChange) IsEmpty() bool {
	return c.Title == nil && c.Categories == nil && c.Draft == nil
}

// UpdateFrontmatter は RawHeader の指定した項目だけを書き換える。他のキーや順序、コメントは保つ。
func UpdateFrontmatter(header string, change FrontmatterChange) (string, error) {
	text := strings.TrimPrefix(header, bom)
	prefix := header[:len(header)-len(text)]

	var doc yaml.Node
	trailing := "\n"
	if strings.HasPrefix(text, "---\n") {
		rest := text[len("---\n"):]
		end := 0
		if !strings.HasPrefix(rest, "---") {
			idx := strings.Index(rest, "\n---")
			if idx < 0 {
				return "", errors.New("frontmatter is not closed")
			}
			end = idx + 1
		}
		trailing = strings.TrimPrefix(strings.TrimPrefix(rest[end:], "---"), "\n")
		if err := yaml.Unmarshal([]byte(rest[:end]), &doc); err != nil {
			return "", err
		}
	}
	if doc.Kind == 0 {
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}
	}
	mapping := doc.Content[0]
	if mapping.Kind != yaml.MappingNode {
		return "", errors.New("frontmatter is not a mapping")
	}

	if change.Title != nil {
		setMappingValue(mapping, "title", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: *change.Title})
	}
	if change.Categories != nil {
		deleteMappingKey(mapping, "category")
		if len(*change.Categories) == 0 {
			deleteMappingKey(mapping, "categories")
		} else {
			seq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
			for _, name := range *change.Categories {
				seq.Content = append(seq.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: name})
			}
			setMappingValue(mapping, "categories", seq)
		}
	}
	if change.Draft != nil {
		deleteMappingKey(mapping, "published")
		deleteMappingKey(mapping, "status")
		if *change.Draft {
			setMappingValue(mapping, "draft", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: "true"})
		} else {
			deleteMappingKey(mapping, "draft")
		}
	}

	if len(mapping.Content) == 0 {
		return prefix, nil
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return "", err
	}
	_ = enc.Close()
	return prefix + "---\n" + buf.String() + "---\n" + trailing, nil
}

func setMappingValue(mapping *yaml.Node, key string, value *yaml.Node) {
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			mapping.Content[i+1] = value
			return
		}
	}
	mapping.Content = append(mapping.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, value)
}

func deleteMappingKey(mapping *yaml.Node, key string) {
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			mapping.Content = append(mapping.Content[:i], mapping.Content[i+2:]...)
			return
		}
	}
}

// JoinDocument は書き戻す内容を組み立てる。元の改行コードを保ち、余計な差分を出さない。
func JoinDocument(header, body string, crlf bool) []byte {
	text := header + body
	if crlf {
		text = strings.ReplaceAll(text, "\n", "\r\n")
	}
	return []byte(text)
}

func stringList(v any) []string {
	switch t := v.(type) {
	case string:
		if s := strings.TrimSpace(t); s != "" {
			return []string{s}
		}
	case []any:
		out := make([]string, 0, len(t))
		for _, item := range t {
			if s, isStr := item.(string); isStr && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
		return out
	}
	return nil
}

var h1Re = regexp.MustCompile(`(?m)^#[ \t]+(.+?)[ \t]*#*[ \t]*$`)

// FirstHeading は本文の最初の H1 を返す（コードブロック内は無視する）
func FirstHeading(body string) string {
	if m := h1Re.FindStringSubmatch(blankCode(body)); m != nil {
		return strings.TrimSpace(m[1])
	}
	return ""
}

// codeSpans はフェンスコードブロックとインラインコードのバイト範囲を返す
func codeSpans(text string) [][2]int {
	var spans [][2]int
	pos := 0
	fenceChar := byte(0)
	fenceLen := 0
	fenceStart := 0
	regionStart := 0

	flushInline := func(start, end int) {
		spans = append(spans, inlineCodeSpans(text, start, end)...)
	}

	for pos < len(text) {
		lineEnd := strings.IndexByte(text[pos:], '\n')
		next := len(text)
		if lineEnd >= 0 {
			next = pos + lineEnd + 1
		}
		line := text[pos:next]
		trimmed := strings.TrimLeft(line, " ")
		indent := len(line) - len(trimmed)
		if fenceChar == 0 {
			if indent <= 3 && len(trimmed) >= 3 && (trimmed[0] == '`' || trimmed[0] == '~') {
				count := 0
				for count < len(trimmed) && trimmed[count] == trimmed[0] {
					count++
				}
				if count >= 3 && (trimmed[0] == '~' || !strings.Contains(trimmed[count:], "`")) {
					flushInline(regionStart, pos)
					fenceChar, fenceLen, fenceStart = trimmed[0], count, pos
				}
			}
		} else if indent <= 3 {
			count := 0
			for count < len(trimmed) && trimmed[count] == fenceChar {
				count++
			}
			if count >= fenceLen && strings.TrimSpace(trimmed[count:]) == "" {
				spans = append(spans, [2]int{fenceStart, next})
				fenceChar = 0
				regionStart = next
			}
		}
		pos = next
	}
	if fenceChar != 0 {
		// 閉じていないフェンスは文書末尾までコードとして扱う（CommonMark 準拠）
		spans = append(spans, [2]int{fenceStart, len(text)})
	} else {
		flushInline(regionStart, len(text))
	}
	return spans
}

func inlineCodeSpans(text string, start, end int) [][2]int {
	var spans [][2]int
	i := start
	for i < end {
		if text[i] != '`' {
			i++
			continue
		}
		n := i
		for n < end && text[n] == '`' {
			n++
		}
		runLen := n - i
		closeAt := -1
		j := n
		for j < end {
			if text[j] == '\n' && j+1 < end && text[j+1] == '\n' {
				break // 段落をまたぐコードスパンは存在しない
			}
			if text[j] != '`' {
				j++
				continue
			}
			k := j
			for k < end && text[k] == '`' {
				k++
			}
			if k-j == runLen {
				closeAt = k
				break
			}
			j = k
		}
		if closeAt >= 0 {
			spans = append(spans, [2]int{i, closeAt})
			i = closeAt
		} else {
			i = n
		}
	}
	return spans
}

// blankCode はコード部分を空白に置き換える（改行とバイト位置は保持する）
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

// Finding は GitHub のプレビューで生テキストのまま見えてしまう記法の検出結果
type Finding struct {
	Code       string `json:"code"`
	Line       int    `json:"line"`
	Snippet    string `json:"snippet"`
	Suggestion string `json:"suggestion"`
}

var (
	categoryRe     = regexp.MustCompile(`(?i)\[\[(?:category|カテゴリ)\s*:\s*([^\]\n|]+)(?:\|[^\]\n]*)?\]\]\n?`)
	inlineCatRe    = regexp.MustCompile(`(?i)\[\[:(?:category|カテゴリ)\s*:\s*([^\]\n|]+)(?:\|([^\]\n]+))?\]\]`)
	inlineFileRe   = regexp.MustCompile(`(?i)\[\[:(?:file|image|ファイル|画像)\s*:\s*([^\]\n|]+)(?:\|([^\]\n]+))?\]\]`)
	fileEmbedRe    = regexp.MustCompile(`(?i)\[\[(?:file|image|ファイル|画像)\s*:\s*([^\n\]]+?)\]\]`)
	wikiLinkRe     = regexp.MustCompile(`\[\[([^\[\]\n]+)\]\]`)
	highlightRe    = regexp.MustCompile(`==([^=\n]+)==`)
	attrSpanRe     = regexp.MustCompile(`\[([^\]\n]+)\]\{([^\}\n]+)\}`)
	mediaRefRe     = regexp.MustCompile(`!\[[^\]\n]*\]\((?:klados-)?media:[^)\s]+\)`)
	directHexRe    = regexp.MustCompile(`^\s*#([0-9a-fA-F]{3,8})\s*$`)
	attrColorRe    = regexp.MustCompile(`(?i)(?:^|[\s;])color\s*:\s*([^;\}]+)`)
	attrBgRe       = regexp.MustCompile(`(?i)(?:^|[\s;])bg(?:-color)?\s*:\s*([^;\}]+)`)
	attrUnderRe    = regexp.MustCompile(`(?i)(?:^|[\s;])(?:u|underline)(?:[\s;]|$)`)
	safeColorRe    = regexp.MustCompile(`^(#[0-9a-fA-F]{3,8}|[a-zA-Z]+|rgba?\([0-9,\s.%]+\)|hsla?\([0-9,\s.%]+\))$`)
	lintCategories = []struct {
		re         *regexp.Regexp
		code       string
		suggestion string
	}{
		{inlineCatRe, "category_link", "[表示名](パス.md) の通常リンクに置き換えてください"},
		{categoryRe, "category", "先頭の YAML frontmatter に categories: [名前] と書いてください"},
		{inlineFileRe, "file_link", "[表示名](images/ファイル名) の通常リンクに置き換えてください"},
		{fileEmbedRe, "file_embed", "![thumb|right|300px|説明](images/ファイル名) または <img src=\"...\" width=\"300\"> に置き換えてください"},
		{wikiLinkRe, "wikilink", "[表示名](相対パス.md) の通常リンクに置き換えてください"},
		{highlightRe, "highlight", "<mark>テキスト</mark> に置き換えてください"},
		{attrSpanRe, "attr_span", "<span style=\"color:red\">テキスト</span> に置き換えてください（GitHub では色なしの文字として表示されます）"},
		{mediaRefRe, "media_ref", "リポジトリ内の画像への相対パスに置き換えてください"},
	}
)

const maxFindingsPerFile = 20

// Lint は GitHub のプレビューで崩れて見える Klados 独自記法を検出する
func Lint(body string) []Finding {
	masked := blankCode(body)
	var findings []Finding
	claimed := make([][2]int, 0)
	for _, rule := range lintCategories {
		for _, loc := range rule.re.FindAllStringIndex(masked, -1) {
			overlap := false
			for _, c := range claimed {
				if loc[0] < c[1] && c[0] < loc[1] {
					overlap = true
					break
				}
			}
			if overlap {
				continue
			}
			// Klados が解釈しない {foo} などは独自記法ではないので警告しない
			if rule.code == "attr_span" {
				sub := attrSpanRe.FindStringSubmatch(masked[loc[0]:loc[1]])
				if convertAttrSpan(sub[1], sub[2], sub[0]) == sub[0] {
					continue
				}
			}
			claimed = append(claimed, [2]int{loc[0], loc[1]})
			findings = append(findings, Finding{
				Code:       rule.code,
				Line:       strings.Count(masked[:loc[0]], "\n") + 1,
				Snippet:    truncate(strings.TrimRight(masked[loc[0]:loc[1]], "\n"), 80),
				Suggestion: rule.suggestion,
			})
		}
	}
	// 文書順に並べる
	for i := 1; i < len(findings); i++ {
		for j := i; j > 0 && findings[j-1].Line > findings[j].Line; j-- {
			findings[j-1], findings[j] = findings[j], findings[j-1]
		}
	}
	if len(findings) > maxFindingsPerFile {
		findings = findings[:maxFindingsPerFile]
	}
	return findings
}

func truncate(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

// ToGitHubSafe は Klados 独自記法を GitHub でも意味が通る記法へ変換する。
// slug は変換対象ページのスラッグで、Wiki リンクを相対パスにするために使う。
// [[Category:...]] は本文から取り除き、categories として返す。
func ToGitHubSafe(body, slug string) (out string, categories []string) {
	spans := codeSpans(body)
	var sb strings.Builder
	last := 0
	for _, sp := range spans {
		segment := convertSegment(body[last:sp[0]], slug, &categories)
		sb.WriteString(segment)
		sb.WriteString(body[sp[0]:sp[1]])
		last = sp[1]
	}
	sb.WriteString(convertSegment(body[last:], slug, &categories))
	return sb.String(), categories
}

func convertSegment(text, slug string, categories *[]string) string {
	text = categoryRe.ReplaceAllStringFunc(text, func(m string) string {
		sub := categoryRe.FindStringSubmatch(m)
		*categories = append(*categories, strings.TrimSpace(sub[1]))
		return ""
	})
	text = inlineCatRe.ReplaceAllStringFunc(text, func(m string) string {
		sub := inlineCatRe.FindStringSubmatch(m)
		name := strings.TrimSpace(sub[1])
		label := strings.TrimSpace(sub[2])
		if label == "" {
			label = "Category:" + name
		}
		return "[" + label + "](" + encodeLinkPath(relativeLink(slug, "Category:"+name)) + ")"
	})
	text = inlineFileRe.ReplaceAllStringFunc(text, func(m string) string {
		sub := inlineFileRe.FindStringSubmatch(m)
		target := strings.TrimSpace(sub[1])
		label := strings.TrimSpace(sub[2])
		if label == "" {
			label = target
		}
		return "[" + label + "](" + strings.ReplaceAll(target, " ", "%20") + ")"
	})
	text = fileEmbedRe.ReplaceAllStringFunc(text, func(m string) string {
		parts := strings.Split(fileEmbedRe.FindStringSubmatch(m)[1], "|")
		target := strings.TrimSpace(parts[0])
		alt := "image"
		if len(parts) > 1 {
			alt = strings.Join(parts[1:], "|")
		}
		return "![" + alt + "](" + strings.ReplaceAll(target, " ", "%20") + ")"
	})
	text = wikiLinkRe.ReplaceAllStringFunc(text, func(m string) string {
		return convertWikiLink(wikiLinkRe.FindStringSubmatch(m)[1], slug, m)
	})
	text = highlightRe.ReplaceAllString(text, "<mark>$1</mark>")
	text = attrSpanRe.ReplaceAllStringFunc(text, func(m string) string {
		sub := attrSpanRe.FindStringSubmatch(m)
		return convertAttrSpan(sub[1], sub[2], m)
	})
	return text
}

func convertWikiLink(inner, slug, original string) string {
	var target, label string
	switch {
	case strings.Contains(inner, ">"):
		parts := strings.SplitN(inner, ">", 2)
		label, target = strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
	case strings.Contains(inner, "|"):
		parts := strings.SplitN(inner, "|", 2)
		p1, p2 := strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
		if isExternal(p2) && !isExternal(p1) {
			label, target = p1, p2
		} else {
			target, label = p1, p2
		}
	default:
		target = strings.TrimSpace(inner)
	}
	if target == "" {
		return original
	}
	if label == "" {
		label = target
	}
	if isExternal(target) {
		if strings.HasPrefix(strings.ToLower(target), "www.") {
			target = "https://" + target
		}
		return "[" + label + "](" + target + ")"
	}
	anchor := ""
	if idx := strings.Index(target, "#"); idx >= 0 {
		anchor = target[idx:]
		target = target[:idx]
	}
	if target == "" {
		return "[" + label + "](" + anchor + ")"
	}
	target = strings.TrimSuffix(strings.TrimSuffix(strings.TrimLeft(target, "./"), ".md"), ".markdown")
	return "[" + label + "](" + encodeLinkPath(relativeLink(slug, target)) + anchor + ")"
}

func isExternal(s string) bool {
	lower := strings.ToLower(s)
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "www.") || strings.HasPrefix(lower, "//")
}

// relativeLink は slug のページから target ページへの .md 相対パスを返す
func relativeLink(fromSlug, target string) string {
	if IsHomeSlug(target) {
		target = "README"
	}
	fromDir := path.Dir(fromSlug)
	if fromDir == "." {
		fromDir = ""
	}
	fromParts := splitPath(fromDir)
	toParts := splitPath(target)
	common := 0
	for common < len(fromParts) && common < len(toParts)-1 && fromParts[common] == toParts[common] {
		common++
	}
	segments := make([]string, 0, len(fromParts)+len(toParts))
	for i := common; i < len(fromParts); i++ {
		segments = append(segments, "..")
	}
	segments = append(segments, toParts[common:]...)
	return strings.Join(segments, "/") + ".md"
}

func splitPath(p string) []string {
	if p == "" {
		return nil
	}
	return strings.Split(p, "/")
}

func encodeLinkPath(p string) string {
	segments := strings.Split(p, "/")
	for i, s := range segments {
		segments[i] = url.PathEscape(s)
	}
	return strings.Join(segments, "/")
}

// IsHomeSlug はサイトのトップページとして扱うスラッグかを返す
func IsHomeSlug(slug string) bool {
	switch strings.ToLower(slug) {
	case "", "index", "home", "readme":
		return true
	}
	return false
}

func convertAttrSpan(text, attrs, original string) string {
	var color, bg string
	underline := false
	if m := directHexRe.FindStringSubmatch(attrs); m != nil {
		color = "#" + m[1]
	} else {
		if m := attrColorRe.FindStringSubmatch(attrs); m != nil {
			color = strings.TrimSpace(m[1])
		}
		if m := attrBgRe.FindStringSubmatch(attrs); m != nil {
			bg = strings.TrimSpace(m[1])
		}
		underline = attrUnderRe.MatchString(attrs)
		if color == "" && bg == "" && !underline {
			switch name := strings.ToLower(strings.TrimSpace(attrs)); name {
			case "red", "blue", "green", "yellow", "purple", "pink", "orange", "gray", "black", "white", "cyan":
				color = name
			default:
				return original
			}
		}
	}
	if (color != "" && !safeColorRe.MatchString(color)) || (bg != "" && !safeColorRe.MatchString(bg)) {
		return original
	}
	out := text
	var styles []string
	if color != "" {
		styles = append(styles, "color:"+color)
	}
	if bg != "" {
		styles = append(styles, "background-color:"+bg)
	}
	if len(styles) > 0 {
		out = `<span style="` + strings.Join(styles, ";") + `">` + out + `</span>`
	}
	if underline {
		out = "<u>" + out + "</u>"
	}
	return out
}
