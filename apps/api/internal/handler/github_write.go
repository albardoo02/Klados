package handler

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"path"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/klados/api/internal/githubapp"
	"github.com/klados/api/internal/mdcompat"
	"github.com/klados/api/internal/model"
	"gorm.io/gorm"
)

const (
	commitCodeConflict  = "github_conflict"
	commitCodeReadOnly  = "github_read_only"
	commitCodeForbidden = "github_forbidden"
	maxCommitRetries    = 3
	maxCommitSubject    = 200
)

// commitError は GitHub へのコミット失敗を API の応答へ対応付ける
type commitError struct {
	Status        int
	Code          string
	Message       string
	RemoteContent string
	RemoteSHA     string
	Segments      []mdcompat.MergeSegment
}

func (e *commitError) Error() string { return e.Message }

// respondCommitError はコミット失敗を JSON で返す。衝突時は比較用に GitHub 側の内容も返す。
func respondCommitError(c *gin.Context, err error) {
	var ce *commitError
	if errors.As(err, &ce) {
		body := gin.H{"error": ce.Message, "code": ce.Code}
		if ce.Code == commitCodeConflict {
			body["remote_content"] = ce.RemoteContent
			body["remote_sha"] = ce.RemoteSHA
			if ce.Segments != nil {
				body["segments"] = ce.Segments
			}
		}
		c.JSON(ce.Status, body)
		return
	}
	c.JSON(http.StatusBadGateway, gin.H{"error": "GitHub へのコミットに失敗しました: " + err.Error()})
}

func conflictError(message, remoteContent, remoteSHA string) *commitError {
	return &commitError{Status: http.StatusConflict, Code: commitCodeConflict, Message: message, RemoteContent: remoteContent, RemoteSHA: remoteSHA}
}

// mapGitHubWriteError は GitHub の応答を、利用者が対処できるメッセージへ変換する
func mapGitHubWriteError(err error) error {
	var apiErr *githubapp.APIError
	if !errors.As(err, &apiErr) {
		return err
	}
	switch {
	case apiErr.Status == http.StatusUnprocessableEntity && strings.Contains(apiErr.Message, "permissions"):
		return &commitError{Status: http.StatusForbidden, Code: commitCodeForbidden,
			Message: "GitHub App に書き込み権限がありません。App の Contents 権限を Read and write に変更し、インストール先で承認してください"}
	case apiErr.Status == http.StatusForbidden || apiErr.Status == http.StatusUnprocessableEntity || apiErr.Status == http.StatusConflict:
		return &commitError{Status: http.StatusForbidden, Code: commitCodeForbidden,
			Message: "GitHub がコミットを拒否しました。ブランチ保護やアーカイブの設定を確認してください: " + apiErr.Message}
	case apiErr.Status == http.StatusNotFound:
		return &commitError{Status: http.StatusForbidden, Code: commitCodeForbidden,
			Message: "リポジトリまたはブランチにアクセスできません: " + apiErr.Message}
	}
	return err
}

// canWrite はページの変更を GitHub へコミットできるかを返す
func (h *GitHubHandler) canWrite(siteID uuid.UUID) (*model.GitHubConnection, bool) {
	if h == nil || h.App == nil || !h.App.Enabled() {
		return nil, false
	}
	var conn model.GitHubConnection
	if err := h.DB.Where("site_id = ?", siteID).First(&conn).Error; err != nil || !conn.AllowWrite {
		return nil, false
	}
	return &conn, true
}

func readOnlyError() error {
	return &commitError{Status: http.StatusConflict, Code: commitCodeReadOnly, Message: githubManagedError}
}

func repoFilePath(conn *model.GitHubConnection, rel string) string {
	if conn.ContentRoot == "" {
		return rel
	}
	return conn.ContentRoot + "/" + rel
}

func gitBlobSHA(content []byte) string {
	h := sha1.New()
	fmt.Fprintf(h, "blob %d\x00", len(content))
	h.Write(content)
	return hex.EncodeToString(h.Sum(nil))
}

// commitAuthor はコミットの作者を返す。実際のメールアドレスを公開リポジトリの履歴へ
// 残さないよう、常に noreply のアドレスを使う。
func (h *GitHubHandler) commitAuthor(userID uuid.UUID) githubapp.CommitAuthor {
	author := githubapp.CommitAuthor{Name: "Klados", Email: "noreply@users.noreply.klados.local"}
	var user model.User
	if err := h.DB.Where("id = ?", userID).First(&user).Error; err != nil {
		return author
	}
	author.Name = strings.TrimSpace(user.DisplayName)
	if author.Name == "" {
		author.Name = user.Username
	}
	author.Email = user.Username + "@users.noreply.klados.local"
	var account model.OAuthAccount
	if err := h.DB.Where("user_id = ? AND provider = ?", userID, "github").First(&account).Error; err == nil && account.ProviderID != "" {
		author.Email = account.ProviderID + "+" + user.Username + "@users.noreply.github.com"
	}
	return author
}

func commitSubject(custom, fallback string) string {
	subject := strings.TrimSpace(strings.ReplaceAll(custom, "\r\n", "\n"))
	if subject == "" {
		return fallback
	}
	if len([]rune(subject)) > maxCommitSubject {
		subject = string([]rune(subject)[:maxCommitSubject])
	}
	return subject
}

var errNoChanges = errors.New("no changes")

// commitFiles は先頭コミットを読み、build が作った変更を1つのコミットとして積む。
// 親コミットを固定して早送りのみで更新するため、確認と更新の間に別のコミットが入ると
// 失敗する。その場合は最新の先頭に対して build からやり直す。
func (h *GitHubHandler) commitFiles(ctx context.Context, conn *model.GitHubConnection, author githubapp.CommitAuthor, message string,
	build func(token, head string) ([]githubapp.TreeChange, error)) (string, error) {
	token, err := h.App.InstallationWriteToken(ctx, conn.InstallationID, conn.RepoID)
	if err != nil {
		return "", mapGitHubWriteError(err)
	}
	var lastErr error
	for attempt := 0; attempt < maxCommitRetries; attempt++ {
		head, tree, err := h.App.Branch(ctx, token, conn.RepoFullName, conn.Branch)
		if err != nil {
			return "", mapGitHubWriteError(err)
		}
		changes, err := build(token, head)
		if err != nil {
			return "", err
		}
		commit, err := h.App.CommitChanges(ctx, token, conn.RepoFullName, conn.Branch, head, tree, message, author, changes)
		if err == nil {
			return commit, nil
		}
		if !errors.Is(err, githubapp.ErrNotFastForward) {
			return "", mapGitHubWriteError(err)
		}
		lastErr = err
	}
	return "", conflictError("GitHub 側の更新が続いているため保存できませんでした。もう一度お試しください: "+lastErr.Error(), "", "")
}

// repoPathForSlug はスラッグに対応するファイルパスを返す。README / index の形式と拡張子は保つ。
func repoPathForSlug(slug, oldRel string) string {
	if oldRel != "" {
		base := path.Base(oldRel)
		ext := path.Ext(base)
		stem := strings.ToLower(strings.TrimSuffix(base, ext))
		if stem == "readme" || stem == "index" {
			if slug == "index" {
				return base
			}
			return slug + "/" + base
		}
		return slug + ext
	}
	if slug == "index" {
		return "README.md"
	}
	return slug + ".md"
}

// validateRepoPath はファイルパスが同期時に同じスラッグへ戻ることを確かめる
func validateRepoPath(rel, slug string) error {
	got, ok := slugFromRepoPath(rel)
	if !ok || got != slug || !isSafeRepoPath(rel) || isHiddenRepoPath(rel) {
		return &commitError{Status: http.StatusBadRequest, Code: "invalid_slug",
			Message: fmt.Sprintf("/%s はリポジトリのファイル名として使えません", slug)}
	}
	return nil
}

func (h *GitHubHandler) slugTaken(siteID, exceptID uuid.UUID, slug string) bool {
	var count int64
	h.DB.Model(&model.Page{}).
		Where("site_id = ? AND LOWER(slug) = LOWER(?) AND id <> ? AND deleted_at IS NULL", siteID, slug, exceptID).
		Count(&count)
	return count > 0
}

// managedEdit は GitHub 管理ページへの変更内容。nil の項目は変更しない。
type managedEdit struct {
	Content    *string
	Title      *string
	Slug       *string
	Categories *[]string
	Draft      *bool
	BaseSHA    string
	Message    string
}

// CommitPageEdit はページの変更を GitHub へコミットし、成功した場合のみ DB へ反映する。
// frontmatter や改行コードは GitHub 上の現在のファイルから引き継ぐ。
// 編集中に GitHub 側が進んでいた場合は git の pull と同じように3方向マージし、
// 統合できれば merged=true でコミットする。同じ箇所がぶつかった場合のみ衝突を返す。
func (h *GitHubHandler) CommitPageEdit(ctx context.Context, page *model.Page, edit managedEdit, editor uuid.UUID) (merged bool, err error) {
	conn, ok := h.canWrite(page.SiteID)
	if !ok {
		return false, readOnlyError()
	}
	base := edit.BaseSHA
	if base == "" {
		base = page.SourceSHA
	}
	newSlug := page.Slug
	newRel := page.SourcePath
	if edit.Slug != nil && *edit.Slug != page.Slug {
		newSlug = *edit.Slug
		newRel = repoPathForSlug(newSlug, page.SourcePath)
		if err := validateRepoPath(newRel, newSlug); err != nil {
			return false, err
		}
		if h.slugTaken(page.SiteID, page.ID, newSlug) {
			return false, &commitError{Status: http.StatusConflict, Code: "slug_taken", Message: "指定されたスラッグは既にこのサイト内の別ページで使用されています"}
		}
	}

	var newRaw []byte
	var newSHA string
	message := commitSubject(edit.Message, "Update "+page.SourcePath+" via Klados")
	if newRel != page.SourcePath && edit.Message == "" {
		message = fmt.Sprintf("Move %s to %s via Klados", page.SourcePath, newRel)
	}
	commit, err := h.commitFiles(ctx, conn, h.commitAuthor(editor), message, func(token, head string) ([]githubapp.TreeChange, error) {
		oldPath := repoFilePath(conn, page.SourcePath)
		remote, err := h.App.FileSHA(ctx, token, conn.RepoFullName, oldPath, head)
		if err != nil {
			return nil, mapGitHubWriteError(err)
		}
		if remote == "" {
			return nil, conflictError("このファイルは GitHub 側で削除または移動されています", "", "")
		}
		raw, err := h.App.Blob(ctx, token, conn.RepoFullName, remote)
		if err != nil {
			return nil, mapGitHubWriteError(err)
		}
		meta, body, parsed := mdcompat.ParseFrontmatter(string(raw))

		// 本文を変更しない操作（タイトル・カテゴリ・公開状態・移動）は最新のファイルへそのまま適用できる
		newBody := body
		merged = false
		if edit.Content != nil {
			newBody = strings.ReplaceAll(*edit.Content, "\r\n", "\n")
			if remote != base {
				if newBody, err = h.mergeWithRemote(ctx, token, conn, base, newBody, body, remote); err != nil {
					return nil, err
				}
				merged = true
			}
		}

		var change mdcompat.FrontmatterChange
		if edit.Title != nil && *edit.Title != syncedTitle(meta, body, page.SourcePath) {
			change.Title = edit.Title
		}
		if edit.Categories != nil {
			// 本文の [[Category:...]] から来たものは frontmatter へ複製しない
			declared := filterInlineCategories(*edit.Categories, body, page)
			if !sameStringSet(declared, meta.Categories) {
				change.Categories = &declared
			}
		}
		if edit.Draft != nil && *edit.Draft != meta.Draft {
			change.Draft = edit.Draft
		}
		header := meta.RawHeader
		if parsed && !change.IsEmpty() {
			if header, err = mdcompat.UpdateFrontmatter(header, change); err != nil {
				return nil, &commitError{Status: http.StatusBadRequest, Code: "invalid_frontmatter", Message: "frontmatter を更新できません: " + err.Error()}
			}
		}
		newRaw = mdcompat.JoinDocument(header, newBody, meta.CRLF)
		newSHA = gitBlobSHA(newRaw)

		if newRel == page.SourcePath {
			if newSHA == remote {
				return nil, errNoChanges
			}
			return []githubapp.TreeChange{{Path: oldPath, Content: string(newRaw)}}, nil
		}
		newPath := repoFilePath(conn, newRel)
		occupied, err := h.App.FileSHA(ctx, token, conn.RepoFullName, newPath, head)
		if err != nil {
			return nil, mapGitHubWriteError(err)
		}
		if occupied != "" {
			return nil, &commitError{Status: http.StatusConflict, Code: "slug_taken", Message: "移動先に同じ名前のファイルがあります: " + newPath}
		}
		return []githubapp.TreeChange{{Path: oldPath, Delete: true}, {Path: newPath, Content: string(newRaw)}}, nil
	})
	if errors.Is(err, errNoChanges) {
		return merged, nil
	}
	if err != nil {
		return false, err
	}

	meta, body, _ := mdcompat.ParseFrontmatter(string(newRaw))
	planned := plannedPage{RepoPath: repoFilePath(conn, newRel), RelPath: newRel, Slug: newSlug, SHA: newSHA}
	if err := h.savePage(conn, page, planned, meta, body, page.Position, commit, false, editor); err != nil {
		return false, err
	}
	h.TriggerSync(conn.ID)
	return merged, nil
}

// mergeWithRemote は編集の基準にした版を共通の元として、編集内容と GitHub 側の内容を統合する
func (h *GitHubHandler) mergeWithRemote(ctx context.Context, token string, conn *model.GitHubConnection, base, ours, theirs, remote string) (string, error) {
	const message = "GitHub 側の更新と同じ箇所を編集しています。どちらを残すか選んでください"
	// 元の blob を取得できない場合は統合せず衝突として扱う
	baseRaw, err := h.App.Blob(ctx, token, conn.RepoFullName, base)
	if err != nil {
		return "", conflictError(message, theirs, remote)
	}
	_, baseBody, _ := mdcompat.ParseFrontmatter(string(baseRaw))
	segments := mdcompat.Merge3(baseBody, ours, theirs)
	if mdcompat.HasConflict(segments) {
		ce := conflictError(message, theirs, remote)
		ce.Segments = segments
		return "", ce
	}
	return mdcompat.JoinSegments(segments), nil
}

// filterInlineCategories は本文に書かれたカテゴリを除いた、frontmatter で管理すべき一覧を返す
func filterInlineCategories(categories []string, body string, page *model.Page) []string {
	inline := make(map[string]bool)
	for _, c := range ExtractCategories(body, page.Title) {
		inline[strings.ToLower(c.Name)] = true
	}
	out := make([]string, 0, len(categories))
	seen := make(map[string]bool, len(categories))
	for _, name := range categories {
		name = strings.TrimSpace(name)
		lower := strings.ToLower(name)
		if name == "" || inline[lower] || seen[lower] {
			continue
		}
		seen[lower] = true
		out = append(out, name)
	}
	return out
}

func sameStringSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	set := make(map[string]bool, len(a))
	for _, s := range a {
		set[strings.ToLower(s)] = true
	}
	for _, s := range b {
		if !set[strings.ToLower(s)] {
			return false
		}
	}
	return true
}

// CommitNewPage は連携中のサイトの新規ページをファイルとしてコミットする。最初は下書き。
func (h *GitHubHandler) CommitNewPage(ctx context.Context, conn *model.GitHubConnection, page *model.Page, categories []string, editor uuid.UUID) error {
	rel := repoPathForSlug(page.Slug, "")
	if err := validateRepoPath(rel, page.Slug); err != nil {
		return err
	}
	draft := true
	title := page.Title
	change := mdcompat.FrontmatterChange{Title: &title, Draft: &draft}
	if len(categories) > 0 {
		change.Categories = &categories
	}
	header, err := mdcompat.UpdateFrontmatter("", change)
	if err != nil {
		return err
	}
	raw := mdcompat.JoinDocument(header, strings.ReplaceAll(page.Content, "\r\n", "\n"), false)
	sha := gitBlobSHA(raw)
	repoPath := repoFilePath(conn, rel)
	commit, err := h.commitFiles(ctx, conn, h.commitAuthor(editor), "Add "+rel+" via Klados", func(token, head string) ([]githubapp.TreeChange, error) {
		occupied, err := h.App.FileSHA(ctx, token, conn.RepoFullName, repoPath, head)
		if err != nil {
			return nil, mapGitHubWriteError(err)
		}
		if occupied != "" {
			return nil, &commitError{Status: http.StatusConflict, Code: "slug_taken", Message: "同じ名前のファイルが GitHub に既にあります: " + repoPath}
		}
		return []githubapp.TreeChange{{Path: repoPath, Content: string(raw)}}, nil
	})
	if err != nil {
		return err
	}
	meta, body, _ := mdcompat.ParseFrontmatter(string(raw))
	planned := plannedPage{RepoPath: repoPath, RelPath: rel, Slug: page.Slug, SHA: sha}
	if err := h.savePage(conn, page, planned, meta, body, page.Position, commit, true, editor); err != nil {
		return err
	}
	h.TriggerSync(conn.ID)
	return nil
}

// CommitPageDelete はファイルの削除をコミットしてページをゴミ箱へ移す
func (h *GitHubHandler) CommitPageDelete(ctx context.Context, page *model.Page, editor uuid.UUID) error {
	conn, ok := h.canWrite(page.SiteID)
	if !ok {
		return readOnlyError()
	}
	repoPath := repoFilePath(conn, page.SourcePath)
	_, err := h.commitFiles(ctx, conn, h.commitAuthor(editor), "Delete "+page.SourcePath+" via Klados", func(token, head string) ([]githubapp.TreeChange, error) {
		remote, err := h.App.FileSHA(ctx, token, conn.RepoFullName, repoPath, head)
		if err != nil {
			return nil, mapGitHubWriteError(err)
		}
		if remote == "" {
			return nil, errNoChanges
		}
		if remote != page.SourceSHA {
			return nil, conflictError("GitHub 側でこのファイルが更新されています。最新の内容を確認してから削除してください", "", remote)
		}
		return []githubapp.TreeChange{{Path: repoPath, Delete: true}}, nil
	})
	if err != nil && !errors.Is(err, errNoChanges) {
		return err
	}
	if err := h.DB.Model(&model.Page{}).Where("id = ?", page.ID).Updates(map[string]interface{}{
		"deleted_at": gorm.Expr("CURRENT_TIMESTAMP"),
		"status":     model.PageStatusTrashed,
	}).Error; err != nil {
		return err
	}
	h.DB.Where("page_id = ?", page.ID).Delete(&model.PageCategory{})
	h.TriggerSync(conn.ID)
	return nil
}

// CommitPageRestore は削除前の blob をそのまま戻すコミットを作り、ページを復元する
func (h *GitHubHandler) CommitPageRestore(ctx context.Context, page *model.Page, editor uuid.UUID) error {
	conn, ok := h.canWrite(page.SiteID)
	if !ok || page.SourceSHA == "" {
		return readOnlyError()
	}
	if h.slugTaken(page.SiteID, page.ID, page.Slug) {
		return &commitError{Status: http.StatusConflict, Code: "slug_taken", Message: "同じ URL のページが既にあるため復元できません"}
	}
	repoPath := repoFilePath(conn, page.SourcePath)
	commit, err := h.commitFiles(ctx, conn, h.commitAuthor(editor), "Restore "+page.SourcePath+" via Klados", func(token, head string) ([]githubapp.TreeChange, error) {
		occupied, err := h.App.FileSHA(ctx, token, conn.RepoFullName, repoPath, head)
		if err != nil {
			return nil, mapGitHubWriteError(err)
		}
		if occupied != "" {
			return nil, &commitError{Status: http.StatusConflict, Code: "slug_taken", Message: "同じパスのファイルが GitHub に既にあります: " + repoPath}
		}
		return []githubapp.TreeChange{{Path: repoPath, SHA: page.SourceSHA}}, nil
	})
	if err != nil {
		return err
	}
	status := syncedPageStatus(conn, page.SourceDraft)
	if err := h.DB.Model(&model.Page{}).Where("id = ?", page.ID).Updates(map[string]interface{}{
		"deleted_at":    nil,
		"status":        status,
		"source_commit": commit,
	}).Error; err != nil {
		return err
	}
	page.DeletedAt = nil
	page.Status = status
	page.SourceCommit = commit
	if err := SyncPageCategories(h.DB, page); err != nil {
		return err
	}
	h.TriggerSync(conn.ID)
	return nil
}

// folderMoveResult は GitHub 管理ページの移動後のパス（ページ ID → コンテンツルートからの相対パス）
type folderMoveResult struct {
	Paths  map[uuid.UUID]string
	Commit string
}

// CommitFolderMove はフォルダ内の全ファイル（画像なども含む）を1コミットで移動する。
// 画像も一緒に動くので、本文の相対パスは壊れない。
func (h *GitHubHandler) CommitFolderMove(ctx context.Context, siteID uuid.UUID, from, to string, managed []*model.Page, newSlugs map[uuid.UUID]string, editor uuid.UUID) (*folderMoveResult, error) {
	conn, ok := h.canWrite(siteID)
	if !ok {
		return nil, readOnlyError()
	}
	result := &folderMoveResult{Paths: make(map[uuid.UUID]string, len(managed))}
	for _, p := range managed {
		result.Paths[p.ID] = repoPathForMovedPage(p, from, to, newSlugs[p.ID])
		if err := validateRepoPath(result.Paths[p.ID], newSlugs[p.ID]); err != nil {
			return nil, err
		}
	}
	oldPrefix := repoFilePath(conn, from) + "/"
	newPrefix := repoFilePath(conn, to)
	if to == "" {
		newPrefix = conn.ContentRoot
	}
	if newPrefix != "" {
		newPrefix += "/"
	}

	message := fmt.Sprintf("Move %s to %s via Klados", from, to)
	if to == "" {
		message = fmt.Sprintf("Move %s to the top level via Klados", from)
	}
	commit, err := h.commitFiles(ctx, conn, h.commitAuthor(editor), message, func(token, head string) ([]githubapp.TreeChange, error) {
		entries, truncated, err := h.App.Tree(ctx, token, conn.RepoFullName, head)
		if err != nil {
			return nil, mapGitHubWriteError(err)
		}
		if truncated {
			return nil, &commitError{Status: http.StatusConflict, Code: commitCodeForbidden, Message: "リポジトリのファイル数が多すぎるためフォルダを移動できません。GitHub 側で移動してください"}
		}
		tree := make(map[string]githubapp.TreeEntry, len(entries))
		for _, entry := range entries {
			tree[entry.Path] = entry
		}
		moved := make(map[string]string)
		for _, entry := range entries {
			if entry.Type != "tree" && strings.HasPrefix(entry.Path, oldPrefix) {
				moved[entry.Path] = newPrefix + strings.TrimPrefix(entry.Path, oldPrefix)
			}
		}
		for _, p := range managed {
			oldPath := repoFilePath(conn, p.SourcePath)
			entry, exists := tree[oldPath]
			if !exists || entry.SHA != p.SourceSHA {
				return nil, conflictError(p.SourcePath+" は GitHub 側で更新されています。同期を待ってからやり直してください", "", "")
			}
			moved[oldPath] = repoFilePath(conn, result.Paths[p.ID])
		}
		changes := make([]githubapp.TreeChange, 0, len(moved)*2)
		for oldPath, newPath := range moved {
			if _, occupied := tree[newPath]; occupied && moved[newPath] == "" {
				return nil, &commitError{Status: http.StatusConflict, Code: "slug_taken", Message: "移動先に同じ名前のファイルがあります: " + newPath}
			}
			entry := tree[oldPath]
			changes = append(changes,
				githubapp.TreeChange{Path: newPath, SHA: entry.SHA, Mode: entry.Mode, Type: entry.Type},
				githubapp.TreeChange{Path: oldPath, Delete: true})
		}
		return changes, nil
	})
	if err != nil {
		return nil, err
	}
	result.Commit = commit
	h.TriggerSync(conn.ID)
	return result, nil
}

// repoPathForMovedPage はフォルダ移動後のファイルパスを返す。フォルダ内の相対位置を保つ。
func repoPathForMovedPage(p *model.Page, from, to, newSlug string) string {
	if strings.HasPrefix(p.SourcePath, from+"/") {
		rest := strings.TrimPrefix(p.SourcePath, from+"/")
		if to == "" {
			return rest
		}
		return to + "/" + rest
	}
	// Skills.md のようにフォルダの外にあるトップページ
	return newSlug + path.Ext(p.SourcePath)
}
