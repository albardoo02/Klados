package middleware

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// SecurityHeaders adds critical security HTTP headers to prevent common attacks:
// - X-Content-Type-Options: nosniff (prevent MIME type sniffing)
// - X-Frame-Options: SAMEORIGIN (prevent clickjacking while allowing same-origin embeds)
// - Referrer-Policy: strict-origin-when-cross-origin (protect sensitive URL params)
// - X-XSS-Protection: 1; mode=block (legacy browser XSS filter)
// - Permissions-Policy: camera=(), microphone=(), geolocation=() (block dangerous web APIs)
func SecurityHeaders() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("X-Frame-Options", "SAMEORIGIN")
		c.Header("Referrer-Policy", "strict-origin-when-cross-origin")
		c.Header("X-XSS-Protection", "1; mode=block")
		c.Header("Permissions-Policy", "camera=(), microphone=(), geolocation=()")

		// If HTTPS, enforce Strict-Transport-Security (HSTS)
		if c.Request.TLS != nil || c.GetHeader("X-Forwarded-Proto") == "https" {
			c.Header("Strict-Transport-Security", "max-age=31536000; includeSubDomains; preload")
		}

		c.Next()
	}
}

// アップロード系エンドポイントのボディ上限。ハンドラー側のファイルサイズ検査より少し大きくし、
// multipart の境界やフォーム項目の分を許容する。
const (
	maxMediaUploadBody  = 12 * 1024 * 1024  // 画像・PDF（ハンドラーで 10MB を検査）
	maxAvatarUploadBody = 6 * 1024 * 1024   // アバター（ハンドラーで 5MB を検査）
	maxMediaImportBody  = 256 * 1024 * 1024 // メディア ZIP インポート
)

// bodyLimitFor はパスごとのリクエストボディ上限を返す。0 はミドルウェアで制限しないことを表す。
func bodyLimitFor(path string, defaultMax int64) int64 {
	switch {
	case path == "/v1/webhooks/github":
		// GitHub webhook は専用の上限（25MB）をハンドラーで適用する
		return 0
	case path == "/v1/auth/avatar":
		return maxAvatarUploadBody
	case path == "/v1/media/upload":
		return maxMediaUploadBody
	case path == "/v1/media/import" ||
		(strings.HasPrefix(path, "/v1/sites/") && strings.HasSuffix(path, "/media/import")):
		return maxMediaImportBody
	}
	return defaultMax
}

// MaxBodySize restricts the maximum request body size to prevent memory-exhaustion DoS attacks.
// Default for standard API JSON requests is maxBytes (e.g. 2MB); upload endpoints get their own limits.
func MaxBodySize(maxBytes int64) gin.HandlerFunc {
	return func(c *gin.Context) {
		if limit := bodyLimitFor(c.Request.URL.Path, maxBytes); limit > 0 && c.Request.Body != nil {
			c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, limit)
		}
		c.Next()
	}
}
