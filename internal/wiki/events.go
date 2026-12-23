package wiki

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"time"
)

// Event は知らせられる出来事。ページの保存も、フォームの受信も、拡張が起こすものも、同じ形で扱う
type Event struct {
	Kind       string // EventKinds のどれか
	Title      string
	Page       string // 関係するページの名前。無ければ空
	Link       string // ページ以外を開くときの、サイトの中のパス（/special/… など）
	User       string
	Summary    string
	Form       string // フォームの名前
	Fields     []Field
	Categories []string
	At         time.Time
}

// Field は出来事に付く、名前と値の組（フォームに書かれた内容など）
type Field struct {
	Name  string `json:"name"`
	Label string `json:"label"`
	Value string `json:"value"`
}

// EventKind は出来事の種類。設定画面の選択肢になる
type EventKind struct {
	Kind, Label string
	Color       int
}

var builtinEvents = []EventKind{
	{"publish", "ページが公開された", 0x2C7A3F},
	{"update", "公開中のページが更新された", 0x3B82F6},
	{"delete", "公開中のページが削除された", 0xC0362C},
	{"form", "フォームが届いた", 0x7A3FB3},
	{"signup", "新しい利用者がログインした", 0x0B8291},
	{"problem", "GitHub への記録に失敗した", 0xC25E12},
}

var eventKindRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,39}$`)

// RegisterEvent は出来事の種類を加える（拡張用）。リクエストを受け始める前に呼ぶこと
func (s *Service) RegisterEvent(k EventKind) bool {
	if !eventKindRe.MatchString(k.Kind) || k.Label == "" {
		return false
	}
	for _, o := range s.EventKinds() {
		if o.Kind == k.Kind {
			return false
		}
	}
	s.events = append(s.events, k)
	return true
}

// EventKinds は使える出来事の種類を返す
func (s *Service) EventKinds() []EventKind {
	return append(append([]EventKind(nil), builtinEvents...), s.events...)
}

// OnEvent は出来事のたびに呼ぶ関数を加える。別の goroutine で呼ぶ
func (s *Service) OnEvent(fn func(context.Context, Event)) { s.onEvent = append(s.onEvent, fn) }

// Emit は出来事を知らせる
func (s *Service) Emit(ctx context.Context, ev Event) {
	if ev.At.IsZero() {
		ev.At = s.now()
	}
	notify(s, ctx, s.onEvent, ev, &Page{Slug: ev.Page})
}

// ---- 送り先ごとの条件 ----

// EventFilter は知らせる条件。空の条件は「すべて」とみなす
type EventFilter struct {
	Events     []string // 種類
	Pages      []string // ページ名。最後に * を付けると、その前までが同じもの
	Categories []string
	Forms      []string
}

func (f EventFilter) match(ev Event) bool {
	if !contains(f.Events, ev.Kind) {
		return false
	}
	if ev.Page != "" && len(f.Pages) > 0 && !matchName(f.Pages, ev.Page) {
		return false
	}
	if ev.Page != "" && ev.Kind != "form" && len(f.Categories) > 0 {
		ok := false
		for _, c := range ev.Categories {
			ok = ok || contains(f.Categories, c)
		}
		if !ok {
			return false
		}
	}
	return ev.Form == "" || len(f.Forms) == 0 || contains(f.Forms, ev.Form)
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func matchName(patterns []string, name string) bool {
	for _, p := range patterns {
		if prefix, ok := strings.CutSuffix(p, "*"); ok && strings.HasPrefix(name, prefix) || p == name {
			return true
		}
	}
	return false
}

// SplitList は「, 」や改行で区切った指定を読む
func SplitList(s string) []string {
	var out []string
	for _, x := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == '、' || r == '\n' || r == '\r' }) {
		if x = strings.TrimSpace(x); x != "" && !contains(out, x) {
			out = append(out, x)
		}
	}
	return out
}

// ---- 文面 ----

var placeholderRe = regexp.MustCompile(`\{([a-z]+)(?::([^{}\n]+))?\}`)

// Placeholders は文面に書ける差し込み（設定画面の説明用）
var Placeholders = [][2]string{
	{"{event}", "出来事の名前"}, {"{title}", "ページの題やフォームの題"}, {"{page}", "ページ名"}, {"{url}", "開く URL"}, {"{user}", "利用者名"}, {"{summary}", "変更の要約"},
	{"{categories}", "カテゴリ"}, {"{form}", "フォームの名前"}, {"{fields}", "フォームの内容すべて"}, {"{field:項目の名前}", "フォームの 1 項目"}, {"{site}", "サイトの名前"}, {"{time}", "日時"},
}

// FillTemplate は文面の差し込みを埋める。値は escape を通してから入れる。知らない差し込みは残す
func FillTemplate(tpl string, ev Event, values map[string]string, escape func(string) string) string {
	return placeholderRe.ReplaceAllStringFunc(tpl, func(m string) string {
		sub := placeholderRe.FindStringSubmatch(m)
		if sub[1] == "field" {
			for _, f := range ev.Fields {
				if f.Name == sub[2] || f.Label == sub[2] {
					return escape(f.Value)
				}
			}
			return ""
		}
		if v, ok := values[sub[1]]; ok && sub[2] == "" {
			return escape(v)
		}
		return m
	})
}

// JSONEscape は JSON の文字列の中に入れられる形にする（前後の " は付けない）
func JSONEscape(s string) string {
	b, _ := json.Marshal(s)
	return string(b[1 : len(b)-1])
}
