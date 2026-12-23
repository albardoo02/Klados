package wiki

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
)

// Role は利用者の権限
type Role string

const (
	RoleAdmin  Role = "admin"  // 編集・移動・削除・利用者の管理
	RoleEditor Role = "editor" // 編集・移動・アップロード
)

// User は利用者
type User struct {
	ID        int64
	Name      string
	Role      Role
	CreatedAt time.Time
}

// IsAdmin は管理者かを返す
func (u *User) IsAdmin() bool { return u != nil && u.Role == RoleAdmin }

var (
	ErrBadLogin    = errors.New("名前かパスワードが違います")
	ErrBadUserName = errors.New("名前は 1〜32 文字で、空白や記号 / # ? を含めないでください")
	ErrWeakPass    = errors.New("パスワードは 10 文字以上にしてください")
	ErrUserExists  = errors.New("同じ名前の利用者がすでにいます")
)

// SessionTTL はログインの有効期間
const SessionTTL = 30 * 24 * time.Hour

// CreateUser は利用者を作る
func (s *Service) CreateUser(ctx context.Context, name, password string, role Role) (*User, error) {
	name = strings.TrimSpace(name)
	if n := utf8.RuneCountInString(name); n == 0 || n > 32 || strings.ContainsAny(name, " \t/#?") {
		return nil, ErrBadUserName
	}
	if utf8.RuneCountInString(password) < 10 {
		return nil, ErrWeakPass
	}
	if role != RoleAdmin && role != RoleEditor {
		return nil, errors.New("権限は admin か editor です")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}
	now := s.now()
	r, err := s.db.ExecContext(ctx, `INSERT INTO users (name, password_hash, role, created_at) VALUES (?, ?, ?, ?)`,
		name, string(hash), string(role), now.Format(timeFormat))
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return nil, ErrUserExists
		}
		return nil, err
	}
	id, _ := r.LastInsertId()
	return &User{ID: id, Name: name, Role: role, CreatedAt: now}, nil
}

// SetPassword はパスワードを変え、その利用者のログインをすべて切る
func (s *Service) SetPassword(ctx context.Context, name, password string) error {
	if utf8.RuneCountInString(password) < 10 {
		return ErrWeakPass
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	r, err := s.db.ExecContext(ctx, `UPDATE users SET password_hash = ? WHERE name = ?`, string(hash), name)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	_, err = s.db.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = (SELECT id FROM users WHERE name = ?)`, name)
	return err
}

// Users は利用者の一覧を返す
func (s *Service) Users(ctx context.Context) ([]User, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, role, created_at FROM users ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		var u User
		var created string
		if err := rows.Scan(&u.ID, &u.Name, &u.Role, &created); err != nil {
			return nil, err
		}
		u.CreatedAt = parseTime(created)
		out = append(out, u)
	}
	return out, rows.Err()
}

// dummyHash は存在しない利用者でも同じだけ時間をかけるための値
var dummyHash, _ = bcrypt.GenerateFromPassword([]byte("klados-dummy-password"), bcrypt.DefaultCost)

// Login はパスワードを確かめ、新しいセッションのトークンを返す
func (s *Service) Login(ctx context.Context, name, password string) (string, *User, error) {
	var u User
	var hash, created string
	err := s.db.QueryRowContext(ctx, `SELECT id, name, role, created_at, password_hash FROM users WHERE name = ?`, strings.TrimSpace(name)).
		Scan(&u.ID, &u.Name, &u.Role, &created, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		_ = bcrypt.CompareHashAndPassword(dummyHash, []byte(password))
		return "", nil, ErrBadLogin
	}
	if err != nil {
		return "", nil, err
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) != nil {
		return "", nil, ErrBadLogin
	}
	u.CreatedAt = parseTime(created)
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", nil, err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	sum := sha256.Sum256([]byte(token))
	if _, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at < ?`, s.now().Format(timeFormat)); err != nil {
		return "", nil, err
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO sessions (token_hash, user_id, expires_at) VALUES (?, ?, ?)`,
		sum[:], u.ID, s.now().Add(SessionTTL).Format(timeFormat)); err != nil {
		return "", nil, err
	}
	return token, &u, nil
}

// SessionUser はセッションのトークンから利用者を返す。無効なら nil
func (s *Service) SessionUser(ctx context.Context, token string) (*User, error) {
	if token == "" {
		return nil, nil
	}
	sum := sha256.Sum256([]byte(token))
	var u User
	var created string
	err := s.db.QueryRowContext(ctx, `SELECT u.id, u.name, u.role, u.created_at FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = ? AND s.expires_at > ?`, sum[:], s.now().Format(timeFormat)).Scan(&u.ID, &u.Name, &u.Role, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	u.CreatedAt = parseTime(created)
	return &u, nil
}

// Logout はセッションを消す
func (s *Service) Logout(ctx context.Context, token string) error {
	sum := sha256.Sum256([]byte(token))
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash = ?`, sum[:])
	return err
}
