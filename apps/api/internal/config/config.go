package config

import (
	"log"
	"os"

	"github.com/joho/godotenv"
)

type Config struct {
	Port        string
	DatabaseURL string
	RedisURL    string
	JWTSecret   string
	StorageDriver  string
	StorageDir     string
	MinioEndpoint   string
	MinioAccessKey  string
	MinioSecretKey  string
	MinioBucket     string
	MinioUseSSL     bool
	AllowOrigins    string
	Environment     string
	GithubClientID     string
	GithubClientSecret string
	DiscordClientID    string
	DiscordClientSecret string
	// GitHub App（リポジトリ同期用。ログイン用 OAuth App とは別物）
	GithubAppID            string
	GithubAppSlug          string
	GithubAppClientID      string
	GithubAppClientSecret  string
	GithubAppPrivateKey    string
	GithubAppWebhookSecret string
	GithubAPIBaseURL       string
	GithubWebBaseURL       string
	GithubSyncIntervalMin  string
	// TrustedProxies はX-Forwarded-Forを信頼するプロキシ(カンマ区切りのIP/CIDR)。空の場合は設定しない
	TrustedProxies string
}

func Load() *Config {
	loaded := false
	for _, envFile := range []string{"apps/api/.env", ".env"} {
		if err := godotenv.Load(envFile); err == nil {
			loaded = true
			break
		}
	}
	if !loaded {
		log.Println("No .env file found, using environment variables")
	}

	return &Config{
		Port:           getEnv("PORT", "8080"),
		DatabaseURL:    getEnv("DATABASE_URL", "host=localhost user=klados password=klados dbname=klados port=5432 sslmode=disable"),
		RedisURL:       getEnv("REDIS_URL", "redis://localhost:6379"),
		JWTSecret:      getEnv("JWT_SECRET", "change-me-in-production"),
		StorageDriver:  getEnv("STORAGE_DRIVER", "local"),
		StorageDir:     getEnv("STORAGE_DIR", "/data/media"),
		MinioEndpoint:  getEnv("MINIO_ENDPOINT", "localhost:9000"),
		MinioAccessKey: getEnvAny([]string{"MINIO_ACCESS_KEY", "MINIO_ROOT_USER"}, "minioadmin"),
		MinioSecretKey: getEnvAny([]string{"MINIO_SECRET_KEY", "MINIO_ROOT_PASSWORD"}, "minioadmin"),
		MinioBucket:    getEnv("MINIO_BUCKET", "klados-media"),
		MinioUseSSL:    getEnv("MINIO_USE_SSL", "false") == "true",
		AllowOrigins:   getEnv("ALLOW_ORIGINS", "http://localhost:3000"),
		Environment:    getEnv("ENVIRONMENT", "development"),
		GithubClientID:     getEnv("GITHUB_CLIENT_ID", ""),
		GithubClientSecret: getEnv("GITHUB_CLIENT_SECRET", ""),
		DiscordClientID:    getEnv("DISCORD_CLIENT_ID", ""),
		DiscordClientSecret: getEnv("DISCORD_CLIENT_SECRET", ""),
		GithubAppID:            getEnv("GITHUB_APP_ID", ""),
		GithubAppSlug:          getEnv("GITHUB_APP_SLUG", ""),
		GithubAppClientID:      getEnv("GITHUB_APP_CLIENT_ID", ""),
		GithubAppClientSecret:  getEnv("GITHUB_APP_CLIENT_SECRET", ""),
		GithubAppPrivateKey:    getEnv("GITHUB_APP_PRIVATE_KEY", ""),
		GithubAppWebhookSecret: getEnv("GITHUB_APP_WEBHOOK_SECRET", ""),
		GithubAPIBaseURL:       getEnv("GITHUB_API_BASE_URL", "https://api.github.com"),
		GithubWebBaseURL:       getEnv("GITHUB_WEB_BASE_URL", "https://github.com"),
		GithubSyncIntervalMin:  getEnv("GITHUB_SYNC_INTERVAL_MINUTES", "10"),
		TrustedProxies:     getEnv("TRUSTED_PROXIES", ""),
	}
}

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func getEnvAny(keys []string, fallback string) string {
	for _, k := range keys {
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	return fallback
}