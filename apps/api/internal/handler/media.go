package handler

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/klados/api/internal/model"
	"github.com/klados/api/internal/storage"
	"github.com/minio/minio-go/v7"
	"gorm.io/gorm"
)

type MediaHandler struct {
	DB       *gorm.DB
	Storage  storage.Storage
	Minio    *minio.Client
	Bucket   string
	Endpoint string
}

const maxSVGInspectBytes = 512 * 1024

var svgEventHandlerRe = regexp.MustCompile(`(?i)[\s"'/]on[a-z]+\s*=`)

// isDangerousSVG はSVG全体を検査し、スクリプト実行や外部参照につながる要素・属性を拒否する。
func isDangerousSVG(r io.Reader) bool {
	data, err := io.ReadAll(io.LimitReader(r, maxSVGInspectBytes+1))
	if err != nil || len(data) > maxSVGInspectBytes {
		return true
	}
	content := strings.ToLower(string(data))

	dangerousPatterns := []string{
		"<script",
		"javascript:",
		"vbscript:",
		"data:text/html",
		"data:application",
		"<iframe",
		"<object",
		"<embed",
		"<foreignobject",
		"<!entity",
		"<!doctype",
		"@import",
		"expression(",
		"<animate",
		"<set ",
		"<handler",
		"<listener",
		"xlink:href=\"http",
		"href=\"http",
		"href='http",
	}
	for _, pattern := range dangerousPatterns {
		if strings.Contains(content, pattern) {
			return true
		}
	}
	return svgEventHandlerRe.MatchString(content)
}

var uploadExtByMime = map[string]string{
	"image/jpeg":      ".jpg",
	"image/png":       ".png",
	"image/gif":       ".gif",
	"image/webp":      ".webp",
	"image/svg+xml":   ".svg",
	"application/pdf": ".pdf",
}

// detectUploadType はクライアント申告のContent-Typeや拡張子を信用せず、
// ファイル先頭のバイト列から実際の種別を判定して、サーバー側で決めた拡張子を返す。
func detectUploadType(head []byte, allowSVG, allowPDF bool) (mimeType, ext string, ok bool) {
	mt := http.DetectContentType(head)
	if i := strings.Index(mt, ";"); i >= 0 {
		mt = strings.TrimSpace(mt[:i])
	}
	if mt == "text/xml" || mt == "text/plain" {
		lower := strings.ToLower(string(head))
		if allowSVG && strings.Contains(lower, "<svg") {
			mt = "image/svg+xml"
		}
	}
	if mt == "image/svg+xml" && !allowSVG {
		return "", "", false
	}
	if mt == "application/pdf" && !allowPDF {
		return "", "", false
	}
	e, found := uploadExtByMime[mt]
	if !found {
		return "", "", false
	}
	return mt, e, true
}

// sniffHead は先頭512バイトを読み取り、読み取り位置を先頭へ戻す。
func sniffHead(f io.ReadSeeker) ([]byte, error) {
	head := make([]byte, 512)
	n, err := io.ReadFull(f, head)
	if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
		return nil, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	return head[:n], nil
}

func (h *MediaHandler) Upload(c *gin.Context) {
	userIDStr := c.GetString("user_id")
	siteID := c.PostForm("site_id")

	file, header, err := c.Request.FormFile("file")
	if err != nil {
		log.Printf("[MediaHandler.Upload] FormFile error: %v", err)
		c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("no file provided: %v", err)})
		return
	}
	defer file.Close()

	if header.Size > 10*1024*1024 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "file too large (max 10MB)"})
		return
	}

	head, err := sniffHead(file)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "ファイルの読み取りに失敗しました"})
		return
	}
	mimeType, ext, okType := detectUploadType(head, true, true)
	if !okType {
		c.JSON(http.StatusBadRequest, gin.H{"error": "unsupported file type"})
		return
	}

	// SVG XSS 対策: スクリプトや埋め込みオブジェクトを含む危険なSVGを拒否
	if mimeType == "image/svg+xml" {
		if isDangerousSVG(file) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "セキュリティエラー: 危険なスクリプトまたはタグが含まれているためアップロードできません"})
			return
		}
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "ファイルの読み取り位置のリセットに失敗しました"})
			return
		}
	}

	site, _, ok := requireSitePerm(c, h.DB, siteID, PermManageMedia)
	if !ok {
		return
	}
	sUID := site.ID

	mediaID := uuid.New()
	filename := fmt.Sprintf("%s%s", mediaID.String(), ext)
	storageKey := fmt.Sprintf("sites/%s/media/%s", sUID.String(), filename)

	var uploaded bool
	if h.Storage != nil {
		if err := h.Storage.Save(c.Request.Context(), storageKey, file, header.Size, mimeType); err != nil {
			log.Printf("[MediaHandler.Upload] Storage.Save error: %v (key: %s)", err, storageKey)
			c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("failed to upload file to storage: %v", err)})
			return
		}
		uploaded = true
	} else if h.Minio != nil && h.Bucket != "" {
		exists, bErr := h.Minio.BucketExists(c.Request.Context(), h.Bucket)
		if bErr != nil || !exists {
			if mErr := h.Minio.MakeBucket(c.Request.Context(), h.Bucket, minio.MakeBucketOptions{}); mErr == nil {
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
				}`, h.Bucket)
				_ = h.Minio.SetBucketPolicy(c.Request.Context(), h.Bucket, policy)
			}
		}

		_, err = h.Minio.PutObject(
			context.Background(),
			h.Bucket,
			storageKey,
			file,
			header.Size,
			minio.PutObjectOptions{ContentType: mimeType},
		)
		if err != nil {
			log.Printf("[MediaHandler.Upload] PutObject error: %v (bucket: %s, key: %s)", err, h.Bucket, storageKey)
			c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("failed to upload file to storage: %v", err)})
			return
		}
		uploaded = true
	}

	if !uploaded {
		log.Printf("[MediaHandler.Upload] No storage driver configured for key: %s", storageKey)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "no storage driver configured"})
		return
	}

	uUID, _ := uuid.Parse(userIDStr)
	cdnURL := fmt.Sprintf("/v1/public/media/%s", mediaID.String())

	media := &model.MediaFile{
		ID:           mediaID,
		SiteID:       sUID,
		UserID:       uUID,
		Filename:     filename,
		OriginalName: header.Filename,
		MimeType:     mimeType,
		Size:         header.Size,
		StorageKey:   storageKey,
		CDNURL:       cdnURL,
		CreatedAt:    time.Now(),
	}

	if err := h.DB.Create(media).Error; err != nil {
		log.Printf("[MediaHandler.Upload] DB Create error: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("failed to save media record: %v", err)})
		return
	}

	c.JSON(http.StatusCreated, gin.H{"success": true, "data": media})
}

func (h *MediaHandler) List(c *gin.Context) {
	siteID := c.Query("site_id")
	var files []model.MediaFile
	h.DB.Where("site_id = ?", siteID).Order("created_at desc").Find(&files)

	for i := range files {
		// 内部MinIOホスト名や旧URLを救済し、常に外部から到達可能な /v1/public/media/:id を返却
		files[i].CDNURL = fmt.Sprintf("/v1/public/media/%s", files[i].ID.String())
	}

	c.JSON(http.StatusOK, gin.H{"success": true, "data": files})
}

func (h *MediaHandler) Delete(c *gin.Context) {
	id := c.Param("id")
	var media model.MediaFile
	if err := h.DB.Where("id = ?", id).First(&media).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "media not found"})
		return
	}
	if _, _, ok := requireSitePerm(c, h.DB, media.SiteID.String(), PermManageMedia); !ok {
		return
	}

	if h.Storage != nil {
		_ = h.Storage.Delete(context.Background(), media.StorageKey)
	} else if h.Minio != nil && h.Bucket != "" {
		h.Minio.RemoveObject(context.Background(), h.Bucket, media.StorageKey, minio.RemoveObjectOptions{})
	}
	h.DB.Delete(&media)

	c.JSON(http.StatusOK, gin.H{"success": true})
}

func (h *MediaHandler) UploadAvatar(c *gin.Context) {
	userIDStr := c.GetString("user_id")
	uUID, err := uuid.Parse(userIDStr)
	if err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid user"})
		return
	}

	file, header, err := c.Request.FormFile("file")
	if err != nil {
		file, header, err = c.Request.FormFile("avatar")
	}
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "画像ファイルを指定してください"})
		return
	}
	defer file.Close()

	if header.Size > 5*1024*1024 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "ファイルサイズは最大5MBまでです"})
		return
	}

	head, hErr := sniffHead(file)
	if hErr != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "ファイルの読み取りに失敗しました"})
		return
	}
	mimeType, ext, okType := detectUploadType(head, false, false)
	if !okType {
		c.JSON(http.StatusBadRequest, gin.H{"error": "画像ファイル (JPEG, PNG, WebP, GIF) を指定してください"})
		return
	}

	filename := fmt.Sprintf("%s%s", uuid.New().String()[:8], ext)
	storageKey := fmt.Sprintf("avatars/%s-%s", userIDStr, filename)

	var uploaded bool
	if h.Storage != nil {
		if err := h.Storage.Save(context.Background(), storageKey, file, header.Size, mimeType); err == nil {
			uploaded = true
		} else {
			log.Printf("[MediaHandler.UploadAvatar] Storage.Save error: %v", err)
		}
	} else if h.Minio != nil && h.Bucket != "" {
		_, err = h.Minio.PutObject(
			context.Background(),
			h.Bucket,
			storageKey,
			file,
			header.Size,
			minio.PutObjectOptions{ContentType: mimeType},
		)
		if err == nil {
			uploaded = true
		} else {
			log.Printf("[MediaHandler.UploadAvatar] MinIO PutObject error: %v", err)
		}
	}

	if !uploaded {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "アバターのアップロードに失敗しました"})
		return
	}

	avatarURL := fmt.Sprintf("/v1/public/media/file/%s", storageKey)

	var user model.User
	if err := h.DB.Where("id = ?", uUID).First(&user).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "ユーザーが見つかりません"})
		return
	}

	user.AvatarURL = avatarURL
	if err := h.DB.Save(&user).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "ユーザー情報の更新に失敗しました"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"avatar_url": avatarURL,
			"user":       user,
		},
	})
}

func (h *MediaHandler) ServeFile(c *gin.Context) {
	key := c.Param("key")
	key = strings.TrimPrefix(key, "/")

	// GitHub から取り込んだ画像は公開範囲を判定する ServeAsset からのみ配信する
	if strings.HasPrefix(key, "github/") {
		c.JSON(http.StatusNotFound, gin.H{"error": "file not found"})
		return
	}

	if h.Storage != nil {
		rc, size, cType, err := h.Storage.Get(c.Request.Context(), key)
		if err == nil {
			defer rc.Close()
			c.Header("Cache-Control", "public, max-age=86400")
			cType = applySafeServeHeaders(c, cType)
			if strings.Contains(strings.ToLower(cType), "svg") {
				c.Header("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
			}
			c.DataFromReader(http.StatusOK, size, cType, rc, nil)
			return
		}
	}

	if h.Minio != nil && h.Bucket != "" {
		obj, err := h.Minio.GetObject(c.Request.Context(), h.Bucket, key, minio.GetObjectOptions{})
		if err == nil {
			defer obj.Close()
			stat, sErr := obj.Stat()
			if sErr == nil {
				c.Header("Cache-Control", "public, max-age=86400")
				stat.ContentType = applySafeServeHeaders(c, stat.ContentType)
				if strings.Contains(strings.ToLower(stat.ContentType), "svg") {
					c.Header("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
				}
				c.DataFromReader(http.StatusOK, stat.Size, stat.ContentType, obj, nil)
				return
			}
		}
	}

	c.JSON(http.StatusNotFound, gin.H{"error": "file not found"})
}

func (h *MediaHandler) ServeByID(c *gin.Context) {
	idStr := strings.TrimPrefix(c.Param("id"), "/")
	idStr = strings.TrimPrefix(strings.TrimPrefix(idStr, "media:"), "klados-media:")
	cleanID := strings.TrimSuffix(idStr, filepath.Ext(idStr))
	cleanID = strings.TrimPrefix(strings.TrimPrefix(cleanID, "media:"), "klados-media:")

	var media model.MediaFile
	var found bool

	// 1. UUID での主キー検索（cleanID または idStr）
	if uUID, err := uuid.Parse(cleanID); err == nil && uUID != uuid.Nil {
		if err := h.DB.Where("id = ?", uUID).First(&media).Error; err == nil && media.ID != uuid.Nil {
			found = true
		}
	}
	if !found {
		if uUID, err := uuid.Parse(idStr); err == nil && uUID != uuid.Nil {
			if err := h.DB.Where("id = ?", uUID).First(&media).Error; err == nil && media.ID != uuid.Nil {
				found = true
			}
		}
	}

	// 2. filename, original_name, storage_key での検索（旧データや拡張子付き、元ファイル名でのアクセス対応）
	if !found {
		if err := h.DB.Where(
			"filename = ? OR filename = ? OR original_name = ? OR original_name = ? OR storage_key LIKE ? OR storage_key LIKE ?",
			idStr, cleanID, idStr, cleanID, "%/"+idStr, "%/"+cleanID+"%",
		).First(&media).Error; err == nil && media.ID != uuid.Nil {
			found = true
		}
	}

	if !found {
		log.Printf("[MediaHandler.ServeByID] Media record not found in DB for id: '%s' (cleanID: '%s', idStr: '%s')", c.Param("id"), cleanID, idStr)
		c.JSON(http.StatusNotFound, gin.H{"error": "media not found"})
		return
	}

	if c.Query("format") == "json" {
		c.JSON(http.StatusOK, gin.H{"success": true, "data": media})
		return
	}

	// 3. ストレージから直接ストリーミング配信
	cleanKey := strings.TrimPrefix(media.StorageKey, "/")
	keysToTry := []string{
		media.StorageKey,
		cleanKey,
		strings.TrimPrefix(cleanKey, h.Bucket+"/"),
	}
	if idx := strings.Index(cleanKey, "/media/"); idx != -1 {
		keysToTry = append(keysToTry, cleanKey[idx+1:], cleanKey[idx+7:])
	}
	if media.Filename != "" && media.Filename != media.StorageKey {
		keysToTry = append(keysToTry, media.Filename)
	}

	// 3.1. h.Storage (Local or configured S3) からの取得
	if h.Storage != nil {
		for _, key := range keysToTry {
			if key == "" {
				continue
			}
			rc, size, cType, err := h.Storage.Get(c.Request.Context(), key)
			if err == nil {
				defer rc.Close()
				contentType := media.MimeType
				if contentType == "" {
					contentType = cType
				}
				if contentType == "" {
					contentType = "application/octet-stream"
				}

				c.Header("Cache-Control", "public, max-age=86400")
				contentType = applySafeServeHeaders(c, contentType)
				if strings.Contains(strings.ToLower(contentType), "svg") {
					c.Header("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
				}
				c.DataFromReader(http.StatusOK, size, contentType, rc, nil)
				return
			}
		}
	}

	// 3.2. MinIO から直接ストリーミング配信 (レガシーフォールバック)
	if h.Minio != nil && h.Bucket != "" && media.StorageKey != "" {
		cleanKey := strings.TrimPrefix(media.StorageKey, "/")
		keysToTry := []string{
			media.StorageKey,
			cleanKey,
			strings.TrimPrefix(cleanKey, h.Bucket+"/"),
		}
		if idx := strings.Index(cleanKey, "/media/"); idx != -1 {
			keysToTry = append(keysToTry, cleanKey[idx+1:], cleanKey[idx+7:])
		}
		if media.Filename != "" && media.Filename != media.StorageKey {
			keysToTry = append(keysToTry, media.Filename)
		}

		var foundObj *minio.Object
		var stat minio.ObjectInfo
		for _, key := range keysToTry {
			if key == "" {
				continue
			}
			obj, err := h.Minio.GetObject(c.Request.Context(), h.Bucket, key, minio.GetObjectOptions{})
			if err == nil {
				st, sErr := obj.Stat()
				if sErr == nil {
					foundObj = obj
					stat = st
					break
				}
				obj.Close()
			}
		}

		if foundObj != nil {
			defer foundObj.Close()
			contentType := media.MimeType
			if contentType == "" {
				contentType = stat.ContentType
			}
			if contentType == "" {
				contentType = "application/octet-stream"
			}
			c.Header("Cache-Control", "public, max-age=86400")
			contentType = applySafeServeHeaders(c, contentType)
			if strings.Contains(strings.ToLower(contentType), "svg") {
				c.Header("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
			}
			c.DataFromReader(http.StatusOK, stat.Size, contentType, foundObj, nil)
			return
		} else {
			log.Printf("[MediaHandler.ServeByID] MinIO object not found for media ID %s across keys %v in bucket '%s'", media.ID, keysToTry, h.Bucket)
		}
	}

	log.Printf("[MediaHandler.ServeByID] Media content not found in storage for media ID: %s", media.ID)
	c.JSON(http.StatusNotFound, gin.H{"error": "media content not found in storage"})
}

// getMediaReader attempts to open a stream for the given media file across storage drivers and fallback paths
func (h *MediaHandler) getMediaReader(ctx context.Context, media model.MediaFile) (io.ReadCloser, int64, string, error) {
	cleanKey := strings.TrimPrefix(media.StorageKey, "/")
	keysToTry := []string{
		media.StorageKey,
		cleanKey,
		media.Filename,
		fmt.Sprintf("sites/%s/media/%s", media.SiteID.String(), media.Filename),
		media.ID.String(),
	}
	if h.Bucket != "" {
		keysToTry = append(keysToTry, strings.TrimPrefix(cleanKey, h.Bucket+"/"))
	}
	if idx := strings.Index(cleanKey, "/media/"); idx != -1 {
		keysToTry = append(keysToTry, cleanKey[idx+1:], cleanKey[idx+7:])
	}
	if media.Filename != "" && media.Filename != media.StorageKey {
		keysToTry = append(keysToTry, media.Filename)
	}
	if media.OriginalName != "" {
		keysToTry = append(keysToTry,
			media.OriginalName,
			fmt.Sprintf("sites/%s/media/%s", media.SiteID.String(), media.OriginalName),
			fmt.Sprintf("media/%s", media.OriginalName),
			fmt.Sprintf("%s/%s", media.SiteID.String(), media.OriginalName),
		)
	}
	if media.ID != uuid.Nil {
		ext := filepath.Ext(media.Filename)
		if ext == "" {
			ext = filepath.Ext(media.OriginalName)
		}
		keysToTry = append(keysToTry,
			media.ID.String(),
			media.ID.String()+ext,
			fmt.Sprintf("sites/%s/media/%s%s", media.SiteID.String(), media.ID.String(), ext),
			fmt.Sprintf("media/%s%s", media.ID.String(), ext),
		)
	}

	if h.Storage != nil {
		for _, key := range keysToTry {
			if key == "" {
				continue
			}
			rc, size, cType, err := h.Storage.Get(ctx, key)
			if err == nil {
				contentType := media.MimeType
				if contentType == "" {
					contentType = cType
				}
				if contentType == "" {
					contentType = "application/octet-stream"
				}
				return rc, size, contentType, nil
			}
		}
	}

	if h.Minio != nil && h.Bucket != "" {
		for _, key := range keysToTry {
			if key == "" {
				continue
			}
			obj, err := h.Minio.GetObject(ctx, h.Bucket, key, minio.GetObjectOptions{})
			if err == nil {
				stat, sErr := obj.Stat()
				if sErr == nil {
					contentType := media.MimeType
					if contentType == "" {
						contentType = stat.ContentType
					}
					if contentType == "" {
						contentType = "application/octet-stream"
					}
					return obj, stat.Size, contentType, nil
				}
				obj.Close()
			}
		}
	}

	return nil, 0, "", fmt.Errorf("media file not found: %s", media.ID)
}

// MediaManifestItem represents metadata exported in manifest.json
type MediaManifestItem struct {
	ID           uuid.UUID `json:"id"`
	SiteID       uuid.UUID `json:"site_id"`
	Filename     string    `json:"filename"`
	OriginalName string    `json:"original_name"`
	MimeType     string    `json:"mime_type"`
	Size         int64     `json:"size"`
	StorageKey   string    `json:"storage_key"`
	Width        int       `json:"width,omitempty"`
	Height       int       `json:"height,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}

// Export packages all media files for a site (or all media) into a ZIP archive with manifest.json
func (h *MediaHandler) Export(c *gin.Context) {
	siteID := c.Query("site_id")
	if siteID == "" {
		siteID = c.Param("id")
	}

	var sUID uuid.UUID
	var siteSlug string
	if siteID != "" {
		if parsed, err := uuid.Parse(siteID); err == nil {
			sUID = parsed
			var s model.Site
			if err2 := h.DB.Where("id = ?", sUID).First(&s).Error; err2 == nil {
				siteSlug = s.Slug
			}
		} else {
			var s model.Site
			if err2 := h.DB.Where("slug = ? OR custom_domain = ?", siteID, siteID).First(&s).Error; err2 == nil {
				sUID = s.ID
				siteSlug = s.Slug
			}
		}
	}

	var files []model.MediaFile
	query := h.DB.Model(&model.MediaFile{})
	if sUID != uuid.Nil {
		query = query.Where("site_id = ?", sUID)
	}

	if err := query.Order("created_at asc").Find(&files).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "メディア一覧の取得に失敗しました"})
		return
	}

	buf := new(bytes.Buffer)
	zw := zip.NewWriter(buf)

	manifestList := make([]MediaManifestItem, 0, len(files))

	for _, file := range files {
		manifestList = append(manifestList, MediaManifestItem{
			ID:           file.ID,
			SiteID:       file.SiteID,
			Filename:     file.Filename,
			OriginalName: file.OriginalName,
			MimeType:     file.MimeType,
			Size:         file.Size,
			StorageKey:   file.StorageKey,
			Width:        file.Width,
			Height:       file.Height,
			CreatedAt:    file.CreatedAt,
		})

		rc, _, _, err := h.getMediaReader(c.Request.Context(), file)
		if err != nil {
			log.Printf("[MediaHandler.Export] Warning: skipped missing file for media %s: %v", file.ID, err)
			continue
		}

		entryName := file.Filename
		if entryName == "" {
			entryName = file.ID.String()
		}

		w, err := zw.Create(entryName)
		if err != nil {
			rc.Close()
			continue
		}
		_, _ = io.Copy(w, rc)
		rc.Close()
	}

	// Write manifest.json
	manifestBytes, err := json.MarshalIndent(manifestList, "", "  ")
	if err == nil {
		if mw, mErr := zw.Create("manifest.json"); mErr == nil {
			_, _ = mw.Write(manifestBytes)
		}
	}

	if err := zw.Close(); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "ZIPアーカイブの作成に失敗しました"})
		return
	}

	exportFilename := "media-export.zip"
	if siteSlug != "" {
		exportFilename = fmt.Sprintf("%s-media-export.zip", siteSlug)
	}

	c.Header("Content-Type", "application/zip")
	c.Header("Content-Disposition", fmt.Sprintf("attachment; filename=\"%s\"", exportFilename))
	c.Data(http.StatusOK, "application/zip", buf.Bytes())
}

// Import unzips an archive containing media files and optional manifest.json, restoring them to storage and database
func (h *MediaHandler) Import(c *gin.Context) {
	userIDStr := c.GetString("user_id")
	uUID, _ := uuid.Parse(userIDStr)

	siteID := c.PostForm("site_id")
	if siteID == "" {
		siteID = c.Param("id")
	}
	if siteID == "" {
		siteID = c.Query("site_id")
	}

	site, _, ok := requireSitePerm(c, h.DB, siteID, PermManageMedia)
	if !ok {
		return
	}
	sUID := site.ID

	file, header, err := c.Request.FormFile("file")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "インポートするZIPファイルを指定してください"})
		return
	}
	defer file.Close()

	zipReader, err := zip.NewReader(file, header.Size)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("無効なZIPファイルです: %v", err)})
		return
	}

	// 1. manifest.json があれば読み込み
	manifestMap := make(map[string]MediaManifestItem)
	for _, zf := range zipReader.File {
		if strings.EqualFold(filepath.Base(zf.Name), "manifest.json") {
			rc, oErr := zf.Open()
			if oErr == nil {
				var items []MediaManifestItem
				if decErr := json.NewDecoder(rc).Decode(&items); decErr == nil {
					for _, item := range items {
						if item.Filename != "" {
							manifestMap[item.Filename] = item
							manifestMap[strings.ToLower(item.Filename)] = item
						}
						if item.ID != uuid.Nil {
							manifestMap[item.ID.String()] = item
							manifestMap[strings.ToLower(item.ID.String())] = item
						}
					}
				}
				rc.Close()
			}
			break
		}
	}

	importedCount := 0
	skippedCount := 0

	// ZIP爆弾・大量エントリ対策
	const (
		maxImportEntries   = 1000
		maxImportFileBytes = 10 * 1024 * 1024
		maxImportTotal     = 200 * 1024 * 1024
	)
	if len(zipReader.File) > maxImportEntries {
		c.JSON(http.StatusBadRequest, gin.H{"error": "ZIPに含まれるファイル数が多すぎます"})
		return
	}
	var totalBytes int64

	for _, zf := range zipReader.File {
		if zf.FileInfo().IsDir() {
			continue
		}
		baseName := filepath.Base(zf.Name)
		if strings.HasPrefix(baseName, ".") || strings.EqualFold(baseName, "manifest.json") || strings.Contains(zf.Name, "__MACOSX") {
			continue
		}
		if zf.UncompressedSize64 > maxImportFileBytes {
			skippedCount++
			continue
		}

		rc, oErr := zf.Open()
		if oErr != nil {
			skippedCount++
			continue
		}
		data, rErr := io.ReadAll(io.LimitReader(rc, maxImportFileBytes+1))
		rc.Close()
		if rErr != nil || len(data) > maxImportFileBytes {
			skippedCount++
			continue
		}
		totalBytes += int64(len(data))
		if totalBytes > maxImportTotal {
			c.JSON(http.StatusBadRequest, gin.H{"error": "ZIPの展開後サイズが大きすぎます"})
			return
		}

		// 拡張子・manifestの申告MIMEは信用せず、内容から種別と拡張子を決定する
		mimeType, ext, okType := detectUploadType(data, true, true)
		if !okType {
			skippedCount++
			continue
		}
		if mimeType == "image/svg+xml" && isDangerousSVG(bytes.NewReader(data)) {
			skippedCount++
			continue
		}

		originExt := filepath.Ext(baseName)
		cleanBase := strings.TrimSuffix(baseName, originExt)

		var mediaID uuid.UUID
		originalName := baseName

		// manifest.json からメタデータを優先取得
		if mItem, ok := manifestMap[baseName]; ok && mItem.ID != uuid.Nil {
			mediaID = mItem.ID
			if mItem.OriginalName != "" {
				originalName = mItem.OriginalName
			}
		} else if mItem, ok := manifestMap[cleanBase]; ok && mItem.ID != uuid.Nil {
			mediaID = mItem.ID
			if mItem.OriginalName != "" {
				originalName = mItem.OriginalName
			}
		} else if parsedUID, pErr := uuid.Parse(cleanBase); pErr == nil && parsedUID != uuid.Nil {
			// ファイル名がUUIDの場合はそのUUIDをそのまま保持
			mediaID = parsedUID
		} else {
			mediaID = uuid.New()
		}

		// 他サイトのメディアIDを指定して上書き（IDOR）されないよう、所有サイトを確認する
		var existing model.MediaFile
		existingFound := h.DB.Where("id = ?", mediaID).First(&existing).Error == nil
		if existingFound && existing.SiteID != sUID {
			mediaID = uuid.New()
			existingFound = false
		}

		filename := fmt.Sprintf("%s%s", mediaID.String(), ext)
		storageKey := fmt.Sprintf("sites/%s/media/%s", sUID.String(), filename)
		size := int64(len(data))

		var saveErr error
		if h.Storage != nil {
			saveErr = h.Storage.Save(c.Request.Context(), storageKey, bytes.NewReader(data), size, mimeType)
		} else if h.Minio != nil && h.Bucket != "" {
			_, saveErr = h.Minio.PutObject(c.Request.Context(), h.Bucket, storageKey, bytes.NewReader(data), size, minio.PutObjectOptions{
				ContentType: mimeType,
			})
		} else {
			saveErr = fmt.Errorf("no storage driver configured")
		}

		if saveErr != nil {
			log.Printf("[MediaHandler.Import] Save error for %s: %v", storageKey, saveErr)
			skippedCount++
			continue
		}

		cdnURL := fmt.Sprintf("/v1/public/media/%s", mediaID.String())
		if existingFound {
			existing.Filename = filename
			existing.OriginalName = originalName
			existing.MimeType = mimeType
			existing.Size = size
			existing.StorageKey = storageKey
			existing.CDNURL = cdnURL
			_ = h.DB.Save(&existing)
		} else {
			newMedia := model.MediaFile{
				ID:           mediaID,
				SiteID:       sUID,
				UserID:       uUID,
				Filename:     filename,
				OriginalName: originalName,
				MimeType:     mimeType,
				Size:         size,
				StorageKey:   storageKey,
				CDNURL:       cdnURL,
				CreatedAt:    time.Now(),
			}
			if cErr := h.DB.Create(&newMedia).Error; cErr != nil {
				log.Printf("[MediaHandler.Import] DB Create error for %s: %v", mediaID, cErr)
			}
		}

		importedCount++
	}

	c.JSON(http.StatusOK, gin.H{
		"success":        true,
		"imported_count": importedCount,
		"skipped_count":  skippedCount,
		"message":        fmt.Sprintf("%d 件のメディアファイルをインポートしました（スキップ: %d 件）", importedCount, skippedCount),
	})
}


var safeServeTypes = map[string]bool{
	"image/jpeg":      true,
	"image/png":       true,
	"image/gif":       true,
	"image/webp":      true,
	"image/avif":      true,
	"image/bmp":       true,
	"image/x-icon":    true,
	"image/svg+xml":   true,
	"application/pdf": true,
}

// applySafeServeHeaders は配信するファイルに共通の防御ヘッダーを付与し、
// 画像・PDF以外（HTMLなど）がAPIオリジン上で実行されないよう強制ダウンロード扱いにする。
func applySafeServeHeaders(c *gin.Context, cType string) string {
	c.Header("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	c.Header("X-Content-Type-Options", "nosniff")
	base := strings.ToLower(strings.TrimSpace(strings.SplitN(cType, ";", 2)[0]))
	if !safeServeTypes[base] {
		c.Header("Content-Disposition", "attachment")
		return "application/octet-stream"
	}
	c.Header("Content-Disposition", "inline")
	return cType
}
