package cli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/albardoo02/klados/ext"
	"github.com/albardoo02/klados/internal/ghsync"
	"github.com/albardoo02/klados/internal/server"
	"github.com/albardoo02/klados/internal/starter"
	"github.com/albardoo02/klados/internal/wiki"
)

// 1 つの Klados で複数のサイトを動かす。サイトごとにデータベースもメディアも利用者も別で、
// 分けるのはホスト名だけにする。-data のディレクトリが本体のサイトで、ほかは <data>/sites/<識別名> に置く。

const sitesDir = "sites"

// site は動いているサイト 1 つ
type site struct {
	svc      *wiki.Service
	handler  http.Handler
	notifier *server.Notifier
	github   *ghsync.Syncer
	closeDB  func()
	stop     context.CancelFunc
	due      chan struct{}
	busy     sync.RWMutex // 処理中のリクエストが読み取りで持つ。閉じるときは、終わるのを待つ
	closed   bool
}

type siteConfig struct {
	title, baseURL string
	secure         bool
	private        bool
	proxies        []netip.Prefix
	log            *slog.Logger
	exts           []ext.Extension
	sites          server.SiteManager // 本体のサイトだけに渡す
}

func openSite(dir string, c siteConfig) (*site, error) {
	svc, closeDB, err := openService(dir)
	if err != nil {
		return nil, fmt.Errorf("データベースを開けません: %w", err)
	}
	providers, err := setupExtensions(c.exts, svc, c.log, true)
	if err != nil {
		closeDB()
		return nil, err
	}
	opts := server.Options{
		SiteTitle: c.title, SecureCookie: c.secure, Logger: c.log, BaseURL: c.baseURL, AuthProviders: providers, Private: c.private, TrustedProxies: c.proxies, Sites: c.sites,
	}
	s := &site{svc: svc, closeDB: closeDB, due: make(chan struct{})}
	// 画面の準備を先に確かめ、動き続ける処理は最後に始める
	if _, err := server.New(svc, opts); err != nil {
		closeDB()
		return nil, err
	}
	s.notifier = server.StartNotifier(svc, opts)
	s.github = ghsync.Start(svc, ghsync.Options{Logger: c.log, Private: c.private, BaseURL: c.baseURL, Title: c.title})
	opts.Notifier, opts.GitHub = s.notifier, s.github
	srv, err := server.New(svc, opts)
	if err != nil {
		closeDB()
		return nil, err
	}
	s.handler = srv.Handler()
	ctx, cancel := context.WithCancel(context.Background())
	s.stop = cancel
	go func() { // 予約の時刻が来たページを知らせる
		defer close(s.due)
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if err := svc.PublishDue(ctx); err != nil && ctx.Err() == nil {
					c.log.Error("予約の公開を知らせられません", "err", err)
				}
			}
		}
	}()
	return s, nil
}

func (s *site) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.busy.RLock()
	defer s.busy.RUnlock()
	if s.closed {
		http.Error(w, "このサイトは停止しています", http.StatusServiceUnavailable)
		return
	}
	s.handler.ServeHTTP(w, r)
}

// close は処理中のリクエストを待ち、保存後の処理 → 通知の順に終わらせる（処理の中で通知を加えるため）
func (s *site) close() {
	s.busy.Lock()
	s.closed = true
	s.busy.Unlock()
	s.stop()
	<-s.due
	s.svc.Wait()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s.notifier.Close(ctx)
	s.github.Close(ctx)
	s.closeDB()
}

// siteHost はホスト名でサイトを選ぶ。どれにも当てはまらなければ本体のサイトを見せる
type siteHost struct {
	dir     string
	config  siteConfig
	primary *site

	change sync.Mutex   // サイトを増やす・変える・消す操作を 1 つずつにする
	mu     sync.RWMutex // 下の 3 つを守る
	hosts  map[string]*site
	open   map[string]*site
	failed map[string]string // 開けなかったサイトと理由
}

func newSiteHost(dir string, c siteConfig) (*siteHost, error) {
	h := &siteHost{dir: dir, config: c, hosts: map[string]*site{}, open: map[string]*site{}, failed: map[string]string{}}
	pc := c
	pc.sites = h
	var err error
	if h.primary, err = openSite(dir, pc); err != nil {
		return nil, err
	}
	sites, err := h.primary.svc.Sites(context.Background())
	if err != nil {
		h.primary.close()
		return nil, err
	}
	for _, x := range sites {
		if x.Enabled {
			_ = h.start(x) // 1 つが開けなくても、ほかのサイトは動かす
		}
	}
	return h, nil
}

func (h *siteHost) path(id string) string { return filepath.Join(h.dir, sitesDir, id) }

func (h *siteHost) https() bool {
	return h.config.secure || strings.HasPrefix(h.config.baseURL, "https://")
}

// start はサイトを開いて、ホスト名を割り当てる
func (h *siteHost) start(x wiki.Site) error {
	c := h.config
	c.title, c.baseURL, c.private, c.sites = x.ID, "", false, nil
	c.log = c.log.With("site", x.ID)
	if h.https() && len(x.Hosts) > 0 {
		c.baseURL = "https://" + x.Hosts[0]
	}
	s, err := openSite(h.path(x.ID), c)
	h.mu.Lock()
	defer h.mu.Unlock()
	if err != nil {
		h.failed[x.ID] = err.Error()
		c.log.Error("サイトを開けません", "err", err)
		return err
	}
	delete(h.failed, x.ID)
	h.open[x.ID] = s
	for _, name := range x.Hosts {
		h.hosts[name] = s
	}
	return nil
}

// halt はサイトを止める
func (h *siteHost) halt(id string) {
	h.mu.Lock()
	s := h.open[id]
	delete(h.open, id)
	delete(h.failed, id)
	for name, x := range h.hosts {
		if x == s {
			delete(h.hosts, name)
		}
	}
	h.mu.Unlock()
	if s != nil {
		s.close()
	}
}

func (h *siteHost) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name := r.Host
	if host, _, err := net.SplitHostPort(name); err == nil {
		name = host
	}
	h.mu.RLock()
	s := h.hosts[strings.ToLower(strings.TrimSuffix(name, "."))]
	h.mu.RUnlock()
	if s == nil {
		s = h.primary
	}
	s.ServeHTTP(w, r)
}

func (h *siteHost) close() {
	h.change.Lock()
	defer h.change.Unlock()
	h.mu.RLock()
	var all []*site
	for _, s := range h.open {
		all = append(all, s)
	}
	h.mu.RUnlock()
	var wg sync.WaitGroup
	for _, s := range append(all, h.primary) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.close()
		}()
	}
	wg.Wait()
}

// ---- 管理画面から使う操作（server.SiteManager） ----

func (h *siteHost) List(ctx context.Context) ([]server.SiteInfo, error) {
	sites, err := h.primary.svc.Sites(ctx)
	if err != nil {
		return nil, err
	}
	var out []server.SiteInfo
	for _, x := range sites {
		i := server.SiteInfo{Site: x, Title: x.ID, Dir: h.path(x.ID)}
		h.mu.RLock()
		s := h.open[x.ID]
		i.Problem = h.failed[x.ID]
		h.mu.RUnlock()
		if s != nil {
			i.Running = true
			if st, err := s.svc.Settings(ctx); err == nil && st.Title != "" {
				i.Title = st.Title
			}
			if p, err := s.svc.AllPages(ctx, true); err == nil {
				i.Pages = len(p)
			}
		}
		if len(x.Hosts) > 0 {
			i.URL = map[bool]string{true: "https://", false: "http://"}[h.https()] + x.Hosts[0]
		}
		out = append(out, i)
	}
	return out, nil
}

// checkHosts は本体のサイトのホスト名を、ほかのサイトに割り当てられないようにする（管理画面に入れなくなるため）
func (h *siteHost) checkHosts(hosts []string, current string) error {
	own := map[string]bool{strings.ToLower(current): true}
	if u, err := url.Parse(h.config.baseURL); err == nil {
		own[strings.ToLower(u.Hostname())] = true
	}
	for _, x := range hosts {
		if own[x] {
			return wiki.SettingsError("「" + x + "」は本体のサイトのホスト名なので使えません")
		}
	}
	return nil
}

func (h *siteHost) Create(ctx context.Context, in server.NewSite) (err error) {
	h.change.Lock()
	defer h.change.Unlock()
	if err := h.checkHosts(in.Hosts, in.CurrentHost); err != nil {
		return err
	}
	x := wiki.Site{ID: in.ID, Hosts: in.Hosts, Enabled: true}
	var st *starter.Starter
	if in.Starter != "" {
		found, ok := starter.Find(in.Starter)
		if !ok {
			return wiki.SettingsError("知らないひな形です")
		}
		st = &found
	}
	dir := h.path(in.ID)
	if err := h.primary.svc.SaveSite(ctx, x, true); err != nil {
		return err
	}
	defer func() {
		if err != nil { // 途中で失敗したら、初めから無かったことにする
			_ = h.primary.svc.DeleteSite(context.WithoutCancel(ctx), in.ID)
		}
	}()
	if _, err := os.Stat(dir); err == nil {
		return wiki.SettingsError("置き場所 " + dir + " がすでにあります。別の識別名にしてください")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := h.prepare(ctx, dir, in, st); err != nil {
		_ = os.RemoveAll(dir) // いま作ったばかりのもの
		return err
	}
	return h.start(x)
}

// prepare は新しいサイトのデータを作る
func (h *siteHost) prepare(ctx context.Context, dir string, in server.NewSite, st *starter.Starter) error {
	svc, closeDB, err := openService(dir)
	if err != nil {
		return err
	}
	defer closeDB()
	if _, err := setupExtensions(h.config.exts, svc, h.config.log, false); err != nil {
		return err
	}
	if in.Password != "" {
		_, err = svc.CreateUser(ctx, in.User.Name, in.Password, wiki.RoleAdmin)
	} else {
		err = svc.CopyAdmin(ctx, h.primary.svc, in.User.ID)
	}
	if err != nil {
		return err
	}
	if err := svc.SaveSettings(ctx, wiki.Settings{Title: in.Title, Kind: "site"}); err != nil {
		return err
	}
	if st == nil {
		return nil
	}
	_, err = starter.Apply(ctx, svc, *st, nil)
	return err
}

func (h *siteHost) find(ctx context.Context, id string) (wiki.Site, error) {
	sites, err := h.primary.svc.Sites(ctx)
	if err != nil {
		return wiki.Site{}, err
	}
	for _, x := range sites {
		if x.ID == id {
			return x, nil
		}
	}
	return wiki.Site{}, wiki.ErrNotFound
}

func (h *siteHost) Update(ctx context.Context, id string, hosts []string, enabled bool, currentHost string) error {
	h.change.Lock()
	defer h.change.Unlock()
	x, err := h.find(ctx, id)
	if err != nil {
		return err
	}
	if err := h.checkHosts(hosts, currentHost); err != nil {
		return err
	}
	x.Hosts, x.Enabled = hosts, enabled
	if err := h.primary.svc.SaveSite(ctx, x, false); err != nil {
		return err
	}
	h.halt(id)
	if !enabled {
		return nil
	}
	if err := h.start(x); err != nil {
		return wiki.SettingsError("保存しましたが、サイトを開けませんでした: " + err.Error())
	}
	return nil
}

func (h *siteHost) Remove(ctx context.Context, id string) (string, error) {
	h.change.Lock()
	defer h.change.Unlock()
	if _, err := h.find(ctx, id); err != nil {
		return "", err
	}
	h.halt(id)
	// データは消さずに脇へ移す。間違いでも戻せる
	kept := filepath.Join(h.dir, sitesDir, ".removed", id+"-"+time.Now().UTC().Format("20060102-150405"))
	if err := os.MkdirAll(filepath.Dir(kept), 0o750); err != nil {
		return "", err
	}
	if err := os.Rename(h.path(id), kept); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	return kept, h.primary.svc.DeleteSite(ctx, id)
}
