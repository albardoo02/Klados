package db

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
)

// Snapshot は動いているデータベースの、ある時点の完全な写しを dest に作る。dest は無いファイルであること。
// スキーマの変更は適用しない。
func Snapshot(ctx context.Context, path, dest string) error {
	q := url.Values{}
	q.Set("mode", "rw") // 無いデータベースを新しく作らない
	q.Add("_pragma", "busy_timeout(30000)")
	src, err := sql.Open("sqlite", "file:"+path+"?"+q.Encode())
	if err != nil {
		return err
	}
	defer src.Close()
	if _, err := src.ExecContext(ctx, "VACUUM INTO ?", dest); err != nil {
		return err
	}
	out, err := sql.Open("sqlite", "file:"+dest+"?mode=ro")
	if err != nil {
		return err
	}
	defer out.Close()
	var result string
	if err := out.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return fmt.Errorf("作った写しが壊れています: %s", result)
	}
	return nil
}
