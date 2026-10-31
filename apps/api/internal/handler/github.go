package handler

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/klados/api/internal/githubapp"
	"github.com/klados/api/internal/model"
	"github.com/klados/api/internal/storage"
	"gorm.io/gorm"
)

const (
	maxWebhookBodyBytes = 25 << 20 // GitHub の webhook ペイロード上限
	githubStateTTL      = 15 * time.Minute
	assetTokenTTL       = 6 * time.Hour
	githubManagedError  = "このページは GitHub リポジトリで管理されています。変更は GitHub 側で行ってください"
)

// GitHubHandler はサイトと GitHub リポジトリの連携を扱う
type GitHubHandler struct {
	DB        *gorm.DB
	App       *githubapp.Client
	Storage   storage.Storage
	JWTSecret string

	wg sync.WaitGroup
}

// isGitHubManaged はページが GitHub を正とするかを返す
func isGitHubManaged(page *model.Page) bool {
	return page != nil && page.Source == model.PageSourceGitHub
}

// signingKey はログイン用 JWT とは別の鍵を用途別に導出する。
// state や grant が認証トークンとして受理されることはない。
func (h *GitHubHandler) signingKey(purpose string) []byte {
	mac := hmac.New(sha256.New, []byte(h.App.ClientSecret()+"|"+h.JWTSecret))
	mac.Write([]byte("klados-github:" + purpose))
	return mac.Sum(nil)
}

func (h *GitHubHandler) sign(purpose string, claims jwt.MapClaims, ttl time.Duration) (string, error) {
	claims["typ"] = purpose
	claims["exp"] = time.Now().Add(ttl).Unix()
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(h.signingKey(purpose))
}

func (h *GitHubHandler) verify(purpose, raw string) (jwt.MapClaims, error) {
	claims := jwt.MapClaims{}
	_, err := jwt.ParseWithClaims(raw, claims, func(*jwt.Token) (interface{}, error) {
		return h.signingKey(purpose), nil
	}, jwt.WithValidMethods([]string{"HS256"}), jwt.WithExpirationRequired())
	if err != nil {
		return nil, err
	}
	if claims["typ"] != purpose {
		return nil, errors.New("wrong token purpose")
	}
	return claims, nil
}

func (h *GitHubHandler) requireEnabled(c *gin.Context) bool {
	if h.App == nil || !h.App.Enabled() {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "GitHub 連携が設定されていません。管理者が GitHub App の環境変数を設定する必要があります"})
		return false
	}
	return true
}

// GetConnection は連携状態を返す (GET /v1/sites/:id/github)
func (h *GitHubHandler) GetConnection(c *gin.Context) {
	site, access, ok := requireSitePerm(c, h.DB, c.Param("id"), PermView)
	if !ok {
		return
	}
	data := gin.H{
		"enabled":     h.App != nil && h.App.Enabled(),
		"can_manage":  access.Can(PermManageSettings),
		"connection":  nil,
		"install_url": "",
	}
	if h.App != nil {
		data["install_url"] = h.App.InstallURL()
	}
	var conn model.GitHubConnection
	if err := h.DB.Where("site_id = ?", site.ID).First(&conn).Error; err == nil {
		data["connection"] = conn
		if h.App != nil {
			data["repo_url"] = h.App.WebBaseURL() + "/" + conn.RepoFullName
		}
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": data})
}

// Authorize はユーザー認可画面の URL を発行する (POST /v1/sites/:id/github/authorize)
func (h *GitHubHandler) Authorize(c *gin.Context) {
	if !h.requireEnabled(c) {
		return
	}
	site, _, ok := requireSitePerm(c, h.DB, c.Param("id"), PermManageSettings)
	if !ok {
		return
	}
	state, err := h.sign("state", jwt.MapClaims{"site": site.ID.String(), "sub": currentUserID(c).String()}, githubStateTTL)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to create state"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"url": h.App.AuthorizeURL(state, "")}})
}

type githubExchangeRequest struct {
	Code  string `json:"code" binding:"required"`
	State string `json:"state" binding:"required"`
}

type repoChoice struct {
	ID             int64  `json:"id"`
	FullName       string `json:"full_name"`
	Private        bool   `json:"private"`
	DefaultBranch  string `json:"default_branch"`
	InstallationID int64  `json:"installation_id"`
}

// Exchange は認可コードから、このユーザーが実際にアクセスできるリポジトリの一覧を返す
// (POST /v1/github/oauth/exchange)。ユーザートークンは検証にのみ使い、保存しない。
func (h *GitHubHandler) Exchange(c *gin.Context) {
	if !h.requireEnabled(c) {
		return
	}
	var req githubExchangeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	claims, err := h.verify("state", req.State)
	if err != nil || claims["sub"] != currentUserID(c).String() {
		c.JSON(http.StatusForbidden, gin.H{"error": "認可リクエストが無効か期限切れです。もう一度お試しください"})
		return
	}
	siteID, _ := claims["site"].(string)
	site, _, ok := requireSitePerm(c, h.DB, siteID, PermManageSettings)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	userToken, err := h.App.ExchangeCode(ctx, req.Code, "")
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "GitHub の認可に失敗しました: " + err.Error()})
		return
	}
	repos, err := h.App.ListAccessibleRepositories(ctx, userToken)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "リポジトリ一覧の取得に失敗しました: " + err.Error()})
		return
	}
	choices := make([]repoChoice, 0, len(repos))
	allowed := make([][2]int64, 0, len(repos))
	for _, r := range repos {
		choices = append(choices, repoChoice{r.ID, r.FullName, r.Private, r.DefaultBranch, r.InstallationID})
		allowed = append(allowed, [2]int64{r.InstallationID, r.ID})
	}
	grant, err := h.sign("grant", jwt.MapClaims{"site": site.ID.String(), "sub": currentUserID(c).String(), "repos": allowed}, githubStateTTL)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to create grant"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{
		"site_id":      site.ID,
		"site_slug":    site.Slug,
		"repositories": choices,
		"grant":        grant,
		"install_url":  h.App.InstallURL(),
	}})
}

func grantAllows(claims jwt.MapClaims, repoID int64) (installationID int64, ok bool) {
	repos, _ := claims["repos"].([]interface{})
	for _, item := range repos {
		pair, isPair := item.([]interface{})
		if !isPair || len(pair) != 2 {
			continue
		}
		inst, _ := pair[0].(float64)
		repo, _ := pair[1].(float64)
		if int64(repo) == repoID {
			return int64(inst), true
		}
	}
	return 0, false
}

type githubConnectRequest struct {
	Grant             string `json:"grant" binding:"required"`
	RepoID            int64  `json:"repo_id" binding:"required"`
	Branch            string `json:"branch"`
	ContentRoot       string `json:"content_root"`
	PrivateVisibility string `json:"private_visibility"`
}

func validPrivateVisibility(v string) bool {
	return v == model.GitHubPrivateMembers || v == model.GitHubPrivatePublic
}

// Connect はリポジトリをサイトに連携して初回同期を開始する (POST /v1/sites/:id/github)
func (h *GitHubHandler) Connect(c *gin.Context) {
	if !h.requireEnabled(c) {
		return
	}
	site, _, ok := requireSitePerm(c, h.DB, c.Param("id"), PermManageSettings)
	if !ok {
		return
	}
	var req githubConnectRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	claims, err := h.verify("grant", req.Grant)
	if err != nil || claims["sub"] != currentUserID(c).String() || claims["site"] != site.ID.String() {
		c.JSON(http.StatusForbidden, gin.H{"error": "リポジトリの選択が無効か期限切れです。もう一度連携をやり直してください"})
		return
	}
	installationID, allowed := grantAllows(claims, req.RepoID)
	if !allowed {
		c.JSON(http.StatusForbidden, gin.H{"error": "このリポジトリへのアクセス権が確認できません"})
		return
	}
	root, err := normalizeContentRoot(req.ContentRoot)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	visibility := req.PrivateVisibility
	if visibility == "" {
		visibility = model.GitHubPrivateMembers
	}
	if !validPrivateVisibility(visibility) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "private_visibility が不正です"})
		return
	}
	branch := strings.TrimSpace(req.Branch)
	if branch != "" && !isValidBranchName(branch) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "ブランチ名が不正です"})
		return
	}

	var existing int64
	h.DB.Model(&model.GitHubConnection{}).Where("site_id = ?", site.ID).Count(&existing)
	if existing > 0 {
		c.JSON(http.StatusConflict, gin.H{"error": "このサイトは既にリポジトリと連携しています。先に連携を解除してください"})
		return
	}

	ctx := c.Request.Context()
	token, err := h.App.InstallationToken(ctx, installationID, req.RepoID)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "GitHub App のトークンを取得できません: " + err.Error()})
		return
	}
	repo, err := h.App.GetRepository(ctx, token, req.RepoID)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "リポジトリ情報を取得できません: " + err.Error()})
		return
	}
	if branch == "" {
		branch = repo.DefaultBranch
	}
	conn := &model.GitHubConnection{
		SiteID:            site.ID,
		CreatedByID:       currentUserID(c),
		InstallationID:    installationID,
		RepoID:            repo.ID,
		RepoFullName:      repo.FullName,
		RepoPrivate:       repo.Private,
		Branch:            branch,
		ContentRoot:       root,
		PrivateVisibility: visibility,
		AllowWrite:        true,
		Status:            model.GitHubStatusIdle,
	}
	if err := h.DB.Create(conn).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	h.TriggerSync(conn.ID)
	c.JSON(http.StatusCreated, gin.H{"success": true, "data": conn})
}

type githubUpdateRequest struct {
	Branch            *string `json:"branch"`
	ContentRoot       *string `json:"content_root"`
	PrivateVisibility *string `json:"private_visibility"`
	AllowWrite        *bool   `json:"allow_write"`
}

// UpdateConnection は連携設定を変更して再同期する (PATCH /v1/sites/:id/github)
func (h *GitHubHandler) UpdateConnection(c *gin.Context) {
	if !h.requireEnabled(c) {
		return
	}
	site, _, ok := requireSitePerm(c, h.DB, c.Param("id"), PermManageSettings)
	if !ok {
		return
	}
	var conn model.GitHubConnection
	if err := h.DB.Where("site_id = ?", site.ID).First(&conn).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "連携がありません"})
		return
	}
	var req githubUpdateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	updates := map[string]interface{}{"last_synced_sha": ""}
	if req.Branch != nil {
		branch := strings.TrimSpace(*req.Branch)
		if !isValidBranchName(branch) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "ブランチ名が不正です"})
			return
		}
		updates["branch"] = branch
	}
	if req.ContentRoot != nil {
		root, err := normalizeContentRoot(*req.ContentRoot)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		updates["content_root"] = root
	}
	visibilityChanged := false
	if req.PrivateVisibility != nil {
		if !validPrivateVisibility(*req.PrivateVisibility) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "private_visibility が不正です"})
			return
		}
		visibilityChanged = *req.PrivateVisibility != conn.PrivateVisibility
		updates["private_visibility"] = *req.PrivateVisibility
	}
	if req.AllowWrite != nil {
		updates["allow_write"] = *req.AllowWrite
	}
	if err := h.DB.Model(&conn).Updates(updates).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if visibilityChanged {
		if err := h.applyVisibility(&conn); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
	}
	h.TriggerSync(conn.ID)
	c.JSON(http.StatusOK, gin.H{"success": true, "data": conn})
}

// Disconnect は連携を解除する (DELETE /v1/sites/:id/github)。
// ページは削除せず Klados で編集できる通常のページに戻す。公開状態は維持する。
func (h *GitHubHandler) Disconnect(c *gin.Context) {
	site, _, ok := requireSitePerm(c, h.DB, c.Param("id"), PermManageSettings)
	if !ok {
		return
	}
	err := h.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("site_id = ?", site.ID).Delete(&model.GitHubConnection{}).Error; err != nil {
			return err
		}
		return tx.Model(&model.Page{}).Where("site_id = ? AND source = ?", site.ID, model.PageSourceGitHub).
			Updates(map[string]interface{}{"source": "", "source_sha": "", "source_commit": "", "source_draft": false}).Error
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

// Resync は手動で再同期する (POST /v1/sites/:id/github/sync)
func (h *GitHubHandler) Resync(c *gin.Context) {
	if !h.requireEnabled(c) {
		return
	}
	site, _, ok := requireSitePerm(c, h.DB, c.Param("id"), PermManageSettings)
	if !ok {
		return
	}
	var conn model.GitHubConnection
	if err := h.DB.Where("site_id = ?", site.ID).First(&conn).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "連携がありません"})
		return
	}
	h.DB.Model(&conn).Update("last_synced_sha", "")
	h.TriggerSync(conn.ID)
	c.JSON(http.StatusAccepted, gin.H{"success": true})
}

type webhookRepo struct {
	ID       int64  `json:"id"`
	FullName string `json:"full_name"`
	Private  bool   `json:"private"`
}

type webhookPayload struct {
	Action       string      `json:"action"`
	Ref          string      `json:"ref"`
	Deleted      bool        `json:"deleted"`
	Repository   webhookRepo `json:"repository"`
	Installation struct {
		ID int64 `json:"id"`
	} `json:"installation"`
	RepositoriesAdded   []webhookRepo `json:"repositories_added"`
	RepositoriesRemoved []webhookRepo `json:"repositories_removed"`
}

// Webhook は GitHub App の webhook を受ける (POST /v1/webhooks/github)。
// 署名を本文の解釈より先に検証する。処理は冪等なので再配送されても問題ない。
func (h *GitHubHandler) Webhook(c *gin.Context) {
	if !h.requireEnabled(c) {
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, maxWebhookBodyBytes))
	if err != nil {
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "payload too large"})
		return
	}
	if !h.App.VerifySignature(body, c.GetHeader("X-Hub-Signature-256")) {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid signature"})
		return
	}
	var payload webhookPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid payload"})
		return
	}

	switch c.GetHeader("X-GitHub-Event") {
	case "push":
		h.handlePush(&payload)
	case "repository":
		h.handleRepositoryEvent(c.Request.Context(), &payload)
	case "installation":
		h.handleInstallationEvent(&payload)
	case "installation_repositories":
		h.handleInstallationRepositories(&payload)
	}
	c.JSON(http.StatusAccepted, gin.H{"success": true})
}

func (h *GitHubHandler) connectionsForRepo(repoID int64) []model.GitHubConnection {
	var conns []model.GitHubConnection
	h.DB.Where("repo_id = ?", repoID).Find(&conns)
	return conns
}

func (h *GitHubHandler) handlePush(p *webhookPayload) {
	conns := h.connectionsForRepo(p.Repository.ID)
	for i := range conns {
		conn := &conns[i]
		if p.Deleted || p.Ref != "refs/heads/"+conn.Branch {
			continue
		}
		// Private である旨は安全側なので即座に反映する。逆方向は同期内で API に問い合わせて確定する。
		if p.Repository.Private && !conn.RepoPrivate {
			if err := h.applyRepoState(conn, conn.RepoFullName, true); err != nil {
				log.Printf("[GitHubSync] apply private: %v", err)
			}
		}
		h.TriggerSync(conn.ID)
	}
}

func (h *GitHubHandler) handleRepositoryEvent(ctx context.Context, p *webhookPayload) {
	conns := h.connectionsForRepo(p.Repository.ID)
	for i := range conns {
		conn := &conns[i]
		switch p.Action {
		case "privatized":
			// 非公開化は即時に反映する（再配送された古いイベントでも安全側に倒れる）
			if err := h.applyRepoState(conn, conn.RepoFullName, true); err != nil {
				log.Printf("[GitHubSync] privatize: %v", err)
			}
		case "publicized":
			// 公開化は再配送で誤って公開しないよう、ペイロードではなく API の現在値で確定する
			token, err := h.App.InstallationToken(ctx, conn.InstallationID, conn.RepoID)
			if err != nil {
				log.Printf("[GitHubSync] publicize token: %v", err)
				continue
			}
			repo, err := h.App.GetRepository(ctx, token, conn.RepoID)
			if err != nil {
				log.Printf("[GitHubSync] publicize repo: %v", err)
				continue
			}
			if err := h.applyRepoState(conn, repo.FullName, repo.Private); err != nil {
				log.Printf("[GitHubSync] publicize: %v", err)
			}
		case "renamed", "transferred":
			if err := h.applyRepoState(conn, p.Repository.FullName, conn.RepoPrivate); err != nil {
				log.Printf("[GitHubSync] rename: %v", err)
			}
		case "deleted":
			h.markDisconnected(conn.ID, "リポジトリが削除されました")
		}
	}
}

func (h *GitHubHandler) markDisconnected(connID uuid.UUID, reason string) {
	h.DB.Model(&model.GitHubConnection{}).Where("id = ?", connID).Updates(map[string]interface{}{
		"status":     model.GitHubStatusDisconnected,
		"last_error": reason,
	})
}

func (h *GitHubHandler) handleInstallationEvent(p *webhookPayload) {
	var conns []model.GitHubConnection
	h.DB.Where("installation_id = ?", p.Installation.ID).Find(&conns)
	for _, conn := range conns {
		switch p.Action {
		case "deleted", "suspend":
			h.markDisconnected(conn.ID, "GitHub App がアンインストールまたは停止されました")
		case "unsuspend":
			h.TriggerSync(conn.ID)
		}
	}
}

func (h *GitHubHandler) handleInstallationRepositories(p *webhookPayload) {
	for _, r := range p.RepositoriesRemoved {
		for _, conn := range h.connectionsForRepo(r.ID) {
			if conn.InstallationID == p.Installation.ID {
				h.markDisconnected(conn.ID, "GitHub App のアクセス対象からリポジトリが外されました")
			}
		}
	}
	for _, r := range p.RepositoriesAdded {
		for _, conn := range h.connectionsForRepo(r.ID) {
			if conn.InstallationID == p.Installation.ID {
				h.TriggerSync(conn.ID)
			}
		}
	}
}

// StartReconciler は定期的にリポジトリの公開状態と先頭コミットを確認する。
// webhook の取りこぼし（特に Private 化の通知）があってもここで追いつく。
func (h *GitHubHandler) StartReconciler(interval time.Duration) {
	if h.App == nil || !h.App.Enabled() || interval <= 0 {
		return
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for range ticker.C {
			var conns []model.GitHubConnection
			if err := h.DB.Where("status <> ?", model.GitHubStatusDisconnected).Find(&conns).Error; err != nil {
				log.Printf("[GitHubSync] reconcile list: %v", err)
				continue
			}
			for _, conn := range conns {
				h.TriggerSync(conn.ID)
			}
		}
	}()
}

// assetToken はサイト単位の期限付き画像トークンを作る（<img> は認証ヘッダーを送れないため）
func (h *GitHubHandler) assetToken(siteID uuid.UUID, exp int64) string {
	mac := hmac.New(sha256.New, []byte(h.JWTSecret))
	fmt.Fprintf(mac, "klados-github-asset:%s:%d", siteID, exp)
	return strconv.FormatInt(exp, 36) + "." + hex.EncodeToString(mac.Sum(nil))
}

func (h *GitHubHandler) validAssetToken(siteID uuid.UUID, token string) bool {
	expStr, _, found := strings.Cut(token, ".")
	if !found {
		return false
	}
	exp, err := strconv.ParseInt(expStr, 36, 64)
	if err != nil || time.Now().Unix() > exp {
		return false
	}
	return hmac.Equal([]byte(token), []byte(h.assetToken(siteID, exp)))
}

// DecoratePage は閲覧者に応じて「GitHub で開く」リンクと画像トークンを付与する。
// Private リポジトリの名前は閲覧権限のある人にのみ見せる。
func (h *GitHubHandler) DecoratePage(page *model.Page, site *model.Site, viewerHasAccess bool) {
	if h == nil || page == nil {
		return
	}
	if page.Status == model.PageStatusPrivate || page.Status == model.PageStatusDraft || (site != nil && site.IsProtected) {
		page.AssetToken = h.assetToken(page.SiteID, time.Now().Add(assetTokenTTL).Unix())
	}
	if page.Source != model.PageSourceGitHub || h.App == nil {
		return
	}
	var conn model.GitHubConnection
	if err := h.DB.Where("site_id = ?", page.SiteID).First(&conn).Error; err != nil {
		return
	}
	if conn.RepoPrivate && !viewerHasAccess {
		return
	}
	page.SourceEditable = conn.AllowWrite && h.App.Enabled()
	repoPath := page.SourcePath
	if conn.ContentRoot != "" {
		repoPath = conn.ContentRoot + "/" + repoPath
	}
	segments := strings.Split(repoPath, "/")
	for i, s := range segments {
		segments[i] = url.PathEscape(s)
	}
	page.SourceURL = fmt.Sprintf("%s/%s/blob/%s/%s", h.App.WebBaseURL(), conn.RepoFullName, url.PathEscape(conn.Branch), strings.Join(segments, "/"))
}

// MarkEditable は一覧のページに、GitHub へコミットできるかどうかを付与する
func (h *GitHubHandler) MarkEditable(siteID uuid.UUID, pages []model.Page) {
	if _, ok := h.canWrite(siteID); !ok {
		return
	}
	for i := range pages {
		pages[i].SourceEditable = pages[i].Source == model.PageSourceGitHub
	}
}

// ServeAsset はリポジトリから取り込んだ画像を配信する (GET /v1/public/sites/:slug/assets/*path)
func (h *GitHubHandler) ServeAsset(c *gin.Context) {
	var site model.Site
	slug := c.Param("slug")
	if err := h.DB.Where("(LOWER(slug) = LOWER(?) OR LOWER(custom_domain) = LOWER(?)) AND is_public = ?", slug, slug, true).First(&site).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
		return
	}
	assetPath := strings.TrimPrefix(c.Param("path"), "/")
	if !isSafeRepoPath(assetPath) || h.Storage == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
		return
	}
	var asset model.GitHubAsset
	if err := h.DB.Where("site_id = ? AND path = ?", site.ID, assetPath).First(&asset).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
		return
	}
	restricted := asset.Private || site.IsProtected
	if restricted && !h.validAssetToken(site.ID, c.Query("t")) {
		// 存在の有無を区別させない
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
		return
	}
	rc, size, _, err := h.Storage.Get(c.Request.Context(), asset.StorageKey)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
		return
	}
	defer rc.Close()
	if restricted {
		c.Header("Cache-Control", "private, no-store")
	} else {
		c.Header("Cache-Control", "public, max-age=300")
	}
	contentType := applySafeServeHeaders(c, asset.MimeType)
	if strings.Contains(contentType, "svg") {
		c.Header("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	}
	c.DataFromReader(http.StatusOK, size, contentType, rc, nil)
}
