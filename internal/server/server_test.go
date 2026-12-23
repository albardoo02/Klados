package server

import (
	"bytes"
	"context"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/albardoo02/klados/internal/db"
	"github.com/albardoo02/klados/internal/wiki"
)

type client struct {
	t    *testing.T
	base string
	c    *http.Client
}

func newTestServer(t *testing.T) (*client, *client, *wiki.Service) {
	t.Helper()
	dir := t.TempDir()
	d, err := db.Open(filepath.Join(dir, "klados.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	svc := wiki.New(d, filepath.Join(dir, "media"))
	if _, err := svc.CreateUser(context.Background(), "admin", "correct horse battery", wiki.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	srv, err := New(svc, Options{SiteTitle: "テスト"})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	mk := func() *client {
		jar, _ := cookiejar.New(nil)
		return &client{t: t, base: ts.URL, c: &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	}
	return mk(), mk(), svc
}

func (c *client) do(method, path string, form url.Values, header map[string]string) (*http.Response, string) {
	c.t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequest(method, c.base+path, body)
	if err != nil {
		c.t.Fatal(err)
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	res, err := c.c.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res, string(b)
}

func (c *client) get(path string) (*http.Response, string) { return c.do("GET", path, nil, nil) }
func (c *client) post(path string, form url.Values) (*http.Response, string) {
	return c.do("POST", path, form, nil)
}

func (c *client) login() {
	c.t.Helper()
	res, _ := c.post("/login", url.Values{"name": {"admin"}, "password": {"correct horse battery"}, "next": {"/wiki/index"}})
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/wiki/index" {
		c.t.Fatalf("login: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
}

func expect(t *testing.T, res *http.Response, code int) {
	t.Helper()
	if res.StatusCode != code {
		t.Fatalf("%s %s: status %d, want %d", res.Request.Method, res.Request.URL.Path, res.StatusCode, code)
	}
}

func TestEditFlowAndPermissions(t *testing.T) {
	admin, anon, _ := newTestServer(t)

	res, _ := anon.get("/edit/index")
	expect(t, res, http.StatusSeeOther)
	if !strings.HasPrefix(res.Header.Get("Location"), "/login?next=") {
		t.Errorf("location = %s", res.Header.Get("Location"))
	}
	res, _ = anon.post("/edit/index", url.Values{"source": {"荒らし"}})
	expect(t, res, http.StatusSeeOther)

	admin.login()
	res, body := admin.get("/edit/" + url.PathEscape("新しい ページ"))
	expect(t, res, http.StatusMovedPermanently) // 空白は _ にそろえる
	res, body = admin.get("/edit/" + url.PathEscape("新しい_ページ"))
	expect(t, res, http.StatusOK)
	if !strings.Contains(body, `title: &#34;新しい ページ&#34;`) {
		t.Errorf("new page template missing:\n%s", body)
	}

	res, _ = admin.post("/edit/index", url.Values{"source": {"---\ntitle: トップ\n---\n[[ルール]]\n"}, "base_revision": {"0"}})
	expect(t, res, http.StatusSeeOther)
	res, body = anon.get("/wiki/index")
	expect(t, res, http.StatusOK)
	if !strings.Contains(body, "<h1>トップ</h1>") || !strings.Contains(body, "wikilink-new") || strings.Contains(body, ">編集<") {
		t.Errorf("view:\n%s", body)
	}

	// 記法に問題があると保存はするが編集画面に戻る
	res, body = admin.post("/edit/index", url.Values{"source": {"::mystery\n"}, "base_revision": {"1"}})
	expect(t, res, http.StatusOK)
	if !strings.Contains(body, "1 行目: 知らないブロックです: mystery") {
		t.Errorf("issues not shown:\n%s", body)
	}
	// 古い版を元にした保存は衝突になる
	res, _ = admin.post("/edit/index", url.Values{"source": {"x"}, "base_revision": {"1"}})
	expect(t, res, http.StatusConflict)

	// 他のサイトからの POST は拒否する
	res, _ = admin.do("POST", "/edit/index", url.Values{"source": {"x"}}, map[string]string{"Origin": "https://evil.example", "Sec-Fetch-Site": "cross-site"})
	expect(t, res, http.StatusForbidden)

	res, _ = anon.post("/delete/index", url.Values{"confirm": {"index"}})
	expect(t, res, http.StatusForbidden)
	res, _ = admin.post("/delete/index", url.Values{"confirm": {"index"}})
	expect(t, res, http.StatusSeeOther)
	res, _ = anon.get("/wiki/index")
	expect(t, res, http.StatusNotFound)
}

func TestDraftsMoveHistoryAndSearch(t *testing.T) {
	admin, anon, svc := newTestServer(t)
	ctx := context.Background()
	if _, err := svc.Save(ctx, wiki.SaveInput{Slug: "秘密", Source: "---\ndraft: true\n---\n内緒の計画\n", UserName: "t"}); err != nil {
		t.Fatal(err)
	}
	res, _ := anon.get("/wiki/" + url.PathEscape("秘密"))
	expect(t, res, http.StatusNotFound)
	res, _ = anon.get("/history/" + url.PathEscape("秘密"))
	expect(t, res, http.StatusNotFound)
	res, _ = anon.get("/revision/1")
	expect(t, res, http.StatusNotFound)
	if _, body := anon.get("/special/search?q=" + url.QueryEscape("内緒の計画")); strings.Contains(body, "秘密") {
		t.Errorf("drafts must not be searchable anonymously:\n%s", body)
	}
	admin.login()
	res, _ = admin.get("/wiki/" + url.PathEscape("秘密"))
	expect(t, res, http.StatusOK)

	if _, err := svc.Save(ctx, wiki.SaveInput{Slug: "旧名", Source: "一行目\n", UserName: "t"}); err != nil {
		t.Fatal(err)
	}
	res, _ = admin.post("/move/"+url.PathEscape("旧名"), url.Values{"to": {"新名"}})
	expect(t, res, http.StatusSeeOther)
	res, _ = anon.get("/wiki/" + url.PathEscape("旧名"))
	expect(t, res, http.StatusFound)
	if loc := res.Header.Get("Location"); !strings.HasPrefix(loc, wiki.URL("新名")+"?from=") {
		t.Errorf("redirect = %s", loc)
	}
	res, body := anon.get("/history/" + url.PathEscape("新名"))
	expect(t, res, http.StatusOK)
	if !strings.Contains(body, "/diff/") {
		t.Errorf("history:\n%s", body)
	}
	res, body = anon.get("/diff/2")
	expect(t, res, http.StatusOK)
	if !strings.Contains(body, `class="op-ins"`) {
		t.Errorf("diff:\n%s", body)
	}
	res, _ = anon.get("/special/search?go=1&q=" + url.QueryEscape("新名"))
	expect(t, res, http.StatusFound)
	for _, p := range []string{"/special/recent", "/special/all", "/special/categories", "/special/wanted", "/wiki/Category:x"} {
		res, _ = anon.get(p)
		expect(t, res, http.StatusOK)
	}
}

var png1x1 = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00\x1f\x15\xc4\x89\x00\x00\x00\rIDATx\x9cc\xf8\x0f\x00\x00\x01\x01\x00\x05\x18\xd8N\x00\x00\x00\x00IEND\xaeB`\x82")

func TestMediaUploadAndServe(t *testing.T) {
	admin, anon, _ := newTestServer(t)
	admin.login()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", "部屋.png")
	fw.Write(png1x1)
	mw.Close()
	req, _ := http.NewRequest("POST", admin.base+"/special/media", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	res, err := admin.c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	expect(t, res, http.StatusSeeOther)

	res, body := anon.get("/media/" + url.PathEscape("部屋.png"))
	expect(t, res, http.StatusOK)
	if res.Header.Get("Content-Type") != "image/png" || !strings.Contains(res.Header.Get("Content-Security-Policy"), "sandbox") || body != string(png1x1) {
		t.Errorf("media headers = %v", res.Header)
	}
	res, _ = anon.get("/special/media")
	expect(t, res, http.StatusSeeOther)
}

func TestPreviewAndLoginLimit(t *testing.T) {
	admin, anon, _ := newTestServer(t)
	res, _ := anon.post("/preview", url.Values{"source": {"x"}})
	expect(t, res, http.StatusSeeOther)
	admin.login()
	res, body := admin.post("/preview", url.Values{"source": {"# 見出し\n<script>alert(1)</script>\n::nope\n"}})
	expect(t, res, http.StatusOK)
	if !strings.Contains(body, `<h1 id="見出し">`) || strings.Contains(body, "<script") || !strings.Contains(body, "知らないブロックです") {
		t.Errorf("preview:\n%s", body)
	}
	for i := 0; i < 10; i++ {
		anon.post("/login", url.Values{"name": {"admin"}, "password": {"wrong password!"}})
	}
	res, _ = anon.post("/login", url.Values{"name": {"admin"}, "password": {"correct horse battery"}})
	expect(t, res, http.StatusTooManyRequests)
	res, _ = anon.get("/login?next=//evil.example")
	expect(t, res, http.StatusOK)
}

func TestSafeNext(t *testing.T) {
	for in, want := range map[string]string{"/wiki/a": "/wiki/a", "//evil": "/", `/\evil`: "/", "https://evil": "/", "": "/"} {
		if got := safeNext(in); got != want {
			t.Errorf("safeNext(%q) = %q", in, got)
		}
	}
}
