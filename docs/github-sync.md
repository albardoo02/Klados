# GitHub リポジトリ同期

GitHub リポジトリの Markdown をサイトのページとして自動で反映する機能です。
GitHub が正（Source of Truth）で、同期されたページは Klados 上では編集できません。

- コミットすると push webhook で反映されます（通知を取りこぼしても定期確認で追いつきます）
- リポジトリのフォルダ構造がそのままページの階層と URL になります
- Private リポジトリのページはサイトのメンバーにしか見えません

## 使い方（サイト管理者）

1. **サイト設定 → GitHub リポジトリ同期 → GitHub と連携する**
2. GitHub で認可し、リポジトリを選びます。候補に出ない場合は「GitHub App をインストール」から対象を許可します
3. ブランチと同期するフォルダ（空欄でリポジトリ全体）を確認して連携します

連携を解除してもページは消えず、Klados で編集できる通常のページに戻ります。

### ファイルとページの対応

| ファイル | ページの URL | 備考 |
|---|---|---|
| `README.md` / `index.md` | `/` | サイトのトップ |
| `Skills/hoge.md` | `/Skills/hoge` | |
| `Skills/README.md` / `Skills/index.md` | `/Skills` | サイドバーの Skills フォルダのリンク先 |
| `My Page.md` | `/My-Page` | 空白と `\ ? # % :` は `-` に置換 |
| `images/a.png` | 本文の相対パスから参照 | png / jpg / gif / webp / avif / bmp / ico / svg |

`.github/` など `.` で始まるパス、シンボリックリンク、サブモジュールは同期しません。
上限は Markdown 2MB/ファイル・5000 ファイル、画像 10MB/ファイル・2000 ファイル・合計 1GB です。

- ファイルを削除するとページはゴミ箱へ移り、ファイルを戻すと同じページが復活します（コメントも維持）
- リネーム・フォルダ移動はページの ID を保ったまま URL だけが変わります
- 同じ URL の手書きページが既にある場合は同期側が引き継ぎます。元の本文は履歴に残ります

### 公開範囲

| リポジトリ | ページ | 既定の閲覧者 |
|---|---|---|
| Public | 公開 | 全員 |
| Private | メンバー限定（`private`） | サイトのメンバーのみ |
| Private + 「ページを一般公開する」 | 公開 | 全員（ソースのみ非公開） |

- GitHub でリポジトリを Private にするだけで、ページと画像は一般公開されなくなります。Public に戻すと再び公開されます
- 公開範囲はリポジトリ単位です。ファイル単位で隠したい場合は frontmatter に `draft: true` と書きます
- メンバー限定のページは本文・履歴・コメント・検索・カテゴリのいずれの API からも、権限のない人には見えません
- サイト自体を非公開にしたい場合やパスワード保護は、従来のサイト設定がそのまま有効です

## Markdown の書き方（GitHub との互換性）

`.md` のまま、**GitHub のプレビューでも崩れない書き方を正式な記法**としています。
独自拡張子は採用していません。GitHub は拡張子で Markdown を判定するため、独自拡張子ではプレビュー自体が失われるからです。

| やりたいこと | GitHub でも崩れない書き方 | GitHub での見え方 | 従来の独自記法（生テキストに見える） |
|---|---|---|---|
| ページへのリンク | `[表示名](../Mobs/fuga.md)` | リンクとして動く | `[[Mobs/fuga\|表示名]]` |
| カテゴリ | frontmatter の `categories: [魔法]` | 先頭に表として表示 | `[[Category:魔法]]` |
| タイトル | frontmatter の `title:` または最初の `# 見出し` | そのまま | — |
| 画像 | `![説明](images/a.png)` | 表示される | `[[File:a.png]]` |
| 画像のサイズ・配置 | `![thumb\|right\|300px\|説明](images/a.png)` | 画像は表示される（サイズは無視） | `[[File:a.png\|thumb\|right\|300px\|説明]]` |
| 画像の幅（両方で効く） | `<img src="images/a.png" width="300">` | 幅も反映 | — |
| ハイライト | `<mark>テキスト</mark>` | 文字は読める | `==テキスト==` |
| 文字色 | `<span style="color:red">テキスト</span>` | 色なしの文字 | `[テキスト]{color:red}` |
| 注釈 | `> [!NOTE]` | Alert として表示 | — |
| 下書き | frontmatter の `draft: true` | 先頭に表として表示 | — |

独自記法も引き続き Klados では描画されます。同期時に該当箇所を検出し、サイト設定の GitHub パネルに
「ファイル:行」と推奨する書き換えを表示します。

既存のサイトをリポジトリへ移すときは **サイト設定 → データ管理 → GitHub 用に変換して ZIP で保存** を使うと、
独自記法を上の表の書き方へ変換し、フォルダ構造のままエクスポートできます。

## サーバーの設定（Klados の管理者）

ログイン用の GitHub OAuth App とは別に **GitHub App** を1つ登録します。
GitHub の Settings → Developer settings → GitHub Apps → New GitHub App で次のように設定します。

| 項目 | 値 |
|---|---|
| Callback URL | `https://<メインドメイン>/dashboard/github/callback` |
| Webhook URL | `https://<メインドメイン>/v1/webhooks/github` |
| Webhook secret | ランダムな文字列 |
| Repository permissions | Contents: Read-only / Metadata: Read-only |
| Subscribe to events | Push / Repository |
| Where can this GitHub App be installed? | サービスとして公開するなら Any account |

発行された値を環境変数に設定します。

| 環境変数 | 内容 |
|---|---|
| `GITHUB_APP_ID` | App ID |
| `GITHUB_APP_SLUG` | App の URL 名（`github.com/apps/<ここ>`） |
| `GITHUB_APP_CLIENT_ID` / `GITHUB_APP_CLIENT_SECRET` | Client ID / Client secret |
| `GITHUB_APP_PRIVATE_KEY` | 秘密鍵。PEM、`\n` エスケープした PEM、base64 のいずれか |
| `GITHUB_APP_WEBHOOK_SECRET` | Webhook secret |
| `GITHUB_SYNC_INTERVAL_MINUTES` | 定期確認の間隔。既定 10、0 で無効 |
| `GITHUB_API_BASE_URL` / `GITHUB_WEB_BASE_URL` | GitHub Enterprise Server を使う場合のみ |

いずれかが欠けていると機能は無効になり、パネルにその旨が表示されます。

## 設計メモ

- **認証情報を保存しない**: DB に GitHub のトークンはありません。同期には App の秘密鍵から発行する
  短命なインストールトークン（対象リポジトリ1つ・Contents 読み取りのみ）をメモリ上で使います。
  ユーザー認可のトークンは「そのリポジトリにアクセスできる本人か」の確認にのみ使い、破棄します
- **webhook**: 本文全体に対する HMAC-SHA256 署名を定数時間で検証してから解釈します。処理は冪等で、
  Private 化は即時に反映し、Public 化は再配送で誤公開しないよう GitHub API の現在値を確認してから反映します
- **同期**: ツリー全体と DB の差分を取る方式です。ツリーが不完全・ルートが存在しない・取得に失敗した場合は
  ページを削除せず中断し、次回やり直します
- **パス**: ツリーのパスは `..`・絶対パス・バックスラッシュ・制御文字を拒否します。画像の保存先は blob SHA のみから
  作るので、リポジトリ内のパスがストレージのパスに影響しません
- **フォルダ**: フォルダの実体はスラッグのパス要素です。既存ページはマイグレーションなしでルート直下のまま動きます
