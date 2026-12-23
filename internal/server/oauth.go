package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/albardoo02/klados/internal/wiki"
)

// oauthSite は組み込みの外部ログイン先の違いをまとめたもの。増やすときはここに足す
type oauthSite struct {
	name, label  string
	authorizeURL string
	tokenURL     string
	apiURL       string
	// scopes は条件を調べるのに要る範囲だけを求める
	scopes func(rules []wiki.AccessRule) string
	// identify は本人を調べ、rules のうち合うものを返す
	identify func(ctx context.Context, c *oauthClient, rules []wiki.AccessRule) (wiki.Identity, []wiki.AccessRule, error)
}

// builtinSites は組み込みの外部ログイン先（設定画面に出る順）
func builtinSites() []oauthSite {
	return []oauthSite{
		{
			name: "discord", label: "Discord でログイン",
			authorizeURL: "https://discord.com/oauth2/authorize", tokenURL: "https://discord.com/api/oauth2/token", apiURL: "https://discord.com/api/v10",
			scopes: discordScopes, identify: discordIdentify,
		},
		{
			name: "github", label: "GitHub でログイン",
			authorizeURL: "https://github.com/login/oauth/authorize", tokenURL: "https://github.com/login/oauth/access_token", apiURL: "https://api.github.com",
			scopes: githubScopes, identify: githubIdentify,
		},
	}
}

// oauthProvider は設定と条件を使う AuthProvider
type oauthProvider struct {
	site oauthSite
	cfg  wiki.ProviderConfig
	svc  *wiki.Service
	http *http.Client
}

func (p *oauthProvider) Name() string  { return p.site.name }
func (p *oauthProvider) Label() string { return p.site.label }

func (p *oauthProvider) LoginURL(r *http.Request, state, callbackURL string) (string, error) {
	rules, err := p.svc.AccessRules(r.Context(), p.site.name)
	if err != nil {
		return "", err
	}
	q := url.Values{
		"client_id": {p.cfg.ClientID}, "redirect_uri": {callbackURL}, "response_type": {"code"}, "state": {state},
	}
	if s := p.site.scopes(rules); s != "" {
		q.Set("scope", s)
	}
	return p.site.authorizeURL + "?" + q.Encode(), nil
}

// errOAuth は外部サイトとのやり取りの失敗。詳しい理由は記録だけに残し、画面には出さない
var errOAuth = errors.New("外部サイトとの通信に失敗しました。しばらく待ってからやり直してください")

func (p *oauthProvider) Callback(r *http.Request, callbackURL string) (wiki.Identity, error) {
	var none wiki.Identity
	if r.URL.Query().Get("error") != "" {
		return none, errors.New("ログインが取り消されました")
	}
	code := r.URL.Query().Get("code")
	if code == "" {
		return none, errors.New("ログインの結果を受け取れませんでした")
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	form := url.Values{
		"client_id": {p.cfg.ClientID}, "client_secret": {p.cfg.Secret}, "grant_type": {"authorization_code"},
		"code": {code}, "redirect_uri": {callbackURL},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.site.tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return none, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	c := &oauthClient{http: p.http, base: p.site.apiURL}
	var tok struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
	}
	if code, err := c.do(req, &tok); err != nil {
		return none, fmt.Errorf("%w（%w）", errOAuth, err)
	} else if code != http.StatusOK || tok.AccessToken == "" {
		// GitHub は失敗しても 200 で error を返す
		return none, fmt.Errorf("%w（トークン: %d）", errOAuth, code)
	}
	c.token = tok.AccessToken
	rules, err := p.svc.AccessRules(ctx, p.site.name)
	if err != nil {
		return none, err
	}
	id, matched, err := p.site.identify(ctx, c, rules)
	if err != nil {
		return none, fmt.Errorf("%w（%w）", errOAuth, err)
	}
	id.Managed, id.Role = true, ""
	for _, m := range matched {
		if id.Role != wiki.RoleAdmin {
			id.Role = m.Role
		}
	}
	return id, nil
}

// oauthClient は外部サイトの API を呼ぶ
type oauthClient struct {
	http        *http.Client
	base, token string
}

func (c *oauthClient) do(req *http.Request, out any) (int, error) {
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Klados")
	res, err := c.http.Do(req)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return 0, err
	}
	if res.StatusCode == http.StatusOK {
		if err := json.Unmarshal(b, out); err != nil {
			return 0, fmt.Errorf("%s の応答を読めません", req.URL.Path)
		}
	}
	return res.StatusCode, nil
}

// get は API を呼ぶ。見つからない・見せられない（404 と 403）なら ok が false。
// それ以外の失敗は error にする（障害のときに「権限が無い」と判定しないため）
func (c *oauthClient) get(ctx context.Context, path string, out any) (ok bool, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	res, err := c.do(req, out)
	switch {
	case err != nil:
		return false, err
	case res == http.StatusOK:
		return true, nil
	case res == http.StatusNotFound || res == http.StatusForbidden:
		return false, nil
	}
	return false, fmt.Errorf("%s: %d", strings.SplitN(path, "?", 2)[0], res)
}

func hasKind(rules []wiki.AccessRule, kinds ...string) bool {
	for _, r := range rules {
		for _, k := range kinds {
			if r.Kind == k {
				return true
			}
		}
	}
	return false
}

// ---- Discord ----

func discordScopes(rules []wiki.AccessRule) string {
	s := "identify"
	if hasKind(rules, "guild") {
		s += " guilds"
	}
	if hasKind(rules, "guild_role") {
		s += " guilds.members.read"
	}
	return s
}

func discordIdentify(ctx context.Context, c *oauthClient, rules []wiki.AccessRule) (wiki.Identity, []wiki.AccessRule, error) {
	var id wiki.Identity
	var u struct {
		ID         string `json:"id"`
		Username   string `json:"username"`
		GlobalName string `json:"global_name"`
	}
	if ok, err := c.get(ctx, "/users/@me", &u); err != nil || !ok || u.ID == "" {
		return id, nil, errors.Join(errors.New("利用者を調べられません"), err)
	}
	id.Subject, id.Name = u.ID, u.GlobalName
	if id.Name == "" {
		id.Name = u.Username
	}
	guilds := map[string]bool{}
	if hasKind(rules, "guild") {
		var list []struct {
			ID string `json:"id"`
		}
		if ok, err := c.get(ctx, "/users/@me/guilds", &list); err != nil || !ok {
			return id, nil, errors.Join(errors.New("サーバーを調べられません"), err)
		}
		for _, g := range list {
			guilds[g.ID] = true
		}
	}
	members := map[string]map[string]bool{} // サーバー → 持っているロール
	var out []wiki.AccessRule
	for _, r := range rules {
		match := false
		switch r.Kind {
		case "anyone":
			match = true
		case "user":
			match = r.Value == u.ID
		case "guild":
			match = guilds[r.Value]
		case "guild_role":
			guild, role, _ := strings.Cut(r.Value, "/")
			roles, seen := members[guild]
			if !seen {
				var m struct {
					Roles []string `json:"roles"`
				}
				if _, err := c.get(ctx, "/users/@me/guilds/"+url.PathEscape(guild)+"/member", &m); err != nil {
					return id, nil, err
				}
				roles = map[string]bool{}
				for _, x := range m.Roles {
					roles[x] = true
				}
				members[guild] = roles
			}
			match = roles[role]
		}
		if match {
			out = append(out, r)
		}
	}
	return id, out, nil
}

// ---- GitHub ----

func githubScopes(rules []wiki.AccessRule) string {
	if hasKind(rules, "org", "team") {
		return "read:org"
	}
	return ""
}

func githubIdentify(ctx context.Context, c *oauthClient, rules []wiki.AccessRule) (wiki.Identity, []wiki.AccessRule, error) {
	var id wiki.Identity
	var u struct {
		ID    int64  `json:"id"`
		Login string `json:"login"`
	}
	if ok, err := c.get(ctx, "/user", &u); err != nil || !ok || u.ID == 0 {
		return id, nil, errors.Join(errors.New("利用者を調べられません"), err)
	}
	id.Subject, id.Name = fmt.Sprint(u.ID), u.Login
	var out []wiki.AccessRule
	for _, r := range rules {
		match := false
		path := ""
		switch r.Kind {
		case "anyone":
			match = true
		case "user":
			match = r.Value == id.Subject
		case "org":
			path = "/user/memberships/orgs/" + url.PathEscape(r.Value)
		case "team":
			org, team, _ := strings.Cut(r.Value, "/")
			path = "/orgs/" + url.PathEscape(org) + "/teams/" + url.PathEscape(team) + "/memberships/" + url.PathEscape(u.Login)
		}
		if path != "" {
			var m struct {
				State string `json:"state"`
			}
			ok, err := c.get(ctx, path, &m)
			if err != nil {
				return id, nil, err
			}
			match = ok && m.State == "active" // 招待を受けただけ（pending）の人は含めない
		}
		if match {
			out = append(out, r)
		}
	}
	return id, out, nil
}

// ---- ログイン方法の一覧 ----

// providers は拡張のログイン方法と、設定画面で有効にした組み込みのものを返す
func (s *Server) providers(ctx context.Context) []AuthProvider {
	out := append([]AuthProvider(nil), s.opts.AuthProviders...)
	used := map[string]bool{}
	for _, p := range out {
		used[p.Name()] = true
	}
	for _, site := range s.sites {
		if used[site.name] {
			continue
		}
		cfg, err := s.svc.Provider(ctx, site.name)
		if err != nil {
			s.opts.Logger.Error("ログイン方法の設定を読めません", "provider", site.name, "err", err)
			continue
		}
		if cfg.Ready() {
			out = append(out, &oauthProvider{site: site, cfg: cfg, svc: s.svc, http: s.oauthHTTP})
		}
	}
	return out
}
