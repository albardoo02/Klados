package handler

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/klados/api/internal/githubapp"
	"github.com/klados/api/internal/mdcompat"
	"github.com/klados/api/internal/middleware"
	"github.com/klados/api/internal/model"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const (
	testJWTSecret     = "test-secret-test-secret-test-secret!"
	testWebhookSecret = "webhook-secret"
	testRepoID        = int64(4242)
	testInstallID     = int64(77)
)

func TestNormalizePageSlug(t *testing.T) {
	valid := map[string]string{
		"hoge":            "hoge",
		"/Skills/hoge/":   "Skills/hoge",
		"./Skills/hoge":   "Skills/hoge",
		"Skills//hoge.md": "Skills/hoge",
		"a b/c  d":        "a-b/c-d",
		"スキル/火球":          "スキル/火球",
		"Category:Foo":    "Category:Foo",
	}
	for in, want := range valid {
		got, err := NormalizePageSlug(in)
		if err != nil || got != want {
			t.Errorf("NormalizePageSlug(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "/", "../etc/passwd", "a/../b", "a/./b", `a\b`, "a?b", "a#b", "100%", "a\x00b", strings.Repeat("x", 600)} {
		if got, err := NormalizePageSlug(in); err == nil {
			t.Errorf("NormalizePageSlug(%q) = %q; want error", in, got)
		}
	}
}

func TestSlugFromRepoPath(t *testing.T) {
	cases := map[string]string{
		"README.md":         "index",
		"index.markdown":    "index",
		"Skills/hoge.md":    "Skills/hoge",
		"Skills/README.md":  "Skills",
		"Skills/index.md":   "Skills",
		"Mobs/Boss/fuga.MD": "Mobs/Boss/fuga",
		"My Page.md":        "My-Page",
		"a:b/c%d.md":        "a-b/c-d",
		"日本語/ページ.md":        "日本語/ページ",
	}
	for in, want := range cases {
		got, ok := slugFromRepoPath(in)
		if !ok || got != want {
			t.Errorf("slugFromRepoPath(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	if _, ok := slugFromRepoPath("image.png"); ok {
		t.Error("non-markdown must not produce a slug")
	}
}

func TestBuildSyncPlan(t *testing.T) {
	blob := func(p string) githubapp.TreeEntry {
		return githubapp.TreeEntry{Path: p, Type: "blob", Mode: "100644", SHA: "sha-" + p, Size: 10}
	}
	entries := []githubapp.TreeEntry{
		blob("docs/Skills/hoge.md"),
		blob("docs/Skills/README.md"),
		blob("docs/README.md"),
		blob("docs/Skills.md"), // Skills/README.md と同じ URL になる
		blob("docs/images/a.png"),
		blob("docs/.github/x.md"), // 隠しディレクトリ
		blob("docs/../secret.md"), // トラバーサル
		blob("other/ignored.md"),  // ルート外
		{Path: "docs/link.md", Type: "blob", Mode: "120000", SHA: "l"}, // シンボリックリンク
		{Path: "docs/sub", Type: "commit", Mode: "160000", SHA: "s"},   // サブモジュール
		{Path: "docs/Skills", Type: "tree", Mode: "040000", SHA: "t"},
	}
	plan := buildSyncPlan(entries, "docs")
	if !plan.RootSeen {
		t.Fatal("root should be seen")
	}
	slugs := make([]string, 0)
	for _, p := range plan.Pages {
		slugs = append(slugs, p.Slug)
	}
	want := []string{"index", "Skills", "Skills/hoge"}
	if strings.Join(slugs, ",") != strings.Join(want, ",") {
		t.Fatalf("slugs = %v, want %v", slugs, want)
	}
	if len(plan.Assets) != 1 || plan.Assets[0].RelPath != "images/a.png" {
		t.Fatalf("assets = %+v", plan.Assets)
	}
	codes := map[string]int{}
	for _, w := range plan.Warnings {
		codes[w.Code]++
	}
	if codes["slug_conflict"] != 1 || codes["unsafe_path"] != 1 {
		t.Fatalf("warnings = %+v", plan.Warnings)
	}
	if missing := buildSyncPlan(entries, "nope"); missing.RootSeen {
		t.Fatal("missing root must be reported so that pages are not deleted")
	}
}

// fakeGitHub は GitHub API の必要部分だけを再現するテスト用サーバー
type fakeGitHub struct {
	mu        sync.Mutex
	server    *httptest.Server
	files     map[string][]byte
	private   bool
	commit    int
	renames   map[string]string
	truncated bool
	tokens    []map[string]any
	blobCalls int
	failBlobs bool

	// 書き込み系の状態
	blobs        map[string][]byte
	pendingTrees map[string]map[string][]byte
	pendingRoots map[string]string
	commits      []fakeCommit
	protected    bool
	readOnlyApp  bool
	raceOnce     func()
}

type fakeCommit struct {
	Message string
	Author  map[string]any
	Tree    map[string][]byte
}

func newFakeGitHub(t *testing.T) *fakeGitHub {
	f := &fakeGitHub{
		files: map[string][]byte{}, commit: 1, blobs: map[string][]byte{},
		pendingTrees: map[string]map[string][]byte{}, pendingRoots: map[string]string{},
	}
	mux := http.NewServeMux()
	writeJSON := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("POST /app/installations/{id}/access_tokens", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.tokens = append(f.tokens, body)
		perms, _ := body["permissions"].(map[string]any)
		denied := f.readOnlyApp && perms["contents"] == "write"
		f.mu.Unlock()
		if denied {
			http.Error(w, `{"message":"The permissions requested are not granted to this installation."}`, http.StatusUnprocessableEntity)
			return
		}
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ey") {
			http.Error(w, `{"message":"bad jwt"}`, http.StatusUnauthorized)
			return
		}
		writeJSON(w, map[string]any{"token": "inst-token", "expires_at": time.Now().Add(time.Hour)})
	})
	requireToken := func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get("Authorization") != "Bearer inst-token" {
			http.Error(w, `{"message":"bad credentials"}`, http.StatusUnauthorized)
			return false
		}
		return true
	}
	mux.HandleFunc("GET /repositories/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !requireToken(w, r) {
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		writeJSON(w, map[string]any{"id": testRepoID, "full_name": "acme/wiki", "private": f.private, "default_branch": "main"})
	})
	mux.HandleFunc("GET /repos/acme/wiki/branches/{branch}", func(w http.ResponseWriter, r *http.Request) {
		if !requireToken(w, r) {
			return
		}
		if r.PathValue("branch") != "main" {
			http.Error(w, `{"message":"Branch not found"}`, http.StatusNotFound)
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		sha := fmt.Sprintf("commit%d", f.commit)
		writeJSON(w, map[string]any{"commit": map[string]any{"sha": sha, "commit": map[string]any{"tree": map[string]any{"sha": "tree-" + sha}}}})
	})
	mux.HandleFunc("GET /repos/acme/wiki/git/trees/{sha}", func(w http.ResponseWriter, r *http.Request) {
		if !requireToken(w, r) {
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		tree := make([]map[string]any, 0)
		paths := make([]string, 0, len(f.files))
		for p := range f.files {
			paths = append(paths, p)
		}
		sort.Strings(paths)
		for _, p := range paths {
			tree = append(tree, map[string]any{"path": p, "mode": "100644", "type": "blob", "sha": gitBlobSHA(f.files[p]), "size": len(f.files[p])})
		}
		writeJSON(w, map[string]any{"tree": tree, "truncated": f.truncated})
	})
	mux.HandleFunc("GET /repos/acme/wiki/git/blobs/{sha}", func(w http.ResponseWriter, r *http.Request) {
		if !requireToken(w, r) {
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		f.blobCalls++
		if f.failBlobs {
			http.Error(w, `{"message":"boom"}`, http.StatusInternalServerError)
			return
		}
		for _, content := range f.files {
			if gitBlobSHA(content) == r.PathValue("sha") {
				writeJSON(w, map[string]any{"encoding": "base64", "content": base64.StdEncoding.EncodeToString(content)})
				return
			}
		}
		if content, ok := f.blobs[r.PathValue("sha")]; ok {
			writeJSON(w, map[string]any{"encoding": "base64", "content": base64.StdEncoding.EncodeToString(content)})
			return
		}
		http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
	})
	mux.HandleFunc("GET /repos/acme/wiki/compare/{spec}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		files := make([]map[string]any, 0)
		for newPath, oldPath := range f.renames {
			files = append(files, map[string]any{"filename": newPath, "previous_filename": oldPath, "status": "renamed"})
		}
		writeJSON(w, map[string]any{"files": files})
	})
	mux.HandleFunc("GET /repos/acme/wiki/contents/{path...}", func(w http.ResponseWriter, r *http.Request) {
		if !requireToken(w, r) {
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		content, ok := f.files[r.PathValue("path")]
		if !ok {
			http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
			return
		}
		writeJSON(w, map[string]any{"sha": gitBlobSHA(content)})
	})
	mux.HandleFunc("POST /repos/acme/wiki/git/trees", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			BaseTree string           `json:"base_tree"`
			Tree     []map[string]any `json:"tree"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		defer f.mu.Unlock()
		next := map[string][]byte{}
		for p, c := range f.files {
			next[p] = c
		}
		for _, entry := range body.Tree {
			p := entry["path"].(string)
			if content, ok := entry["content"].(string); ok {
				next[p] = []byte(content)
				continue
			}
			sha, ok := entry["sha"].(string)
			if !ok {
				delete(next, p)
				continue
			}
			found := false
			for _, c := range f.files {
				if gitBlobSHA(c) == sha {
					next[p], found = c, true
				}
			}
			if c, ok := f.blobs[sha]; ok && !found {
				next[p], found = c, true
			}
			if !found {
				http.Error(w, `{"message":"unknown blob"}`, http.StatusUnprocessableEntity)
				return
			}
		}
		id := fmt.Sprintf("newtree%d", len(f.pendingTrees))
		f.pendingTrees[id] = next
		writeJSON(w, map[string]any{"sha": id})
	})
	mux.HandleFunc("POST /repos/acme/wiki/git/commits", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Message string         `json:"message"`
			Tree    string         `json:"tree"`
			Parents []string       `json:"parents"`
			Author  map[string]any `json:"author"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		defer f.mu.Unlock()
		id := fmt.Sprintf("pending%d", len(f.commits)+len(f.pendingRoots))
		f.pendingRoots[id] = body.Parents[0] + "|" + body.Tree + "|" + body.Message
		f.commits = append(f.commits, fakeCommit{Message: body.Message, Author: body.Author})
		writeJSON(w, map[string]any{"sha": id})
	})
	mux.HandleFunc("PATCH /repos/acme/wiki/git/refs/heads/{branch}", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			SHA   string `json:"sha"`
			Force bool   `json:"force"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if race := f.takeRace(); race != nil {
			race()
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.protected {
			http.Error(w, `{"message":"Required status check is expected."}`, http.StatusUnprocessableEntity)
			return
		}
		if body.Force {
			http.Error(w, `{"message":"force is not allowed in this test"}`, http.StatusBadRequest)
			return
		}
		parts := strings.SplitN(f.pendingRoots[body.SHA], "|", 3)
		if parts[0] != fmt.Sprintf("commit%d", f.commit) {
			http.Error(w, `{"message":"Update is not a fast forward"}`, http.StatusUnprocessableEntity)
			return
		}
		for _, c := range f.files {
			f.blobs[gitBlobSHA(c)] = c
		}
		f.files = f.pendingTrees[parts[1]]
		f.commit++
		f.commits[len(f.commits)-1].Tree = f.files
		writeJSON(w, map[string]any{"ref": "ok"})
	})
	f.server = httptest.NewServer(mux)
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeGitHub) takeRace() func() {
	f.mu.Lock()
	defer f.mu.Unlock()
	race := f.raceOnce
	f.raceOnce = nil
	return race
}

func (f *fakeGitHub) set(files map[string]string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.files {
		f.blobs[gitBlobSHA(c)] = c
	}
	f.files = map[string][]byte{}
	for p, c := range files {
		f.files[p] = []byte(c)
	}
	f.commit++
}

type memStorage struct {
	mu   sync.Mutex
	data map[string][]byte
}

func (m *memStorage) Save(_ context.Context, key string, r io.Reader, _ int64, _ string) error {
	b, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data[key] = b
	return nil
}

func (m *memStorage) Get(_ context.Context, key string) (io.ReadCloser, int64, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.data[key]
	if !ok {
		return nil, 0, "", fmt.Errorf("not found")
	}
	return io.NopCloser(bytes.NewReader(b)), int64(len(b)), "", nil
}

func (m *memStorage) Delete(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.data, key)
	return nil
}

func (m *memStorage) Type() string { return "memory" }

type syncEnv struct {
	t      *testing.T
	db     *gorm.DB
	gh     *fakeGitHub
	h      *GitHubHandler
	store  *memStorage
	engine *gin.Engine
	owner  model.User
	other  model.User
	site   model.Site
	conn   model.GitHubConnection
}

func testDB(t *testing.T) *gorm.DB {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if err := db.AutoMigrate(
		&model.User{}, &model.Site{}, &model.Page{}, &model.PageVersion{}, &model.PageCategory{},
		&model.SiteMember{}, &model.Comment{}, &model.GitHubConnection{}, &model.GitHubAsset{}, &model.APIKey{},
	); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return db
}

func newSyncEnv(t *testing.T, private bool) *syncEnv {
	gin.SetMode(gin.TestMode)
	db := testDB(t)
	gh := newFakeGitHub(t)
	gh.private = private

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	app, err := githubapp.New(githubapp.Config{
		AppID: "1", AppSlug: "klados", ClientID: "cid", ClientSecret: "csecret",
		PrivateKeyPEM: string(keyPEM), WebhookSecret: testWebhookSecret, APIBaseURL: gh.server.URL, WebBaseURL: gh.server.URL,
	})
	if err != nil {
		t.Fatal(err)
	}
	store := &memStorage{data: map[string][]byte{}}
	h := &GitHubHandler{DB: db, App: app, Storage: store, JWTSecret: testJWTSecret}

	uniq := uuid.New().String()[:8]
	owner := model.User{Email: "owner" + uniq + "@example.com", Username: "owner" + uniq}
	other := model.User{Email: "other" + uniq + "@example.com", Username: "other" + uniq}
	if err := db.Create(&owner).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&other).Error; err != nil {
		t.Fatal(err)
	}
	site := model.Site{UserID: owner.ID, Slug: "site-" + uniq, Title: "Site", IsPublic: true}
	if err := db.Create(&site).Error; err != nil {
		t.Fatal(err)
	}
	conn := model.GitHubConnection{
		SiteID: site.ID, CreatedByID: owner.ID, InstallationID: testInstallID, RepoID: testRepoID,
		RepoFullName: "acme/wiki", RepoPrivate: private, Branch: "main",
		PrivateVisibility: model.GitHubPrivateMembers, Status: model.GitHubStatusIdle,
	}
	// 他のテストの連携が webhook の対象にならないよう、同じリポジトリの連携を掃除する
	db.Where("repo_id = ?", testRepoID).Delete(&model.GitHubConnection{})
	if err := db.Create(&conn).Error; err != nil {
		t.Fatal(err)
	}

	pageH := &PageHandler{DB: db, GitHub: h}
	commentH := &CommentHandler{DB: db}
	r := gin.New()
	api := r.Group("/v1")
	api.POST("/webhooks/github", h.Webhook)
	public := api.Group("/public")
	public.Use(middleware.OptionalAuth(testJWTSecret, db))
	public.GET("/sites/:slug/pages", pageH.ListPublicBySlug)
	public.GET("/sites/:slug/pages/*pageSlug", pageH.GetPublicPage)
	public.GET("/assets/:slug/*path", h.ServeAsset)
	api.GET("/pages/:id/versions", middleware.OptionalAuth(testJWTSecret, db), pageH.GetVersions)
	api.GET("/pages/:id/comments", middleware.OptionalAuth(testJWTSecret, db), commentH.List)
	protected := api.Group("")
	protected.Use(middleware.Auth(testJWTSecret, db))
	protected.GET("/sites/:id/pages", pageH.List)
	protected.POST("/sites/:id/pages", pageH.Create)
	protected.GET("/sites/:id/search", pageH.Search)
	protected.GET("/sites/:id/trash", pageH.ListTrash)
	protected.POST("/sites/:id/folders/move", pageH.MoveFolder)
	protected.GET("/pages/:id", pageH.Get)
	protected.PATCH("/pages/:id", pageH.Update)
	protected.DELETE("/pages/:id", pageH.Delete)
	protected.POST("/pages/:id/restore", pageH.Restore)
	protected.POST("/pages/:id/revert/:ver", pageH.Revert)
	protected.GET("/sites/:id/github", h.GetConnection)
	protected.POST("/sites/:id/github", h.Connect)
	protected.DELETE("/sites/:id/github", h.Disconnect)
	protected.POST("/sites/:id/github/authorize", h.Authorize)
	protected.POST("/github/oauth/exchange", h.Exchange)

	t.Cleanup(func() {
		h.WaitIdle()
		db.Where("site_id = ?", site.ID).Delete(&model.GitHubConnection{})
	})
	return &syncEnv{t: t, db: db, gh: gh, h: h, store: store, engine: r, owner: owner, other: other, site: site, conn: conn}
}

func (e *syncEnv) token(u model.User) string {
	s, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"sub": u.ID.String(), "exp": time.Now().Add(time.Hour).Unix(),
	}).SignedString([]byte(testJWTSecret))
	if err != nil {
		e.t.Fatal(err)
	}
	return s
}

func (e *syncEnv) do(method, path, token string, body any) *httptest.ResponseRecorder {
	var reader io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		reader = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, path, reader)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	e.engine.ServeHTTP(w, req)
	return w
}

func (e *syncEnv) sync() {
	e.t.Helper()
	if err := e.h.RunSync(context.Background(), e.conn.ID); err != nil {
		e.t.Fatalf("sync: %v", err)
	}
}

func (e *syncEnv) page(slug string) *model.Page {
	var p model.Page
	if err := e.db.Where("site_id = ? AND slug = ?", e.site.ID, slug).First(&p).Error; err != nil {
		return nil
	}
	return &p
}

func signPayload(body []byte) string {
	mac := hmac.New(sha256.New, []byte(testWebhookSecret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func (e *syncEnv) webhook(event string, payload any, signature string) *httptest.ResponseRecorder {
	body, _ := json.Marshal(payload)
	req := httptest.NewRequest(http.MethodPost, "/v1/webhooks/github", bytes.NewReader(body))
	req.Header.Set("X-GitHub-Event", event)
	if signature == "" {
		signature = signPayload(body)
	}
	req.Header.Set("X-Hub-Signature-256", signature)
	w := httptest.NewRecorder()
	e.engine.ServeHTTP(w, req)
	e.h.WaitIdle()
	return w
}

func TestSyncFolderHierarchyAndLifecycle(t *testing.T) {
	e := newSyncEnv(t, false)
	e.gh.set(map[string]string{
		"README.md":        "# Home\n\nwelcome",
		"Skills/README.md": "---\ntitle: スキル一覧\ncategories: [Guide, 入門]\n---\n\n# ignored heading\n",
		"Skills/hoge.md":   "# Hoge\n\nbody\n",
		"Mobs/fuga.md":     "---\ndraft: true\n---\n# Fuga\n",
		".github/x.md":     "# hidden\n",
	})
	e.sync()

	for slug, status := range map[string]model.PageStatus{
		"index":       model.PageStatusPublished,
		"Skills":      model.PageStatusPublished,
		"Skills/hoge": model.PageStatusPublished,
		"Mobs/fuga":   model.PageStatusDraft,
	} {
		p := e.page(slug)
		if p == nil {
			t.Fatalf("page %s missing", slug)
		}
		if p.Status != status || p.Source != model.PageSourceGitHub {
			t.Errorf("page %s: status=%s source=%s", slug, p.Status, p.Source)
		}
	}
	if e.page(".github/x") != nil {
		t.Error("hidden files must not sync")
	}
	skills := e.page("Skills")
	if skills.Title != "スキル一覧" || strings.Contains(skills.Content, "categories:") {
		t.Errorf("frontmatter not applied: %q / %q", skills.Title, skills.Content)
	}
	var cats int64
	e.db.Model(&model.PageCategory{}).Where("page_id = ?", skills.ID).Count(&cats)
	if cats != 2 {
		t.Errorf("categories = %d", cats)
	}

	// フォルダ階層の URL で公開 API から取得できる
	w := e.do("GET", "/v1/public/sites/"+e.site.Slug+"/pages/Skills/hoge", "", nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"source_url"`) {
		t.Fatalf("public nested page: %d %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "/acme/wiki/blob/main/Skills/hoge.md") {
		t.Errorf("source_url: %s", w.Body.String())
	}

	// 下書きは公開されない
	if w := e.do("GET", "/v1/public/sites/"+e.site.Slug+"/pages/Mobs/fuga", "", nil); w.Code != 404 {
		t.Errorf("draft reachable: %d", w.Code)
	}

	// 変更のないコミットでは blob を再取得しない
	calls := e.gh.blobCalls
	e.gh.set(mapFromFiles(e.gh))
	e.sync()
	if e.gh.blobCalls != calls {
		t.Errorf("unchanged files refetched: %d -> %d", calls, e.gh.blobCalls)
	}

	// 更新: 履歴が残り ID は変わらない
	hoge := e.page("Skills/hoge")
	files := mapFromFiles(e.gh)
	files["Skills/hoge.md"] = "# Hoge v2\n\nnew body\n"
	e.gh.set(files)
	e.sync()
	updated := e.page("Skills/hoge")
	if updated.ID != hoge.ID || !strings.Contains(updated.Content, "new body") || updated.Title != "Hoge v2" {
		t.Errorf("update failed: %+v", updated)
	}
	var versions []model.PageVersion
	e.db.Where("page_id = ?", hoge.ID).Find(&versions)
	if len(versions) != 1 || !strings.Contains(versions[0].Content, "body") {
		t.Errorf("versions = %+v", versions)
	}

	// 内容はそのままのリネーム（フォルダ移動）: ID とコメントを維持
	e.db.Create(&model.Comment{PageID: hoge.ID, AuthorName: "x", Content: "keep me"})
	files = mapFromFiles(e.gh)
	files["Magic/hoge.md"] = files["Skills/hoge.md"]
	delete(files, "Skills/hoge.md")
	e.gh.set(files)
	e.sync()
	moved := e.page("Magic/hoge")
	if moved == nil || moved.ID != hoge.ID || moved.SourcePath != "Magic/hoge.md" {
		t.Fatalf("rename lost identity: %+v", moved)
	}
	if e.page("Skills/hoge") != nil {
		t.Error("old slug should be gone")
	}

	// 内容も変わるリネームは compare API の情報で追跡する
	files = mapFromFiles(e.gh)
	files["Magic/renamed.md"] = "# Renamed\n\nchanged too\n"
	delete(files, "Magic/hoge.md")
	e.gh.renames = map[string]string{"Magic/renamed.md": "Magic/hoge.md"}
	e.gh.set(files)
	e.sync()
	renamed := e.page("Magic/renamed")
	if renamed == nil || renamed.ID != hoge.ID {
		t.Fatalf("rename+edit lost identity: %+v", renamed)
	}
	e.gh.renames = nil

	// 削除: ゴミ箱へ。再追加で同じページが復活する
	files = mapFromFiles(e.gh)
	saved := files["Magic/renamed.md"]
	delete(files, "Magic/renamed.md")
	e.gh.set(files)
	e.sync()
	trashed := e.page("Magic/renamed")
	if trashed == nil || trashed.DeletedAt == nil || trashed.Status != model.PageStatusTrashed {
		t.Fatalf("delete failed: %+v", trashed)
	}
	if w := e.do("GET", "/v1/public/sites/"+e.site.Slug+"/pages/Magic/renamed", "", nil); w.Code != 404 {
		t.Errorf("trashed page reachable: %d", w.Code)
	}
	files["Magic/renamed.md"] = saved
	e.gh.set(files)
	e.sync()
	restored := e.page("Magic/renamed")
	if restored == nil || restored.DeletedAt != nil || restored.ID != hoge.ID || restored.Status != model.PageStatusPublished {
		t.Fatalf("restore failed: %+v", restored)
	}

	var comments int64
	e.db.Model(&model.Comment{}).Where("page_id = ?", hoge.ID).Count(&comments)
	if comments != 1 {
		t.Errorf("comments lost: %d", comments)
	}
}

func mapFromFiles(f *fakeGitHub) map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]string{}
	for p, c := range f.files {
		out[p] = string(c)
	}
	return out
}

func TestSyncFailureNeverDeletesPages(t *testing.T) {
	e := newSyncEnv(t, false)
	e.gh.set(map[string]string{"a.md": "# A\n", "b.md": "# B\n"})
	e.sync()
	before, _ := e.lastSHA()

	// ツリーが不完全な場合は何も消さない
	e.gh.truncated = true
	e.gh.set(map[string]string{"a.md": "# A\n"})
	if err := e.h.RunSync(context.Background(), e.conn.ID); err == nil {
		t.Fatal("truncated tree must fail")
	}
	if p := e.page("b"); p == nil || p.DeletedAt != nil {
		t.Fatalf("page deleted on truncated tree: %+v", p)
	}
	var conn model.GitHubConnection
	e.db.First(&conn, "id = ?", e.conn.ID)
	if conn.Status != model.GitHubStatusError || conn.LastError == "" || conn.LastSyncedSHA != before {
		t.Fatalf("status not recorded: %+v", conn)
	}
	e.gh.truncated = false

	// blob の取得に失敗したら SHA を進めず、次回やり直す
	e.gh.failBlobs = true
	e.gh.set(map[string]string{"a.md": "# A changed\n", "b.md": "# B\n"})
	if err := e.h.RunSync(context.Background(), e.conn.ID); err == nil {
		t.Fatal("blob failure must fail")
	}
	e.gh.failBlobs = false
	e.sync()
	if p := e.page("a"); p == nil || !strings.Contains(p.Content, "changed") {
		t.Fatalf("retry failed: %+v", p)
	}

	// コンテンツルートが存在しなければ削除しない
	e.db.Model(&model.GitHubConnection{}).Where("id = ?", e.conn.ID).Updates(map[string]interface{}{"content_root": "nope", "last_synced_sha": ""})
	if err := e.h.RunSync(context.Background(), e.conn.ID); err == nil {
		t.Fatal("missing root must fail")
	}
	if p := e.page("a"); p == nil || p.DeletedAt != nil {
		t.Fatalf("page deleted on missing root: %+v", p)
	}
}

func (e *syncEnv) lastSHA() (string, error) {
	var conn model.GitHubConnection
	err := e.db.First(&conn, "id = ?", e.conn.ID).Error
	return conn.LastSyncedSHA, err
}

func TestWebhookSignatureAndEvents(t *testing.T) {
	e := newSyncEnv(t, false)
	e.gh.set(map[string]string{"a.md": "# A\n"})

	push := map[string]any{"ref": "refs/heads/main", "repository": map[string]any{"id": testRepoID, "full_name": "acme/wiki"}}
	if w := e.webhook("push", push, "sha256=deadbeef"); w.Code != 401 {
		t.Fatalf("bad signature accepted: %d", w.Code)
	}
	if w := e.webhook("push", push, "not-a-signature"); w.Code != 401 {
		t.Fatalf("malformed signature accepted: %d", w.Code)
	}
	if e.page("a") != nil {
		t.Fatal("unsigned push must not sync")
	}

	if w := e.webhook("push", push, ""); w.Code != 202 {
		t.Fatalf("signed push: %d %s", w.Code, w.Body.String())
	}
	if p := e.page("a"); p == nil {
		t.Fatal("push did not sync")
	}

	// 別ブランチの push は無視する
	e.gh.set(map[string]string{"a.md": "# A\n", "b.md": "# B\n"})
	other := map[string]any{"ref": "refs/heads/feature", "repository": map[string]any{"id": testRepoID}}
	e.webhook("push", other, "")
	if e.page("b") != nil {
		t.Fatal("other branch must be ignored")
	}

	// 無関係なリポジトリは無視する
	foreign := map[string]any{"ref": "refs/heads/main", "repository": map[string]any{"id": 999}}
	e.webhook("push", foreign, "")
	if e.page("b") != nil {
		t.Fatal("foreign repo must be ignored")
	}

	// ping など未知のイベントは 202
	if w := e.webhook("ping", map[string]any{"zen": "x"}, ""); w.Code != 202 {
		t.Fatalf("ping: %d", w.Code)
	}
}

func TestPrivateRepositoryVisibility(t *testing.T) {
	e := newSyncEnv(t, true)
	e.gh.set(map[string]string{
		"secret.md":       "# Secret\n\nclassified\n",
		"folder/inner.md": "# Inner\n![x](../images/a.png)\n",
		"images/a.png":    "\x89PNG\r\n\x1a\n0000000000",
	})
	e.sync()

	secret := e.page("secret")
	if secret == nil || secret.Status != model.PageStatusPrivate {
		t.Fatalf("private repo page status: %+v", secret)
	}
	base := "/v1/public/sites/" + e.site.Slug

	// 未ログイン・無関係なユーザーからはあらゆる経路で見えない
	guestChecks := []struct {
		name, path, token string
	}{
		{"public page", base + "/pages/secret", ""},
		{"public page other user", base + "/pages/secret", e.token(e.other)},
		{"versions", "/v1/pages/" + secret.ID.String() + "/versions", ""},
		{"comments", "/v1/pages/" + secret.ID.String() + "/comments", ""},
		{"get by id", "/v1/pages/" + secret.ID.String(), e.token(e.other)},
	}
	for _, c := range guestChecks {
		if w := e.do("GET", c.path, c.token, nil); w.Code != 404 {
			t.Errorf("%s: expected 404, got %d: %s", c.name, w.Code, w.Body.String())
		}
	}
	for name, w := range map[string]*httptest.ResponseRecorder{
		"public list":      e.do("GET", base+"/pages", "", nil),
		"list other user":  e.do("GET", "/v1/sites/"+e.site.ID.String()+"/pages", e.token(e.other), nil),
		"search otheruser": e.do("GET", "/v1/sites/"+e.site.ID.String()+"/search?q=classified", e.token(e.other), nil),
	} {
		if strings.Contains(w.Body.String(), "classified") || strings.Contains(w.Body.String(), "Secret") {
			t.Errorf("%s leaks private content: %s", name, w.Body.String())
		}
	}
	if w := e.do("GET", "/v1/sites/"+e.site.ID.String()+"/trash", e.token(e.other), nil); w.Code != 403 {
		t.Errorf("trash for non-member: %d", w.Code)
	}
	// 非公開リポジトリの名前を外部に見せない
	if w := e.do("GET", base+"/pages", "", nil); strings.Contains(w.Body.String(), "acme/wiki") {
		t.Errorf("repo name leaked: %s", w.Body.String())
	}

	// 画像: トークンなしでは取得できない
	assetURL := "/v1/public/assets/" + e.site.Slug + "/images/a.png"
	if w := e.do("GET", assetURL, "", nil); w.Code != 404 {
		t.Errorf("private asset without token: %d", w.Code)
	}
	if w := e.do("GET", assetURL+"?t=abc.def", "", nil); w.Code != 404 {
		t.Errorf("private asset with forged token: %d", w.Code)
	}
	for _, evil := range []string{"/v1/public/assets/" + e.site.Slug + "/../../etc/passwd", "/v1/public/assets/" + e.site.Slug + "/images/..%2f..%2fsecret"} {
		if w := e.do("GET", evil, "", nil); w.Code == 200 {
			t.Errorf("traversal served: %s", evil)
		}
	}

	// メンバーは読める
	w := e.do("GET", base+"/pages/secret", e.token(e.owner), nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "classified") {
		t.Fatalf("member cannot read: %d %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "acme/wiki") {
		t.Error("member should get the source link")
	}
	var resp struct {
		Data struct {
			AssetToken string `json:"asset_token"`
		} `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	if resp.Data.AssetToken == "" {
		t.Fatal("member should get an asset token")
	}
	if w := e.do("GET", assetURL+"?t="+resp.Data.AssetToken, "", nil); w.Code != 200 || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("member asset: %d %v", w.Code, w.Header())
	}
	if list := e.do("GET", base+"/pages", e.token(e.owner), nil); !strings.Contains(list.Body.String(), "classified") {
		t.Error("member list should include private pages")
	}

	// 公開化: 再配送などペイロードだけでは公開しない（API の値が Private のまま）
	publicized := map[string]any{"action": "publicized", "repository": map[string]any{"id": testRepoID, "private": false}}
	e.webhook("repository", publicized, "")
	if p := e.page("secret"); p.Status != model.PageStatusPrivate {
		t.Fatalf("replayed publicized event must not publish: %s", p.Status)
	}

	// API の値も Public になれば公開される
	e.gh.mu.Lock()
	e.gh.private = false
	e.gh.mu.Unlock()
	e.webhook("repository", publicized, "")
	if p := e.page("secret"); p.Status != model.PageStatusPublished || p.PublishedAt == nil {
		t.Fatalf("publicized: %+v", p)
	}
	if w := e.do("GET", base+"/pages/secret", "", nil); w.Code != 200 {
		t.Errorf("public read after publicize: %d", w.Code)
	}
	if w := e.do("GET", assetURL, "", nil); w.Code != 200 {
		t.Errorf("public asset after publicize: %d", w.Code)
	}

	// Private 化: GitHub 側の操作だけで即座に非公開になる
	privatized := map[string]any{"action": "privatized", "repository": map[string]any{"id": testRepoID, "private": true}}
	e.webhook("repository", privatized, "")
	if p := e.page("secret"); p.Status != model.PageStatusPrivate {
		t.Fatalf("privatized: %s", p.Status)
	}
	if w := e.do("GET", base+"/pages/secret", "", nil); w.Code != 404 {
		t.Errorf("guest read after privatize: %d", w.Code)
	}
	if w := e.do("GET", assetURL, "", nil); w.Code != 404 {
		t.Errorf("asset after privatize: %d", w.Code)
	}

	// webhook を取りこぼしても同期時に API の値で追いつく（Public -> Private）
	e.gh.mu.Lock()
	e.gh.private = false
	e.gh.mu.Unlock()
	e.sync()
	if p := e.page("secret"); p.Status != model.PageStatusPublished {
		t.Fatalf("reconcile to public: %s", p.Status)
	}
	e.gh.mu.Lock()
	e.gh.private = true
	e.gh.mu.Unlock()
	e.sync()
	if p := e.page("secret"); p.Status != model.PageStatusPrivate {
		t.Fatalf("reconcile to private (missed webhook): %s", p.Status)
	}

	// 明示的なオプトインでは Private リポジトリでも公開できる
	e.db.Model(&model.GitHubConnection{}).Where("id = ?", e.conn.ID).Update("private_visibility", model.GitHubPrivatePublic)
	var conn model.GitHubConnection
	e.db.First(&conn, "id = ?", e.conn.ID)
	if err := e.h.applyVisibility(&conn); err != nil {
		t.Fatal(err)
	}
	if w := e.do("GET", base+"/pages/secret", "", nil); w.Code != 200 || strings.Contains(w.Body.String(), "acme/wiki") {
		t.Errorf("opt-in public: %d %s", w.Code, w.Body.String())
	}
}

func TestManagedPagesAreReadOnlyAndDisconnect(t *testing.T) {
	e := newSyncEnv(t, false)

	// 既存の手書きページは同じ URL のファイルに引き継がれ、履歴に残る
	manual := model.Page{SiteID: e.site.ID, Slug: "guide", Title: "Old", Content: "old manual text", Status: model.PageStatusPublished}
	e.db.Create(&manual)
	untouched := model.Page{SiteID: e.site.ID, Slug: "manual-only", Title: "Manual", Content: "stay", Status: model.PageStatusPublished}
	e.db.Create(&untouched)
	e.gh.set(map[string]string{"guide.md": "# Guide\n\nfrom git\n"})
	e.sync()

	guide := e.page("guide")
	if guide == nil || guide.ID != manual.ID || guide.Source != model.PageSourceGitHub {
		t.Fatalf("adoption failed: %+v", guide)
	}
	var version model.PageVersion
	if err := e.db.Where("page_id = ?", guide.ID).First(&version).Error; err != nil || version.Content != "old manual text" {
		t.Fatalf("old content not kept: %+v %v", version, err)
	}
	if p := e.page("manual-only"); p == nil || p.DeletedAt != nil || p.Source != "" {
		t.Fatalf("manual page must be untouched: %+v", p)
	}

	token := e.token(e.owner)
	if w := e.do("PATCH", "/v1/pages/"+guide.ID.String(), token, map[string]any{"content": "hacked"}); w.Code != 409 {
		t.Errorf("edit managed: %d", w.Code)
	}
	if w := e.do("DELETE", "/v1/pages/"+guide.ID.String(), token, nil); w.Code != 409 {
		t.Errorf("delete managed: %d", w.Code)
	}
	if w := e.do("PATCH", "/v1/pages/"+untouched.ID.String(), token, map[string]any{"content": "edited"}); w.Code != 200 {
		t.Errorf("edit manual: %d", w.Code)
	}

	// 連携解除でページは残り、編集可能に戻る。それ以降は同期されない
	if w := e.do("DELETE", "/v1/sites/"+e.site.ID.String()+"/github", token, nil); w.Code != 200 {
		t.Fatalf("disconnect: %d %s", w.Code, w.Body.String())
	}
	if p := e.page("guide"); p == nil || p.Source != "" || p.DeletedAt != nil {
		t.Fatalf("after disconnect: %+v", p)
	}
	if w := e.do("PATCH", "/v1/pages/"+guide.ID.String(), token, map[string]any{"content": "edited now"}); w.Code != 200 {
		t.Errorf("edit after disconnect: %d %s", w.Code, w.Body.String())
	}
}

func TestAssetsSyncAndServe(t *testing.T) {
	e := newSyncEnv(t, false)
	png := "\x89PNG\r\n\x1a\n0000000000"
	e.gh.set(map[string]string{
		"images/a.png":    png,
		"images/fake.png": "<script>alert(1)</script>",
		"images/ok.svg":   `<svg xmlns="http://www.w3.org/2000/svg"></svg>`,
		"images/bad.svg":  `<svg onload="alert(1)"></svg>`,
	})
	e.sync()

	serve := func(p string) *httptest.ResponseRecorder {
		return e.do("GET", "/v1/public/assets/"+e.site.Slug+"/"+p, "", nil)
	}
	if w := serve("images/a.png"); w.Code != 200 || w.Body.String() != png || w.Header().Get("Content-Type") != "image/png" {
		t.Errorf("png: %d %q %v", w.Code, w.Body.String(), w.Header())
	}
	if w := serve("images/fake.png"); w.Code != 404 {
		t.Errorf("non-image served as png: %d", w.Code)
	}
	if w := serve("images/bad.svg"); w.Code != 404 {
		t.Errorf("active svg served: %d", w.Code)
	}
	if w := serve("images/ok.svg"); w.Code != 200 || !strings.Contains(w.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Errorf("safe svg: %d %v", w.Code, w.Header())
	}
	var conn model.GitHubConnection
	e.db.First(&conn, "id = ?", e.conn.ID)
	if !strings.Contains(string(conn.Warnings), "asset_rejected") {
		t.Errorf("rejected assets should warn: %s", conn.Warnings)
	}

	// 差し替えと削除で実体が掃除される
	e.gh.set(map[string]string{"images/a.png": png + "changed"})
	e.sync()
	if w := serve("images/a.png"); w.Code != 200 || w.Body.String() != png+"changed" {
		t.Errorf("updated png: %d %q", w.Code, w.Body.String())
	}
	if len(e.store.data) != 1 {
		t.Errorf("stale objects: %d", len(e.store.data))
	}
	e.gh.set(map[string]string{"x.md": "# X\n"})
	e.sync()
	if w := serve("images/a.png"); w.Code != 404 || len(e.store.data) != 0 {
		t.Errorf("removed png: %d, objects %d", w.Code, len(e.store.data))
	}
}

func TestFolderMoveAndSlugValidation(t *testing.T) {
	e := newSyncEnv(t, false)
	token := e.token(e.owner)
	siteURL := "/v1/sites/" + e.site.ID.String()

	create := func(slug string) *httptest.ResponseRecorder {
		return e.do("POST", siteURL+"/pages", token, map[string]any{"slug": slug, "title": slug})
	}
	if w := create("Skills/hoge"); w.Code != 201 {
		t.Fatalf("create nested: %d %s", w.Code, w.Body.String())
	}
	create("Skills/deep/fuga")
	create("Skills")
	if w := create("skills/HOGE"); w.Code != 409 {
		t.Errorf("duplicate (case-insensitive) must conflict: %d", w.Code)
	}
	if w := create("../evil"); w.Code != 400 {
		t.Errorf("traversal slug: %d", w.Code)
	}
	create("Magic/hoge")

	p := e.page("Skills/hoge")
	if w := e.do("PATCH", "/v1/pages/"+p.ID.String(), token, map[string]any{"slug": "a/../b"}); w.Code != 400 {
		t.Errorf("update traversal: %d", w.Code)
	}
	if w := e.do("PATCH", "/v1/pages/"+p.ID.String(), token, map[string]any{"slug": "Moved/hoge"}); w.Code != 200 {
		t.Errorf("move page: %d %s", w.Code, w.Body.String())
	}
	if w := e.do("PATCH", "/v1/pages/"+p.ID.String(), token, map[string]any{"slug": "Skills/hoge"}); w.Code != 200 {
		t.Errorf("move back: %d", w.Code)
	}

	// フォルダ移動
	if w := e.do("POST", siteURL+"/folders/move", token, map[string]any{"from": "Skills", "to": "Magic"}); w.Code != 409 {
		t.Errorf("conflicting folder move: %d", w.Code)
	}
	if w := e.do("POST", siteURL+"/folders/move", token, map[string]any{"from": "Skills", "to": "Arts/Skills"}); w.Code != 200 {
		t.Fatalf("folder move: %d %s", w.Code, w.Body.String())
	}
	for _, slug := range []string{"Arts/Skills", "Arts/Skills/hoge", "Arts/Skills/deep/fuga"} {
		if e.page(slug) == nil {
			t.Errorf("%s missing after move", slug)
		}
	}
	if w := e.do("POST", siteURL+"/folders/move", token, map[string]any{"from": "nope", "to": "x"}); w.Code != 404 {
		t.Errorf("missing folder: %d", w.Code)
	}
	if w := e.do("POST", siteURL+"/folders/move", e.token(e.other), map[string]any{"from": "Arts", "to": "x"}); w.Code != 403 {
		t.Errorf("non-member folder move: %d", w.Code)
	}

	// 「comments」という名前のページがコメント API に飲み込まれない
	create("Arts/comments")
	e.db.Model(&model.Page{}).Where("site_id = ? AND slug = ?", e.site.ID, "Arts/comments").Update("status", model.PageStatusPublished)
	w := e.do("GET", "/v1/public/sites/"+e.site.Slug+"/pages/Arts/comments", "", nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"slug":"Arts/comments"`) {
		t.Errorf("comments page: %d %s", w.Code, w.Body.String())
	}
}

func TestOAuthGrantFlowGuards(t *testing.T) {
	e := newSyncEnv(t, false)
	e.db.Where("site_id = ?", e.site.ID).Delete(&model.GitHubConnection{})
	owner := e.token(e.owner)

	w := e.do("POST", "/v1/sites/"+e.site.ID.String()+"/github/authorize", owner, nil)
	if w.Code != 200 {
		t.Fatalf("authorize: %d %s", w.Code, w.Body.String())
	}
	if w := e.do("POST", "/v1/sites/"+e.site.ID.String()+"/github/authorize", e.token(e.other), nil); w.Code != 403 {
		t.Errorf("non-member authorize: %d", w.Code)
	}

	// 他人の state は使えない
	state, _ := e.h.sign("state", jwt.MapClaims{"site": e.site.ID.String(), "sub": e.owner.ID.String()}, time.Minute)
	if w := e.do("POST", "/v1/github/oauth/exchange", e.token(e.other), map[string]any{"code": "c", "state": state}); w.Code != 403 {
		t.Errorf("foreign state: %d", w.Code)
	}
	// ログイン用トークンを state として使えない
	if w := e.do("POST", "/v1/github/oauth/exchange", owner, map[string]any{"code": "c", "state": owner}); w.Code != 403 {
		t.Errorf("login token as state: %d", w.Code)
	}
	// state と grant は相互に流用できず、ログイントークンとしても受理されない
	if _, err := e.h.verify("grant", state); err == nil {
		t.Error("state accepted as grant")
	}
	if w := e.do("GET", "/v1/sites/"+e.site.ID.String()+"/github", state, nil); w.Code != 401 {
		t.Errorf("state accepted as auth token: %d", w.Code)
	}

	// grant に含まれないリポジトリは連携できない
	grant, _ := e.h.sign("grant", jwt.MapClaims{"site": e.site.ID.String(), "sub": e.owner.ID.String(), "repos": [][2]int64{{testInstallID, 1}}}, time.Minute)
	siteURL := "/v1/sites/" + e.site.ID.String() + "/github"
	if w := e.do("POST", siteURL, owner, map[string]any{"grant": grant, "repo_id": testRepoID}); w.Code != 403 {
		t.Errorf("repo outside grant: %d %s", w.Code, w.Body.String())
	}
	// 別サイト宛の grant は使えない
	foreign, _ := e.h.sign("grant", jwt.MapClaims{"site": uuid.New().String(), "sub": e.owner.ID.String(), "repos": [][2]int64{{testInstallID, testRepoID}}}, time.Minute)
	if w := e.do("POST", siteURL, owner, map[string]any{"grant": foreign, "repo_id": testRepoID}); w.Code != 403 {
		t.Errorf("foreign site grant: %d", w.Code)
	}

	// 正常系: インストールトークンは対象リポジトリと読み取り権限に絞られる
	e.gh.set(map[string]string{"a.md": "# A\n"})
	valid, _ := e.h.sign("grant", jwt.MapClaims{"site": e.site.ID.String(), "sub": e.owner.ID.String(), "repos": [][2]int64{{testInstallID, testRepoID}}}, time.Minute)
	if w := e.do("POST", siteURL, owner, map[string]any{"grant": valid, "repo_id": testRepoID, "content_root": "../x"}); w.Code != 400 {
		t.Errorf("traversal content_root: %d", w.Code)
	}
	if w := e.do("POST", siteURL, owner, map[string]any{"grant": valid, "repo_id": testRepoID}); w.Code != 201 {
		t.Fatalf("connect: %d %s", w.Code, w.Body.String())
	}
	e.h.WaitIdle()
	if e.page("a") == nil {
		t.Fatal("initial sync did not run")
	}
	e.gh.mu.Lock()
	defer e.gh.mu.Unlock()
	if len(e.gh.tokens) == 0 {
		t.Fatal("no installation token requested")
	}
	tokenReq, _ := json.Marshal(e.gh.tokens[0])
	if !strings.Contains(string(tokenReq), `"repository_ids":[4242]`) || !strings.Contains(string(tokenReq), `"contents":"read"`) {
		t.Errorf("token not scoped: %s", tokenReq)
	}
	var stored model.GitHubConnection
	e.db.Where("site_id = ?", e.site.ID).First(&stored)
	raw, _ := json.Marshal(stored)
	if strings.Contains(string(raw), "inst-token") {
		t.Error("token must not be stored")
	}
}

func TestGitHubExportDocument(t *testing.T) {
	page := &model.Page{Title: "火球: 基本", Content: "[[Category:魔法]]\n本文 ==強調== [[Mobs/fuga|フガ]]\n", Status: model.PageStatusDraft}
	page.SetFrontmatterCategories([]string{"既存"})
	doc, err := githubExportDocument(page, "Skills/fireball")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"title: '火球: 基本'", "draft: true", "- 既存", "- 魔法", "<mark>強調</mark>", "[フガ](../Mobs/fuga.md)"} {
		if !strings.Contains(doc, want) {
			t.Errorf("missing %q in:\n%s", want, doc)
		}
	}
	// 変換結果をそのまま同期しても同じページ情報に戻る
	meta, body, ok := mdcompat.ParseFrontmatter(doc)
	if !ok || meta.Title != page.Title || !meta.Draft || len(meta.Categories) != 2 || strings.Contains(body, "title:") {
		t.Errorf("round trip: %+v ok=%v body=%q", meta, ok, body)
	}
}

func TestSyncLockAndResync(t *testing.T) {
	e := newSyncEnv(t, false)
	e.gh.set(map[string]string{"a.md": "# A\n"})

	// 別の同期が実行中なら何もせず再同期を予約する
	now := time.Now()
	e.db.Model(&model.GitHubConnection{}).Where("id = ?", e.conn.ID).Updates(map[string]interface{}{
		"status": model.GitHubStatusSyncing, "sync_started_at": now,
	})
	e.sync()
	if e.page("a") != nil {
		t.Fatal("must not run while another sync holds the lock")
	}
	var conn model.GitHubConnection
	e.db.First(&conn, "id = ?", e.conn.ID)
	if !conn.ResyncRequested {
		t.Fatal("resync should be requested")
	}

	// プロセスが落ちて残ったロックは期限切れで奪える
	stale := now.Add(-githubSyncStale - time.Minute)
	e.db.Model(&model.GitHubConnection{}).Where("id = ?", e.conn.ID).Update("sync_started_at", stale)
	e.sync()
	e.db.First(&conn, "id = ?", e.conn.ID)
	if e.page("a") == nil || conn.Status != model.GitHubStatusIdle {
		t.Fatalf("stale lock not recovered: %+v", conn)
	}

	// 失敗時に再同期が予約されていても「同期中」のまま残らない
	e.gh.truncated = true
	e.gh.set(map[string]string{"a.md": "# A2\n"})
	e.db.Model(&model.GitHubConnection{}).Where("id = ?", e.conn.ID).Update("last_synced_sha", "")
	_ = e.h.RunSync(context.Background(), e.conn.ID)
	e.db.First(&conn, "id = ?", e.conn.ID)
	if conn.Status != model.GitHubStatusError {
		t.Fatalf("status = %s", conn.Status)
	}
}

func TestGitHubAssetsNotServedByRawMediaRoute(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/media/file/*key", (&MediaHandler{Storage: &memStorage{data: map[string][]byte{"github/s/a.png": []byte("x")}}}).ServeFile)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/media/file/github/s/a.png", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("raw media route must not serve synced assets: %d", w.Code)
	}
}
