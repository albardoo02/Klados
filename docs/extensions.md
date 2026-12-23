# 拡張

本体に入れない機能は、別のリポジトリの Go パッケージとして作り、本体と一緒にビルドします。
使うのは公開 API の [`ext`](../ext/ext.go) だけです。できあがるのは今までどおり 1 つのバイナリです。

| できること | 使うもの |
|---|---|
| ブロック `::name` / `:::name`、文中の `:name[…]` を増やす | `RegisterBlock` / `RegisterInline` |
| ログイン方法を増やす（OAuth など） | `AddAuthProvider` |
| 編集できる人やページを絞る | `AddEditPolicy` |
| 保存されたら外部に知らせる | `OnSaved` |
| 「通知」の画面で選べる出来事を増やす | `RegisterEvent` と `Emit` |
| フォームの受信など、すべての出来事で動く | `OnEvent` |
| 設定を読む | `Setting`（環境変数 `KLADOS_<拡張名>_<キー>`） |

**拡張は本体と同じ権限で動きます。** サンドボックスはないので、信頼できるものだけを組み込んでください。

## 例: 保存されたら Discord に投稿する

Discord や Slack への普通の通知は、本体の「通知」の画面でできます。これは拡張の書き方の例です。

`discord/discord.go`

```go
package discord

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/albardoo02/klados/ext"
)

func init() { ext.Register(extension{}) }

type extension struct{}

func (extension) Name() string { return "discord" }

func (extension) Setup(h ext.Host) error {
	hook := h.Setting("webhook") // KLADOS_DISCORD_WEBHOOK
	if hook == "" {
		return errors.New("KLADOS_DISCORD_WEBHOOK を設定してください")
	}
	log := h.Logger()
	h.OnSaved(func(ctx context.Context, ev ext.SavedEvent) {
		if !ev.Page.Public() { // 下書きと、公開予約の時刻の前
			return
		}
		body, _ := json.Marshal(map[string]any{
			"content":          "更新: " + ev.Page.Title,
			"allowed_mentions": map[string]any{"parse": []string{}},
		})
		req, err := http.NewRequestWithContext(ctx, "POST", hook, bytes.NewReader(body))
		if err != nil {
			log.Error("投稿できません", "err", err)
			return
		}
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			log.Error("投稿できません", "err", err)
			return
		}
		res.Body.Close()
	})
	return nil
}
```

`main.go`

```go
package main

import (
	"github.com/albardoo02/klados/cli"

	_ "example.com/mywiki/discord"
)

func main() { cli.Main() }
```

```bash
go mod init example.com/mywiki
go get github.com/albardoo02/klados@latest
go build -o klados .
./klados version   # 組み込まれた拡張が表示される
```

## ログイン方法を作るとき

`ext.AuthProvider` を実装します。流れは次のとおりです。

1. 利用者がボタンを押すと、本体が `state` を作って `LoginURL` を呼び、返された URL へ移動させます。
2. 外部サイトから `/auth/<Name>/callback` に戻ると、本体が `state` を照合してから `Callback` を呼びます。
3. `Callback` は `Identity`（変わらない ID の `Subject` と表示名）を返します。初めての人なら本体が利用者を作ります。

- Discord と GitHub は本体に組み込まれています。同じ `Name` の拡張を入れると、拡張のほうを使います。
- `Identity.Managed` を true にすると、ログインのたびに権限を `Role` に合わせます。`Role` が空なら断り、ログイン中の端末も切ります。
- **ログインできた人は編集者になります。** 誰でも編集できると困るときは、`Callback` で error を返して断るか、`AddEditPolicy` で絞ってください。error の文は画面に出るので、秘密の情報を含めないでください。
- `Subject` には変更できる名前ではなく、数字の ID などを使ってください。
- リバースプロキシの後ろでは `klados serve -base-url https://wiki.example.com -secure-cookie` のように外から見た URL を指定します。

## 出来事を知らせるとき

外部へ送る処理を自分で書かなくても、出来事を加えれば、送り先・条件・文面は管理者が「通知」の画面で決められます。

```go
h.RegisterEvent(ext.EventKind{Kind: "backup", Label: "バックアップが終わった", Color: 0x2C7A3F})

h.Emit(ctx, ext.Event{
	Kind:   "backup",
	Title:  "バックアップが終わりました",
	Fields: []ext.EventField{{Name: "size", Label: "大きさ", Value: "12 MB"}},
})
```

`RegisterEvent` は `Setup` の中で呼びます。`Kind` は英小文字で始め、英小文字・数字・`-`・`_` だけを使います。
逆に、届いたフォームを別のところへ登録するような処理は `OnEvent` で書きます（`Kind` が `form`、書かれた内容は `Fields`）。

## 編集ポリシーを作るとき

- `CanEdit` が error を返すと編集を断り、その文を利用者に見せます。管理者にも適用されます。
- 編集画面を開くときと保存のたびに呼ばれます。外部の API を使うなら結果を短時間キャッシュしてください。
- `klados load` での取り込みには適用されません。

## 互換性

v1.0 までは `ext` の内容が変わることがあります。`internal/` 以下は拡張から使えません。

## ブロックの編集画面に出すとき

`RegisterBlock` で加えたブロックは、編集画面の「拡張」に出ます。`Block` の `Title`（表示名）、`LabelHint`（ラベルの使い道）、`Child` と `Parent`（中に置けるもの、置ける場所）、`AttrSpec` の `Title` を入れると、分かりやすい表示になります。
設定のフォームは `Attrs` から自動で作ります。描画する HTML は、1 つの要素で囲んでください（編集画面で選べるようにするためです）。
