package cli

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/albardoo02/klados/ext"
	"github.com/albardoo02/klados/internal/server"
	"github.com/albardoo02/klados/internal/wiki"
)

// demo はすべての拡張ポイントを使う拡張
type demo struct{ saved chan string }

func (demo) Name() string { return "demo-ext" }

func (d demo) Setup(h ext.Host) error {
	greeting := h.Setting("greeting")
	if greeting == "" {
		return errors.New("greeting がありません")
	}
	h.RegisterBlock(&ext.Block{
		Name:  "hello",
		Attrs: ext.Schema{{Name: "to", Kind: ext.String, Required: true}},
		Render: func(c *ext.Context) (template.HTML, error) {
			return template.HTML("<p>" + template.HTMLEscapeString(greeting+c.Attrs["to"]) + "</p>"), nil
		},
	})
	h.AddAuthProvider(provider{})
	h.AddEditPolicy(ext.EditPolicyFunc(func(_ context.Context, u *ext.User, _ string) error {
		if u.Name == "banned" {
			return errors.New("処罰中です")
		}
		return nil
	}))
	h.OnSaved(func(_ context.Context, ev ext.SavedEvent) { d.saved <- ev.Page.Slug })
	return nil
}

type provider struct{}

func (provider) Name() string  { return "demo" }
func (provider) Label() string { return "デモでログイン" }
func (provider) LoginURL(_ *http.Request, state, cb string) (string, error) {
	return "https://idp.example/authorize?" + url.Values{"state": {state}, "redirect_uri": {cb}}.Encode(), nil
}
func (provider) Callback(r *http.Request, _ string) (ext.Identity, error) {
	code := r.URL.Query().Get("code")
	if code == "deny" {
		return ext.Identity{}, errors.New("参加者ではありません")
	}
	return ext.Identity{Provider: "spoofed", Subject: code, Name: code}, nil
}

func start(t *testing.T, notify bool) (*httptest.Server, *wiki.Service, demo) {
	t.Helper()
	t.Setenv("KLADOS_DEMO_EXT_GREETING", "<やあ>")
	svc, closeDB, err := openService(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeDB)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	d := demo{saved: make(chan string, 10)}
	providers, err := setupExtensions([]ext.Extension{d}, svc, log, notify)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := server.New(svc, server.Options{Logger: log, AuthProviders: providers, BaseURL: "https://wiki.example/"})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts, svc, d
}

func browser() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func fetch(t *testing.T, res *http.Response, err error) (int, string, string) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, res.Header.Get("Location"), string(b)
}

// login は外部ログインを最後まで進め、戻り先を返す
func login(t *testing.T, ts *httptest.Server, c *http.Client, code string) (int, string, string) {
	t.Helper()
	res, err := c.Get(ts.URL + "/auth/demo/login?next=/edit/a")
	status, loc, _ := fetch(t, res, err)
	u, _ := url.Parse(loc)
	if status != http.StatusFound || u.Host != "idp.example" || u.Query().Get("redirect_uri") != "https://wiki.example/auth/demo/callback" {
		t.Fatalf("login start: %d %s", status, loc)
	}
	res, err = c.Get(ts.URL + "/auth/demo/callback?" + url.Values{"state": {u.Query().Get("state")}, "code": {code}}.Encode())
	return fetch(t, res, err)
}

func TestExtensionEndToEnd(t *testing.T) {
	ts, svc, d := start(t, true)
	c := browser()

	res, err := c.Get(ts.URL + "/login")
	if _, _, body := fetch(t, res, err); !strings.Contains(body, "デモでログイン") {
		t.Errorf("login page lacks the provider:\n%s", body)
	}
	if status, loc, body := login(t, ts, c, "alice"); status != http.StatusSeeOther || loc != "/edit/a" {
		t.Fatalf("callback: %d %s\n%s", status, loc, body)
	}
	res, err = c.PostForm(ts.URL+"/edit/a", url.Values{"source": {"::hello{to=\"世界\"}\n"}, "base_revision": {"0"}})
	if status, _, body := fetch(t, res, err); status != http.StatusSeeOther {
		t.Fatalf("save: %d\n%s", status, body)
	}
	res, err = c.Get(ts.URL + "/wiki/a")
	if _, _, body := fetch(t, res, err); !strings.Contains(body, "<p>&lt;やあ&gt;世界</p>") {
		t.Errorf("custom block not rendered:\n%s", body)
	}
	svc.Wait()
	if len(d.saved) != 1 || <-d.saved != "a" {
		t.Error("OnSaved was not called once")
	}

	// 編集ポリシーに拒否されても、書いた内容は画面に残る
	banned := browser()
	login(t, ts, banned, "banned")
	res, err = banned.Get(ts.URL + "/edit/a")
	if status, _, body := fetch(t, res, err); status != http.StatusForbidden || !strings.Contains(body, "処罰中です") {
		t.Errorf("edit form: %d\n%s", status, body)
	}
	res, err = banned.PostForm(ts.URL+"/edit/a", url.Values{"source": {"消えないで"}})
	if status, _, body := fetch(t, res, err); status != http.StatusForbidden || !strings.Contains(body, "消えないで") {
		t.Errorf("refused save: %d\n%s", status, body)
	}
}

func TestExternalLoginRejectsForgedCallbacks(t *testing.T) {
	ts, svc, _ := start(t, true)
	get := func(c *http.Client, path string) int {
		res, err := c.Get(ts.URL + path)
		status, _, _ := fetch(t, res, err)
		return status
	}
	c := browser()
	if got := get(c, "/auth/demo/callback?code=x&state=x"); got != http.StatusBadRequest {
		t.Errorf("without cookie: %d", got)
	}
	get(c, "/auth/demo/login")
	if got := get(c, "/auth/demo/callback?code=x&state=wrong"); got != http.StatusBadRequest {
		t.Errorf("wrong state: %d", got)
	}
	if status, _, body := login(t, ts, c, "deny"); status != http.StatusForbidden || !strings.Contains(body, "参加者ではありません") {
		t.Errorf("denied: %d", status)
	}
	if got := get(c, "/auth/nope/login"); got != http.StatusNotFound {
		t.Errorf("unknown provider: %d", got)
	}
	if users, _ := svc.Users(context.Background()); len(users) != 0 {
		t.Errorf("no user may be created: %+v", users)
	}
}

func TestSetupErrorsAndQuietLoad(t *testing.T) {
	_, svc, d := start(t, false)
	if _, err := svc.Save(context.Background(), wiki.SaveInput{Slug: "a", Source: "x", UserName: "import"}); err != nil {
		t.Fatal(err)
	}
	svc.Wait()
	if len(d.saved) != 0 {
		t.Error("loading must not notify")
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	t.Setenv("KLADOS_DEMO_EXT_GREETING", "")
	if _, err := setupExtensions([]ext.Extension{d}, svc, log, true); err == nil || !strings.Contains(err.Error(), "demo-ext") {
		t.Errorf("setup error = %v", err)
	}
}

type named string

func (n named) Name() string       { return string(n) }
func (named) Setup(ext.Host) error { return nil }

func TestRegisterValidatesNames(t *testing.T) {
	try := func(n string) (msg string) {
		defer func() {
			if v := recover(); v != nil {
				msg = fmt.Sprint(v)
			}
		}()
		ext.Register(named(n))
		return ""
	}
	if m := try("ok-1"); m != "" {
		t.Errorf("valid name refused: %s", m)
	}
	if try("ok-1") == "" || try("Bad Name") == "" {
		t.Error("duplicate and malformed names must panic")
	}
}
