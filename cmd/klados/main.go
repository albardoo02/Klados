// Command klados は軽量 CMS Klados の CLI
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/albardoo02/klados/internal/legacy"
)

var version = "dev"

const usage = `使い方:
  klados import legacy [-media <media.zip>] [-out <dir>] [-dry-run] [-json] <site-export.zip>
      旧 Klados のエクスポートを新しい記法に変換して書き出す
  klados version
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	switch args[0] {
	case "version":
		fmt.Fprintln(stdout, "klados", version)
		return 0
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

func importLegacy(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("import legacy", flag.ContinueOnError)
	fs.SetOutput(stderr)
	media := fs.String("media", "", "メディアのエクスポート ZIP（manifest.json 入り）")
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

	report, err := legacy.Import(legacy.Options{PagesZip: fs.Arg(0), MediaZip: *media, OutDir: *out, DryRun: *dryRun})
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
	for _, w := range report.Warnings {
		fmt.Fprintln(stdout, "警告:", w)
	}
	verb := "書き出しました"
	if *dryRun {
		verb = "変換できます（dry-run のため未書き込み）"
	}
	fmt.Fprintf(stdout, "\nページ %d 件・メディア %d 件を%s。要確認 %d 件、警告 %d 件。\n",
		len(report.Pages), len(report.Media), verb, report.IssueCount(), len(report.Warnings))
	return 0
}
