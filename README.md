# Klados

> Markdown で書いて、ブロックで組む。シングルバイナリの軽量 CMS。

Klados は自宅サーバーでも気軽に動かせる CMS です。
本文は Markdown のまま書き、レイアウトは汎用ディレクティブ記法のブロックで組み立てます。
同じバイナリが、プロファイルの切り替えで Wiki にも情報公開サイトにもなります。

> [!NOTE]
> 開発中です。Wiki としても普通のサイトとしても使えます。パスキーはまだです。
> 旧版（Next.js + Gin + PostgreSQL）は [Klados-legacy](https://github.com/albardoo02/Klados-legacy) にアーカイブしてあります。

## 動かす

```bash
go install github.com/albardoo02/klados/cmd/klados@latest

# 最初の管理者を作る（パスワードを 2 回聞かれます）
klados user add -role admin -data ./data あなたの名前

# 起動（データはすべて ./data に入ります）
klados serve -data ./data -addr :8080 -title "私の Wiki"
```

- バックアップは `klados backup 保存先` で、動かしたまま取れます（ほかのサイトは `保存先/sites/識別名/` に入ります）。戻すときは、止めてから `klados-日時.db` を `data/klados.db` に、`media/` を `data/media/` に置きます
  （`klados.db-wal` と `klados.db-shm` が残っていれば消します）。
- HTTPS のリバースプロキシ（Caddy など）の後ろで公開するときは `-secure-cookie` と `-trusted-proxies プロキシのIP`（同じマシンなら `127.0.0.1`）を付けてください。
  後者が無いと、全員が同じ IP に見えて、ログイン回数の制限が全員分まとめて数えられます。
- コンテナでも動きます。Kubernetes での動かし方は [docs/kubernetes.md](docs/kubernetes.md) にあります（Pod は 1 つだけ）。
- サイトの名前・ロゴと、色・背景・書体・角の丸み・幅・余白・見出し・ヘッダーは、右上の自分の名前から「サイトの設定」で変えます。
  おすすめの組み合わせから選べて、足りないところは CSS を書けます。
- 編集者は「利用者」の画面か `klados user add -role editor 名前` で追加します。誰でも読めて、ログインした人だけが編集できます。
- 身内だけで使うときは、「サイトの設定」で選ぶか `-private` を付けると、ログインした人だけが見られます。ログインした人は全員編集もできます。
- 削除したページはゴミ箱に入り、管理者が履歴ごと戻せます。過去の版には、履歴から版を開いて戻せます。
- お知らせやブログは「記事」として書けます。先頭に `type: post` と書くと、`::posts` の一覧と RSS（`/feed.xml`）に載ります。
  `date` を未来にすると予約公開になります。RSS を使うときは `-base-url https://…` も指定してください。
- 外部のサイトから直接表示している画像は、メディア画面の「外部の画像」か `klados media fetch サイト名` で、自分の Wiki に取り込めます。
  保存してよい画像かは、相手のサイトの規約を確認してください。
- 新しい版に入れ替えてデータベースの形式が変わるときは、直前の控えを `data/klados.db.before-数字` に残します。前の版に戻すときに使います。
- Discord や GitHub でログインできるようにするには「ログイン方法」の画面で設定します。権限を与える条件（サーバーのメンバーやロール、組織やチーム）を決め、どれにも合わない人は断ります。
  条件はログインのたびに確かめます。サーバーを抜けた人も、次にログインするか期限（30 日）が切れるまでは入ったままなので、急ぐときは「利用者」の画面で消してください。
- ページの公開・更新・削除、フォームの受信、新しい利用者などを Discord・Slack・ほかのプログラムに知らせるには「通知」の画面で送り先を加えます。
  送り先ごとに、何を・どの条件（ページ・カテゴリ・フォーム）で・どんな文面で送るかを決められます。
- お問い合わせや申し込みのフォームは、ページにブロックとして置けます。項目は自由に決められ、届いた内容は「届いた内容」の画面で見て、CSV で保存できます。
  迷惑な送信は、見えない入力欄と回数の制限（同じ IP から 10 分に 10 回）で減らします。CAPTCHA はありません。
  届いた内容は個人情報を含むことがあり、バックアップにも入ります。要らなくなったら画面から消してください。
- 「GitHub」の画面で、保存のたびに GitHub のリポジトリへコミットするようにできます。差分の確認やバックアップに使えます（Wiki から GitHub への一方向です）。
  リポジトリから戻すときは、手元に置いて `klados load -data ./data リポジトリの場所` を実行します。
- クライアントシークレット、GitHub のトークン、Webhook の URL は `data/klados.db` に入ります。バックアップも人に見せないでください。
- 権限の変更は `klados user role -role admin 名前`、削除は `klados user remove 名前` です。
- 時刻はサーバーのタイムゾーンで表示します。変えるときは環境変数 `TZ=Asia/Tokyo` などを指定してください。
- **Wiki にも普通のサイトにもなります。**「サイトの設定」で種類を選びます。サイトでは横のメニューと短い URL（`/about`）になり、履歴などは編集者だけに見えます。
  ページは変わらないので、いつでも切り替えられます。フッターは `Klados:Footer` というページで作ります。
- 「ひな形」の画面から、お店・作品集・コミュニティ・ブログ・Wiki の見本を選んで始められます。すでにあるページは書き換えません。
- **1 つの Klados で複数のサイトを動かせます。**「ほかのサイト」の画面で作り、アクセスされたホスト名で切り替えます。ページも利用者も設定もサイトごとに別で、
  データは `data/sites/識別名/` に入ります。コマンドで操作するときは `-data ./data/sites/識別名` を指定します。
- ページは「ブロックで編集」で、見た目のまま組み立てられます。保存されるのは Markdown なので、「Markdown で編集」と行き来できます。
- 左側のメニューは「左メニューを編集」の画面で作ります。中身は `Klados:Sidebar` というページの Markdown（見出しと箇条書き）です。トップページは `index` です。

## 方針

- **シングルバイナリ + SQLite**：Go 製。外部サービス（Redis・S3 など）は不要
- **Markdown が正本**：保存形式は Markdown。ブロックエディタも Markdown を読み書きする
- **構文は増やさない**：GFM + frontmatter + 汎用ディレクティブ + `[[wikilink]]` + `==mark==` で固定し、
  新しいブロックはディレクティブ名の追加だけで実現する（[docs/syntax.md](docs/syntax.md)）
- **公開ページは素の HTML**：保存時に描画してキャッシュする。JavaScript は編集画面のプレビューだけ
- **追加機能は拡張で**：独自のブロック、外部ログイン、編集の制限、通知などは別リポジトリの拡張として作り、
  一緒にビルドする（[docs/extensions.md](docs/extensions.md)）
- **範囲は [SCOPE.md](SCOPE.md) で決める**

## 旧 Klados からの移行

旧 Klados の管理画面から、次の 3 つを ZIP でエクスポートします。

- ページの**通常形式**：移行の元になる ZIP です。本文の外で付けたカテゴリは含まれません
- ページの **GitHub 形式**：カテゴリを補うのに使います。画像の配置やページの日時が失われているので、これだけでは移行しないでください
- メディア

編集履歴はどの ZIP にも含まれないので、引き継がれません。

```bash
go install github.com/albardoo02/klados/cmd/klados@latest

# まずは書き込まずに確認
klados import legacy -github site-github.zip -media site-media-export.zip -dry-run site-export.zip

# 問題なければ書き出す（出力先は存在しないか空のディレクトリ）
klados import legacy -github site-github.zip -media site-media-export.zip -out ./import site-export.zip
```

出力は `content/<slug>.md` と `media/<name>` です。
変換できなかった箇所は「ファイル:行 [コード] 内容」の形で表示されます（`-json` で機械向けの出力）。
中身を確認したら、Wiki に取り込みます。

```bash
klados load -data ./data ./import
```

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
