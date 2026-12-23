package wiki

import (
	"errors"
	"net/url"
	"strings"
	"unicode"
)

// ErrBadSlug はページ名として使えない文字列
var ErrBadSlug = errors.New("ページ名に使えない文字が含まれています")

const maxSlugLen = 200

// CategoryPrefix はカテゴリページの名前の前に付ける
const CategoryPrefix = "Category:"

// NormalizeSlug はページ名を正規化する。前後の空白と / を落とし、連続する空白は 1 つにする。
// 「カテゴリ:」も Category: にそろえる。
func NormalizeSlug(s string) (string, error) {
	s = strings.TrimSpace(strings.ReplaceAll(s, "_", " "))
	s = strings.Join(strings.Fields(s), " ")
	s = strings.Trim(s, "/")
	if rest, ok := cutPrefixFold(s, "カテゴリ:"); ok {
		s = CategoryPrefix + strings.TrimSpace(rest)
	} else if rest, ok := cutPrefixFold(s, CategoryPrefix); ok {
		s = CategoryPrefix + strings.TrimSpace(rest)
	}
	if s == "" || len(s) > maxSlugLen || s == CategoryPrefix {
		return "", ErrBadSlug
	}
	segs := strings.Split(s, "/")
	for i, seg := range segs {
		seg = strings.TrimSpace(seg)
		if seg == "" || seg == "." || seg == ".." {
			return "", ErrBadSlug
		}
		segs[i] = seg
	}
	s = strings.Join(segs, "/")
	for _, r := range s {
		if unicode.IsControl(r) || strings.ContainsRune(`#?[]{}|<>\`, r) {
			return "", ErrBadSlug
		}
	}
	return s, nil
}

func cutPrefixFold(s, prefix string) (string, bool) {
	if len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix) {
		return s[len(prefix):], true
	}
	return s, false
}

// IsCategory はカテゴリページの名前かを返す
func IsCategory(slug string) (string, bool) {
	if strings.HasPrefix(slug, CategoryPrefix) {
		return slug[len(CategoryPrefix):], true
	}
	return "", false
}

// URL はページの URL を返す（空白は _ にする）
func URL(slug string) string {
	segs := strings.Split(strings.ReplaceAll(slug, " ", "_"), "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return "/wiki/" + strings.Join(segs, "/")
}

// Title はページ名から既定の題を作る（最後の / より後ろ）
func defaultTitle(slug string) string {
	if i := strings.LastIndexByte(slug, '/'); i >= 0 {
		return slug[i+1:]
	}
	return slug
}
