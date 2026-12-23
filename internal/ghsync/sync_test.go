package ghsync

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/albardoo02/klados/internal/db"
	"github.com/albardoo02/klados/internal/wiki"
)

// fakeGitHub は Git の API のうち、同期が使う部分だけを再現する
type fakeGitHub struct {
	t       *testing.T
	mu      sync.Mutex
	private bool
	refs    map[string]string            // ブランチ → コミット
	commits map[string]fakeCommit        // コミット
	trees   map[string]map[string]string // 木 → 場所 → ハッシュ
	blobs   map[string][]byte
	n       int
	calls   int
	onPatch func() // ref を進める直前に呼ぶ（割り込みの再現）
	limit   bool
}

type fakeCommit struct {
	tree, parent, message, author, email string
}

func (g *fakeGitHub) id(kind string) string { g.n++; return fmt.Sprintf("%s%d", kind, g.n) }

func (g *fakeGitHub) put(b []byte) string { h := blobHash(b); g.blobs[h] = b; return h }

func (g *fakeGitHub) commit(branch string, files map[string]string, msg string) {
	t, c := g.id("tree"), g.id("commit")
	g.trees[t] = files
	g.commits[c] = fakeCommit{tree: t, parent: g.refs[branch], message: msg, author: "人"}
	g.refs[branch] = c
}

func (g *fakeGitHub) files(branch string) map[string]string {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := map[string]string{}
	for p, h := range g.trees[g.commits[g.refs[branch]].tree] {
		out[p] = string(g.blobs[h])
	}
	return out
}

func (g *fakeGitHub) log(branch string) (out []fakeCommit) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for c := g.refs[branch]; c != ""; c = g.commits[c].parent {
		out = append(out, g.commits[c])
	}
	return out
}

func (g *fakeGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls++
	fail := func(code int, msg string) {
		w.WriteHeader(code)
		fmt.Fprintf(w, `{"message":%q}`, msg)
	}
	ok := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	if r.Header.Get("Authorization") != "Bearer tok" {
		fail(401, "Bad credentials")
		return
	}
	if g.limit {
		fail(403, "You have exceeded a secondary rate limit")
		return
	}
	path, found := strings.CutPrefix(r.URL.Path, "/repos/me/wiki")
	if !found {
		fail(404, "Not Found")
		return
	}
	var in map[string]json.RawMessage
	if r.Body != nil {
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &in)
	}
	str := func(k string) (s string) { _ = json.Unmarshal(in[k], &s); return s }
	switch {
	case path == "":
		ok(map[string]any{"private": g.private, "default_branch": "main", "permissions": map[string]bool{"push": true}})
	case strings.HasPrefix(path, "/git/ref/heads/"):
		if len(g.refs) == 0 {
			fail(409, "Git Repository is empty.")
		} else if c := g.refs[strings.TrimPrefix(path, "/git/ref/heads/")]; c == "" {
			fail(404, "Not Found")
		} else {
			ok(map[string]any{"object": object{c}})
		}
	case path == "/contents/README.md" && r.Method == "PUT":
		b, _ := base64.StdEncoding.DecodeString(str("content"))
		g.commit("main", map[string]string{"README.md": g.put(b)}, str("message"))
		ok(map[string]any{"commit": object{g.refs["main"]}})
	case path == "/git/refs":
		g.refs[strings.TrimPrefix(str("ref"), "refs/heads/")] = str("sha")
		ok(object{})
	case strings.HasPrefix(path, "/git/commits/"):
		ok(map[string]any{"tree": object{g.commits[strings.TrimPrefix(path, "/git/commits/")].tree}})
	case strings.HasPrefix(path, "/git/trees/"):
		list := []map[string]string{{"path": "content", "type": "tree", "sha": "x"}}
		for p, h := range g.trees[strings.TrimPrefix(path, "/git/trees/")] {
			list = append(list, map[string]string{"path": p, "type": "blob", "sha": h})
		}
		ok(map[string]any{"tree": list})
	case path == "/git/blobs":
		b, _ := base64.StdEncoding.DecodeString(str("content"))
		ok(object{g.put(b)})
	case path == "/git/trees":
		files := map[string]string{}
		for p, h := range g.trees[str("base_tree")] {
			files[p] = h
		}
		var entries []map[string]*string
		_ = json.Unmarshal(in["tree"], &entries)
		for _, e := range entries {
			p := *e["path"]
			sha, hasSHA := e["sha"]
			switch {
			case e["content"] != nil:
				files[p] = g.put([]byte(*e["content"]))
			case hasSHA && sha == nil:
				if _, exists := files[p]; !exists {
					fail(422, "tree.sha deletes a missing file")
					return
				}
				delete(files, p)
			case hasSHA && g.blobs[*sha] != nil:
				files[p] = *sha
			default:
				g.t.Errorf("bad tree entry %v", e)
				fail(422, "bad entry")
				return
			}
		}
		id := g.id("tree")
		g.trees[id] = files
		ok(object{id})
	case path == "/git/commits":
		var parents []string
		_ = json.Unmarshal(in["parents"], &parents)
		var by person
		_ = json.Unmarshal(in["author"], &by)
		id := g.id("commit")
		g.commits[id] = fakeCommit{tree: str("tree"), parent: parents[0], message: str("message"), author: by.Name, email: by.Email}
		ok(object{id})
	case strings.HasPrefix(path, "/git/refs/heads/") && r.Method == "PATCH":
		if g.onPatch != nil {
			f := g.onPatch
			g.onPatch = nil
			f()
		}
		branch := strings.TrimPrefix(path, "/git/refs/heads/")
		if string(in["force"]) != "false" {
			g.t.Error("force push")
		}
		if g.commits[str("sha")].parent != g.refs[branch] {
			fail(422, "Update is not a fast forward")
			return
		}
		g.refs[branch] = str("sha")
		ok(object{})
	default:
		g.t.Errorf("unexpected %s %s", r.Method, path)
		fail(404, "Not Found")
	}
}

func setup(t *testing.T, opts Options) (*fakeGitHub, *Syncer, *wiki.Service) {
	t.Helper()
	g := &fakeGitHub{t: t, refs: map[string]string{}, commits: map[string]fakeCommit{}, trees: map[string]map[string]string{}, blobs: map[string][]byte{}}
	ts := httptest.NewServer(g)
	t.Cleanup(ts.Close)
	svc := open(t)
	opts.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	s := newSyncer(svc, opts)
	s.base, s.pace = ts.URL, 0
	return g, s, svc
}

func open(t *testing.T) *wiki.Service {
	t.Helper()
	dir := t.TempDir()
	d, err := db.Open(filepath.Join(dir, "klados.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return wiki.New(d, filepath.Join(dir, "media"))
}

var ctx = context.Background()

func enable(t *testing.T, svc *wiki.Service, c wiki.GitHubConfig) {
	t.Helper()
	c.Repo, c.Token, c.Enabled = "me/wiki", "tok", true
	if err := svc.SaveGitHub(ctx, c); err != nil {
		t.Fatal(err)
	}
}

func save(t *testing.T, svc *wiki.Service, slug, src, summary string, u *wiki.User) {
	t.Helper()
	if _, err := svc.Save(ctx, wiki.SaveInput{Slug: slug, Source: src, Summary: summary, User: u, UserName: "import"}); err != nil {
		t.Fatal(err)
	}
	svc.Wait()
}

// drain は run と同じ順で、たまった変更を送る
func (s *Syncer) drain() {
	for len(s.changes) > 0 {
		s.one(ctx, <-s.changes)
	}
	s.all(ctx)
}

func problem(t *testing.T, svc *wiki.Service) string {
	t.Helper()
	c, err := svc.GitHub(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return c.LastError
}

func TestSync(t *testing.T) {
	g, s, svc := setup(t, Options{BaseURL: "https://wiki.example.com", Title: "サイト"})
	png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
	if _, err := svc.SaveMedia(ctx, "図 1.png", bytes.NewReader(png), nil); err != nil {
		t.Fatal(err)
	}
	save(t, svc, "index", "トップ\n", "", nil)
	save(t, svc, "Klados:Sidebar", "- [[index]]\n", "", nil)
	save(t, svc, "技/炎", "熱い\n", "", nil)
	save(t, svc, "秘密", "---\ndraft: true\n---\n内緒\n", "内緒の要約", nil)
	save(t, svc, "予約", "---\ndate: 2999-01-01\n---\n内緒\n", "", nil)
	s.drain()
	if g.calls != 0 {
		t.Fatal("talked to GitHub before it was enabled")
	}

	// 空のリポジトリから始める
	enable(t, svc, wiki.GitHubConfig{Media: true})
	s.drain()
	if p := problem(t, svc); p != "" {
		t.Fatal(p)
	}
	files := g.files("main")
	if len(files) != 5 || files["content/index.md"] != "トップ\n" || files["content/Klados%3ASidebar.md"] == "" || files["content/技/炎.md"] != "熱い\n" || files["media/図 1.png"] != string(png) || files["README.md"] == "" {
		t.Fatalf("files = %v", files)
	}
	n := g.calls
	s.drain()
	if g.calls != n {
		t.Error("talked to GitHub although nothing changed")
	}

	// 編集は、編集した人のコミットになる
	u, err := svc.CreateUser(ctx, "書いた人", "long enough pw", wiki.RoleEditor)
	if err != nil {
		t.Fatal(err)
	}
	save(t, svc, "index", "トップ 2\n", "言い回しを直した", u)
	save(t, svc, "index", "トップ 3\n", "", u)
	s.drain()
	log := g.log("main")
	if log[0].message != "更新: index" || log[1].message != "更新: index\n\n言い回しを直した" || log[1].author != "書いた人" || log[1].email != "noreply@wiki.example.com" {
		t.Errorf("log = %+v", log[:2])
	}

	// 関係ないファイルと、GitHub の側での変更は残す。間に push されてもやり直す
	g.mu.Lock()
	other := func(p, body string) {
		f := map[string]string{}
		for k, v := range g.trees[g.commits[g.refs["main"]].tree] {
			f[k] = v
		}
		f[p] = g.put([]byte(body))
		g.commit("main", f, "手作業")
	}
	other("LICENSE", "x")
	other("content/技/炎.md", "GitHub で直した\n")
	g.onPatch = func() { other("NOTE", "割り込み") }
	g.mu.Unlock()
	save(t, svc, "index", "トップ 4\n", "", u)
	s.drain()
	files = g.files("main")
	if files["content/index.md"] != "トップ 4\n" || files["LICENSE"] != "x" || files["NOTE"] != "割り込み" || files["content/技/炎.md"] != "GitHub で直した\n" || problem(t, svc) != "" {
		t.Errorf("after interleaving: %v %q", files, problem(t, svc))
	}

	// 移動・下書きに戻す・削除
	if err := svc.Move(ctx, "技/炎", "技/火", u, ""); err != nil {
		t.Fatal(err)
	}
	svc.Wait()
	s.drain()
	files = g.files("main")
	if files["content/技/火.md"] != "熱い\n" || !strings.Contains(files["content/技/炎.md"], "redirect") {
		t.Errorf("after move: %v", files)
	}
	save(t, svc, "技/火", "---\ndraft: true\ntitle: 題\n---\n書き直し中\n", "まだ秘密", u)
	if err := svc.Delete(ctx, "技/炎", u); err != nil {
		t.Fatal(err)
	}
	svc.Wait()
	s.drain()
	files = g.files("main")
	if _, ok := files["content/技/火.md"]; ok || len(files) != 6 {
		t.Errorf("after hiding and deleting: %v", files)
	}
	for _, c := range g.log("main") {
		if strings.Contains(c.message, "秘密") || strings.Contains(c.message, "内緒") {
			t.Errorf("draft leaked in a message: %q", c.message)
		}
	}
	// GitHub の側で先に消されていても、消すときに失敗しない
	g.mu.Lock()
	f := map[string]string{}
	for k, v := range g.trees[g.commits[g.refs["main"]].tree] {
		if k != "content/index.md" {
			f[k] = v
		}
	}
	g.commit("main", f, "消した")
	g.mu.Unlock()
	if err := svc.Delete(ctx, "index", u); err != nil {
		t.Fatal(err)
	}
	svc.Wait()
	s.drain()
	if p := problem(t, svc); p != "" {
		t.Error(p)
	}
}

func TestRestoreFromRepository(t *testing.T) {
	g, s, svc := setup(t, Options{})
	pages := map[string]string{"index": "a\n", "Klados:Sidebar": "- x\n", "100%/a:b": "b\n", ".隠し/*": "c\n", "旧": "---\nslug: 旧\n---\nd\n"}
	for slug, src := range pages {
		save(t, svc, slug, src, "", nil)
	}
	if err := svc.Move(ctx, "旧", "新", nil, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SaveMedia(ctx, "a%b.png", bytes.NewReader([]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")), nil); err != nil {
		t.Fatal(err)
	}
	enable(t, svc, wiki.GitHubConfig{Media: true, Branch: "backup/wiki"})
	s.drain()
	if p := problem(t, svc); p != "" {
		t.Fatal(p)
	}
	dir := t.TempDir()
	for p, body := range g.files("backup/wiki") {
		for _, seg := range strings.Split(p, "/") {
			if strings.HasPrefix(seg, ".") || strings.ContainsAny(seg, `:*"`) {
				t.Errorf("bad file name %q", p)
			}
		}
		f := filepath.Join(dir, filepath.FromSlash(p))
		os.MkdirAll(filepath.Dir(f), 0o755)
		if err := os.WriteFile(f, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	back := open(t)
	rep, err := back.Load(ctx, dir)
	if err != nil || len(rep.Skipped) != 0 {
		t.Fatalf("load: %+v %v", rep, err)
	}
	want, _ := svc.PublicSources(ctx)
	got, _ := back.PublicSources(ctx)
	if fmt.Sprint(want) != fmt.Sprint(got) || len(got) != 6 {
		t.Errorf("restored\ngot  %v\nwant %v", got, want)
	}
	if items, _ := back.MediaList(ctx, 10); len(items) != 1 {
		t.Errorf("media = %v", items)
	}
}

func TestSyncProblems(t *testing.T) {
	g, s, svc := setup(t, Options{Private: true})
	save(t, svc, "a", "内緒\n", "", nil)
	enable(t, svc, wiki.GitHubConfig{Dir: "docs/wiki"})
	s.drain()
	if p := problem(t, svc); !strings.Contains(p, "公開リポジトリには送りません") || len(g.refs) != 0 {
		t.Errorf("private site to a public repository: %q %v", p, g.refs)
	}
	// 失敗したあとは、しばらく自動で試さない
	n := g.calls
	s.all(ctx)
	if g.calls != n {
		t.Error("retried immediately")
	}
	g.private = true
	g.limit = true
	s.hold = time.Time{}
	s.all(ctx)
	if p := problem(t, svc); !strings.Contains(p, "利用制限") {
		t.Errorf("rate limit: %q", p)
	}
	g.limit = false
	s.hold = time.Time{}
	s.all(ctx)
	if files := g.files("main"); files["docs/wiki/content/a.md"] != "内緒\n" || problem(t, svc) != "" {
		t.Errorf("files = %v %q", files, problem(t, svc))
	}
	// 送り先を変えると、初めから送り直す。トークンは空なら残る
	if err := svc.SaveGitHub(ctx, wiki.GitHubConfig{Repo: "https://github.com/me/wiki.git", Branch: "other", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	s.all(ctx)
	if files := g.files("other"); files["content/a.md"] != "内緒\n" {
		t.Errorf("other = %v", files)
	}
	for _, c := range []wiki.GitHubConfig{{Repo: "x"}, {Repo: "a/b", Branch: "../x"}, {Repo: "a/b", Dir: "../x"}, {Repo: "a/b", Dir: ".git"}, {Enabled: true}} {
		if err := svc.SaveGitHub(ctx, c); err == nil {
			t.Errorf("%+v accepted", c)
		}
	}
}

func TestStartAndClose(t *testing.T) {
	g, s, svc := setup(t, Options{})
	enable(t, svc, wiki.GitHubConfig{})
	go s.run()
	save(t, svc, "a", "1\n", "", nil)
	c, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	s.Close(c)
	if files := g.files("main"); files["content/a.md"] != "1\n" {
		t.Errorf("the last change was lost: %v", files)
	}
}
