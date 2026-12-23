package wiki

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// GitHubConfig は GitHub への記録の設定
type GitHubConfig struct {
	Repo    string // owner/name
	Branch  string
	Dir     string // リポジトリの中の置き場所。空なら最上位
	Token   string // 画面には出さないこと
	Media   bool   // 画像も送る
	Enabled bool
	// 最後に同期したときの結果。まだなら LastAt はゼロ
	LastAt     time.Time
	LastError  string
	LastCommit string
}

// Ready は同期できる設定かを返す
func (c GitHubConfig) Ready() bool { return c.Enabled && c.Repo != "" && c.Token != "" }

// URL はリポジトリの中の場所を GitHub で開く URL を返す（kind は commits や tree）
func (c GitHubConfig) URL(kind, path string) string {
	u := "https://github.com/" + c.Repo + "/" + kind + "/" + escapeSegments(c.Branch)
	if path != "" {
		u += "/" + escapeSegments(path)
	}
	return u
}

func escapeSegments(p string) string {
	segs := strings.Split(p, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return strings.Join(segs, "/")
}

// PagePath はページを置くファイルの場所を返す
func (c GitHubConfig) PagePath(slug string) string {
	return c.join("content/" + FileName(slug) + ".md")
}

// MediaPath は画像を置くファイルの場所を返す
func (c GitHubConfig) MediaPath(name string) string { return c.join("media/" + name) }

func (c GitHubConfig) join(p string) string {
	if c.Dir == "" {
		return p
	}
	return c.Dir + "/" + p
}

var fileEscaper = strings.NewReplacer("%", "%25", ":", "%3A", "*", "%2A", `"`, "%22")

// FileName はページ名を、どの OS でも使えるファイル名にする（階層はそのまま）。PageFromFile で元に戻る
func FileName(slug string) string {
	segs := strings.Split(slug, "/")
	for i, s := range segs {
		s = fileEscaper.Replace(s)
		if strings.HasPrefix(s, ".") {
			s = "%2E" + s[1:]
		}
		segs[i] = s
	}
	return strings.Join(segs, "/")
}

// PageFromFile は FileName の逆。符号化されていない名前はそのまま返す
func PageFromFile(name string) string {
	if s, err := url.PathUnescape(name); err == nil {
		return s
	}
	return name
}

var (
	ghRepoRe   = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})/[A-Za-z0-9._-]{1,100}$`)
	ghBranchRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,99}$`)
	ghDirRe    = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]*(?:/[A-Za-z0-9_-][A-Za-z0-9._-]*)*$`)
)

// GitHub は GitHub への記録の設定を返す
func (s *Service) GitHub(ctx context.Context) (GitHubConfig, error) {
	c := GitHubConfig{Branch: "main", Media: true}
	var last string
	err := s.db.QueryRowContext(ctx, `SELECT repo, branch, dir, token, media, enabled, last_at, last_error, last_commit FROM github_sync WHERE id = 1`).
		Scan(&c.Repo, &c.Branch, &c.Dir, &c.Token, &c.Media, &c.Enabled, &last, &c.LastError, &c.LastCommit)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	c.LastAt = parseTime(last)
	return c, err
}

// SaveGitHub は設定を保存する。Token が空なら、保存してあるものを残す。
// 送り先が変わったときは、送ったファイルの記録を消して、初めから送り直す
func (s *Service) SaveGitHub(ctx context.Context, c GitHubConfig) error {
	c.Repo = strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(c.Repo), "https://github.com/"), "/")
	c.Repo = strings.TrimSuffix(c.Repo, ".git")
	c.Branch, c.Dir, c.Token = strings.TrimSpace(c.Branch), strings.Trim(strings.TrimSpace(c.Dir), "/"), strings.TrimSpace(c.Token)
	if c.Branch == "" {
		c.Branch = "main"
	}
	old, err := s.GitHub(ctx)
	if err != nil {
		return err
	}
	moved := old.Repo != c.Repo || old.Branch != c.Branch || old.Dir != c.Dir
	if c.Token == "" {
		c.Token = old.Token
	}
	switch {
	case c.Repo != "" && !ghRepoRe.MatchString(c.Repo):
		return SettingsError("リポジトリは「持ち主/名前」の形で書いてください")
	case !ghBranchRe.MatchString(c.Branch) || strings.Contains(c.Branch, "..") || strings.Contains(c.Branch, "//"):
		return SettingsError("ブランチの名前が正しくありません")
	case c.Dir != "" && !ghDirRe.MatchString(c.Dir):
		return SettingsError("置き場所には英数字と - _ . / だけを使ってください")
	case c.Enabled && (c.Repo == "" || c.Token == ""):
		return SettingsError("有効にするには、リポジトリとトークンの両方が必要です")
	case len(c.Token) > 500:
		return SettingsError("トークンが長すぎます")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO github_sync (id, repo, branch, dir, token, media, enabled) VALUES (1, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET repo = excluded.repo, branch = excluded.branch, dir = excluded.dir, token = excluded.token,
			media = excluded.media, enabled = excluded.enabled, last_error = ''`,
		c.Repo, c.Branch, c.Dir, c.Token, c.Media, c.Enabled); err != nil {
		return err
	}
	if moved {
		if _, err := tx.ExecContext(ctx, `DELETE FROM github_files`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE github_sync SET last_commit = '', last_at = ''`); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// GitHubFiles は送ったファイルの場所と、中身のハッシュを返す
func (s *Service) GitHubFiles(ctx context.Context) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT path, hash FROM github_files`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var p, h string
		if err := rows.Scan(&p, &h); err != nil {
			return nil, err
		}
		out[p] = h
	}
	return out, rows.Err()
}

// GitHubSent は送った結果を記録する。files の値が空のものは、消したファイル。
// 送っている間に送り先が変わっていたら（to と違ったら）記録しない
func (s *Service) GitHubSent(ctx context.Context, to GitHubConfig, commit string, files map[string]string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	r, err := tx.ExecContext(ctx, `UPDATE github_sync SET last_at = ?, last_error = '', last_commit = CASE WHEN ? = '' THEN last_commit ELSE ? END
		WHERE id = 1 AND repo = ? AND branch = ? AND dir = ?`, s.now().Format(timeFormat), commit, commit, to.Repo, to.Branch, to.Dir)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return nil
	}
	for p, h := range files {
		if h == "" {
			_, err = tx.ExecContext(ctx, `DELETE FROM github_files WHERE path = ?`, p)
		} else {
			_, err = tx.ExecContext(ctx, `INSERT INTO github_files (path, hash) VALUES (?, ?) ON CONFLICT (path) DO UPDATE SET hash = excluded.hash`, p, h)
		}
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

// GitHubFailed は失敗した理由を記録する
func (s *Service) GitHubFailed(ctx context.Context, problem string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE github_sync SET last_at = ?, last_error = ? WHERE id = 1`, s.now().Format(timeFormat), problem)
	return err
}

// PublicSources は公開中のページの名前と本文を返す
func (s *Service) PublicSources(ctx context.Context) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT p.slug, p.source FROM pages p WHERE `+visible)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var slug, src string
		if err := rows.Scan(&slug, &src); err != nil {
			return nil, err
		}
		out[slug] = src
	}
	return out, rows.Err()
}

// ReadMedia はメディアの中身を返す
func (s *Service) ReadMedia(name string) ([]byte, error) {
	return os.ReadFile(filepath.Join(s.media, filepath.Base(name)))
}
