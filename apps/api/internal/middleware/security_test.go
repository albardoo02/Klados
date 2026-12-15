package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func init() {
	gin.SetMode(gin.TestMode)
}

func TestSecurityHeaders(t *testing.T) {
	r := gin.New()
	r.Use(SecurityHeaders())
	r.GET("/test", func(c *gin.Context) {
		c.String(http.StatusOK, "ok")
	})

	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("expected X-Content-Type-Options: nosniff, got %s", w.Header().Get("X-Content-Type-Options"))
	}
	if w.Header().Get("X-Frame-Options") != "SAMEORIGIN" {
		t.Errorf("expected X-Frame-Options: SAMEORIGIN, got %s", w.Header().Get("X-Frame-Options"))
	}
	if w.Header().Get("Referrer-Policy") != "strict-origin-when-cross-origin" {
		t.Errorf("expected Referrer-Policy, got %s", w.Header().Get("Referrer-Policy"))
	}
}

func TestMaxBodySize(t *testing.T) {
	r := gin.New()
	r.Use(MaxBodySize(100)) // 100 bytes limit
	r.POST("/test", func(c *gin.Context) {
		buf := make([]byte, 200)
		_, err := c.Request.Body.Read(buf)
		if err != nil {
			c.String(http.StatusRequestEntityTooLarge, "too large")
			return
		}
		c.String(http.StatusOK, "ok")
	})

	// Over limit
	largeBody := strings.Repeat("A", 200)
	req := httptest.NewRequest(http.MethodPost, "/test", strings.NewReader(largeBody))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code == http.StatusOK {
		t.Errorf("expected error or truncated body for > 100 bytes, got %d", w.Code)
	}
}

func TestRateLimiter(t *testing.T) {
	r := gin.New()
	r.Use(RateLimit(60, 5)) // 5 burst
	r.GET("/limited", func(c *gin.Context) {
		c.String(http.StatusOK, "ok")
	})

	for i := 0; i < 5; i++ {
		req := httptest.NewRequest(http.MethodGet, "/limited", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("request %d expected 200, got %d", i+1, w.Code)
		}
	}

	// 6th request should hit 429 Too Many Requests
	req := httptest.NewRequest(http.MethodGet, "/limited", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("6th request expected 429, got %d", w.Code)
	}
}

func TestExtractTokenPrefersHeaderThenSessionCookie(t *testing.T) {
	gin.SetMode(gin.TestMode)
	newCtx := func() *gin.Context {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
		return c
	}
	c := newCtx()
	c.Request.AddCookie(&http.Cookie{Name: LegacyTokenCookieName, Value: "legacy"})
	c.Request.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "session"})
	if got := ExtractToken(c); got != "session" {
		t.Fatalf("session cookie should win over legacy cookie, got %q", got)
	}
	c.Request.Header.Set("Authorization", "Bearer header")
	if got := ExtractToken(c); got != "header" {
		t.Fatalf("Authorization header should win, got %q", got)
	}
}

func TestUploadBodyLimits(t *testing.T) {
	if bodyLimitFor("/v1/sites/abc/pages", 100) != 100 {
		t.Fatal("site endpoints must use the default JSON limit")
	}
	if bodyLimitFor("/v1/media/upload", 100) != maxMediaUploadBody {
		t.Fatal("media upload limit not applied")
	}
	if bodyLimitFor("/v1/sites/abc/media/import", 100) != maxMediaImportBody {
		t.Fatal("media import limit not applied")
	}
	if bodyLimitFor("/v1/webhooks/github", 100) != 0 {
		t.Fatal("webhook is limited by its handler")
	}
}
