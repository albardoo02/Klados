// Package server は Wiki の HTTP の層。処理はすべて wiki.Service に任せ、
// ここでは権限の確認と画面の組み立てだけを行う。
package server

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/albardoo02/klados/internal/ghsync"
	"github.com/albardoo02/klados/internal/markup"
	"github.com/albardoo02/klados/internal/wiki"
)

//go:embed templates/*.html
var templateFS embed.FS

//go:embed static
var staticFS embed.FS

// Options はサーバーの設定
type Options struct {
	SiteTitle    string
	SecureCookie bool // HTTPS で配信するとき true（Cookie に Secure を付ける）
	Logger       *slog.Logger
	// BaseURL は外から見たサイトの URL（https://wiki.example.com）。外部ログインの戻り先に使う
	BaseURL       string
	AuthProviders []AuthProvider
	// Private が true なら、ログインしていない人には何も見せない
	Private bool
	// TrustedProxies は手前にあるリバースプロキシの IP の範囲。ここから来た X-Forwarded-For だけを信じる
	TrustedProxies []netip.Prefix
	// Notifier は設定画面からのテスト送信に使う。nil なら通知は動いていない
	Notifier *Notifier
	// GitHub は GitHub への記録。nil なら動いていない
	GitHub *ghsync.Syncer
	// Sites はほかのサイトの管理。本体のサイトだけに渡す
	Sites SiteManager
}

// Server は Wiki の HTTP ハンドラ
type Server struct {
	svc         *wiki.Service
	opts        Options
	pages       map[string]*template.Template
	limiter     *limiter
	formLimiter *limiter
	sites       []oauthSite
	oauthHTTP   *http.Client
}

const (
	sessionCookie = "klados_session"
	FrontPage     = "index"
	SidebarPage   = "Klados:Sidebar"
)

// New は Server を作る
func New(svc *wiki.Service, opts Options) (*Server, error) {
	if opts.SiteTitle == "" {
		opts.SiteTitle = "Klados"
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	s := &Server{svc: svc, opts: opts, pages: map[string]*template.Template{}, limiter: newLimiter(10, 10*time.Minute), formLimiter: newLimiter(10, 10*time.Minute),
		sites: builtinSites(), oauthHTTP: &http.Client{Timeout: 10 * time.Second}}
	funcs := template.FuncMap{
		"pageURL":   wiki.URL,
		"actionURL": actionURL,
		"esc":       url.PathEscape,
		"date":      func(t time.Time) string { return t.Local().Format("2006-01-02 15:04") },
		"day":       func(t time.Time) string { return t.Local().Format("2006-01-02") },
		"delta": func(n int) string {
			if n > 0 {
				return "+" + strconv.Itoa(n)
			}
			return strconv.Itoa(n)
		},
		"category": func(slug string) string { name, _ := wiki.IsCategory(slug); return name },
	}
	// CSS や JS を更新したとき、ブラウザに残った古いものが使われないよう、中身から作った印を URL に付ける
	sum := sha256.New()
	if err := fs.WalkDir(staticFS, "static", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := staticFS.ReadFile(p)
		sum.Write(b)
		return err
	}); err != nil {
		return nil, err
	}
	version := hex.EncodeToString(sum.Sum(nil)[:6])
	funcs["asset"] = func(name string) string { return "/static/" + name + "?v=" + version }
	funcs["tabs"] = func(u *wiki.User, slug, active string, exists bool) pageTabs {
		return pageTabs{User: u, Slug: slug, Active: active, Exists: exists}
	}
	funcs["crumbs"] = crumbs
	funcs["json"] = func(v any) (string, error) {
		b, err := json.Marshal(v)
		return string(b), err
	}
	funcs["newHook"] = func() wiki.Webhook {
		return wiki.Webhook{Format: "discord", Filter: wiki.EventFilter{Events: []string{"publish", "update"}}}
	}
	funcs["has"] = func(list []string, x string) bool {
		for _, v := range list {
			if v == x {
				return true
			}
		}
		return false
	}
	funcs["cssVersion"] = cssVersion
	funcs["lines"] = func(list []string) string { return strings.Join(list, "\n") }
	funcs["hookForm"] = func(h wiki.Webhook, d webhooksData) hookForm { return hookForm{Webhook: h, Page: d} }
	names, err := fs.Glob(templateFS, "templates/*.html")
	if err != nil {
		return nil, err
	}
	for _, n := range names {
		base := strings.TrimSuffix(strings.TrimPrefix(n, "templates/"), ".html")
		if base == "layout" {
			continue
		}
		t, err := template.New("layout.html").Funcs(funcs).ParseFS(templateFS, "templates/layout.html", n)
		if err != nil {
			return nil, err
		}
		s.pages[base] = t
	}
	return s, nil
}

// actionURL はページに対する操作の URL（/edit/ページ名 など）を返す
func actionURL(action, slug string) string {
	return "/" + action + "/" + strings.TrimPrefix(wiki.URL(slug), "/wiki/")
}

// Handler はすべての経路をまとめたハンドラを返す
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(staticFS, "static")
	mux.Handle("GET /static/", http.StripPrefix("/static/", cacheFor(http.FileServerFS(static), 24*time.Hour)))

	mux.HandleFunc("GET /{$}", s.root)
	mux.HandleFunc("GET /sitemap.xml", s.sitemap)
	mux.HandleFunc("GET /robots.txt", s.robots)
	mux.HandleFunc("GET /wiki/{slug...}", s.view)
	mux.HandleFunc("GET /{slug...}", s.shortURL)
	mux.HandleFunc("GET /edit/{slug...}", s.editor(s.editForm))
	mux.HandleFunc("POST /edit/{slug...}", s.editor(s.editSave))
	mux.HandleFunc("GET /blocks/{slug...}", s.editor(s.blockEditor))
	mux.HandleFunc("POST /blocks-render", s.editor(s.blockRender))
	mux.HandleFunc("POST /preview", s.editor(s.preview))
	mux.HandleFunc("GET /source/{slug...}", s.members(s.source))
	mux.HandleFunc("GET /history/{slug...}", s.members(s.history))
	mux.HandleFunc("GET /revision/{id}", s.members(s.revision))
	mux.HandleFunc("GET /diff/{id}", s.members(s.diff))
	mux.HandleFunc("GET /move/{slug...}", s.editor(s.moveForm))
	mux.HandleFunc("POST /move/{slug...}", s.editor(s.move))
	mux.HandleFunc("POST /delete/{slug...}", s.admin(s.delete))

	mux.HandleFunc("POST /revert/{id}", s.editor(s.revert))
	mux.HandleFunc("GET /special/trash", s.admin(s.trash))
	mux.HandleFunc("POST /special/trash/{id}/restore", s.admin(s.restore))
	mux.HandleFunc("POST /special/trash/{id}/purge", s.admin(s.purge))

	mux.HandleFunc("GET /special/posts", s.posts)
	mux.HandleFunc("GET /special/new-post", s.editor(s.newPost))
	mux.HandleFunc("GET /feed.xml", s.feed)

	mux.HandleFunc("GET /special/recent", s.members(s.recent))
	mux.HandleFunc("GET /special/all", s.members(s.all))
	mux.HandleFunc("GET /special/categories", s.members(s.categories))
	mux.HandleFunc("GET /special/wanted", s.members(s.wanted))
	mux.HandleFunc("GET /special/search", s.search)
	mux.HandleFunc("GET /special/random", s.members(s.random))
	mux.HandleFunc("GET /special/settings", s.admin(s.settingsForm))
	mux.HandleFunc("POST /special/settings", s.admin(s.settingsSave))
	mux.HandleFunc("GET /special/users", s.admin(s.users))
	mux.HandleFunc("POST /special/users", s.admin(s.usersPost))
	mux.HandleFunc("GET /special/menu", s.editor(s.menuForm))
	mux.HandleFunc("POST /special/menu", s.editor(s.menuSave))
	mux.HandleFunc("GET /special/github", s.admin(s.github))
	mux.HandleFunc("POST /special/github", s.admin(s.githubPost))
	mux.HandleFunc("GET /special/sites", s.hostAdmin(s.sitesPage))
	mux.HandleFunc("POST /special/sites", s.hostAdmin(s.sitesPost))
	mux.HandleFunc("GET /special/starters", s.admin(s.starters))
	mux.HandleFunc("POST /special/starters", s.admin(s.startersPost))
	mux.HandleFunc("POST /forms/{name}", s.formPost)
	mux.HandleFunc("GET /forms/{name}/thanks", s.formThanks)
	mux.HandleFunc("GET /special/inbox", s.admin(s.inbox))
	mux.HandleFunc("POST /special/inbox", s.admin(s.inboxPost))
	mux.HandleFunc("GET /special/inbox.csv", s.admin(s.inboxCSV))
	mux.HandleFunc("GET /custom.css", s.customCSS)
	mux.HandleFunc("GET /special/logins", s.admin(s.loginSettings))
	mux.HandleFunc("POST /special/logins", s.admin(s.loginSettingsPost))
	mux.HandleFunc("GET /special/webhooks", s.admin(s.webhooks))
	mux.HandleFunc("POST /special/webhooks", s.admin(s.webhooksPost))
	mux.HandleFunc("POST /account/unlink", s.editor(s.unlink))
	mux.HandleFunc("GET /account", s.editor(s.account))
	mux.HandleFunc("POST /account", s.editor(s.accountPost))
	mux.HandleFunc("GET /special/media", s.editor(s.mediaList))
	mux.HandleFunc("POST /special/media", s.editor(s.upload))
	mux.HandleFunc("GET /special/external", s.admin(s.external))
	mux.HandleFunc("POST /special/external", s.admin(s.fetchExternal))
	mux.HandleFunc("GET /media/{name}", s.media)

	// 稼働の確認用。非公開のサイトでも答える
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if err := s.svc.Ping(r.Context()); err != nil {
			s.opts.Logger.Error("データベースに接続できません", "err", err)
			http.Error(w, "database", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte("ok\n"))
	})

	mux.HandleFunc("GET /login", s.loginForm)
	mux.HandleFunc("POST /login", s.login)
	mux.HandleFunc("POST /logout", s.logout)
	mux.HandleFunc("GET /auth/{provider}/login", s.authStart)
	mux.HandleFunc("GET /auth/{provider}/callback", s.authCallback)

	csrf := http.NewCrossOriginProtection()
	return s.recoverer(securityHeaders(csrf.Handler(s.withUser(s.gate(mux)))))
}

// ---- 利用者と権限 ----

type ctxKey struct{}

func userFrom(r *http.Request) *wiki.User {
	u, _ := r.Context().Value(ctxKey{}).(*wiki.User)
	return u
}

func (s *Server) withUser(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie(sessionCookie); err == nil {
			u, err := s.svc.SessionUser(r.Context(), c.Value)
			if err != nil {
				s.fail(w, r, err)
				return
			}
			if u != nil {
				r = r.WithContext(context.WithValue(r.Context(), ctxKey{}, u))
			}
		}
		next.ServeHTTP(w, r)
	})
}

// private はログインした人だけに見せるサイトかを返す。設定を読めないときは、見せないほうに倒す
func (s *Server) private(r *http.Request) bool {
	if s.opts.Private {
		return true
	}
	st, err := s.svc.Settings(r.Context())
	return err != nil || st.Private == "1"
}

// gate は非公開のサイトで、ログインしていない人をログイン画面へ送る
func (s *Server) gate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 見せてよいものだけを挙げる。経路を足したときに公開されてしまわないようにするため
		open := r.URL.Path == "/login" || r.URL.Path == "/healthz" || strings.HasPrefix(r.URL.Path, "/static/") || strings.HasPrefix(r.URL.Path, "/auth/")
		if userFrom(r) == nil && !open && s.private(r) {
			s.toLogin(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) toLogin(w http.ResponseWriter, r *http.Request) {
	next := "/"
	if r.Method == http.MethodGet {
		next = r.URL.RequestURI()
	}
	http.Redirect(w, r, "/login?next="+url.QueryEscape(next), http.StatusSeeOther)
}

// editor はログインしている利用者だけに通す
func (s *Server) editor(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if userFrom(r) == nil {
			s.toLogin(w, r)
			return
		}
		h(w, r)
	}
}

// admin は管理者だけに通す
func (s *Server) admin(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !userFrom(r).IsAdmin() {
			s.status(w, r, http.StatusForbidden, "この操作は管理者だけができます")
			return
		}
		h(w, r)
	}
}

// ---- 画面の描画 ----

// pageTabs はページの上に並べるタブ
type pageTabs struct {
	User   *wiki.User
	Slug   string
	Active string // view / edit / history / source / move
	Exists bool
}

// crumbs は「技/炎/火の玉」なら「技」「技/炎」を返す（パンくずの途中の段）
func crumbs(slug string) []string {
	var out []string
	for i, r := range slug {
		if r == '/' {
			out = append(out, slug[:i])
		}
	}
	return out
}

// hookForm は通知の送り先 1 つ分の入力欄
type hookForm struct {
	wiki.Webhook
	Page webhooksData
}

type pageData struct {
	SiteTitle string
	Site      wiki.Settings
	Style     template.CSS // 設定した色
	Meta      *shareMeta
	Title     string
	User      *wiki.User
	Sidebar   template.HTML
	Query     string
	Locked    bool          // 非公開のサイトをログインせずに見ている（メニューなどを出さない）
	Pending   int           // まだ対応していない、フォームの内容の数（管理者だけ）
	HostAdmin bool          // ほかのサイトを管理できる
	IsSite    bool          // 普通のサイトとして見せる
	Nav       template.HTML // サイトのときの横のメニュー
	Footer    template.HTML // サイトのときのフッター
	Wide      bool          // 画面いっぱいを使う編集画面。メニューなどを出さない
	Landing   bool          // 題などを出さず、全幅で見せるページ
	HasPosts  bool          // 公開中の記事がある（記事の一覧と RSS への入口を出す）
	Data      any
}

func (s *Server) render(w http.ResponseWriter, r *http.Request, status int, name, title string, data any) {
	t, ok := s.pages[name]
	if !ok {
		http.Error(w, "template not found: "+name, http.StatusInternalServerError)
		return
	}
	site, err := s.svc.Settings(r.Context())
	if err != nil {
		s.opts.Logger.Error("設定を読めません", "err", err)
	}
	pd := pageData{SiteTitle: s.opts.SiteTitle, Site: site, Title: title, User: userFrom(r), Data: data, Query: r.URL.Query().Get("q")}
	if site.Title != "" {
		pd.SiteTitle = site.Title
	}
	pd.Style = themeStyle(site)
	pd.Locked = pd.User == nil && s.private(r)
	pd.HostAdmin = s.opts.Sites != nil && pd.User.IsAdmin()
	if pd.User.IsAdmin() {
		if pd.Pending, err = s.svc.PendingSubmissions(r.Context()); err != nil {
			s.opts.Logger.Error("届いた内容を数えられません", "err", err)
		}
	}
	part := func(slug string) template.HTML {
		p, err := s.svc.Page(r.Context(), slug)
		if err != nil || pd.Locked || !p.Public() {
			return ""
		}
		h, err := s.svc.Expand(r.Context(), p.HTML)
		if err != nil {
			s.opts.Logger.Error("画面の部品を表示できません", "page", slug, "err", err)
		}
		return h
	}
	current := ""
	if v, ok := data.(viewData); ok && !pd.Locked {
		pd.Meta = s.shareMeta(r, site, v)
		pd.Landing = v.Landing
		current = wiki.URL(v.Slug)
	}
	_, pd.Wide = data.(blockEditData)
	if pd.IsSite = site.IsSite(); pd.IsSite {
		pd.Nav, pd.Footer = navTree(part(SidebarPage), current), part(FooterPage)
	} else {
		pd.Sidebar = sidebarTree(part(SidebarPage), current)
	}
	if !pd.Locked {
		posts, err := s.svc.Posts(r.Context(), wiki.PostQuery{Limit: 1})
		if err != nil {
			s.opts.Logger.Error("記事を調べられません", "err", err)
		}
		pd.HasPosts = len(posts) > 0
	}
	var b strings.Builder
	if err := t.Execute(&b, pd); err != nil {
		s.opts.Logger.Error("template", "name", name, "err", err)
		http.Error(w, "画面を表示できません", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	out := b.String()
	if pd.IsSite {
		out = shortenLinks(out)
	}
	_, _ = w.Write([]byte(out))
}

// shareMeta は SNS などで共有したときに出る情報
type shareMeta struct {
	URL, Description, Image string
}

func (s *Server) shareMeta(r *http.Request, site wiki.Settings, v viewData) *shareMeta {
	base := s.baseURL(r)
	m := &shareMeta{URL: base + wiki.URL(v.Slug), Description: site.Description}
	if site.ShareImage != "" {
		m.Image = base + "/media/" + url.PathEscape(site.ShareImage)
	}
	if v.Page != nil && v.Slug != FrontPage {
		if d, err := s.svc.Summary(r.Context(), v.Page.ID); err == nil && d != "" {
			m.Description = d
		}
	}
	return m
}

func (s *Server) status(w http.ResponseWriter, r *http.Request, code int, msg string) {
	s.render(w, r, code, "message", http.StatusText(code), msg)
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, wiki.ErrNotFound):
		s.status(w, r, http.StatusNotFound, err.Error())
	case errors.Is(err, wiki.ErrBadSlug):
		s.status(w, r, http.StatusBadRequest, err.Error())
	case errors.Is(err, wiki.ErrForbidden):
		s.status(w, r, http.StatusForbidden, err.Error())
	case errors.Is(err, wiki.ErrConflict), errors.Is(err, wiki.ErrExists):
		s.status(w, r, http.StatusConflict, err.Error())
	default:
		s.opts.Logger.Error("request failed", "path", r.URL.Path, "err", err)
		s.status(w, r, http.StatusInternalServerError, "サーバーで問題が起きました")
	}
}

func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				if v == http.ErrAbortHandler {
					panic(v)
				}
				s.opts.Logger.Error("panic", "path", r.URL.Path, "value", v)
				http.Error(w, "サーバーで問題が起きました", http.StatusInternalServerError)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func securityHeaders(next http.Handler) http.Handler {
	const csp = "default-src 'self'; img-src 'self' https: data:; frame-src https://www.youtube-nocookie.com; " +
		"style-src 'self' 'unsafe-inline'; script-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		h.Set("X-Frame-Options", "DENY")
		next.ServeHTTP(w, r)
	})
}

func cacheFor(next http.Handler, d time.Duration) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age="+strconv.Itoa(int(d.Seconds())))
		next.ServeHTTP(w, r)
	})
}

// slugParam は URL のページ名を正規化する。正規の URL でなければそちらへ転送して false を返す
func (s *Server) slugParam(w http.ResponseWriter, r *http.Request, prefix string) (string, bool) {
	slug, err := wiki.NormalizeSlug(r.PathValue("slug"))
	if err != nil {
		s.status(w, r, http.StatusBadRequest, err.Error())
		return "", false
	}
	canonical := actionURL(strings.Trim(prefix, "/"), slug)
	if r.URL.Path != mustUnescape(canonical) {
		target := canonical
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, target, http.StatusMovedPermanently)
		return "", false
	}
	return slug, true
}

func mustUnescape(p string) string {
	u, err := url.PathUnescape(p)
	if err != nil {
		return p
	}
	return u
}

// ---- ログイン回数の制限 ----

type limiter struct {
	mu     sync.Mutex
	max    int
	window time.Duration
	hits   map[string][]time.Time
}

func newLimiter(max int, window time.Duration) *limiter {
	return &limiter{max: max, window: window, hits: map[string][]time.Time{}}
}

func (l *limiter) allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	keep := l.hits[key][:0]
	for _, t := range l.hits[key] {
		if now.Sub(t) < l.window {
			keep = append(keep, t)
		}
	}
	if len(keep) >= l.max {
		l.hits[key] = keep
		return false
	}
	l.hits[key] = append(keep, now)
	if len(l.hits) > 10000 {
		l.hits = map[string][]time.Time{}
	}
	return true
}

// clientIP は利用者の IP を返す。信頼するプロキシから来たときだけ X-Forwarded-For を見る。
// 左側は利用者が自由に書けるので、右から見て最初の「信頼するプロキシではない IP」を使う。
func (s *Server) clientIP(r *http.Request) string {
	ap, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	ip := ap.Addr().Unmap()
	if !s.trusted(ip) {
		return ip.String()
	}
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(hops) - 1; i >= 0; i-- {
		hop, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			break
		}
		ip = hop.Unmap()
		if !s.trusted(ip) {
			break
		}
	}
	return ip.String()
}

func (s *Server) trusted(ip netip.Addr) bool {
	for _, p := range s.opts.TrustedProxies {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// issuesView は記法の問題を行番号順に並べたもの
func issuesView(issues []markup.Issue) []markup.Issue {
	out := append([]markup.Issue(nil), issues...)
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j-1].Line > out[j].Line; j-- {
			out[j-1], out[j] = out[j], out[j-1]
		}
	}
	return out
}
