package server

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"

	"github.com/albardoo02/klados/internal/starter"
	"github.com/albardoo02/klados/internal/wiki"
)

// SiteManager は同じ Klados で動かす、ほかのサイトを管理する。本体のサイトの画面だけが使う
type SiteManager interface {
	List(ctx context.Context) ([]SiteInfo, error)
	Create(ctx context.Context, in NewSite) error
	Update(ctx context.Context, id string, hosts []string, enabled bool, currentHost string) error
	// Remove はサイトを止め、データを脇に移して、その場所を返す
	Remove(ctx context.Context, id string) (kept string, err error)
}

// SiteInfo は一覧に出すサイト
type SiteInfo struct {
	wiki.Site
	Title, URL, Dir string
	Running         bool
	Pages           int
	Problem         string // 開けなかった理由
}

// HostList はホスト名を並べて返す（入力欄用）
func (i SiteInfo) HostList() string { return strings.Join(i.Hosts, " ") }

// NewSite は新しいサイトの内容
type NewSite struct {
	ID, Title, Starter string
	Hosts              []string
	CurrentHost        string // いま開いている本体のサイトのホスト名
	User               *wiki.User
	Password           string // 空なら、User と同じパスワードにする
}

type sitesData struct {
	Sites    []SiteInfo
	Starters []starter.Starter
	Input    NewSite
	HostText string
	Error    string
	Done     string
}

func (s *Server) hostAdmin(h http.HandlerFunc) http.HandlerFunc {
	return s.admin(func(w http.ResponseWriter, r *http.Request) {
		if s.opts.Sites == nil {
			s.fail(w, r, wiki.ErrNotFound)
			return
		}
		h(w, r)
	})
}

func (s *Server) sitesPage(w http.ResponseWriter, r *http.Request) {
	s.renderSites(w, r, http.StatusOK, sitesData{})
}

func (s *Server) renderSites(w http.ResponseWriter, r *http.Request, code int, d sitesData) {
	var err error
	if d.Sites, err = s.opts.Sites.List(r.Context()); err != nil {
		s.fail(w, r, err)
		return
	}
	if _, port, err := net.SplitHostPort(r.Host); err == nil { // 手元で試しているときは、今と同じポートで開けるようにする
		for i := range d.Sites {
			if strings.HasPrefix(d.Sites[i].URL, "http://") {
				d.Sites[i].URL += ":" + port
			}
		}
	}
	d.Starters = starter.All
	s.render(w, r, code, "sites", "サイトの一覧", d)
}

func requestHost(r *http.Request) string {
	if h, _, err := net.SplitHostPort(r.Host); err == nil {
		return h
	}
	return r.Host
}

func (s *Server) sitesPost(w http.ResponseWriter, r *http.Request) {
	ctx, id := r.Context(), r.PostFormValue("id")
	var d sitesData
	var err error
	hosts := func() []string {
		var h []string
		h, err = wiki.ParseHosts(r.PostFormValue("hosts"))
		return h
	}
	switch r.PostFormValue("action") {
	case "create":
		d.HostText = r.PostFormValue("hosts")
		d.Input = NewSite{ID: strings.TrimSpace(id), Title: strings.TrimSpace(r.PostFormValue("title")), Starter: r.PostFormValue("starter"), CurrentHost: requestHost(r),
			User: userFrom(r), Password: r.PostFormValue("password")}
		if d.Input.Hosts = hosts(); err == nil {
			err = s.opts.Sites.Create(ctx, d.Input)
		}
		if err == nil {
			d = sitesData{Done: "サイト「" + d.Input.ID + "」を作りました。ホスト名の DNS（トンネルを使っているならその設定）を、この Klados に向けてください"}
		}
	case "update":
		h := hosts()
		if err == nil {
			err = s.opts.Sites.Update(ctx, id, h, r.PostFormValue("enabled") == "1", requestHost(r))
		}
		d.Done = "保存しました"
	case "remove":
		if r.PostFormValue("confirm") != id {
			err = wiki.SettingsError("確認のため、識別名「" + id + "」を正しく入力してください")
			break
		}
		var kept string
		kept, err = s.opts.Sites.Remove(ctx, id)
		d.Done = "サイト「" + id + "」を外しました。データは " + kept + " に残っています"
	default:
		s.status(w, r, http.StatusBadRequest, "知らない操作です")
		return
	}
	code := http.StatusOK
	if err != nil {
		var bad wiki.SettingsError
		if !errors.As(err, &bad) && !isUserError(err) {
			s.fail(w, r, err)
			return
		}
		d.Error, d.Done, code = err.Error(), "", http.StatusUnprocessableEntity
	}
	s.renderSites(w, r, code, d)
}

// ---- ひな形 ----

type startersData struct {
	Starters []starter.Starter
	Pages    int
	Result   *starter.Result
	Error    string
}

func (s *Server) starters(w http.ResponseWriter, r *http.Request) {
	s.renderStarters(w, r, http.StatusOK, startersData{})
}

func (s *Server) renderStarters(w http.ResponseWriter, r *http.Request, code int, d startersData) {
	pages, err := s.svc.AllPages(r.Context(), true)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	d.Starters, d.Pages = starter.All, len(pages)
	s.render(w, r, code, "starters", "ひな形", d)
}

func (s *Server) startersPost(w http.ResponseWriter, r *http.Request) {
	st, ok := starter.Find(r.PostFormValue("starter"))
	if !ok {
		s.renderStarters(w, r, http.StatusUnprocessableEntity, startersData{Error: "ひな形を選んでください"})
		return
	}
	res, err := starter.Apply(r.Context(), s.svc, st, userFrom(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderStarters(w, r, http.StatusOK, startersData{Result: res})
}
