package server

import (
	"encoding/xml"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/albardoo02/klados/internal/wiki"
)

const (
	postsPerPage = 20
	feedPosts    = 20
)

type postsData struct {
	Posts      []wiki.Post
	Category   string
	Prev, Next string // 前後のページの URL
}

func (s *Server) posts(w http.ResponseWriter, r *http.Request) {
	category := strings.TrimSpace(r.URL.Query().Get("category"))
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	page = min(max(page, 1), 100000)
	items, err := s.svc.Posts(r.Context(), wiki.PostQuery{
		Category: category, Limit: postsPerPage + 1, Offset: (page - 1) * postsPerPage, WithHidden: userFrom(r) != nil,
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	link := func(n int) string {
		q := url.Values{"page": {strconv.Itoa(n)}}
		if category != "" {
			q.Set("category", category)
		}
		return "/special/posts?" + q.Encode()
	}
	d := postsData{Posts: items, Category: category}
	if len(items) > postsPerPage {
		d.Posts, d.Next = items[:postsPerPage], link(page+1)
	}
	if page > 1 {
		d.Prev = link(page - 1)
	}
	title := "記事"
	if category != "" {
		title += ": " + category
	}
	s.render(w, r, http.StatusOK, "posts", title, d)
}

// newPost は記事の名前を受け取り、記事のひな形を入れた編集画面へ送る
func (s *Server) newPost(w http.ResponseWriter, r *http.Request) {
	slug, err := wiki.NormalizeSlug(r.URL.Query().Get("name"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	http.Redirect(w, r, actionURL("edit", slug)+"?type=post", http.StatusSeeOther)
}

// ---- RSS ----

type rssFeed struct {
	XMLName xml.Name   `xml:"rss"`
	Version string     `xml:"version,attr"`
	Atom    string     `xml:"xmlns:atom,attr"`
	Channel rssChannel `xml:"channel"`
}

type rssChannel struct {
	Title       string    `xml:"title"`
	Link        string    `xml:"link"`
	Description string    `xml:"description"`
	Self        rssSelf   `xml:"atom:link"`
	Items       []rssItem `xml:"item"`
}

type rssSelf struct {
	Href string `xml:"href,attr"`
	Rel  string `xml:"rel,attr"`
	Type string `xml:"type,attr"`
}

type rssItem struct {
	Title       string `xml:"title"`
	Link        string `xml:"link"`
	GUID        string `xml:"guid"`
	PubDate     string `xml:"pubDate"`
	Description string `xml:"description"`
}

func (s *Server) feed(w http.ResponseWriter, r *http.Request) {
	category := strings.TrimSpace(r.URL.Query().Get("category"))
	// ログインしていても公開中の記事だけにする（URL を配信サービスに登録して使うため）
	posts, err := s.svc.Posts(r.Context(), wiki.PostQuery{Category: category, Limit: feedPosts})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	base := s.baseURL(r)
	self, title := base+"/feed.xml", s.opts.SiteTitle
	if category != "" {
		self += "?" + url.Values{"category": {category}}.Encode()
		title += " - " + category
	}
	f := rssFeed{Version: "2.0", Atom: "http://www.w3.org/2005/Atom", Channel: rssChannel{
		Title: title, Link: base + "/", Description: title + " の記事",
		Self: rssSelf{Href: self, Rel: "self", Type: "application/rss+xml"},
	}}
	for _, p := range posts {
		link := base + s.pagePath(r, p.Slug)
		f.Channel.Items = append(f.Channel.Items, rssItem{
			Title: p.Title, Link: link, GUID: link, PubDate: p.PublishAt.Format(time.RFC1123Z), Description: p.Excerpt,
		})
	}
	out, err := xml.MarshalIndent(f, "", "  ")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/rss+xml; charset=utf-8")
	_, _ = w.Write([]byte(xml.Header))
	_, _ = w.Write(out)
}
