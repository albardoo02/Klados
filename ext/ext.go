// Package ext は Klados の拡張が使う公開 API。
//
// 拡張は別のリポジトリの Go パッケージとして作り、init で Register する。
// 使うときは、その拡張を import した main を書いてビルドする（docs/extensions.md）。
//
//	package main
//
//	import (
//		"github.com/albardoo02/klados/cli"
//		_ "example.com/klados-discord"
//	)
//
//	func main() { cli.Main() }
//
// 本体の internal パッケージは予告なく変わる。拡張はこのパッケージだけを使うこと。
package ext

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"

	"github.com/albardoo02/klados/internal/markup"
	"github.com/albardoo02/klados/internal/render"
	"github.com/albardoo02/klados/internal/server"
	"github.com/albardoo02/klados/internal/wiki"
)

// Extension は拡張の入口
type Extension interface {
	// Name は拡張の名前（英小文字で始まる英小文字・数字・-）。設定の環境変数名にも使う
	Name() string
	// Setup はサイトごとに 1 回ずつ呼ばれ、機能を登録する（サイトが 1 つなら起動時の 1 回だけ）。
	// サイトの間で状態を混ぜないよう、必要な値は Setup の中で用意すること。
	// error を返すと、そのサイトは開かない（本体のサイトなら Klados が起動しない）
	Setup(Host) error
}

// Host は Setup で使える本体の機能
type Host interface {
	// Logger は拡張の名前が付いたロガーを返す
	Logger() *slog.Logger
	// Setting は設定を環境変数 KLADOS_<拡張名>_<キー> から読む（大文字にし、- は _ にする）。無ければ空
	Setting(key string) string
	// RegisterBlock はブロック（::name / :::name）を加える。組み込みと同じ名前なら置き換える
	RegisterBlock(*Block)
	// RegisterInline はテキストディレクティブ（:name[…]）を加える
	RegisterInline(*InlineBlock)
	// AddAuthProvider はログイン方法を加える
	AddAuthProvider(AuthProvider)
	// AddEditPolicy は編集の可否を決める条件を加える
	AddEditPolicy(EditPolicy)
	// OnSaved は保存後に非同期で呼ばれる関数を加える（klados load での取り込みでは呼ばれない）
	OnSaved(func(context.Context, SavedEvent))
	// RegisterEvent は、知らせられる出来事の種類を加える。「通知」の画面で選べるようになる
	RegisterEvent(EventKind)
	// Emit は出来事を知らせる。送り先と文面は、管理者が「通知」の画面で決める
	Emit(context.Context, Event)
	// OnEvent はすべての出来事（フォームの受信など）で、非同期に呼ばれる関数を加える
	OnEvent(func(context.Context, Event))
}

// 利用者とページ
type (
	User           = wiki.User
	Role           = wiki.Role
	Page           = wiki.Page
	SavedEvent     = wiki.SavedEvent
	Event          = wiki.Event
	EventKind      = wiki.EventKind
	EventField     = wiki.Field
	Identity       = wiki.Identity
	EditPolicy     = wiki.EditPolicy
	EditPolicyFunc = wiki.EditPolicyFunc
	AuthProvider   = server.AuthProvider
)

const (
	RoleAdmin  = wiki.RoleAdmin
	RoleEditor = wiki.RoleEditor
)

// ブロック
type (
	Block       = render.Block
	InlineBlock = render.InlineBlock
	Context     = render.Context
	Renderer    = render.Renderer
	Schema      = render.Schema
	AttrSpec    = render.AttrSpec
	Kind        = render.Kind
	Values      = render.Values
	Heading     = render.Heading
	Directive   = markup.Directive
)

// 属性の型
const (
	String = render.String
	Int    = render.Int
	Bool   = render.Bool
	Enum   = render.Enum
	Color  = render.Color
	Src    = render.Src
	Href   = render.Href
)

// PageURL はページの URL（/wiki/…）を返す
func PageURL(slug string) string { return wiki.URL(slug) }

var (
	nameRe     = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	registered []Extension
)

// Register は拡張を登録する。拡張のパッケージの init から呼ぶ。
// 名前が正しくないか重なっているときは panic する。
func Register(e Extension) {
	name := e.Name()
	if !nameRe.MatchString(name) {
		panic(fmt.Sprintf("klados: 拡張の名前 %q が正しくありません", name))
	}
	for _, r := range registered {
		if r.Name() == name {
			panic(fmt.Sprintf("klados: 拡張 %q が 2 回登録されました", name))
		}
	}
	registered = append(registered, e)
}

// Registered は登録された拡張を登録順に返す
func Registered() []Extension { return append([]Extension(nil), registered...) }
