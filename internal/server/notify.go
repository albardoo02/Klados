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

// Notifier は設定画面で決めた送り先に、順番に通知を送る
type Notifier struct {
	svc   *wiki.Service
	log   *slog.Logger
	base  string
	title string
	http  *http.Client
	queue chan wiki.Event
	done  chan struct{}
	wait  func(context.Context, time.Duration) // 送り直すまで待つ（試験で差し替える）
}

// StartNotifier は通知を始める。svc の保存と削除の通知を受け取るので、リクエストを受け始める前に呼ぶ
func StartNotifier(svc *wiki.Service, opts Options) *Notifier {
	n := &Notifier{
		svc: svc, log: opts.Logger, base: strings.TrimSuffix(opts.BaseURL, "/"), title: opts.SiteTitle, http: svc.HTTPClient(),
		queue: make(chan wiki.Event, 200), done: make(chan struct{}),
		wait: func(ctx context.Context, d time.Duration) {
			select {
			case <-ctx.Done():
			case <-time.After(d):
			}
		},
	}
	svc.OnSaved(func(_ context.Context, ev wiki.SavedEvent) {
		if !ev.Page.Public() {
			return // 下書きと予約の内容は外に出さない
		}
		kind := "update"
		if ev.Published {
			kind = "publish"
		}
		n.page(kind, ev.Page, ev.User, ev.Summary)
	})
	svc.OnDeleted(func(_ context.Context, ev wiki.DeletedEvent) {
		if ev.Page.Public() {
			n.page("delete", ev.Page, ev.User, "")
		}
	})
	svc.OnEvent(func(_ context.Context, ev wiki.Event) { n.add(ev) })
	go n.run()
	return n
}

func (n *Notifier) page(kind string, p *wiki.Page, u *wiki.User, summary string) {
	if strings.HasPrefix(p.Slug, "Klados:") || p.RedirectTo != "" {
		return // メニューなど、画面の部品のページと、転送のページ
	}
	ev := wiki.Event{Kind: kind, Title: p.Title, Page: p.Slug, Summary: summary, Categories: p.Categories, At: time.Now()}
	if u != nil {
		ev.User = u.Name
	}
	n.add(ev)
}

func (n *Notifier) add(ev wiki.Event) {
	select {
	case n.queue <- ev:
	default:
		n.log.Warn("通知がたまりすぎたので送りません", "kind", ev.Kind, "page", ev.Page)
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

func (n *Notifier) deliver(ctx context.Context, ev wiki.Event) {
	hooks, err := n.svc.WebhooksFor(ctx, ev)
	if err != nil {
		n.log.Error("通知の送り先を読めません", "err", err)
		return
	}
	for _, h := range hooks {
		_ = n.send(ctx, h, ev)
	}
}

// link は出来事に関係する場所の URL を返す
func (n *Notifier) link(ev wiki.Event, st wiki.Settings) string {
	switch {
	case n.base == "" || ev.Kind == "delete":
		return ""
	case ev.Link != "":
		return n.base + ev.Link
	case ev.Page == "":
		return ""
	case st.IsSite():
		return n.base + shortPath(wiki.URL(ev.Page))
	}
	return n.base + wiki.URL(ev.Page)
}

// send は 1 か所に送り、結果を記録する。混み合っているときと相手の障害のときは送り直す
func (n *Notifier) send(ctx context.Context, h wiki.Webhook, ev wiki.Event) error {
	st, err := n.svc.Settings(ctx)
	if err != nil {
		return err
	}
	v := notice{Event: ev, Site: n.title, URL: n.link(ev, st), Label: ev.Kind}
	if st.Title != "" {
		v.Site = st.Title
	}
	for _, k := range n.svc.EventKinds() {
		if k.Kind == ev.Kind {
			v.Label, v.Color = k.Label, k.Color
		}
	}
	body, err := payload(h, v)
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

// notice は送る内容
type notice struct {
	Event wiki.Event
	Label string // 出来事の名前
	Color int
	Site  string
	URL   string
}

func (v notice) values() map[string]string {
	var fields []string
	for _, f := range v.Event.Fields {
		if f.Value != "" {
			fields = append(fields, f.Label+": "+f.Value)
		}
	}
	at := v.Event.At
	if at.IsZero() {
		at = time.Now()
	}
	return map[string]string{
		"event": v.Label, "title": v.Event.Title, "page": v.Event.Page, "url": v.URL, "user": v.Event.User, "summary": v.Event.Summary, "categories": strings.Join(v.Event.Categories, "、"),
		"form": v.Event.Form, "fields": strings.Join(fields, "\n"), "site": v.Site, "time": at.Local().Format("2006-01-02 15:04"),
	}
}

// 差し込む値の中の @everyone や <@ID> は、呼び出しにならないようにする。文面に管理者が書いたものは、そのまま効く
var (
	discordSafe = strings.NewReplacer("@", "@\u200b", "<#", "<\u200b#")
	slackSafe   = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
)

// payload は形式に合わせた本文を作る。文面が決めてあれば、それを使う
func payload(h wiki.Webhook, v notice) ([]byte, error) {
	ev := v.Event
	fill := func(escape func(string) string) string { return wiki.FillTemplate(h.Message, ev, v.values(), escape) }
	switch h.Format {
	case "discord":
		out := map[string]any{"allowed_mentions": map[string]any{"parse": []string{}}}
		if h.Sender != "" {
			out["username"] = h.Sender
		}
		if h.Message != "" {
			out["content"] = cut(fill(discordSafe.Replace), 2000)
			out["allowed_mentions"] = map[string]any{"parse": []string{"users", "roles", "everyone"}}
			return json.Marshal(out)
		}
		embed := map[string]any{"title": cut(v.Label+": "+ev.Title, 250), "color": v.Color, "footer": map[string]any{"text": cut(v.Site, 200)}}
		if v.URL != "" {
			embed["url"] = v.URL
		}
		if ev.Summary != "" {
			embed["description"] = cut(ev.Summary, 1000)
		}
		if ev.User != "" {
			embed["author"] = map[string]any{"name": cut(ev.User, 200)}
		}
		var fields []any
		total := 0
		for _, f := range ev.Fields {
			if f.Value == "" || len(fields) == 25 { // Discord の上限
				continue
			}
			value := cut(f.Value, 1000)
			if total += len([]rune(f.Label)) + len([]rune(value)); total > 4500 {
				break
			}
			fields = append(fields, map[string]any{"name": cut(f.Label, 250), "value": value, "inline": len([]rune(value)) < 40 && !strings.Contains(value, "\n")})
		}
		if fields != nil {
			embed["fields"] = fields
		}
		out["embeds"] = []any{embed}
		return json.Marshal(out)
	case "slack":
		out := map[string]any{}
		if h.Sender != "" {
			out["username"] = h.Sender
		}
		if h.Message != "" {
			out["text"] = fill(slackSafe.Replace)
			return json.Marshal(out)
		}
		esc := slackSafe.Replace
		title := esc(cut(ev.Title, 250))
		if v.URL != "" {
			title = "<" + v.URL + "|" + strings.ReplaceAll(title, "|", "¦") + ">"
		}
		text := "[" + esc(v.Site) + "] " + esc(v.Label) + ": " + title
		if ev.User != "" {
			text += "（" + esc(ev.User) + "）"
		}
		if ev.Summary != "" {
			text += "\n" + esc(cut(ev.Summary, 1000))
		}
		for _, f := range ev.Fields {
			if f.Value != "" {
				text += "\n*" + esc(f.Label) + "*: " + esc(cut(f.Value, 1000))
			}
		}
		out["text"] = text
		return json.Marshal(out)
	}
	if h.Message != "" {
		b := []byte(fill(wiki.JSONEscape))
		if !json.Valid(b) {
			return nil, errors.New("文面が JSON になっていません")
		}
		return b, nil
	}
	out := map[string]any{"event": ev.Kind, "title": ev.Title, "site": v.Site}
	for k, x := range map[string]string{"page": ev.Page, "url": v.URL, "user": ev.User, "summary": ev.Summary, "form": ev.Form} {
		if x != "" {
			out[k] = x
		}
	}
	if len(ev.Fields) > 0 {
		out["fields"] = ev.Fields
	}
	return json.Marshal(out)
}

func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}
