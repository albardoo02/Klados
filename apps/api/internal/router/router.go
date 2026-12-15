package router

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
	"github.com/klados/api/internal/config"
	"github.com/klados/api/internal/githubapp"
	"github.com/klados/api/internal/handler"
	"github.com/klados/api/internal/middleware"
	"github.com/klados/api/internal/storage"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"gorm.io/gorm"
)

func New(cfg *config.Config, db *gorm.DB) *gin.Engine {
	if cfg.Environment == "production" {
		gin.SetMode(gin.ReleaseMode)
	}

	r := gin.New()
	// クライアント IP（レート制限のキー）の決め方。
	// gin の既定は「全ての接続元をプロキシとして信頼」で、X-Forwarded-For / X-Real-IP を偽装すれば
	// レート制限を回避できた。未設定時は同一ホスト・プライベートネットワーク（Next.js やリバースプロキシ）
	// のみを信頼し、X-Forwarded-For を右から辿って最初の信頼できない IP を利用者とみなす。
	proxies := []string{"127.0.0.0/8", "::1/128", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "fc00::/7"}
	if cfg.TrustedProxies != "" {
		proxies = nil
		for _, p := range strings.Split(cfg.TrustedProxies, ",") {
			if p = strings.TrimSpace(p); p != "" {
				proxies = append(proxies, p)
			}
		}
	}
	if err := r.SetTrustedProxies(proxies); err != nil {
		log.Printf("[Security] invalid TRUSTED_PROXIES: %v", err)
	}
	// X-Real-IP は途中のプロキシが上書きしないため、クライアントが自由に偽装できる
	r.RemoteIPHeaders = []string{"X-Forwarded-For"}
	r.Use(gin.Logger())
	r.Use(gin.Recovery())

	// Security Headers & Request Body Size Limit (2MB max for standard JSON requests)
	r.Use(middleware.SecurityHeaders())
	r.Use(middleware.MaxBodySize(2 * 1024 * 1024))

	// Global General Rate Limiting (600 requests/min, burst 150 per IP)
	r.Use(middleware.RateLimit(600, 150))

	// サイト閲覧トークンの署名鍵をシークレットから導出する
	handler.SetSiteAccessSecret(cfg.JWTSecret)

	// CORS
	origins := strings.Split(cfg.AllowOrigins, ",")
	allowOrigin := func(origin string) bool {
		// 設定されたオリジンを検証
		for _, o := range origins {
			trimmed := strings.TrimSpace(o)
			if trimmed == "*" || trimmed == origin {
				return true
			}
		}
		// ローカルおよび正規ドメイン、Cloudflare Tunnel等のアクセスを安全に検証
		lower := strings.ToLower(origin)
		if lower == "https://klados.app" || strings.HasSuffix(lower, ".klados.app") {
			return true
		}
		// 誰でも作成できるトンネルやローカルアドレスは、資格情報付きCORSのため本番では許可しない
		if cfg.Environment != "production" &&
			(strings.HasSuffix(lower, ".trycloudflare.com") ||
				strings.HasPrefix(lower, "http://localhost:") || lower == "http://localhost" ||
				strings.HasPrefix(lower, "http://127.0.0.1:") || lower == "http://127.0.0.1") {
			return true
		}
		return false
	}
	r.Use(cors.New(cors.Config{
		AllowOriginFunc:  allowOrigin,
		AllowMethods:     []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		AllowHeaders:     []string{"Origin", "Content-Type", "Authorization", "Accept", "X-Requested-With", "X-API-Key"},
		ExposeHeaders:    []string{"Content-Length", "Retry-After"},
		AllowCredentials: true,
	}))

	// ストレージの初期化 (Local Filesystem または S3/MinIO)
	fallbackDirs := []string{
		"/data/minio_data/klados-media",
		"/data/minio_data",
		"./data/minio_data/klados-media",
		"./data/media",
	}
	localStorage := storage.NewLocalStorage(cfg.StorageDir, fallbackDirs)

	var storageDriver storage.Storage = localStorage
	var minioClient *minio.Client

	if cfg.StorageDriver == "s3" || cfg.StorageDriver == "minio" {
		mClient, err := minio.New(cfg.MinioEndpoint, &minio.Options{
			Creds:  credentials.NewStaticV4(cfg.MinioAccessKey, cfg.MinioSecretKey, ""),
			Secure: cfg.MinioUseSSL,
		})
		if err != nil {
			log.Printf("[Storage] Warning: failed to init minio client: %v. Falling back to local storage.", err)
		} else {
			minioClient = mClient
			storageDriver = storage.NewS3Storage(minioClient, cfg.MinioBucket, localStorage)
			log.Printf("[Storage] S3/MinIO storage configured for endpoint %s, bucket %s (with local fallback)", cfg.MinioEndpoint, cfg.MinioBucket)

			// バケット作成（存在しない場合）および公開読み取りポリシーの設定（MinIO起動待ちリトライ付き）
			go func() {
				for i := 0; i < 15; i++ {
					if i > 0 {
						time.Sleep(2 * time.Second)
					}
					exists, bErr := minioClient.BucketExists(context.Background(), cfg.MinioBucket)
					if bErr == nil {
						if !exists {
							if err := minioClient.MakeBucket(context.Background(), cfg.MinioBucket, minio.MakeBucketOptions{}); err == nil {
								log.Printf("[MinIO] Bucket %s created successfully", cfg.MinioBucket)
							}
						}
						policy := fmt.Sprintf(`{
							"Version": "2012-10-17",
							"Statement": [
								{
									"Effect": "Allow",
									"Principal": {"AWS": ["*"]},
									"Action": ["s3:GetObject"],
									"Resource": ["arn:aws:s3:::%s/*"]
								}
							]
						}`, cfg.MinioBucket)
						_ = minioClient.SetBucketPolicy(context.Background(), cfg.MinioBucket, policy)
						return
					}
				}
			}()
		}
	} else {
		log.Printf("[Storage] Built-in local filesystem storage enabled at %s", cfg.StorageDir)
	}

	// ハンドラー
	authH := &handler.AuthHandler{DB: db, JWTSecret: cfg.JWTSecret, Cfg: cfg}
	siteH := &handler.SiteHandler{DB: db, JWTSecret: cfg.JWTSecret}
	memberH := &handler.MemberHandler{DB: db}
	githubApp, err := githubapp.New(githubapp.Config{
		AppID:         cfg.GithubAppID,
		AppSlug:       cfg.GithubAppSlug,
		ClientID:      cfg.GithubAppClientID,
		ClientSecret:  cfg.GithubAppClientSecret,
		PrivateKeyPEM: cfg.GithubAppPrivateKey,
		WebhookSecret: cfg.GithubAppWebhookSecret,
		APIBaseURL:    cfg.GithubAPIBaseURL,
		WebBaseURL:    cfg.GithubWebBaseURL,
	})
	if err != nil {
		log.Printf("[GitHubSync] GitHub App disabled: %v", err)
	}
	githubH := &handler.GitHubHandler{DB: db, App: githubApp, Storage: storageDriver, JWTSecret: cfg.JWTSecret}
	if minutes, err := strconv.Atoi(cfg.GithubSyncIntervalMin); err == nil && minutes > 0 {
		githubH.StartReconciler(time.Duration(minutes) * time.Minute)
	}
	pageH := &handler.PageHandler{DB: db, GitHub: githubH}
	commentH := &handler.CommentHandler{DB: db}
	apiKeyH := &handler.APIKeyHandler{DB: db}
	analyticsH := &handler.AnalyticsHandler{DB: db}
	categoryH := &handler.CategoryHandler{DB: db}
	mediaH := &handler.MediaHandler{
		DB:       db,
		Storage:  storageDriver,
		Minio:    minioClient,
		Bucket:   cfg.MinioBucket,
		Endpoint: cfg.MinioEndpoint,
	}

	// WebSocket Hub
	wsHub := handler.NewWSHub()
	go wsHub.Run()
	wsH := handler.NewWSHandler(wsHub, db, cfg.JWTSecret, allowOrigin)

	api := r.Group("/v1")

	// WebSocket Collaborative Editing
	api.GET("/ws/pages/:id", wsH.HandlePageWS)

	// Strict Rate Limiter for authentication & password attempts (25 requests/min, burst 10 per IP)
	authLimiter := middleware.RateLimit(25, 10)

	// パブリック閲覧 (Public)
	public := api.Group("/public")
	public.Use(middleware.OptionalAuth(cfg.JWTSecret, db))
	{
		public.GET("/sites/:slug", siteH.GetBySlug)
		public.POST("/sites/:slug/verify-password", authLimiter, siteH.VerifyPassword)
		public.GET("/sites/:slug/sitemap.xml", siteH.GetSitemap)
		public.GET("/sites/:slug/robots.txt", siteH.GetRobotsTxt)
		public.POST("/sites/:slug/view", analyticsH.RecordView)
		public.POST("/sites/:slug/views", analyticsH.RecordView)
		public.GET("/sites/:slug/categories", categoryH.ListPublic)
		public.GET("/sites/:slug/categories/*name", categoryH.GetPublicCategory)
		public.GET("/sites/:slug/pages", pageH.ListPublicBySlug)
		public.GET("/sites/:slug/pages/*pageSlug", pageH.GetPublicPage)
		public.POST("/sites/:slug/pages/*pageSlug", func(c *gin.Context) {
			rawPageSlug := c.Param("pageSlug")
			if strings.HasSuffix(rawPageSlug, "/comments") || rawPageSlug == "/comments" || rawPageSlug == "comments" {
				commentH.CreatePublic(c)
				return
			}
			c.JSON(http.StatusNotFound, gin.H{"error": "route not found"})
		})
		public.GET("/assets/:slug/*path", githubH.ServeAsset)
		public.GET("/media/:id", mediaH.ServeByID)
		public.GET("/media/:id/content", mediaH.ServeByID)
		public.GET("/media/file/*key", mediaH.ServeFile)
	}

	// GitHub App webhook (署名検証はハンドラー内で本文全体に対して行う)
	api.POST("/webhooks/github", githubH.Webhook)

	// Direct media access by ID
	api.GET("/media/:id", mediaH.ServeByID)
	api.GET("/media/:id/content", mediaH.ServeByID)
	api.GET("/media/file/*key", mediaH.ServeFile)

	// Public comments list & creation (with optional auth) & page versions
	api.GET("/pages/:id/comments", middleware.OptionalAuth(cfg.JWTSecret, db), commentH.List)
	api.POST("/pages/:id/comments", middleware.OptionalAuth(cfg.JWTSecret, db), commentH.Create)
	api.GET("/pages/:id/versions", middleware.OptionalAuth(cfg.JWTSecret, db), pageH.GetVersions)

	// 認証 (Public with strict brute-force rate limit)
	auth := api.Group("/auth")
	auth.Use(authLimiter)
	{
		auth.POST("/register", authH.Register) // 廃止（410 を返す）
		auth.POST("/login", authH.Login)
		auth.POST("/logout", authH.Logout)
		auth.POST("/demo-login", authH.DemoLogin)
		auth.POST("/google", authH.GoogleLogin)
		auth.POST("/github", authH.GitHubLogin)
		auth.POST("/discord", authH.DiscordLogin)
		auth.POST("/azisaba", authH.AzisabaAuth)
		auth.GET("/:provider/url", authH.GetOAuthURL)
		auth.POST("/oauth/callback", authH.OAuthCallback)
		auth.POST("/oauth/relay-exchange", authH.RelayExchange)
		auth.GET("/config", authH.GetAuthConfig)
	}

	// システム設定 (Public)
	system := api.Group("/system")
	{
		system.GET("/domains", authH.GetSystemDomains)
	}

	// 認証必須
	protected := api.Group("")
	protected.Use(middleware.Auth(cfg.JWTSecret, db))
	{
		protected.GET("/auth/me", authH.Me)
		protected.PATCH("/auth/profile", authH.UpdateProfile)
		protected.PATCH("/auth/password", authLimiter, authH.ChangePassword)
		protected.POST("/auth/avatar", mediaH.UploadAvatar)
		protected.PUT("/auth/config", authH.UpdateAuthConfig)
		protected.GET("/auth/routing-rules", authH.ListRoutingRules)
		protected.POST("/auth/routing-rules", authH.CreateRoutingRule)
		protected.PUT("/auth/routing-rules/:id", authH.UpdateRoutingRule)
		protected.DELETE("/auth/routing-rules/:id", authH.DeleteRoutingRule)
		protected.POST("/auth/routing-rules/test", authH.TestRoutingRule)

		// Sites
		protected.GET("/sites", siteH.List)
		protected.POST("/sites", siteH.Create)
		protected.GET("/sites/:id", siteH.Get)
		protected.PATCH("/sites/:id", siteH.Update)
		protected.DELETE("/sites/:id", siteH.Delete)
		protected.PATCH("/sites/:id/custom-domain", siteH.UpdateCustomDomain)
		protected.POST("/sites/:id/verify-domain", siteH.VerifyDomain)
		protected.GET("/sites/:id/analytics", analyticsH.GetAnalytics)
		protected.GET("/sites/:id/search", pageH.Search)
		protected.GET("/sites/:id/trash", pageH.ListTrash)
		protected.GET("/sites/:id/export", siteH.Export)
		protected.POST("/sites/:id/password", siteH.SetPassword)
		protected.POST("/sites/:id/azisaba-test", siteH.TestAzisabaPlayer)
		protected.GET("/sites/:id/categories", categoryH.ListForSite)

		// Site Members
		protected.GET("/sites/:id/members", memberH.List)
		protected.POST("/sites/:id/members", memberH.Add)
		protected.PATCH("/sites/:id/members/:memberId", memberH.Update)
		protected.DELETE("/sites/:id/members/:memberId", memberH.Remove)

		// Pages
		protected.GET("/sites/:id/pages", pageH.List)
		protected.POST("/sites/:id/pages", pageH.Create)
		protected.POST("/sites/:id/folders/move", pageH.MoveFolder)
		protected.GET("/pages/:id", pageH.Get)
		protected.PATCH("/pages/:id", pageH.Update)
		protected.DELETE("/pages/:id", pageH.Delete)
		protected.POST("/pages/:id/revert/:ver", pageH.Revert)
		protected.POST("/pages/:id/restore", pageH.Restore)

		// Comments
		protected.DELETE("/comments/:id", commentH.Delete)
		protected.DELETE("/pages/:id/comments/:commentId", func(c *gin.Context) {
			c.Params = gin.Params{{Key: "id", Value: c.Param("commentId")}}
			commentH.Delete(c)
		})

		// GitHub リポジトリ同期
		protected.GET("/sites/:id/github", githubH.GetConnection)
		protected.POST("/sites/:id/github", githubH.Connect)
		protected.PATCH("/sites/:id/github", githubH.UpdateConnection)
		protected.DELETE("/sites/:id/github", githubH.Disconnect)
		protected.POST("/sites/:id/github/authorize", githubH.Authorize)
		protected.POST("/sites/:id/github/sync", githubH.Resync)
		protected.POST("/github/oauth/exchange", authLimiter, githubH.Exchange)

		// API Keys
		protected.GET("/api-keys", apiKeyH.List)
		protected.POST("/api-keys", apiKeyH.Create)
		protected.DELETE("/api-keys/:id", apiKeyH.Delete)

		// Media
		protected.POST("/media/upload", mediaH.Upload)
		protected.GET("/media", mediaH.List)
		protected.DELETE("/media/:id", mediaH.Delete)
		protected.GET("/media/export", mediaH.Export)
		protected.POST("/media/import", mediaH.Import)
		protected.GET("/sites/:id/media/export", mediaH.Export)
		protected.POST("/sites/:id/media/import", mediaH.Import)
	}

	// ヘルスチェック
	r.GET("/health", func(c *gin.Context) {
		c.JSON(200, gin.H{"status": "ok"})
	})

	return r
}
