package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"path"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/klados/api/internal/githubapp"
	"github.com/klados/api/internal/mdcompat"
	"github.com/klados/api/internal/model"
	"gorm.io/gorm"
)

const (
	maxSyncPageBytes  = 2 << 20
	maxSyncAssetBytes = 10 << 20
	maxSyncFiles      = 5000
	maxSyncAssets     = 2000
	maxSyncAssetTotal = 1 << 30
	maxSyncWarnings   = 200
	githubSyncTimeout = 15 * time.Minute
	githubSyncStale   = 20 * time.Minute
)

// SyncStats は1回の同期結果の件数
type SyncStats struct {
	Added     int `json:"added"`
	Updated   int `json:"updated"`
	Renamed   int `json:"renamed"`
	Removed   int `json:"removed"`
	Unchanged int `json:"unchanged"`
	Skipped   int `json:"skipped"`
	Assets    int `json:"assets"`
}

// SyncWarning は同期時にユーザーへ見せる注意事項（GitHub 上で崩れる記法など）
type SyncWarning struct {
	Path       string `json:"path"`
	Code       string `json:"code"`
	Line       int    `json:"line,omitempty"`
	Message    string `json:"message"`
	Suggestion string `json:"suggestion,omitempty"`
}

type plannedPage struct {
	RepoPath string
	RelPath  string
	Slug     string
	SHA      string
	Size     int64
}

type plannedAsset struct {
	RelPath string
	SHA     string
	Size    int64
	Ext     string
	Mime    string
}

type syncPlan struct {
	Pages    []plannedPage
	Assets   []plannedAsset
	Warnings []SyncWarning
	RootSeen bool
}

var assetMimeByExt = map[string]string{
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".gif":  "image/gif",
	".webp": "image/webp",
	".avif": "image/avif",
	".bmp":  "image/bmp",
	".ico":  "image/x-icon",
	".svg":  "image/svg+xml",
}

// buildSyncPlan はツリーから同期対象を決める。ネットワークにも DB にも触れない純粋関数。
func buildSyncPlan(entries []githubapp.TreeEntry, root string) syncPlan {
	plan := syncPlan{RootSeen: root == ""}
	prefix := ""
	if root != "" {
		prefix = root + "/"
	}
	slugOwner := make(map[string]string)

	sort.SliceStable(entries, func(i, j int) bool {
		return repoSortKey(entries[i].Path) < repoSortKey(entries[j].Path)
	})

	for _, entry := range entries {
		if root != "" && (entry.Path == root || strings.HasPrefix(entry.Path, prefix)) {
			plan.RootSeen = true
		}
		// blob 以外（シンボリックリンク 120000 / サブモジュール 160000）は追跡しない
		if entry.Type != "blob" || entry.Mode == "120000" || entry.Mode == "160000" {
			continue
		}
		if prefix != "" && !strings.HasPrefix(entry.Path, prefix) {
			continue
		}
		if !isSafeRepoPath(entry.Path) {
			plan.Warnings = append(plan.Warnings, SyncWarning{Path: entry.Path, Code: "unsafe_path", Message: "安全でないパスのためスキップしました"})
			continue
		}
		rel := strings.TrimPrefix(entry.Path, prefix)
		if isHiddenRepoPath(rel) {
			continue
		}

		ext := strings.ToLower(path.Ext(rel))
		if mime, ok := assetMimeByExt[ext]; ok {
			plan.Assets = append(plan.Assets, plannedAsset{RelPath: rel, SHA: entry.SHA, Size: entry.Size, Ext: ext, Mime: mime})
			continue
		}
		slug, ok := slugFromRepoPath(rel)
		if !ok {
			continue
		}
		lower := strings.ToLower(slug)
		if owner, dup := slugOwner[lower]; dup {
			plan.Warnings = append(plan.Warnings, SyncWarning{
				Path:    entry.Path,
				Code:    "slug_conflict",
				Message: fmt.Sprintf("%s と同じ URL（/%s）になるためスキップしました", owner, slug),
			})
			continue
		}
		slugOwner[lower] = entry.Path
		plan.Pages = append(plan.Pages, plannedPage{RepoPath: entry.Path, RelPath: rel, Slug: slug, SHA: entry.SHA, Size: entry.Size})
	}
	return plan
}

// repoSortKey は各階層で README / index を先頭に、それ以外をファイル名順に並べるためのキー
func repoSortKey(p string) string {
	dir, base := path.Split(p)
	stem := strings.ToLower(strings.TrimSuffix(base, path.Ext(base)))
	if stem == "readme" || stem == "index" {
		return dir + "\x00" + base
	}
	return dir + "\x01" + base
}

// TriggerSync は同期をバックグラウンドで開始する。webhook の応答を待たせないため非同期。
func (h *GitHubHandler) TriggerSync(connID uuid.UUID) {
	h.wg.Add(1)
	go func() {
		defer h.wg.Done()
		ctx, cancel := context.WithTimeout(context.Background(), githubSyncTimeout)
		defer cancel()
		if err := h.RunSync(ctx, connID); err != nil {
			log.Printf("[GitHubSync] connection %s: %v", connID, err)
		}
	}()
}

// WaitIdle は実行中のバックグラウンド同期の完了を待つ
func (h *GitHubHandler) WaitIdle() { h.wg.Wait() }

// RunSync は同期を1回実行する。別の同期が実行中なら再実行を予約して戻る（複数レプリカでも安全）。
func (h *GitHubHandler) RunSync(ctx context.Context, connID uuid.UUID) error {
	if !h.claimSync(connID) {
		return nil
	}
	var firstErr error
	for attempt := 0; attempt < 5; attempt++ {
		var conn model.GitHubConnection
		if err := h.DB.Where("id = ?", connID).First(&conn).Error; err != nil {
			return nil
		}
		err := h.reconcile(ctx, &conn)
		if err != nil && firstErr == nil {
			firstErr = err
		}
		if h.finishSync(&conn, err) {
			return firstErr
		}
	}
	// 再同期の要求が続いて打ち切った場合も「同期中」のまま残さない（次の通知や定期確認で追いつく）
	h.DB.Model(&model.GitHubConnection{}).Where("id = ? AND status = ?", connID, model.GitHubStatusSyncing).
		Update("status", model.GitHubStatusIdle)
	return firstErr
}

func (h *GitHubHandler) claimSync(connID uuid.UUID) bool {
	now := time.Now()
	res := h.DB.Model(&model.GitHubConnection{}).
		Where("id = ? AND (status <> ? OR sync_started_at IS NULL OR sync_started_at < ?)",
			connID, model.GitHubStatusSyncing, now.Add(-githubSyncStale)).
		Updates(map[string]interface{}{
			"status":           model.GitHubStatusSyncing,
			"sync_started_at":  now,
			"resync_requested": false,
		})
	if res.Error == nil && res.RowsAffected > 0 {
		return true
	}
	h.DB.Model(&model.GitHubConnection{}).Where("id = ?", connID).Update("resync_requested", true)
	return false
}

// finishSync は結果を記録し、実行中に再同期が要求されていなければ true を返す
func (h *GitHubHandler) finishSync(conn *model.GitHubConnection, syncErr error) bool {
	if syncErr != nil {
		status := model.GitHubStatusError
		if isAccessLost(syncErr) {
			status = model.GitHubStatusDisconnected
		}
		h.DB.Model(&model.GitHubConnection{}).Where("id = ?", conn.ID).Updates(map[string]interface{}{
			"status":           status,
			"last_error":       syncErr.Error(),
			"resync_requested": false,
		})
		return true
	}
	res := h.DB.Model(&model.GitHubConnection{}).
		Where("id = ? AND resync_requested = ?", conn.ID, false).
		Updates(map[string]interface{}{"status": model.GitHubStatusIdle, "last_error": ""})
	if res.RowsAffected > 0 {
		return true
	}
	h.DB.Model(&model.GitHubConnection{}).Where("id = ?", conn.ID).Update("resync_requested", false)
	return false
}

type accessLostError struct{ cause error }

func (e *accessLostError) Error() string {
	return "リポジトリにアクセスできません。GitHub App のインストールとリポジトリの選択を確認してください: " + e.cause.Error()
}

func isAccessLost(err error) bool {
	var lost *accessLostError
	return errors.As(err, &lost)
}

func (h *GitHubHandler) reconcile(ctx context.Context, conn *model.GitHubConnection) error {
	var siteCount int64
	h.DB.Model(&model.Site{}).Where("id = ?", conn.SiteID).Count(&siteCount)
	if siteCount == 0 {
		h.DB.Delete(conn)
		return nil
	}

	token, err := h.App.InstallationToken(ctx, conn.InstallationID, conn.RepoID)
	if err != nil {
		if githubapp.IsNotFound(err) {
			return &accessLostError{err}
		}
		return err
	}
	repo, err := h.App.GetRepository(ctx, token, conn.RepoID)
	if err != nil {
		if githubapp.IsNotFound(err) {
			return &accessLostError{err}
		}
		return err
	}
	if err := h.applyRepoState(conn, repo.FullName, repo.Private); err != nil {
		return err
	}

	head, err := h.App.BranchHead(ctx, token, conn.RepoFullName, conn.Branch)
	if err != nil {
		if githubapp.IsNotFound(err) {
			return fmt.Errorf("ブランチ %q が見つかりません: %w", conn.Branch, err)
		}
		return err
	}
	if head == conn.LastSyncedSHA {
		now := time.Now()
		return h.DB.Model(conn).Update("last_synced_at", now).Error
	}

	entries, truncated, err := h.App.Tree(ctx, token, conn.RepoFullName, head)
	if err != nil {
		return err
	}
	// 不完全なツリーのまま進めるとページを誤って削除してしまうため中断する
	if truncated {
		return errors.New("リポジトリのファイル数が多すぎるためツリーを取得できません。コンテンツルートの設定やリポジトリの分割を検討してください")
	}
	plan := buildSyncPlan(entries, conn.ContentRoot)
	if !plan.RootSeen {
		return fmt.Errorf("コンテンツルート %q がブランチ %q に見つかりません", conn.ContentRoot, conn.Branch)
	}
	if len(plan.Pages) > maxSyncFiles {
		return fmt.Errorf("Markdown ファイルが上限（%d 件）を超えています", maxSyncFiles)
	}

	var renames map[string]string
	if conn.LastSyncedSHA != "" {
		// 失敗してもブロブ SHA の一致によるリネーム検出にフォールバックできるので無視する
		renames, _ = h.App.CompareRenames(ctx, token, conn.RepoFullName, conn.LastSyncedSHA, head)
	}

	stats, warnings, err := h.applyPlan(ctx, conn, token, head, plan, renames)
	if err != nil {
		return err
	}

	statsJSON, _ := json.Marshal(stats)
	warningsJSON, _ := json.Marshal(warnings)
	now := time.Now()
	return h.DB.Model(conn).Updates(map[string]interface{}{
		"last_synced_sha": head,
		"last_synced_at":  now,
		"last_stats":      statsJSON,
		"warnings":        warningsJSON,
	}).Error
}

// applyRepoState はリポジトリ名と公開状態の変更を反映する。Private 化はページへ即時に反映される。
func (h *GitHubHandler) applyRepoState(conn *model.GitHubConnection, fullName string, private bool) error {
	updates := map[string]interface{}{}
	if fullName != "" && fullName != conn.RepoFullName {
		updates["repo_full_name"] = fullName
		conn.RepoFullName = fullName
	}
	visibilityChanged := private != conn.RepoPrivate
	if visibilityChanged {
		updates["repo_private"] = private
		conn.RepoPrivate = private
	}
	if len(updates) > 0 {
		if err := h.DB.Model(conn).Updates(updates).Error; err != nil {
			return err
		}
	}
	if visibilityChanged {
		return h.applyVisibility(conn)
	}
	return nil
}

// syncedPageStatus は GitHub 由来ページのステータスを決める唯一の関数
func syncedPageStatus(conn *model.GitHubConnection, draft bool) model.PageStatus {
	switch {
	case draft:
		return model.PageStatusDraft
	case conn.PagesArePrivate():
		return model.PageStatusPrivate
	default:
		return model.PageStatusPublished
	}
}

// applyVisibility はリポジトリの公開状態を既存のページと画像へ反映する
func (h *GitHubHandler) applyVisibility(conn *model.GitHubConnection) error {
	target := syncedPageStatus(conn, false)
	return h.DB.Transaction(func(tx *gorm.DB) error {
		now := time.Now()
		if target == model.PageStatusPublished {
			if err := tx.Model(&model.Page{}).
				Where("site_id = ? AND source = ? AND deleted_at IS NULL AND source_draft = ? AND published_at IS NULL", conn.SiteID, model.PageSourceGitHub, false).
				Update("published_at", now).Error; err != nil {
				return err
			}
		}
		if err := tx.Model(&model.Page{}).
			Where("site_id = ? AND source = ? AND deleted_at IS NULL AND source_draft = ?", conn.SiteID, model.PageSourceGitHub, false).
			Update("status", target).Error; err != nil {
			return err
		}
		return tx.Model(&model.GitHubAsset{}).Where("site_id = ?", conn.SiteID).
			Update("private", conn.PagesArePrivate()).Error
	})
}

func (h *GitHubHandler) applyPlan(ctx context.Context, conn *model.GitHubConnection, token, head string, plan syncPlan, renames map[string]string) (SyncStats, []SyncWarning, error) {
	var stats SyncStats
	warnings := append([]SyncWarning{}, plan.Warnings...)

	var existing []model.Page
	if err := h.DB.Where("site_id = ? AND source = ?", conn.SiteID, model.PageSourceGitHub).Find(&existing).Error; err != nil {
		return stats, nil, err
	}
	byPath := make(map[string]*model.Page, len(existing))
	for i := range existing {
		byPath[existing[i].SourcePath] = &existing[i]
	}
	wanted := make(map[string]bool, len(plan.Pages))
	for _, p := range plan.Pages {
		wanted[p.RelPath] = true
	}

	// リネーム候補: 新パスに対応する既存ページがなく、旧パスがツリーから消えたもの
	vanishedBySHA := make(map[string][]*model.Page)
	for i := range existing {
		p := &existing[i]
		if !wanted[p.SourcePath] && p.SourceSHA != "" {
			vanishedBySHA[p.SourceSHA] = append(vanishedBySHA[p.SourceSHA], p)
		}
	}
	prefix := ""
	if conn.ContentRoot != "" {
		prefix = conn.ContentRoot + "/"
	}
	used := make(map[uuid.UUID]bool, len(existing))
	unchangedPaths := make(map[string]bool, len(plan.Pages))

	for position, planned := range plan.Pages {
		if err := ctx.Err(); err != nil {
			return stats, nil, err
		}
		page := byPath[planned.RelPath]
		renamed := false
		if page == nil {
			if oldRepoPath, ok := renames[planned.RepoPath]; ok {
				if candidate := byPath[strings.TrimPrefix(oldRepoPath, prefix)]; candidate != nil && !wanted[candidate.SourcePath] && !used[candidate.ID] {
					page, renamed = candidate, true
				}
			}
		}
		if page == nil {
			for _, candidate := range vanishedBySHA[planned.SHA] {
				if !used[candidate.ID] {
					page, renamed = candidate, true
					break
				}
			}
		}
		if page != nil {
			used[page.ID] = true
		}

		// 他のページが同じ URL を持っている場合: 新規なら引き継ぐ（履歴に残る）、移動なら衝突として扱う
		var occupant model.Page
		occupantErr := h.DB.Where("site_id = ? AND LOWER(slug) = LOWER(?) AND deleted_at IS NULL AND source <> ?",
			conn.SiteID, planned.Slug, model.PageSourceGitHub).First(&occupant).Error
		adopted := false
		if occupantErr == nil {
			if page == nil {
				page, adopted = &occupant, true
				used[page.ID] = true
			} else {
				warnings = append(warnings, SyncWarning{
					Path:    planned.RepoPath,
					Code:    "slug_conflict",
					Message: fmt.Sprintf("Klados 上の別ページが /%s を使用しているためスキップしました", planned.Slug),
				})
				stats.Skipped++
				continue
			}
		}

		isTrashed := page != nil && page.DeletedAt != nil
		sameBlob := page != nil && !adopted && page.SourceSHA == planned.SHA
		if sameBlob && !renamed && !isTrashed {
			unchangedPaths[planned.RelPath] = true
			stats.Unchanged++
			continue
		}

		if planned.Size > maxSyncPageBytes {
			warnings = append(warnings, SyncWarning{Path: planned.RepoPath, Code: "too_large", Message: "2MB を超える Markdown のためスキップしました"})
			stats.Skipped++
			if page != nil {
				unchangedPaths[page.SourcePath] = true
				wanted[page.SourcePath] = true
			}
			continue
		}
		raw, err := h.App.Blob(ctx, token, conn.RepoFullName, planned.SHA)
		if err != nil {
			// 取得に失敗したら中断する。SHA を更新しないので次回の同期でやり直される。
			return stats, nil, fmt.Errorf("%s の取得に失敗しました: %w", planned.RepoPath, err)
		}
		if !utf8.Valid(raw) {
			warnings = append(warnings, SyncWarning{Path: planned.RepoPath, Code: "not_utf8", Message: "UTF-8 ではないためスキップしました"})
			stats.Skipped++
			if page != nil {
				unchangedPaths[page.SourcePath] = true
				wanted[page.SourcePath] = true
			}
			continue
		}

		meta, body, ok := mdcompat.ParseFrontmatter(string(raw))
		if !ok {
			warnings = append(warnings, SyncWarning{Path: planned.RepoPath, Code: "invalid_frontmatter", Message: "frontmatter の YAML を解釈できないため本文として扱いました"})
		}
		for _, f := range mdcompat.Lint(body) {
			warnings = append(warnings, SyncWarning{
				Path: planned.RepoPath, Code: f.Code, Line: f.Line,
				Message: "GitHub では生テキストのまま表示されます: " + f.Snippet, Suggestion: f.Suggestion,
			})
		}

		isNew := page == nil
		if isNew {
			page = &model.Page{SiteID: conn.SiteID, CreatedByID: &conn.CreatedByID}
		}
		if err := h.savePage(conn, page, planned, meta, body, position, head, isNew, conn.CreatedByID); err != nil {
			return stats, nil, err
		}
		switch {
		case isNew || adopted || isTrashed:
			stats.Added++
		case renamed:
			stats.Renamed++
		default:
			stats.Updated++
		}
	}

	// 位置だけが変わった未変更ページを反映する
	for position, planned := range plan.Pages {
		if !unchangedPaths[planned.RelPath] {
			continue
		}
		if p := byPath[planned.RelPath]; p != nil && p.Position != position && !positionFromFrontmatter(p) {
			h.DB.Model(&model.Page{}).Where("id = ?", p.ID).UpdateColumn("position", position)
		}
	}

	// ツリーから消えたページをゴミ箱へ（Git の履歴から戻せば復活する）
	now := time.Now()
	for i := range existing {
		p := &existing[i]
		if wanted[p.SourcePath] || used[p.ID] || p.DeletedAt != nil {
			continue
		}
		if err := h.DB.Model(&model.Page{}).Where("id = ?", p.ID).Updates(map[string]interface{}{
			"deleted_at": now,
			"status":     model.PageStatusTrashed,
		}).Error; err != nil {
			return stats, nil, err
		}
		h.DB.Where("page_id = ?", p.ID).Delete(&model.PageCategory{})
		stats.Removed++
	}

	assetWarnings, assetCount, err := h.syncAssets(ctx, conn, token, plan.Assets)
	if err != nil {
		return stats, nil, err
	}
	stats.Assets = assetCount
	warnings = append(warnings, assetWarnings...)

	// 今回変更のなかったファイルの警告は前回の結果を引き継ぐ
	var previous []SyncWarning
	if len(conn.Warnings) > 0 {
		_ = json.Unmarshal(conn.Warnings, &previous)
	}
	for _, w := range previous {
		if unchangedPaths[strings.TrimPrefix(w.Path, prefix)] && w.Code != "slug_conflict" && w.Code != "too_large" {
			warnings = append(warnings, w)
		}
	}
	if len(warnings) > maxSyncWarnings {
		warnings = warnings[:maxSyncWarnings]
	}
	return stats, warnings, nil
}

// positionFromFrontmatter は frontmatter の position が指定されたページかを返す
func positionFromFrontmatter(p *model.Page) bool {
	if len(p.Frontmatter) == 0 {
		return false
	}
	var fm map[string]interface{}
	if err := json.Unmarshal(p.Frontmatter, &fm); err != nil {
		return false
	}
	_, ok := fm["position"]
	return ok
}

// syncedTitle は frontmatter、最初の見出し、ファイル名の順にページのタイトルを決める
func syncedTitle(meta mdcompat.Meta, body, relPath string) string {
	if meta.Title != "" {
		return meta.Title
	}
	if heading := mdcompat.FirstHeading(body); heading != "" {
		return heading
	}
	title := strings.TrimSuffix(path.Base(relPath), path.Ext(relPath))
	if strings.EqualFold(title, "readme") || strings.EqualFold(title, "index") {
		if dir := path.Base(path.Dir(relPath)); dir != "." {
			return dir
		}
	}
	return title
}

// savePage はファイルの内容をページへ反映する。editor は履歴と更新者に記録するユーザー。
func (h *GitHubHandler) savePage(conn *model.GitHubConnection, page *model.Page, planned plannedPage, meta mdcompat.Meta, body string, position int, head string, isNew bool, editor uuid.UUID) error {
	return h.DB.Transaction(func(tx *gorm.DB) error {
		if !isNew && page.Content != body {
			var maxVer struct{ Max int }
			tx.Model(&model.PageVersion{}).Select("COALESCE(MAX(version), 0) as max").Where("page_id = ?", page.ID).Scan(&maxVer)
			if err := tx.Create(&model.PageVersion{
				PageID:  page.ID,
				UserID:  editor,
				Content: page.Content,
				Version: maxVer.Max + 1,
			}).Error; err != nil {
				return err
			}
		}

		page.Slug = planned.Slug
		page.Title = syncedTitle(meta, body, planned.RelPath)
		page.Content = body
		page.Source = model.PageSourceGitHub
		page.SourcePath = planned.RelPath
		page.SourceSHA = planned.SHA
		page.SourceCommit = head
		page.SourceDraft = meta.Draft
		page.Status = syncedPageStatus(conn, meta.Draft)
		page.DeletedAt = nil
		page.UpdatedByID = &editor
		if page.Status == model.PageStatusPublished && page.PublishedAt == nil {
			now := time.Now()
			page.PublishedAt = &now
		}
		page.Position = position
		fm := map[string]interface{}{"categories": meta.Categories}
		if meta.Categories == nil {
			fm["categories"] = []string{}
		}
		if meta.Position != nil {
			page.Position = *meta.Position
			fm["position"] = *meta.Position
		}
		fmJSON, err := json.Marshal(fm)
		if err != nil {
			return err
		}
		page.Frontmatter = fmJSON

		if isNew {
			if err := tx.Create(page).Error; err != nil {
				return err
			}
		} else if err := tx.Save(page).Error; err != nil {
			return err
		}
		return SyncPageCategories(tx, page)
	})
}

func (h *GitHubHandler) syncAssets(ctx context.Context, conn *model.GitHubConnection, token string, assets []plannedAsset) ([]SyncWarning, int, error) {
	var warnings []SyncWarning
	if h.Storage == nil {
		return warnings, 0, nil
	}
	var rows []model.GitHubAsset
	if err := h.DB.Where("site_id = ?", conn.SiteID).Find(&rows).Error; err != nil {
		return warnings, 0, err
	}
	byPath := make(map[string]*model.GitHubAsset, len(rows))
	for i := range rows {
		byPath[rows[i].Path] = &rows[i]
	}
	private := conn.PagesArePrivate()
	wanted := make(map[string]bool, len(assets))
	var total int64
	count := 0

	for _, a := range assets {
		if err := ctx.Err(); err != nil {
			return warnings, count, err
		}
		if a.Size > maxSyncAssetBytes || count >= maxSyncAssets || total+a.Size > maxSyncAssetTotal {
			warnings = append(warnings, SyncWarning{Path: a.RelPath, Code: "asset_skipped", Message: "画像のサイズまたは件数の上限を超えたためスキップしました"})
			continue
		}
		row := byPath[a.RelPath]
		if row != nil && row.BlobSHA == a.SHA {
			wanted[a.RelPath] = true
			total += a.Size
			count++
			continue
		}
		data, err := h.App.Blob(ctx, token, conn.RepoFullName, a.SHA)
		if err != nil {
			return warnings, count, fmt.Errorf("%s の取得に失敗しました: %w", a.RelPath, err)
		}
		if !isExpectedImage(a, data) {
			warnings = append(warnings, SyncWarning{Path: a.RelPath, Code: "asset_rejected", Message: "画像として安全に配信できないためスキップしました"})
			continue
		}
		// キーはブロブ SHA のみから作るため、リポジトリ内のパスがストレージのパスに影響することはない
		key := fmt.Sprintf("github/%s/%s%s", conn.SiteID, a.SHA, a.Ext)
		if err := h.Storage.Save(ctx, key, bytes.NewReader(data), int64(len(data)), a.Mime); err != nil {
			return warnings, count, err
		}
		oldKey := ""
		if row == nil {
			row = &model.GitHubAsset{SiteID: conn.SiteID, Path: a.RelPath}
		} else {
			oldKey = row.StorageKey
		}
		row.BlobSHA, row.StorageKey, row.MimeType, row.Size, row.Private = a.SHA, key, a.Mime, int64(len(data)), private
		if err := h.DB.Save(row).Error; err != nil {
			return warnings, count, err
		}
		if oldKey != "" && oldKey != key {
			h.deleteAssetObject(ctx, conn.SiteID, oldKey)
		}
		wanted[a.RelPath] = true
		total += a.Size
		count++
	}

	for i := range rows {
		if wanted[rows[i].Path] {
			continue
		}
		if err := h.DB.Delete(&rows[i]).Error; err != nil {
			return warnings, count, err
		}
		h.deleteAssetObject(ctx, conn.SiteID, rows[i].StorageKey)
	}
	return warnings, count, nil
}

// deleteAssetObject は同じブロブを参照する行がなくなった場合のみ実体を削除する
func (h *GitHubHandler) deleteAssetObject(ctx context.Context, siteID uuid.UUID, key string) {
	var refs int64
	h.DB.Model(&model.GitHubAsset{}).Where("site_id = ? AND storage_key = ?", siteID, key).Count(&refs)
	if refs == 0 {
		_ = h.Storage.Delete(ctx, key)
	}
}

func isExpectedImage(a plannedAsset, data []byte) bool {
	if a.Mime == "image/svg+xml" {
		return !isDangerousSVG(bytes.NewReader(data))
	}
	sniffed := http.DetectContentType(data)
	if strings.HasPrefix(sniffed, "image/") {
		return true
	}
	// AVIF は DetectContentType が対応していないが、ISO BMFF のヘッダで判定できる
	return a.Mime == "image/avif" && len(data) > 12 && string(data[4:8]) == "ftyp"
}
