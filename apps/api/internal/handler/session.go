package handler

import (
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/klados/api/internal/middleware"
)

// ログイン状態はブラウザの JavaScript から読めない HttpOnly Cookie で保持する。
// 以前はトークンを JS から読める Cookie / localStorage に保存しており、サイト上で一度でも
// スクリプトが実行されるとトークンを盗まれて長期間なりすましされる恐れがあった。

// requestHost はブラウザがアクセスしているホスト名（ポートなし・小文字）を返す。
// Next.js のプロキシ経由では X-Forwarded-Host に元のホストが入る。
func requestHost(c *gin.Context) string {
	host := c.GetHeader("X-Forwarded-Host")
	if i := strings.Index(host, ","); i >= 0 {
		host = host[:i]
	}
	host = strings.TrimSpace(host)
	if host == "" {
		host = c.Request.Host
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return strings.ToLower(strings.Trim(host, "[]"))
}

// isSecureRequest はブラウザとの通信が HTTPS かを返す
func isSecureRequest(c *gin.Context) bool {
	return c.Request.TLS != nil || strings.EqualFold(strings.TrimSpace(strings.Split(c.GetHeader("X-Forwarded-Proto"), ",")[0]), "https")
}

// mainDomains はサブドメイン間でログイン状態を共有する親ドメインの一覧
func (h *AuthHandler) mainDomains() []string {
	domains := []string{"klados.app"}
	add := func(list string) {
		for _, d := range strings.Split(list, ",") {
			if d = strings.ToLower(strings.TrimSpace(d)); d != "" {
				domains = append(domains, d)
			}
		}
	}
	add(os.Getenv("MAIN_DOMAIN"))
	if h.DB != nil {
		add(h.getOrCreateAuthConfig().MainDomains)
	}
	return domains
}

// sessionCookieDomain は Cookie の Domain 属性を決める。メインドメイン配下ならそのドメイン全体
// （ダッシュボードと各サイトのサブドメイン）で共有し、それ以外（独自ドメイン・localhost）はホスト限定にする。
func (h *AuthHandler) sessionCookieDomain(c *gin.Context) string {
	host := requestHost(c)
	if host == "" || host == "localhost" || net.ParseIP(host) != nil {
		return ""
	}
	for _, d := range h.mainDomains() {
		if host == d || strings.HasSuffix(host, "."+d) {
			return d
		}
	}
	return ""
}

// setSessionCookie はログイン用トークンを HttpOnly Cookie に保存する。
// persistent が false のときはブラウザを閉じると消えるセッション Cookie にする。
func (h *AuthHandler) setSessionCookie(c *gin.Context, token string, ttl time.Duration, persistent bool) {
	cookie := &http.Cookie{
		Name:     middleware.SessionCookieName,
		Value:    token,
		Path:     "/",
		Domain:   h.sessionCookieDomain(c),
		HttpOnly: true,
		Secure:   isSecureRequest(c),
		SameSite: http.SameSiteLaxMode,
	}
	if persistent {
		cookie.MaxAge = int(ttl.Seconds())
		cookie.Expires = time.Now().Add(ttl)
	}
	http.SetCookie(c.Writer, cookie)
}

// clearSessionCookie はログイン Cookie を削除する（親ドメイン版とホスト限定版の両方）
func (h *AuthHandler) clearSessionCookie(c *gin.Context) {
	domains := []string{""}
	if d := h.sessionCookieDomain(c); d != "" {
		domains = append(domains, d)
	}
	for _, name := range []string{middleware.SessionCookieName, middleware.LegacyTokenCookieName} {
		for _, d := range domains {
			http.SetCookie(c.Writer, &http.Cookie{
				Name:     name,
				Value:    "",
				Path:     "/",
				Domain:   d,
				MaxAge:   -1,
				Expires:  time.Unix(0, 0),
				HttpOnly: name == middleware.SessionCookieName,
				Secure:   isSecureRequest(c),
				SameSite: http.SameSiteLaxMode,
			})
		}
	}
}

// Logout はログイン Cookie を削除する (POST /v1/auth/logout)。
// HttpOnly Cookie は JavaScript から消せないため、ログアウトにはこの API が必要。
func (h *AuthHandler) Logout(c *gin.Context) {
	h.clearSessionCookie(c)
	c.JSON(http.StatusOK, gin.H{"success": true})
}
