package wiki

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Settings は管理画面で変えられるサイトの設定。空の項目は既定の表示になる
type Settings struct {
	Kind        string // 空なら Wiki、"site" なら普通のサイト
	Private     string // "1" なら、ログインした人だけに見せる
	Title       string // サイトの名前
	Description string // ヘッダーと、共有したときに出る説明
	Accent      string // 基調の色（#rrggbb）
	Font        string // Fonts のどれか
	Background  string // 背景の色（#rrggbb）。明るい表示だけに使う
	TextColor   string // 文字の色（#rrggbb）。同じ
	Radius      string // 角の丸み（px）。0〜32
	Width       string // 本文の幅。narrow / wide
	Space       string // 余白。compact / roomy
	Headings    string // 見出しの飾り。plain / bar / fill
	Header      string // サイトのヘッダー。center / accent
	Dark        string // "off" なら暗い表示を使わない
	CSS         string // 自由に書く CSS
	Logo        string // メディアの名前。ヘッダーとタブのアイコンに使う
	ShareImage  string // メディアの名前。共有したときに出る画像
}

// IsSite は、Wiki ではなく普通のサイトとして見せるかを返す
func (st Settings) IsSite() bool { return st.Kind == "site" }

// Fonts は選べる書体
var Fonts = []string{"", "mono", "serif"}

// デザインの選択肢。空は標準
var (
	Widths        = []string{"", "narrow", "wide"}
	Spaces        = []string{"", "compact", "roomy"}
	HeadingStyles = []string{"", "plain", "bar", "fill"}
	HeaderStyles  = []string{"", "center", "accent"}
)

var accentRe = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

func (st *Settings) fields() map[string]*string {
	return map[string]*string{
		"kind":    &st.Kind,
		"private": &st.Private,
		"title":   &st.Title, "description": &st.Description, "accent": &st.Accent,
		"font": &st.Font, "background": &st.Background, "text_color": &st.TextColor, "radius": &st.Radius, "width": &st.Width,
		"space": &st.Space, "headings": &st.Headings, "header": &st.Header, "dark": &st.Dark, "css": &st.CSS, "logo": &st.Logo, "share_image": &st.ShareImage,
	}
}

// SettingKeys は設定の項目名
var SettingKeys = []string{"kind", "private", "title", "description", "accent", "font", "background", "text_color", "radius", "width", "space", "headings", "header", "dark", "css", "logo", "share_image"}

// Get は項目の値を返す
func (st Settings) Get(key string) string {
	if p, ok := st.fields()[key]; ok {
		return *p
	}
	return ""
}

// Set は項目の値を変える。知らない項目なら false を返す
func (st *Settings) Set(key, value string) bool {
	p, ok := st.fields()[key]
	if ok {
		*p = value
	}
	return ok
}

// Settings はサイトの設定を返す
func (s *Service) Settings(ctx context.Context) (Settings, error) {
	var st Settings
	rows, err := s.db.QueryContext(ctx, `SELECT key, value FROM settings`)
	if err != nil {
		return st, err
	}
	defer rows.Close()
	f := st.fields()
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return st, err
		}
		if p, ok := f[k]; ok {
			*p = v
		}
	}
	return st, rows.Err()
}

// SettingsError は利用者に見せる、設定の誤り
type SettingsError string

func (e SettingsError) Error() string { return string(e) }

// SaveSettings は設定を確かめて保存する
func (s *Service) SaveSettings(ctx context.Context, st Settings) error {
	f := st.fields()
	for _, p := range f {
		*p = strings.TrimSpace(*p)
	}
	switch {
	case st.Private != "" && st.Private != "1":
		return SettingsError("private は 1 か空にしてください")
	case st.Kind != "" && st.Kind != "site":
		return SettingsError("知らないサイトの種類です")
	case utf8.RuneCountInString(st.Title) > 60:
		return SettingsError("サイトの名前は 60 文字までです")
	case utf8.RuneCountInString(st.Description) > 200:
		return SettingsError("説明は 200 文字までです")
	case st.Accent != "" && !accentRe.MatchString(st.Accent):
		return SettingsError("色は #3b82f6 のように指定してください")
	}
	for _, c := range []string{st.Background, st.TextColor} {
		if c != "" && !accentRe.MatchString(c) {
			return SettingsError("色は #ffffff のように指定してください")
		}
	}
	if n, err := strconv.Atoi(st.Radius); st.Radius != "" && (err != nil || n < 0 || n > 32) {
		return SettingsError("角の丸みは 0〜32 の数字にしてください")
	}
	for _, c := range [][]string{append([]string{st.Width}, Widths...), append([]string{st.Space}, Spaces...), append([]string{st.Headings}, HeadingStyles...), append([]string{st.Header}, HeaderStyles...), {st.Dark, "", "off"}} {
		if !contains(c[1:], c[0]) {
			return SettingsError("知らないデザインの指定です: " + c[0])
		}
	}
	if len(st.CSS) > 100<<10 {
		return SettingsError("CSS は 100 KB までです")
	}
	known := false
	for _, n := range Fonts {
		known = known || n == st.Font
	}
	if !known {
		return SettingsError("知らない書体です")
	}
	for _, p := range []*string{&st.Logo, &st.ShareImage} {
		if *p = strings.TrimPrefix(*p, "media/"); *p == "" {
			continue
		}
		var mime string
		err := s.db.QueryRowContext(ctx, `SELECT mime FROM media WHERE name = ?`, *p).Scan(&mime)
		if errors.Is(err, sql.ErrNoRows) || err == nil && !strings.HasPrefix(mime, "image/") {
			return SettingsError(fmt.Sprintf("「%s」という画像がメディアにありません", *p))
		}
		if err != nil {
			return err
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for k, p := range f {
		if _, err := tx.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value`, k, *p); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Summary はページの説明（description か、本文の先頭）を返す
func (s *Service) Summary(ctx context.Context, pageID int64) (string, error) {
	var out string
	err := s.db.QueryRowContext(ctx, `SELECT CASE WHEN p.description <> '' THEN p.description
		ELSE COALESCE((SELECT substr(f.body, 1, ?) FROM pages_fts f WHERE f.rowid = p.id), '') END FROM pages p WHERE p.id = ?`, excerptLen, pageID).Scan(&out)
	return out, err
}

// RandomPage は公開中のページを無作為に 1 つ返す
func (s *Service) RandomPage(ctx context.Context) (string, error) {
	var slug string
	err := s.db.QueryRowContext(ctx, `SELECT p.slug FROM pages p WHERE p.redirect_to IS NULL AND `+visible+`
		AND p.slug NOT LIKE 'Klados:%' AND p.slug NOT LIKE 'Category:%' ORDER BY random() LIMIT 1`).Scan(&slug)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return slug, err
}
