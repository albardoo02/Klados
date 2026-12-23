package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/albardoo02/klados/internal/db"
)

func backup(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("backup", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := fs.String("data", "data", "データを置くディレクトリ")
	keep := fs.Int("keep", 14, "残すデータベースの写しの数")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 || *keep < 1 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	now := time.Now()
	name, files, err := runBackup(ctx, *dataDir, fs.Arg(0), *keep, now)
	if err != nil {
		fmt.Fprintln(stderr, "エラー:", err)
		return 1
	}
	// ほかのサイトも、同じ形で <dir>/sites/<識別名> に写す
	others, err := filepath.Glob(filepath.Join(*dataDir, sitesDir, "[a-z0-9]*", "klados.db"))
	if err != nil {
		fmt.Fprintln(stderr, "エラー:", err)
		return 1
	}
	code := 0
	for _, p := range others {
		dir := filepath.Dir(p)
		id := filepath.Base(dir)
		_, n, err := runBackup(ctx, dir, filepath.Join(fs.Arg(0), sitesDir, id), *keep, now)
		if err != nil { // 1 つが失敗しても、ほかのサイトは写す
			fmt.Fprintf(stderr, "エラー: サイト %s: %v\n", id, err)
			code = 1
			continue
		}
		fmt.Fprintf(stdout, "サイト %s を写しました（メディア %d 件）\n", id, n)
	}
	fmt.Fprintf(stdout, "%s を作り、メディア %d 件を写しました\n", name, files)
	return code
}

// runBackup は dest に klados-<日時>.db と media/ を作る。メディアは増えた分だけを写す。
// ネットワーク越しの dest にも置けるよう、写しは手元で作ってから運び、最後に名前を付ける。
func runBackup(ctx context.Context, dataDir, dest string, keep int, now time.Time) (string, int, error) {
	if err := os.MkdirAll(dest, 0o750); err != nil {
		return "", 0, err
	}
	// 先にデータベース、後からメディアを写す。逆だと、間に追加された画像が写しに無いことがある
	tmp, err := os.MkdirTemp("", "klados-backup-")
	if err != nil {
		return "", 0, err
	}
	defer os.RemoveAll(tmp)
	snap := filepath.Join(tmp, "klados.db")
	if err := db.Snapshot(ctx, filepath.Join(dataDir, "klados.db"), snap); err != nil {
		return "", 0, err
	}
	name := "klados-" + now.UTC().Format("20060102-150405") + ".db"
	if err := copyFile(snap, filepath.Join(dest, name)); err != nil {
		return "", 0, err
	}

	media := filepath.Join(dataDir, "media")
	entries, err := os.ReadDir(media)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", 0, err
	}
	if err := os.MkdirAll(filepath.Join(dest, "media"), 0o750); err != nil {
		return "", 0, err
	}
	copied := 0
	for _, e := range entries {
		if !e.Type().IsRegular() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if ctx.Err() != nil {
			return "", copied, ctx.Err()
		}
		info, err := e.Info()
		if err != nil {
			return "", copied, err
		}
		// メディアは後から中身が変わらないので、同じ名前と大きさなら写し済み
		to := filepath.Join(dest, "media", e.Name())
		if old, err := os.Stat(to); err == nil && old.Size() == info.Size() {
			continue
		}
		if err := copyFile(filepath.Join(media, e.Name()), to); err != nil {
			return "", copied, err
		}
		copied++
	}

	old, err := filepath.Glob(filepath.Join(dest, "klados-[0-9]*-[0-9]*.db"))
	if err != nil {
		return "", copied, err
	}
	sort.Strings(old)
	for len(old) > keep {
		if err := os.Remove(old[0]); err != nil {
			return "", copied, err
		}
		old = old[1:]
	}
	return name, copied, nil
}

// copyFile は書き終えてから名前を付けるので、途中で止まっても壊れた写しは残らない
func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.CreateTemp(filepath.Dir(to), ".copy-*")
	if err != nil {
		return err
	}
	defer os.Remove(out.Name())
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Rename(out.Name(), to)
}
