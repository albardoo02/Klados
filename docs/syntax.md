# 記法

Klados のページは frontmatter 付きの Markdown ファイルです。
構文は以下で**固定**します。新しいブロックはディレクティブ名を増やすだけで追加し、パーサは変更しません。

1. CommonMark + GFM（表・タスクリスト・打ち消し線・自動リンク・脚注・`> [!NOTE]` 形式の注意書き）
2. YAML frontmatter
3. 汎用ディレクティブ（[CommonMark の提案](https://talk.commonmark.org/t/generic-directives-plugins-syntax/444) に準拠）
4. `[[wikilink]]`
5. `==mark==`
6. 許可リストに載った HTML（`<details>` `<summary>` `<mark>` `<kbd>` `<sub>` `<sup>` `<br>` など）

## frontmatter

```yaml
---
title: ページの題
slug: Skills/hoge      # 省略時はファイルのパス
draft: true            # 省略時は公開
date: 2026-01-31 09:00 # この日時まで公開しない（時差を書かなければサーバーの時刻）
layout: landing        # 題や目次を出さず、全幅で見せる。省略時は普通の表示
type: post             # 記事にする。省略時は普通のページ
description: 要約      # 記事の一覧と RSS に出す文。省略時は本文の先頭
position: 3            # 並び順
categories: [魔法, 攻撃]
created: "2026-01-02T03:04:05Z"
updated: "2026-02-03T04:05:06Z"
---
```

知らないキーは消さずに保持します。

## ディレクティブ

| 形 | 書き方 | 用途 |
|---|---|---|
| テキスト | `:name[内容]{属性}` | 文中に置く（`:span` `:image`） |
| リーフ | `::name[ラベル]{属性}` | 子を持たないブロック（`::image` `::posts`） |
| コンテナ | `:::name{属性}` … `:::` | 子を持つブロック（`:::section` `:::columns`） |

- ディレクティブの行は行頭から書きます（字下げした行は普通の Markdown として扱います）。
- コンテナは、開いたときと同じ数のコロンだけの行で閉じます。入れ子にするときは外側のコロンを多くすると読みやすくなります（同じ数でも内側から順に閉じます）。
- コンテナの中のコードブロックは、そのコンテナの閉じ行で終わります。コード例に `:::` を書きたいときは、外側のコンテナのコロンを増やしてください。コンテナの外のコードブロックの中は一切解釈しません。
- ラベル `[…]` の中で `[` `]` `\` を書くときは `\` を前に付けます。
- 属性は `key="value"`、真偽値は `key` だけ。値の中の `"` は `&quot;` と書きます。
- 属性はブロックごとのスキーマで検証され、型が違うと保存時にエラーになります。
- 知らないディレクティブは消さずに保持し、警告枠で表示します。

```markdown
:::::section{bg="surface" pad="lg"}

::::columns{ratio="2:1"}
:::column
## お知らせ
本文は普通の **Markdown** で書く。
:::
:::column
::image[サーバー室]{src="media/room.jpg" width="300"}
:::
::::

:::::

::posts{category="お知らせ" limit="5"}
```

## 組み込みのブロック

| ブロック | 形 | 属性 |
|---|---|---|
| `section` | コンテナ | `bg`（surface / muted / accent）、`pad`（sm / md / lg）、`align`（left / center） |
| `hero` | コンテナ | 表紙。`image`（背景の画像）、`height`（sm / md / lg、既定 md）、`align`（left / center、既定 center） |
| `cards` | コンテナ | `cols`（2 / 3 / 4、既定 3）。中には `:::card` だけを置く |
| `card` | コンテナ | `image`、`href`。ラベルは題 |
| `gallery` | コンテナ | `cols`（2 / 3 / 4、既定 3）。中に画像を並べる |
| `columns` | コンテナ | `ratio`（1:1 / 2:1 / 1:2 / 1:1:1）。中には `:::column` だけを置く |
| `column` | コンテナ | なし |
| `image` | リーフ / テキスト | `src`（必須）、`alt`、`align`、`width`、`height`、`frame`、`link`。ラベルは説明文 |
| `note` | コンテナ | `type`（note / tip / important / warning / caution）、`title`（ラベルでも可） |
| `details` | コンテナ | `open`。ラベルは見出し |
| `toc` | リーフ | `depth`（1〜6、既定 3） |
| `spacer` | リーフ | `size`（sm / md / lg） |
| `button` | リーフ | `href`（必須）、`style`（primary / secondary）。ラベルは文字 |
| `embed` | リーフ | `src`（YouTube の URL のみ）。ラベルは題 |
| `posts` | リーフ | `category`、`limit`（1〜50、既定 5）。公開中の記事を新しい順に並べる |
| `form` | コンテナ | `name`（英数字、既定 contact）、`submit`（ボタンの文字）、`thanks`（送った後の文）、`redirect`（送った後に開くページ）。ラベルは題 |
| `field` | リーフ | `type`、`required`、`options`（選択肢を `,` で区切る）、`placeholder`、`help`、`rows`、`name`。`:::form` の中に置く。ラベルは項目の名前 |
| `span` | テキスト | `color`、`bg`、`underline`。ラベルの中では太字やリンクも使える |

### フォーム

```markdown
:::form[お問い合わせ]{name="contact" thanks="受け付けました。"}
::field[お名前]{type="text" required}

::field[用件]{type="select" options="質問,不具合,その他"}

::field[内容]{type="textarea" required}
:::
```

`type` は `text` `textarea` `email` `tel` `url` `number` `date` `select` `radio` `checkbox` です。
届いた内容は「届いた内容」の画面に入ります。Discord などへ知らせるには「通知」の画面で「フォームが届いた」を選びます。
通知の文面では、`{field:お名前}` のように項目の名前（`name` を書いたときはその名前）で差し込めます。

## リンクとメディア

- `[[ページ]]` `[[ページ|表示名]]` `[[ページ#見出し]]` `[[#見出し]]`
- 表の中では `|` がセルの区切りになるので、`[[ページ\|表示名]]` と書きます。
- `[[Category:名前|表示名]]` はカテゴリページへのリンクです。ページにカテゴリを付けるには frontmatter の `categories` を使います。
- `media/<name>` で始まるパスはメディアライブラリを指します。

## 色

`:span` の `color` と `bg` には、テーマのトークン名（`red` `blue` … `surface` など）か、`#rgb` 形式の値を指定します。

## CommonMark と違うところ

- `**強調**` と `==強調==` は、日本語の文字に接していれば記号の隣でも効きます。CommonMark では「これは`**「重要」**`です」の太字が効きません。
- `<player>` のような HTML に無いタグは、消さずに文字のまま表示します。
