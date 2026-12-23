// Package cli は Klados のコマンド。拡張を組み込んだ独自のバイナリからも呼べる
package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata" // タイムゾーンの情報が無い環境でも TZ を使えるようにする

	"github.com/albardoo02/klados/ext"
	"github.com/albardoo02/klados/internal/db"
	"github.com/albardoo02/klados/internal/ghsync"
	"github.com/albardoo02/klados/internal/legacy"
	"github.com/albardoo02/klados/internal/server"
	"github.com/albardoo02/klados/internal/wiki"
	"golang.org/x/term"
)

var version = "dev"

const usage = `使い方:
  klados serve [-data ./data] [-addr :8080] [-title 名前] [-secure-cookie] [-base-url URL] [-private] [-trusted-proxies IPの範囲]
      Wiki を起動する
  klados user add [-data ./data] [-role editor|admin] <名前>
  klados user passwd [-data ./data] <名前>
  klados user role [-data ./data] -role editor|admin <名前>
  klados user remove [-data ./data] <名前>
  klados user list [-data ./data]
      利用者を管理する（パスワードは標準入力から読む）
  klados import legacy [-github <github形式.zip>] [-media <media.zip>] [-out <dir>] [-dry-run] [-json] <site-export.zip>
      旧 Klados のエクスポートを新しい記法に変換して書き出す
  klados load [-data ./data] <dir>
      import legacy の出力か、GitHub に記録したリポジトリを Wiki に取り込む
  klados media external [-data ./data]
      外部のサイトから直接表示している画像を、サイトごとに数える
  klados media fetch [-data ./data] <サイト>...
      そのサイトの画像をメディアに保存し、ページの画像を差し替える
  klados settings [-data ./data] [項目=値]...
      サイトの設定を表示・変更する（title description accent font logo share_image）
  klados backup [-data ./data] [-keep 14] <dir>
      動かしたまま、データベースの写しとメディアを <dir> に保存する
  klados version
`

// Main はコマンドライン引数に従って実行し、プロセスを終了する
func Main() {
	os.Exit(Run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

// Run は引数に従って実行し、終了コードを返す
func Run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	switch args[0] {
	case "version":
		fmt.Fprintln(stdout, "klados", version)
		for _, e := range ext.Registered() {
			fmt.Fprintln(stdout, "  拡張:", e.Name())
		}
		return 0
	case "serve":
		return serve(args[1:], stderr)
	case "user":
		if len(args) < 2 {
			fmt.Fprint(stderr, usage)
			return 2
		}
		return user(args[1], args[2:], stdin, stdout, stderr)
	case "media":
		if len(args) < 2 || args[1] != "external" && args[1] != "fetch" {
			fmt.Fprint(stderr, usage)
			return 2
		}
		return media(args[1], args[2:], stdout, stderr)
	case "settings":
		return settings(args[1:], stdout, stderr)
	case "backup":
		return backup(args[1:], stdout, stderr)
	case "load":
		return load(args[1:], stdout, stderr)
	case "import":
		if len(args) < 2 || args[1] != "legacy" {
			fmt.Fprint(stderr, usage)
			return 2
		}
		return importLegacy(args[2:], stdout, stderr)
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usage)
		return 0
	}
	fmt.Fprintf(stderr, "不明なコマンド: %s\n\n%s", args[0], usage)
	return 2
}

func openService(dataDir string) (*wiki.Service, func(), error) {
	if err := os.MkdirAll(dataDir, 0o750); err != nil {
		return nil, nil, err
	}
	d, err := db.Open(filepath.Join(dataDir, "klados.db"))
	if err != nil {
		return nil, nil, err
	}
	return wiki.New(d, filepath.Join(dataDir, "media")), func() { d.Close() }, nil
}

func serve(args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := fs.String("data", "data", "データを置くディレクトリ")
	addr := fs.String("addr", ":8080", "待ち受けるアドレス")
	title := fs.String("title", "Klados", "サイトの名前")
	secure := fs.Bool("secure-cookie", false, "HTTPS で公開するとき指定する（Cookie に Secure を付ける）")
	private := fs.Bool("private", false, "ログインした人だけに見せる")
	baseURL := fs.String("base-url", "", "外から見たサイトの URL（外部ログインの戻り先に使う）")
	trusted := fs.String("trusted-proxies", "", "手前のリバースプロキシの IP の範囲（10.0.0.0/8 など。, 区切り）")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	proxies, err := parsePrefixes(*trusted)
	if err != nil {
		fmt.Fprintln(stderr, "エラー: -trusted-proxies:", err)
		return 2
	}
	log := slog.New(slog.NewTextHandler(stderr, nil))
	svc, closeDB, err := openService(*dataDir)
	if err != nil {
		log.Error("データベースを開けません", "err", err)
		return 1
	}
	defer closeDB()
	providers, err := setupExtensions(ext.Registered(), svc, log, true)
	if err != nil {
		log.Error("起動できません", "err", err)
		return 1
	}
	opts := server.Options{
		SiteTitle: *title, SecureCookie: *secure, Logger: log, BaseURL: *baseURL, AuthProviders: providers, Private: *private, TrustedProxies: proxies,
	}
	notifier := server.StartNotifier(svc, opts)
	opts.Notifier = notifier
	github := ghsync.Start(svc, ghsync.Options{Logger: log, Private: *private, BaseURL: *baseURL, Title: *title})
	opts.GitHub = github
	srv, err := server.New(svc, opts)
	if err != nil {
		log.Error("起動できません", "err", err)
		return 1
	}
	hs := &http.Server{
		Addr:              *addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       2 * time.Minute,
		WriteTimeout:      2 * time.Minute,
		IdleTimeout:       2 * time.Minute,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// 終わるときは、保存後の処理 → 通知の順に待つ（処理の中で通知を加えるため）
	defer func() {
		svc.Wait()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		notifier.Close(ctx)
		github.Close(ctx)
	}()
	due := make(chan struct{})
	go func() { // 予約の時刻が来たページを知らせる
		defer close(due)
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if err := svc.PublishDue(ctx); err != nil && ctx.Err() == nil {
					log.Error("予約の公開を知らせられません", "err", err)
				}
			}
		}
	}()
	defer func() { stop(); <-due }()
	errc := make(chan error, 1)
	go func() { errc <- hs.ListenAndServe() }()
	log.Info("Klados を起動しました", "addr", *addr, "data", *dataDir, "version", version)
	select {
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			log.Error("待ち受けできません", "err", err)
			return 1
		}
	case <-ctx.Done():
		log.Info("終了します")
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = hs.Shutdown(shutdown)
	}
	return 0
}

// parsePrefixes は「10.0.0.0/8, 127.0.0.1」のような指定を読む
func parsePrefixes(s string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, f := range strings.Split(s, ",") {
		if f = strings.TrimSpace(f); f == "" {
			continue
		}
		if a, err := netip.ParseAddr(f); err == nil {
			out = append(out, netip.PrefixFrom(a, a.BitLen()))
			continue
		}
		p, err := netip.ParsePrefix(f)
		if err != nil {
			return nil, err
		}
		out = append(out, p.Masked())
	}
	return out, nil
}

func user(sub string, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("user "+sub, flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := fs.String("data", "data", "データを置くディレクトリ")
	role := fs.String("role", "editor", "権限（editor か admin）")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	svc, closeDB, err := openService(*dataDir)
	if err != nil {
		fmt.Fprintln(stderr, "エラー:", err)
		return 1
	}
	defer closeDB()
	ctx := context.Background()

	switch sub {
	case "list":
		users, err := svc.Users(ctx)
		if err != nil {
			fmt.Fprintln(stderr, "エラー:", err)
			return 1
		}
		for _, u := range users {
			fmt.Fprintf(stdout, "%s\t%s\t%s\n", u.Name, u.Role, u.CreatedAt.Format("2006-01-02"))
		}
		return 0
	case "role", "remove":
		if fs.NArg() != 1 {
			fmt.Fprint(stderr, usage)
			return 2
		}
		if sub == "role" {
			err = svc.SetRole(ctx, fs.Arg(0), wiki.Role(*role))
		} else {
			err = svc.DeleteUser(ctx, fs.Arg(0))
		}
		if err != nil {
			fmt.Fprintln(stderr, "エラー:", err)
			return 1
		}
		fmt.Fprintln(stdout, "完了しました")
		return 0
	case "add", "passwd":
		if fs.NArg() != 1 {
			fmt.Fprint(stderr, usage)
			return 2
		}
		pass, err := readPassword(stdin, stderr)
		if err != nil {
			fmt.Fprintln(stderr, "エラー:", err)
			return 1
		}
		if sub == "add" {
			_, err = svc.CreateUser(ctx, fs.Arg(0), pass, wiki.Role(*role))
		} else {
			err = svc.SetPassword(ctx, fs.Arg(0), pass)
		}
		if err != nil {
			fmt.Fprintln(stderr, "エラー:", err)
			return 1
		}
		fmt.Fprintln(stdout, "完了しました")
		return 0
	}
	fmt.Fprint(stderr, usage)
	return 2
}

// readPassword は端末なら表示せずに 2 回入力させ、そうでなければ 1 行読む
func readPassword(stdin io.Reader, stderr io.Writer) (string, error) {
	if f, ok := stdin.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		fmt.Fprint(stderr, "パスワード: ")
		p1, err := term.ReadPassword(int(f.Fd()))
		fmt.Fprintln(stderr)
		if err != nil {
			return "", err
		}
		fmt.Fprint(stderr, "もう一度: ")
		p2, err := term.ReadPassword(int(f.Fd()))
		fmt.Fprintln(stderr)
		if err != nil {
			return "", err
		}
		if string(p1) != string(p2) {
			return "", errors.New("パスワードが一致しません")
		}
		return string(p1), nil
	}
	line, err := bufio.NewReader(stdin).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func media(sub string, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("media "+sub, flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := fs.String("data", "data", "データを置くディレクトリ")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if (sub == "fetch") != (fs.NArg() > 0) {
		fmt.Fprint(stderr, usage)
		return 2
	}
	svc, closeDB, err := openService(*dataDir)
	if err != nil {
		fmt.Fprintln(stderr, "エラー:", err)
		return 1
	}
	defer closeDB()
	// ページを描画し直すので、拡張のブロックも使えるようにする
	if _, err := setupExtensions(ext.Registered(), svc, slog.New(slog.NewTextHandler(stderr, nil)), false); err != nil {
		fmt.Fprintln(stderr, "エラー:", err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if sub == "external" {
		hosts, err := svc.ExternalHosts(ctx)
		if err != nil {
			fmt.Fprintln(stderr, "エラー:", err)
			return 1
		}
		for _, h := range hosts {
			fmt.Fprintf(stdout, "%s\t画像 %d 件\t%d ページ\n", h.Host, h.Images, h.Pages)
		}
		return 0
	}
	code := 0
	for _, host := range fs.Args() {
		rep, err := svc.FetchExternal(ctx, host, nil)
		if err != nil {
			fmt.Fprintln(stderr, "エラー:", err)
			return 1
		}
		for _, f := range rep.Failures {
			fmt.Fprintf(stdout, "失敗: %s: %s\n", f.URL, f.Reason)
			code = 1
		}
		fmt.Fprintf(stdout, "%s: 画像 %d 件を保存し、%d ページを差し替えました。失敗 %d 件。\n", host, rep.Images, rep.Pages, len(rep.Failures))
	}
	return code
}

func settings(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("settings", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := fs.String("data", "data", "データを置くディレクトリ")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	fail := func(err error) int {
		fmt.Fprintln(stderr, "エラー:", err)
		return 1
	}
	svc, closeDB, err := openService(*dataDir)
	if err != nil {
		return fail(err)
	}
	defer closeDB()
	ctx := context.Background()
	st, err := svc.Settings(ctx)
	if err != nil {
		return fail(err)
	}
	for _, a := range fs.Args() {
		key, value, ok := strings.Cut(a, "=")
		if !ok || !st.Set(key, value) {
			return fail(fmt.Errorf("知らない項目です: %s", a))
		}
	}
	if fs.NArg() > 0 {
		if err := svc.SaveSettings(ctx, st); err != nil {
			return fail(err)
		}
	}
	for _, key := range wiki.SettingKeys {
		fmt.Fprintf(stdout, "%s=%s\n", key, st.Get(key))
	}
	return 0
}

func load(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("load", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := fs.String("data", "data", "データを置くディレクトリ")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	svc, closeDB, err := openService(*dataDir)
	if err != nil {
		fmt.Fprintln(stderr, "エラー:", err)
		return 1
	}
	defer closeDB()
	log := slog.New(slog.NewTextHandler(stderr, nil))
	if _, err := setupExtensions(ext.Registered(), svc, log, false); err != nil {
		fmt.Fprintln(stderr, "エラー:", err)
		return 1
	}
	rep, err := svc.Load(context.Background(), fs.Arg(0))
	if err != nil {
		fmt.Fprintln(stderr, "エラー:", err)
		return 1
	}
	for _, s := range rep.Skipped {
		fmt.Fprintln(stdout, "読み飛ばし:", s)
	}
	fmt.Fprintf(stdout, "ページ %d 件・メディア %d 件を取り込みました。読み飛ばし %d 件。\n", rep.Pages, rep.Media, len(rep.Skipped))
	return 0
}

func importLegacy(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("import legacy", flag.ContinueOnError)
	fs.SetOutput(stderr)
	media := fs.String("media", "", "メディアのエクスポート ZIP（manifest.json 入り）")
	github := fs.String("github", "", "同じサイトの GitHub 形式のエクスポート ZIP（カテゴリを補うのに使う）")
	out := fs.String("out", "klados-import", "出力先ディレクトリ（存在しないか空であること）")
	dryRun := fs.Bool("dry-run", false, "書き込まずに結果だけ表示する")
	asJSON := fs.Bool("json", false, "結果を JSON で出力する")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprint(stderr, usage)
		return 2
	}

	report, err := legacy.Import(legacy.Options{PagesZip: fs.Arg(0), GitHubZip: *github, MediaZip: *media, OutDir: *out, DryRun: *dryRun})
	if err != nil {
		fmt.Fprintln(stderr, "エラー:", err)
		return 1
	}

	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(report); err != nil {
			fmt.Fprintln(stderr, "エラー:", err)
			return 1
		}
		return 0
	}

	for _, p := range report.Pages {
		fmt.Fprintf(stdout, "%s -> %s\n", p.Source, p.Output)
		for _, is := range p.Issues {
			fmt.Fprintf(stdout, "  %s:%d [%s] %s: %s\n", p.Source, is.Line, is.Code, is.Message, is.Snippet)
		}
	}
	for _, n := range report.Notes {
		fmt.Fprintln(stdout, "情報:", n)
	}
	for _, w := range report.Warnings {
		fmt.Fprintln(stdout, "警告:", w)
	}
	verb := "書き出しました"
	if *dryRun {
		verb = "変換できます（dry-run のため未書き込み）"
	}
	fmt.Fprintf(stdout, "\nページ %d 件・メディア %d 件を%s。要確認 %d 件、警告 %d 件。\n",
		len(report.Pages), len(report.Media), verb, report.IssueCount(), len(report.Warnings))
	if *out != "" && !*dryRun {
		fmt.Fprintf(stdout, "Wiki に取り込むには: klados load %s\n", *out)
	}
	return 0
}
