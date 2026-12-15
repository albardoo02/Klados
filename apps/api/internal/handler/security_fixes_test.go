package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/klados/api/internal/config"
	"github.com/klados/api/internal/middleware"
	"github.com/klados/api/internal/model"
	"golang.org/x/crypto/bcrypt"
)

func signTestToken(t *testing.T, u model.User) string {
	t.Helper()
	s, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"sub": u.ID.String(), "exp": time.Now().Add(time.Hour).Unix(),
	}).SignedString([]byte(testJWTSecret))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// サイト閲覧トークンは固定鍵ではなく設定されたシークレットで署名され、サイト ID に束縛される
func TestSiteAccessTokenIsBoundToSecretAndSite(t *testing.T) {
	SetSiteAccessSecret("first-secret-first-secret-first-secret")
	token := GenerateSiteAccessToken("site-a", "slug-a")
	if !ValidateSiteAccessToken(token, "site-a", "slug-a") {
		t.Fatal("token should be valid for its own site")
	}
	if ValidateSiteAccessToken(token, "site-b", "slug-a") {
		t.Fatal("token must not be accepted by another site sharing the slug")
	}
	SetSiteAccessSecret("second-secret-second-secret-second")
	if ValidateSiteAccessToken(token, "site-a", "slug-a") {
		t.Fatal("token signed with an old secret must be rejected")
	}
}

// 開発用の簡易ソーシャルログインは本番では拒否される（任意メールでのなりすまし防止）
func TestMockOAuthLoginDisabledInProduction(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &AuthHandler{JWTSecret: testJWTSecret, Cfg: &config.Config{Environment: "production"}}
	r := gin.New()
	r.POST("/v1/auth/github", h.GitHubLogin)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/auth/github", strings.NewReader(`{"email":"root@example.com"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d: %s", w.Code, w.Body.String())
	}
}

func TestEditableStatus(t *testing.T) {
	for _, s := range []model.PageStatus{model.PageStatusDraft, model.PageStatusPublished, model.PageStatusPrivate} {
		if !isEditableStatus(s) {
			t.Fatalf("%s should be editable", s)
		}
	}
	for _, s := range []model.PageStatus{model.PageStatusTrashed, "bogus"} {
		if isEditableStatus(s) {
			t.Fatalf("%s must not be settable via update", s)
		}
	}
}

// 非公開サイト・パスワード保護サイトの公開済みページは、非メンバーには ID 指定でも見えない
func TestPrivateSitePagesHiddenFromNonMembers(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testDB(t)
	uniq := uuid.New().String()[:8]
	owner := model.User{Email: "o" + uniq + "@example.com", Username: "o" + uniq}
	stranger := model.User{Email: "s" + uniq + "@example.com", Username: "s" + uniq}
	db.Create(&owner)
	db.Create(&stranger)
	site := model.Site{UserID: owner.ID, Slug: "priv-" + uniq, Title: "Private"}
	db.Create(&site)
	db.Model(&site).Update("is_public", false)
	page := model.Page{SiteID: site.ID, Slug: "secret", Title: "Secret", Content: "classified", Status: model.PageStatusPublished}
	db.Create(&page)

	pageH := &PageHandler{DB: db}
	r := gin.New()
	r.Use(middleware.Auth(testJWTSecret, db))
	r.GET("/v1/pages/:id", pageH.Get)
	r.GET("/v1/sites/:id/pages", pageH.List)
	r.GET("/v1/sites/:id/search", pageH.Search)

	for _, path := range []string{
		"/v1/pages/" + page.ID.String(),
		"/v1/sites/" + site.ID.String() + "/pages",
		"/v1/sites/" + site.ID.String() + "/search?q=classified",
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+signTestToken(t, stranger))
		r.ServeHTTP(w, req)
		if w.Code != http.StatusNotFound || strings.Contains(w.Body.String(), "classified") {
			t.Fatalf("%s leaked to non-member: %d %s", path, w.Code, w.Body.String())
		}
		w = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+signTestToken(t, owner))
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("%s should be visible to owner: %d %s", path, w.Code, w.Body.String())
		}
	}
}

// 招待権限だけを持つメンバーは owner / admin や自分にない権限を付与できない
func TestMemberRoleEscalationBlocked(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testDB(t)
	uniq := uuid.New().String()[:8]
	owner := model.User{Email: "o" + uniq + "@example.com", Username: "o" + uniq}
	inviter := model.User{Email: "i" + uniq + "@example.com", Username: "i" + uniq}
	target := model.User{Email: "t" + uniq + "@example.com", Username: "t" + uniq}
	db.Create(&owner)
	db.Create(&inviter)
	db.Create(&target)
	site := model.Site{UserID: owner.ID, Slug: "mem-" + uniq, Title: "Members", IsPublic: true}
	db.Create(&site)
	db.Create(&model.SiteMember{SiteID: site.ID, UserID: inviter.ID, Role: model.RoleCustom,
		Permissions: []byte(`{"can_invite_members":true,"can_edit_pages":true}`)})

	memberH := &MemberHandler{DB: db}
	r := gin.New()
	r.Use(middleware.Auth(testJWTSecret, db))
	r.POST("/v1/sites/:id/members", memberH.Add)

	cases := map[string]int{
		`{"identifier":"` + target.Email + `","role":"owner"}`:                                        http.StatusBadRequest,
		`{"identifier":"` + target.Email + `","role":"admin"}`:                                        http.StatusForbidden,
		`{"identifier":"` + target.Email + `","role":"editor"}`:                                       http.StatusForbidden, // editor は公開・メディア権限を含む
		`{"identifier":"` + target.Email + `","role":"custom","permissions":{"can_edit_pages":true}}`: http.StatusCreated,
	}
	for body, want := range cases {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/sites/"+site.ID.String()+"/members", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+signTestToken(t, inviter))
		r.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s: expected %d, got %d: %s", body, want, w.Code, w.Body.String())
		}
	}
}

// 認証済みの編集者だけが共同編集の部屋に入り、身元はサーバー側で決まる
func TestWebSocketCollaborationFlow(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testDB(t)
	uniq := uuid.New().String()[:8]
	alice := model.User{Email: "a" + uniq + "@example.com", Username: "alice" + uniq, DisplayName: "Alice"}
	bob := model.User{Email: "b" + uniq + "@example.com", Username: "bob" + uniq, DisplayName: "Bob"}
	mallory := model.User{Email: "m" + uniq + "@example.com", Username: "mallory" + uniq}
	db.Create(&alice)
	db.Create(&bob)
	db.Create(&mallory)
	site := model.Site{UserID: alice.ID, Slug: "ws-" + uniq, Title: "WS", IsPublic: true}
	db.Create(&site)
	db.Create(&model.SiteMember{SiteID: site.ID, UserID: bob.ID, Role: model.RoleEditor})
	page := model.Page{SiteID: site.ID, Slug: "doc", Title: "Doc", Status: model.PageStatusPublished}
	db.Create(&page)

	hub := NewWSHub()
	go hub.Run()
	wsH := NewWSHandler(hub, db, testJWTSecret, nil)
	r := gin.New()
	r.GET("/v1/ws/pages/:id", wsH.HandlePageWS)
	server := httptest.NewServer(r)
	defer server.Close()
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http") + "/v1/ws/pages/" + page.ID.String()

	dial := func(u model.User) (*websocket.Conn, *http.Response, error) {
		d := websocket.Dialer{Subprotocols: []string{wsSubprotocol, signTestToken(t, u)}}
		return d.Dial(wsURL, nil)
	}

	if _, resp, err := dial(mallory); err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-member must be rejected with 403, got %+v", resp)
	}

	c1, resp, err := dial(alice)
	if err != nil {
		t.Fatalf("alice connect: %v", err)
	}
	defer c1.Close()
	if resp.Header.Get("Sec-WebSocket-Protocol") != wsSubprotocol {
		t.Fatalf("server must select the %q subprotocol", wsSubprotocol)
	}
	var msg WSMessage
	_ = c1.ReadJSON(&msg) // own join

	c2, _, err := dial(bob)
	if err != nil {
		t.Fatalf("bob connect: %v", err)
	}
	defer c2.Close()
	_ = c2.ReadJSON(&msg) // own join
	_ = c1.SetReadDeadline(time.Now().Add(2 * time.Second))
	if err := c1.ReadJSON(&msg); err != nil || msg.Type != "join" || msg.UserName != "Bob" {
		t.Fatalf("alice should see bob join: %+v %v", msg, err)
	}

	// クライアントが user_id を偽っても、サーバーが認証済みの身元で上書きする
	if err := c1.WriteJSON(map[string]any{"type": "doc_change", "content": "hello", "sender_id": "tab-1", "user_id": bob.ID.String(), "user": map[string]string{"id": "tab-1"}}); err != nil {
		t.Fatal(err)
	}
	_ = c2.SetReadDeadline(time.Now().Add(2 * time.Second))
	if err := c2.ReadJSON(&msg); err != nil {
		t.Fatalf("bob read: %v", err)
	}
	if msg.Type != "doc_change" || msg.Content != "hello" || msg.UserID != alice.ID.String() || msg.SenderID != "tab-1" || len(msg.User) == 0 {
		t.Fatalf("unexpected relayed message: %+v", msg)
	}
}

// メールアドレスでの新規登録は廃止され、410 を返す
func TestEmailRegistrationRemoved(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &AuthHandler{JWTSecret: testJWTSecret}
	r := gin.New()
	r.POST("/v1/auth/register", h.Register)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/auth/register", strings.NewReader(`{"email":"a@example.com","username":"abc","password":"password123"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusGone {
		t.Fatalf("expected 410, got %d", w.Code)
	}
}

// ログイン Cookie は HttpOnly で、メインドメイン配下ではサブドメイン共有、それ以外はホスト限定になる
func TestSessionCookieAttributes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &AuthHandler{JWTSecret: testJWTSecret}
	cases := map[string]string{
		"klados.app":       "klados.app",
		"docs.klados.app":  "klados.app",
		"wiki.example.com": "",
		"localhost:3000":   "",
		"evilklados.app":   "",
		"127.0.0.1:8080":   "",
	}
	for host, wantDomain := range cases {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/auth/login", nil)
		c.Request.Header.Set("X-Forwarded-Host", host)
		c.Request.Header.Set("X-Forwarded-Proto", "https")
		h.setSessionCookie(c, "tok", time.Hour, true)
		cookies := w.Result().Cookies()
		if len(cookies) != 1 {
			t.Fatalf("%s: expected one cookie, got %d", host, len(cookies))
		}
		ck := cookies[0]
		if ck.Name != middleware.SessionCookieName || !ck.HttpOnly || !ck.Secure || ck.SameSite != http.SameSiteLaxMode {
			t.Fatalf("%s: unexpected cookie attributes %+v", host, ck)
		}
		if ck.Domain != wantDomain {
			t.Fatalf("%s: expected domain %q, got %q", host, wantDomain, ck.Domain)
		}
	}
}

// ログアウトで HttpOnly Cookie と旧 Cookie の両方が消える
func TestLogoutClearsCookies(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &AuthHandler{JWTSecret: testJWTSecret}
	r := gin.New()
	r.POST("/v1/auth/logout", h.Logout)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/auth/logout", nil)
	req.Header.Set("X-Forwarded-Host", "docs.klados.app")
	r.ServeHTTP(w, req)
	cleared := map[string]bool{}
	for _, ck := range w.Result().Cookies() {
		if ck.MaxAge < 0 {
			cleared[ck.Name] = true
		}
	}
	if !cleared[middleware.SessionCookieName] || !cleared[middleware.LegacyTokenCookieName] {
		t.Fatalf("logout must clear both cookies, got %v", w.Header().Values("Set-Cookie"))
	}
}

// 公開 API に返す設定から OAuth クライアントシークレットが取り除かれる
func TestAuthSecretsAreRedacted(t *testing.T) {
	cfg := redactAuthConfig(model.AuthConfig{GithubClientSecret: "gh-secret", DiscordClientSecret: "dc-secret", GithubClientID: "id"})
	if cfg.GithubClientSecret != "" || cfg.DiscordClientSecret != "" || cfg.GithubClientID != "id" {
		t.Fatalf("secrets not redacted: %+v", cfg)
	}
	raw := RedactSiteSettings([]byte(`{"theme":"x","auth_config":{"github_client_id":"id","github_client_secret":"s3cr3t"}}`))
	if strings.Contains(string(raw), "s3cr3t") || !strings.Contains(string(raw), `"github_client_secret_set":true`) || !strings.Contains(string(raw), `"theme":"x"`) {
		t.Fatalf("site settings not redacted correctly: %s", raw)
	}
}

// 一般ユーザーはパスワードでログインできず、root だけが使える
func TestPasswordLoginIsRootOnly(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testDB(t)
	uniq := uuid.New().String()[:8]
	hash, _ := bcrypt.GenerateFromPassword([]byte("password123"), bcrypt.MinCost)
	hs := string(hash)
	normal := model.User{Email: "n" + uniq + "@example.com", Username: "n" + uniq, Password: &hs}
	root := model.User{Email: "r" + uniq + "@example.com", Username: "r" + uniq, Password: &hs, IsRoot: true}
	db.Create(&normal)
	db.Create(&root)

	h := &AuthHandler{DB: db, JWTSecret: testJWTSecret}
	r := gin.New()
	r.POST("/v1/auth/login", h.Login)
	login := func(email string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/auth/login", strings.NewReader(`{"email":"`+email+`","password":"password123"}`))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		return w
	}
	if w := login(normal.Email); w.Code != http.StatusForbidden {
		t.Fatalf("non-root password login must be refused, got %d", w.Code)
	}
	w := login(root.Email)
	if w.Code != http.StatusOK {
		t.Fatalf("root login failed: %d %s", w.Code, w.Body.String())
	}
	found := false
	for _, ck := range w.Result().Cookies() {
		if ck.Name == middleware.SessionCookieName && ck.HttpOnly && ck.Value != "" {
			found = true
		}
	}
	if !found {
		t.Fatal("login must set the HttpOnly session cookie")
	}
}

// 後から付与した管理者(admin)ロールは root / オーナーと同じ権限を持つ
func TestSiteAdminIsTreatedLikeRoot(t *testing.T) {
	admin := &SiteAccess{Role: model.RoleAdmin, IsMember: true}
	editor := &SiteAccess{Role: model.RoleEditor, IsMember: true}
	root := &SiteAccess{Role: model.RoleAdmin, IsRoot: true}
	if !admin.IsSiteAdmin() || !root.IsSiteAdmin() || editor.IsSiteAdmin() {
		t.Fatal("only root, owners and admins are site administrators")
	}
}

func TestLaterGrantedAdminCanManageSite(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testDB(t)
	uniq := uuid.New().String()[:8]
	owner := model.User{Email: "o" + uniq + "@example.com", Username: "o" + uniq}
	admin := model.User{Email: "a" + uniq + "@example.com", Username: "a" + uniq}
	editor := model.User{Email: "e" + uniq + "@example.com", Username: "e" + uniq}
	db.Create(&owner)
	db.Create(&admin)
	db.Create(&editor)
	site := model.Site{UserID: owner.ID, Slug: "adm-" + uniq, Title: "Admin", IsPublic: true}
	db.Create(&site)
	db.Create(&model.SiteMember{SiteID: site.ID, UserID: admin.ID, Role: model.RoleAdmin})
	db.Create(&model.SiteMember{SiteID: site.ID, UserID: editor.ID, Role: model.RoleEditor})

	access := ResolveSiteAccess(db, &site, admin.ID)
	if !access.IsSiteAdmin() || access.Permissions != RolePermissions(model.RoleOwner, nil) {
		t.Fatalf("admin must get root-equivalent permissions: %+v", access)
	}

	siteH := &SiteHandler{DB: db, JWTSecret: testJWTSecret}
	r := gin.New()
	r.Use(middleware.Auth(testJWTSecret, db))
	r.GET("/v1/sites", siteH.List)
	r.DELETE("/v1/sites/:id", siteH.Delete)
	do := func(method, path string, u model.User) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("Authorization", "Bearer "+signTestToken(t, u))
		r.ServeHTTP(w, req)
		return w
	}

	if w := do(http.MethodGet, "/v1/sites", admin); !strings.Contains(w.Body.String(), `"is_owner":true`) {
		t.Fatalf("admin should see the site as manageable: %s", w.Body.String())
	}
	if w := do(http.MethodDelete, "/v1/sites/"+site.ID.String(), editor); w.Code != http.StatusForbidden {
		t.Fatalf("editor must not delete the site, got %d", w.Code)
	}
	if w := do(http.MethodDelete, "/v1/sites/"+site.ID.String(), admin); w.Code != http.StatusOK {
		t.Fatalf("admin should delete the site like root, got %d: %s", w.Code, w.Body.String())
	}
}
