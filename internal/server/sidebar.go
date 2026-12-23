package server

import (
	"html/template"
	"regexp"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// sidebarTree はサイドバーのページの HTML を、開閉できるメニューにする。
// 入れ子の箇条書きを <details> で包み、いま見ているページ（current は URL）までの枝だけを開く。
func sidebarTree(h template.HTML, current string) template.HTML {
	root := &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div}
	nodes, err := html.ParseFragment(strings.NewReader(string(h)), root)
	if err != nil {
		return h
	}
	for _, n := range nodes {
		root.AppendChild(n)
	}
	foldTree(root, current)
	var b strings.Builder
	for c := root.FirstChild; c != nil; c = c.NextSibling {
		if err := html.Render(&b, c); err != nil {
			return h
		}
	}
	return template.HTML(b.String())
}

// foldTree は n の中に current へのリンクがあるかを返す
func foldTree(n *html.Node, current string) bool {
	here := false
	if n.Type == html.ElementNode && n.DataAtom == atom.A && current != "" {
		for _, a := range n.Attr {
			if a.Key == "href" && a.Val == current {
				n.Attr = append(n.Attr, html.Attribute{Key: "aria-current", Val: "page"})
				here = true
				break
			}
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if foldTree(c, current) {
			here = true
		}
	}
	if n.Type != html.ElementNode || n.DataAtom != atom.Li {
		return here
	}
	var list *html.Node
	for c := n.FirstChild; c != nil && list == nil; c = c.NextSibling {
		if c.DataAtom == atom.Ul || c.DataAtom == atom.Ol {
			list = c
		}
	}
	if list == nil || list == n.FirstChild {
		return here
	}
	details := &html.Node{Type: html.ElementNode, Data: "details", DataAtom: atom.Details}
	summary := &html.Node{Type: html.ElementNode, Data: "summary", DataAtom: atom.Summary}
	if here {
		details.Attr = []html.Attribute{{Key: "open"}}
	}
	for c := n.FirstChild; c != list; c = n.FirstChild {
		n.RemoveChild(c)
		summary.AppendChild(c)
	}
	details.AppendChild(summary)
	for c := n.FirstChild; c != nil; c = n.FirstChild {
		n.RemoveChild(c)
		details.AppendChild(c)
	}
	n.AppendChild(details)
	return here
}

// ---- 目次 ----

type tocItem struct {
	Level int
	ID    string
	Text  template.HTML
}

var (
	tocHeadingRe = regexp.MustCompile(`(?s)<h([23]) id="([^"]+)"[^>]*>(.*?)</h[23]>`)
	tocTagRe     = regexp.MustCompile(`<[^>]*>`)
)

const tocMin = 4

// autoTOC は見出しが多いページの目次を作る。本文に ::toc があるときは作らない
func autoTOC(h template.HTML) []tocItem {
	if strings.Contains(string(h), `class="k-toc"`) {
		return nil
	}
	var out []tocItem
	for _, m := range tocHeadingRe.FindAllStringSubmatch(string(h), -1) {
		// 無害化した HTML からタグだけを除くので、残りはエスケープ済みの文字
		out = append(out, tocItem{Level: int(m[1][0] - '0'), ID: html.UnescapeString(m[2]), Text: template.HTML(tocTagRe.ReplaceAllString(m[3], ""))})
	}
	if len(out) < tocMin {
		return nil
	}
	return out
}
