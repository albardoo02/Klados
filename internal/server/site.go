package server

import (
	"encoding/xml"
	"html/template"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/albardoo02/klados/internal/wiki"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// 「普通のサイト」としての見せ方。ページ・保存・編集は Wiki と同じで、
// 横並びのメニュー、短い URL（/about）、フッターを使い、履歴などは編集者だけに見せる。

// FooterPage はサイトのフッターに出すページ
const FooterPage = "Klados:Footer"

// reserved は画面に使う URL の先頭。同じ名前のページは、短くせずに /wiki/ を付けて表示する
var reserved = func() map[string]bool {
	m := map[string]bool{}
	for _, p := range strings.Fields("wiki edit blocks blocks-render source history revision diff move delete revert preview special media static auth account forms custom.css login logout feed.xml sitemap.xml robots.txt healthz favicon.ico") {
		m[p] = true
	}
	return m
}()

// shortPath はページの URL（/wiki/…）を、サイトのときの短い URL にする
func shortPath(u string) string {
	rest, ok := strings.CutPrefix(u, "/wiki/")
	if !ok {
		return u
	}
	if rest == FrontPage {
		return "/"
	}
	first, _, _ := strings.Cut(rest, "/")
	if i := strings.IndexAny(first, "?#"); i >= 0 {
		first = first[:i]
	}
	if name, err := url.PathUnescape(first); err != nil || reserved[name] || first == "" {
		return u
	}
	if tail, ok := strings.CutPrefix(rest, FrontPage); ok && (tail[0] == '#' || tail[0] == '?') {
		return "/" + tail
	}
	return "/" + rest
}

var pageLinkRe = regexp.MustCompile(`((?:href|content|data-url)="(?:https?://[^"/]+)?)(/wiki/[^"]*)"`)

// shortenLinks は出来上がった画面の中の、ページへのリンクを短い URL にする。
// 保存してある HTML は変えないので、サイトの種類はいつでも切り替えられる
func shortenLinks(page string) string {
	return pageLinkRe.ReplaceAllStringFunc(page, func(m string) string {
		sub := pageLinkRe.FindStringSubmatch(m)
		return sub[1] + shortPath(sub[2]) + `"`
	})
}

func (s *Server) isSite(r *http.Request) bool {
	st, err := s.svc.Settings(r.Context())
	return err == nil && st.IsSite()
}

// pagePath は、いまのサイトの種類でのページの URL を返す
func (s *Server) pagePath(r *http.Request, slug string) string {
	if s.isSite(r) {
		return shortPath(wiki.URL(slug))
	}
	return wiki.URL(slug)
}

// root は / を表示する
func (s *Server) root(w http.ResponseWriter, r *http.Request) {
	if !s.isSite(r) {
		http.Redirect(w, r, wiki.URL(FrontPage), http.StatusFound)
		return
	}
	s.showPage(w, r, FrontPage)
}

// members は、サイトのときはログインしている人だけに通す（履歴など、読む人には要らないもの）
func (s *Server) members(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if userFrom(r) == nil && s.isSite(r) {
			s.fail(w, r, wiki.ErrNotFound)
			return
		}
		h(w, r)
	}
}

// navTree はメニューのページの HTML を、横に並ぶメニューにする。
// 見出しの下の項目と、入れ子の項目は、押すと開く
func navTree(h template.HTML, current string) template.HTML {
	root := &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div}
	nodes, err := html.ParseFragment(strings.NewReader(string(h)), root)
	if err != nil {
		return ""
	}
	out := &html.Node{Type: html.ElementNode, Data: "ul", DataAtom: atom.Ul}
	var title *html.Node
	for _, n := range nodes {
		foldTree(n, current)
		switch {
		case n.Type != html.ElementNode:
		case n.DataAtom == atom.H1 || n.DataAtom == atom.H2 || n.DataAtom == atom.H3:
			title = n
		case n.DataAtom == atom.Ul && title != nil:
			li := &html.Node{Type: html.ElementNode, Data: "li", DataAtom: atom.Li}
			details := &html.Node{Type: html.ElementNode, Data: "details", DataAtom: atom.Details}
			summary := &html.Node{Type: html.ElementNode, Data: "summary", DataAtom: atom.Summary}
			for c := title.FirstChild; c != nil; c = title.FirstChild {
				title.RemoveChild(c)
				summary.AppendChild(c)
			}
			details.AppendChild(summary)
			details.AppendChild(n)
			li.AppendChild(details)
			out.AppendChild(li)
			title = nil
		case n.DataAtom == atom.Ul:
			for c := n.FirstChild; c != nil; c = n.FirstChild {
				n.RemoveChild(c)
				out.AppendChild(c)
			}
		}
	}
	closeAll(out)
	if out.FirstChild == nil {
		return ""
	}
	var b strings.Builder
	if err := html.Render(&b, out); err != nil {
		return ""
	}
	return template.HTML(b.String())
}

// closeAll は開いた状態の項目を閉じる（横のメニューでは、開いたままだと本文に重なる）
func closeAll(n *html.Node) {
	if n.Type == html.ElementNode && n.DataAtom == atom.Details {
		n.Attr = nil
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		closeAll(c)
	}
}

// ---- 検索エンジン向け ----

type sitemap struct {
	XMLName xml.Name     `xml:"urlset"`
	NS      string       `xml:"xmlns,attr"`
	URLs    []sitemapURL `xml:"url"`
}

type sitemapURL struct {
	Loc     string `xml:"loc"`
	LastMod string `xml:"lastmod"`
}

func (s *Server) sitemap(w http.ResponseWriter, r *http.Request) {
	pages, err := s.svc.AllPages(r.Context(), false)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	m := sitemap{NS: "http://www.sitemaps.org/schemas/sitemap/0.9"}
	base := s.baseURL(r)
	for _, p := range pages {
		if strings.HasPrefix(p.Slug, "Klados:") || len(m.URLs) >= 50000 {
			continue
		}
		m.URLs = append(m.URLs, sitemapURL{Loc: base + s.pagePath(r, p.Slug), LastMod: p.UpdatedAt.UTC().Format("2006-01-02")})
	}
	out, err := xml.Marshal(m)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	_, _ = w.Write([]byte(xml.Header))
	_, _ = w.Write(out)
}

func (s *Server) robots(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte("User-agent: *\nDisallow: /special/\nDisallow: /edit/\nDisallow: /blocks/\nDisallow: /history/\nDisallow: /revision/\nDisallow: /diff/\nDisallow: /source/\nDisallow: /login\n\nSitemap: " + s.baseURL(r) + "/sitemap.xml\n"))
}
