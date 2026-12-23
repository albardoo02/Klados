// Package db は SQLite のデータベースを開き、スキーマを最新にする。
package db

import (
	"database/sql"
	"fmt"
	"net/url"

	_ "modernc.org/sqlite" // CGO 不要の SQLite ドライバ
)

// migrations は順に適用するスキーマの変更。適用済みの数は PRAGMA user_version に記録する。
// 既存の要素は書き換えず、変更は必ず末尾に追加する。
var migrations = []string{
	`
CREATE TABLE users (
	id            INTEGER PRIMARY KEY,
	name          TEXT NOT NULL UNIQUE COLLATE NOCASE,
	password_hash TEXT NOT NULL,
	role          TEXT NOT NULL CHECK (role IN ('admin', 'editor')),
	created_at    TEXT NOT NULL
);

CREATE TABLE sessions (
	token_hash BLOB PRIMARY KEY,
	user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	expires_at TEXT NOT NULL
);

CREATE TABLE pages (
	id          INTEGER PRIMARY KEY,
	slug        TEXT NOT NULL UNIQUE,
	title       TEXT NOT NULL,
	source      TEXT NOT NULL,
	html        TEXT NOT NULL,
	draft       INTEGER NOT NULL DEFAULT 0,
	position    INTEGER NOT NULL DEFAULT 0,
	redirect_to TEXT,
	revision_id INTEGER,
	created_at  TEXT NOT NULL,
	updated_at  TEXT NOT NULL
);

CREATE TABLE revisions (
	id         INTEGER PRIMARY KEY,
	page_id    INTEGER NOT NULL REFERENCES pages(id) ON DELETE CASCADE,
	slug       TEXT NOT NULL,
	title      TEXT NOT NULL,
	source     TEXT NOT NULL,
	user_id    INTEGER REFERENCES users(id) ON DELETE SET NULL,
	user_name  TEXT NOT NULL,
	summary    TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL
);
CREATE INDEX revisions_page ON revisions(page_id, id);

CREATE TABLE links (
	from_id INTEGER NOT NULL REFERENCES pages(id) ON DELETE CASCADE,
	to_slug TEXT NOT NULL,
	PRIMARY KEY (from_id, to_slug)
);
CREATE INDEX links_to ON links(to_slug);

CREATE TABLE page_categories (
	page_id INTEGER NOT NULL REFERENCES pages(id) ON DELETE CASCADE,
	name    TEXT NOT NULL,
	PRIMARY KEY (page_id, name)
);
CREATE INDEX page_categories_name ON page_categories(name);

CREATE TABLE media (
	name       TEXT PRIMARY KEY,
	mime       TEXT NOT NULL,
	size       INTEGER NOT NULL,
	user_id    INTEGER REFERENCES users(id) ON DELETE SET NULL,
	created_at TEXT NOT NULL
);

CREATE VIRTUAL TABLE pages_fts USING fts5(title, body, tokenize = 'trigram');
`,
	// 外部ログイン（拡張の AuthProvider）の利用者。password_hash が空の利用者はパスワードでログインできない
	`
CREATE TABLE user_identities (
	provider   TEXT NOT NULL,
	subject    TEXT NOT NULL,
	user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	created_at TEXT NOT NULL,
	PRIMARY KEY (provider, subject)
);
CREATE INDEX user_identities_user ON user_identities(user_id);
`,
	// ゴミ箱。seq は削除前の版の番号で、順番を保つためだけに使う
	`
CREATE TABLE trash (
	id         INTEGER PRIMARY KEY,
	slug       TEXT NOT NULL,
	title      TEXT NOT NULL,
	user_name  TEXT NOT NULL,
	created_at TEXT NOT NULL,
	deleted_at TEXT NOT NULL
);

CREATE TABLE trash_revisions (
	trash_id   INTEGER NOT NULL REFERENCES trash(id) ON DELETE CASCADE,
	seq        INTEGER NOT NULL,
	slug       TEXT NOT NULL,
	title      TEXT NOT NULL,
	source     TEXT NOT NULL,
	user_id    INTEGER REFERENCES users(id) ON DELETE SET NULL,
	user_name  TEXT NOT NULL,
	summary    TEXT NOT NULL,
	created_at TEXT NOT NULL,
	PRIMARY KEY (trash_id, seq)
);
`,
	// 記事と公開予約。publish_at は UNIX 秒で、0 は指定なし
	`
ALTER TABLE pages ADD COLUMN type TEXT NOT NULL DEFAULT '';
ALTER TABLE pages ADD COLUMN description TEXT NOT NULL DEFAULT '';
ALTER TABLE pages ADD COLUMN publish_at INTEGER NOT NULL DEFAULT 0;
CREATE INDEX pages_posts ON pages(type, publish_at);
`,
	// 管理画面で変えられるサイトの設定
	`
CREATE TABLE settings (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL
);
`,
	// 外部ログインの設定、権限を決める条件、通知の送り先
	`
CREATE TABLE auth_providers (
	name          TEXT PRIMARY KEY,
	client_id     TEXT NOT NULL,
	client_secret TEXT NOT NULL,
	enabled       INTEGER NOT NULL
);

CREATE TABLE auth_rules (
	id       INTEGER PRIMARY KEY,
	provider TEXT NOT NULL,
	kind     TEXT NOT NULL,
	value    TEXT NOT NULL,
	role     TEXT NOT NULL CHECK (role IN ('admin', 'editor')),
	note     TEXT NOT NULL,
	UNIQUE (provider, kind, value)
);

CREATE TABLE webhooks (
	id         INTEGER PRIMARY KEY,
	name       TEXT NOT NULL,
	url        TEXT NOT NULL,
	format     TEXT NOT NULL,
	on_publish INTEGER NOT NULL,
	on_update  INTEGER NOT NULL,
	on_delete  INTEGER NOT NULL,
	enabled    INTEGER NOT NULL,
	last_at    TEXT NOT NULL DEFAULT '',
	last_error TEXT NOT NULL DEFAULT ''
);

-- 1 なら、権限は管理者が決めたもので、ログインしても条件で変えない
ALTER TABLE users ADD COLUMN role_manual INTEGER NOT NULL DEFAULT 0;
-- 1 なら、公開予約の時刻が来たときに知らせる
ALTER TABLE pages ADD COLUMN announce INTEGER NOT NULL DEFAULT 0;
UPDATE pages SET announce = 1 WHERE draft = 0 AND publish_at > unixepoch();
`,
	// GitHub への記録の設定と、送ったファイル
	`
CREATE TABLE github_sync (
	id          INTEGER PRIMARY KEY CHECK (id = 1),
	repo        TEXT NOT NULL,
	branch      TEXT NOT NULL,
	dir         TEXT NOT NULL,
	token       TEXT NOT NULL,
	media       INTEGER NOT NULL,
	enabled     INTEGER NOT NULL,
	last_at     TEXT NOT NULL DEFAULT '',
	last_error  TEXT NOT NULL DEFAULT '',
	last_commit TEXT NOT NULL DEFAULT ''
);

CREATE TABLE github_files (
	path TEXT PRIMARY KEY,
	hash TEXT NOT NULL
);
`,
	// 同じ Klados で動かすほかのサイト（本体のサイトのデータベースだけで使う）
	`
CREATE TABLE sites (
	id         TEXT PRIMARY KEY,
	hosts      TEXT NOT NULL,
	enabled    INTEGER NOT NULL,
	created_at TEXT NOT NULL
);
`,
	// 通知の条件と文面、フォームと届いた内容
	`
ALTER TABLE webhooks ADD COLUMN events TEXT NOT NULL DEFAULT '';
ALTER TABLE webhooks ADD COLUMN pages TEXT NOT NULL DEFAULT '';
ALTER TABLE webhooks ADD COLUMN categories TEXT NOT NULL DEFAULT '';
ALTER TABLE webhooks ADD COLUMN forms TEXT NOT NULL DEFAULT '';
ALTER TABLE webhooks ADD COLUMN message TEXT NOT NULL DEFAULT '';
ALTER TABLE webhooks ADD COLUMN sender TEXT NOT NULL DEFAULT '';
UPDATE webhooks SET events = CASE WHEN on_publish THEN 'publish,' ELSE '' END || CASE WHEN on_update THEN 'update,' ELSE '' END || CASE WHEN on_delete THEN 'delete' ELSE '' END;

CREATE TABLE forms (
	page_id INTEGER NOT NULL REFERENCES pages(id) ON DELETE CASCADE,
	name    TEXT NOT NULL,
	hash    TEXT NOT NULL,
	def     TEXT NOT NULL,
	PRIMARY KEY (page_id, name)
);
CREATE INDEX forms_name ON forms(name);

CREATE TABLE submissions (
	id         INTEGER PRIMARY KEY,
	form       TEXT NOT NULL,
	title      TEXT NOT NULL,
	page       TEXT NOT NULL,
	data       TEXT NOT NULL,
	done       INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL
);
CREATE INDEX submissions_form ON submissions(form, id);
`,
}

// Open はデータベースを開き、未適用のスキーマ変更を適用する
func Open(path string) (*sql.DB, error) {
	q := url.Values{}
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "foreign_keys(1)")
	q.Add("_pragma", "synchronous(NORMAL)")
	q.Set("_txlock", "immediate")
	db, err := sql.Open("sqlite", "file:"+path+"?"+q.Encode())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	if err := migrate(db, path); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func migrate(db *sql.DB, path string) error {
	var version int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version > len(migrations) {
		return fmt.Errorf("データベースのバージョン %d はこの Klados より新しいです", version)
	}
	if version > 0 && version < len(migrations) {
		// 変更すると古い Klados では開けなくなるので、戻せるように控えを残す
		if err := keepCopy(path, version); err != nil {
			return fmt.Errorf("更新する前の控えを作れません: %w", err)
		}
	}
	for i := version; i < len(migrations); i++ {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(migrations[i]); err != nil {
			tx.Rollback()
			return fmt.Errorf("スキーマ %d を適用できません: %w", i+1, err)
		}
		if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", i+1)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}
