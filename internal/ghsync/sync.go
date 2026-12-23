package ghsync

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/albardoo02/klados/internal/wiki"
)

// Options は同期の設定
type Options struct {
	Logger  *slog.Logger
	Private bool   // ログインした人だけに見せるサイト。公開リポジトリには送らない
	BaseURL string // コミットの作者のメールアドレスに使う
	Title   string // 利用者がいない変更の、作者の名前
}

// change は 1 つのページの変更。source が nil なら消えた（または非公開になった）
type change struct {
	slug    string
	source  *string
	message string
	author  string
	at      time.Time
}

// Syncer は変更を 1 つずつコミットし、取りこぼしを定期的に埋める
type Syncer struct {
	svc     *wiki.Service
	opts    Options
	http    *http.Client
	base    string
	changes chan change
	poke    chan struct{}
	stop    chan struct{}
	done    chan struct{}
	busy    atomic.Bool
	pace    time.Duration // 画像を続けて送るときの間隔（GitHub の利用制限に合わせる）
	every   time.Duration
	hold    time.Time // 失敗したあと、この時刻までは自動で試さない
}

const (
	mediaBatch = 40
	retryAfter = 10 * time.Minute
)

// Start は同期を始める。svc の保存と削除の通知を受け取るので、リクエストを受け始める前に呼ぶ
func Start(svc *wiki.Service, opts Options) *Syncer {
	s := newSyncer(svc, opts)
	go s.run()
	return s
}

func newSyncer(svc *wiki.Service, opts Options) *Syncer {
	s := &Syncer{
		svc: svc, opts: opts, http: &http.Client{Timeout: time.Minute}, base: "https://api.github.com",
		changes: make(chan change, 500), poke: make(chan struct{}, 1), stop: make(chan struct{}), done: make(chan struct{}),
		pace: time.Second, every: time.Minute,
	}
	svc.OnSaved(func(_ context.Context, ev wiki.SavedEvent) {
		c := change{slug: ev.Page.Slug, at: ev.Page.UpdatedAt, author: name(ev.User)}
		if ev.Page.Public() {
			c.source = &ev.Page.Source
		}
		verb := "更新"
		switch {
		case c.source == nil:
			verb = "非公開"
		case ev.Published:
			verb = "公開"
			c.at = time.Now()
		}
		c.message = verb + ": " + ev.Page.Title
		if ev.Summary != "" && c.source != nil { // 下書きの要約は外に出さない
			c.message += "\n\n" + ev.Summary
		}
		s.add(c)
	})
	svc.OnDeleted(func(_ context.Context, ev wiki.DeletedEvent) {
		s.add(change{slug: ev.Page.Slug, message: "削除: " + ev.Page.Title, author: name(ev.User), at: time.Now()})
	})
	return s
}

func name(u *wiki.User) string {
	if u == nil {
		return ""
	}
	return u.Name
}

func (s *Syncer) add(c change) {
	select {
	case s.changes <- c:
	default: // あふれた分は、まとめて送るほうで拾う
	}
}

// Poke は、すぐに同期するよう頼む
func (s *Syncer) Poke() {
	select {
	case s.poke <- struct{}{}:
	default:
	}
}

// Busy は送っている最中かを返す
func (s *Syncer) Busy() bool { return s.busy.Load() }

// Close は残りの変更を送り終えるか、ctx が終わるまで待つ
func (s *Syncer) Close(ctx context.Context) {
	close(s.stop)
	select {
	case <-s.done:
	case <-ctx.Done():
	}
}

func (s *Syncer) run() {
	defer close(s.done)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	t := time.NewTicker(s.every)
	defer t.Stop()
	s.all(ctx)
	for {
		select {
		case c := <-s.changes:
			s.one(ctx, c)
			if len(s.changes) == 0 {
				s.all(ctx) // ページの移動など、変更の知らせに含まれない分
			}
		case <-s.poke:
			s.hold = time.Time{}
			s.all(ctx)
		case <-t.C:
			s.all(ctx)
		case <-s.stop:
			for len(s.changes) > 0 {
				s.one(ctx, <-s.changes)
			}
			return
		}
	}
}

// one は 1 つの変更を、編集した人のコミットとして送る
func (s *Syncer) one(ctx context.Context, c change) {
	s.with(ctx, func(cfg wiki.GitHubConfig) error {
		sent, err := s.svc.GitHubFiles(ctx)
		if err != nil {
			return err
		}
		path, want := cfg.PagePath(c.slug), map[string]file{}
		if c.source != nil {
			want[path] = text(*c.source)
		}
		only := map[string]string{}
		if h, ok := sent[path]; ok {
			only[path] = h
		}
		return s.push(ctx, cfg, only, want, c.message, c.author, c.at)
	})
}

// all は今の内容と送った記録を比べ、違う分をまとめて送る
func (s *Syncer) all(ctx context.Context) {
	s.with(ctx, func(cfg wiki.GitHubConfig) error {
		sent, err := s.svc.GitHubFiles(ctx)
		if err != nil {
			return err
		}
		pages, err := s.svc.PublicSources(ctx)
		if err != nil {
			return err
		}
		mediaDir := cfg.MediaPath("")
		sentPages, sentMedia := map[string]string{}, map[string]string{}
		for p, h := range sent {
			if strings.HasPrefix(p, mediaDir) {
				sentMedia[p] = h
			} else {
				sentPages[p] = h
			}
		}
		want := map[string]file{}
		for slug, src := range pages {
			want[cfg.PagePath(slug)] = text(src)
		}
		message := "Wiki の内容を反映"
		if len(sentPages) == 0 {
			message = "Wiki の内容を記録し始める"
		}
		if err := s.push(ctx, cfg, sentPages, want, message, "", time.Now()); err != nil {
			return err
		}
		if !cfg.Media {
			return nil
		}
		items, err := s.svc.MediaList(ctx, 100000)
		if err != nil {
			return err
		}
		// 画像は後から中身が変わらないので、まだ送っていない名前だけを、小分けにして送る
		batch := map[string]file{}
		flush := func() error {
			if len(batch) == 0 {
				return nil
			}
			err := s.push(ctx, cfg, map[string]string{}, batch, fmt.Sprintf("画像を追加（%d 件）", len(batch)), "", time.Now())
			batch = map[string]file{}
			return err
		}
		for _, m := range items {
			p := cfg.MediaPath(m.Name)
			if _, ok := sentMedia[p]; ok {
				continue
			}
			data, err := s.svc.ReadMedia(m.Name)
			if err != nil {
				s.opts.Logger.Warn("画像を読めないので GitHub に送りません", "name", m.Name, "err", err)
				continue
			}
			batch[p] = file{data: data, hash: blobHash(data), binary: true}
			if len(batch) >= mediaBatch {
				if err := flush(); err != nil {
					return err
				}
				if s.stopping() {
					return nil
				}
			}
		}
		return flush()
	})
}

func (s *Syncer) stopping() bool {
	select {
	case <-s.stop:
		return true
	default:
		return false
	}
}

// with は設定が有効なときだけ fn を呼び、失敗を記録する
func (s *Syncer) with(ctx context.Context, fn func(wiki.GitHubConfig) error) {
	if time.Now().Before(s.hold) {
		return
	}
	cfg, err := s.svc.GitHub(ctx)
	if err != nil {
		s.opts.Logger.Error("GitHub の設定を読めません", "err", err)
		return
	}
	if !cfg.Ready() {
		return
	}
	s.busy.Store(true)
	defer s.busy.Store(false)
	if err := fn(cfg); err != nil {
		s.hold = time.Now().Add(retryAfter)
		s.opts.Logger.Warn("GitHub に送れません", "repo", cfg.Repo, "err", err)
		if cfg.LastError == "" { // 直るまでの間、同じ失敗を何度も知らせない
			s.svc.Emit(ctx, wiki.Event{Kind: "problem", Title: "GitHub に送れません", Summary: err.Error(), Link: "/special/github"})
		}
		if err := s.svc.GitHubFailed(ctx, err.Error()); err != nil {
			s.opts.Logger.Error("GitHub の結果を記録できません", "err", err)
		}
	}
}

type file struct {
	data   []byte
	hash   string
	binary bool
}

func text(src string) file {
	b := []byte(strings.ToValidUTF8(src, "�"))
	return file{data: b, hash: blobHash(b)}
}

// blobHash は git と同じ方法でファイルのハッシュを求める
func blobHash(b []byte) string {
	h := sha1.New()
	fmt.Fprintf(h, "blob %d\x00", len(b))
	h.Write(b)
	return hex.EncodeToString(h.Sum(nil))
}

// push は sent（前に送ったもの）を want にするコミットを作る。違いが無ければ通信もしない
func (s *Syncer) push(ctx context.Context, cfg wiki.GitHubConfig, sent map[string]string, want map[string]file, message, author string, at time.Time) error {
	var paths []string
	for p, f := range want {
		if sent[p] != f.hash {
			paths = append(paths, p)
		}
	}
	for p := range sent {
		if _, ok := want[p]; !ok {
			paths = append(paths, p)
		}
	}
	if len(paths) == 0 {
		return nil
	}
	sort.Strings(paths)

	a := &api{http: s.http, base: s.base, repo: cfg.Repo, token: cfg.Token}
	info, err := a.info(ctx)
	if err != nil {
		return err
	}
	st, err := s.svc.Settings(ctx)
	if err != nil {
		return err
	}
	if (s.opts.Private || st.Private == "1") && !info.Private {
		return errors.New("このサイトは非公開なので、公開リポジトリには送りません。リポジトリを非公開にしてください")
	}
	by := person{Name: author, Email: s.email(), Date: at}
	if by.Name == "" {
		by.Name = s.title(ctx)
	}
	blobs := map[string]string{}
	for try := 1; ; try++ {
		commit, done, err := s.tryPush(ctx, a, cfg, info, paths, sent, want, blobs, message, by)
		if isCode(err, http.StatusUnprocessableEntity, http.StatusConflict) && try < 3 {
			continue // その間に誰かが push した。最新の状態からやり直す
		}
		if err != nil {
			return err
		}
		return s.svc.GitHubSent(ctx, cfg, commit, done)
	}
}

func (s *Syncer) tryPush(ctx context.Context, a *api, cfg wiki.GitHubConfig, info repoInfo, paths []string, sent map[string]string, want map[string]file, blobs map[string]string, message string, by person) (string, map[string]string, error) {
	head, err := a.head(ctx, cfg.Branch, info.DefaultBranch)
	if err != nil {
		return "", nil, err
	}
	base, remote, err := a.tree(ctx, head)
	if err != nil {
		return "", nil, err
	}
	var entries []treeEntry
	done := map[string]string{}
	for _, p := range paths {
		f, ok := want[p]
		done[p] = f.hash
		e := treeEntry{Path: p, Mode: "100644", Type: "blob"}
		switch {
		case !ok:
			if _, exists := remote[p]; !exists {
				continue // GitHub の側で、すでに消されている
			}
			e.remove = true
		case remote[p] == f.hash:
			continue
		case f.binary:
			if blobs[p] == "" {
				if len(blobs) > 0 {
					select {
					case <-ctx.Done():
						return "", nil, ctx.Err()
					case <-time.After(s.pace):
					}
				}
				if blobs[p], err = a.blob(ctx, f.data); err != nil {
					return "", nil, err
				}
			}
			sha := blobs[p]
			e.SHA = &sha
		default:
			body := string(f.data)
			e.Content = &body
		}
		entries = append(entries, e)
	}
	if len(entries) == 0 {
		return "", done, nil
	}
	commit, err := a.commit(ctx, cfg.Branch, head, base, entries, message, by)
	return commit, done, err
}

func (s *Syncer) email() string {
	if u, err := url.Parse(s.opts.BaseURL); err == nil && u.Hostname() != "" {
		return "noreply@" + u.Hostname()
	}
	return "noreply@klados.invalid"
}

func (s *Syncer) title(ctx context.Context) string {
	if st, err := s.svc.Settings(ctx); err == nil && st.Title != "" {
		return st.Title
	}
	return s.opts.Title
}

// Check は設定のとおりに書き込めそうかを確かめ、公開リポジトリかを返す
func (s *Syncer) Check(ctx context.Context, cfg wiki.GitHubConfig) (public bool, err error) {
	a := &api{http: s.http, base: s.base, repo: cfg.Repo, token: cfg.Token}
	info, err := a.info(ctx)
	if err != nil {
		return false, err
	}
	if !info.Permissions.Push {
		return false, errors.New("トークンにこのリポジトリへ書き込む権限がありません。Contents の Read and write が必要です")
	}
	return !info.Private, nil
}
