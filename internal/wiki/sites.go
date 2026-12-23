package wiki

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strings"
	"time"
)

// Site は同じ Klados で動かす、もう 1 つのサイトの登録。ページや利用者は、そのサイトのデータベースにある
type Site struct {
	ID        string
	Hosts     []string // このサイトを表示するホスト名
	Enabled   bool
	CreatedAt time.Time
}

var (
	siteIDRe = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,38}[a-z0-9])?$`)
	hostRe   = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)*$`)
)

// ParseHosts は「a.example.com, b.example.com」のような指定を読む
func ParseHosts(s string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, h := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\r' || r == '\t' }) {
		h = strings.ToLower(strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(h, "https://"), "http://"), "/"))
		if len(h) > 253 || !hostRe.MatchString(h) {
			return nil, SettingsError("「" + h + "」はホスト名として正しくありません（例: blog.example.com。ポート番号は付けません）")
		}
		if !seen[h] {
			seen[h] = true
			out = append(out, h)
		}
	}
	if len(out) == 0 {
		return nil, SettingsError("ホスト名を 1 つ以上書いてください")
	}
	return out, nil
}

// Sites は登録されたサイトを返す
func (s *Service) Sites(ctx context.Context) ([]Site, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, hosts, enabled, created_at FROM sites ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Site
	for rows.Next() {
		var x Site
		var hosts, created string
		if err := rows.Scan(&x.ID, &hosts, &x.Enabled, &created); err != nil {
			return nil, err
		}
		x.Hosts, x.CreatedAt = strings.Fields(hosts), parseTime(created)
		out = append(out, x)
	}
	return out, rows.Err()
}

// SaveSite はサイトを登録するか、書き換える。ほかのサイトと同じホスト名は使えない
func (s *Service) SaveSite(ctx context.Context, x Site, create bool) error {
	if !siteIDRe.MatchString(x.ID) {
		return SettingsError("識別名には、英小文字・数字・- だけを使ってください（40 文字まで）")
	}
	sites, err := s.Sites(ctx)
	if err != nil {
		return err
	}
	for _, o := range sites {
		if o.ID == x.ID {
			if create {
				return SettingsError("識別名「" + x.ID + "」はすでに使われています")
			}
			continue
		}
		for _, a := range o.Hosts {
			for _, b := range x.Hosts {
				if a == b {
					return SettingsError("「" + a + "」は、サイト「" + o.ID + "」で使っています")
				}
			}
		}
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO sites (id, hosts, enabled, created_at) VALUES (?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET hosts = excluded.hosts, enabled = excluded.enabled`,
		x.ID, strings.Join(x.Hosts, " "), x.Enabled, s.now().Format(timeFormat))
	return err
}

// DeleteSite はサイトの登録を消す（データは消さない）
func (s *Service) DeleteSite(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sites WHERE id = ?`, id)
	return err
}

// CopyAdmin は from の利用者を、同じパスワードの管理者として作る。パスワードが無い人なら ErrNoPassword
func (s *Service) CopyAdmin(ctx context.Context, from *Service, userID int64) error {
	var name, hash string
	err := from.db.QueryRowContext(ctx, `SELECT name, password_hash FROM users WHERE id = ?`, userID).Scan(&name, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNoUser
	}
	if err != nil {
		return err
	}
	if hash == "" {
		return ErrNoPassword
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO users (name, password_hash, role, created_at) VALUES (?, ?, 'admin', ?)`, name, hash, s.now().Format(timeFormat))
	return err
}

// ErrNoPassword は、パスワードを持たない（外部ログインだけの）利用者
var ErrNoPassword = SettingsError("あなたのアカウントにはパスワードが無いので、新しいサイトの管理者のパスワードを決めてください")
