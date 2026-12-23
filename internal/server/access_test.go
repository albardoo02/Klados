package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/albardoo02/klados/internal/db"
	"github.com/albardoo02/klados/internal/wiki"
)

// fakeOAuth は Discord と GitHub の代わり。code がそのまま利用者の名前になる
type fakeOAuth struct {
	mu    sync.Mutex
	files map[string]string // "利用者 パス" → 応答。無ければ 404
	down  bool
}

func (f *fakeOAuth) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.URL.Path == "/token" {
		if r.PostFormValue("client_secret") != "s3cret" || r.PostFormValue("redirect_uri") == "" {
			w.Write([]byte(`{"error":"bad_verification_code"}`)) // GitHub は 200 で失敗を返す
			return
		}
		fmt.Fprintf(w, `{"access_token":%q}`, r.PostFormValue("code"))
		return
	}
	if f.down && r.URL.Path != "/users/@me" {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	body, ok := f.files[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")+" "+r.URL.Path]
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Write([]byte(body))
}

type accessEnv struct {
	t    *testing.T
	svc  *wiki.Service
	base string
	fake *fakeOAuth
}

func newAccessEnv(t *testing.T) *accessEnv {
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
	srv, err := New(svc, Options{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeOAuth{files: map[string]string{}}
	fs := httptest.NewServer(fake)
	t.Cleanup(fs.Close)
	for i := range srv.sites {
		srv.sites[i].tokenURL, srv.sites[i].apiURL = fs.URL+"/token", fs.URL
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return &accessEnv{t: t, svc: svc, base: ts.URL, fake: fake}
}

func (e *accessEnv) client() *client {
	jar, _ := cookiejar.New(nil)
	return &client{t: e.t, base: e.base, c: &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// oauth は外部サイトを通ってログインし、戻ってきたときの応答を返す
func (e *accessEnv) oauth(c *client, provider, who, query string) (*http.Response, string) {
	e.t.Helper()
	res, _ := c.get("/auth/" + provider + "/login" + query)
	expect(e.t, res, http.StatusFound)
	u, _ := url.Parse(res.Header.Get("Location"))
	return c.get("/auth/" + provider + "/callback?code=" + who + "&state=" + url.QueryEscape(u.Query().Get("state")))
}

func (e *accessEnv) role(name string) wiki.Role {
	u, err := e.svc.UserByName(context.Background(), name)
	if err != nil {
		return ""
	}
	return u.Role
}

func TestOAuthRules(t *testing.T) {
	e := newAccessEnv(t)
	ctx := context.Background()
	const guild, adminRole = "111111111111111111", "222222222222222222"
	set := func(who, id string, inGuild bool, roles ...string) {
		e.fake.mu.Lock()
		defer e.fake.mu.Unlock()
		e.fake.files[who+" /users/@me"] = fmt.Sprintf(`{"id":%q,"username":%q}`, id, who)
		e.fake.files[who+" /users/@me/guilds"] = `[]`
		delete(e.fake.files, who+" /users/@me/guilds/"+guild+"/member")
		if inGuild {
			b, _ := json.Marshal(map[string]any{"roles": roles})
			e.fake.files[who+" /users/@me/guilds"] = `[{"id":"` + guild + `"}]`
			e.fake.files[who+" /users/@me/guilds/"+guild+"/member"] = string(b)
		}
	}
	set("mod", "900000001", true, adminRole)
	set("member", "900000002", true)
	set("stranger", "900000003", false)

	anon := e.client()
	res, _ := anon.get("/auth/discord/login")
	expect(t, res, http.StatusNotFound) // 有効にするまで使えない
	if err := e.svc.SaveProvider(ctx, wiki.ProviderConfig{Name: "discord", Enabled: true}); err == nil {
		t.Error("enabled without credentials")
	}

	admin := e.client()
	admin.login()
	res, body := admin.post("/special/logins", url.Values{"action": {"provider"}, "name": {"discord"}, "client_id": {"cid"}, "client_secret": {"s3cret"}, "enabled": {"1"}})
	expect(t, res, http.StatusOK)
	if strings.Contains(body, "s3cret") || !strings.Contains(body, "誰もログインできません") {
		t.Errorf("logins page leaks the secret or has no warning:\n%s", body)
	}
	// シークレットを空で保存しても、前のものが残る
	res, _ = admin.post("/special/logins", url.Values{"action": {"provider"}, "name": {"discord"}, "client_id": {"cid"}, "enabled": {"1"}})
	expect(t, res, http.StatusOK)
	res, _ = e.oauth(e.client(), "discord", "mod", "")
	expect(t, res, http.StatusForbidden) // 条件が無ければ誰も入れない

	rule := func(code int, kind, value, role string) {
		t.Helper()
		res, _ := admin.post("/special/logins", url.Values{"action": {"add-rule"}, "kind": {kind}, "value": {value}, "role": {role}})
		expect(t, res, code)
	}
	rule(http.StatusUnprocessableEntity, "discord.guild", "名前", "editor")
	rule(http.StatusUnprocessableEntity, "discord.guild_role", guild, "editor")
	rule(http.StatusUnprocessableEntity, "discord.anyone", "", "admin")
	rule(http.StatusUnprocessableEntity, "discord.nope", "1", "editor")
	rule(http.StatusOK, "discord.guild", guild, "editor")
	rule(http.StatusUnprocessableEntity, "discord.guild", guild, "admin") // 重複
	rule(http.StatusOK, "discord.guild_role", guild+"/"+adminRole, "admin")

	res, _ = anon.get("/auth/discord/login")
	if u, _ := url.Parse(res.Header.Get("Location")); u.Host != "discord.com" || u.Query().Get("scope") != "identify guilds guilds.members.read" || u.Query().Get("client_id") != "cid" {
		t.Errorf("authorize URL = %s", u)
	}
	mod, member, stranger := e.client(), e.client(), e.client()
	res, _ = e.oauth(mod, "discord", "mod", "?next=/wiki/a")
	expect(t, res, http.StatusSeeOther)
	if res.Header.Get("Location") != "/wiki/a" || e.role("mod") != wiki.RoleAdmin {
		t.Errorf("mod: %s %q", res.Header.Get("Location"), e.role("mod"))
	}
	res, _ = e.oauth(member, "discord", "member", "")
	expect(t, res, http.StatusSeeOther)
	res, body = e.oauth(stranger, "discord", "stranger", "")
	expect(t, res, http.StatusForbidden)
	if e.role("member") != wiki.RoleEditor || e.role("stranger") != "" || !strings.Contains(body, "権限がありません") {
		t.Errorf("roles: member %q stranger %q", e.role("member"), e.role("stranger"))
	}

	// 相手の障害は「権限が無い」と扱わない。今のログインも切らない
	e.fake.mu.Lock()
	e.fake.down = true
	e.fake.mu.Unlock()
	res, body = e.oauth(e.client(), "discord", "member", "")
	expect(t, res, http.StatusForbidden)
	if !strings.Contains(body, "通信に失敗") || strings.Contains(body, "502") {
		t.Errorf("outage message:\n%s", body)
	}
	res, _ = member.get("/account")
	expect(t, res, http.StatusOK)
	e.fake.mu.Lock()
	e.fake.down = false
	e.fake.mu.Unlock()

	// ロールを失うと次のログインで降格し、サーバーを抜けると断られて、ほかの端末も切れる
	set("mod", "900000001", true)
	res, _ = e.oauth(e.client(), "discord", "mod", "")
	expect(t, res, http.StatusSeeOther)
	if e.role("mod") != wiki.RoleEditor {
		t.Errorf("mod after losing the role = %q", e.role("mod"))
	}
	set("mod", "900000001", false)
	res, _ = e.oauth(e.client(), "discord", "mod", "")
	expect(t, res, http.StatusForbidden)
	res, _ = mod.get("/account")
	expect(t, res, http.StatusSeeOther)

	// 管理者が決めた権限は、条件より優先する。戻すこともできる
	res, _ = admin.post("/special/users", url.Values{"action": {"role"}, "name": {"mod"}, "role": {"admin"}})
	expect(t, res, http.StatusOK)
	res, _ = e.oauth(e.client(), "discord", "mod", "")
	expect(t, res, http.StatusSeeOther)
	if e.role("mod") != wiki.RoleAdmin {
		t.Errorf("manual role = %q", e.role("mod"))
	}
	res, _ = admin.post("/special/users", url.Values{"action": {"rules"}, "name": {"mod"}})
	expect(t, res, http.StatusOK)
	res, _ = e.oauth(e.client(), "discord", "mod", "")
	expect(t, res, http.StatusForbidden)

	// 編集者は設定を開けない
	for _, p := range []string{"/special/logins", "/special/webhooks"} {
		res, _ = member.get(p)
		expect(t, res, http.StatusForbidden)
		res, _ = member.post(p, url.Values{"action": {"add-rule"}, "kind": {"discord.anyone"}, "role": {"editor"}})
		expect(t, res, http.StatusForbidden)
	}
}

func TestGitHubRulesAndLinking(t *testing.T) {
	e := newAccessEnv(t)
	ctx := context.Background()
	if err := e.svc.SaveProvider(ctx, wiki.ProviderConfig{Name: "github", ClientID: "cid", Secret: "s3cret", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	for _, r := range []wiki.AccessRule{{Provider: "github", Kind: "org", Value: "azisaba", Role: wiki.RoleEditor}, {Provider: "github", Kind: "team", Value: "azisaba/ops", Role: wiki.RoleAdmin}} {
		if err := e.svc.AddAccessRule(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	for who, id := range map[string]int{"ops": 1, "invited": 2, "me": 3} {
		e.fake.files[who+" /user"] = fmt.Sprintf(`{"id":%d,"login":%q}`, id, who)
	}
	e.fake.files["ops /user/memberships/orgs/azisaba"] = `{"state":"active"}`
	e.fake.files["ops /orgs/azisaba/teams/ops/memberships/ops"] = `{"state":"active"}`
	e.fake.files["invited /user/memberships/orgs/azisaba"] = `{"state":"pending"}`
	res, _ := e.oauth(e.client(), "github", "ops", "")
	expect(t, res, http.StatusSeeOther)
	if e.role("ops") != wiki.RoleAdmin {
		t.Errorf("ops = %q", e.role("ops"))
	}
	res, _ = e.oauth(e.client(), "github", "invited", "")
	expect(t, res, http.StatusForbidden)

	// 条件に合わなくても、連携した本人は元の権限のまま入れる
	admin := e.client()
	admin.login()
	res, _ = e.oauth(admin, "github", "me", "?link=1")
	expect(t, res, http.StatusSeeOther)
	if res.Header.Get("Location") != "/account" {
		t.Errorf("link: %s", res.Header.Get("Location"))
	}
	res, _ = e.oauth(admin, "github", "ops", "?link=1") // ほかの利用者のものは結び付けられない
	expect(t, res, http.StatusConflict)
	other := e.client()
	res, _ = e.oauth(other, "github", "me", "")
	expect(t, res, http.StatusSeeOther)
	res, _ = other.get("/special/settings")
	expect(t, res, http.StatusOK)
	if e.role("admin") != wiki.RoleAdmin || e.role("me") != "" {
		t.Error("linking created another user or changed the role")
	}
	res, _ = admin.post("/account/unlink", url.Values{"provider": {"github"}})
	expect(t, res, http.StatusSeeOther)
	res, _ = e.oauth(e.client(), "github", "me", "")
	expect(t, res, http.StatusForbidden)
	// ログインしていない人の link=1 は、普通のログインとして扱う
	res, _ = e.oauth(e.client(), "github", "ops", "?link=1")
	expect(t, res, http.StatusSeeOther)
	// 唯一のログイン方法は外せない
	ops := e.client()
	e.oauth(ops, "github", "ops", "")
	res, _ = ops.post("/account/unlink", url.Values{"provider": {"github"}})
	expect(t, res, http.StatusUnprocessableEntity)
}

func TestWebhooks(t *testing.T) {
	e := newAccessEnv(t)
	ctx := context.Background()
	var mu sync.Mutex
	var got []string
	fails := 0
	hook := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		b, _ := io.ReadAll(r.Body)
		if fails > 0 {
			fails--
			w.Header().Set("Retry-After", "1.5")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		got = append(got, string(b))
		w.WriteHeader(http.StatusNoContent)
	}))
	defer hook.Close()
	n := StartNotifier(e.svc, Options{SiteTitle: "既定", BaseURL: "https://example.com/", Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	var waits []time.Duration
	n.wait = func(_ context.Context, d time.Duration) { waits = append(waits, d) }
	if err := e.svc.SaveWebhook(ctx, wiki.Webhook{Name: "x", URL: "http://example.com", Format: "json", OnUpdate: true}); err == nil {
		t.Error("http URL accepted")
	}
	if err := e.svc.SaveWebhook(ctx, wiki.Webhook{Name: "全部", URL: hook.URL + "/secret-token", Format: "discord", OnPublish: true, OnUpdate: true, OnDelete: true, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	last := func() wiki.Webhook { h, _ := e.svc.Webhooks(ctx); return h[0] }
	flush := func(want int) []string {
		t.Helper()
		e.svc.Wait()
		for i := 0; ; i++ {
			mu.Lock()
			out := got
			mu.Unlock()
			if len(out) >= want && len(n.queue) == 0 || i > 100 {
				time.Sleep(50 * time.Millisecond) // 余分に届かないことも見る
				mu.Lock()
				out, got = got, nil
				mu.Unlock()
				if len(out) != want {
					t.Fatalf("got %d notices, want %d: %v", len(out), want, out)
				}
				return out
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	save := func(slug, src string) {
		t.Helper()
		if _, err := e.svc.Save(ctx, wiki.SaveInput{Slug: slug, Source: src, Summary: "直した", UserName: "t"}); err != nil {
			t.Fatal(err)
		}
	}

	// 家のネットワークの中へは送らない。理由に URL を含めない
	save("a", "1\n")
	e.svc.Wait()
	for i := 0; i < 100 && last().LastAt.IsZero(); i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if h := last(); !strings.Contains(h.LastError, "公開されていないアドレス") || strings.Contains(h.LastError, "secret") {
		t.Errorf("last = %+v", h)
	}
	n.http = hook.Client()
	mu.Lock()
	waits, fails = nil, 1
	mu.Unlock()
	save("a", "---\ntitle: \"@everyone 題\"\n---\n2\n")
	out := flush(1)
	var d struct {
		Embeds []struct{ Title, URL, Description string }
		Allow  struct{ Parse []string } `json:"allowed_mentions"`
	}
	if err := json.Unmarshal([]byte(out[0]), &d); err != nil || d.Embeds[0].Title != "更新: @everyone 題" || d.Embeds[0].URL != "https://example.com/wiki/a" || d.Embeds[0].Description != "直した" || d.Allow.Parse == nil {
		t.Errorf("payload %v: %s", err, out[0])
	}
	if len(waits) != 1 || waits[0] != 1500*time.Millisecond || last().LastError != "" {
		t.Errorf("waits = %v, last = %+v", waits, last())
	}

	// 下書き・予約・左メニューは知らせない。公開したときに「公開」になる
	save("draft", "---\ndraft: true\n---\n秘密\n")
	save("Klados:Sidebar", "- a\n")
	soon := time.Now().Add(1500 * time.Millisecond)
	save("booked", "---\ndate: "+soon.Format(time.RFC3339)+"\n---\n秘密\n")
	flush(0)
	if err := e.svc.PublishDue(ctx); err != nil {
		t.Fatal(err)
	}
	flush(0)
	save("draft", "公開\n")
	if out = flush(1); !strings.Contains(out[0], "公開: draft") {
		t.Errorf("publishing a draft: %s", out[0])
	}
	time.Sleep(time.Until(soon) + 1100*time.Millisecond)
	for range 2 { // 二度は知らせない
		if err := e.svc.PublishDue(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if out = flush(1); !strings.Contains(out[0], "公開: booked") {
		t.Errorf("scheduled: %s", out[0])
	}
	if err := e.svc.Delete(ctx, "a", nil); err != nil {
		t.Fatal(err)
	}
	if out = flush(1); !strings.Contains(out[0], "削除: ") || strings.Contains(out[0], `"url"`) {
		t.Errorf("delete: %s", out[0])
	}

	// 画面には URL の全体を出さない
	admin := e.client()
	admin.login()
	res, body := admin.get("/special/webhooks")
	expect(t, res, http.StatusOK)
	if strings.Contains(body, "secret-token") || !strings.Contains(body, "全部") {
		t.Errorf("webhooks page:\n%s", body)
	}
	save("last", "x\n") // 終わる直前の保存も送り終える
	e.svc.Wait()
	c, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	n.Close(c)
	flush(1)
}

func TestPayloadFormats(t *testing.T) {
	v := notice{Event: "update", Title: "<!here>|題", Page: "a", URL: "https://e.com/wiki/a", User: "u", Site: "S"}
	b, _ := payload("slack", v)
	var s struct{ Text string }
	if err := json.Unmarshal(b, &s); err != nil || s.Text != "[S] 更新: <https://e.com/wiki/a|&lt;!here&gt;¦題>（u）" {
		t.Errorf("slack: %s", b)
	}
	b, _ = payload("json", v)
	if !strings.Contains(string(b), `"event":"update"`) || !strings.Contains(string(b), `"page":"a"`) {
		t.Errorf("json: %s", b)
	}
}

func TestGitHubPage(t *testing.T) {
	admin, anon, svc := newTestServer(t)
	ctx := context.Background()
	for _, m := range []string{"GET", "POST"} {
		res, _ := anon.do(m, "/special/github", url.Values{"action": {"sync"}}, nil)
		expect(t, res, http.StatusForbidden)
	}
	if _, err := svc.Save(ctx, wiki.SaveInput{Slug: "技/炎", Source: "x\n", UserName: "t"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.SaveGitHub(ctx, wiki.GitHubConfig{Repo: "me/wiki", Token: "github_pat_secret", Dir: "d", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	admin.login()
	res, body := admin.get("/special/github")
	expect(t, res, http.StatusOK)
	if strings.Contains(body, "github_pat_secret") || !strings.Contains(body, "設定済み") || !strings.Contains(body, "me/wiki") {
		t.Errorf("github page:\n%s", body)
	}
	history := "/history/" + url.PathEscape("技") + "/" + url.PathEscape("炎")
	want := "https://github.com/me/wiki/commits/main/d/content/" + url.PathEscape("技") + "/" + url.PathEscape("炎") + ".md"
	if _, body = admin.get(history); !strings.Contains(body, want) {
		t.Errorf("history has no link to GitHub:\n%s", body)
	}
	if _, body = anon.get(history); strings.Contains(body, "github.com/me/wiki") {
		t.Error("readers see the repository name")
	}
}
