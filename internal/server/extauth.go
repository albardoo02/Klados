package server

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"

	"github.com/albardoo02/klados/internal/wiki"
)

// AuthProvider は外部ログイン（OAuth など）の方法。
//
// 本体は state の発行と照合、利用者の作成、セッションの管理を受け持つ。
// 誰をログインさせるかはプロバイダが決め、断るときは Callback で error を返す。
type AuthProvider interface {
	// Name は URL と利用者の対応付けに使う名前（英小文字・数字・-）。後から変えないこと
	Name() string
	// Label はログイン画面のボタンの文字
	Label() string
	// LoginURL はログインを始める外部の URL を返す。state は callbackURL の state パラメータで戻ってくるようにする
	LoginURL(r *http.Request, state, callbackURL string) (string, error)
	// Callback は外部から戻ってきたリクエストを検証し、利用者を返す。state は照合済み
	Callback(r *http.Request, callbackURL string) (wiki.Identity, error)
}

const authCookie = "klados_auth"

func (s *Server) provider(ctx context.Context, name string) AuthProvider {
	for _, p := range s.providers(ctx) {
		if p.Name() == name {
			return p
		}
	}
	return nil
}

// baseURL は外から見たサイトの URL を返す（末尾の / なし）
func (s *Server) baseURL(r *http.Request) string {
	base := strings.TrimSuffix(s.opts.BaseURL, "/")
	if base == "" {
		scheme := "http"
		if r.TLS != nil || s.opts.SecureCookie {
			scheme = "https"
		}
		base = scheme + "://" + r.Host
	}
	return base
}

func (s *Server) callbackURL(r *http.Request, name string) string {
	return s.baseURL(r) + "/auth/" + name + "/callback"
}

func (s *Server) authStart(w http.ResponseWriter, r *http.Request) {
	p := s.provider(r.Context(), r.PathValue("provider"))
	if p == nil {
		s.fail(w, r, wiki.ErrNotFound)
		return
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		s.fail(w, r, err)
		return
	}
	state := base64.RawURLEncoding.EncodeToString(raw)
	target, err := p.LoginURL(r, state, s.callbackURL(r, p.Name()))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	next := base64.RawURLEncoding.EncodeToString([]byte(safeNext(r.URL.Query().Get("next"))))
	mode := "login"
	if r.URL.Query().Get("link") == "1" && userFrom(r) != nil {
		mode = "link" // ログイン中の利用者に、外部アカウントを結び付ける
	}
	// 外部サイトからの遷移で戻ってくるので SameSite は Lax にする
	http.SetCookie(w, &http.Cookie{
		Name: authCookie, Value: p.Name() + "." + state + "." + next + "." + mode, Path: "/auth/", HttpOnly: true,
		Secure: s.opts.SecureCookie, SameSite: http.SameSiteLaxMode, MaxAge: 600,
	})
	http.Redirect(w, r, target, http.StatusFound)
}

func (s *Server) authCallback(w http.ResponseWriter, r *http.Request) {
	p := s.provider(r.Context(), r.PathValue("provider"))
	if p == nil {
		s.fail(w, r, wiki.ErrNotFound)
		return
	}
	refuse := func(code int, msg string) {
		s.render(w, r, code, "login", "ログイン", loginData{Next: "/", Error: msg, Providers: s.providers(r.Context())})
	}
	c, err := r.Cookie(authCookie)
	http.SetCookie(w, &http.Cookie{Name: authCookie, Value: "", Path: "/auth/", HttpOnly: true, Secure: s.opts.SecureCookie, MaxAge: -1})
	if err != nil {
		refuse(http.StatusBadRequest, "ログインの有効期限が切れました。もう一度やり直してください。")
		return
	}
	parts := strings.Split(c.Value, ".")
	state := r.URL.Query().Get("state")
	if len(parts) != 4 || parts[0] != p.Name() || state == "" || subtle.ConstantTimeCompare([]byte(parts[1]), []byte(state)) != 1 {
		refuse(http.StatusBadRequest, "ログインの確認に失敗しました。もう一度やり直してください。")
		return
	}
	next, _ := base64.RawURLEncoding.DecodeString(parts[2])

	id, err := p.Callback(r, s.callbackURL(r, p.Name()))
	if err != nil {
		s.opts.Logger.Warn("外部ログインを拒否しました", "provider", p.Name(), "err", err)
		msg := err.Error()
		if errors.Is(err, errOAuth) {
			msg = errOAuth.Error()
		}
		refuse(http.StatusForbidden, "ログインできませんでした: "+msg)
		return
	}
	id.Provider = p.Name() // 他のプロバイダの利用者になりすませないよう本体が決める
	if parts[3] == "link" {
		u := userFrom(r)
		if u == nil {
			refuse(http.StatusForbidden, "連携するには、先にログインしてください")
			return
		}
		if err := s.svc.LinkIdentity(r.Context(), u.ID, id); errors.Is(err, wiki.ErrLinked) {
			s.renderAccount(w, r, http.StatusConflict, accountData{Error: err.Error()})
		} else if err != nil {
			s.fail(w, r, err)
		} else {
			http.Redirect(w, r, "/account", http.StatusSeeOther)
		}
		return
	}
	token, _, err := s.svc.LoginExternal(r.Context(), id)
	if errors.Is(err, wiki.ErrNotAllowed) {
		s.opts.Logger.Info("条件に合わないので断りました", "provider", p.Name(), "subject", id.Subject)
		refuse(http.StatusForbidden, err.Error()+"。必要な人は管理者に連絡してください")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.setSession(w, token)
	http.Redirect(w, r, safeNext(string(next)), http.StatusSeeOther)
}
