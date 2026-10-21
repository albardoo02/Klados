package main

import (
	"log"

	"github.com/klados/api/internal/config"
	"github.com/klados/api/internal/database"
	"github.com/klados/api/internal/router"
)

func main() {
	cfg := config.Load()

	// 本番環境で推測可能・短いJWTシークレットのまま起動することを防ぐ
	if cfg.Environment == "production" && (cfg.JWTSecret == "change-me-in-production" || len(cfg.JWTSecret) < 32) {
		log.Fatal("JWT_SECRET must be set to a random string of at least 32 characters in production")
	}

	db, err := database.Connect(cfg)
	if err != nil {
		log.Fatalf("failed to connect to database: %v", err)
	}

	if err := database.Migrate(db); err != nil {
		log.Fatalf("failed to run migrations: %v", err)
	}

	database.InitRootUser(db)

	r := router.New(cfg, db)

	log.Printf("Server starting on port %s", cfg.Port)
	if err := r.Run(":" + cfg.Port); err != nil {
		log.Fatalf("failed to start server: %v", err)
	}
}