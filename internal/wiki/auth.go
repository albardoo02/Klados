package wiki

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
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
	// Manual は、権限を管理者が決めたとき true。外部ログインの条件では変わらない
	Manual bool
	// Logins は連携している外部ログインの名前（Users だけが入れる）
	Logins string
}

// IsAdmin は管理者かを返す
func (u *User) IsAdmin() bool { return u != nil && u.Role == RoleAdmin }

var (
	ErrBadLogin    = errors.New("名前かパスワードが違います")
	ErrBadUserName = errors.New("名前は 1〜32 文字で、空白や記号 / # ? を含めないでください")
	ErrWeakPass    = errors.New("パスワードは 10 文字以上にしてください")
	ErrLongPass    = errors.New("パスワードが長すぎます（72 バイトまで）")
	ErrBadRole     = errors.New("権限は admin か editor です")
	ErrNoUser      = errors.New("その名前の利用者はいません")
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
	if err := checkPassword(password); err != nil {
		return nil, err
	}
	if role != RoleAdmin && role != RoleEditor {
		return nil, ErrBadRole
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

func checkPassword(p string) error {
	switch {
	case utf8.RuneCountInString(p) < 10:
		return ErrWeakPass
	case len(p) > 72: // bcrypt の上限
		return ErrLongPass
	}
	return nil
}

// UserByName は名前から利用者を返す
func (s *Service) UserByName(ctx context.Context, name string) (*User, error) {
	var u User
	var created string
	err := s.db.QueryRowContext(ctx, `SELECT id, name, role, created_at FROM users WHERE name = ?`, name).Scan(&u.ID, &u.Name, &u.Role, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoUser
	}
	u.CreatedAt = parseTime(created)
	return &u, err
}

// HasPassword はパスワードでログインできる利用者かを返す（外部ログインだけの利用者は false）
func (s *Service) HasPassword(ctx context.Context, id int64) (bool, error) {
	var ok bool
	err := s.db.QueryRowContext(ctx, `SELECT password_hash <> '' FROM users WHERE id = ?`, id).Scan(&ok)
	return ok, err
}

// ChangePassword は今のパスワードを確かめてから変え、新しいセッションのトークンを返す。ほかの端末のログインは切れる
func (s *Service) ChangePassword(ctx context.Context, name, current, next string) (string, error) {
	if _, _, err := s.Login(ctx, name, current); err != nil {
		return "", err
	}
	if err := s.SetPassword(ctx, name, next); err != nil {
		return "", err
	}
	token, _, err := s.Login(ctx, name, next)
	return token, err
}

// SetPassword はパスワードを変え、その利用者のログインをすべて切る
func (s *Service) SetPassword(ctx context.Context, name, password string) error {
	if err := checkPassword(password); err != nil {
		return err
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
		return ErrNoUser
	}
	_, err = s.db.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = (SELECT id FROM users WHERE name = ?)`, name)
	return err
}

// SetRole は利用者の権限を変える。以後は外部ログインの条件より優先する
func (s *Service) SetRole(ctx context.Context, name string, role Role) error {
	if role != RoleAdmin && role != RoleEditor {
		return ErrBadRole
	}
	return s.updateUser(ctx, `UPDATE users SET role = ?, role_manual = 1 WHERE name = ?`, string(role), name)
}

// FollowRules は、次のログインから外部ログインの条件で権限を決めるように戻す
func (s *Service) FollowRules(ctx context.Context, name string) error {
	return s.updateUser(ctx, `UPDATE users SET role_manual = 0 WHERE name = ? AND password_hash = ''`, name)
}

// DeleteUser は利用者を消す。ログインは切れるが、編集の履歴は名前とともに残る。
// 外部ログインの利用者は、プロバイダが許す限り次のログインで作り直される。
func (s *Service) DeleteUser(ctx context.Context, name string) error {
	return s.updateUser(ctx, `DELETE FROM users WHERE name = ?`, name)
}

func (s *Service) updateUser(ctx context.Context, query string, args ...any) error {
	r, err := s.db.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return ErrNoUser
	}
	return nil
}

// Users は利用者の一覧を返す
func (s *Service) Users(ctx context.Context) ([]User, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, role, created_at, role_manual,
		COALESCE((SELECT group_concat(provider, ', ') FROM user_identities i WHERE i.user_id = users.id), '') FROM users ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		var u User
		var created string
		if err := rows.Scan(&u.ID, &u.Name, &u.Role, &created, &u.Manual, &u.Logins); err != nil {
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
	if hash == "" {
		// 外部ログイン専用の利用者
		_ = bcrypt.CompareHashAndPassword(dummyHash, []byte(password))
		return "", nil, ErrBadLogin
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) != nil {
		return "", nil, ErrBadLogin
	}
	u.CreatedAt = parseTime(created)
	token, err := s.newSession(ctx, u.ID)
	if err != nil {
		return "", nil, err
	}
	return token, &u, nil
}

func (s *Service) newSession(ctx context.Context, userID int64) (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	sum := sha256.Sum256([]byte(token))
	if _, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at < ?`, s.now().Format(timeFormat)); err != nil {
		return "", err
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO sessions (token_hash, user_id, expires_at) VALUES (?, ?, ?)`,
		sum[:], userID, s.now().Add(SessionTTL).Format(timeFormat)); err != nil {
		return "", err
	}
	return token, nil
}

// Identity は外部ログイン（拡張の AuthProvider）で確かめた利用者
type Identity struct {
	Provider string // プロバイダの名前（本体が設定する）
	Subject  string // プロバイダの中で変わらない ID
	Name     string // 利用者名の候補（初めてログインしたときだけ使う）
	Role     Role   // 初めてログインしたときの権限。空なら editor
	// Managed が true なら、ログインのたびに Role に合わせる。Role が空なら権限が無いものとして断り、
	// ログイン中の端末も切る。ただし管理者が権限を決めた人（User.Manual）には適用しない
	Managed bool
}

// ErrNotAllowed は外部ログインの人が、どの条件にも合わないとき
var ErrNotAllowed = errors.New("このアカウントには、このサイトの権限がありません")

// LoginExternal は外部ログインの利用者でセッションを作る。初めてなら利用者を作る
func (s *Service) LoginExternal(ctx context.Context, id Identity) (string, *User, error) {
	if id.Provider == "" || strings.TrimSpace(id.Subject) == "" {
		return "", nil, errors.New("外部ログインの結果が正しくありません")
	}
	role := id.Role
	if role == "" && !id.Managed {
		role = RoleEditor
	}
	if role != RoleAdmin && role != RoleEditor && role != "" {
		return "", nil, ErrBadRole
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", nil, err
	}
	defer tx.Rollback()
	var u User
	isNew := false
	var created string
	err = tx.QueryRowContext(ctx, `SELECT u.id, u.name, u.role, u.created_at, u.role_manual FROM user_identities i JOIN users u ON u.id = i.user_id
		WHERE i.provider = ? AND i.subject = ?`, id.Provider, id.Subject).Scan(&u.ID, &u.Name, &u.Role, &created, &u.Manual)
	switch {
	case err == nil:
		u.CreatedAt = parseTime(created)
		if !id.Managed || u.Manual || u.Role == role {
			break
		}
		if role == "" {
			if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, u.ID); err != nil {
				return "", nil, err
			}
			if err := tx.Commit(); err != nil {
				return "", nil, err
			}
			return "", nil, ErrNotAllowed
		}
		if _, err := tx.ExecContext(ctx, `UPDATE users SET role = ? WHERE id = ?`, string(role), u.ID); err != nil {
			return "", nil, err
		}
		u.Role = role
	case errors.Is(err, sql.ErrNoRows) && role == "":
		return "", nil, ErrNotAllowed
	case errors.Is(err, sql.ErrNoRows):
		now := s.now()
		base := cleanUserName(id.Name)
		if base == "" {
			base = id.Provider + "-user"
		}
		for i := 1; ; i++ {
			name := base
			if i > 1 {
				name = fmt.Sprintf("%s-%d", base, i)
			}
			r, err := tx.ExecContext(ctx, `INSERT INTO users (name, password_hash, role, created_at) VALUES (?, '', ?, ?)`, name, string(role), now.Format(timeFormat))
			if err != nil {
				if strings.Contains(err.Error(), "UNIQUE") && i < 100 {
					continue
				}
				return "", nil, err
			}
			u.ID, _ = r.LastInsertId()
			u.Name, u.Role, u.CreatedAt = name, role, now
			isNew = true
			break
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO user_identities (provider, subject, user_id, created_at) VALUES (?, ?, ?, ?)`,
			id.Provider, id.Subject, u.ID, now.Format(timeFormat)); err != nil {
			return "", nil, err
		}
	default:
		return "", nil, err
	}
	if err := tx.Commit(); err != nil {
		return "", nil, err
	}
	token, err := s.newSession(ctx, u.ID)
	if err != nil {
		return "", nil, err
	}
	if isNew {
		s.Emit(ctx, Event{Kind: "signup", Title: u.Name, User: u.Name, Link: "/special/users", Summary: id.Provider + " でログイン（" + map[Role]string{RoleAdmin: "管理者", RoleEditor: "編集者"}[u.Role] + "）"})
	}
	return token, &u, nil
}

// cleanUserName は外部の表示名を利用者名に使える形にする
func cleanUserName(name string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(name) {
		if unicode.IsControl(r) || unicode.IsSpace(r) || strings.ContainsRune("/#?", r) {
			r = '_'
		}
		b.WriteRune(r)
	}
	out := []rune(b.String())
	if len(out) > 28 {
		out = out[:28]
	}
	return string(out)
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
