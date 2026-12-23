package server

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/albardoo02/klados/internal/wiki"
)

// ---- ログイン方法と条件の設定 ----

type loginSetting struct {
	Name, Label string
	ClientID    string
	HasSecret   bool
	Enabled     bool
	Callback    string
	Rules       int
}

type loginSettingsData struct {
	Sites []loginSetting
	Rules []wiki.AccessRule
	Kinds []wiki.RuleKind
	Error string
	Done  string
}

func (s *Server) loginSettings(w http.ResponseWriter, r *http.Request) {
	s.renderLoginSettings(w, r, http.StatusOK, loginSettingsData{})
}

func (s *Server) renderLoginSettings(w http.ResponseWriter, r *http.Request, code int, d loginSettingsData) {
	var err error
	if d.Rules, err = s.svc.AccessRules(r.Context(), ""); err != nil {
		s.fail(w, r, err)
		return
	}
	d.Kinds = wiki.RuleKinds
	for _, site := range s.sites {
		cfg, err := s.svc.Provider(r.Context(), site.name)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		v := loginSetting{Name: site.name, Label: map[string]string{"discord": "Discord", "github": "GitHub"}[site.name],
			ClientID: cfg.ClientID, HasSecret: cfg.Secret != "", Enabled: cfg.Enabled, Callback: s.callbackURL(r, site.name)}
		for _, x := range d.Rules {
			if x.Provider == site.name {
				v.Rules++
			}
		}
		d.Sites = append(d.Sites, v)
	}
	s.render(w, r, code, "logins", "ログイン方法", d)
}

func (s *Server) loginSettingsPost(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var d loginSettingsData
	var err error
	switch r.PostFormValue("action") {
	case "provider":
		name := r.PostFormValue("name")
		known := false
		for _, site := range s.sites {
			known = known || site.name == name
		}
		if !known {
			s.fail(w, r, wiki.ErrNotFound)
			return
		}
		err = s.svc.SaveProvider(ctx, wiki.ProviderConfig{Name: name, ClientID: r.PostFormValue("client_id"), Secret: r.PostFormValue("client_secret"), Enabled: r.PostFormValue("enabled") == "1"})
		d.Done = "保存しました"
	case "add-rule":
		provider, kind, _ := cutKind(r.PostFormValue("kind"))
		err = s.svc.AddAccessRule(ctx, wiki.AccessRule{Provider: provider, Kind: kind, Value: r.PostFormValue("value"), Role: wiki.Role(r.PostFormValue("role")), Note: r.PostFormValue("note")})
		d.Done = "条件を加えました"
	case "delete-rule":
		id, _ := strconv.ParseInt(r.PostFormValue("id"), 10, 64)
		err = s.svc.DeleteAccessRule(ctx, id)
		d.Done = "条件を消しました。ログイン中の人には、次のログインから効きます"
	default:
		s.status(w, r, http.StatusBadRequest, "知らない操作です")
		return
	}
	code := http.StatusOK
	if err != nil {
		var bad wiki.SettingsError
		if !errors.As(err, &bad) {
			s.fail(w, r, err)
			return
		}
		d.Error, d.Done, code = bad.Error(), "", http.StatusUnprocessableEntity
	}
	s.renderLoginSettings(w, r, code, d)
}

func cutKind(s string) (provider, kind string, ok bool) {
	for i := range s {
		if s[i] == '.' {
			return s[:i], s[i+1:], true
		}
	}
	return "", "", false
}

// ---- 通知の設定 ----

type webhooksData struct {
	Hooks   []wiki.Webhook
	Events  []wiki.EventKind
	Forms   []string
	Holders [][2]string
	BaseURL string
	Error   string
	Done    string
}

func (s *Server) webhooks(w http.ResponseWriter, r *http.Request) {
	s.renderWebhooks(w, r, http.StatusOK, webhooksData{})
}

func (s *Server) renderWebhooks(w http.ResponseWriter, r *http.Request, code int, d webhooksData) {
	var err error
	if d.Hooks, err = s.svc.Webhooks(r.Context()); err != nil {
		s.fail(w, r, err)
		return
	}
	if d.Forms, err = s.svc.FormNames(r.Context()); err != nil {
		s.fail(w, r, err)
		return
	}
	d.BaseURL, d.Events, d.Holders = s.opts.BaseURL, s.svc.EventKinds(), wiki.Placeholders
	s.render(w, r, code, "webhooks", "通知", d)
}

func (s *Server) webhooksPost(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PostFormValue("id"), 10, 64)
	on := func(k string) bool { return r.PostFormValue(k) == "1" }
	var d webhooksData
	var err error
	switch r.PostFormValue("action") {
	case "save":
		err = s.svc.SaveWebhook(r.Context(), wiki.Webhook{ID: id, Name: r.PostFormValue("name"), URL: r.PostFormValue("url"), Format: r.PostFormValue("format"),
			Filter:  wiki.EventFilter{Events: r.PostForm["events"], Pages: wiki.SplitList(r.PostFormValue("pages")), Categories: wiki.SplitList(r.PostFormValue("categories")), Forms: wiki.SplitList(r.PostFormValue("forms"))},
			Message: r.PostFormValue("message"), Sender: r.PostFormValue("sender"), Enabled: id == 0 || on("enabled")})
		d.Done = "保存しました"
	case "delete":
		err = s.svc.DeleteWebhook(r.Context(), id)
		d.Done = "送り先を消しました"
	case "test":
		err = s.testWebhook(r.Context(), id)
		d.Done = "テストを送りました。届いているか確かめてください"
	default:
		s.status(w, r, http.StatusBadRequest, "知らない操作です")
		return
	}
	code := http.StatusOK
	if err != nil {
		var bad wiki.SettingsError
		if !errors.As(err, &bad) {
			s.fail(w, r, err)
			return
		}
		d.Error, d.Done, code = bad.Error(), "", http.StatusUnprocessableEntity
	}
	s.renderWebhooks(w, r, code, d)
}

func (s *Server) testWebhook(ctx context.Context, id int64) error {
	if s.opts.Notifier == nil {
		return wiki.SettingsError("このサーバーでは通知が動いていません")
	}
	hooks, err := s.svc.Webhooks(ctx)
	if err != nil {
		return err
	}
	for _, h := range hooks {
		if h.ID == id {
			ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
			defer cancel()
			if err := s.opts.Notifier.send(ctx, h, sampleEvent(h)); err != nil {
				return wiki.SettingsError("送れませんでした: " + err.Error())
			}
			return nil
		}
	}
	return wiki.ErrNotFound
}

// sampleEvent はテスト送信の内容を、その送り先が受け取る出来事に合わせて作る
func sampleEvent(h wiki.Webhook) wiki.Event {
	ev := wiki.Event{Kind: "update", Title: "通知のテスト", Page: FrontPage, User: "見本", Summary: "この通知が見えていれば、設定は正しくできています。", Categories: []string{"見本"}, At: time.Now()}
	if len(h.Filter.Events) > 0 {
		ev.Kind = h.Filter.Events[0]
	}
	if ev.Kind == "form" {
		ev.User, ev.Form, ev.Link = "", "contact", "/special/inbox"
		ev.Fields = []wiki.Field{{Name: "お名前", Label: "お名前", Value: "見本 太郎"}, {Name: "内容", Label: "内容", Value: "これはテストです。\n実際に届いたものではありません。"}}
	}
	return ev
}

// ---- 外部アカウントの連携 ----

func (s *Server) unlink(w http.ResponseWriter, r *http.Request) {
	err := s.svc.UnlinkIdentity(r.Context(), userFrom(r).ID, r.PostFormValue("provider"))
	var bad wiki.SettingsError
	if errors.As(err, &bad) {
		s.renderAccount(w, r, http.StatusUnprocessableEntity, accountData{Error: bad.Error()})
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	http.Redirect(w, r, "/account", http.StatusSeeOther)
}
