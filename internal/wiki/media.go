package wiki

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

// MaxMediaSize はアップロードできるファイルの大きさ
const MaxMediaSize = 20 << 20

// 受け付けるファイルの種類。SVG はスクリプトを含められるので受け付けない
var allowedMedia = map[string]string{
	"image/png":       ".png",
	"image/jpeg":      ".jpg",
	"image/gif":       ".gif",
	"image/webp":      ".webp",
	"application/pdf": ".pdf",
}

var ErrMediaType = errors.New("PNG・JPEG・GIF・WebP・PDF のファイルだけをアップロードできます")

// Media はアップロードされたファイル
type Media struct {
	Name      string
	MIME      string
	Size      int64
	CreatedAt time.Time
}

// MediaName はファイル名をメディアの名前として使える形にする
func MediaName(name string) (string, error) {
	name = filepath.Base(strings.ReplaceAll(name, `\`, "/"))
	name = strings.TrimSpace(name)
	var b strings.Builder
	for _, r := range name {
		switch {
		case unicode.IsControl(r) || strings.ContainsRune(`/\?#%"<>|:*`, r):
			b.WriteRune('_')
		default:
			b.WriteRune(r)
		}
	}
	name = b.String()
	if name == "" || name == "." || name == ".." || strings.HasPrefix(name, ".") || len(name) > 200 {
		return "", errors.New("ファイル名が正しくありません")
	}
	return name, nil
}

// SaveMedia はファイルを保存する。同じ名前のファイルがあれば上書きしない
func (s *Service) SaveMedia(ctx context.Context, name string, r io.Reader, user *User) (*Media, error) {
	name, err := MediaName(name)
	if err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(r, MaxMediaSize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxMediaSize {
		return nil, fmt.Errorf("ファイルは %d MB までです", MaxMediaSize>>20)
	}
	mime := http.DetectContentType(data)
	if i := strings.IndexByte(mime, ';'); i >= 0 {
		mime = mime[:i]
	}
	ext, ok := allowedMedia[mime]
	if !ok {
		return nil, ErrMediaType
	}
	if e := strings.ToLower(filepath.Ext(name)); e != ext && !(ext == ".jpg" && e == ".jpeg") {
		name += ext
	}
	var userID sql.NullInt64
	if user != nil {
		userID = sql.NullInt64{Int64: user.ID, Valid: true}
	}
	now := s.now()
	if _, err := s.db.ExecContext(ctx, `INSERT INTO media (name, mime, size, user_id, created_at) VALUES (?, ?, ?, ?, ?)`,
		name, mime, len(data), userID, now.Format(timeFormat)); err != nil {
		if strings.Contains(err.Error(), "UNIQUE") || strings.Contains(err.Error(), "PRIMARY") {
			return nil, fmt.Errorf("%s はすでにあります", name)
		}
		return nil, err
	}
	if err := os.MkdirAll(s.media, 0o755); err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp(s.media, ".upload-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return nil, err
	}
	if err := tmp.Close(); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp.Name(), filepath.Join(s.media, name)); err != nil {
		s.db.ExecContext(ctx, `DELETE FROM media WHERE name = ?`, name)
		return nil, err
	}
	return &Media{Name: name, MIME: mime, Size: int64(len(data)), CreatedAt: now}, nil
}

// OpenMedia はファイルを開く
func (s *Service) OpenMedia(ctx context.Context, name string) (*os.File, *Media, error) {
	m := &Media{}
	var created string
	err := s.db.QueryRowContext(ctx, `SELECT name, mime, size, created_at FROM media WHERE name = ?`, name).Scan(&m.Name, &m.MIME, &m.Size, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, err
	}
	m.CreatedAt = parseTime(created)
	f, err := os.Open(filepath.Join(s.media, m.Name))
	if err != nil {
		return nil, nil, err
	}
	return f, m, nil
}

// MediaList はファイルの一覧を新しい順に返す
func (s *Service) MediaList(ctx context.Context, limit int) ([]Media, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT name, mime, size, created_at FROM media ORDER BY created_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Media
	for rows.Next() {
		var m Media
		var created string
		if err := rows.Scan(&m.Name, &m.MIME, &m.Size, &created); err != nil {
			return nil, err
		}
		m.CreatedAt = parseTime(created)
		out = append(out, m)
	}
	return out, rows.Err()
}
