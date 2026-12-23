package wiki

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"
)

// ---- 外部ログインの設定 ----

// ProviderConfig は組み込みの外部ログイン（Discord・GitHub）の設定
type ProviderConfig struct {
	Name     string
	ClientID string
	Secret   string // 画面には出さないこと
	Enabled  bool
}

// Ready はログイン画面に出してよいかを返す
func (c ProviderConfig) Ready() bool { return c.Enabled && c.ClientID != "" && c.Secret != "" }

// Provider は外部ログインの設定を返す。無ければ空の設定を返す
func (s *Service) Provider(ctx context.Context, name string) (ProviderConfig, error) {
	c := ProviderConfig{Name: name}
	err := s.db.QueryRowContext(ctx, `SELECT client_id, client_secret, enabled FROM auth_providers WHERE name = ?`, name).
		Scan(&c.ClientID, &c.Secret, &c.Enabled)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return c, err
}

// SaveProvider は外部ログインの設定を保存する。Secret が空なら、保存してあるものを残す
func (s *Service) SaveProvider(ctx context.Context, c ProviderConfig) error {
	c.ClientID, c.Secret = strings.TrimSpace(c.ClientID), strings.TrimSpace(c.Secret)
	if len(c.ClientID) > 200 || len(c.Secret) > 500 {
		return SettingsError("クライアント ID かシークレットが長すぎます")
	}
	old, err := s.Provider(ctx, c.Name)
	if err != nil {
		return err
	}
	if c.Secret == "" {
		c.Secret = old.Secret
	}
	if c.Enabled && (c.ClientID == "" || c.Secret == "") {
		return SettingsError("有効にするには、クライアント ID とシークレットの両方が必要です")
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO auth_providers (name, client_id, client_secret, enabled) VALUES (?, ?, ?, ?)
		ON CONFLICT (name) DO UPDATE SET client_id = excluded.client_id, client_secret = excluded.client_secret, enabled = excluded.enabled`,
		c.Name, c.ClientID, c.Secret, c.Enabled)
	return err
}

// ---- 権限を決める条件 ----

// AccessRule は「この条件に合う人に、この権限を与える」という決まり
type AccessRule struct {
	ID       int64
	Provider string
	Kind     string
	Value    string
	Role     Role
	Note     string // 何の条件かの覚え書き
}

// RuleKind は条件の種類
type RuleKind struct {
	Provider, Kind string
	Label          string
	Hint           string // 値の書き方
	pattern        *regexp.Regexp
}

var (
	snowflake = `[0-9]{5,25}`
	ghName    = `[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})`
)

// RuleKinds は使える条件
var RuleKinds = []RuleKind{
	{"discord", "guild", "Discord: サーバーのメンバー", "サーバー ID", regexp.MustCompile(`^` + snowflake + `$`)},
	{"discord", "guild_role", "Discord: サーバーのロールを持つ人", "サーバー ID/ロール ID", regexp.MustCompile(`^` + snowflake + `/` + snowflake + `$`)},
	{"discord", "user", "Discord: 特定の人", "ユーザー ID（数字）", regexp.MustCompile(`^` + snowflake + `$`)},
	{"discord", "anyone", "Discord: ログインした人すべて", "（空欄）", regexp.MustCompile(`^$`)},
	{"github", "org", "GitHub: 組織のメンバー", "組織の名前", regexp.MustCompile(`^` + ghName + `$`)},
	{"github", "team", "GitHub: チームのメンバー", "組織の名前/チームの名前", regexp.MustCompile(`^` + ghName + `/[A-Za-z0-9_.-]{1,100}$`)},
	{"github", "user", "GitHub: 特定の人", "ユーザー ID（数字）", regexp.MustCompile(`^[0-9]{1,20}$`)},
	{"github", "anyone", "GitHub: ログインした人すべて", "（空欄）", regexp.MustCompile(`^$`)},
}

// Describe は条件の種類の説明を返す
func (r AccessRule) Describe() string {
	for _, k := range RuleKinds {
		if k.Provider == r.Provider && k.Kind == r.Kind {
			return k.Label
		}
	}
	return r.Provider + ": " + r.Kind
}

// AccessRules は条件を返す。provider が空ならすべて
func (s *Service) AccessRules(ctx context.Context, provider string) ([]AccessRule, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, provider, kind, value, role, note FROM auth_rules WHERE ? = '' OR provider = ? ORDER BY provider, id`, provider, provider)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AccessRule
	for rows.Next() {
		var r AccessRule
		if err := rows.Scan(&r.ID, &r.Provider, &r.Kind, &r.Value, &r.Role, &r.Note); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// AddAccessRule は条件を加える
func (s *Service) AddAccessRule(ctx context.Context, r AccessRule) error {
	r.Value, r.Note = strings.ReplaceAll(strings.TrimSpace(r.Value), " ", ""), strings.TrimSpace(r.Note)
	if r.Role != RoleAdmin && r.Role != RoleEditor {
		return SettingsError(ErrBadRole.Error())
	}
	if utf8.RuneCountInString(r.Note) > 100 {
		return SettingsError("覚え書きは 100 文字までです")
	}
	var kind *RuleKind
	for i, k := range RuleKinds {
		if k.Provider == r.Provider && k.Kind == r.Kind {
			kind = &RuleKinds[i]
		}
	}
	if kind == nil {
		return SettingsError("知らない条件です")
	}
	if r.Kind == "anyone" {
		r.Value = ""
		if r.Role == RoleAdmin {
			return SettingsError("ログインした人すべてを管理者にはできません")
		}
	}
	if !kind.pattern.MatchString(r.Value) {
		return SettingsError("値は「" + kind.Hint + "」の形で書いてください")
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO auth_rules (provider, kind, value, role, note) VALUES (?, ?, ?, ?, ?)`, r.Provider, r.Kind, r.Value, string(r.Role), r.Note)
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return SettingsError("同じ条件がすでにあります。権限を変えるときは、先に消してください")
	}
	return err
}

// DeleteAccessRule は条件を消す。すでにログインしている人は、次のログインで判定し直される
func (s *Service) DeleteAccessRule(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM auth_rules WHERE id = ?`, id)
	return err
}

// ---- アカウントとの連携 ----

// ErrLinked はその外部アカウントが、すでにほかの利用者のものであるとき
var ErrLinked = errors.New("その外部アカウントは、すでにほかの利用者に連携されています")

// LinkIdentity は外部アカウントをログイン中の利用者に結び付ける。
// 権限は条件で変わらないようにする（手元のアカウントの権限を、外部の条件で失わないため）。
func (s *Service) LinkIdentity(ctx context.Context, userID int64, id Identity) error {
	if id.Provider == "" || strings.TrimSpace(id.Subject) == "" {
		return errors.New("外部ログインの結果が正しくありません")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var owner int64
	err = tx.QueryRowContext(ctx, `SELECT user_id FROM user_identities WHERE provider = ? AND subject = ?`, id.Provider, id.Subject).Scan(&owner)
	switch {
	case err == nil && owner == userID:
		return nil
	case err == nil:
		return ErrLinked
	case !errors.Is(err, sql.ErrNoRows):
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO user_identities (provider, subject, user_id, created_at) VALUES (?, ?, ?, ?)`,
		id.Provider, id.Subject, userID, s.now().Format(timeFormat)); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE users SET role_manual = 1 WHERE id = ?`, userID); err != nil {
		return err
	}
	return tx.Commit()
}

// UnlinkIdentity は連携を外す。ログインする方法が無くなるときは断る
func (s *Service) UnlinkIdentity(ctx context.Context, userID int64, provider string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM user_identities WHERE user_id = ? AND provider = ?`, userID, provider); err != nil {
		return err
	}
	var ways int
	if err := tx.QueryRowContext(ctx, `SELECT (password_hash <> '') + (SELECT count(*) FROM user_identities WHERE user_id = users.id) FROM users WHERE id = ?`, userID).Scan(&ways); err != nil {
		return err
	}
	if ways == 0 {
		return SettingsError("これを外すとログインできなくなります。先に管理者にパスワードを設定してもらってください")
	}
	return tx.Commit()
}

// LinkedProviders は利用者に連携している外部ログインの名前を返す
func (s *Service) LinkedProviders(ctx context.Context, userID int64) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT provider FROM user_identities WHERE user_id = ?`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out[p] = true
	}
	return out, rows.Err()
}
