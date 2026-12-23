package wiki

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

// Webhook は通知の送り先
type Webhook struct {
	ID        int64
	Name      string
	URL       string // 知っていれば誰でも投稿できるので、画面には全体を出さないこと
	Format    string // discord / slack / json
	OnPublish bool   // ページが公開された
	OnUpdate  bool   // 公開中のページが編集された
	OnDelete  bool   // 公開中のページが削除された
	Enabled   bool
	// 最後に送ったときの結果。まだなら LastAt はゼロ
	LastAt    time.Time
	LastError string
}

// WebhookFormats は使える形式
var WebhookFormats = []string{"discord", "slack", "json"}

// Masked は URL のうち、見せてよい部分だけを返す
func (w Webhook) Masked() string {
	u, err := url.Parse(w.URL)
	if err != nil {
		return "…"
	}
	tail := []rune(w.URL)
	return u.Host + "/…" + string(tail[max(0, len(tail)-4):])
}

// Webhooks は通知の送り先を返す
func (s *Service) Webhooks(ctx context.Context) ([]Webhook, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, url, format, on_publish, on_update, on_delete, enabled, last_at, last_error FROM webhooks ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Webhook
	for rows.Next() {
		var w Webhook
		var last string
		if err := rows.Scan(&w.ID, &w.Name, &w.URL, &w.Format, &w.OnPublish, &w.OnUpdate, &w.OnDelete, &w.Enabled, &last, &w.LastError); err != nil {
			return nil, err
		}
		w.LastAt = parseTime(last)
		out = append(out, w)
	}
	return out, rows.Err()
}

// SaveWebhook は送り先を加えるか（ID が 0）、書き換える。書き換えで URL が空なら、保存してあるものを残す
func (s *Service) SaveWebhook(ctx context.Context, w Webhook) error {
	w.Name, w.URL = strings.TrimSpace(w.Name), strings.TrimSpace(w.URL)
	if w.Name == "" || utf8.RuneCountInString(w.Name) > 50 {
		return SettingsError("名前は 1〜50 文字にしてください")
	}
	known := false
	for _, f := range WebhookFormats {
		known = known || f == w.Format
	}
	if !known {
		return SettingsError("知らない形式です")
	}
	if !w.OnPublish && !w.OnUpdate && !w.OnDelete {
		return SettingsError("知らせることを 1 つ以上選んでください")
	}
	if w.URL != "" || w.ID == 0 {
		if u, err := url.Parse(w.URL); err != nil || u.Scheme != "https" || u.Host == "" || len(w.URL) > 1000 {
			return SettingsError("URL は https:// で始めてください")
		}
	}
	if w.ID == 0 {
		_, err := s.db.ExecContext(ctx, `INSERT INTO webhooks (name, url, format, on_publish, on_update, on_delete, enabled) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			w.Name, w.URL, w.Format, w.OnPublish, w.OnUpdate, w.OnDelete, w.Enabled)
		return err
	}
	_, err := s.db.ExecContext(ctx, `UPDATE webhooks SET name = ?, url = CASE WHEN ? = '' THEN url ELSE ? END, format = ?, on_publish = ?, on_update = ?, on_delete = ?, enabled = ? WHERE id = ?`,
		w.Name, w.URL, w.URL, w.Format, w.OnPublish, w.OnUpdate, w.OnDelete, w.Enabled, w.ID)
	return err
}

// DeleteWebhook は送り先を消す
func (s *Service) DeleteWebhook(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM webhooks WHERE id = ?`, id)
	return err
}

// WebhookResult は送った結果を記録する。problem が空なら成功
func (s *Service) WebhookResult(ctx context.Context, id int64, problem string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE webhooks SET last_at = ?, last_error = ? WHERE id = ?`, s.now().Format(timeFormat), problem, id)
	return err
}

// PublishDue は、予約の時刻が来たページを保存後の通知（Published が true）に回す。定期的に呼ぶ
func (s *Service) PublishDue(ctx context.Context) error {
	for {
		var slug string
		// 先に印を消すので、途中で落ちても同じページを二度知らせることはない
		err := s.db.QueryRowContext(ctx, `UPDATE pages SET announce = 0 WHERE id = (SELECT p.id FROM pages p
			WHERE p.announce = 1 AND p.publish_at <= unixepoch() ORDER BY p.publish_at LIMIT 1) RETURNING slug`).Scan(&slug)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		p, err := s.Page(ctx, slug)
		if err != nil {
			return err
		}
		if p.Public() {
			s.notifySaved(ctx, SavedEvent{Page: p, Published: true})
		}
	}
}

// HTTPClient は公開されたアドレスにだけ接続する HTTP クライアントを返す（URL を利用者が決める通信に使う）
func (s *Service) HTTPClient() *http.Client { return s.fetch }
