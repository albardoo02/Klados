package handler

import (
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/klados/api/internal/model"
	"gorm.io/gorm"
)

type PageHandler struct {
	DB     *gorm.DB
	GitHub *GitHubHandler
}

type createPageRequest struct {
	ParentID   *uuid.UUID `json:"parent_id"`
	Slug       string     `json:"slug" binding:"required"`
	Title      string     `json:"title" binding:"required"`
	Content    string     `json:"content"`
	Categories []string   `json:"categories"`
}

type updatePageRequest struct {
	Title      *string          `json:"title"`
	Slug       *string          `json:"slug"`
	Content    *string          `json:"content"`
	Status     model.PageStatus `json:"status"`
	Categories *[]string        `json:"categories"`
	// GitHub 管理ページ用: 編集を始めた時点の blob SHA とコミットメッセージ
	BaseSHA       string `json:"base_sha"`
	CommitMessage string `json:"commit_message"`
}

func toPageAuthorSummary(u *model.User) *model.PageAuthorSummary {
	if u == nil || u.ID == uuid.Nil {
		return nil
	}
	displayName := strings.TrimSpace(u.DisplayName)
	if displayName == "" {
		displayName = u.Username
	}
	return &model.PageAuthorSummary{
		ID:          u.ID,
		Username:    u.Username,
		DisplayName: displayName,
		AvatarURL:   u.AvatarURL,
	}
}

// PopulateSinglePageAuthor resolves CreatedBy and UpdatedBy for a single page,
// falling back to latest PageVersion.UserID or Site.UserID when UpdatedByID is not set.
func PopulateSinglePageAuthor(db *gorm.DB, page *model.Page) {
	if db == nil || page == nil {
		return
	}
	PopulatePageAuthors(db, []model.Page{*page})
}

// PopulatePageAuthors batch-resolves CreatedBy and UpdatedBy for a slice of pages.
func PopulatePageAuthors(db *gorm.DB, pages []model.Page) {
	if db == nil || len(pages) == 0 {
		return
	}

	userIDs := make(map[uuid.UUID]bool)
	siteIDs := make(map[uuid.UUID]bool)
	missingUpdaterPageIDs := make([]uuid.UUID, 0)

	for i := range pages {
		p := &pages[i]
		if p.SiteID != uuid.Nil {
			siteIDs[p.SiteID] = true
		}
		if p.CreatedByID != nil && *p.CreatedByID != uuid.Nil {
			userIDs[*p.CreatedByID] = true
		}
		if p.UpdatedByID != nil && *p.UpdatedByID != uuid.Nil {
			userIDs[*p.UpdatedByID] = true
		} else if p.ID != uuid.Nil {
			missingUpdaterPageIDs = append(missingUpdaterPageIDs, p.ID)
		}
	}

	// Fallback 1: check latest PageVersion for pages without UpdatedByID
	latestVersionUser := make(map[uuid.UUID]uuid.UUID)
	if len(missingUpdaterPageIDs) > 0 {
		var versions []model.PageVersion
		db.Where("page_id IN ?", missingUpdaterPageIDs).Order("version desc").Find(&versions)
		for _, v := range versions {
			if _, exists := latestVersionUser[v.PageID]; !exists && v.UserID != uuid.Nil {
				latestVersionUser[v.PageID] = v.UserID
				userIDs[v.UserID] = true
			}
		}
	}

	// Fallback 2: check Site owner
	siteOwnerMap := make(map[uuid.UUID]uuid.UUID)
	if len(siteIDs) > 0 {
		sList := make([]uuid.UUID, 0, len(siteIDs))
		for id := range siteIDs {
			sList = append(sList, id)
		}
		var sites []model.Site
		db.Select("id, user_id").Where("id IN ?", sList).Find(&sites)
		for _, s := range sites {
			if s.UserID != uuid.Nil {
				siteOwnerMap[s.ID] = s.UserID
				userIDs[s.UserID] = true
			}
		}
	}

	if len(userIDs) == 0 {
		return
	}

	uList := make([]uuid.UUID, 0, len(userIDs))
	for id := range userIDs {
		uList = append(uList, id)
	}
	var users []model.User
	db.Where("id IN ?", uList).Find(&users)
	userMap := make(map[uuid.UUID]*model.PageAuthorSummary, len(users))
	for i := range users {
		userMap[users[i].ID] = toPageAuthorSummary(&users[i])
	}

	for i := range pages {
		p := &pages[i]
		// Resolve UpdatedBy
		var updUID uuid.UUID
		if p.UpdatedByID != nil && *p.UpdatedByID != uuid.Nil {
			updUID = *p.UpdatedByID
		} else if vUID, ok := latestVersionUser[p.ID]; ok {
			updUID = vUID
		} else if ownerUID, ok := siteOwnerMap[p.SiteID]; ok {
			updUID = ownerUID
		}
		if updUID != uuid.Nil {
			p.UpdatedBy = userMap[updUID]
		}

		// Resolve CreatedBy
		var crtUID uuid.UUID
		if p.CreatedByID != nil && *p.CreatedByID != uuid.Nil {
			crtUID = *p.CreatedByID
		} else if ownerUID, ok := siteOwnerMap[p.SiteID]; ok {
			crtUID = ownerUID
		}
		if crtUID != uuid.Nil {
			p.CreatedBy = userMap[crtUID]
		}
	}
}

func (h *PageHandler) List(c *gin.Context) {
	siteID := c.Param("id")
	if siteID == "" {
		siteID = c.Param("siteId")
	}
	// 権限のない閲覧者には下書き・非公開ページを見せず、非公開/パスワード保護サイトは一覧自体を拒否する
	site, isMember, ok := resolveSiteReadScope(c, h.DB, siteID)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "site not found"})
		return
	}
	query := h.DB.Where("site_id = ? AND deleted_at IS NULL", site.ID)
	if !isMember {
		query = query.Where("status = ?", model.PageStatusPublished)
	}
	pages := make([]model.Page, 0)
	if err := query.Order("position asc").Find(&pages).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	for i := range pages {
		PopulatePageCategories(&pages[i])
	}
	PopulatePageAuthors(h.DB, pages)
	h.GitHub.MarkEditable(site.ID, pages)
	c.JSON(http.StatusOK, gin.H{"success": true, "data": pages})
}

func (h *PageHandler) Create(c *gin.Context) {
	userID := c.GetString("user_id")
	siteID := c.Param("id")
	if siteID == "" {
		siteID = c.Param("siteId")
	}

	site, _, ok := requireSitePerm(c, h.DB, siteID, PermEditPages)
	if !ok {
		return
	}

	var req createPageRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	sUID := site.ID
	uUID, _ := uuid.Parse(userID)

	slug, err := NormalizePageSlug(req.Slug)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	var dupCount int64
	h.DB.Model(&model.Page{}).
		Where("site_id = ? AND LOWER(slug) = LOWER(?) AND deleted_at IS NULL", sUID, slug).
		Count(&dupCount)
	if dupCount > 0 {
		c.JSON(http.StatusConflict, gin.H{"error": "指定されたスラッグは既にこのサイト内の別ページで使用されています"})
		return
	}

	if req.ParentID != nil {
		if *req.ParentID == uuid.Nil {
			req.ParentID = nil
		} else {
			var parentCount int64
			h.DB.Model(&model.Page{}).Where("id = ? AND site_id = ? AND deleted_at IS NULL", *req.ParentID, sUID).Count(&parentCount)
			if parentCount == 0 {
				c.JSON(http.StatusBadRequest, gin.H{"error": "親ページが見つかりません"})
				return
			}
		}
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "タイトルを入力してください"})
		return
	}

	page := &model.Page{
		SiteID:   sUID,
		ParentID: req.ParentID,
		Slug:     slug,
		Title:    title,
		Content:  req.Content,
		Status:   model.PageStatusDraft,
	}
	if uUID != uuid.Nil {
		page.CreatedByID = &uUID
		page.UpdatedByID = &uUID
	}
	if len(req.Categories) > 0 {
		page.SetFrontmatterCategories(req.Categories)
	}

	// リポジトリと連携中のサイトでは、新しいページもファイルとしてコミットする
	if conn, writable := h.GitHub.canWrite(sUID); writable {
		if err := h.GitHub.CommitNewPage(c.Request.Context(), conn, page, req.Categories, uUID); err != nil {
			respondCommitError(c, err)
			return
		}
		h.GitHub.DecoratePage(page, site, true)
		c.JSON(http.StatusCreated, gin.H{"success": true, "data": page})
		return
	}

	if err := h.DB.Create(page).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	_ = SyncPageCategories(h.DB, page)
	tmp := []model.Page{*page}
	PopulatePageAuthors(h.DB, tmp)
	page.CreatedBy = tmp[0].CreatedBy
	page.UpdatedBy = tmp[0].UpdatedBy

	c.JSON(http.StatusCreated, gin.H{"success": true, "data": page})
}

func (h *PageHandler) Get(c *gin.Context) {
	id := c.Param("id")
	var page model.Page
	if err := h.DB.Where("id = ? AND deleted_at IS NULL", id).First(&page).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "page not found"})
		return
	}
	if !canViewPage(c, h.DB, &page) {
		c.JSON(http.StatusNotFound, gin.H{"error": "page not found"})
		return
	}
	PopulatePageCategories(&page)
	tmp := []model.Page{page}
	PopulatePageAuthors(h.DB, tmp)
	page.CreatedBy = tmp[0].CreatedBy
	page.UpdatedBy = tmp[0].UpdatedBy
	h.GitHub.DecoratePage(&page, nil, viewerHasSiteAccess(c, h.DB, page.SiteID.String()))
	c.JSON(http.StatusOK, gin.H{"success": true, "data": page})
}

func (h *PageHandler) Update(c *gin.Context) {
	id := c.Param("id")
	userIDStr := c.GetString("user_id")
	userID, _ := uuid.Parse(userIDStr)

	pagePtr, access, ok := requirePagePerm(c, h.DB, id, PermEditPages, false)
	if !ok {
		return
	}
	page := *pagePtr

	var req updatePageRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	if req.Status != "" && !isEditableStatus(req.Status) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "不正なステータスです"})
		return
	}
	if req.Status != "" && req.Status != page.Status {
		if !access.Can(PermPublishPages) {
			c.JSON(http.StatusForbidden, gin.H{"error": "ページの公開ステータスを変更する権限がありません"})
			return
		}
	}

	if isGitHubManaged(&page) {
		h.updateManagedPage(c, &page, &req, userID)
		return
	}

	// コンテンツに変更がある場合のみ、変更前の内容を新しいバージョンとして履歴に保存する
	var previousContent *string
	if req.Content != nil && *req.Content != page.Content {
		prev := page.Content
		previousContent = &prev
		page.Content = *req.Content
	}

	if req.Title != nil && strings.TrimSpace(*req.Title) != "" {
		page.Title = strings.TrimSpace(*req.Title)
	}

	if req.Slug != nil && strings.Trim(strings.TrimSpace(*req.Slug), "/") != "" && strings.TrimPrefix(strings.TrimSpace(*req.Slug), "/") != page.Slug {
		newSlug, err := NormalizePageSlug(*req.Slug)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		if newSlug != page.Slug {
			var dupCount int64
			h.DB.Model(&model.Page{}).
				Where("site_id = ? AND LOWER(slug) = LOWER(?) AND id != ? AND deleted_at IS NULL", page.SiteID, newSlug, page.ID).
				Count(&dupCount)
			if dupCount > 0 {
				c.JSON(http.StatusConflict, gin.H{"error": "指定されたスラッグは既にこのサイト内の別ページで使用されています"})
				return
			}
			page.Slug = newSlug
		}
	}

	if req.Categories != nil {
		page.SetFrontmatterCategories(*req.Categories)
	}

	if req.Status != "" {
		page.Status = req.Status
		if req.Status == model.PageStatusPublished && page.PublishedAt == nil {
			now := time.Now()
			page.PublishedAt = &now
		}
	}

	if userID != uuid.Nil {
		page.UpdatedByID = &userID
		if page.CreatedByID == nil || *page.CreatedByID == uuid.Nil {
			page.CreatedByID = &userID
		}
	}

	if err := h.DB.Transaction(func(tx *gorm.DB) error {
		if previousContent != nil {
			if err := createPageVersion(tx, page.ID, userID, *previousContent); err != nil {
				return err
			}
		}
		return tx.Save(&page).Error
	}); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "ページの保存に失敗しました"})
		return
	}
	_ = SyncPageCategories(h.DB, &page)
	tmp := []model.Page{page}
	PopulatePageAuthors(h.DB, tmp)
	page.CreatedBy = tmp[0].CreatedBy
	page.UpdatedBy = tmp[0].UpdatedBy
	c.JSON(http.StatusOK, gin.H{"success": true, "data": page})
}

// isEditableStatus は API から設定できるページステータスかを返す（trashed は削除 API 専用）
func isEditableStatus(status model.PageStatus) bool {
	switch status {
	case model.PageStatusDraft, model.PageStatusPublished, model.PageStatusPrivate:
		return true
	}
	return false
}

// createPageVersion は次のバージョン番号で履歴を追加する。呼び出し側のトランザクション内で使う。
func createPageVersion(tx *gorm.DB, pageID, userID uuid.UUID, content string) error {
	var maxVer struct{ Max int }
	if err := tx.Model(&model.PageVersion{}).Select("COALESCE(MAX(version), 0) as max").Where("page_id = ?", pageID).Scan(&maxVer).Error; err != nil {
		return err
	}
	return tx.Create(&model.PageVersion{
		PageID:  pageID,
		UserID:  userID,
		Content: content,
		Version: maxVer.Max + 1,
	}).Error
}

func (h *PageHandler) Delete(c *gin.Context) {
	id := c.Param("id")
	page, access, ok := requirePagePerm(c, h.DB, id, PermView, false)
	if !ok {
		return
	}
	// PermDeletePages または PermEditPages を持つメンバーにソフトデリートを許可する
	if !access.Can(PermDeletePages) && !access.Can(PermEditPages) {
		c.JSON(http.StatusForbidden, gin.H{"error": "ページを削除する権限がありません"})
		return
	}
	if isGitHubManaged(page) {
		if err := h.GitHub.CommitPageDelete(c.Request.Context(), page, currentUserID(c)); err != nil {
			respondCommitError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"success": true})
		return
	}
	now := time.Now()
	result := h.DB.Model(&model.Page{}).Where("id = ?", id).Updates(map[string]interface{}{
		"deleted_at": now,
		"status":     model.PageStatusTrashed,
	})
	if result.RowsAffected == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "page not found"})
		return
	}
	h.DB.Where("page_id = ?", id).Delete(&model.PageCategory{})
	c.JSON(http.StatusOK, gin.H{"success": true})
}

func (h *PageHandler) GetVersions(c *gin.Context) {
	id := c.Param("id")
	var page model.Page
	if err := h.DB.Where("id = ?", id).First(&page).Error; err != nil || !canViewPage(c, h.DB, &page) {
		c.JSON(http.StatusNotFound, gin.H{"error": "page not found"})
		return
	}
	versions := make([]model.PageVersion, 0)
	h.DB.Where("page_id = ?", id).Order("version desc").Limit(50).Find(&versions)

	userIDs := make(map[uuid.UUID]bool)
	for _, v := range versions {
		if v.UserID != uuid.Nil {
			userIDs[v.UserID] = true
		}
	}
	if len(userIDs) > 0 {
		uList := make([]uuid.UUID, 0, len(userIDs))
		for uid := range userIDs {
			uList = append(uList, uid)
		}
		var users []model.User
		h.DB.Where("id IN ?", uList).Find(&users)
		uMap := make(map[uuid.UUID]*model.PageAuthorSummary, len(users))
		for i := range users {
			uMap[users[i].ID] = toPageAuthorSummary(&users[i])
		}
		for i := range versions {
			versions[i].User = uMap[versions[i].UserID]
		}
	}

	c.JSON(http.StatusOK, gin.H{"success": true, "data": versions})
}

func (h *PageHandler) ListPublicBySlug(c *gin.Context) {
	slug := c.Param("slug")
	var site model.Site
	if err := h.DB.Where("(LOWER(slug) = LOWER(?) OR LOWER(custom_domain) = LOWER(?)) AND is_public = ?", slug, slug, true).First(&site).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "site not found"})
		return
	}

	if !CheckSiteAccess(c, &site) {
		return
	}

	pages := make([]model.Page, 0)
	if err := h.DB.Where("site_id = ? AND status IN ? AND deleted_at IS NULL", site.ID, viewableStatuses(c, h.DB, &site)).
		Order("position asc, created_at asc").Find(&pages).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	for i := range pages {
		PopulatePageCategories(&pages[i])
	}
	PopulatePageAuthors(h.DB, pages)
	c.JSON(http.StatusOK, gin.H{"success": true, "data": pages})
}

func (h *PageHandler) GetPublicPage(c *gin.Context) {
	siteSlug := c.Param("slug")
	rawPageSlug := c.Param("pageSlug")

	// If route matches /sites/:slug/pages/*pageSlug/comments, delegate to CommentHandler.ListPublic
	// (ただし "Skills/comments" のように同名のページが実在する場合はページを返す)
	if (strings.HasSuffix(rawPageSlug, "/comments") || rawPageSlug == "/comments" || rawPageSlug == "comments") &&
		!h.pageExistsAtSlug(siteSlug, strings.Trim(rawPageSlug, "/")) {
		commentH := &CommentHandler{DB: h.DB}
		commentH.ListPublic(c)
		return
	}

	var site model.Site
	if err := h.DB.Where("(LOWER(slug) = LOWER(?) OR LOWER(custom_domain) = LOWER(?)) AND is_public = ?", siteSlug, siteSlug, true).First(&site).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "site not found"})
		return
	}

	if !CheckSiteAccess(c, &site) {
		return
	}

	statuses := viewableStatuses(c, h.DB, &site)

	pageSlug := strings.Trim(rawPageSlug, "/")
	unescaped, _ := url.PathUnescape(pageSlug)

	// .md / .markdown 拡張子と相対パス記号 "./" の除去
	trimmedSlug := strings.TrimPrefix(pageSlug, "./")
	trimmedSlug = strings.TrimSuffix(trimmedSlug, ".md")
	trimmedSlug = strings.TrimSuffix(trimmedSlug, ".markdown")
	trimmedSlug = strings.Trim(trimmedSlug, "/")

	lowerTrimmed := strings.ToLower(trimmedSlug)
	isHomeLike := pageSlug == "" || pageSlug == "index" ||
		lowerTrimmed == "" || lowerTrimmed == "index" || lowerTrimmed == "home" || lowerTrimmed == "readme"

	var page model.Page
	var err error
	if isHomeLike {
		err = h.DB.Where("site_id = ? AND LOWER(slug) IN ('index', 'home', 'readme', '') AND status IN ? AND deleted_at IS NULL",
			site.ID, statuses).Order("position asc, created_at asc").First(&page).Error
		if err != nil {
			err = h.DB.Where("site_id = ? AND status IN ? AND deleted_at IS NULL", site.ID, statuses).
				Order("position asc, created_at asc").First(&page).Error
		}
	} else {
		possibleSlugs := []string{pageSlug, "/" + pageSlug}
		if trimmedSlug != "" && trimmedSlug != pageSlug {
			possibleSlugs = append(possibleSlugs, trimmedSlug, "/"+trimmedSlug)
		}
		if unescaped != "" && unescaped != pageSlug {
			possibleSlugs = append(possibleSlugs, unescaped, "/"+unescaped)
			unescapedTrimmed := strings.TrimPrefix(unescaped, "./")
			unescapedTrimmed = strings.TrimSuffix(unescapedTrimmed, ".md")
			unescapedTrimmed = strings.TrimSuffix(unescapedTrimmed, ".markdown")
			unescapedTrimmed = strings.Trim(unescapedTrimmed, "/")
			if unescapedTrimmed != "" && unescapedTrimmed != unescaped {
				possibleSlugs = append(possibleSlugs, unescapedTrimmed, "/"+unescapedTrimmed)
			}
		}
		err = h.DB.Where("site_id = ? AND slug IN ? AND status IN ? AND deleted_at IS NULL",
			site.ID, possibleSlugs, statuses).First(&page).Error
	}

	if err != nil {
		lowerSlug := strings.ToLower(pageSlug)
		lowerUnescaped := strings.ToLower(unescaped)
		if strings.HasPrefix(lowerSlug, "category:") || strings.HasPrefix(lowerSlug, "カテゴリ:") ||
			strings.HasPrefix(lowerUnescaped, "category:") || strings.HasPrefix(lowerUnescaped, "カテゴリ:") {
			title := pageSlug
			if unescaped != "" {
				title = unescaped
			}
			syntheticPage := model.Page{
				ID:        uuid.Nil,
				SiteID:    site.ID,
				Slug:      pageSlug,
				Title:     title,
				Content:   "",
				Status:    model.PageStatusPublished,
				CreatedAt: time.Now(),
				UpdatedAt: time.Now(),
			}
			c.JSON(http.StatusOK, gin.H{"success": true, "data": syntheticPage})
			return
		}
		c.JSON(http.StatusNotFound, gin.H{"error": "page not found"})
		return
	}

	PopulatePageCategories(&page)
	tmp := []model.Page{page}
	PopulatePageAuthors(h.DB, tmp)
	page.CreatedBy = tmp[0].CreatedBy
	page.UpdatedBy = tmp[0].UpdatedBy
	h.GitHub.DecoratePage(&page, &site, viewerHasSiteAccess(c, h.DB, site.ID.String()))
	c.JSON(http.StatusOK, gin.H{"success": true, "data": page})
}

// pageExistsAtSlug は公開されているページがそのスラッグに実在するかを返す
func (h *PageHandler) pageExistsAtSlug(siteSlug, pageSlug string) bool {
	var count int64
	h.DB.Table("pages").
		Joins("JOIN sites ON sites.id = pages.site_id").
		Where("(LOWER(sites.slug) = LOWER(?) OR LOWER(sites.custom_domain) = LOWER(?)) AND pages.slug = ? AND pages.deleted_at IS NULL AND pages.status = ?",
			siteSlug, siteSlug, pageSlug, model.PageStatusPublished).
		Count(&count)
	return count > 0
}

// ListTrash lists soft-deleted pages for a site (GET /v1/sites/:id/trash)
func (h *PageHandler) ListTrash(c *gin.Context) {
	siteID := c.Param("id")
	if siteID == "" {
		siteID = c.Param("siteId")
	}
	if _, _, ok := requireSitePerm(c, h.DB, siteID, PermView); !ok {
		return
	}
	pages := make([]model.Page, 0)
	if err := h.DB.Where("site_id = ? AND deleted_at IS NOT NULL", siteID).
		Order("deleted_at desc").Find(&pages).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	PopulatePageAuthors(h.DB, pages)
	c.JSON(http.StatusOK, gin.H{"success": true, "data": pages})
}

// Restore restores a soft-deleted page (POST /v1/pages/:id/restore)
func (h *PageHandler) Restore(c *gin.Context) {
	id := c.Param("id")
	pagePtr, access, ok := requirePagePerm(c, h.DB, id, PermView, true)
	if !ok {
		return
	}
	if !access.Can(PermDeletePages) && !access.Can(PermEditPages) {
		c.JSON(http.StatusForbidden, gin.H{"error": "ページを復元する権限がありません"})
		return
	}
	page := *pagePtr
	if page.DeletedAt == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "このページはゴミ箱にありません"})
		return
	}
	// 削除後に同じスラッグのページが作られていると、復元で重複スラッグが生じる
	var dupCount int64
	h.DB.Model(&model.Page{}).
		Where("site_id = ? AND LOWER(slug) = LOWER(?) AND id != ? AND deleted_at IS NULL", page.SiteID, page.Slug, page.ID).
		Count(&dupCount)
	if dupCount > 0 {
		c.JSON(http.StatusConflict, gin.H{"error": "同じスラッグのページが既に存在するため復元できません。先に既存ページのスラッグを変更してください"})
		return
	}
	if isGitHubManaged(&page) {
		if err := h.GitHub.CommitPageRestore(c.Request.Context(), &page, currentUserID(c)); err != nil {
			respondCommitError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"success": true, "data": page})
		return
	}

	if err := h.DB.Model(&model.Page{}).Where("id = ?", id).Updates(map[string]interface{}{
		"deleted_at": nil,
		"status":     model.PageStatusDraft,
	}).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	page.DeletedAt = nil
	page.Status = model.PageStatusDraft
	_ = SyncPageCategories(h.DB, &page)
	tmp := []model.Page{page}
	PopulatePageAuthors(h.DB, tmp)
	page.CreatedBy = tmp[0].CreatedBy
	page.UpdatedBy = tmp[0].UpdatedBy
	c.JSON(http.StatusOK, gin.H{"success": true, "data": page})
}

func (h *PageHandler) Revert(c *gin.Context) {
	id := c.Param("id")
	verStr := c.Param("ver")
	userIDStr := c.GetString("user_id")
	userID, _ := uuid.Parse(userIDStr)

	ver, err := strconv.Atoi(verStr)
	if err != nil || ver <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid version"})
		return
	}

	pagePtr, _, ok := requirePagePerm(c, h.DB, id, PermEditPages, false)
	if !ok {
		return
	}
	page := *pagePtr

	var targetVersion model.PageVersion
	if err := h.DB.Where("page_id = ? AND version = ?", page.ID, ver).First(&targetVersion).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "version not found"})
		return
	}

	if isGitHubManaged(&page) {
		edit := managedEdit{
			Content: &targetVersion.Content,
			Message: fmt.Sprintf("Revert %s to version %d via Klados", page.SourcePath, ver),
		}
		if _, err := h.GitHub.CommitPageEdit(c.Request.Context(), &page, edit, userID); err != nil {
			respondCommitError(c, err)
			return
		}
		h.GitHub.DecoratePage(&page, nil, true)
		c.JSON(http.StatusOK, gin.H{"success": true, "data": page})
		return
	}

	// 現在の内容を新しいバージョンとして保存し、指定バージョンの内容にロールバックする
	currentContent := page.Content
	page.Content = targetVersion.Content
	if userID != uuid.Nil {
		page.UpdatedByID = &userID
	}
	if err := h.DB.Transaction(func(tx *gorm.DB) error {
		if err := createPageVersion(tx, page.ID, userID, currentContent); err != nil {
			return err
		}
		return tx.Save(&page).Error
	}); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	_ = SyncPageCategories(h.DB, &page)
	tmp := []model.Page{page}
	PopulatePageAuthors(h.DB, tmp)
	page.CreatedBy = tmp[0].CreatedBy
	page.UpdatedBy = tmp[0].UpdatedBy
	c.JSON(http.StatusOK, gin.H{"success": true, "data": page})
}

type SearchResult struct {
	ID        uuid.UUID        `json:"id"`
	SiteID    uuid.UUID        `json:"site_id"`
	Slug      string           `json:"slug"`
	Title     string           `json:"title"`
	Snippet   string           `json:"snippet"`
	Highlight string           `json:"highlight"`
	Status    model.PageStatus `json:"status"`
	UpdatedAt time.Time        `json:"updated_at"`
}

// truncateRunes は s の先頭 max バイト以内を、UTF-8 の文字境界を壊さずに切り出す。
func truncateRunes(s string, max int) string {
	if len(s) <= max {
		return s
	}
	for max > 0 && !utf8.RuneStart(s[max]) {
		max--
	}
	return s[:max]
}

// highlightHTML は text を HTML エスケープしたうえで、re に一致した部分を <mark> で囲む。
// 検索結果は dangerouslySetInnerHTML で描画されるため、本文由来の HTML は必ず無害化する。
func highlightHTML(text string, re *regexp.Regexp) (string, bool) {
	if re == nil {
		return html.EscapeString(text), false
	}
	locs := re.FindAllStringIndex(text, -1)
	if len(locs) == 0 {
		return html.EscapeString(text), false
	}
	var sb strings.Builder
	last := 0
	for _, loc := range locs {
		sb.WriteString(html.EscapeString(text[last:loc[0]]))
		sb.WriteString("<mark>")
		sb.WriteString(html.EscapeString(text[loc[0]:loc[1]]))
		sb.WriteString("</mark>")
		last = loc[1]
	}
	sb.WriteString(html.EscapeString(text[last:]))
	return sb.String(), true
}

// GenerateSnippetAndHighlight は検索結果用のプレーンなスニペットと、
// HTML エスケープ済みで一致箇所を <mark> で囲んだハイライト文字列を返す。
func GenerateSnippetAndHighlight(content, title, query string) (string, string) {
	if query == "" {
		snippet := content
		if len(snippet) > 150 {
			snippet = truncateRunes(snippet, 150) + "..."
		}
		return snippet, html.EscapeString(snippet)
	}

	re, err := regexp.Compile("(?i)" + regexp.QuoteMeta(query))
	if err != nil {
		re = nil
	}

	if re != nil {
		if loc := re.FindStringIndex(content); loc != nil {
			start := loc[0] - 50
			prefix := "..."
			if start <= 0 {
				start = 0
				prefix = ""
			}
			for start > 0 && !utf8.RuneStart(content[start]) {
				start++
			}
			end := loc[1] + 80
			suffix := "..."
			if end >= len(content) {
				end = len(content)
				suffix = ""
			}
			for end < len(content) && !utf8.RuneStart(content[end]) {
				end--
			}

			rawSnippet := strings.TrimSpace(content[start:end])
			hl, _ := highlightHTML(rawSnippet, re)
			return prefix + rawSnippet + suffix, prefix + hl + suffix
		}
	}

	rawSnippet := content
	suffix := ""
	if len(content) > 150 {
		rawSnippet = truncateRunes(content, 150)
		suffix = "..."
	}

	snippet := strings.TrimSpace(rawSnippet) + suffix
	if snippet == "" {
		snippet = title
	}
	if hl, matched := highlightHTML(title, re); matched {
		return snippet, hl
	}
	return snippet, html.EscapeString(snippet)
}

func (h *PageHandler) Search(c *gin.Context) {
	siteID := c.Param("id")
	if siteID == "" {
		siteID = c.Param("siteId")
	}

	q := strings.TrimSpace(c.Query("q"))
	if q == "" {
		c.JSON(http.StatusOK, gin.H{"success": true, "data": []SearchResult{}})
		return
	}

	if utf8.RuneCountInString(q) > 200 {
		q = string([]rune(q)[:200])
	}

	site, isMember, ok := resolveSiteReadScope(c, h.DB, siteID)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "site not found"})
		return
	}

	var pages []model.Page
	likeEscaper := strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`)
	pattern := "%" + likeEscaper.Replace(strings.ToLower(q)) + "%"
	query := h.DB.Where("site_id = ? AND deleted_at IS NULL AND (LOWER(title) LIKE ? OR LOWER(content) LIKE ?)",
		site.ID, pattern, pattern)
	if !isMember {
		query = query.Where("status = ?", model.PageStatusPublished)
	}
	// 本文を丸ごと読み込むため、巨大サイトでもメモリを使い切らないよう件数を制限する
	if err := query.Order("updated_at desc").Limit(100).Find(&pages).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	results := make([]SearchResult, 0, len(pages))
	for _, p := range pages {
		snippet, highlight := GenerateSnippetAndHighlight(p.Content, p.Title, q)
		results = append(results, SearchResult{
			ID:        p.ID,
			SiteID:    p.SiteID,
			Slug:      p.Slug,
			Title:     p.Title,
			Snippet:   snippet,
			Highlight: highlight,
			Status:    p.Status,
			UpdatedAt: p.UpdatedAt,
		})
	}

	c.JSON(http.StatusOK, gin.H{"success": true, "data": results})
}

// updateManagedPage は GitHub 管理ページの変更をコミットする
func (h *PageHandler) updateManagedPage(c *gin.Context, page *model.Page, req *updatePageRequest, userID uuid.UUID) {
	edit := managedEdit{Content: req.Content, Categories: req.Categories, BaseSHA: req.BaseSHA, Message: req.CommitMessage}
	if req.Title != nil {
		if title := strings.TrimSpace(*req.Title); title != "" {
			edit.Title = &title
		}
	}
	if req.Slug != nil && strings.Trim(strings.TrimSpace(*req.Slug), "/") != "" {
		slug, err := NormalizePageSlug(*req.Slug)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		edit.Slug = &slug
	}
	if req.Status == model.PageStatusDraft || req.Status == model.PageStatusPublished {
		draft := req.Status == model.PageStatusDraft
		edit.Draft = &draft
	}
	merged, err := h.GitHub.CommitPageEdit(c.Request.Context(), page, edit, userID)
	if err != nil {
		respondCommitError(c, err)
		return
	}
	PopulatePageCategories(page)
	tmp := []model.Page{*page}
	PopulatePageAuthors(h.DB, tmp)
	page.CreatedBy = tmp[0].CreatedBy
	page.UpdatedBy = tmp[0].UpdatedBy
	h.GitHub.DecoratePage(page, nil, true)
	c.JSON(http.StatusOK, gin.H{"success": true, "data": page, "merged": merged})
}

type moveFolderRequest struct {
	From string `json:"from" binding:"required"`
	To   string `json:"to"`
}

// MoveFolder はフォルダ配下のページをまとめて移動する (POST /v1/sites/:id/folders/move)。
// フォルダの実体はスラッグのパス要素なので、配下のスラッグを書き換えるだけで済む。
func (h *PageHandler) MoveFolder(c *gin.Context) {
	site, _, ok := requireSitePerm(c, h.DB, c.Param("id"), PermEditPages)
	if !ok {
		return
	}
	var req moveFolderRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	from, err := NormalizePageSlug(req.From)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	to, err := NormalizeFolderPath(req.To)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if to == from {
		c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"moved": 0}})
		return
	}

	var all []model.Page
	if err := h.DB.Where("site_id = ? AND deleted_at IS NULL", site.ID).Find(&all).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	newSlugs := make(map[uuid.UUID]string)
	managed := make([]*model.Page, 0)
	for i := range all {
		p := &all[i]
		if p.Slug != from && !strings.HasPrefix(p.Slug, from+"/") {
			continue
		}
		if isGitHubManaged(p) {
			managed = append(managed, p)
		}
		rest := strings.TrimPrefix(strings.TrimPrefix(p.Slug, from), "/")
		switch {
		case rest != "" && to != "":
			newSlugs[p.ID] = to + "/" + rest
		case rest != "":
			newSlugs[p.ID] = rest
		case to != "":
			newSlugs[p.ID] = to
		default:
			// フォルダのトップページをルートへ移す場合はフォルダ名をページ名として残す
			newSlugs[p.ID] = from[strings.LastIndex(from, "/")+1:]
		}
	}
	if len(newSlugs) == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "フォルダが見つかりません"})
		return
	}
	// 移動するページ同士の移動先が衝突しないか（例: "a" と "a/a" をルートへ移すと両方 "a" になる）
	seenTargets := make(map[string]bool, len(newSlugs))
	for _, next := range newSlugs {
		key := strings.ToLower(next)
		if seenTargets[key] {
			c.JSON(http.StatusConflict, gin.H{"error": "移動後に同じ名前のページが重複します: " + next})
			return
		}
		seenTargets[key] = true
	}
	for i := range all {
		if _, moving := newSlugs[all[i].ID]; moving {
			continue
		}
		for _, next := range newSlugs {
			if strings.EqualFold(all[i].Slug, next) {
				c.JSON(http.StatusConflict, gin.H{"error": "移動先に同じ名前のページがあります: " + next})
				return
			}
		}
	}

	// GitHub 管理のページが含まれる場合は先にコミットする。失敗すれば DB は変更しない
	var moved *folderMoveResult
	if len(managed) > 0 {
		if moved, err = h.GitHub.CommitFolderMove(c.Request.Context(), site.ID, from, to, managed, newSlugs, currentUserID(c)); err != nil {
			respondCommitError(c, err)
			return
		}
	}

	err = h.DB.Transaction(func(tx *gorm.DB) error {
		for id, next := range newSlugs {
			updates := map[string]interface{}{"slug": next}
			if moved != nil {
				if rel, ok := moved.Paths[id]; ok {
					updates["source_path"] = rel
					updates["source_commit"] = moved.Commit
				}
			}
			if err := tx.Model(&model.Page{}).Where("id = ?", id).Updates(updates).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"moved": len(newSlugs)}})
}
