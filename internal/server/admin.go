package server

import (
	"errors"
	"net/http"
	"strings"

	"github.com/albardoo02/klados/internal/wiki"
)

// ---- サイトの設定 ----

type settingsData struct {
	wiki.Settings
	DefaultTitle  string
	ForcedPrivate bool // -private で起動していて、画面では変えられない
	Saved         bool
	Error         string
}

func (s *Server) settingsForm(w http.ResponseWriter, r *http.Request) {
	st, err := s.svc.Settings(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderSettings(w, r, http.StatusOK, settingsData{Settings: st, Saved: r.URL.Query().Get("saved") == "1"})
}

func (s *Server) renderSettings(w http.ResponseWriter, r *http.Request, code int, d settingsData) {
	d.DefaultTitle, d.ForcedPrivate = s.opts.SiteTitle, s.opts.Private
	s.render(w, r, code, "settings", "サイトの設定", d)
}

func (s *Server) settingsSave(w http.ResponseWriter, r *http.Request) {
	st := wiki.Settings{
		Kind: r.PostFormValue("kind"), Private: r.PostFormValue("private"),
		Title: r.PostFormValue("title"), Description: r.PostFormValue("description"), Font: r.PostFormValue("font"),
		Radius: r.PostFormValue("radius"), Width: r.PostFormValue("width"), Space: r.PostFormValue("space"), Headings: r.PostFormValue("headings"), Header: r.PostFormValue("header"),
		Dark: r.PostFormValue("dark"), CSS: strings.ReplaceAll(r.PostFormValue("css"), "\r\n", "\n"),
		Logo: r.PostFormValue("logo"), ShareImage: r.PostFormValue("share_image"),
	}
	if r.PostFormValue("use_accent") == "1" {
		st.Accent = r.PostFormValue("accent")
	}
	if r.PostFormValue("use_colors") == "1" {
		st.Background, st.TextColor = r.PostFormValue("background"), r.PostFormValue("text_color")
	}
	err := s.svc.SaveSettings(r.Context(), st)
	var bad wiki.SettingsError
	if errors.As(err, &bad) {
		s.renderSettings(w, r, http.StatusUnprocessableEntity, settingsData{Settings: st, Error: bad.Error()})
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	http.Redirect(w, r, "/special/settings?saved=1", http.StatusSeeOther)
}

// ---- 利用者の管理 ----

type usersData struct {
	Users []wiki.User
	Name  string
	Error string
	Done  string
}

func (s *Server) users(w http.ResponseWriter, r *http.Request) {
	s.renderUsers(w, r, http.StatusOK, usersData{})
}

func (s *Server) renderUsers(w http.ResponseWriter, r *http.Request, code int, d usersData) {
	var err error
	if d.Users, err = s.svc.Users(r.Context()); err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, code, "users", "利用者", d)
}

func (s *Server) usersPost(w http.ResponseWriter, r *http.Request) {
	ctx, name, role := r.Context(), r.PostFormValue("name"), wiki.Role(r.PostFormValue("role"))
	d := usersData{}
	var err error
	switch r.PostFormValue("action") {
	case "add":
		if _, err = s.svc.CreateUser(ctx, name, r.PostFormValue("password"), role); err != nil {
			d.Name = name
		}
		d.Done = name + " を追加しました"
	case "role":
		if s.isSelf(r, name) {
			err = errSelf
		} else {
			err = s.svc.SetRole(ctx, name, role)
		}
		d.Done = name + " の権限を変えました"
	case "rules":
		if s.isSelf(r, name) {
			err = errSelf
		} else {
			err = s.svc.FollowRules(ctx, name)
		}
		d.Done = name + " の権限は、次のログインから条件で決まります"
	case "password":
		if s.isSelf(r, name) {
			err = errors.New("自分のパスワードは「アカウント」から変えてください")
		} else {
			err = s.svc.SetPassword(ctx, name, r.PostFormValue("password"))
		}
		d.Done = name + " のパスワードを変えました。ログイン中の端末はログアウトされます"
	case "remove":
		if s.isSelf(r, name) {
			err = errSelf
		} else {
			err = s.svc.DeleteUser(ctx, name)
		}
		d.Done = name + " を削除しました"
	default:
		s.status(w, r, http.StatusBadRequest, "知らない操作です")
		return
	}
	if err != nil {
		if !isUserError(err) {
			s.fail(w, r, err)
			return
		}
		d.Error, d.Done = err.Error(), ""
		s.renderUsers(w, r, http.StatusUnprocessableEntity, d)
		return
	}
	s.renderUsers(w, r, http.StatusOK, d)
}

// 自分を消したり降格したりできると、管理者がいなくなることがある
var errSelf = errors.New("自分の権限の変更と削除はできません。ほかの管理者に頼んでください")

func (s *Server) isSelf(r *http.Request, name string) bool {
	u, err := s.svc.UserByName(r.Context(), name)
	return err == nil && u.ID == userFrom(r).ID
}

// isUserError は入力の誤りなど、理由をそのまま見せてよいエラーかを返す
func isUserError(err error) bool {
	for _, e := range []error{wiki.ErrBadUserName, wiki.ErrWeakPass, wiki.ErrNoUser, wiki.ErrUserExists, wiki.ErrBadRole, wiki.ErrBadLogin, wiki.ErrLongPass, errSelf} {
		if errors.Is(err, e) {
			return true
		}
	}
	return false
}

// ---- 自分のアカウント ----

type accountLink struct {
	Name, Label string
	Linked      bool
}

type accountData struct {
	HasPassword bool
	Links       []accountLink
	Error       string
	Done        bool
}

func (s *Server) account(w http.ResponseWriter, r *http.Request) {
	s.renderAccount(w, r, http.StatusOK, accountData{})
}

func (s *Server) renderAccount(w http.ResponseWriter, r *http.Request, code int, d accountData) {
	var err error
	if d.HasPassword, err = s.svc.HasPassword(r.Context(), userFrom(r).ID); err != nil {
		s.fail(w, r, err)
		return
	}
	linked, err := s.svc.LinkedProviders(r.Context(), userFrom(r).ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	for _, p := range s.providers(r.Context()) {
		d.Links = append(d.Links, accountLink{Name: p.Name(), Label: strings.TrimSuffix(p.Label(), " でログイン"), Linked: linked[p.Name()]})
	}
	s.render(w, r, code, "account", "アカウント", d)
}

func (s *Server) accountPost(w http.ResponseWriter, r *http.Request) {
	name, next := userFrom(r).Name, r.PostFormValue("password")
	if !s.limiter.allow("account:" + name) {
		s.renderAccount(w, r, http.StatusTooManyRequests, accountData{Error: "試行が多すぎます。しばらく待ってからやり直してください。"})
		return
	}
	if next != r.PostFormValue("password2") {
		s.renderAccount(w, r, http.StatusUnprocessableEntity, accountData{Error: "新しいパスワードが一致しません"})
		return
	}
	token, err := s.svc.ChangePassword(r.Context(), name, r.PostFormValue("current"), next)
	if err != nil {
		if !isUserError(err) {
			s.fail(w, r, err)
			return
		}
		msg := err.Error()
		if errors.Is(err, wiki.ErrBadLogin) {
			msg = "今のパスワードが違います"
		}
		s.renderAccount(w, r, http.StatusUnprocessableEntity, accountData{Error: msg})
		return
	}
	s.setSession(w, token)
	s.renderAccount(w, r, http.StatusOK, accountData{Done: true})
}
