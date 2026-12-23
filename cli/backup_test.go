package cli

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/albardoo02/klados/internal/wiki"
)

func TestBackup(t *testing.T) {
	dir, dest := t.TempDir(), filepath.Join(t.TempDir(), "backup")
	ctx := context.Background()
	svc, closeDB, err := openService(dir) // 動いたままで写す
	if err != nil {
		t.Fatal(err)
	}
	defer closeDB()
	save := func(src string) {
		t.Helper()
		if _, err := svc.Save(ctx, wiki.SaveInput{Slug: "a", Source: src, UserName: "t"}); err != nil {
			t.Fatal(err)
		}
	}
	os.MkdirAll(filepath.Join(dir, "media"), 0o755)
	os.WriteFile(filepath.Join(dir, "media", "x.png"), []byte("png"), 0o644)
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i, want := range []int{1, 0, 0} {
		save([]string{"一\n", "二\n", "三\n"}[i])
		if _, n, err := runBackup(ctx, dir, dest, 2, t0.Add(time.Duration(i)*time.Hour)); err != nil || n != want {
			t.Fatalf("backup %d: copied %d, %v", i, n, err)
		}
	}
	files, _ := filepath.Glob(filepath.Join(dest, "*.db"))
	if len(files) != 2 || filepath.Base(files[1]) != "klados-20260101-020000.db" {
		t.Fatalf("files = %v", files)
	}

	// 写しから戻す
	restored := t.TempDir()
	b, _ := os.ReadFile(files[0])
	os.WriteFile(filepath.Join(restored, "klados.db"), b, 0o600)
	svc2, close2, err := openService(restored)
	if err != nil {
		t.Fatal(err)
	}
	defer close2()
	if p, err := svc2.Page(ctx, "a"); err != nil || p.Source != "二\n" {
		t.Errorf("restored = %+v %v", p, err)
	}

	empty := t.TempDir()
	if _, _, err := runBackup(ctx, empty, dest, 2, t0); err == nil {
		t.Error("backing up a missing database must fail")
	}
	if _, err := os.Stat(filepath.Join(empty, "klados.db")); err == nil {
		t.Error("backup created a database")
	}
}
