package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/klados/api/internal/config"
	"github.com/klados/api/internal/model"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

type AuthHandler struct {
	DB        *gorm.DB
	JWTSecret string
	Cfg       *config.Config
}

func (h *AuthHandler) determineIfRoot(email, username string) bool {
	rootEmail := strings.TrimSpace(os.Getenv("ROOT_EMAIL"))
	rootUsername := strings.TrimSpace(os.Getenv("ROOT_USERNAME"))

	if rootEmail != "" && strings.EqualFold(email, rootEmail) {
		return true
	}
	if rootUsername != "" && strings.EqualFold(username, rootUsername) {
		return true
	}

	// ユーザーがまだ0人の場合、最初のユーザーを自動でrootにする
	var userCount int64
	h.DB.Model(&model.User{}).Count(&userCount)
	return userCount == 0
}

type loginRequest struct {
	Email      string `json:"email" binding:"required"`
	Password   string `json:"password" binding:"required"`
	RememberMe bool   `json:"remember_me"`
}

// Register はメールアドレスでの新規登録。メール送信の仕組みがなく本人確認ができないため廃止し、
// アカウントは GitHub / Discord などのプロバイダログイン時にのみ作成する。
func (h *AuthHandler) Register(c *gin.Context) {
	c.JSON(http.StatusGone, gin.H{"error": "メールアドレスでの新規登録は廃止されました。GitHub または Discord でログインしてください。"})
}

// Login はパスワードログイン。一般ユーザーはプロバイダログインのみとし、
// パスワードは root 管理者の非常用（環境変数 ROOT_PASSWORD）に限定する。
func (h *AuthHandler) Login(c *gin.Context) {
	var req loginRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "メールアドレス/ユーザー名とパスワードを入力してください"})
		return
	}

	inputLower := strings.ToLower(strings.TrimSpace(req.Email))
	invalid := func() {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "メールアドレス/ユーザー名、またはパスワードが正しくありません"})
	}

	var user model.User
	if err := h.DB.Where("LOWER(email) = ? OR LOWER(username) = ?", inputLower, inputLower).First(&user).Error; err != nil {
		invalid()
		return
	}
	if user.Password == nil || *user.Password == "" {
		invalid()
		return
	}
	if err := bcrypt.CompareHashAndPassword([]byte(*user.Password), []byte(req.Password)); err != nil {
		invalid()
		return
	}
	// パスワードが正しい場合のみ理由を伝える（存在確認に使われないよう、照合前は同じエラーにする）
	if !user.IsRoot {
		c.JSON(http.StatusForbidden, gin.H{"error": "パスワードログインは管理者専用です。GitHub または Discord でログインしてください。"})
		return
	}

	// remember_me=true → 30日、false → 1日（ブラウザを閉じると Cookie も消える）
	ttl := 24 * time.Hour
	if req.RememberMe {
		ttl = 30 * 24 * time.Hour
	}

	token, err := h.generateToken(user.ID.String(), ttl)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to generate token"})
		return
	}
	h.setSessionCookie(c, token, ttl, req.RememberMe)

	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"token": token, "user": user, "remember_me": req.RememberMe}})
}

func (h *AuthHandler) Me(c *gin.Context) {
	userID := c.GetString("user_id")

	var user model.User
	if err := h.DB.Where("id = ?", userID).First(&user).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "user not found"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"success": true, "data": user})
}

func (h *AuthHandler) generateToken(userID string, ttl time.Duration) (string, error) {
	claims := jwt.MapClaims{
		"sub": userID,
		"iat": time.Now().Unix(),
		"exp": time.Now().Add(ttl).Unix(),
	}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(h.JWTSecret))
}

type updateProfileRequest struct {
	DisplayName string `json:"display_name"`
	AvatarURL   string `json:"avatar_url"`
}

func (h *AuthHandler) UpdateProfile(c *gin.Context) {
	userID := c.GetString("user_id")

	var user model.User
	if err := h.DB.Where("id = ?", userID).First(&user).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "user not found"})
		return
	}

	var req updateProfileRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	displayName := strings.TrimSpace(req.DisplayName)
	if utf8.RuneCountInString(displayName) > 100 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "表示名は100文字以内で入力してください"})
		return
	}
	avatarURL := strings.TrimSpace(req.AvatarURL)
	if avatarURL != "" {
		lower := strings.ToLower(avatarURL)
		isRelative := strings.HasPrefix(avatarURL, "/") && !strings.HasPrefix(avatarURL, "//")
		if len(avatarURL) > 2048 || !(isRelative || strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://")) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "アバター画像のURLが不正です"})
			return
		}
	}

	user.DisplayName = displayName
	user.AvatarURL = avatarURL

	if err := h.DB.Save(&user).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to update profile"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"success": true, "data": user})
}

type changePasswordRequest struct {
	CurrentPassword string `json:"current_password" binding:"required"`
	NewPassword     string `json:"new_password" binding:"required,min=8,max=72"`
}

func (h *AuthHandler) ChangePassword(c *gin.Context) {
	userID := c.GetString("user_id")

	var user model.User
	if err := h.DB.Where("id = ?", userID).First(&user).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "user not found"})
		return
	}

	var req changePasswordRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	// パスワードログインは root 専用のため、パスワードの設定・変更も root に限る
	if !user.IsRoot {
		c.JSON(http.StatusForbidden, gin.H{"error": "パスワードは管理者のみ設定できます"})
		return
	}
	if user.Password != nil && *user.Password != "" {
		if err := bcrypt.CompareHashAndPassword([]byte(*user.Password), []byte(req.CurrentPassword)); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "現在のパスワードが正しくありません"})
			return
		}
	}

	hashed, err := bcrypt.GenerateFromPassword([]byte(req.NewPassword), bcrypt.DefaultCost)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "パスワードのハッシュ化に失敗しました"})
		return
	}

	passStr := string(hashed)
	user.Password = &passStr

	if err := h.DB.Save(&user).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "パスワードの保存に失敗しました"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"success": true, "message": "パスワードを変更しました"})
}

// ワンクリック簡単ログイン (Demo / Guest Account)
func (h *AuthHandler) DemoLogin(c *gin.Context) {
	authConfig := h.getOrCreateAuthConfig()
	if !authConfig.EnableDemoLogin {
		c.JSON(http.StatusForbidden, gin.H{"error": "デモログインは無効化されています。"})
		return
	}

	var user model.User
	demoEmail := "demo@klados.app"

	// 本番環境では誰でも使えるデモアカウントに root 権限を与えない（全サイト・認証設定の乗っ取りになる）
	demoIsRoot := !h.isProduction()

	if err := h.DB.Where("email = ?", demoEmail).First(&user).Error; err != nil {
		// デモユーザー作成。パスワードは設定しない（固定パスワードだとデモ無効化後もログインできてしまう）
		user = model.User{
			Email:         demoEmail,
			Username:      "demo_user",
			DisplayName:   "デモ体験ユーザー",
			IsRoot:        demoIsRoot, // 開発環境ではroot操作を試せる
			EmailVerified: true,
			Plan:          model.PlanFree,
		}
		if err := h.DB.Create(&user).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "デモユーザーの作成に失敗しました"})
			return
		}

		// デモ用の初期サイトとサンプルページをシード
		site := model.Site{
			UserID:      user.ID,
			Slug:        "demo-site",
			Title:       "Klados デモサイト",
			Description: "Kladosの全機能（Markdownエディタ・目次・コードブロック・数式）を体験できるデモサイトです",
			Theme:       "minimal",
			IsPublic:    true,
		}
		if err := h.DB.Create(&site).Error; err == nil {
			content := `# ようこそ Klados へ！

Klados は、現代的な開発者やライターのために設計された **次世代 Markdown ウェブサイト構築プラットフォーム** です。

---

## 主な機能のハイライト

### 1. リアルタイム・マークダウンプレビュー & コード補完
左側で書いた Markdown が、右側に即座にレンダリングされます。

### 2. 数式表示 (KaTeX)
インライン数式 $E = mc^2$ やブロック数式に対応しています：

$$\int_{0}^{\infty} e^{-x^2} dx = \frac{\sqrt{\pi}}{2}$$

### 3. ソースコードのシンタックスハイライト
` + "```typescript" + `
interface User {
  id: string;
  name: string;
  role: 'admin' | 'editor';
}

console.log("Hello, Klados!");
` + "```" + `

### 4. テーブル描画
| 機能 | Klados | 従来のWiki |
| --- | --- | --- |
| サイト数 | **無制限** | 制限あり |
| ページ数 | **無制限** | 制限あり |
| カスタムドメイン | **対応** | 要設定 |
| リアルタイム共同編集 | **標準搭載** | プラグイン依存 |

---
*上部のエディタやサイト設定から、自由に編集・プレビューをお試しください！*
`
			page := model.Page{
				SiteID:  site.ID,
				Slug:    "home",
				Title:   "ようこそ Klados へ！",
				Content: content,
				Status:  model.PageStatusPublished,
			}
			h.DB.Create(&page)
		}
	} else {
		if user.IsRoot != demoIsRoot {
			user.IsRoot = demoIsRoot
			h.DB.Model(&user).Update("is_root", demoIsRoot)
		}
		if user.Password != nil {
			// 旧バージョンが設定した既知のパスワード (demo12345) を無効化する
			user.Password = nil
			h.DB.Model(&user).Update("password", nil)
		}
	}

	token, err := h.generateToken(user.ID.String(), 30*24*time.Hour)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to generate token"})
		return
	}
	h.setSessionCookie(c, token, 30*24*time.Hour, true)

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"token": token,
			"user":  user,
		},
	})
}

func (h *AuthHandler) getGithubCredentials() (clientID, clientSecret string) {
	if h.Cfg != nil {
		clientID = h.Cfg.GithubClientID
		clientSecret = h.Cfg.GithubClientSecret
	}
	if clientID == "" || clientSecret == "" {
		cfg := h.getOrCreateAuthConfig()
		if clientID == "" {
			clientID = cfg.GithubClientID
		}
		if clientSecret == "" {
			clientSecret = cfg.GithubClientSecret
		}
	}
	return strings.TrimSpace(clientID), strings.TrimSpace(clientSecret)
}

func (h *AuthHandler) getDiscordCredentials() (clientID, clientSecret string) {
	if h.Cfg != nil {
		clientID = h.Cfg.DiscordClientID
		clientSecret = h.Cfg.DiscordClientSecret
	}
	if clientID == "" || clientSecret == "" {
		cfg := h.getOrCreateAuthConfig()
		if clientID == "" {
			clientID = cfg.DiscordClientID
		}
		if clientSecret == "" {
			clientSecret = cfg.DiscordClientSecret
		}
	}
	return strings.TrimSpace(clientID), strings.TrimSpace(clientSecret)
}

// GET /v1/auth/:provider/url?redirect_uri=...
func (h *AuthHandler) GetOAuthURL(c *gin.Context) {
	provider := strings.ToLower(c.Param("provider"))
	redirectURI := c.Query("redirect_uri")
	state := c.DefaultQuery("state", uuid.New().String())

	authConfig := h.getOrCreateAuthConfig()

	switch provider {
	case "github":
		if !authConfig.EnableGithubLogin {
			c.JSON(http.StatusForbidden, gin.H{"error": "GitHubログインは無効化されています。"})
			return
		}
		clientID, _ := h.getGithubCredentials()
		if clientID == "" {
			c.JSON(http.StatusBadRequest, gin.H{
				"error": "GitHub OAuth の Client ID が設定されていません。管理画面（認証設定）または環境変数 GITHUB_CLIENT_ID を設定してください。",
			})
			return
		}
		authURL := fmt.Sprintf(
			"https://github.com/login/oauth/authorize?client_id=%s&redirect_uri=%s&scope=%s&state=%s",
			url.QueryEscape(clientID),
			url.QueryEscape(redirectURI),
			url.QueryEscape("read:user user:email read:org"),
			url.QueryEscape(state),
		)
		c.JSON(http.StatusOK, gin.H{
			"success": true,
			"data": gin.H{
				"url": authURL,
			},
		})

	case "discord":
		if !authConfig.EnableDiscordLogin {
			c.JSON(http.StatusForbidden, gin.H{"error": "Discordログインは無効化されています。"})
			return
		}
		clientID, _ := h.getDiscordCredentials()
		if clientID == "" {
			c.JSON(http.StatusBadRequest, gin.H{
				"error": "Discord OAuth の Client ID が設定されていません。管理画面（認証設定）または環境変数 DISCORD_CLIENT_ID を設定してください。",
			})
			return
		}
		authURL := fmt.Sprintf(
			"https://discord.com/api/oauth2/authorize?client_id=%s&redirect_uri=%s&response_type=code&scope=%s&state=%s",
			url.QueryEscape(clientID),
			url.QueryEscape(redirectURI),
			url.QueryEscape("identify email guilds"),
			url.QueryEscape(state),
		)
		c.JSON(http.StatusOK, gin.H{
			"success": true,
			"data": gin.H{
				"url": authURL,
			},
		})

	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("未対応のOAuthプロバイダーです: %s", provider)})
	}
}

type oauthCallbackRequest struct {
	Provider    string `json:"provider" binding:"required"`
	Code        string `json:"code" binding:"required"`
	RedirectURI string `json:"redirect_uri"`
	ReturnTo    string `json:"return_to"`
}

// POST /v1/auth/oauth/callback
func (h *AuthHandler) OAuthCallback(c *gin.Context) {
	var req oauthCallbackRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "リクエスト形式が不正です"})
		return
	}

	provider := strings.ToLower(req.Provider)
	authConfig := h.getOrCreateAuthConfig()

	var (
		providerID  string
		email       string
		username    string
		displayName string
		avatarURL   string
		orgs        []string
		guilds      []DiscordGuildInfo
	)

	switch provider {
	case "github":
		if !authConfig.EnableGithubLogin {
			c.JSON(http.StatusForbidden, gin.H{"error": "GitHubログインは無効化されています。"})
			return
		}
		clientID, clientSecret := h.getGithubCredentials()
		if clientID == "" || clientSecret == "" {
			c.JSON(http.StatusBadRequest, gin.H{
				"error": "GitHub OAuth の Client ID または Client Secret が設定されていません。管理画面（認証設定）または環境変数を設定してください。",
			})
			return
		}

		pID, em, un, dn, av, ogs, err := h.exchangeGitHubCode(c.Request.Context(), req.Code, req.RedirectURI, clientID, clientSecret)
		if err != nil {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "GitHub認証に失敗しました: " + err.Error()})
			return
		}
		providerID = pID
		email = em
		username = un
		displayName = dn
		avatarURL = av
		orgs = ogs

	case "discord":
		if !authConfig.EnableDiscordLogin {
			c.JSON(http.StatusForbidden, gin.H{"error": "Discordログインは無効化されています。"})
			return
		}
		clientID, clientSecret := h.getDiscordCredentials()
		if clientID == "" || clientSecret == "" {
			c.JSON(http.StatusBadRequest, gin.H{
				"error": "Discord OAuth の Client ID または Client Secret が設定されていません。管理画面（認証設定）または環境変数を設定してください。",
			})
			return
		}

		pID, em, un, dn, av, glds, err := h.exchangeDiscordCode(c.Request.Context(), req.Code, req.RedirectURI, clientID, clientSecret)
		if err != nil {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "Discord認証に失敗しました: " + err.Error()})
			return
		}
		providerID = pID
		email = em
		username = un
		displayName = dn
		avatarURL = av
		guilds = glds

	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "未対応のプロバイダーです: " + provider})
		return
	}

	h.completeOAuthLogin(c, provider, providerID, email, username, displayName, avatarURL, orgs, guilds, req.ReturnTo)
}

func (h *AuthHandler) exchangeGitHubCode(ctx context.Context, code, redirectURI, clientID, clientSecret string) (
	providerID, email, username, displayName, avatarURL string,
	orgs []string,
	err error,
) {
	client := &http.Client{Timeout: 10 * time.Second}

	form := url.Values{}
	form.Set("client_id", clientID)
	form.Set("client_secret", clientSecret)
	form.Set("code", code)
	if redirectURI != "" {
		form.Set("redirect_uri", redirectURI)
	}

	tokenReq, err := http.NewRequestWithContext(ctx, "POST", "https://github.com/login/oauth/access_token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", "", "", "", "", nil, err
	}
	tokenReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	tokenReq.Header.Set("Accept", "application/json")

	tokenResp, err := client.Do(tokenReq)
	if err != nil {
		return "", "", "", "", "", nil, fmt.Errorf("トークン取得通信エラー: %w", err)
	}
	defer tokenResp.Body.Close()

	var tokenData struct {
		AccessToken      string `json:"access_token"`
		TokenType        string `json:"token_type"`
		Scope            string `json:"scope"`
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
	}
	if err := json.NewDecoder(tokenResp.Body).Decode(&tokenData); err != nil {
		return "", "", "", "", "", nil, fmt.Errorf("トークン解析エラー: %w", err)
	}
	if tokenData.AccessToken == "" {
		errMsg := tokenData.ErrorDescription
		if errMsg == "" {
			errMsg = tokenData.Error
		}
		if errMsg == "" {
			errMsg = "access_token が取得できませんでした"
		}
		return "", "", "", "", "", nil, errors.New(errMsg)
	}

	// ユーザー情報取得
	userReq, _ := http.NewRequestWithContext(ctx, "GET", "https://api.github.com/user", nil)
	userReq.Header.Set("Authorization", "Bearer "+tokenData.AccessToken)
	userReq.Header.Set("User-Agent", "Klados-CMS")
	userReq.Header.Set("Accept", "application/vnd.github.v3+json")

	userResp, err := client.Do(userReq)
	if err != nil {
		return "", "", "", "", "", nil, fmt.Errorf("ユーザー情報取得通信エラー: %w", err)
	}
	defer userResp.Body.Close()

	var ghUser struct {
		ID        int64  `json:"id"`
		Login     string `json:"login"`
		Name      string `json:"name"`
		Email     string `json:"email"`
		AvatarURL string `json:"avatar_url"`
	}
	if err := json.NewDecoder(userResp.Body).Decode(&ghUser); err != nil {
		return "", "", "", "", "", nil, fmt.Errorf("ユーザー情報解析エラー: %w", err)
	}

	providerID = strconv.FormatInt(ghUser.ID, 10)
	username = ghUser.Login
	displayName = ghUser.Name
	if displayName == "" {
		displayName = ghUser.Login
	}
	avatarURL = ghUser.AvatarURL
	email = ghUser.Email

	// メールアドレスが非公開の場合、メール一覧APIからプライマリメールを取得
	if email == "" {
		emailReq, _ := http.NewRequestWithContext(ctx, "GET", "https://api.github.com/user/emails", nil)
		emailReq.Header.Set("Authorization", "Bearer "+tokenData.AccessToken)
		emailReq.Header.Set("User-Agent", "Klados-CMS")
		emailReq.Header.Set("Accept", "application/vnd.github.v3+json")

		if emailResp, err := client.Do(emailReq); err == nil {
			defer emailResp.Body.Close()
			var emails []struct {
				Email    string `json:"email"`
				Primary  bool   `json:"primary"`
				Verified bool   `json:"verified"`
			}
			if json.NewDecoder(emailResp.Body).Decode(&emails) == nil {
				for _, em := range emails {
					if em.Primary && em.Verified {
						email = em.Email
						break
					}
				}
				// 未確認のメールアドレスは既存アカウントとの紐付けに使えないため採用しない
			}
		}
	}
	if email == "" {
		email = fmt.Sprintf("%s@users.noreply.github.com", ghUser.Login)
	}

	// 所属Organization一覧取得（ルーティングルール照合用）
	// 1. GET /user/orgs (公開またはサードパーティ許可済みの組織一覧)
	orgsReq, _ := http.NewRequestWithContext(ctx, "GET", "https://api.github.com/user/orgs?per_page=100", nil)
	orgsReq.Header.Set("Authorization", "Bearer "+tokenData.AccessToken)
	orgsReq.Header.Set("User-Agent", "Klados-CMS")
	orgsReq.Header.Set("Accept", "application/vnd.github.v3+json")

	if orgsResp, err := client.Do(orgsReq); err == nil {
		defer orgsResp.Body.Close()
		var ghOrgs []struct {
			Login string `json:"login"`
		}
		if json.NewDecoder(orgsResp.Body).Decode(&ghOrgs) == nil {
			for _, o := range ghOrgs {
				if o.Login != "" {
					orgs = append(orgs, o.Login)
				}
			}
		}
	}

	// 2. GET /user/memberships/orgs (非公開メンバーシップを含む所属組織一覧)
	membershipsReq, _ := http.NewRequestWithContext(ctx, "GET", "https://api.github.com/user/memberships/orgs?state=active&per_page=100", nil)
	membershipsReq.Header.Set("Authorization", "Bearer "+tokenData.AccessToken)
	membershipsReq.Header.Set("User-Agent", "Klados-CMS")
	membershipsReq.Header.Set("Accept", "application/vnd.github.v3+json")
	if memResp, err := client.Do(membershipsReq); err == nil {
		defer memResp.Body.Close()
		var memberships []struct {
			State        string `json:"state"`
			Organization struct {
				Login string `json:"login"`
			} `json:"organization"`
		}
		if json.NewDecoder(memResp.Body).Decode(&memberships) == nil {
			for _, m := range memberships {
				if m.Organization.Login != "" {
					alreadyExists := false
					for _, o := range orgs {
						if strings.EqualFold(o, m.Organization.Login) {
							alreadyExists = true
							break
						}
					}
					if !alreadyExists {
						orgs = append(orgs, m.Organization.Login)
					}
				}
			}
		}
	}

	// 3. ルールに登録されているGitHub Organizationについて直接メンバーシップを照合
	// (組織のサードパーティアクセス制限等により一覧APIから隠蔽されている場合の救済)
	if h.DB != nil {
		var orgRules []model.AuthRoutingRule
		h.DB.Where("enabled = ? AND rule_type = ?", true, "github_org").Find(&orgRules)
		for _, r := range orgRules {
			targetOrg := strings.TrimSpace(r.MatchValue)
			if targetOrg == "" {
				continue
			}
			alreadyFound := false
			for _, o := range orgs {
				if strings.EqualFold(o, targetOrg) {
					alreadyFound = true
					break
				}
			}
			if alreadyFound {
				continue
			}

			directReq, _ := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("https://api.github.com/user/memberships/orgs/%s", url.PathEscape(targetOrg)), nil)
			directReq.Header.Set("Authorization", "Bearer "+tokenData.AccessToken)
			directReq.Header.Set("User-Agent", "Klados-CMS")
			directReq.Header.Set("Accept", "application/vnd.github.v3+json")
			if dResp, err := client.Do(directReq); err == nil {
				defer dResp.Body.Close()
				if dResp.StatusCode == http.StatusOK {
					var mem struct {
						State string `json:"state"`
					}
					if json.NewDecoder(dResp.Body).Decode(&mem) == nil && (mem.State == "active" || mem.State == "") {
						orgs = append(orgs, targetOrg)
					}
				}
			}
		}
	}

	log.Printf("[OAuth:GitHub] User '%s' (%s). Detected orgs from GitHub: %v", ghUser.Login, email, orgs)

	return providerID, email, username, displayName, avatarURL, orgs, nil
}

func (h *AuthHandler) exchangeDiscordCode(ctx context.Context, code, redirectURI, clientID, clientSecret string) (
	providerID, email, username, displayName, avatarURL string,
	guilds []DiscordGuildInfo,
	err error,
) {
	client := &http.Client{Timeout: 10 * time.Second}

	form := url.Values{}
	form.Set("client_id", clientID)
	form.Set("client_secret", clientSecret)
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	if redirectURI != "" {
		form.Set("redirect_uri", redirectURI)
	}

	tokenReq, err := http.NewRequestWithContext(ctx, "POST", "https://discord.com/api/oauth2/token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", "", "", "", "", nil, err
	}
	tokenReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	tokenReq.Header.Set("Accept", "application/json")

	tokenResp, err := client.Do(tokenReq)
	if err != nil {
		return "", "", "", "", "", nil, fmt.Errorf("トークン取得通信エラー: %w", err)
	}
	defer tokenResp.Body.Close()

	var tokenData struct {
		AccessToken      string `json:"access_token"`
		TokenType        string `json:"token_type"`
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
	}
	if err := json.NewDecoder(tokenResp.Body).Decode(&tokenData); err != nil {
		return "", "", "", "", "", nil, fmt.Errorf("トークン解析エラー: %w", err)
	}
	if tokenData.AccessToken == "" {
		errMsg := tokenData.ErrorDescription
		if errMsg == "" {
			errMsg = tokenData.Error
		}
		if errMsg == "" {
			errMsg = "access_token が取得できませんでした"
		}
		return "", "", "", "", "", nil, errors.New(errMsg)
	}

	// ユーザー情報取得
	userReq, _ := http.NewRequestWithContext(ctx, "GET", "https://discord.com/api/users/@me", nil)
	userReq.Header.Set("Authorization", "Bearer "+tokenData.AccessToken)
	userReq.Header.Set("User-Agent", "Klados-CMS")

	userResp, err := client.Do(userReq)
	if err != nil {
		return "", "", "", "", "", nil, fmt.Errorf("ユーザー情報取得通信エラー: %w", err)
	}
	defer userResp.Body.Close()

	var dcUser struct {
		ID         string `json:"id"`
		Username   string `json:"username"`
		GlobalName string `json:"global_name"`
		Email      string `json:"email"`
		Avatar     string `json:"avatar"`
		Verified   bool   `json:"verified"`
	}
	if err := json.NewDecoder(userResp.Body).Decode(&dcUser); err != nil {
		return "", "", "", "", "", nil, fmt.Errorf("ユーザー情報解析エラー: %w", err)
	}

	providerID = dcUser.ID
	username = dcUser.Username
	displayName = dcUser.GlobalName
	if displayName == "" {
		displayName = dcUser.Username
	}
	if dcUser.Avatar != "" {
		avatarURL = fmt.Sprintf("https://cdn.discordapp.com/avatars/%s/%s.png", dcUser.ID, dcUser.Avatar)
	}
	// 未確認のメールアドレスは信用しない（同じメールの既存アカウントに紐付けられて乗っ取られるため）
	email = dcUser.Email
	if email == "" || !dcUser.Verified {
		email = fmt.Sprintf("%s@discord.user", dcUser.ID)
	}

	// 所属Guild一覧取得（ルーティングルール照合用）
	guildsReq, _ := http.NewRequestWithContext(ctx, "GET", "https://discord.com/api/users/@me/guilds", nil)
	guildsReq.Header.Set("Authorization", "Bearer "+tokenData.AccessToken)
	guildsReq.Header.Set("User-Agent", "Klados-CMS")

	if guildsResp, err := client.Do(guildsReq); err == nil {
		defer guildsResp.Body.Close()
		if guildsResp.StatusCode == http.StatusOK {
			var dcGuilds []struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			}
			if json.NewDecoder(guildsResp.Body).Decode(&dcGuilds) == nil {
				for _, g := range dcGuilds {
					guilds = append(guilds, DiscordGuildInfo{
						ID:   g.ID,
						Name: g.Name,
					})
				}
			}
		} else {
			log.Printf("[OAuth:Discord] Failed to fetch guilds for user '%s', status: %d", dcUser.Username, guildsResp.StatusCode)
		}
	} else {
		log.Printf("[OAuth:Discord] Error fetching guilds for user '%s': %v", dcUser.Username, err)
	}

	log.Printf("[OAuth:Discord] User '%s' (%s). Detected guilds from Discord: %d guilds", dcUser.Username, email, len(guilds))

	return providerID, email, username, displayName, avatarURL, guilds, nil
}

func (h *AuthHandler) isAllowedRelayDomain(targetHost string) bool {
	targetHost = strings.ToLower(strings.TrimSpace(targetHost))
	if targetHost == "" {
		return false
	}
	if colonIdx := strings.Index(targetHost, ":"); colonIdx != -1 {
		targetHost = targetHost[:colonIdx]
	}

	// 1. メインドメイン一覧に含まれているか
	cfg := h.getOrCreateAuthConfig()
	mainDomains := []string{"klados.app", "localhost", "127.0.0.1"}
	if envMD := strings.TrimSpace(os.Getenv("MAIN_DOMAIN")); envMD != "" {
		for _, d := range strings.Split(envMD, ",") {
			d = strings.ToLower(strings.TrimSpace(d))
			if d != "" {
				mainDomains = append(mainDomains, d)
			}
		}
	}
	if cfg.MainDomains != "" {
		for _, d := range strings.Split(cfg.MainDomains, ",") {
			d = strings.ToLower(strings.TrimSpace(d))
			if d != "" {
				mainDomains = append(mainDomains, d)
			}
		}
	}
	for _, md := range mainDomains {
		if targetHost == md {
			return true
		}
	}

	// Cloudflare Tunnel ドメインも許可
	if strings.HasSuffix(targetHost, ".trycloudflare.com") {
		return true
	}

	// 2. 登録済みサイトの custom_domain に一致するか
	var count int64
	if err := h.DB.Model(&model.Site{}).Where("LOWER(custom_domain) = ?", targetHost).Count(&count).Error; err == nil && count > 0 {
		return true
	}

	return false
}

func (h *AuthHandler) completeOAuthLogin(
	c *gin.Context,
	provider, providerID, email, username, displayName, avatarURL string,
	orgs []string,
	guilds []DiscordGuildInfo,
	returnTo string,
) {
	authConfig := h.getOrCreateAuthConfig()

	// root管理者判定（環境変数 ROOT_EMAIL / ROOT_USERNAME または既存ユーザーの IsRoot）
	isRoot := h.determineIfRoot(email, username)
	if !isRoot && h.DB != nil {
		var existingUser model.User
		if h.DB.Where("email = ? OR username = ?", email, username).First(&existingUser).Error == nil && existingUser.IsRoot {
			isRoot = true
		}
	}

	// 1. ドメインホワイトリスト制限チェック (AllowedDomains) - rootは免除
	if authConfig.AllowedDomains != "" && !isRoot {
		emailLower := strings.ToLower(strings.TrimSpace(email))
		emailDomain := ""
		if atIdx := strings.LastIndex(emailLower, "@"); atIdx != -1 {
			emailDomain = emailLower[atIdx:]
		}
		domains := strings.Split(authConfig.AllowedDomains, ",")
		domainAllowed := false
		for _, d := range domains {
			d = strings.TrimSpace(strings.ToLower(d))
			if !strings.HasPrefix(d, "@") {
				d = "@" + d
			}
			if emailDomain == d {
				domainAllowed = true
				break
			}
		}
		if !domainAllowed {
			log.Printf("[OAuth:Denied] Email domain '%s' not allowed for user '%s' (allowed: %s)", emailDomain, email, authConfig.AllowedDomains)
			c.JSON(http.StatusForbidden, gin.H{
				"error": fmt.Sprintf("このメールドメイン（%s）からのログインは許可されていません。", emailDomain),
			})
			return
		}
	}

	// 2. 事前振り分けテスト（ホワイトリスト制限チェック用）
	matchCtx := OAuthMatchContext{
		Provider: provider,
		Orgs:     orgs,
		Guilds:   guilds,
		Email:    email,
	}
	dummyUser := &model.User{Email: email}
	preMatches, _ := h.applyRoutingRulesContext(dummyUser, matchCtx, false)

	// root管理者は RestrictToRules によるログイン拒絶を受けない
	if authConfig.RestrictToRules && !isRoot {
		var activeRuleCount int64
		h.DB.Model(&model.AuthRoutingRule{}).Where("enabled = ?", true).Count(&activeRuleCount)
		if activeRuleCount > 0 && len(preMatches) == 0 {
			log.Printf("[OAuth:Denied] User '%s' (%s) does not match any active routing rule. Detected orgs: %v, guilds: %v", username, email, orgs, guilds)
			orgStr := "なし"
			if len(orgs) > 0 {
				orgStr = strings.Join(orgs, ", ")
			}
			c.JSON(http.StatusForbidden, gin.H{
				"error": fmt.Sprintf("許可された組織（GitHub/Discord）または承認済みメールドメインのユーザーのみログインできます。(GitHub検出組織: [%s])\nGitHub側で組織アクセス権限（Grant）が付与されているかご確認ください。", orgStr),
			})
			return
		}
	}

	// 3. ユーザー検索（OAuthAccount または Email）
	var user model.User
	var oauthAcc model.OAuthAccount
	err := h.DB.Where("provider = ? AND provider_id = ?", provider, providerID).First(&oauthAcc).Error
	if err == nil {
		h.DB.Where("id = ?", oauthAcc.UserID).First(&user)
	} else {
		err = h.DB.Where("email = ?", email).First(&user).Error
		if err == nil {
			newAcc := model.OAuthAccount{
				UserID:     user.ID,
				Provider:   provider,
				ProviderID: providerID,
			}
			h.DB.Create(&newAcc)
		}
	}

	if user.ID == uuid.Nil {
		cleanUsername := strings.ToLower(strings.ReplaceAll(username, " ", "_"))
		cleanUsername = strings.Map(func(r rune) rune {
			if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
				return r
			}
			return -1
		}, cleanUsername)
		if len(cleanUsername) < 3 {
			cleanUsername = fmt.Sprintf("user_%s", uuid.New().String()[:6])
		}
		var existingUser model.User
		if h.DB.Where("username = ?", cleanUsername).First(&existingUser).Error == nil {
			cleanUsername = fmt.Sprintf("%s_%s", cleanUsername, uuid.New().String()[:4])
		}

		isRoot := h.determineIfRoot(email, cleanUsername)
		user = model.User{
			Email:         email,
			Username:      cleanUsername,
			DisplayName:   displayName,
			AvatarURL:     avatarURL,
			IsRoot:        isRoot,
			EmailVerified: true,
			Plan:          model.PlanFree,
		}
		if err := h.DB.Create(&user).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "OAuthユーザーの登録に失敗しました: " + err.Error()})
			return
		}

		newAcc := model.OAuthAccount{
			UserID:     user.ID,
			Provider:   provider,
			ProviderID: providerID,
		}
		h.DB.Create(&newAcc)
	} else {
		if !user.IsRoot && h.determineIfRoot(user.Email, user.Username) {
			user.IsRoot = true
			h.DB.Model(&user).Update("is_root", true)
		}
		if !user.EmailVerified {
			user.EmailVerified = true
			h.DB.Model(&user).Update("email_verified", true)
		}
		if avatarURL != "" && user.AvatarURL == "" {
			user.AvatarURL = avatarURL
			h.DB.Model(&user).Update("avatar_url", avatarURL)
		}
		if displayName != "" && user.DisplayName == "" {
			user.DisplayName = displayName
			h.DB.Model(&user).Update("display_name", displayName)
		}
	}

	// 4. 自動振り分けルールの永続実行
	appliedRules, _ := h.applyRoutingRulesContext(&user, matchCtx, true)

	// 5. JWTトークン発行
	token, err := h.generateToken(user.ID.String(), 30*24*time.Hour)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "トークンの生成に失敗しました"})
		return
	}
	h.setSessionCookie(c, token, 30*24*time.Hour, true)

	respData := gin.H{
		"token":           token,
		"user":            user,
		"routing_matches": appliedRules,
	}

	// 6. 集中型OAuthリレー判定 (Cross-Domain Relay)
	if returnTo = strings.TrimSpace(returnTo); returnTo != "" {
		if parsedURL, err := url.Parse(returnTo); err == nil && parsedURL.Host != "" {
			targetHost := strings.ToLower(parsedURL.Hostname())
			reqHost := strings.ToLower(c.Request.Host)
			if colonIdx := strings.Index(reqHost, ":"); colonIdx != -1 {
				reqHost = reqHost[:colonIdx]
			}

			// リクエスト元（ブローカー）と異なるドメインへのリレーが必要な場合
			if targetHost != reqHost && targetHost != "localhost" && targetHost != "127.0.0.1" {
				if h.isAllowedRelayDomain(targetHost) {
					ticket := model.OAuthRelayTicket{
						ID:           uuid.New(),
						UserID:       user.ID,
						TargetDomain: targetHost,
						Token:        token,
						ExpiresAt:    time.Now().Add(60 * time.Second),
					}
					if err := h.DB.Create(&ticket).Error; err == nil {
						relayURL := url.URL{
							Scheme: parsedURL.Scheme,
							Host:   parsedURL.Host,
							Path:   "/auth/callback",
							RawQuery: url.Values{
								"ticket":    []string{ticket.ID.String()},
								"return_to": []string{returnTo},
							}.Encode(),
						}
						respData["relay_ticket"] = ticket.ID.String()
						respData["relay_target"] = relayURL.String()
					}
				}
			}
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    respData,
	})
}

type relayExchangeRequest struct {
	Ticket string `json:"ticket" binding:"required"`
}

// POST /v1/auth/oauth/relay-exchange
func (h *AuthHandler) RelayExchange(c *gin.Context) {
	var req relayExchangeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "リクエスト形式が不正です"})
		return
	}

	ticketID, err := uuid.Parse(strings.TrimSpace(req.Ticket))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "無効なチケットIDです"})
		return
	}

	var ticket model.OAuthRelayTicket
	if err := h.DB.Where("id = ? AND expires_at > ?", ticketID, time.Now()).First(&ticket).Error; err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "リレーチケットが無効または有効期限切れ（60秒超過）です。再度ログインをお試しください。"})
		return
	}

	// 使用済みチケットの即時破棄 (使い捨て・リプレイ攻撃防止)
	h.DB.Delete(&ticket)

	var user model.User
	if err := h.DB.Where("id = ?", ticket.UserID).First(&user).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "ユーザーが見つかりません"})
		return
	}

	// リレー先（独自ドメイン）でもログイン状態を HttpOnly Cookie で保持する
	h.setSessionCookie(c, ticket.Token, 30*24*time.Hour, true)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"token": ticket.Token,
			"user":  user,
		},
	})
}

// 後方互換性およびテスト用の直接ログインハンドラー
type oauthLoginRequest struct {
	Provider  string   `json:"provider"`
	Email     string   `json:"email"`
	Name      string   `json:"name"`
	AvatarURL string   `json:"avatar_url"`
	Token     string   `json:"token"`
	Org       string   `json:"org"`
	GuildID   string   `json:"guild_id"`
	GuildName string   `json:"guild_name"`
	Roles     []string `json:"roles"`
}

func (h *AuthHandler) GoogleLogin(c *gin.Context) {
	var req oauthLoginRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "リクエスト形式が不正です"})
		return
	}
	if req.Email == "" {
		req.Email = "google.user@example.com"
	}
	if req.Name == "" {
		req.Name = "Google ユーザー"
	}
	req.Provider = "google"
	h.handleOAuthUser(c, req)
}

func (h *AuthHandler) GitHubLogin(c *gin.Context) {
	var req oauthLoginRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "リクエスト形式が不正です"})
		return
	}
	if req.Email == "" {
		req.Email = "github.user@example.com"
	}
	if req.Name == "" {
		req.Name = "GitHub ユーザー"
	}
	req.Provider = "github"
	h.handleOAuthUser(c, req)
}

func (h *AuthHandler) DiscordLogin(c *gin.Context) {
	var req oauthLoginRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "リクエスト形式が不正です"})
		return
	}
	if req.Email == "" {
		req.Email = "discord.user@example.com"
	}
	if req.Name == "" {
		req.Name = "Discord ユーザー"
	}
	req.Provider = "discord"
	h.handleOAuthUser(c, req)
}

// isProduction は本番環境で動作しているかを返す
func (h *AuthHandler) isProduction() bool {
	return h.Cfg != nil && h.Cfg.Environment == "production"
}

// handleOAuthUser は開発用の簡易（モック）ソーシャルログイン。
// リクエストのメールアドレスをそのまま信用するため、本番で有効だと任意アカウント（root 含む）の
// 乗っ取りや、所属組織の自己申告による振り分けルール回避ができてしまう。開発環境限定とする。
func (h *AuthHandler) handleOAuthUser(c *gin.Context, req oauthLoginRequest) {
	if h.isProduction() {
		c.JSON(http.StatusForbidden, gin.H{"error": "この簡易ログインは本番環境では利用できません。OAuth 認証をご利用ください。"})
		return
	}
	var orgs []string
	if req.Org != "" {
		orgs = []string{req.Org}
	}
	var guilds []DiscordGuildInfo
	if req.GuildID != "" || req.GuildName != "" {
		guilds = []DiscordGuildInfo{{ID: req.GuildID, Name: req.GuildName}}
	}
	h.completeOAuthLogin(c, req.Provider, req.Email, req.Email, strings.Split(req.Email, "@")[0], req.Name, req.AvatarURL, orgs, guilds, "")
}
