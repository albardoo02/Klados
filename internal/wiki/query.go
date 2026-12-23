package wiki

import (
	"context"
	"strings"
	"time"
)

// PageRef は一覧に出すページ
type PageRef struct {
	Slug      string
	Title     string
	Draft     bool
	PublishAt time.Time // 公開する時刻。ゼロなら指定なし
	UpdatedAt time.Time
	Snippet   string // 検索結果の抜粋（HTML エスケープ済みではない）
}

func (s *Service) pageRefs(ctx context.Context, query string, args ...any) ([]PageRef, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PageRef
	for rows.Next() {
		var p PageRef
		var updated string
		var publish int64
		if err := rows.Scan(&p.Slug, &p.Title, &p.Draft, &publish, &updated); err != nil {
			return nil, err
		}
		p.UpdatedAt, p.PublishAt = parseTime(updated), fromUnix(publish)
		out = append(out, p)
	}
	return out, rows.Err()
}

// Backlinks は slug へリンクしているページを返す
func (s *Service) Backlinks(ctx context.Context, slug string, withDrafts bool) ([]PageRef, error) {
	return s.pageRefs(ctx, `SELECT p.slug, p.title, p.draft, p.publish_at, p.updated_at FROM pages p JOIN links l ON l.from_id = p.id
		WHERE l.to_slug = ? AND (`+visible+` OR ?) AND p.redirect_to IS NULL AND p.slug NOT LIKE 'Klados:%' ORDER BY p.slug`, slug, withDrafts)
}

// CategoryMembers はカテゴリに属するページを返す（並び順は position、次に名前）
func (s *Service) CategoryMembers(ctx context.Context, name string, withDrafts bool) ([]PageRef, error) {
	return s.pageRefs(ctx, `SELECT p.slug, p.title, p.draft, p.publish_at, p.updated_at FROM pages p JOIN page_categories c ON c.page_id = p.id
		WHERE c.name = ? AND (`+visible+` OR ?) ORDER BY p.position, p.slug`, name, withDrafts)
}

// Category はカテゴリ名とページ数
type Category struct {
	Name  string
	Count int
}

// Categories はカテゴリの一覧を返す
func (s *Service) Categories(ctx context.Context) ([]Category, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT c.name, count(*) FROM page_categories c JOIN pages p ON p.id = c.page_id
		WHERE `+visible+` GROUP BY c.name ORDER BY c.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Category
	for rows.Next() {
		var c Category
		if err := rows.Scan(&c.Name, &c.Count); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// AllPages はすべてのページを名前順に返す（転送用のページは除く）
func (s *Service) AllPages(ctx context.Context, withDrafts bool) ([]PageRef, error) {
	return s.pageRefs(ctx, `SELECT p.slug, p.title, p.draft, p.publish_at, p.updated_at FROM pages p
		WHERE p.redirect_to IS NULL AND (`+visible+` OR ?) ORDER BY p.slug`, withDrafts)
}

// WantedPages はリンクされているのに存在しないページ名を返す
func (s *Service) WantedPages(ctx context.Context) ([]Category, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT l.to_slug, count(*) FROM links l
		WHERE NOT EXISTS (SELECT 1 FROM pages p WHERE p.slug = l.to_slug) AND l.to_slug NOT LIKE 'Category:%'
			AND EXISTS (SELECT 1 FROM pages f WHERE f.id = l.from_id AND f.slug NOT LIKE 'Klados:%')
		GROUP BY l.to_slug ORDER BY count(*) DESC, l.to_slug LIMIT 500`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Category
	for rows.Next() {
		var c Category
		if err := rows.Scan(&c.Name, &c.Count); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// Search は題と本文から探す。3 文字以上は全文検索（trigram）、それより短い語は部分一致で探す。
func (s *Service) Search(ctx context.Context, q string, withDrafts bool, limit int) ([]PageRef, error) {
	terms := strings.Fields(q)
	if len(terms) == 0 {
		return nil, nil
	}
	var where []string
	var args []any
	var fts []string
	for _, t := range terms {
		if len([]rune(t)) >= 3 {
			fts = append(fts, `"`+strings.ReplaceAll(t, `"`, `""`)+`"`)
		} else {
			where = append(where, `(f.title LIKE ? ESCAPE '\' OR f.body LIKE ? ESCAPE '\')`)
			like := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(t) + "%"
			args = append(args, like, like)
		}
	}
	snippet := `substr(f.body, 1, 80)`
	if len(fts) > 0 {
		snippet = `snippet(pages_fts, 1, '', '', '…', 16)`
	}
	query := `SELECT p.slug, p.title, p.draft, p.publish_at, p.updated_at, ` + snippet + ` FROM pages_fts f JOIN pages p ON p.id = f.rowid WHERE p.redirect_to IS NULL AND (` + visible + ` OR ?)`
	all := append([]any{withDrafts}, args...)
	if len(fts) > 0 {
		query += ` AND pages_fts MATCH ?`
		all = append([]any{withDrafts, strings.Join(fts, " AND ")}, args...)
	}
	for _, w := range where {
		query += " AND " + w
	}
	if len(fts) > 0 {
		query += ` ORDER BY rank`
	} else {
		query += ` ORDER BY p.updated_at DESC`
	}
	query += ` LIMIT ?`
	all = append(all, limit)
	rows, err := s.db.QueryContext(ctx, query, all...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PageRef
	for rows.Next() {
		var p PageRef
		var updated string
		var publish int64
		if err := rows.Scan(&p.Slug, &p.Title, &p.Draft, &publish, &updated, &p.Snippet); err != nil {
			return nil, err
		}
		p.UpdatedAt, p.PublishAt = parseTime(updated), fromUnix(publish)
		out = append(out, p)
	}
	return out, rows.Err()
}
