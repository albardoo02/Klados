package handler

import (
	"errors"
	"regexp"
	"strings"
	"unicode"
)

const (
	maxSlugSegmentBytes = 200
	maxSlugBytes        = 512
)

var (
	errInvalidSlug    = errors.New("スラッグが不正です。\\ ? # % と . / .. のパス要素は使用できません")
	slugWhitespaceRe  = regexp.MustCompile(`\s+`)
	markdownExtRe     = regexp.MustCompile(`(?i)\.(?:md|markdown)$`)
	repoSlugReplaceRe = regexp.MustCompile(`[\\?#%:]`)
)

// NormalizePageSlug はフォルダ階層（"Skills/hoge"）を含むスラッグを正規化・検証する。
// フォルダはスラッグのパス要素で表現し、専用のテーブルは持たない。
func NormalizePageSlug(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "./")
	s = strings.Trim(s, "/")
	s = markdownExtRe.ReplaceAllString(s, "")
	if s == "" || strings.ContainsAny(s, `\?#%`) {
		return "", errInvalidSlug
	}

	segments := make([]string, 0, 4)
	for _, seg := range strings.Split(s, "/") {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		if seg == "." || seg == ".." || len(seg) > maxSlugSegmentBytes || hasControlChar(seg) {
			return "", errInvalidSlug
		}
		segments = append(segments, slugWhitespaceRe.ReplaceAllString(seg, "-"))
	}
	if len(segments) == 0 {
		return "", errInvalidSlug
	}
	normalized := strings.Join(segments, "/")
	if len(normalized) > maxSlugBytes {
		return "", errInvalidSlug
	}
	return normalized, nil
}

// NormalizeFolderPath はフォルダパスを正規化する。空文字はルートを表す。
func NormalizeFolderPath(raw string) (string, error) {
	if strings.Trim(strings.TrimSpace(raw), "/") == "" {
		return "", nil
	}
	return NormalizePageSlug(raw)
}

func hasControlChar(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

// isSafeRepoPath は GitHub のツリーから得たパスが安全に扱えるかを検証する（パストラバーサル対策）。
func isSafeRepoPath(p string) bool {
	if p == "" || len(p) > 1024 || strings.HasPrefix(p, "/") || strings.Contains(p, `\`) || hasControlChar(p) {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

// isHiddenRepoPath は .github/ など隠しパスを含むかを返す
func isHiddenRepoPath(p string) bool {
	for _, seg := range strings.Split(p, "/") {
		if strings.HasPrefix(seg, ".") {
			return true
		}
	}
	return false
}

// slugFromRepoPath はコンテンツルートからの相対パスをページのスラッグへ変換する。
//
//	README.md / index.md        -> index（サイトのトップ）
//	Skills/README.md            -> Skills（フォルダのトップ）
//	Skills/hoge.md              -> Skills/hoge
func slugFromRepoPath(rel string) (string, bool) {
	stem := markdownExtRe.ReplaceAllString(rel, "")
	if stem == rel {
		return "", false
	}
	segments := strings.Split(stem, "/")
	last := strings.ToLower(segments[len(segments)-1])
	if last == "readme" || last == "index" {
		segments = segments[:len(segments)-1]
	}
	if len(segments) == 0 {
		return "index", true
	}
	for i, seg := range segments {
		seg = repoSlugReplaceRe.ReplaceAllString(seg, "-")
		segments[i] = slugWhitespaceRe.ReplaceAllString(strings.TrimSpace(seg), "-")
	}
	return NormalizeSlugSegments(segments)
}

// NormalizeSlugSegments は変換済みのパス要素を検証して連結する
func NormalizeSlugSegments(segments []string) (string, bool) {
	slug, err := NormalizePageSlug(strings.Join(segments, "/"))
	return slug, err == nil
}

// normalizeContentRoot は同期対象ディレクトリのパスを正規化する。空文字はリポジトリ全体。
func normalizeContentRoot(raw string) (string, error) {
	root := strings.Trim(strings.TrimSpace(raw), "/")
	root = strings.TrimPrefix(root, "./")
	if root == "" || root == "." {
		return "", nil
	}
	if !isSafeRepoPath(root) {
		return "", errors.New("コンテンツルートのパスが不正です")
	}
	return root, nil
}

// isValidBranchName は git の参照名として明らかに不正なブランチ名を拒否する
func isValidBranchName(b string) bool {
	if b == "" || len(b) > 255 || strings.Contains(b, "..") || strings.HasPrefix(b, "/") ||
		strings.HasSuffix(b, "/") || strings.ContainsAny(b, " ~^:?*[\\") || hasControlChar(b) {
		return false
	}
	return true
}
