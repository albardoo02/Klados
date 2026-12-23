package wiki

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

// Webhook は通知の送り先
type Webhook struct {
	ID      int64
	Name    string
	URL     string // 知っていれば誰でも投稿できるので、画面には全体を出さないこと
	Format  string // discord / slack / json
	Filter  EventFilter
	Message string // 文面。空なら標準の形。json のときは、送る本文そのもの
	Sender  string // Discord と Slack での表示名。空なら相手の設定のまま
	Enabled bool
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

const webhookColumns = `id, name, url, format, events, pages, categories, forms, message, sender, enabled, last_at, last_error`

// Webhooks は通知の送り先を返す
func (s *Service) Webhooks(ctx context.Context) ([]Webhook, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+webhookColumns+` FROM webhooks ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Webhook
	for rows.Next() {
		var w Webhook
		var events, pages, categories, forms, last string
		if err := rows.Scan(&w.ID, &w.Name, &w.URL, &w.Format, &events, &pages, &categories, &forms, &w.Message, &w.Sender, &w.Enabled, &last, &w.LastError); err != nil {
			return nil, err
		}
		w.Filter = EventFilter{Events: SplitList(events), Pages: SplitList(pages), Categories: SplitList(categories), Forms: SplitList(forms)}
		w.LastAt = parseTime(last)
		out = append(out, w)
	}
	return out, rows.Err()
}

// WebhooksFor は ev を知らせる送り先を返す
func (s *Service) WebhooksFor(ctx context.Context, ev Event) ([]Webhook, error) {
	all, err := s.Webhooks(ctx)
	if err != nil {
		return nil, err
	}
	var out []Webhook
	for _, w := range all {
		if w.Enabled && w.Filter.match(ev) {
			out = append(out, w)
		}
	}
	return out, nil
}

// SaveWebhook は送り先を加えるか（ID が 0）、書き換える。書き換えで URL が空なら、保存してあるものを残す
func (s *Service) SaveWebhook(ctx context.Context, w Webhook) error {
	w.Name, w.URL, w.Sender = strings.TrimSpace(w.Name), strings.TrimSpace(w.URL), strings.TrimSpace(w.Sender)
	w.Message = strings.TrimSpace(strings.ReplaceAll(w.Message, "\r\n", "\n"))
	switch {
	case w.Name == "" || utf8.RuneCountInString(w.Name) > 50:
		return SettingsError("名前は 1〜50 文字にしてください")
	case !contains(WebhookFormats, w.Format):
		return SettingsError("知らない形式です")
	case len(w.Filter.Events) == 0:
		return SettingsError("知らせることを 1 つ以上選んでください")
	case utf8.RuneCountInString(w.Message) > 4000:
		return SettingsError("文面は 4000 文字までです")
	case utf8.RuneCountInString(w.Sender) > 80:
		return SettingsError("表示名は 80 文字までです")
	}
	for _, e := range w.Filter.Events {
		known := false
		for _, k := range s.EventKinds() {
			known = known || k.Kind == e
		}
		if !known {
			return SettingsError("知らない出来事です: " + e)
		}
	}
	if w.Format == "json" && w.Message != "" {
		// 差し込みを埋めた結果が、いつも JSON になるかを確かめる
		sample := FillTemplate(w.Message, Event{}, sampleValues, JSONEscape)
		if !json.Valid([]byte(sample)) {
			return SettingsError("文面が JSON になっていません。差し込みは \"{title}\" のように \" で囲んでください")
		}
	}
	if w.URL != "" || w.ID == 0 {
		if u, err := url.Parse(w.URL); err != nil || u.Scheme != "https" || u.Host == "" || len(w.URL) > 1000 {
			return SettingsError("URL は https:// で始めてください")
		}
	}
	args := []any{w.Name, w.URL, w.Format, strings.Join(w.Filter.Events, ","), strings.Join(w.Filter.Pages, "\n"), strings.Join(w.Filter.Categories, "\n"),
		strings.Join(w.Filter.Forms, "\n"), w.Message, w.Sender, w.Enabled}
	if w.ID == 0 {
		_, err := s.db.ExecContext(ctx, `INSERT INTO webhooks (name, url, format, events, pages, categories, forms, message, sender, enabled, on_publish, on_update, on_delete)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, 0, 0)`, args...)
		return err
	}
	_, err := s.db.ExecContext(ctx, `UPDATE webhooks SET name = ?1, url = CASE WHEN ?2 = '' THEN url ELSE ?2 END, format = ?3, events = ?4, pages = ?5, categories = ?6,
		forms = ?7, message = ?8, sender = ?9, enabled = ?10 WHERE id = ?11`, append(args, w.ID)...)
	return err
}

var sampleValues = func() map[string]string {
	m := map[string]string{}
	for _, p := range Placeholders {
		m[strings.Trim(p[0], "{}")] = "見本 \"1\"\n"
	}
	return m
}()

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
