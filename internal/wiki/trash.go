package wiki

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/albardoo02/klados/internal/markup"
)

// Trashed はゴミ箱にあるページ
type Trashed struct {
	ID        int64
	Slug      string
	Title     string
	UserName  string // 削除した人
	Revisions int
	DeletedAt time.Time
}

// Revert はページを過去の版の内容に戻す。履歴は消さず、新しい版として保存する。
// base は画面を開いたときの最新の版で、その後に更新されていれば ErrConflict を返す。
func (s *Service) Revert(ctx context.Context, revisionID, base int64, user *User) (*SaveResult, error) {
	rev, err := s.Revision(ctx, revisionID)
	if err != nil {
		return nil, err
	}
	return s.Save(ctx, SaveInput{
		Slug: rev.Slug, Source: rev.Source, User: user, BaseRevision: base,
		Summary: fmt.Sprintf("版 %d（%s）に戻す", rev.ID, rev.UserName),
	})
}

// Delete はページを履歴ごとゴミ箱へ移す（管理者用）
func (s *Service) Delete(ctx context.Context, slug string, user *User) error {
	name := "unknown"
	if user != nil {
		if err := s.CanEdit(ctx, user, slug); err != nil {
			return err
		}
		name = user.Name
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	p, err := getPage(ctx, tx, slug)
	if err != nil {
		return err
	}
	r, err := tx.ExecContext(ctx, `INSERT INTO trash (slug, title, user_name, created_at, deleted_at) VALUES (?, ?, ?, ?, ?)`,
		p.Slug, p.Title, name, p.CreatedAt.Format(timeFormat), s.now().Format(timeFormat))
	if err != nil {
		return err
	}
	id, _ := r.LastInsertId()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO trash_revisions (trash_id, seq, slug, title, source, user_id, user_name, summary, created_at)
			SELECT ?, id, slug, title, source, user_id, user_name, summary, created_at FROM revisions WHERE page_id = ?`, []any{id, p.ID}},
		{`DELETE FROM pages_fts WHERE rowid = ?`, []any{p.ID}},
		{`DELETE FROM pages WHERE id = ?`, []any{p.ID}},
	} {
		if _, err := tx.ExecContext(ctx, q.sql, q.args...); err != nil {
			return err
		}
	}
	if err := s.rerenderLinkers(ctx, tx, slug); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.notifyDeleted(ctx, DeletedEvent{Page: p, User: user})
	return nil
}

// Trash はゴミ箱の中身を新しい順に返す
func (s *Service) Trash(ctx context.Context) ([]Trashed, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT t.id, t.slug, t.title, t.user_name, t.deleted_at,
			(SELECT count(*) FROM trash_revisions r WHERE r.trash_id = t.id)
		FROM trash t ORDER BY t.id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Trashed
	for rows.Next() {
		var t Trashed
		var deleted string
		if err := rows.Scan(&t.ID, &t.Slug, &t.Title, &t.UserName, &deleted, &t.Revisions); err != nil {
			return nil, err
		}
		t.DeletedAt = parseTime(deleted)
		out = append(out, t)
	}
	return out, rows.Err()
}

// Restore はゴミ箱のページを履歴ごと元の名前に戻し、その名前を返す。
// 同じ名前のページが作られていれば ErrExists を返す。
func (s *Service) Restore(ctx context.Context, id int64, user *User) (string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var slug, created, source, updated string
	err = tx.QueryRowContext(ctx, `SELECT t.slug, t.created_at, r.source, r.created_at
		FROM trash t JOIN trash_revisions r ON r.trash_id = t.id WHERE t.id = ? ORDER BY r.seq DESC LIMIT 1`, id).
		Scan(&slug, &created, &source, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	if user != nil {
		if err := s.CanEdit(ctx, user, slug); err != nil {
			return "", err
		}
	}
	if _, err := getPage(ctx, tx, slug); err == nil {
		return "", ErrExists
	} else if !errors.Is(err, ErrNotFound) {
		return "", err
	}

	doc, _ := markup.Parse(source)
	m, err := parseMeta(doc.Frontmatter)
	if err != nil {
		return "", err
	}
	if m.Title == "" {
		m.Title = defaultTitle(slug)
	}
	redirect, _ := redirectTarget(m, slug)
	r, err := tx.ExecContext(ctx, `INSERT INTO pages (slug, title, source, html, draft, position, redirect_to, type, description, publish_at, created_at, updated_at)
		VALUES (?, ?, ?, '', ?, ?, ?, ?, ?, ?, ?, ?)`, slug, m.Title, source, m.Draft, m.Position, redirect, m.Type, m.Description,
		publishAt(m, nil, parseTime(created)), created, updated)
	if err != nil {
		return "", err
	}
	pageID, _ := r.LastInsertId()
	// 版の番号は削除後に使われていることがあるので、順番だけを保って付け直す
	if _, err := tx.ExecContext(ctx, `INSERT INTO revisions (page_id, slug, title, source, user_id, user_name, summary, created_at)
		SELECT ?, slug, title, source, user_id, user_name, summary, created_at FROM trash_revisions WHERE trash_id = ? ORDER BY seq`, pageID, id); err != nil {
		return "", err
	}
	// ページを作ったあとに描画するので、自分自身へのリンクも正しく解決される
	res := s.renderer.RenderWith(doc, &links{ctx: ctx, q: tx, cache: map[string]bool{}})
	if _, err := tx.ExecContext(ctx, `UPDATE pages SET html = ?, revision_id = (SELECT max(id) FROM revisions WHERE page_id = ?) WHERE id = ?`,
		string(res.HTML), pageID, pageID); err != nil {
		return "", err
	}
	if err := s.index(ctx, tx, pageID, m.Title, res.HTML, res.Links, m.Categories); err != nil {
		return "", err
	}
	if err := saveForms(ctx, tx, pageID, doc); err != nil {
		return "", err
	}
	if err := s.rerenderLinkers(ctx, tx, slug); err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM trash WHERE id = ?`, id); err != nil {
		return "", err
	}
	return slug, tx.Commit()
}

// Purge はゴミ箱のページを完全に消す。元に戻せない
func (s *Service) Purge(ctx context.Context, id int64) error {
	r, err := s.db.ExecContext(ctx, `DELETE FROM trash WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
