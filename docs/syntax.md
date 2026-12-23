# 記法

Klados のページは frontmatter 付きの Markdown ファイルです。
構文は以下で**固定**します。新しいブロックはディレクティブ名を増やすだけで追加し、パーサは変更しません。

1. CommonMark + GFM（表・タスクリスト・打ち消し線・自動リンク・脚注）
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

- コンテナを入れ子にするときは、外側のコロンを多くします（`::::section` の中に `:::columns`）。
- 属性は `key="value"`、真偽値は `key` だけ。値の中の `"` は `&quot;` と書きます。
- 属性はブロックごとのスキーマで検証され、型が違うと保存時にエラーになります。
- 知らないディレクティブは消さずに保持し、警告枠で表示します。

```markdown
::::section{bg="surface" pad="lg"}

:::columns{ratio="2:1"}
## お知らせ
本文は普通の **Markdown** で書く。

::image[サーバー室]{src="media/room.jpg" align="right" width="300"}
:::

::::

::posts{type="news" limit="5"}
```

## リンクとメディア

- `[[ページ]]` `[[ページ|表示名]]` `[[ページ#見出し]]` `[[#見出し]]`
- `[[Category:名前|表示名]]` はカテゴリページへのリンクです。ページにカテゴリを付けるには frontmatter の `categories` を使います。
- `media/<name>` で始まるパスはメディアライブラリを指します。

## 色

`:span` の `color` と `bg` には、テーマのトークン名（`red` `blue` … `surface` など）か、`#rgb` 形式の値を指定します。
