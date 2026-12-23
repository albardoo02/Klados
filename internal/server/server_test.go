package server

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"html/template"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/albardoo02/klados/internal/db"
	"github.com/albardoo02/klados/internal/wiki"
)

type client struct {
	t    *testing.T
	base string
	c    *http.Client
}

func newTestServer(t *testing.T) (*client, *client, *wiki.Service) {
	return newTestServerWith(t, Options{SiteTitle: "テスト"})
}

func newTestServerWith(t *testing.T, opts Options) (*client, *client, *wiki.Service) {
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
	srv, err := New(svc, opts)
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
	if !strings.Contains(body, `<h1 class="page-title">トップ</h1>`) || !strings.Contains(body, "wikilink-new") || strings.Contains(body, ">編集<") {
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

func TestRevertAndTrash(t *testing.T) {
	admin, anon, svc := newTestServer(t)
	ctx := context.Background()
	save := func(slug, src string) *wiki.Page {
		t.Helper()
		res, err := svc.Save(ctx, wiki.SaveInput{Slug: slug, Source: src, UserName: "t"})
		if err != nil {
			t.Fatal(err)
		}
		return res.Page
	}
	save("リンク元", "[[対象]]\n")
	first := save("対象", "---\ncategories: [魔法]\n---\n最初の内容です [[対象]]\n")
	second := save("対象", "荒らされた\n")
	id := func(n int64) string { return strconv.FormatInt(n, 10) }
	target := wiki.URL("対象")

	res, _ := anon.post("/revert/"+id(first.RevisionID), url.Values{"base_revision": {id(second.RevisionID)}})
	expect(t, res, http.StatusSeeOther)
	if !strings.HasPrefix(res.Header.Get("Location"), "/login") {
		t.Errorf("anonymous revert: %s", res.Header.Get("Location"))
	}
	if _, body := anon.get("/revision/" + id(first.RevisionID)); strings.Contains(body, "この版に戻す") {
		t.Error("revert button shown to anonymous readers")
	}
	admin.login()
	if _, body := admin.get("/revision/" + id(first.RevisionID)); !strings.Contains(body, "この版に戻す") {
		t.Errorf("no revert button:\n%s", body)
	}
	if _, body := admin.get("/revision/" + id(second.RevisionID)); strings.Contains(body, "この版に戻す") {
		t.Error("revert button on the latest revision")
	}
	res, _ = admin.post("/revert/"+id(first.RevisionID), url.Values{"base_revision": {id(first.RevisionID)}})
	expect(t, res, http.StatusConflict)
	res, _ = admin.post("/revert/"+id(first.RevisionID), url.Values{"base_revision": {id(second.RevisionID)}})
	expect(t, res, http.StatusSeeOther)
	page, _ := svc.Page(ctx, "対象")
	if page.Source != first.Source || page.RevisionID == first.RevisionID {
		t.Fatalf("revert: %+v", page)
	}

	res, _ = admin.post("/delete/"+strings.TrimPrefix(target, "/wiki/"), url.Values{"confirm": {"対象"}})
	expect(t, res, http.StatusSeeOther)
	res, _ = anon.get(target)
	expect(t, res, http.StatusNotFound)
	if hits, _ := svc.Search(ctx, "最初の内容", true, 10); len(hits) != 0 {
		t.Errorf("deleted page is searchable: %v", hits)
	}
	if p, _ := svc.Page(ctx, "リンク元"); !strings.Contains(string(p.HTML), "wikilink-new") {
		t.Error("link to the deleted page is not red")
	}
	res, _ = anon.get("/special/trash")
	expect(t, res, http.StatusForbidden)
	trash, err := svc.Trash(ctx)
	if err != nil || len(trash) != 1 || trash[0].Revisions != 3 || trash[0].UserName != "admin" {
		t.Fatalf("trash = %+v, %v", trash, err)
	}
	if _, body := admin.get("/special/trash"); !strings.Contains(body, "対象") {
		t.Errorf("trash page:\n%s", body)
	}

	// 削除後に同じ名前と、同じ版の番号が使われても、戻すときに壊さない
	save("対象", "別のページ\n")
	restore := "/special/trash/" + id(trash[0].ID) + "/restore"
	res, _ = anon.post(restore, url.Values{})
	expect(t, res, http.StatusForbidden)
	res, _ = admin.post(restore, url.Values{})
	expect(t, res, http.StatusConflict)
	if err := svc.Move(ctx, "対象", "別", nil, ""); err != nil {
		t.Fatal(err)
	}
	if err := svc.Delete(ctx, "対象", nil); err != nil { // 移動で残った転送ページ
		t.Fatal(err)
	}
	res, _ = admin.post(restore, url.Values{})
	expect(t, res, http.StatusSeeOther)
	page, err = svc.Page(ctx, "対象")
	if err != nil || page.Source != first.Source || len(page.Categories) != 1 || strings.Contains(string(page.HTML), "wikilink-new") {
		t.Fatalf("restored: %+v %v", page, err)
	}
	revs, _ := svc.History(ctx, page.ID, 10)
	if len(revs) != 3 || revs[0].ID != page.RevisionID || revs[2].Summary != "" {
		t.Errorf("history after restore: %+v", revs)
	}
	if hits, _ := svc.Search(ctx, "最初の内容", true, 10); len(hits) != 1 {
		t.Errorf("restored page is not searchable: %v", hits)
	}
	if p, _ := svc.Page(ctx, "リンク元"); strings.Contains(string(p.HTML), "wikilink-new") {
		t.Error("link to the restored page is red")
	}

	trash, _ = svc.Trash(ctx)
	if len(trash) != 1 {
		t.Fatalf("trash = %+v", trash)
	}
	purge := "/special/trash/" + id(trash[0].ID) + "/purge"
	res, _ = anon.post(purge, url.Values{})
	expect(t, res, http.StatusForbidden)
	res, _ = admin.post(purge, url.Values{})
	expect(t, res, http.StatusSeeOther)
	if trash, _ = svc.Trash(ctx); len(trash) != 0 {
		t.Errorf("purge left %+v", trash)
	}
}

func TestPrivateSite(t *testing.T) {
	admin, anon, svc := newTestServerWith(t, Options{SiteTitle: "身内", Private: true})
	ctx := context.Background()
	for slug, src := range map[string]string{"index": "内緒の本文\n", SidebarPage: "内緒のメニュー\n"} {
		if _, err := svc.Save(ctx, wiki.SaveInput{Slug: slug, Source: src, UserName: "t"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc.SaveMedia(ctx, "a.png", bytes.NewReader(png1x1), nil); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/", "/wiki/index", "/wiki/nothing", "/history/index", "/revision/1", "/diff/1", "/media/a.png", "/no-such-path",
		"/special/recent", "/special/all", "/special/categories", "/special/wanted", "/special/trash", "/special/search?q=x"} {
		res, body := anon.get(p)
		if res.StatusCode != http.StatusSeeOther || !strings.HasPrefix(res.Header.Get("Location"), "/login?next=") || strings.Contains(body, "内緒") {
			t.Errorf("%s: %d %s", p, res.StatusCode, body)
		}
	}
	res, body := anon.get("/login")
	expect(t, res, http.StatusOK)
	if strings.Contains(body, "内緒") || strings.Contains(body, "/special/") {
		t.Errorf("login page leaks the menu:\n%s", body)
	}
	res, _ = anon.get("/static/klados.css")
	expect(t, res, http.StatusOK)

	admin.login()
	res, body = admin.get("/wiki/index")
	expect(t, res, http.StatusOK)
	if !strings.Contains(body, "内緒の本文") || !strings.Contains(body, "内緒のメニュー") {
		t.Errorf("members cannot read:\n%s", body)
	}
	res, _ = admin.get("/media/a.png")
	expect(t, res, http.StatusOK)
	if cc := res.Header.Get("Cache-Control"); !strings.HasPrefix(cc, "private") {
		t.Errorf("cache-control = %s", cc)
	}
}

func TestExternalImagesPage(t *testing.T) {
	admin, anon, svc := newTestServer(t)
	if _, err := svc.Save(context.Background(), wiki.SaveInput{Slug: "a", Source: "![x](http://127.0.0.1:1/x.png)\n", UserName: "t"}); err != nil {
		t.Fatal(err)
	}
	res, _ := anon.get("/special/external")
	expect(t, res, http.StatusForbidden)
	res, _ = anon.post("/special/external", url.Values{"host": {"127.0.0.1:1"}})
	expect(t, res, http.StatusForbidden)
	admin.login()
	res, body := admin.get("/special/external")
	expect(t, res, http.StatusOK)
	if !strings.Contains(body, "127.0.0.1:1") {
		t.Errorf("hosts:\n%s", body)
	}
	res, body = admin.post("/special/external", url.Values{"host": {"127.0.0.1:1"}})
	expect(t, res, http.StatusOK)
	if !strings.Contains(body, "公開されていないアドレス") {
		t.Errorf("result:\n%s", body)
	}
}

func TestPosts(t *testing.T) {
	admin, anon, svc := newTestServerWith(t, Options{SiteTitle: "広報 & 告知", BaseURL: "https://example.com/"})
	ctx := context.Background()
	save := func(slug, src string) *wiki.Page {
		t.Helper()
		res, err := svc.Save(ctx, wiki.SaveInput{Slug: slug, Source: src, UserName: "t"})
		if err != nil {
			t.Fatal(err)
		}
		return res.Page
	}
	save("index", "::posts{category=\"告知\" limit=\"2\"}\n")
	if _, body := anon.get("/wiki/index"); !strings.Contains(body, "記事はまだありません") || strings.Contains(body, "/special/posts") || strings.Contains(body, "feed.xml") {
		t.Errorf("wiki without posts:\n%s", body)
	}

	soon := time.Now().Add(2 * time.Second)
	save("古い", "---\ntype: post\ntitle: 古い記事\ndate: 2020-01-02 03:04\ncategories: [告知]\n---\n本文です <b>太字</b>\n")
	save("新しい", "---\ntype: post\ntitle: <新しい>記事\ndate: 2021-01-02\ndescription: 要約 & 説明\ncategories: [告知]\n---\nx\n")
	save("別", "---\ntype: post\ntitle: 別カテゴリ\ndate: 2022-01-02\n---\nx\n")
	save("下書き", "---\ntype: post\ntitle: 秘密の下書き\ndraft: true\ncategories: [告知]\n---\nx\n")
	booked := save("予約", "---\ntype: post\ntitle: 秘密の予約\ndate: "+soon.Format(time.RFC3339)+"\ncategories: [告知]\n---\n[[index]] 内緒の話\n")
	if booked.Public() || !booked.Scheduled() {
		t.Fatalf("booked = %+v", booked)
	}

	// 予約の時刻の前は、どこからも見えない
	id := strconv.FormatInt(booked.RevisionID, 10)
	for _, p := range []string{wiki.URL("予約"), "/history/" + url.PathEscape("予約"), "/revision/" + id, "/diff/" + id} {
		res, body := anon.get(p)
		if res.StatusCode != http.StatusNotFound || strings.Contains(body, "秘密") {
			t.Errorf("%s: %d", p, res.StatusCode)
		}
	}
	for _, p := range []string{"/wiki/index", "/wiki/Category:" + url.PathEscape("告知"), "/special/recent", "/special/all", "/special/posts", "/feed.xml",
		"/special/search?q=" + url.QueryEscape("内緒の話"), "/special/search?q=" + url.QueryEscape("予約")} {
		if _, body := anon.get(p); strings.Contains(body, "秘密") || strings.Contains(body, wiki.URL("予約")) {
			t.Errorf("%s leaks a scheduled post:\n%s", p, body)
		}
	}
	_, body := anon.get("/wiki/index")
	if n, o := strings.Index(body, "&lt;新しい&gt;記事"), strings.Index(body, "古い記事"); n < 0 || o < n || strings.Contains(body, "別カテゴリ") || !strings.Contains(body, "要約 &amp; 説明") {
		t.Errorf("posts block:\n%s", body)
	}
	res, body := anon.get("/feed.xml")
	expect(t, res, http.StatusOK)
	var feed struct {
		Items []struct {
			Title string `xml:"title"`
			Link  string `xml:"link"`
		} `xml:"channel>item"`
	}
	if err := xml.Unmarshal([]byte(body), &feed); err != nil || len(feed.Items) != 3 || feed.Items[1].Title != "<新しい>記事" || feed.Items[1].Link != "https://example.com"+wiki.URL("新しい") {
		t.Errorf("feed %v: %+v\n%s", err, feed, body)
	}

	admin.login()
	if _, body := admin.get("/special/posts"); !strings.Contains(body, "（予約）") || !strings.Contains(body, "（下書き）") {
		t.Errorf("editors cannot see scheduled posts:\n%s", body)
	}
	res, _ = admin.get("/special/new-post?name=" + url.QueryEscape("お知らせ/初回"))
	expect(t, res, http.StatusSeeOther)
	if _, body = admin.get(res.Header.Get("Location")); !strings.Contains(body, "type: post") || !strings.Contains(body, "draft: true") {
		t.Errorf("new post template:\n%s", body)
	}
	// 読めない日時は、公開してしまわずに保存を断る
	res, body = admin.post("/edit/x", url.Values{"source": {"---\ntype: post\ndate: 来週\n---\nx\n"}})
	expect(t, res, http.StatusUnprocessableEntity)
	if !strings.Contains(body, "date は") {
		t.Errorf("bad date:\n%s", body)
	}

	// 時刻が来れば、何もしなくても公開される
	time.Sleep(time.Until(soon) + 1100*time.Millisecond)
	res, _ = anon.get(wiki.URL("予約"))
	expect(t, res, http.StatusOK)
	if _, body := anon.get("/wiki/index"); !strings.Contains(body, "秘密の予約") {
		t.Errorf("post did not appear:\n%s", body)
	}
}

func TestClientIP(t *testing.T) {
	s := &Server{opts: Options{TrustedProxies: []netip.Prefix{netip.MustParsePrefix("10.244.0.0/16"), netip.MustParsePrefix("127.0.0.1/32")}}}
	for _, c := range []struct{ remote, xff, want string }{
		{"203.0.113.5:1", "1.1.1.1", "203.0.113.5"}, // 直接来た人の申告は信じない
		{"10.244.1.2:1", "", "10.244.1.2"},
		{"10.244.1.2:1", "203.0.113.5", "203.0.113.5"},
		{"10.244.1.2:1", "1.1.1.1, 203.0.113.5, 10.244.3.4", "203.0.113.5"}, // 左側は偽れる
		{"10.244.1.2:1", "203.0.113.5, なにか", "10.244.1.2"},
		{"[::ffff:10.244.1.2]:1", "2001:db8::1", "2001:db8::1"},
	} {
		r := httptest.NewRequest("POST", "/login", nil)
		r.RemoteAddr = c.remote
		if c.xff != "" {
			r.Header.Set("X-Forwarded-For", c.xff)
		}
		if got := s.clientIP(r); got != c.want {
			t.Errorf("%s / %s = %s, want %s", c.remote, c.xff, got, c.want)
		}
	}
}

func TestHealthz(t *testing.T) {
	_, anon, _ := newTestServerWith(t, Options{Private: true})
	res, body := anon.get("/healthz")
	expect(t, res, http.StatusOK)
	if body != "ok\n" {
		t.Errorf("healthz = %q", body)
	}
}

func TestShortURL(t *testing.T) {
	_, anon, svc := newTestServer(t)
	for slug, src := range map[string]string{"life-town": "x\n", "技/炎 上": "x\n", "secret": "---\ndraft: true\n---\n"} {
		if _, err := svc.Save(context.Background(), wiki.SaveInput{Slug: slug, Source: src, UserName: "t"}); err != nil {
			t.Fatal(err)
		}
	}
	for path, want := range map[string]string{
		"/life-town": "/wiki/life-town", "/" + url.PathEscape("技") + "/" + url.PathEscape("炎 上"): wiki.URL("技/炎 上"),
		"/secret": "", "/nothing": "", "/a%23b": "",
	} {
		res, _ := anon.get(path)
		if want == "" {
			expect(t, res, http.StatusNotFound)
		} else if expect(t, res, http.StatusFound); res.Header.Get("Location") != want {
			t.Errorf("%s -> %s", path, res.Header.Get("Location"))
		}
	}
	res, _ := anon.get("//evil.example/x")
	if loc := res.Header.Get("Location"); strings.HasPrefix(loc, "//") {
		t.Errorf("open redirect: %s", loc)
	}
}

func TestSidebarTree(t *testing.T) {
	in := template.HTML("<h2 id=\"a\">鯖</h2>\n<ul>\n<li><a href=\"/wiki/life\">Life</a>\n<ul>\n<li>案内\n<ul>\n<li><a href=\"/wiki/x\">X</a></li>\n</ul>\n</li>\n</ul>\n</li>\n<li>別\n<ul><li>&lt;b&gt;</li></ul></li>\n<li><a href=\"/wiki/y\">Y</a></li></ul>")
	got := strings.ReplaceAll(string(sidebarTree(in, "/wiki/x")), "\n", "")
	for _, want := range []string{
		`<li><details open=""><summary><a href="/wiki/life">Life</a></summary><ul><li><details open=""><summary>案内</summary><ul><li><a href="/wiki/x" aria-current="page">X</a></li>`,
		`<li><details><summary>別</summary><ul><li>&lt;b&gt;</li></ul></details></li>`,
		`<li><a href="/wiki/y">Y</a></li>`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s\nin %s", want, got)
		}
	}
	if out := sidebarTree(in, ""); strings.Contains(string(out), "open") || strings.Contains(string(out), "aria-current") {
		t.Errorf("nothing is current: %s", out)
	}
}

func TestSettingsPage(t *testing.T) {
	admin, anon, svc := newTestServerWith(t, Options{SiteTitle: "既定", BaseURL: "https://example.com"})
	ctx := context.Background()
	if _, err := svc.SaveMedia(ctx, "ロゴ.png", bytes.NewReader(png1x1), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Save(ctx, wiki.SaveInput{Slug: "技/炎", Source: "熱い <b>技</b>です\n## 一\n## 二\n### 三\n## 四\n", UserName: "書いた人"}); err != nil {
		t.Fatal(err)
	}
	res, _ := anon.get("/special/settings")
	expect(t, res, http.StatusForbidden)
	res, _ = anon.post("/special/settings", url.Values{"title": {"乗っ取り"}})
	expect(t, res, http.StatusForbidden)
	admin.login()
	good := url.Values{"title": {"新しい名前"}, "description": {"\"説明\"です"}, "font": {"mono"}, "use_accent": {"1"}, "accent": {"#3b82f6"}, "logo": {"media/ロゴ.png"}, "share_image": {"ロゴ.png"}}
	for k, v := range map[string]string{"accent": "red;}body{display:none", "logo": "無い.png", "font": "x"} {
		bad := url.Values{}
		for a, b := range good {
			bad[a] = b
		}
		bad.Set(k, v)
		res, _ = admin.post("/special/settings", bad)
		expect(t, res, http.StatusUnprocessableEntity)
	}
	res, _ = admin.post("/special/settings", good)
	expect(t, res, http.StatusSeeOther)
	res, _ = admin.get("/special/settings")
	expect(t, res, http.StatusOK)
	res, body := anon.get(wiki.URL("技/炎"))
	expect(t, res, http.StatusOK)
	logo := url.PathEscape("ロゴ.png")
	for _, want := range []string{
		"<title>炎 - 新しい名前</title>", `data-font="mono"`, "<style>:root{--accent:#3b82f6}</style>", `<img src="/media/` + logo,
		`content="https://example.com/media/` + logo, `<meta name="description" content="熱い 技 です`, `<a href="` + wiki.URL("技") + `">技</a>`, "最終更新: 書いた人", `<li class="toc-3">`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %s in\n%s", want, body)
		}
	}
	res, body = anon.get("/wiki/index")
	expect(t, res, http.StatusNotFound)
	if !strings.Contains(body, "というページはまだありません") {
		t.Errorf("missing page:\n%s", body)
	}
	res, body = anon.get("/source/" + url.PathEscape("技") + "/" + url.PathEscape("炎") + "?download=1")
	expect(t, res, http.StatusOK)
	if !strings.HasPrefix(body, "熱い <b>") || !strings.HasPrefix(res.Header.Get("Content-Disposition"), "attachment") {
		t.Errorf("download: %v %s", res.Header, body)
	}
	res, _ = anon.get("/special/random")
	if res.StatusCode != http.StatusFound || res.Header.Get("Location") != wiki.URL("技/炎") {
		t.Errorf("random: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
}

func TestSourceHidesDrafts(t *testing.T) {
	_, anon, svc := newTestServer(t)
	if _, err := svc.Save(context.Background(), wiki.SaveInput{Slug: "秘密", Source: "---\ndraft: true\n---\nx\n", UserName: "t"}); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"", "?download=1"} {
		res, _ := anon.get("/source/" + url.PathEscape("秘密") + q)
		expect(t, res, http.StatusNotFound)
	}
	res, _ := anon.get("/special/random")
	expect(t, res, http.StatusNotFound)
}

func TestUsersAndAccount(t *testing.T) {
	admin, other, svc := newTestServer(t)
	res, _ := other.get("/special/users")
	expect(t, res, http.StatusForbidden)
	res, _ = other.post("/special/users", url.Values{"action": {"add"}, "name": {"x"}, "password": {"long enough pw"}, "role": {"admin"}})
	expect(t, res, http.StatusForbidden)
	admin.login()
	do := func(code int, kv ...string) string {
		t.Helper()
		v := url.Values{}
		for i := 0; i < len(kv); i += 2 {
			v.Set(kv[i], kv[i+1])
		}
		res, body := admin.post("/special/users", v)
		expect(t, res, code)
		return body
	}
	do(http.StatusUnprocessableEntity, "action", "add", "name", "ed", "password", "short", "role", "editor")
	do(http.StatusUnprocessableEntity, "action", "add", "name", "ed", "password", strings.Repeat("あ", 30), "role", "editor")
	do(http.StatusUnprocessableEntity, "action", "add", "name", "ed", "password", "long enough pw", "role", "root")
	do(http.StatusOK, "action", "add", "name", "ed", "password", "long enough pw", "role", "editor")
	do(http.StatusUnprocessableEntity, "action", "add", "name", "ED", "password", "long enough pw", "role", "editor")
	// 自分は消せないし、降格もできない（大文字小文字を変えても）
	for _, n := range []string{"admin", "ADMIN"} {
		do(http.StatusUnprocessableEntity, "action", "remove", "name", n)
		do(http.StatusUnprocessableEntity, "action", "role", "name", n, "role", "editor")
	}

	res, _ = other.post("/login", url.Values{"name": {"ed"}, "password": {"long enough pw"}})
	expect(t, res, http.StatusSeeOther)
	res, _ = other.get("/special/users") // 編集者は利用者を管理できない
	expect(t, res, http.StatusForbidden)
	res, _ = other.get("/special/settings")
	expect(t, res, http.StatusForbidden)
	res, _ = other.post("/account", url.Values{"current": {"wrong password"}, "password": {"another good pw"}, "password2": {"another good pw"}})
	expect(t, res, http.StatusUnprocessableEntity)
	res, _ = other.post("/account", url.Values{"current": {"long enough pw"}, "password": {"another good pw"}, "password2": {"typo typo typo"}})
	expect(t, res, http.StatusUnprocessableEntity)
	res, _ = other.post("/account", url.Values{"current": {"long enough pw"}, "password": {"another good pw"}, "password2": {"another good pw"}})
	expect(t, res, http.StatusOK)
	res, _ = other.get("/account") // 変えた本人はログインしたまま
	expect(t, res, http.StatusOK)
	if _, _, err := svc.Login(context.Background(), "ed", "long enough pw"); err == nil {
		t.Error("the old password still works")
	}
	do(http.StatusOK, "action", "password", "name", "ed", "password", "reset by admin")
	res, _ = other.get("/account")
	expect(t, res, http.StatusSeeOther)
	do(http.StatusOK, "action", "role", "name", "ed", "role", "admin")
	do(http.StatusOK, "action", "remove", "name", "ed")
}

func TestMenuRoundTrip(t *testing.T) {
	secs := []menuSection{
		{Title: "規約 *と* #1", Level: 2, Items: []menuItem{
			{Title: "外部 [新]", Target: "https://example.com/a_(b)?x=1&y=2"}, {Title: "beginner", Target: "beginner"},
			{Title: "Life鯖Q&A", Target: "life-q-a", Depth: 0}, {Title: "- 案内 <b> `x` ==y== &amp; \\", Depth: 1}, {Title: "1. 深い", Target: "技/炎#節 1", Depth: 2},
			{Title: "a|b [c]", Target: "life", Depth: 1}, {Title: "snake_case", Depth: 0}, {Title: "内部", Target: "/special/recent"},
		}},
		{Title: "空", Level: 3},
	}
	body, err := writeMenu(secs)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := parseMenu(body)
	if !ok {
		t.Fatalf("cannot parse:\n%s", body)
	}
	secs[0].Items[0].Target = "https://example.com/a_%28b%29?x=1&y=2"
	secs[0].Items[5].Target = "/wiki/life"
	if a, b := fmt.Sprintf("%+v", got), fmt.Sprintf("%+v", secs); a != b {
		t.Errorf("round trip\ngot  %s\nwant %s\n%s", a, b, body)
	}
	for _, it := range []menuItem{{}, {Title: "x", Target: "a|b"}, {Title: "x", Target: "https://"}, {Title: strings.Repeat("あ", 201)}} {
		if _, err := menuLine(it); err == nil {
			t.Errorf("%+v accepted", it)
		}
	}
	if line, _ := menuLine(menuItem{Title: "x", Target: "javascript:alert(1)"}); strings.Contains(line, "(javascript") {
		t.Errorf("script link: %s", line)
	}
}

func TestMenuEditor(t *testing.T) {
	admin, anon, svc := newTestServer(t)
	ctx := context.Background()
	res, _ := anon.get("/special/menu")
	expect(t, res, http.StatusSeeOther)
	res, _ = anon.post("/special/menu", url.Values{"menu": {"[]"}})
	expect(t, res, http.StatusSeeOther)
	admin.login()
	post := func(code int, base int64, menu string) string {
		t.Helper()
		res, body := admin.post("/special/menu", url.Values{"menu": {menu}, "base_revision": {strconv.FormatInt(base, 10)}})
		expect(t, res, code)
		return body
	}
	post(http.StatusSeeOther, 0, `[{"title":"情報","items":[{"title":"公式","target":"https://example.com/"},{"title":"親","depth":3},{"title":"子","target":"index","depth":9}]}]`)
	p, err := svc.Page(ctx, SidebarPage)
	if err != nil || p.Source != newMenuHead+"## 情報\n\n- [公式](https://example.com/)\n  - 親\n    - [[index|子]]\n" {
		t.Fatalf("source %v:\n%s", err, p.Source)
	}
	res, body := admin.get("/special/menu")
	expect(t, res, http.StatusOK)
	if !strings.Contains(body, "data-menu=") || !strings.Contains(body, "公式") {
		t.Errorf("menu page:\n%s", body)
	}
	// 古い版からの保存は、一度断る
	if body = post(http.StatusConflict, p.RevisionID+100, `[{"title":"書きかけ","items":[]}]`); !strings.Contains(body, "書きかけ") {
		t.Error("conflict page lost the input")
	}
	if body = post(http.StatusUnprocessableEntity, p.RevisionID, `[{"title":"x","items":[{"title":"","target":""}]}]`); !strings.Contains(body, "名前の無い項目") {
		t.Errorf("invalid item:\n%s", body)
	}
	res, body = admin.post("/special/menu", url.Values{"action": {"preview"}, "menu": {`[{"title":"見本","items":[{"title":"a"},{"title":"b","depth":1}]}]`}})
	expect(t, res, http.StatusOK)
	if !strings.Contains(body, "<details><summary>a") {
		t.Errorf("preview: %s", body)
	}
	// frontmatter は残し、表せない書き方があれば編集させない
	for src, visual := range map[string]bool{
		"---\ntitle: 独自\n---\n## A\n- x\n\n- y\n    - [[z]]\n": true,
		"## A\n段落\n": false, "- **太字**\n": false, "- a\n - b\n  - c\n": true, "- [ ] やること\n": false, "::toc\n": false, "- a\n\n      code\n": false,
	} {
		if _, err := svc.Save(ctx, wiki.SaveInput{Slug: SidebarPage, Source: src, UserName: "t"}); err != nil {
			t.Fatal(err)
		}
		if _, body = admin.get("/special/menu"); strings.Contains(body, "data-menu=") != visual {
			t.Errorf("visual editing of %q: want %v", src, visual)
		}
	}
	if _, err := svc.Save(ctx, wiki.SaveInput{Slug: SidebarPage, Source: "---\ntitle: 独自\n---\n- x\n", UserName: "t"}); err != nil {
		t.Fatal(err)
	}
	p, _ = svc.Page(ctx, SidebarPage)
	post(http.StatusSeeOther, p.RevisionID, `[{"title":"","items":[{"title":"y"}]}]`)
	if p, _ = svc.Page(ctx, SidebarPage); !strings.HasPrefix(p.Source, "---\ntitle: 独自\n---\n") || !strings.HasSuffix(p.Source, "- y\n") {
		t.Errorf("frontmatter:\n%s", p.Source)
	}
}

func TestShortPath(t *testing.T) {
	for in, want := range map[string]string{
		"/wiki/index": "/", "/wiki/about": "/about", "/wiki/a/b?redirect=no": "/a/b?redirect=no", "/wiki/index#x": "/#x", "/wiki/index?from=a": "/?from=a", "/wiki/index2": "/index2",
		"/wiki/special/x": "/wiki/special/x", "/wiki/login": "/wiki/login", "/wiki/login?x": "/wiki/login?x", "/wiki/special%2Fx": "/special%2Fx", "/media/a.png": "/media/a.png", "/wiki/": "/wiki/",
		"/wiki/" + url.PathEscape("技/炎"): "/" + url.PathEscape("技/炎"),
	} {
		if got := shortPath(in); got != want {
			t.Errorf("shortPath(%s) = %s, want %s", in, got, want)
		}
	}
	in := `<a href="/wiki/a"><meta content="https://e.com/wiki/a"> href=&#34;/wiki/a&#34; <a href="https://other.com/x/wiki/a">`
	want := `<a href="/a"><meta content="https://e.com/a"> href=&#34;/wiki/a&#34; <a href="https://other.com/x/wiki/a">`
	if got := shortenLinks(in); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestSiteMode(t *testing.T) {
	admin, anon, svc := newTestServerWith(t, Options{SiteTitle: "工房", BaseURL: "https://example.com"})
	ctx := context.Background()
	for slug, src := range map[string]string{
		"index": "---\ntitle: 表紙\nlayout: landing\n---\n[[about]] [[login]]\n", "about": "---\ntitle: 案内\n---\n本文\n", "login": "同じ名前のページ\n",
		"旧": "---\nredirect: about\n---\n", "秘密": "---\ndraft: true\n---\n内緒\n", SidebarPage: "- [[about|案内]]\n\n## もっと\n\n- [[index]]\n", FooterPage: "足元 [[about]]\n",
	} {
		if _, err := svc.Save(ctx, wiki.SaveInput{Slug: slug, Source: src, UserName: "t"}); err != nil {
			t.Fatal(err)
		}
	}
	res, _ := anon.get("/")
	if res.Header.Get("Location") != "/wiki/index" {
		t.Errorf("wiki mode: %s", res.Header.Get("Location"))
	}
	if err := svc.SaveSettings(ctx, wiki.Settings{Kind: "site"}); err != nil {
		t.Fatal(err)
	}
	res, body := anon.get("/")
	expect(t, res, http.StatusOK)
	for _, want := range []string{`<link rel="canonical" href="https://example.com/">`, `class="site-nav"`, "<summary>もっと</summary>", `<a class="wikilink" href="/about">`, `href="/wiki/login"`, "足元", `class="site-body landing"`} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %s in\n%s", want, body)
		}
	}
	for _, no := range []string{`class="page-title"`, "/history/", "/edit/", "/special/recent", "<aside", `href="/wiki/about`} {
		if strings.Contains(body, no) {
			t.Errorf("site shows %s to visitors", no)
		}
	}
	res, body = anon.get("/about")
	expect(t, res, http.StatusOK)
	if !strings.Contains(body, "案内</h1>") || strings.Contains(body, "更新日") || !strings.Contains(body, `aria-current="page"`) {
		t.Errorf("page:\n%s", body)
	}
	for from, to := range map[string]string{"/wiki/about": "/about", "/wiki/about?a=1": "/about?a=1", "/wiki/index": "/", "/index": "/", "/a%20b": "/a_b", "/" + url.PathEscape("旧"): "/about?from=" + url.QueryEscape("旧")} {
		res, _ = anon.get(from)
		expect(t, res, http.StatusFound)
		if got := res.Header.Get("Location"); got != to {
			t.Errorf("%s -> %s, want %s", from, got, to)
		}
	}
	res, body = anon.get("/wiki/login")
	expect(t, res, http.StatusOK)
	if !strings.Contains(body, "同じ名前のページ") {
		t.Error("a page with a reserved name is not reachable")
	}
	for _, p := range []string{"/" + url.PathEscape("秘密"), "/nothing", "/history/about", "/source/about", "/revision/1", "/diff/1", "/special/recent", "/special/all", "/special/wanted", "/special/categories", "/special/random"} {
		res, body = anon.get(p)
		if res.StatusCode != http.StatusNotFound || strings.Contains(body, "内緒") {
			t.Errorf("%s: %d", p, res.StatusCode)
		}
	}
	if _, body = anon.get("/sitemap.xml"); !strings.Contains(body, "<loc>https://example.com/about</loc>") || strings.Contains(body, "Klados") || strings.Contains(body, url.PathEscape("秘密")) {
		t.Errorf("sitemap:\n%s", body)
	}
	if _, body = anon.get("/robots.txt"); !strings.Contains(body, "Sitemap: https://example.com/sitemap.xml") {
		t.Errorf("robots:\n%s", body)
	}
	admin.login()
	res, body = admin.get("/about")
	expect(t, res, http.StatusOK)
	if !strings.Contains(body, "/blocks/about") || !strings.Contains(body, "/history/about") {
		t.Errorf("editors have no tools:\n%s", body)
	}
	res, _ = admin.post("/edit/about", url.Values{"source": {"変更\n"}})
	expect(t, res, http.StatusSeeOther)
	if res.Header.Get("Location") != "/about" {
		t.Errorf("after saving: %s", res.Header.Get("Location"))
	}
}

func TestBlockEditor(t *testing.T) {
	admin, anon, svc := newTestServer(t)
	if _, err := svc.Save(context.Background(), wiki.SaveInput{Slug: "a", Source: "一\n\n::nope\n\n:::section\n</script><b>x</b>\n:::\n", UserName: "t"}); err != nil {
		t.Fatal(err)
	}
	res, _ := anon.get("/blocks/a")
	expect(t, res, http.StatusSeeOther)
	res, _ = anon.post("/blocks-render", url.Values{})
	expect(t, res, http.StatusSeeOther)
	admin.login()
	for _, p := range []string{"/blocks/a", "/blocks/new"} {
		res, body := admin.get(p)
		expect(t, res, http.StatusOK)
		if !strings.Contains(body, "data-view=") || strings.Contains(body, "</script><b>") {
			t.Errorf("%s:\n%s", p, body)
		}
	}
	send := func(body string) (int, map[string]any) {
		t.Helper()
		req, _ := http.NewRequest("POST", admin.base+"/blocks-render", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		res, err := admin.c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out map[string]any
		if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		return res.StatusCode, out
	}
	code, out := send(`{"head":"","meta":{"title":"T","landing":true},"nodes":[{"text":"<script>x</script>安全"},{"name":"hero","container":true,"attrs":[{"key":"image","value":"javascript:alert(1)"}],"children":[]}]}`)
	html, _ := out["html"].(string)
	if code != 200 || strings.Contains(html, "<script") || strings.Contains(html, "javascript:") || !strings.Contains(html, `data-id="1"`) || !strings.HasPrefix(out["source"].(string), "---\ntitle: T\nlayout: landing\n---\n") {
		t.Errorf("render %d: %v", code, out)
	}
	for _, bad := range []string{`{`, `{"nodes":[{"name":"a b"}]}`, `{"nodes":[{"name":"a","attrs":[{"key":"x}\n:::"}]}]}`, `{"nodes":[` + strings.Repeat(`{"name":"section","container":true,"children":[`, 40) + strings.Repeat(`]}`, 40) + `]}`, `{"head":"---\n: :\n  - x: [\n---\n","nodes":[]}`} {
		if code, _ := send(bad); code < 400 || code >= 500 {
			t.Errorf("%.60s: %d", bad, code)
		}
	}
	// 記法の注意があっても、ブロックの編集画面からの保存はページへ戻る
	res, _ = admin.post("/edit/a", url.Values{"source": {"::nope\n"}, "from": {"blocks"}, "base_revision": {"1"}})
	expect(t, res, http.StatusSeeOther)
}
