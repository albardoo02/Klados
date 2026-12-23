// Package legacy は旧 Klados（Next.js + Gin 版）のエクスポートを
// 新しい Klados の記法（docs/syntax.md）へ変換する。
//
// 変換できない箇所は黙って捨てず、行番号付きの Issue として返す。
package legacy

import (
	"net/url"
	"regexp"
	"strings"
)

// Issue は変換時に人の確認が必要になった箇所
type Issue struct {
	Line    int    `json:"line"`
	Code    string `json:"code"`
	Snippet string `json:"snippet"`
	Message string `json:"message"`
}

// BodyResult は本文の変換結果
type BodyResult struct {
	Body       string
	Categories []string
	Issues     []Issue
}

// MediaResolver は旧メディアの参照（ID・ファイル名・元のファイル名）を
// 新しいメディアライブラリのパス（media/<name>）に解決する。
type MediaResolver interface {
	Resolve(key string) (string, bool)
}

var (
	categoryRe   = regexp.MustCompile(`(?i)\[\[(?:category|カテゴリ)\s*:\s*([^\]\n|]+)(?:\|[^\]\n]*)?\]\]`)
	inlineCatRe  = regexp.MustCompile(`(?i)\[\[:(?:category|カテゴリ)\s*:\s*([^\]\n|]+)(?:\|([^\]\n]+))?\]\]`)
	inlineFileRe = regexp.MustCompile(`(?i)\[\[:(?:file|image|ファイル|画像)\s*:\s*([^\]\n|]+)(?:\|([^\]\n]+))?\]\]`)
	fileEmbedRe  = regexp.MustCompile(`(?i)\[\[(?:file|image|ファイル|画像)\s*:\s*([^\n\]]+?)\]\]`)
	wikiLinkRe   = regexp.MustCompile(`\[\[([^\[\]\n]+)\]\]`)
	attrSpanRe   = regexp.MustCompile(`\[([^\[\]\n]+)\]\{([^\}\n]+)\}`)
	mediaRefRe   = regexp.MustCompile(`\]\((?:klados-)?media:([^)\s]+)\)`)
	directHexRe  = regexp.MustCompile(`^\s*#([0-9a-fA-F]{3,8})\s*$`)
	attrColorRe  = regexp.MustCompile(`(?i)(?:^|[\s;])color\s*:\s*([^;\}]+)`)
	attrBgRe     = regexp.MustCompile(`(?i)(?:^|[\s;])bg(?:-color)?\s*:\s*([^;\}]+)`)
	attrUnderRe  = regexp.MustCompile(`(?i)(?:^|[\s;])(?:u|underline)(?:[\s;]|$)`)
	safeColorRe  = regexp.MustCompile(`^(#[0-9a-fA-F]{3,8}|[a-zA-Z]+|rgba?\([0-9,\s.%]+\)|hsla?\([0-9,\s.%]+\))$`)
	sizeRe       = regexp.MustCompile(`^(\d*)(?:\s*x\s*(\d+))?\s*px$`)
	sizeNoPxRe   = regexp.MustCompile(`^(\d+)\s*x\s*(\d+)$`)
	mdImageRe    = regexp.MustCompile(`!\[([^\[\]\n]+)\]\(([^()\s]+)\)`)
	calloutRe    = regexp.MustCompile(`(?im)^:::(info|note|tip|warning|important|caution|danger)\b[ \t]*([^\n]*)$`)
	mathBlockRe  = regexp.MustCompile(`(?m)^[ \t]*\$\$`)
)

var calloutTypes = map[string]string{
	"info": "note", "note": "note", "tip": "tip", "warning": "warning",
	"important": "important", "caution": "caution", "danger": "caution",
}

var namedColors = map[string]bool{
	"red": true, "blue": true, "green": true, "yellow": true, "purple": true, "pink": true,
	"orange": true, "gray": true, "black": true, "white": true, "cyan": true,
}

// marker は取り除いたカテゴリタグの跡。行番号を保つため最後にまとめて消す
const marker = "\x00"

type converter struct {
	media      MediaResolver
	categories []string
	seen       map[string]bool
	issues     []Issue
}

// ConvertBody は旧記法の本文を新しい記法に変換する。media が nil のときは
// メディアの存在確認をせずに media/<元の名前> として参照する。
func ConvertBody(body string, media MediaResolver) BodyResult {
	c := &converter{media: media, seen: map[string]bool{}}
	var sb strings.Builder
	last, line := 0, 1
	for _, sp := range codeSpans(body) {
		sb.WriteString(c.segment(body[last:sp[0]], line))
		sb.WriteString(body[sp[0]:sp[1]])
		line += strings.Count(body[last:sp[1]], "\n")
		last = sp[1]
	}
	sb.WriteString(c.segment(body[last:], line))
	return BodyResult{Body: dropMarkers(escapeTablePipes(sb.String())), Categories: c.categories, Issues: c.issues}
}

func (c *converter) segment(text string, startLine int) string {
	if text == "" {
		return text
	}
	lineAt := func(s string, off int) int { return startLine + strings.Count(s[:off], "\n") }

	// どの置換も改行の数を変えないので、各段階で求めた行番号は元の文書と一致する
	text = replaceAll(calloutRe, text, func(sub []string, _ int) string {
		out := ":::note"
		if title := strings.TrimSpace(sub[2]); title != "" {
			out += "[" + strings.NewReplacer(`\`, `\\`, `[`, `\[`, `]`, `\]`).Replace(title) + "]"
		}
		return out + `{type="` + calloutTypes[strings.ToLower(sub[1])] + `"}`
	})
	for _, loc := range mathBlockRe.FindAllStringIndex(text, -1) {
		c.issue(lineAt(text, loc[0]), "math", strings.SplitN(text[loc[0]:], "\n", 2)[0], "数式（KaTeX）にはまだ対応していません")
	}
	text = replaceAll(categoryRe, text, func(sub []string, _ int) string {
		c.addCategory(sub[1])
		return marker
	})
	text = replaceAll(attrSpanRe, text, func(sub []string, off int) string {
		out, ok, unsafe := convertAttrSpan(sub[1], sub[2])
		if unsafe {
			c.issue(lineAt(text, off), "unsafe_style", sub[0], "安全でない色指定なので変換せずに残しました")
		}
		if !ok {
			return sub[0]
		}
		return out
	})
	text = replaceAll(inlineCatRe, text, func(sub []string, _ int) string {
		name := strings.TrimSpace(sub[1])
		if label := strings.TrimSpace(sub[2]); label != "" {
			return "[[Category:" + name + "|" + label + "]]"
		}
		return "[[Category:" + name + "]]"
	})
	text = replaceAll(inlineFileRe, text, func(sub []string, off int) string {
		target := strings.TrimSpace(sub[1])
		label := strings.TrimSpace(sub[2])
		if label == "" {
			label = target
		}
		return "[" + label + "](" + encodeURLPath(c.resolveMedia(target, lineAt(text, off), sub[0])) + ")"
	})
	text = replaceAll(fileEmbedRe, text, func(sub []string, off int) string {
		return c.convertFileEmbed(sub[1], sub[0], text, off, lineAt(text, off))
	})
	// 旧 Klados は ![thumb|300px|説明](…) のように、画像の説明にもオプションを書けた
	text = replaceAll(mdImageRe, text, func(sub []string, off int) string {
		if !strings.Contains(sub[1], "|") && !isImageOption(sub[1]) {
			return sub[0]
		}
		target, err := url.PathUnescape(sub[2])
		if err != nil {
			target = sub[2]
		}
		return c.convertFileEmbed(target+"|"+sub[1], sub[0], text, off, lineAt(text, off))
	})
	text = replaceAll(wikiLinkRe, text, func(sub []string, _ int) string {
		return convertWikiLink(sub[1], sub[0])
	})
	text = replaceAll(mediaRefRe, text, func(sub []string, off int) string {
		key, _ := url.PathUnescape(sub[1])
		return "](" + encodeURLPath(c.resolveMedia(key, lineAt(text, off), sub[0])) + ")"
	})
	return text
}

func (c *converter) issue(line int, code, snippet, message string) {
	r := []rune(snippet)
	if len(r) > 80 {
		snippet = string(r[:80]) + "…"
	}
	c.issues = append(c.issues, Issue{Line: line, Code: code, Snippet: snippet, Message: message})
}

func (c *converter) addCategory(name string) {
	name = strings.TrimSpace(name)
	if name == "" || c.seen[strings.ToLower(name)] {
		return
	}
	c.seen[strings.ToLower(name)] = true
	c.categories = append(c.categories, name)
}

func (c *converter) resolveMedia(target string, line int, snippet string) string {
	if isExternal(target) {
		return target
	}
	// [[File:media:ID]] という書き方もある
	target = strings.TrimPrefix(strings.TrimPrefix(target, "klados-"), "media:")
	if c.media != nil {
		if p, ok := c.media.Resolve(target); ok {
			return p
		}
		c.issue(line, "media_missing", snippet, "メディアのエクスポートに見つからないファイルです")
	}
	return "media/" + strings.TrimPrefix(target, "/")
}

// convertFileEmbed は [[File:名前|オプション…|説明]] を image ディレクティブにする。
// 行にそれだけが書かれていればブロック（::image）、文中ならインライン（:image）にする。
func (c *converter) convertFileEmbed(spec, original, text string, off, line int) string {
	parts := strings.Split(spec, "|")
	src := c.resolveMedia(strings.TrimSpace(parts[0]), line, original)
	var caption, alt, align, width, height, frame, link string
	for _, p := range parts[1:] {
		t := strings.TrimSpace(p)
		l := imageOption(t)
		switch {
		case t == "":
		case l == "thumb" || l == "thumbnail":
			frame = "thumb"
		case sizeNoPxRe.MatchString(l):
			m := sizeNoPxRe.FindStringSubmatch(l)
			width, height = m[1], m[2]
		case l == "frame" || l == "frameless" || l == "border":
			frame = l
		case l == "left" || l == "right" || l == "center" || l == "none":
			align = l
		case sizeRe.MatchString(l):
			m := sizeRe.FindStringSubmatch(l)
			width, height = m[1], m[2]
		case strings.HasPrefix(l, "alt="):
			alt = strings.TrimSpace(t[len("alt="):])
		case strings.HasPrefix(l, "link="):
			link = strings.TrimSpace(t[len("link="):])
		default:
			if caption != "" {
				c.issue(line, "image_option", original, "解釈できない画像オプション「"+caption+"」を捨てました")
			}
			caption = t
		}
	}

	var attrs []string
	add := func(k, v string) {
		if v != "" {
			attrs = append(attrs, k+"="+quoteAttr(v))
		}
	}
	add("src", src)
	add("alt", alt)
	add("align", align)
	add("width", width)
	add("height", height)
	add("frame", frame)
	add("link", link)
	directive := "image[" + caption + "]{" + strings.Join(attrs, " ") + "}"
	if standsAlone(text, off, len(original)) {
		return "::" + directive
	}
	return ":" + directive
}

// 旧 Klados が受け付けていた画像オプションの別名
var imageAliases = map[string]string{
	"サムネイル": "thumb", "thumbnail": "thumb",
	"framed": "frame", "enframed": "frame", "フレーム": "frame", "枠": "frame",
	"フレームなし": "frameless", "枠なし": "frameless", "境界線": "border", "ボーダー": "border",
	"右": "right", "右寄せ": "right", "左": "left", "左寄せ": "left",
	"centre": "center", "中央": "center", "中央揃え": "center", "なし": "none", "配置なし": "none",
}

func imageOption(s string) string {
	l := strings.Replace(strings.ToLower(strings.TrimSpace(s)), "ピクセル", "px", 1)
	if a, ok := imageAliases[l]; ok {
		return a
	}
	return l
}

// isImageOption は説明ではなく、大きさや配置の指定として読める文字列かを返す
func isImageOption(s string) bool {
	switch l := imageOption(s); l {
	case "thumb", "frame", "frameless", "border", "left", "right", "center", "none":
		return true
	default:
		return l != "px" && sizeRe.MatchString(l) || sizeNoPxRe.MatchString(l)
	}
}

// standsAlone は text[off:off+n] が行の中で唯一の内容（カテゴリの跡を除く）かを返す
func standsAlone(text string, off, n int) bool {
	start := strings.LastIndexByte(text[:off], '\n') + 1
	end := len(text)
	if i := strings.IndexByte(text[off+n:], '\n'); i >= 0 {
		end = off + n + i
	}
	rest := text[start:off] + text[off+n:end]
	return strings.TrimSpace(strings.ReplaceAll(rest, marker, "")) == ""
}

// convertWikiLink は旧 Wiki リンクの書き方を [[対象|表示名]] にそろえる。
// 外部 URL への Wiki リンクは通常の Markdown リンクにする。
func convertWikiLink(inner, original string) string {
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
	if isExternal(target) {
		if label == "" {
			label = target
		}
		if strings.HasPrefix(strings.ToLower(target), "www.") {
			target = "https://" + target
		}
		return "[" + label + "](" + target + ")"
	}
	target = strings.TrimPrefix(strings.TrimPrefix(target, "./"), "/")
	target = strings.TrimSuffix(strings.TrimSuffix(target, ".md"), ".markdown")
	if label == "" || label == target {
		return "[[" + target + "]]"
	}
	return "[[" + target + "|" + label + "]]"
}

// convertAttrSpan は [文字]{color:red; bg:#fff; u} を :span[文字]{...} にする。
// 旧 Klados が解釈しなかった {foo} などは ok=false で元のまま残す。
func convertAttrSpan(text, attrs string) (out string, ok, unsafe bool) {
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
			name := strings.ToLower(strings.TrimSpace(attrs))
			if !namedColors[name] {
				return "", false, false
			}
			color = name
		}
	}
	if (color != "" && !safeColorRe.MatchString(color)) || (bg != "" && !safeColorRe.MatchString(bg)) {
		return "", false, true
	}
	var a []string
	if color != "" {
		a = append(a, "color="+quoteAttr(color))
	}
	if bg != "" {
		a = append(a, "bg="+quoteAttr(bg))
	}
	if underline {
		a = append(a, "underline")
	}
	return ":span[" + text + "]{" + strings.Join(a, " ") + "}", true, false
}

func quoteAttr(v string) string {
	return `"` + strings.ReplaceAll(v, `"`, "&quot;") + `"`
}

func isExternal(s string) bool {
	lower := strings.ToLower(s)
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "www.") || strings.HasPrefix(lower, "//")
}

// encodeURLPath は Markdown のリンク先に置けるよう各セグメントをエスケープする
func encodeURLPath(p string) string {
	if isExternal(p) {
		return p
	}
	segments := strings.Split(p, "/")
	for i, s := range segments {
		segments[i] = url.PathEscape(s)
	}
	return strings.Join(segments, "/")
}

// dropMarkers はカテゴリタグを取り除いた跡を消す。タグだけの行は行ごと消す。
func dropMarkers(text string) string {
	if !strings.Contains(text, marker) {
		return text
	}
	lines := strings.SplitAfter(text, "\n")
	var sb strings.Builder
	for _, l := range lines {
		if !strings.Contains(l, marker) {
			sb.WriteString(l)
			continue
		}
		stripped := strings.ReplaceAll(l, marker, "")
		if strings.TrimSpace(stripped) == "" {
			continue
		}
		nl := strings.HasSuffix(stripped, "\n")
		stripped = strings.TrimRight(stripped, " \t\n")
		sb.WriteString(stripped)
		if nl {
			sb.WriteString("\n")
		}
	}
	return sb.String()
}

// replaceAll は ReplaceAllStringFunc と同じだが、サブマッチと元の位置を渡す
func replaceAll(re *regexp.Regexp, s string, fn func(sub []string, off int) string) string {
	idx := re.FindAllStringSubmatchIndex(s, -1)
	if idx == nil {
		return s
	}
	var b strings.Builder
	last := 0
	for _, m := range idx {
		sub := make([]string, len(m)/2)
		for i := range sub {
			if m[2*i] >= 0 {
				sub[i] = s[m[2*i]:m[2*i+1]]
			}
		}
		b.WriteString(s[last:m[0]])
		b.WriteString(fn(sub, m[0]))
		last = m[1]
	}
	b.WriteString(s[last:])
	return b.String()
}
