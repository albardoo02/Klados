package db

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func TestUpgradeKeepsACopy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "klados.db")
	all := migrations
	defer func() { migrations = all }()
	migrations = all[:2]
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO users (name, password_hash, role, created_at) VALUES ('a', '', 'admin', '')`); err != nil {
		t.Fatal(err)
	}
	d.Close()
	if files, _ := filepath.Glob(path + ".before-*"); len(files) != 0 {
		t.Errorf("a new database needs no copy: %v", files)
	}

	migrations = all
	for range 2 { // 2 回目は変更が無いので、控えも増えない
		if d, err = Open(path); err != nil {
			t.Fatal(err)
		}
		d.Close()
	}
	files, _ := filepath.Glob(path + ".before-*")
	if len(files) != 1 || files[0] != path+".before-2" {
		t.Fatalf("copies = %v", files)
	}
	old, err := sql.Open("sqlite", "file:"+files[0]+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	var version, users int
	if err := old.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 2 {
		t.Errorf("version = %d %v", version, err)
	}
	if err := old.QueryRow("SELECT count(*) FROM users").Scan(&users); err != nil || users != 1 {
		t.Errorf("users = %d %v", users, err)
	}
	if _, err := os.Stat(files[0] + ".tmp"); err == nil {
		t.Error("temporary file left")
	}
}
