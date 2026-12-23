package legacy

import (
	"net/url"
	"regexp"
	"strings"
)

var (
	// GitHub 形式のエクスポートでは Wiki リンクが [表示名](../ページ.md#見出し) になっている
	mdLinkRe = regexp.MustCompile(`(!?)\[([^\[\]\n]+)\]\(([^()\s#]+\.(?i:md|markdown))(#[^()\s]*)?\)`)

	tableDelimRe = regexp.MustCompile(`^[ \t>]*\|?[ \t]*:?-+:?[ \t]*(\|[ \t]*:?-+:?[ \t]*)*\|?[ \t]*$`)
	pipedLinkRe  = regexp.MustCompile(`(\[\[[^\[\]\n|\\]+)\|`)
)

// convertMDLinks は他のページの .md への相対リンクを Wiki リンクにする。
// 相対パスの基準は、GitHub 形式ならページの場所、通常形式ならサイトの最上位。
// pages（ZIP にあるページ）に片方だけがあるときは、あるほうを選ぶ。
func convertMDLinks(body, slug string, docRelative bool, pages map[string]bool) string {
	return outsideCode(body, func(text string) string {
		return replaceAll(mdLinkRe, text, func(sub []string, _ int) string {
			if sub[1] != "" || strings.Contains(sub[3], ":") || isExternal(sub[3]) || strings.Contains(sub[2], "|") {
				return sub[0]
			}
			fromDoc, fromRoot := resolveMDPath(slug, sub[3]), resolveMDPath("", sub[3])
			target, other := fromRoot, fromDoc
			if docRelative {
				target, other = fromDoc, fromRoot
			}
			if !pages[target] && pages[other] {
				target = other
			}
			if target == "" || strings.ContainsAny(target, "[]|#\n") {
				return sub[0]
			}
			if frag, err := url.PathUnescape(sub[4]); err == nil && !strings.ContainsAny(frag, "[]|\n") {
				target += frag
			}
			if sub[2] == target {
				return "[[" + target + "]]"
			}
			return "[[" + target + "|" + sub[2] + "]]"
		})
	})
}

// resolveMDPath は from のページから見た .md への相対パスをページ名にする
func resolveMDPath(from, target string) string {
	var parts []string
	if i := strings.LastIndexByte(from, '/'); i >= 0 && !strings.HasPrefix(target, "/") {
		parts = strings.Split(from[:i], "/")
	}
	target = target[:strings.LastIndexByte(target, '.')]
	for _, seg := range strings.Split(target, "/") {
		if s, err := url.PathUnescape(seg); err == nil {
			seg = s
		}
		switch seg {
		case "", ".":
		case "..":
			if len(parts) > 0 {
				parts = parts[:len(parts)-1]
			}
		default:
			parts = append(parts, seg)
		}
	}
	if len(parts) == 1 && strings.EqualFold(parts[0], "README") {
		return "index"
	}
	return strings.Join(parts, "/")
}

// escapeTablePipes は表の中の [[ページ|表示名]] を [[ページ\|表示名]] にする。
// 旧 Klados は表より先に Wiki リンクを解釈していたが、GFM の表では | がセルの区切りになるため。
func escapeTablePipes(body string) string {
	if !strings.Contains(body, "[[") {
		return body
	}
	lines := strings.SplitAfter(blankCode(body), "\n") // コードブロックの中の表は数えない
	inTable := make([]bool, len(lines))
	for i := 1; i < len(lines); i++ {
		l := strings.TrimRight(lines[i], "\n")
		if !strings.Contains(l, "|") || !tableDelimRe.MatchString(l) || !strings.Contains(lines[i-1], "|") {
			continue
		}
		inTable[i-1] = true
		for j := i; j < len(lines) && strings.TrimSpace(lines[j]) != ""; j++ {
			inTable[j] = true
		}
	}
	line := 0
	return outsideCode(body, func(text string) string {
		var b strings.Builder
		for _, part := range strings.SplitAfter(text, "\n") {
			if line < len(inTable) && inTable[line] {
				part = pipedLinkRe.ReplaceAllString(part, `$1\|`)
			}
			b.WriteString(part)
			if strings.HasSuffix(part, "\n") {
				line++
			}
		}
		return b.String()
	}, func(code string) { line += strings.Count(code, "\n") })
}

// outsideCode はコード以外の部分だけに fn を適用する。onCode はコードの部分ごとに呼ばれる
func outsideCode(body string, fn func(string) string, onCode ...func(string)) string {
	var b strings.Builder
	last := 0
	for _, sp := range codeSpans(body) {
		b.WriteString(fn(body[last:sp[0]]))
		code := body[sp[0]:sp[1]]
		for _, f := range onCode {
			f(code)
		}
		b.WriteString(code)
		last = sp[1]
	}
	b.WriteString(fn(body[last:]))
	return b.String()
}

var wikiTargetRe = regexp.MustCompile(`\[\[([^\[\]\n|#\\]+)(#[^\[\]\n|\\]*)?(\\?\|[^\[\]\n]*)?\]\]`)

// [表示名](ページ名) や [表示名](/ページ名) という、ページへの普通のリンク
var pageLinkRe = regexp.MustCompile(`(!?)\[([^\[\]\n]+)\]\((?:\./|/)?([^()\s#:?]+)(#[^()\s]*)?\)`)

// linkPlainPages はあるページへの普通のリンクを Wiki リンクにする。被リンクに数え、階層のあるページからも切れないようにするため。
// titles は linkByTitle と同じ。無いページへのリンクも、拡張子の無い名前なら Wiki リンクにする（まだ無いページとして見えるように）。
func linkPlainPages(body string, slugs map[string]bool, titles map[string]string) string {
	return escapeTablePipes(outsideCode(body, func(text string) string {
		return replaceAll(pageLinkRe, text, func(sub []string, _ int) string {
			target, err := url.PathUnescape(sub[3])
			if err != nil || sub[1] != "" {
				return sub[0]
			}
			key := linkKey(target)
			if !slugs[key] {
				if slug := titles[key]; slug != "" {
					key = slug
				} else if strings.ContainsAny(target, ".[]|") || strings.HasPrefix(target, "media/") || strings.Contains(sub[0], "](/") {
					return sub[0] // ファイルやほかの経路かもしれないので触らない
				}
			}
			frag, err := url.PathUnescape(sub[4])
			// Wiki リンクの表示名は文字だけなので、装飾のある表示名は普通のリンクのまま行き先を直す
			if err != nil || strings.ContainsAny(sub[2], "|*`<\\~=") || strings.ContainsAny(frag, "[]|") {
				return "[" + sub[2] + "](/wiki/" + encodeURLPath(strings.ReplaceAll(key, " ", "_")) + sub[4] + ")"
			}
			if sub[2] == key && frag == "" {
				return "[[" + key + "]]"
			}
			return "[[" + key + frag + "|" + sub[2] + "]]"
		})
	}))
}

func linkKey(s string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(s, "_", " ")), " ")
}

// linkByTitle はページ名ではなく題で書かれたリンクを、その題のページへのリンクに直す。
// titles は題からページ名への対応で、同じ題のページが複数あるものは空にしておく。
func linkByTitle(body string, slugs map[string]bool, titles map[string]string) (string, int) {
	n := 0
	out := outsideCode(body, func(text string) string {
		return replaceAll(wikiTargetRe, text, func(sub []string, _ int) string {
			key := linkKey(sub[1])
			slug := titles[key]
			if slugs[key] || slug == "" {
				return sub[0]
			}
			n++
			label := sub[3]
			if label == "" {
				label = "|" + strings.TrimSpace(sub[1]) + sub[2]
			}
			return "[[" + slug + sub[2] + label + "]]"
		})
	})
	if n > 0 {
		out = escapeTablePipes(out)
	}
	return out, n
}
