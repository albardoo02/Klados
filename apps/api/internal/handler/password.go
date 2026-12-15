package handler

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/klados/api/internal/model"
	"golang.org/x/crypto/bcrypt"
)

// siteAccessKey はパスワード保護サイトの閲覧トークンを署名する鍵。
// 以前はソースコードに固定文字列が埋め込まれており、誰でもトークンを偽造できた。
// 起動時に SetSiteAccessSecret で JWT シークレットから導出し、未設定時はプロセスごとの乱数鍵を使う。
var (
	siteAccessKeyMu sync.RWMutex
	siteAccessKey   = randomSiteAccessKey()
)

func randomSiteAccessKey() []byte {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic("failed to generate site access key: " + err.Error())
	}
	return b
}

// SetSiteAccessSecret はサイト閲覧トークンの署名鍵をアプリケーションのシークレットから導出する
func SetSiteAccessSecret(secret string) {
	if strings.TrimSpace(secret) == "" {
		return
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("klados-site-access-token"))
	siteAccessKeyMu.Lock()
	siteAccessKey = mac.Sum(nil)
	siteAccessKeyMu.Unlock()
}

func signSiteAccessPayload(payload string) string {
	siteAccessKeyMu.RLock()
	key := siteAccessKey
	siteAccessKeyMu.RUnlock()
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(payload))
	return hex.EncodeToString(mac.Sum(nil))
}

type verifyPasswordRequest struct {
	Password string `json:"password" binding:"required"`
}

type setSitePasswordRequest struct {
	Password string `json:"password"`
}

// GenerateSiteAccessToken generates a signed token valid for 24 hours
func GenerateSiteAccessToken(siteID, slug string) string {
	exp := time.Now().Add(24 * time.Hour).Unix()
	payload := fmt.Sprintf("%s:%s:%d", siteID, slug, exp)
	return fmt.Sprintf("%s:%s", payload, signSiteAccessPayload(payload))
}

// ValidateSiteAccessToken checks whether a token is valid for a given site
func ValidateSiteAccessToken(token, siteID, slug string) bool {
	parts := strings.Split(token, ":")
	if len(parts) != 4 {
		return false
	}
	tokenSiteID := parts[0]
	tokenSlug := parts[1]
	expStr := parts[2]
	signature := parts[3]

	// トークンは発行対象のサイト ID に束縛する（スラッグだけ一致する別サイトのトークンは無効）
	if tokenSiteID != siteID {
		return false
	}

	exp, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || time.Now().Unix() > exp {
		return false
	}

	payload := fmt.Sprintf("%s:%s:%s", tokenSiteID, tokenSlug, expStr)
	expectedSignature := signSiteAccessPayload(payload)

	return hmac.Equal([]byte(signature), []byte(expectedSignature))
}

// CheckSiteAccess verifies if current request has access to a potentially password-protected site
func CheckSiteAccess(c *gin.Context, site *model.Site) bool {
	if hasSitePasswordAccess(c, site) {
		return true
	}
	c.JSON(http.StatusUnauthorized, gin.H{
		"error":        "site is password protected",
		"is_protected": true,
		"slug":         site.Slug,
		"title":        site.Title,
	})
	return false
}

// hasSitePasswordAccess はレスポンスを書かずに、パスワード保護サイトの閲覧資格を判定する
func hasSitePasswordAccess(c *gin.Context, site *model.Site) bool {
	if site.PasswordHash == nil || *site.PasswordHash == "" {
		return true
	}

	// 1. Check direct password header
	if pass := c.GetHeader("X-Site-Password"); pass != "" {
		if bcrypt.CompareHashAndPassword([]byte(*site.PasswordHash), []byte(pass)) == nil {
			return true
		}
	}

	// 2. Check X-Site-Token header
	if token := c.GetHeader("X-Site-Token"); token != "" {
		if ValidateSiteAccessToken(token, site.ID.String(), site.Slug) {
			return true
		}
	}

	// 3. Check Authorization header
	if auth := c.GetHeader("Authorization"); strings.HasPrefix(auth, "Bearer ") {
		token := strings.TrimPrefix(auth, "Bearer ")
		if ValidateSiteAccessToken(token, site.ID.String(), site.Slug) {
			return true
		}
	}

	// 4. Check cookies
	if cookie, err := c.Cookie("site_token_" + site.Slug); err == nil && cookie != "" {
		if ValidateSiteAccessToken(cookie, site.ID.String(), site.Slug) {
			return true
		}
	}
	if cookie, err := c.Cookie("site_token_" + site.ID.String()); err == nil && cookie != "" {
		if ValidateSiteAccessToken(cookie, site.ID.String(), site.Slug) {
			return true
		}
	}
	if cookie, err := c.Cookie("site_token"); err == nil && cookie != "" {
		if ValidateSiteAccessToken(cookie, site.ID.String(), site.Slug) {
			return true
		}
	}

	// 5. Query param
	if qToken := c.Query("site_token"); qToken != "" {
		if ValidateSiteAccessToken(qToken, site.ID.String(), site.Slug) {
			return true
		}
	}

	return false
}

// VerifyPassword endpoint: POST /v1/public/sites/:slug/verify-password
func (h *SiteHandler) VerifyPassword(c *gin.Context) {
	slug := c.Param("slug")
	var site model.Site
	if err := h.DB.Where("(LOWER(slug) = LOWER(?) OR LOWER(custom_domain) = LOWER(?)) AND is_public = ?", slug, slug, true).First(&site).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "site not found"})
		return
	}

	if site.PasswordHash == nil || *site.PasswordHash == "" {
		token := GenerateSiteAccessToken(site.ID.String(), site.Slug)
		c.JSON(http.StatusOK, gin.H{
			"success": true,
			"message": "site is not password protected",
			"token":   token,
		})
		return
	}

	var req verifyPasswordRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "password required"})
		return
	}

	if err := bcrypt.CompareHashAndPassword([]byte(*site.PasswordHash), []byte(req.Password)); err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid password"})
		return
	}

	token := GenerateSiteAccessToken(site.ID.String(), site.Slug)
	secure := c.Request.TLS != nil || strings.EqualFold(c.GetHeader("X-Forwarded-Proto"), "https")
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie("site_token_"+site.Slug, token, 86400, "/", "", secure, true)
	c.SetCookie("site_token", token, 86400, "/", "", secure, true)

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"token":   token,
		"slug":    site.Slug,
	})
}

// SetPassword sets or removes password protection for a site: POST /v1/sites/:id/password
func (h *SiteHandler) SetPassword(c *gin.Context) {
	site, _, ok := requireSitePerm(c, h.DB, c.Param("id"), PermManageSettings)
	if !ok {
		return
	}

	var req setSitePasswordRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	trimmed := strings.TrimSpace(req.Password)
	if trimmed == "" {
		site.PasswordHash = nil
		site.IsProtected = false
	} else {
		hash, err := bcrypt.GenerateFromPassword([]byte(trimmed), bcrypt.DefaultCost)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to hash password"})
			return
		}
		hashStr := string(hash)
		site.PasswordHash = &hashStr
		site.IsProtected = true
	}

	if err := h.DB.Save(site).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success":      true,
		"is_protected": site.PasswordHash != nil,
	})
}
