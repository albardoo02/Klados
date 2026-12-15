package handler

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/klados/api/internal/mdcompat"
	"github.com/klados/api/internal/middleware"
	"github.com/klados/api/internal/model"
	"golang.org/x/crypto/bcrypt"
	"gopkg.in/yaml.v3"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

type SiteHandler struct {
	DB          *gorm.DB
	LookupCNAME func(host string) (string, error)
	JWTSecret   string
}

type createSiteRequest struct {
	Slug        string `json:"slug" binding:"required,min=3,max=63"`
	Title       string `json:"title" binding:"required"`
	Description string `json:"description"`
	Theme       string `json:"theme"`
	Password    string `json:"password"`
}

type updateCustomDomainRequest struct {
	CustomDomain string `json:"custom_domain"`
}

type SitemapURL struct {
	XMLName    xml.Name `xml:"url"`
	Loc        string   `xml:"loc"`
	LastMod    string   `xml:"lastmod,omitempty"`
	ChangeFreq string   `xml:"changefreq,omitempty"`
	Priority   string   `xml:"priority,omitempty"`
}

type SitemapURLSet struct {
	XMLName xml.Name     `xml:"http://www.sitemaps.org/schemas/sitemap/0.9 urlset"`
	URLs    []SitemapURL `xml:"url"`
}

type SiteResponseItem struct {
	model.Site
	Role    model.SiteRole `json:"role"`
	IsOwner bool           `json:"is_owner"`
}

func (h *SiteHandler) List(c *gin.Context) {
	userIDStr := c.GetString("user_id")
	userID, _ := uuid.Parse(userIDStr)

	var currentUser model.User
	_ = h.DB.Where("id = ?", userID).First(&currentUser)

	var ownedSites []model.Site
	if currentUser.IsRoot {
		h.DB.Order("created_at desc").Find(&ownedSites)
	} else {
		h.DB.Where("user_id = ?", userID).Order("created_at desc").Find(&ownedSites)
	}

	var memberRecords []model.SiteMember
	if !currentUser.IsRoot {
		h.DB.Preload("Site").Where("user_id = ?", userID).Find(&memberRecords)
	}

	var results []SiteResponseItem
	siteMap := make(map[uuid.UUID]bool)

	for _, s := range ownedSites {
		siteMap[s.ID] = true
		s.Settings = RedactSiteSettings(s.Settings)
		role := model.RoleOwner
		isOwner := s.UserID == userID || currentUser.IsRoot
		if currentUser.IsRoot && s.UserID != userID {
			role = model.RoleAdmin
		}
		results = append(results, SiteResponseItem{
			Site:    s,
			Role:    role,
			IsOwner: isOwner,
		})
	}

	// 同じサイトに複数のメンバー行があっても最上位のロールで1件にまとめる
	bestMember := make(map[uuid.UUID]model.SiteMember)
	var memberOrder []uuid.UUID
	for _, m := range memberRecords {
		if siteMap[m.SiteID] || m.Site.ID == uuid.Nil {
			continue
		}
		cur, seen := bestMember[m.SiteID]
		if !seen {
			memberOrder = append(memberOrder, m.SiteID)
		}
		if !seen || roleRank[m.Role] > roleRank[cur.Role] {
			bestMember[m.SiteID] = m
		}
	}
	for _, id := range memberOrder {
		m := bestMember[id]
		m.Site.Settings = RedactSiteSettings(m.Site.Settings)
		// 後から管理者ロールを付与されたメンバーは root / オーナーと同じ扱い
		isAdmin := m.Role == model.RoleAdmin || m.Role == model.RoleOwner
		results = append(results, SiteResponseItem{
			Site:    m.Site,
			Role:    m.Role,
			IsOwner: isAdmin,
		})
	}

	c.JSON(http.StatusOK, gin.H{"success": true, "data": results})
}

func (h *SiteHandler) Create(c *gin.Context) {
	userID := c.GetString("user_id")
	var req createSiteRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "サブドメインは3〜63文字、タイトルは必須です"})
		return
	}

	uid, _ := uuid.Parse(userID)

	// root制限チェック: OnlyRootCanCreateSites が true の場合、rootユーザー以外はサイト新規作成不可
	var user model.User
	if err := h.DB.Where("id = ?", uid).First(&user).Error; err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "ユーザーが見つかりません"})
		return
	}

	var authConfig model.AuthConfig
	if err := h.DB.Where("id = ?", "default").First(&authConfig).Error; err == nil {
		if authConfig.OnlyRootCanCreateSites && !user.IsRoot {
			c.JSON(http.StatusForbidden, gin.H{
				"error": "サイトの新規作成はシステム管理者(root)のみ許可されています。割り当てられたサイトをご利用ください。",
			})
			return
		}
	}

	theme := req.Theme
	if theme == "" {
		theme = "minimal"
	}

	site := &model.Site{
		UserID:      uid,
		Slug:        req.Slug,
		Title:       req.Title,
		Description: req.Description,
		Theme:       theme,
	}

	if strings.TrimSpace(req.Password) != "" {
		hash, err := bcrypt.GenerateFromPassword([]byte(strings.TrimSpace(req.Password)), bcrypt.DefaultCost)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to hash password"})
			return
		}
		hashStr := string(hash)
		site.PasswordHash = &hashStr
		site.IsProtected = true
	}

	if err := h.DB.Create(site).Error; err != nil {
		c.JSON(http.StatusConflict, gin.H{"error": "slug already in use"})
		return
	}

	c.JSON(http.StatusCreated, gin.H{"success": true, "data": site})
}

func (h *SiteHandler) Get(c *gin.Context) {
	userIDStr := c.GetString("user_id")
	userID, _ := uuid.Parse(userIDStr)
	id := c.Param("id")

	var site model.Site
	if err := h.DB.Where("id = ?", id).First(&site).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "site not found"})
		return
	}

	access := ResolveSiteAccess(h.DB, &site, userID)
	if !access.HasAccess() {
		c.JSON(http.StatusForbidden, gin.H{"error": "access denied"})
		return
	}

	// Azisaba ポリシーによる仮想ロールの場合は実メンバーとして登録しておく
	if !access.IsOwner && !access.IsRoot && !access.IsMember {
		h.DB.Create(&model.SiteMember{SiteID: site.ID, UserID: userID, Role: access.Role})
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"id":            site.ID,
			"user_id":       site.UserID,
			"slug":          site.Slug,
			"custom_domain": site.CustomDomain,
			"title":         site.Title,
			"description":   site.Description,
			"theme":         site.Theme,
			"is_public":     site.IsPublic,
			"is_protected":  site.IsProtected,
			"settings":      RedactSiteSettings(site.Settings),
			"created_at":    site.CreatedAt,
			"updated_at":    site.UpdatedAt,
			"role":          access.Role,
			"is_owner":      access.IsSiteAdmin(),
			"permissions":   access.Permissions,
		},
	})
}

func (h *SiteHandler) Update(c *gin.Context) {
	var rawReq map[string]interface{}
	if err := c.ShouldBindJSON(&rawReq); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	// サイドバー設定のみの変更であれば、設定管理権限に加えてページ編集権限を持つメンバーにも許可
	requiredPerm := PermManageSettings
	if isSidebarOnlyUpdate(rawReq) {
		requiredPerm = PermEditPages
	}

	site, access, ok := requireSitePerm(c, h.DB, c.Param("id"), requiredPerm)
	if !ok {
		return
	}
	_ = access

	if title, ok := rawReq["title"].(string); ok && strings.TrimSpace(title) != "" {
		site.Title = strings.TrimSpace(title)
	}
	if slug, ok := rawReq["slug"].(string); ok && slug != "" && slug != site.Slug {
		// 作成時と同じ制約（3〜63文字）を課し、重複は 500 ではなく 409 で返す
		slug = strings.TrimSpace(slug)
		if n := len(slug); n < 3 || n > 63 || strings.ContainsAny(slug, "/\\?#%: ") {
			c.JSON(http.StatusBadRequest, gin.H{"error": "サブドメインは3〜63文字で、記号 / \\ ? # % : と空白は使用できません"})
			return
		}
		var dup int64
		h.DB.Model(&model.Site{}).Where("LOWER(slug) = LOWER(?) AND id != ?", slug, site.ID).Count(&dup)
		if dup > 0 {
			c.JSON(http.StatusConflict, gin.H{"error": "slug already in use"})
			return
		}
		site.Slug = slug
	}
	if desc, ok := rawReq["description"].(string); ok {
		site.Description = desc
	}
	if theme, ok := rawReq["theme"].(string); ok && theme != "" {
		site.Theme = theme
	}
	if isPub, ok := rawReq["is_public"].(bool); ok {
		site.IsPublic = isPub
	}
	if customDomain, ok := rawReq["custom_domain"].(string); ok {
		// UpdateCustomDomain と同じ検証を通す（他サイトのドメインを奪えないようにする）
		domain, errMsg, status := h.normalizeCustomDomain(customDomain, site.ID)
		if errMsg != "" {
			c.JSON(status, gin.H{"error": errMsg})
			return
		}
		site.CustomDomain = domain
	}

	// settings のディープマージ (既存キーを保持しつつ更新)
	if newSettings, ok := rawReq["settings"].(map[string]interface{}); ok && newSettings != nil {
		existing := make(map[string]interface{})
		if len(site.Settings) > 0 {
			_ = json.Unmarshal(site.Settings, &existing)
		}
		for k, v := range newSettings {
			existing[k] = v
		}
		mergedBytes, _ := json.Marshal(existing)
		site.Settings = datatypes.JSON(mergedBytes)
	}

	if err := h.DB.Save(site).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	site.Settings = RedactSiteSettings(site.Settings)
	c.JSON(http.StatusOK, gin.H{"success": true, "data": site})
}

func isSidebarOnlyUpdate(rawReq map[string]interface{}) bool {
	if len(rawReq) != 1 {
		return false
	}
	newSettings, ok := rawReq["settings"].(map[string]interface{})
	if !ok || len(newSettings) == 0 {
		return false
	}
	for k := range newSettings {
		if k != "sidebar_sections" && k != "sidebar_show_tools" {
			return false
		}
	}
	return true
}

func (h *SiteHandler) Delete(c *gin.Context) {
	userID := c.GetString("user_id")
	id := c.Param("id")

	site, err := findSiteByRef(h.DB, id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "site not found"})
		return
	}
	uid, _ := uuid.Parse(userID)
	access := ResolveSiteAccess(h.DB, site, uid)
	if !access.HasAccess() {
		c.JSON(http.StatusNotFound, gin.H{"error": "site not found"})
		return
	}
	// root・オーナー・管理者(admin)ロールのメンバーは同じくサイトを削除できる
	if !access.IsSiteAdmin() {
		c.JSON(http.StatusForbidden, gin.H{"error": "サイトを削除できるのは管理者のみです"})
		return
	}
	if err := h.DB.Delete(site).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "サイトの削除に失敗しました"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"success": true})
}

func extractTokenFromHeaderOrCookie(c *gin.Context) string {
	return middleware.ExtractToken(c)
}

func (h *SiteHandler) GetBySlug(c *gin.Context) {
	slug := c.Param("slug")
	var site model.Site
	if err := h.DB.Where("(LOWER(slug) = LOWER(?) OR LOWER(custom_domain) = LOWER(?)) AND is_public = ?", slug, slug, true).First(&site).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "site not found"})
		return
	}

	if !CheckSiteAccess(c, &site) {
		return
	}

	// オプショナル認証: トークンが存在する場合、現在のユーザーの権限を一元解決
	canEdit := false
	canManageSettings := false
	isOwner := false
	var role string
	var perms model.SitePermissions

	viewable := []model.PageStatus{model.PageStatusPublished}
	token := extractTokenFromHeaderOrCookie(c)
	if token != "" && h.JWTSecret != "" {
		claims := jwt.MapClaims{}
		t, err := jwt.ParseWithClaims(token, claims, func(t *jwt.Token) (interface{}, error) {
			return []byte(h.JWTSecret), nil
		}, jwt.WithValidMethods([]string{"HS256"}))
		if err == nil && t.Valid {
			if sub, ok := claims["sub"].(string); ok {
				if uid, err := uuid.Parse(sub); err == nil {
					access := ResolveSiteAccess(h.DB, &site, uid)
					if access.HasAccess() {
						viewable = append(viewable, model.PageStatusPrivate)
					}
					role = string(access.Role)
					isOwner = access.IsSiteAdmin()
					canEdit = access.Can(PermEditPages) || access.Can(PermManageSettings)
					canManageSettings = access.Can(PermManageSettings)
					perms = access.Permissions
				}
			}
		}
	}

	pages := make([]model.Page, 0)
	h.DB.Where("site_id = ? AND status IN ? AND deleted_at IS NULL", site.ID, viewable).
		Order("position asc, created_at asc").
		Find(&pages)
	PopulatePagesCategories(pages)
	PopulatePageAuthors(h.DB, pages)

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"id":                  site.ID,
			"user_id":             site.UserID,
			"slug":                site.Slug,
			"custom_domain":       site.CustomDomain,
			"title":               site.Title,
			"description":         site.Description,
			"theme":               site.Theme,
			"is_public":           site.IsPublic,
			"is_protected":        site.IsProtected,
			"settings":            RedactSiteSettings(site.Settings),
			"created_at":          site.CreatedAt,
			"updated_at":          site.UpdatedAt,
			"can_edit":            canEdit,
			"can_manage_settings": canManageSettings,
			"is_owner":            isOwner,
			"role":                role,
			"permissions":         perms,
			"pages":               pages,
		},
	})
}

// UpdateCustomDomain sets the custom domain for a site (protected endpoint)
func (h *SiteHandler) UpdateCustomDomain(c *gin.Context) {
	site, _, ok := requireSitePerm(c, h.DB, c.Param("id"), PermManageSettings)
	if !ok {
		return
	}

	var req updateCustomDomainRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	domain, errMsg, status := h.normalizeCustomDomain(req.CustomDomain, site.ID)
	if errMsg != "" {
		c.JSON(status, gin.H{"error": errMsg})
		return
	}

	site.CustomDomain = domain
	if err := h.DB.Save(site).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	site.Settings = RedactSiteSettings(site.Settings)
	c.JSON(http.StatusOK, gin.H{"success": true, "data": site})
}

// normalizeCustomDomain はカスタムドメインを正規化し、形式と重複を検証する。
// エラー時は (空, メッセージ, ステータス) を返す。
func (h *SiteHandler) normalizeCustomDomain(raw string, siteID uuid.UUID) (string, string, int) {
	domain := strings.ToLower(strings.TrimSpace(raw))
	domain = strings.TrimPrefix(domain, "http://")
	domain = strings.TrimPrefix(domain, "https://")
	domain = strings.TrimRight(domain, "/")
	if domain == "" {
		return "", "", 0
	}
	if len(domain) > 253 || strings.ContainsAny(domain, " /\\?#@:") || !strings.Contains(domain, ".") ||
		strings.HasPrefix(domain, ".") || strings.HasSuffix(domain, ".") {
		return "", "invalid custom domain format", http.StatusBadRequest
	}
	// 他サイトのスラッグと衝突するドメインも、公開 API の (slug OR custom_domain) 照合を曖昧にするため拒否する
	var count int64
	h.DB.Model(&model.Site{}).
		Where("(LOWER(custom_domain) = ? OR LOWER(slug) = ?) AND id != ?", domain, domain, siteID).
		Count(&count)
	if count > 0 {
		return "", "custom domain already in use", http.StatusConflict
	}
	return domain, "", 0
}

// VerifyDomain verifies that the site's custom domain CNAME points to cname.klados.app or klados.app
func (h *SiteHandler) VerifyDomain(c *gin.Context) {
	site, _, ok := requireSitePerm(c, h.DB, c.Param("id"), PermManageSettings)
	if !ok {
		return
	}

	if site.CustomDomain == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "no custom domain configured"})
		return
	}

	lookup := h.LookupCNAME
	if lookup == nil {
		lookup = net.LookupCNAME
	}

	cname, err := lookup(site.CustomDomain)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": true,
			"data": gin.H{
				"verified": false,
				"domain":   site.CustomDomain,
				"error":    err.Error(),
				"message":  "DNS CNAME lookup failed. Ensure CNAME record is configured.",
			},
		})
		return
	}

	cleanCNAME := strings.ToLower(strings.TrimSuffix(cname, "."))
	cnameTarget := strings.ToLower(strings.TrimSpace(os.Getenv("CNAME_TARGET")))
	if cnameTarget == "" {
		if md := strings.TrimSpace(os.Getenv("MAIN_DOMAIN")); md != "" {
			cnameTarget = strings.Split(md, ",")[0]
		} else {
			cnameTarget = "cname.klados.app"
		}
	}
	isVerified := cleanCNAME == "cname.klados.app" || cleanCNAME == "klados.app" ||
		cleanCNAME == cnameTarget || strings.HasSuffix(cleanCNAME, ".cfargotunnel.com")

	var message string
	if isVerified {
		message = "Custom domain successfully verified."
	} else {
		message = fmt.Sprintf("CNAME points to '%s', but must point to %s or Cloudflare Tunnel", cleanCNAME, cnameTarget)
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"verified": isVerified,
			"domain":   site.CustomDomain,
			"cname":    cleanCNAME,
			"expected": []string{cnameTarget, "cname.klados.app", "*.cfargotunnel.com"},
			"message":  message,
		},
	})
}

// GetSitemap returns the dynamic XML sitemap for a published site (public endpoint)
func (h *SiteHandler) GetSitemap(c *gin.Context) {
	slug := c.Param("slug")
	var site model.Site
	if err := h.DB.Where("(LOWER(slug) = LOWER(?) OR LOWER(custom_domain) = LOWER(?)) AND is_public = ?", slug, slug, true).First(&site).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "site not found"})
		return
	}

	baseURL := "https://" + site.Slug + ".klados.app"
	if site.CustomDomain != "" {
		baseURL = "https://" + site.CustomDomain
	}

	// パスワード保護サイトはページ一覧（スラッグ）を公開しない
	var pages []model.Page
	if !site.IsProtected {
		h.DB.Select("slug, updated_at, published_at").
			Where("site_id = ? AND status = ? AND deleted_at IS NULL", site.ID, model.PageStatusPublished).
			Order("position asc, created_at asc").Find(&pages)
	}

	urls := []SitemapURL{
		{
			Loc:        baseURL + "/",
			LastMod:    site.UpdatedAt.Format("2006-01-02"),
			ChangeFreq: "daily",
			Priority:   "1.0",
		},
	}

	for _, p := range pages {
		cleanSlug := strings.Trim(p.Slug, "/")
		if cleanSlug == "" || cleanSlug == "index" || cleanSlug == "home" {
			continue
		}
		lastMod := p.UpdatedAt
		if p.PublishedAt != nil {
			lastMod = *p.PublishedAt
		}
		urls = append(urls, SitemapURL{
			Loc:        baseURL + "/" + cleanSlug,
			LastMod:    lastMod.Format("2006-01-02"),
			ChangeFreq: "weekly",
			Priority:   "0.8",
		})
	}

	urlset := SitemapURLSet{URLs: urls}
	data, err := xml.MarshalIndent(urlset, "", "  ")
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to generate sitemap"})
		return
	}

	output := append([]byte(xml.Header), data...)
	c.Data(http.StatusOK, "application/xml; charset=utf-8", output)
}

// GetRobotsTxt returns robots.txt permitting crawling and linking to sitemap (public endpoint)
func (h *SiteHandler) GetRobotsTxt(c *gin.Context) {
	slug := c.Param("slug")
	var site model.Site
	if err := h.DB.Where("(LOWER(slug) = LOWER(?) OR LOWER(custom_domain) = LOWER(?)) AND is_public = ?", slug, slug, true).First(&site).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "site not found"})
		return
	}

	baseURL := "https://" + site.Slug + ".klados.app"
	if site.CustomDomain != "" {
		baseURL = "https://" + site.CustomDomain
	}

	robots := fmt.Sprintf("User-agent: *\nAllow: /\n\nSitemap: %s/sitemap.xml\n", baseURL)
	c.Data(http.StatusOK, "text/plain; charset=utf-8", []byte(robots))
}

// Export packages all pages as .md files (with YAML frontmatter) into a downloadable ZIP archive
func (h *SiteHandler) Export(c *gin.Context) {
	site, _, ok := requireSitePerm(c, h.DB, c.Param("id"), PermView)
	if !ok {
		return
	}

	var pages []model.Page
	if err := h.DB.Where("site_id = ? AND deleted_at IS NULL", site.ID).
		Order("position asc, created_at asc").Find(&pages).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	buf := new(bytes.Buffer)
	zw := zip.NewWriter(buf)

	// format=github は GitHub 上でも崩れない記法へ変換し、そのままリポジトリへ置ける形にする
	githubFormat := c.Query("format") == "github"

	for _, page := range pages {
		// ZIP 内のパスとして安全なスラッグだけを使う（既存の不正なスラッグは平坦化する）
		cleanSlug, err := NormalizePageSlug(page.Slug)
		if err != nil {
			cleanSlug = strings.NewReplacer("/", "-", `\`, "-", "..", "-").Replace(strings.Trim(page.Slug, "/"))
			if cleanSlug == "" {
				cleanSlug = "index"
			}
		}

		var content string
		filename := cleanSlug + ".md"
		if githubFormat {
			if mdcompat.IsHomeSlug(cleanSlug) {
				filename = "README.md"
			}
			content, err = githubExportDocument(&page, cleanSlug)
			if err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to build frontmatter"})
				return
			}
		} else {
			createdAtStr := page.CreatedAt.Format(time.RFC3339)
			updatedAtStr := page.UpdatedAt.Format(time.RFC3339)

			frontmatter := fmt.Sprintf("---\ntitle: \"%s\"\nslug: \"%s\"\nstatus: \"%s\"\nposition: %d\ncreated_at: \"%s\"\nupdated_at: \"%s\"\n---\n\n",
				strings.ReplaceAll(page.Title, `"`, `\"`),
				strings.ReplaceAll(page.Slug, `"`, `\"`),
				page.Status,
				page.Position,
				createdAtStr,
				updatedAtStr,
			)

			content = frontmatter + page.Content
		}

		w, err := zw.Create(filename)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to create zip entry"})
			return
		}
		if _, err := w.Write([]byte(content)); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to write zip file content"})
			return
		}
	}

	if err := zw.Close(); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to finalize zip archive"})
		return
	}

	c.Header("Content-Type", "application/zip")
	c.Header("Content-Disposition", fmt.Sprintf("attachment; filename=\"%s-export.zip\"", site.Slug))
	c.Data(http.StatusOK, "application/zip", buf.Bytes())
}

// githubExportDocument はページを GitHub 上でも読みやすい Markdown 文書に変換する
func githubExportDocument(page *model.Page, slug string) (string, error) {
	body, inlineCategories := mdcompat.ToGitHubSafe(page.Content, slug)
	categories := page.GetFrontmatterCategories()
	seen := make(map[string]bool, len(categories))
	for _, name := range categories {
		seen[strings.ToLower(name)] = true
	}
	for _, name := range inlineCategories {
		if !seen[strings.ToLower(name)] {
			seen[strings.ToLower(name)] = true
			categories = append(categories, name)
		}
	}
	frontmatter := map[string]interface{}{"title": page.Title}
	if len(categories) > 0 {
		frontmatter["categories"] = categories
	}
	if page.Status != model.PageStatusPublished {
		frontmatter["draft"] = true
	}
	encoded, err := yaml.Marshal(frontmatter)
	if err != nil {
		return "", err
	}
	return "---\n" + string(encoded) + "---\n\n" + body, nil
}
