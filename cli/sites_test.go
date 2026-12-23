package cli

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/albardoo02/klados/internal/wiki"
)

type visitor struct {
	t      *testing.T
	h      http.Handler
	host   string
	cookie string
}

func (b *visitor) do(method, path string, form url.Values) (int, string, string) {
	b.t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	r.Host = b.host
	if form != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if b.cookie != "" {
		r.Header.Set("Cookie", b.cookie)
	}
	w := httptest.NewRecorder()
	b.h.ServeHTTP(w, r)
	for _, c := range w.Result().Cookies() {
		b.cookie = c.Name + "=" + c.Value
	}
	return w.Code, w.Body.String(), w.Header().Get("Location")
}

func (b *visitor) login(pass string) int {
	b.t.Helper()
	code, _, _ := b.do("POST", "/login", url.Values{"name": {"admin"}, "password": {pass}})
	return code
}

func startHost(t *testing.T, dir string) *siteHost {
	t.Helper()
	h, err := newSiteHost(dir, siteConfig{title: "本体", baseURL: "https://main.example.com", log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestSites(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	h := startHost(t, dir)
	closed := false
	defer func() {
		if !closed {
			h.close()
		}
	}()
	const pass = "correct horse battery"
	if _, err := h.primary.svc.CreateUser(ctx, "admin", pass, wiki.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	if _, err := h.primary.svc.CreateUser(ctx, "ed", pass, wiki.RoleEditor); err != nil {
		t.Fatal(err)
	}
	if _, err := h.primary.svc.Save(ctx, wiki.SaveInput{Slug: "index", Source: "本体の内容\n", UserName: "t"}); err != nil {
		t.Fatal(err)
	}
	main := &visitor{t: t, h: h, host: "main.example.com:8080"}
	if code, _, _ := main.do("GET", "/special/sites", nil); code != http.StatusForbidden {
		t.Fatalf("anonymous: %d", code)
	}
	if code := main.login(pass); code != http.StatusSeeOther {
		t.Fatal(code)
	}
	create := func(want int, kv ...string) string {
		t.Helper()
		v := url.Values{"action": {"create"}, "id": {"blog"}, "title": {"私の店"}, "hosts": {"Blog.example.com www.blog.example.com"}, "starter": {"shop"}}
		for i := 0; i < len(kv); i += 2 {
			v.Set(kv[i], kv[i+1])
		}
		code, body, _ := main.do("POST", "/special/sites", v)
		if code != want {
			t.Fatalf("create %v: %d\n%s", kv, code, body)
		}
		return body
	}
	for _, bad := range [][]string{{"id", "../x"}, {"id", "A b"}, {"id", ""}, {"hosts", ""}, {"hosts", "a b/c"}, {"hosts", "main.example.com"}, {"hosts", "x:80"}, {"starter", "nope"}, {"password", "short"}} {
		create(http.StatusUnprocessableEntity, bad...)
	}
	if s, _ := h.primary.svc.Sites(ctx); len(s) != 0 {
		t.Fatalf("failed attempts left %v", s)
	}
	if e, _ := os.ReadDir(filepath.Join(dir, sitesDir)); len(e) != 0 {
		t.Fatalf("failed attempts left files: %v", e)
	}
	create(http.StatusOK)
	create(http.StatusUnprocessableEntity)                                                           // 同じ識別名
	create(http.StatusUnprocessableEntity, "id", "other", "hosts", "x.example.com blog.example.com") // 同じホスト名
	create(http.StatusOK, "id", "second", "hosts", "second.example.com", "starter", "", "password", "another good password")

	// ホスト名で分かれ、内容もログインも混ざらない
	blog := &visitor{t: t, h: h, host: "blog.example.com"}
	code, body, _ := blog.do("GET", "/", nil)
	if code != 200 || !strings.Contains(body, "お店の名前") || !strings.Contains(body, "私の店") || strings.Contains(body, "本体の内容") || !strings.Contains(body, `href="https://blog.example.com/"`) {
		t.Errorf("blog: %d\n%s", code, body)
	}
	for _, name := range []string{"BLOG.example.com:443", "www.blog.example.com", "blog.example.com."} {
		if _, body, _ := (&visitor{t: t, h: h, host: name}).do("GET", "/", nil); !strings.Contains(body, "私の店") {
			t.Errorf("host %s does not reach the site", name)
		}
	}
	for _, name := range []string{"main.example.com", "unknown.example.com", "10.0.0.1:8080"} {
		if _, _, loc := (&visitor{t: t, h: h, host: name}).do("GET", "/", nil); loc != "/wiki/index" {
			t.Errorf("host %s: %q", name, loc)
		}
	}
	stolen := &visitor{t: t, h: h, host: "blog.example.com", cookie: main.cookie}
	if code, _, _ := stolen.do("GET", "/special/settings", nil); code != http.StatusForbidden {
		t.Errorf("a session of the main site works on another site: %d", code)
	}
	if code := blog.login(pass); code != http.StatusSeeOther {
		t.Errorf("the creator cannot log in: %d", code)
	}
	if code, _, _ := blog.do("GET", "/special/settings", nil); code != 200 {
		t.Errorf("not an admin: %d", code)
	}
	for _, m := range []string{"GET", "POST"} { // ほかのサイトの管理者は、サイトを増やせない
		if code, _, _ := blog.do(m, "/special/sites", url.Values{"action": {"create"}}); code != http.StatusNotFound {
			t.Errorf("%s /special/sites on a sub site: %d", m, code)
		}
	}
	second := &visitor{t: t, h: h, host: "second.example.com"}
	if second.login(pass) != http.StatusUnauthorized || second.login("another good password") != http.StatusSeeOther {
		t.Error("the separate password is not used")
	}

	// 編集者には見せない
	ed := &visitor{t: t, h: h, host: "main.example.com"}
	ed.do("POST", "/login", url.Values{"name": {"ed"}, "password": {pass}})
	if code, _, _ := ed.do("GET", "/special/sites", nil); code != http.StatusForbidden {
		t.Errorf("editor: %d", code)
	}

	// 止める・ホスト名を変える
	update := func(want int, id, hosts, enabled string) {
		t.Helper()
		if code, body, _ := main.do("POST", "/special/sites", url.Values{"action": {"update"}, "id": {id}, "hosts": {hosts}, "enabled": {enabled}}); code != want {
			t.Fatalf("update: %d\n%s", code, body)
		}
	}
	update(http.StatusOK, "second", "second.example.com", "")
	if _, _, loc := second.do("GET", "/", nil); loc != "/wiki/index" {
		t.Error("a stopped site is still served")
	}
	update(http.StatusUnprocessableEntity, "second", "main.example.com", "1")
	update(http.StatusOK, "second", "new.example.com", "1")
	if _, _, loc := second.do("GET", "/", nil); loc != "/wiki/index" {
		t.Error("the old host name is still used")
	}

	// 動かしたままのバックアップに、ほかのサイトも入る
	dest := t.TempDir()
	var out, errs bytes.Buffer
	if code := backup([]string{"-data", dir, dest}, &out, &errs); code != 0 {
		t.Fatalf("backup: %s", errs.String())
	}
	for _, p := range []string{"klados-*.db", "sites/blog/klados-*.db", "sites/second/klados-*.db"} {
		if m, _ := filepath.Glob(filepath.Join(dest, p)); len(m) != 1 {
			t.Errorf("backup has no %s", p)
		}
	}

	// 起動し直しても残る。1 つが壊れていても、ほかは動く
	h.close()
	closed = true
	if err := os.WriteFile(filepath.Join(dir, sitesDir, "second", "klados.db"), []byte(strings.Repeat("broken", 1000)), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, x := range []string{"-wal", "-shm"} {
		os.Remove(filepath.Join(dir, sitesDir, "second", "klados.db"+x))
	}
	h2 := startHost(t, dir)
	defer h2.close()
	main.h, blog.h = h2, h2
	if _, body, _ := blog.do("GET", "/", nil); !strings.Contains(body, "私の店") {
		t.Error("the site is gone after a restart")
	}
	if code, body, _ := main.do("GET", "/special/sites", nil); code != 200 || !strings.Contains(body, "開けません") {
		t.Errorf("the broken site is not reported: %d\n%s", code, body)
	}

	// 外しても、データは残す
	remove := func(confirm string) (int, string) {
		code, body, _ := main.do("POST", "/special/sites", url.Values{"action": {"remove"}, "id": {"blog"}, "confirm": {confirm}})
		return code, body
	}
	if code, _ := remove("x"); code != http.StatusUnprocessableEntity {
		t.Errorf("removed without confirmation: %d", code)
	}
	if code, body := remove("blog"); code != 200 || !strings.Contains(body, ".removed") {
		t.Errorf("remove: %d", code)
	}
	if m, _ := filepath.Glob(filepath.Join(dir, sitesDir, ".removed", "blog-*", "klados.db")); len(m) != 1 {
		t.Error("the data was deleted")
	}
	if _, _, loc := blog.do("GET", "/", nil); loc != "/wiki/index" {
		t.Error("a removed site is still served")
	}
}

func TestPrivateSetting(t *testing.T) {
	h := startHost(t, t.TempDir())
	defer h.close()
	ctx := context.Background()
	if err := h.primary.svc.SaveSettings(ctx, wiki.Settings{Private: "1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.primary.svc.Save(ctx, wiki.SaveInput{Slug: "index", Source: "内緒\n", UserName: "t"}); err != nil {
		t.Fatal(err)
	}
	b := &visitor{t: t, h: h, host: "main.example.com"}
	for _, p := range []string{"/wiki/index", "/feed.xml", "/sitemap.xml", "/robots.txt"} {
		if code, body, loc := b.do("GET", p, nil); code != http.StatusSeeOther || !strings.HasPrefix(loc, "/login") || strings.Contains(body, "内緒") {
			t.Errorf("%s: %d %s", p, code, loc)
		}
	}
	if code, _, _ := b.do("GET", "/healthz", nil); code != 200 {
		t.Errorf("healthz: %d", code)
	}
}
