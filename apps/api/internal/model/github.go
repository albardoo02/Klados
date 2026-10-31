package model

import (
	"time"

	"github.com/google/uuid"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// PageSourceGitHub は GitHub リポジトリを正とするページの Source 値
const PageSourceGitHub = "github"

const (
	// GitHubPrivateMembers は Private リポジトリ由来のページをサイトメンバーのみに公開する（既定）
	GitHubPrivateMembers = "members"
	// GitHubPrivatePublic はソースのみ Private とし、ページは公開する（明示的なオプトイン）
	GitHubPrivatePublic = "public"
)

const (
	GitHubStatusIdle         = "idle"
	GitHubStatusSyncing      = "syncing"
	GitHubStatusError        = "error"
	GitHubStatusDisconnected = "disconnected"
)

// GitHubConnection はサイトと GitHub リポジトリの連携設定（1サイト1リポジトリ）。
// 認証情報は保持しない。GitHub App の短命なインストールトークンをその都度発行する。
type GitHubConnection struct {
	ID                uuid.UUID      `gorm:"type:uuid;primaryKey" json:"id"`
	SiteID            uuid.UUID      `gorm:"type:uuid;uniqueIndex" json:"site_id"`
	CreatedByID       uuid.UUID      `gorm:"type:uuid" json:"created_by_id"`
	InstallationID    int64          `json:"installation_id"`
	RepoID            int64          `gorm:"index" json:"repo_id"`
	RepoFullName      string         `json:"repo_full_name"`
	RepoPrivate       bool           `json:"repo_private"`
	Branch            string         `json:"branch"`
	ContentRoot       string         `json:"content_root"`
	PrivateVisibility string         `gorm:"default:members" json:"private_visibility"`
	AllowWrite        bool           `json:"allow_write"` // Klados での編集を GitHub へコミットする
	Status            string         `gorm:"default:idle" json:"status"`
	SyncStartedAt     *time.Time     `json:"sync_started_at,omitempty"`
	ResyncRequested   bool           `gorm:"default:false" json:"-"`
	LastSyncedSHA     string         `json:"last_synced_sha"`
	LastSyncedAt      *time.Time     `json:"last_synced_at"`
	LastError         string         `gorm:"type:text" json:"last_error"`
	LastStats         datatypes.JSON `json:"last_stats"`
	Warnings          datatypes.JSON `json:"warnings"`
	CreatedAt         time.Time      `json:"created_at"`
	UpdatedAt         time.Time      `json:"updated_at"`
}

func (g *GitHubConnection) BeforeCreate(tx *gorm.DB) error {
	if g.ID == uuid.Nil {
		g.ID = uuid.New()
	}
	return nil
}

// PagesArePrivate はこの連携のページをメンバー限定にすべきかを返す
func (g *GitHubConnection) PagesArePrivate() bool {
	return g.RepoPrivate && g.PrivateVisibility != GitHubPrivatePublic
}

// GitHubAsset はリポジトリから取り込んだ画像。Path はコンテンツルートからの相対パス。
type GitHubAsset struct {
	ID         uuid.UUID `gorm:"type:uuid;primaryKey" json:"id"`
	SiteID     uuid.UUID `gorm:"type:uuid;uniqueIndex:idx_github_asset_site_path" json:"site_id"`
	Path       string    `gorm:"uniqueIndex:idx_github_asset_site_path" json:"path"`
	BlobSHA    string    `json:"blob_sha"`
	StorageKey string    `json:"-"`
	MimeType   string    `json:"mime_type"`
	Size       int64     `json:"size"`
	Private    bool      `json:"private"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

func (a *GitHubAsset) BeforeCreate(tx *gorm.DB) error {
	if a.ID == uuid.Nil {
		a.ID = uuid.New()
	}
	return nil
}
