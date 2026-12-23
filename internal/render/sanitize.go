package render

import (
	"regexp"

	"github.com/microcosm-cc/bluemonday"
)

var (
	classRe     = regexp.MustCompile(`^[a-zA-Z0-9 _-]+$`)
	idRe        = regexp.MustCompile(`^[\p{L}\p{N}_:.-]+$`)
	safeStyleRe = regexp.MustCompile(`^#(?:[0-9a-fA-F]{3}|[0-9a-fA-F]{4}|[0-9a-fA-F]{6}|[0-9a-fA-F]{8})$`)
)

// newPolicy は Markdown 断片の出力に使う許可リスト。
// 生 HTML は書けるが、スクリプトやイベント属性、style の任意指定は落とす。
func newPolicy() *bluemonday.Policy {
	p := bluemonday.UGCPolicy()
	p.AllowElements("details", "summary", "mark", "kbd", "sub", "sup", "u", "ins", "section", "nav", "figure", "figcaption")
	p.AllowAttrs("open").OnElements("details")
	p.AllowAttrs("class").Matching(classRe).Globally()
	p.AllowAttrs("id").Matching(idRe).OnElements("h1", "h2", "h3", "h4", "h5", "h6", "li", "sup", "a", "div", "section")
	p.AllowAttrs("loading").Matching(regexp.MustCompile(`^lazy$`)).OnElements("img")
	// タスクリストのチェックボックス
	p.AllowElements("input")
	p.AllowAttrs("type").Matching(regexp.MustCompile(`^checkbox$`)).OnElements("input")
	p.AllowAttrs("checked", "disabled").OnElements("input")
	// :span の #rgb 指定だけ style を許す
	p.AllowStyles("color", "background-color").Matching(safeStyleRe).OnElements("span")
	// 表の配置（GFM は style="text-align:…" を出す）
	p.AllowStyles("text-align").MatchingEnum("left", "right", "center").OnElements("th", "td")
	p.RequireNoFollowOnLinks(false)
	return p
}
