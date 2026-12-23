package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/albardoo02/klados/internal/wiki"
)

// notice は通知 1 件の中身
type notice struct {
	Event   string `json:"event"` // publish / update / delete / test
	Title   string `json:"title"`
	Page    string `json:"page"`
	URL     string `json:"url,omitempty"`
	User    string `json:"user,omitempty"`
	Summary string `json:"summary,omitempty"`
	Site    string `json:"site"`
}

var noticeVerbs = map[string]string{"publish": "公開", "update": "更新", "delete": "削除", "test": "テスト"}
var noticeColors = map[string]int{"publish": 0x2C7A3F, "update": 0x3B82F6, "delete": 0xC0362C, "test": 0x6B7280}

// Notifier は設定画面で決めた送り先に、順番に通知を送る
type Notifier struct {
	svc   *wiki.Service
	log   *slog.Logger
	base  string
	title string
	http  *http.Client
	queue chan notice
	done  chan struct{}
	wait  func(context.Context, time.Duration) // 送り直すまで待つ（試験で差し替える）
}

// StartNotifier は通知を始める。svc の保存と削除の通知を受け取るので、リクエストを受け始める前に呼ぶ
func StartNotifier(svc *wiki.Service, opts Options) *Notifier {
	n := &Notifier{
		svc: svc, log: opts.Logger, base: strings.TrimSuffix(opts.BaseURL, "/"), title: opts.SiteTitle, http: svc.HTTPClient(),
		queue: make(chan notice, 200), done: make(chan struct{}),
		wait: func(ctx context.Context, d time.Duration) {
			select {
			case <-ctx.Done():
			case <-time.After(d):
			}
		},
	}
	svc.OnSaved(func(_ context.Context, ev wiki.SavedEvent) {
		if !ev.Page.Public() || ev.Page.RedirectTo != "" {
			return // 下書きと予約の内容は外に出さない
		}
		event := "update"
		if ev.Published {
			event = "publish"
		}
		n.add(event, ev.Page, ev.User, ev.Summary)
	})
	svc.OnDeleted(func(_ context.Context, ev wiki.DeletedEvent) {
		if ev.Page.Public() && ev.Page.RedirectTo == "" {
			n.add("delete", ev.Page, ev.User, "")
		}
	})
	go n.run()
	return n
}

func (n *Notifier) add(event string, p *wiki.Page, u *wiki.User, summary string) {
	if strings.HasPrefix(p.Slug, "Klados:") {
		return // 左メニューなど、画面の部品のページ
	}
	v := notice{Event: event, Title: p.Title, Page: p.Slug, Summary: summary}
	if n.base != "" && event != "delete" {
		v.URL = n.base + wiki.URL(p.Slug)
		if st, err := n.svc.Settings(context.Background()); err == nil && st.IsSite() {
			v.URL = n.base + shortPath(wiki.URL(p.Slug))
		}
	}
	if u != nil {
		v.User = u.Name
	}
	select {
	case n.queue <- v:
	default:
		n.log.Warn("通知がたまりすぎたので送りません", "page", p.Slug)
	}
}

func (n *Notifier) run() {
	defer close(n.done)
	for v := range n.queue {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		n.deliver(ctx, v)
		cancel()
	}
}

// Close は残りの通知を送り終えるか、ctx が終わるまで待つ。このあと通知を加えないこと
func (n *Notifier) Close(ctx context.Context) {
	close(n.queue)
	select {
	case <-n.done:
	case <-ctx.Done():
	}
}

func (n *Notifier) deliver(ctx context.Context, v notice) {
	hooks, err := n.svc.Webhooks(ctx)
	if err != nil {
		n.log.Error("通知の送り先を読めません", "err", err)
		return
	}
	for _, h := range hooks {
		if h.Enabled && (v.Event == "publish" && h.OnPublish || v.Event == "update" && h.OnUpdate || v.Event == "delete" && h.OnDelete) {
			_ = n.send(ctx, h, v)
		}
	}
}

// send は 1 か所に送り、結果を記録する。混み合っているときと相手の障害のときは送り直す
func (n *Notifier) send(ctx context.Context, h wiki.Webhook, v notice) error {
	if st, err := n.svc.Settings(ctx); err == nil && st.Title != "" {
		v.Site = st.Title
	} else {
		v.Site = n.title
	}
	body, err := payload(h.Format, v)
	if err != nil {
		return err
	}
	for try := 1; ; try++ {
		var retry time.Duration
		retry, err = n.post(ctx, h.URL, body)
		if err == nil || retry == 0 || try == 3 || ctx.Err() != nil {
			break
		}
		n.wait(ctx, retry)
	}
	problem := ""
	if err != nil {
		problem = err.Error()
		n.log.Warn("通知を送れません", "webhook", h.Name, "err", problem)
	}
	if e := n.svc.WebhookResult(context.WithoutCancel(ctx), h.ID, problem); e != nil {
		n.log.Error("通知の結果を記録できません", "err", e)
	}
	return err
}

// post は 1 回送る。送り直してよい失敗なら、待つ時間を返す
func (n *Notifier) post(ctx context.Context, target string, body []byte) (time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return 0, errors.New("URL が正しくありません")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Klados")
	res, err := n.http.Do(req)
	if err != nil {
		var ue *url.Error // そのまま出すと URL（秘密）が混ざる
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return 2 * time.Second, fmt.Errorf("接続できません: %w", err)
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
	switch {
	case res.StatusCode < 300:
		return 0, nil
	case res.StatusCode == http.StatusTooManyRequests:
		wait := 5 * time.Second
		if sec, err := strconv.ParseFloat(res.Header.Get("Retry-After"), 64); err == nil && sec > 0 {
			wait = time.Duration(min(sec, 30) * float64(time.Second))
		}
		return wait, errors.New("相手が混み合っています（429）")
	case res.StatusCode >= 500:
		return 2 * time.Second, fmt.Errorf("相手のサーバーの問題です（%d）", res.StatusCode)
	}
	return 0, fmt.Errorf("相手に断られました（%d）。URL が今も有効か確かめてください", res.StatusCode)
}

// payload は形式に合わせた本文を作る
func payload(format string, v notice) ([]byte, error) {
	verb := noticeVerbs[v.Event]
	switch format {
	case "discord":
		embed := map[string]any{"title": cut(verb+": "+v.Title, 250), "color": noticeColors[v.Event], "footer": map[string]any{"text": cut(v.Site, 200)}}
		if v.URL != "" {
			embed["url"] = v.URL
		}
		if v.Summary != "" {
			embed["description"] = cut(v.Summary, 1000)
		}
		if v.User != "" {
			embed["author"] = map[string]any{"name": cut(v.User, 200)}
		}
		// 題や要約に @everyone と書かれても、呼び出しにしない
		return json.Marshal(map[string]any{"embeds": []any{embed}, "allowed_mentions": map[string]any{"parse": []string{}}})
	case "slack":
		esc := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace
		title := esc(cut(v.Title, 250))
		if v.URL != "" {
			title = "<" + v.URL + "|" + strings.ReplaceAll(title, "|", "¦") + ">"
		}
		text := "[" + esc(v.Site) + "] " + verb + ": " + title
		if v.User != "" {
			text += "（" + esc(v.User) + "）"
		}
		if v.Summary != "" {
			text += "\n" + esc(cut(v.Summary, 1000))
		}
		return json.Marshal(map[string]any{"text": text})
	}
	return json.Marshal(v)
}

func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}
