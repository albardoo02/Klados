# Klados

> Markdown で書いて、ブロックで組む。シングルバイナリの軽量 CMS。

Klados は自宅サーバーでも気軽に動かせる CMS です。
本文は Markdown のまま書き、レイアウトは汎用ディレクティブ記法のブロックで組み立てます。
同じバイナリが、プロファイルの切り替えで Wiki にも情報公開サイトにもなります。

> [!NOTE]
> 開発を始めたばかりです。いま動くのは旧 Klados からの移行コマンドだけです。
> 旧版（Next.js + Gin + PostgreSQL）は [Klados-legacy](https://github.com/albardoo02/Klados-legacy) にアーカイブしてあります。

## 方針

- **シングルバイナリ + SQLite**：Go 製。外部サービス（Redis・S3 など）は不要
- **Markdown が正本**：保存形式は Markdown。ブロックエディタも Markdown を読み書きする
- **構文は増やさない**：GFM + frontmatter + 汎用ディレクティブ + `[[wikilink]]` + `==mark==` で固定し、
  新しいブロックはディレクティブ名の追加だけで実現する（[docs/syntax.md](docs/syntax.md)）
- **公開ページは素の HTML**：保存時に描画してキャッシュする。SPA にするのは管理画面だけ
- **範囲は [SCOPE.md](SCOPE.md) で決める**

## 旧 Klados からの移行

旧 Klados の管理画面から、ページとメディアをそれぞれ ZIP でエクスポートします（ページは通常形式、GitHub 形式のどちらでも可）。

```bash
go install github.com/albardoo02/klados/cmd/klados@latest

# まずは書き込まずに確認
klados import legacy -media site-media-export.zip -dry-run site-export.zip

# 問題なければ書き出す（出力先は存在しないか空のディレクトリ）
klados import legacy -media site-media-export.zip -out ./import site-export.zip
```

出力は `content/<slug>.md` と `media/<name>` です。
変換できなかった箇所は「ファイル:行 [コード] 内容」の形で表示されます（`-json` で機械向けの出力）。

| 旧記法 | 新しい記法 |
|---|---|
| `[[Category:名前]]` | frontmatter の `categories` |
| `[[ラベル>ページ]]` | `[[ページ\|ラベル]]` |
| `[[https://…\|外部]]` | `[外部](https://…)` |
| `[[File:x.png\|thumb\|right\|300px\|説明]]` | `::image[説明]{src="media/x.png" align="right" width="300" frame="thumb"}` |
| `[[:File:x.pdf\|資料]]` | `[資料](media/x.pdf)` |
| `[文字]{color:red; bg:#fff; u}` | `:span[文字]{color="red" bg="#fff" underline}` |
| `![](klados-media:ID)` | `![](media/<name>)` |
| `:::info タイトル` … `:::` | `:::note[タイトル]{type="note"}` … `:::` |

## 開発

```bash
go test ./...
```

## ライセンス

[MIT](LICENSE)
