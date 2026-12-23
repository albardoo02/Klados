// Package wiki は Wiki の操作（保存・履歴・リンク・カテゴリ・検索・ユーザー）をまとめる。
// HTTP の層はこのパッケージを呼ぶだけにする。
package wiki

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"html"
	"html/template"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/albardoo02/klados/internal/markup"
	"github.com/albardoo02/klados/internal/render"
	"gopkg.in/yaml.v3"
)

var (
	ErrNotFound = errors.New("ページがありません")
	ErrConflict = errors.New("編集中に他の人がページを更新しました")
	ErrExists   = errors.New("同じ名前のページがすでにあります")
)

// Page は保存されたページ
type Page struct {
	ID         int64
	Slug       string
	Title      string
	Source     string
	HTML       template.HTML
	Draft      bool
	Position   int
	RedirectTo string
	RevisionID int64
	Categories []string
	Type       string // 記事なら TypePost、普通のページなら空
	// PublishAt は公開する時刻。ゼロなら指定なし（公開してよいかは Public で確かめる）
	PublishAt time.Time
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Service は Wiki の操作の入口
type Service struct {
	db        *sql.DB
	renderer  *render.Renderer
	media     string // メディアを置くディレクトリ
	now       func() time.Time
	log       *slog.Logger
	policies  []EditPolicy
	onSaved   []func(context.Context, SavedEvent)
	onDeleted []func(context.Context, DeletedEvent)
	onEvent   []func(context.Context, Event)
	events    []EventKind // 拡張が加えた出来事の種類
	hooks     sync.WaitGroup
	fetch     *http.Client // 外部の画像の取り込みに使う
}

// New は Service を作る。mediaDir はアップロードされたファイルを置くディレクトリ
func New(db *sql.DB, mediaDir string) *Service {
	s := &Service{db: db, media: mediaDir, now: func() time.Time { return time.Now().UTC() }, log: slog.Default(), fetch: newFetchClient()}
	s.renderer = render.New(render.Options{})
	s.renderer.Register(postsBlock)
	return s
}

// Ping はデータベースを読めるかを確かめる
func (s *Service) Ping(ctx context.Context) error {
	var n int
	return s.db.QueryRowContext(ctx, `SELECT count(*) FROM (SELECT 1 FROM pages LIMIT 1)`).Scan(&n)
}

// Renderer はページの描画に使う Renderer を返す（ブロック定義の一覧などに使う）
func (s *Service) Renderer() *render.Renderer { return s.renderer }

const timeFormat = time.RFC3339Nano

func parseTime(s string) time.Time {
	t, _ := time.Parse(timeFormat, s)
	return t
}

// meta はページ先頭の frontmatter のうち Wiki が使う部分
type meta struct {
	Title       string
	Draft       bool
	Position    int
	Categories  []string
	Redirect    string
	Type        string
	Description string
	Date        time.Time
	Layout      string
}

func parseMeta(fm string) (meta, error) {
	var m meta
	body := strings.TrimSuffix(strings.TrimRight(fm, "\n"), "---")
	body = strings.TrimPrefix(body, "---\n")
	if strings.TrimSpace(body) == "" {
		return m, nil
	}
	var raw map[string]any
	if err := yaml.Unmarshal([]byte(body), &raw); err != nil {
		return m, fmt.Errorf("frontmatter を読めません: %w", err)
	}
	if v, ok := raw["title"].(string); ok {
		m.Title = strings.TrimSpace(v)
	}
	if v, ok := raw["draft"].(bool); ok {
		m.Draft = v
	}
	if v, ok := raw["position"].(int); ok {
		m.Position = v
	}
	if v, ok := raw["redirect"].(string); ok {
		m.Redirect = strings.TrimSpace(v)
	}
	if v, ok := raw["type"].(string); ok {
		m.Type = strings.ToLower(strings.TrimSpace(v))
	}
	if v, ok := raw["layout"].(string); ok {
		m.Layout = strings.ToLower(strings.TrimSpace(v))
	}
	if v, ok := raw["description"].(string); ok {
		m.Description = strings.Join(strings.Fields(v), " ")
	}
	if raw["date"] != nil {
		// YAML の日時は時差なしだと UTC になるので、書かれた文字のまま読む
		var d struct {
			Date yaml.Node `yaml:"date"`
		}
		if err := yaml.Unmarshal([]byte(body), &d); err != nil {
			return m, fmt.Errorf("frontmatter を読めません: %w", err)
		}
		t, err := parseDate(d.Date.Value)
		if err != nil {
			return m, err // 誤った日時を無視すると、予約のつもりの記事がすぐ公開されてしまう
		}
		m.Date = t
	}
	switch v := raw["categories"].(type) {
	case string:
		for _, c := range strings.Split(v, ",") {
			if c = strings.TrimSpace(c); c != "" {
				m.Categories = append(m.Categories, c)
			}
		}
	case []any:
		for _, c := range v {
			if str, ok := c.(string); ok && strings.TrimSpace(str) != "" {
				m.Categories = append(m.Categories, strings.TrimSpace(str))
			}
		}
	}
	return m, nil
}

// Landing は、題や目次を出さずに全幅で見せるページ（frontmatter の layout: landing）かを返す
func (p *Page) Landing() bool {
	doc, _ := markup.Parse(p.Source)
	m, err := parseMeta(doc.Frontmatter)
	return err == nil && m.Layout == "landing"
}

// querier は *sql.DB と *sql.Tx の共通部分
type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// links は保存中のトランザクションから Wiki リンクの存在を引く
type links struct {
	ctx   context.Context
	q     querier
	cache map[string]bool
}

func (l *links) Resolve(target string) (string, bool) {
	slug, err := NormalizeSlug(target)
	if err != nil {
		return "#", false
	}
	if _, ok := IsCategory(slug); ok {
		return URL(slug), true // カテゴリページは中身が無くても一覧として表示できる
	}
	if exists, ok := l.cache[slug]; ok {
		return URL(slug), exists
	}
	var one int
	err = l.q.QueryRowContext(l.ctx, `SELECT 1 FROM pages WHERE slug = ?`, slug).Scan(&one)
	l.cache[slug] = err == nil
	return URL(slug), err == nil
}

// Page はページを返す
func (s *Service) Page(ctx context.Context, slug string) (*Page, error) {
	return getPage(ctx, s.db, slug)
}

func getPage(ctx context.Context, q querier, slug string) (*Page, error) {
	p := &Page{}
	var redirect sql.NullString
	var rev sql.NullInt64
	var publish int64
	var created, updated string
	err := q.QueryRowContext(ctx, `SELECT id, slug, title, source, html, draft, position, redirect_to, revision_id, type, publish_at, created_at, updated_at
		FROM pages WHERE slug = ?`, slug).Scan(&p.ID, &p.Slug, &p.Title, &p.Source, &p.HTML, &p.Draft, &p.Position, &redirect, &rev, &p.Type, &publish, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	p.RedirectTo, p.RevisionID = redirect.String, rev.Int64
	p.CreatedAt, p.UpdatedAt, p.PublishAt = parseTime(created), parseTime(updated), fromUnix(publish)
	rows, err := q.QueryContext(ctx, `SELECT name FROM page_categories WHERE page_id = ? ORDER BY name`, p.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return nil, err
		}
		p.Categories = append(p.Categories, c)
	}
	return p, rows.Err()
}

// SaveInput はページの保存内容
type SaveInput struct {
	Slug    string
	Source  string
	Summary string
	User    *User // nil なら UserName を使う（移行など）
	// UserName は User が nil のときの記録名
	UserName string
	// BaseRevision は編集を始めたときの版。0 なら確認しない（新規作成・移行）
	BaseRevision int64
	// At は版の日時。ゼロなら現在時刻
	At time.Time
}

// SaveResult は保存の結果
type SaveResult struct {
	Page    *Page
	Issues  []markup.Issue
	Changed bool // 内容が同じで新しい版を作らなかったときは false
}

// Save はページを保存し、新しい版を作る。記法の誤りは保存を止めず Issues として返す。
func (s *Service) Save(ctx context.Context, in SaveInput) (*SaveResult, error) {
	slug, err := NormalizeSlug(in.Slug)
	if err != nil {
		return nil, err
	}
	if in.User != nil {
		if err := s.CanEdit(ctx, in.User, slug); err != nil {
			return nil, err
		}
	}
	source := strings.ReplaceAll(in.Source, "\r\n", "\n")
	doc, issues := markup.Parse(source)
	m, err := parseMeta(doc.Frontmatter)
	if err != nil {
		return nil, err
	}
	at := in.At
	if at.IsZero() {
		at = s.now()
	}
	userID, userName := sql.NullInt64{}, in.UserName
	if in.User != nil {
		userID, userName = sql.NullInt64{Int64: in.User.ID, Valid: true}, in.User.Name
	}
	if userName == "" {
		userName = "unknown"
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	cur, err := getPage(ctx, tx, slug)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	if cur != nil {
		if in.BaseRevision != 0 && in.BaseRevision != cur.RevisionID {
			return nil, ErrConflict
		}
		if cur.Source == source {
			return &SaveResult{Page: cur, Issues: issues}, nil
		}
	}

	res := s.renderer.RenderWith(doc, &links{ctx: ctx, q: tx, cache: map[string]bool{}})
	issues = append(issues, res.Issues...)
	title := m.Title
	if title == "" {
		title = defaultTitle(slug)
	}
	redirect, ok := redirectTarget(m, slug)
	if !ok {
		issues = append(issues, markup.Issue{Line: 1, Message: "redirect の転送先が正しくありません"})
	}
	ts := at.UTC().Format(timeFormat)
	publish := publishAt(m, cur, at)

	var pageID int64
	created := cur == nil
	if created {
		r, err := tx.ExecContext(ctx, `INSERT INTO pages (slug, title, source, html, draft, position, redirect_to, type, description, publish_at, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, slug, title, source, string(res.HTML), m.Draft, m.Position, redirect, m.Type, m.Description, publish, ts, ts)
		if err != nil {
			return nil, err
		}
		pageID, _ = r.LastInsertId()
	} else {
		pageID = cur.ID
		if _, err := tx.ExecContext(ctx, `UPDATE pages SET title = ?, source = ?, html = ?, draft = ?, position = ?, redirect_to = ?, type = ?, description = ?, publish_at = ?, updated_at = ?
			WHERE id = ?`, title, source, string(res.HTML), m.Draft, m.Position, redirect, m.Type, m.Description, publish, ts, pageID); err != nil {
			return nil, err
		}
	}
	r, err := tx.ExecContext(ctx, `INSERT INTO revisions (page_id, slug, title, source, user_id, user_name, summary, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, pageID, slug, title, source, userID, userName, strings.TrimSpace(in.Summary), ts)
	if err != nil {
		return nil, err
	}
	revID, _ := r.LastInsertId()
	if _, err := tx.ExecContext(ctx, `UPDATE pages SET revision_id = ? WHERE id = ?`, revID, pageID); err != nil {
		return nil, err
	}
	// 予約なら、時刻が来たときに知らせる。時刻が来た直後の編集で、まだ知らせていない印を消さないようにする
	scheduled := !m.Draft && publish > time.Now().Unix()
	keep := cur != nil && cur.Public() && !m.Draft && !scheduled
	if _, err := tx.ExecContext(ctx, `UPDATE pages SET announce = CASE WHEN ? THEN 1 WHEN ? THEN announce ELSE 0 END WHERE id = ?`, scheduled, keep, pageID); err != nil {
		return nil, err
	}
	if err := s.index(ctx, tx, pageID, title, res.HTML, res.Links, m.Categories); err != nil {
		return nil, err
	}
	if err := saveForms(ctx, tx, pageID, doc); err != nil {
		return nil, err
	}
	if created {
		// 赤リンクだったページを青リンクにする
		if err := s.rerenderLinkers(ctx, tx, slug); err != nil {
			return nil, err
		}
	}
	page, err := getPage(ctx, tx, slug)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.notifySaved(ctx, SavedEvent{Page: page, User: in.User, Summary: strings.TrimSpace(in.Summary), Created: created,
		Published: page.Public() && (cur == nil || !cur.Public())})
	return &SaveResult{Page: page, Issues: issues, Changed: true}, nil
}

// redirectTarget は frontmatter の redirect を転送先にする。指定が正しくなければ ok は false
func redirectTarget(m meta, slug string) (target sql.NullString, ok bool) {
	if m.Redirect == "" {
		return target, true
	}
	r, err := NormalizeSlug(m.Redirect)
	if err != nil || r == slug {
		return target, false
	}
	return sql.NullString{String: r, Valid: true}, true
}

// index はリンク・カテゴリ・全文検索の索引を作り直す
func (s *Service) index(ctx context.Context, tx *sql.Tx, pageID int64, title string, body template.HTML, targets, categories []string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM links WHERE from_id = ?`, pageID); err != nil {
		return err
	}
	for _, t := range targets {
		slug, err := NormalizeSlug(t)
		if err != nil {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO links (from_id, to_slug) VALUES (?, ?)`, pageID, slug); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM page_categories WHERE page_id = ?`, pageID); err != nil {
		return err
	}
	for _, c := range categories {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO page_categories (page_id, name) VALUES (?, ?)`, pageID, c); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM pages_fts WHERE rowid = ?`, pageID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO pages_fts (rowid, title, body) VALUES (?, ?, ?)`, pageID, title, htmlText(body))
	return err
}

var tagRe = regexp.MustCompile(`<[^>]*>`)

// htmlText は描画した HTML から検索用の文字だけを取り出す
func htmlText(h template.HTML) string {
	return strings.Join(strings.Fields(html.UnescapeString(tagRe.ReplaceAllString(string(h), " "))), " ")
}

// rerenderLinkers は slug へリンクしているページを描画し直す（リンクの色を変えるため）
func (s *Service) rerenderLinkers(ctx context.Context, tx *sql.Tx, slug string) error {
	rows, err := tx.QueryContext(ctx, `SELECT p.id, p.source FROM pages p JOIN links l ON l.from_id = p.id WHERE l.to_slug = ?`, slug)
	if err != nil {
		return err
	}
	type item struct {
		id     int64
		source string
	}
	var items []item
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.id, &it.source); err != nil {
			rows.Close()
			return err
		}
		items = append(items, it)
	}
	rows.Close()
	lk := &links{ctx: ctx, q: tx, cache: map[string]bool{}}
	for _, it := range items {
		doc, _ := markup.Parse(it.source)
		res := s.renderer.RenderWith(doc, lk)
		if _, err := tx.ExecContext(ctx, `UPDATE pages SET html = ? WHERE id = ?`, string(res.HTML), it.id); err != nil {
			return err
		}
	}
	return nil
}

// Preview は保存せずに描画する（編集画面のプレビュー用）
func (s *Service) Preview(ctx context.Context, source string) (template.HTML, []markup.Issue) {
	doc, issues := markup.Parse(strings.ReplaceAll(source, "\r\n", "\n"))
	if _, err := parseMeta(doc.Frontmatter); err != nil {
		issues = append(issues, markup.Issue{Line: 1, Message: err.Error()})
	}
	res := s.renderer.RenderWith(doc, &links{ctx: ctx, q: s.db, cache: map[string]bool{}})
	out, err := s.Expand(ctx, res.HTML)
	if err != nil {
		s.log.Error("プレビューの記事一覧を作れません", "err", err)
		out = res.HTML
	}
	return out, append(issues, res.Issues...)
}

// Move はページの名前を変え、元の名前には転送用のページを残す
func (s *Service) Move(ctx context.Context, from, to string, user *User, reason string) error {
	src, err := NormalizeSlug(from)
	if err != nil {
		return err
	}
	dst, err := NormalizeSlug(to)
	if err != nil {
		return err
	}
	if src == dst {
		return nil
	}
	if user != nil {
		for _, slug := range []string{src, dst} {
			if err := s.CanEdit(ctx, user, slug); err != nil {
				return err
			}
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := getPage(ctx, tx, src); err != nil {
		return err
	}
	if _, err := getPage(ctx, tx, dst); err == nil {
		return ErrExists
	} else if !errors.Is(err, ErrNotFound) {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE pages SET slug = ? WHERE slug = ?`, dst, src); err != nil {
		return err
	}
	if err := s.rerenderLinkers(ctx, tx, dst); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	summary := fmt.Sprintf("%s から %s へ移動", src, dst)
	if reason != "" {
		summary += "（" + reason + "）"
	}
	_, err = s.Save(ctx, SaveInput{Slug: src, Source: "---\nredirect: " + yamlString(dst) + "\n---\n", Summary: summary, User: user})
	return err
}

func yamlString(s string) string {
	b, _ := yaml.Marshal(s)
	return strings.TrimSpace(string(b))
}
