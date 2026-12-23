package server

import (
	"context"
	"encoding/json"
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/albardoo02/klados/internal/markup"
	"github.com/albardoo02/klados/internal/wiki"
)

// ---- ページの表示 ----

type viewData struct {
	Slug         string
	Page         *wiki.Page
	RedirectFrom string
	Backlinks    []wiki.PageRef
	Members      []wiki.PageRef
	Category     string
	Landing      bool   // layout: landing のページ
	Editor       string // 最後に編集した人
	TOC          []tocItem
}

// Exists はページがあるかを返す
func (d viewData) Exists() bool { return d.Page != nil }

func (s *Server) view(w http.ResponseWriter, r *http.Request) {
	slug, ok := s.slugParam(w, r, "/wiki/")
	if !ok {
		return
	}
	if s.isSite(r) {
		if short := shortPath(wiki.URL(slug)); !strings.HasPrefix(short, "/wiki/") {
			redirectKeepingQuery(w, r, short)
			return
		}
	}
	s.showPage(w, r, slug)
}

func redirectKeepingQuery(w http.ResponseWriter, r *http.Request, target string) {
	if r.URL.RawQuery != "" {
		target += "?" + r.URL.RawQuery
	}
	http.Redirect(w, r, target, http.StatusFound)
}

// showPage はページを表示する
func (s *Server) showPage(w http.ResponseWriter, r *http.Request, slug string) {
	ctx := r.Context()
	user := userFrom(r)
	d := viewData{Slug: slug}
	page, err := s.svc.Page(ctx, slug)
	if err != nil && !errors.Is(err, wiki.ErrNotFound) {
		s.fail(w, r, err)
		return
	}
	if page != nil && page.RedirectTo != "" && r.URL.Query().Get("redirect") != "no" {
		http.Redirect(w, r, s.pagePath(r, page.RedirectTo)+"?from="+url.QueryEscape(slug), http.StatusFound)
		return
	}
	if page != nil && !page.Public() && user == nil {
		page = nil
	}
	if page != nil {
		if page.HTML, err = s.svc.Expand(ctx, page.HTML); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	d.Page = page
	if from := r.URL.Query().Get("from"); from != "" {
		if f, err := wiki.NormalizeSlug(from); err == nil {
			d.RedirectFrom = f
		}
	}
	if name, isCat := wiki.IsCategory(slug); isCat {
		d.Category = name
		if d.Members, err = s.svc.CategoryMembers(ctx, name, user != nil); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	if page != nil {
		if rev, err := s.svc.Revision(ctx, page.RevisionID); err == nil && rev.UserName != wiki.ImportUser {
			d.Editor = rev.UserName
		}
		if d.Landing = page.Landing(); !d.Landing {
			d.TOC = autoTOC(page.HTML)
		}
		if d.Backlinks, err = s.svc.Backlinks(ctx, slug, user != nil); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	title := slug
	if page != nil {
		title = page.Title
	}
	status := http.StatusOK
	if page == nil && d.Category == "" {
		status = http.StatusNotFound
	}
	s.render(w, r, status, "view", title, d)
}

// shortURL は /ページ名 を受け取る。サイトならそのまま表示し、Wiki なら /wiki/ページ名 へ転送する
// （ほかの Wiki から移ってきたときに、貼られているリンクを切らさないため）
func (s *Server) shortURL(w http.ResponseWriter, r *http.Request) {
	slug, err := wiki.NormalizeSlug(r.PathValue("slug"))
	if err != nil {
		s.fail(w, r, wiki.ErrNotFound)
		return
	}
	if s.isSite(r) {
		if short := shortPath(wiki.URL(slug)); r.URL.Path != mustUnescape(short) {
			redirectKeepingQuery(w, r, short) // 空白を _ にそろえるなど、正規の URL へ
			return
		}
		s.showPage(w, r, slug)
		return
	}
	page, err := s.svc.Page(r.Context(), slug)
	if err == nil && !page.Public() && userFrom(r) == nil {
		err = wiki.ErrNotFound
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	http.Redirect(w, r, wiki.URL(slug), http.StatusFound)
}

// ---- 編集 ----

type editData struct {
	Slug         string
	Source       string
	Summary      string
	BaseRevision int64
	Exists       bool
	Message      string
	Error        string
	Issues       []markup.Issue
}

const newPageTemplate = "---\ntitle: %s\n---\n\n"

const newPostTemplate = `---
title: %s
type: post
draft: true  # この行を消して保存すると公開されます
# date: 2026-01-31 09:00  # 先頭の # を消すと、この日時に公開されます
categories: []
---

`

func (s *Server) editForm(w http.ResponseWriter, r *http.Request) {
	slug, ok := s.slugParam(w, r, "/edit/")
	if !ok {
		return
	}
	if err := s.svc.CanEdit(r.Context(), userFrom(r), slug); err != nil {
		s.fail(w, r, err)
		return
	}
	d := editData{Slug: slug}
	page, err := s.svc.Page(r.Context(), slug)
	switch {
	case err == nil:
		d.Source, d.BaseRevision, d.Exists = page.Source, page.RevisionID, true
	case errors.Is(err, wiki.ErrNotFound):
		d.Source = strings.Replace(newPageTemplate, "%s", yamlQuote(defaultTitle(slug)), 1)
	default:
		s.fail(w, r, err)
		return
	}
	if !d.Exists && r.URL.Query().Get("type") == wiki.TypePost {
		d.Source = strings.Replace(newPostTemplate, "%s", yamlQuote(defaultTitle(slug)), 1)
	}
	s.render(w, r, http.StatusOK, "edit", "編集: "+slug, d)
}

func (s *Server) editSave(w http.ResponseWriter, r *http.Request) {
	slug, ok := s.slugParam(w, r, "/edit/")
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		s.status(w, r, http.StatusBadRequest, "送信内容を読めません")
		return
	}
	base, _ := strconv.ParseInt(r.PostFormValue("base_revision"), 10, 64)
	d := editData{Slug: slug, Source: r.PostFormValue("source"), Summary: r.PostFormValue("summary"), BaseRevision: base, Exists: base != 0}
	res, err := s.svc.Save(r.Context(), wiki.SaveInput{
		Slug: slug, Source: d.Source, Summary: d.Summary, User: userFrom(r), BaseRevision: base,
	})
	switch {
	case errors.Is(err, wiki.ErrConflict):
		d.Error = "編集中に他の人がこのページを更新しました。最新の内容を別のタブで確認し、変更を反映してからもう一度保存してください。"
		if cur, err := s.svc.Page(r.Context(), slug); err == nil {
			d.BaseRevision = cur.RevisionID
		}
		s.render(w, r, http.StatusConflict, "edit", "編集: "+slug, d)
		return
	case err != nil:
		if errors.Is(err, wiki.ErrBadSlug) {
			s.fail(w, r, err)
			return
		}
		// 書いた内容を失わないよう、編集画面に戻して理由を出す
		d.Error = err.Error()
		code := http.StatusUnprocessableEntity
		if errors.Is(err, wiki.ErrForbidden) {
			code = http.StatusForbidden
		}
		s.render(w, r, code, "edit", "編集: "+slug, d)
		return
	}
	if len(res.Issues) > 0 && r.PostFormValue("from") != "blocks" { // ブロックの編集画面では、保存する前に見せている
		d.Source, d.BaseRevision, d.Exists, d.Summary = res.Page.Source, res.Page.RevisionID, true, ""
		d.Message = "保存しました。ただし、記法に確認が必要な箇所があります。"
		d.Issues = issuesView(res.Issues)
		s.render(w, r, http.StatusOK, "edit", "編集: "+slug, d)
		return
	}
	http.Redirect(w, r, s.pagePath(r, slug), http.StatusSeeOther)
}

func (s *Server) preview(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4<<20)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "送信内容を読めません", http.StatusBadRequest)
		return
	}
	html, issues := s.svc.Preview(r.Context(), r.PostFormValue("source"))
	var b strings.Builder
	if len(issues) > 0 {
		b.WriteString(`<ul class="issues">`)
		for _, is := range issuesView(issues) {
			b.WriteString("<li>" + strconv.Itoa(is.Line) + " 行目: " + template.HTMLEscapeString(is.Message) + "</li>")
		}
		b.WriteString("</ul>")
	}
	b.WriteString(`<div class="content">` + inertForms(string(html)) + `</div>`)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(b.String()))
}

// source は最新の版の本文を見せる。download=1 ならファイルとして渡す
func (s *Server) source(w http.ResponseWriter, r *http.Request) {
	slug, ok := s.slugParam(w, r, "/source/")
	if !ok {
		return
	}
	page, err := s.svc.Page(r.Context(), slug)
	if err == nil && !page.Public() && userFrom(r) == nil {
		err = wiki.ErrNotFound
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if r.URL.Query().Get("download") == "1" {
		name := strings.ReplaceAll(slug, "/", "_") + ".md"
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename*=UTF-8''`+url.PathEscape(name))
		_, _ = w.Write([]byte(page.Source))
		return
	}
	s.render(w, r, http.StatusOK, "source", "ソース: "+page.Title, page)
}

func (s *Server) random(w http.ResponseWriter, r *http.Request) {
	slug, err := s.svc.RandomPage(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, s.pagePath(r, slug), http.StatusFound)
}

// ---- 履歴と差分 ----

type historyData struct {
	Slug      string
	GitHubURL string // GitHub に記録しているとき、そのファイルの履歴
	Revisions []wiki.Revision
}

func (s *Server) history(w http.ResponseWriter, r *http.Request) {
	slug, ok := s.slugParam(w, r, "/history/")
	if !ok {
		return
	}
	page, err := s.svc.Page(r.Context(), slug)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !page.Public() && userFrom(r) == nil {
		s.fail(w, r, wiki.ErrNotFound)
		return
	}
	revs, err := s.svc.History(r.Context(), page.ID, 500)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	d := historyData{Slug: slug, Revisions: revs}
	if userFrom(r) != nil && page.Public() { // 非公開のリポジトリのこともあるので、ログインしている人だけに出す
		if cfg, err := s.svc.GitHub(r.Context()); err == nil && cfg.Ready() {
			d.GitHubURL = cfg.URL("commits", cfg.PagePath(slug))
		}
	}
	s.render(w, r, http.StatusOK, "history", "履歴: "+page.Title, d)
}

func (s *Server) revisionParam(w http.ResponseWriter, r *http.Request, key string) (*wiki.Revision, bool) {
	id, err := strconv.ParseInt(r.PathValue(key), 10, 64)
	if err != nil {
		s.fail(w, r, wiki.ErrNotFound)
		return nil, false
	}
	rev, err := s.svc.Revision(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return nil, false
	}
	// 下書きの履歴はログインしている人だけに見せる
	if userFrom(r) == nil {
		if p, err := s.svc.Page(r.Context(), rev.Slug); err != nil || !p.Public() {
			s.fail(w, r, wiki.ErrNotFound)
			return nil, false
		}
	}
	return rev, true
}

func (s *Server) revision(w http.ResponseWriter, r *http.Request) {
	rev, ok := s.revisionParam(w, r, "id")
	if !ok {
		return
	}
	page, err := s.svc.Page(r.Context(), rev.Slug)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "revision", "版 "+strconv.FormatInt(rev.ID, 10)+": "+rev.Title, revisionData{Revision: rev, Current: page.RevisionID})
}

type revisionData struct {
	*wiki.Revision
	Current int64 // 最新の版の番号
}

func (s *Server) revert(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	base, berr := strconv.ParseInt(r.PostFormValue("base_revision"), 10, 64)
	if err != nil || berr != nil || base <= 0 {
		s.status(w, r, http.StatusBadRequest, "送信内容を読めません")
		return
	}
	res, err := s.svc.Revert(r.Context(), id, base, userFrom(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	http.Redirect(w, r, s.pagePath(r, res.Page.Slug), http.StatusSeeOther)
}

type diffData struct {
	Old, New *wiki.Revision
	Lines    []wiki.DiffLine
}

func (s *Server) diff(w http.ResponseWriter, r *http.Request) {
	rev, ok := s.revisionParam(w, r, "id")
	if !ok {
		return
	}
	d := diffData{New: rev}
	prev, err := s.svc.PreviousRevision(r.Context(), rev)
	if err != nil && !errors.Is(err, wiki.ErrNotFound) {
		s.fail(w, r, err)
		return
	}
	old := ""
	if prev != nil {
		d.Old, old = prev, prev.Source
	}
	d.Lines = wiki.Diff(old, rev.Source)
	s.render(w, r, http.StatusOK, "diff", "差分: "+rev.Title, d)
}

// ---- 移動と削除 ----

type moveData struct {
	Slug  string
	To    string
	Error string
}

func (s *Server) moveForm(w http.ResponseWriter, r *http.Request) {
	slug, ok := s.slugParam(w, r, "/move/")
	if !ok {
		return
	}
	if _, err := s.svc.Page(r.Context(), slug); err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "move", "移動: "+slug, moveData{Slug: slug, To: slug})
}

func (s *Server) move(w http.ResponseWriter, r *http.Request) {
	slug, ok := s.slugParam(w, r, "/move/")
	if !ok {
		return
	}
	to := r.PostFormValue("to")
	err := s.svc.Move(r.Context(), slug, to, userFrom(r), r.PostFormValue("reason"))
	if err != nil {
		if errors.Is(err, wiki.ErrExists) || errors.Is(err, wiki.ErrBadSlug) {
			s.render(w, r, http.StatusUnprocessableEntity, "move", "移動: "+slug, moveData{Slug: slug, To: to, Error: err.Error()})
			return
		}
		s.fail(w, r, err)
		return
	}
	dst, _ := wiki.NormalizeSlug(to)
	http.Redirect(w, r, s.pagePath(r, dst), http.StatusSeeOther)
}

func (s *Server) delete(w http.ResponseWriter, r *http.Request) {
	slug, ok := s.slugParam(w, r, "/delete/")
	if !ok {
		return
	}
	if r.PostFormValue("confirm") != slug {
		s.status(w, r, http.StatusBadRequest, "確認のため、ページ名を正しく入力してください")
		return
	}
	if err := s.svc.Delete(r.Context(), slug, userFrom(r)); err != nil {
		s.fail(w, r, err)
		return
	}
	http.Redirect(w, r, "/special/trash", http.StatusSeeOther)
}

func (s *Server) trash(w http.ResponseWriter, r *http.Request) {
	items, err := s.svc.Trash(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "trash", "ゴミ箱", items)
}

func (s *Server) restore(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		s.fail(w, r, wiki.ErrNotFound)
		return
	}
	slug, err := s.svc.Restore(r.Context(), id, userFrom(r))
	if errors.Is(err, wiki.ErrExists) {
		s.status(w, r, http.StatusConflict, "同じ名前のページがすでにあります。先にそのページを移動してから、もう一度戻してください")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	http.Redirect(w, r, s.pagePath(r, slug), http.StatusSeeOther)
}

func (s *Server) purge(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		s.fail(w, r, wiki.ErrNotFound)
		return
	}
	if err := s.svc.Purge(r.Context(), id); err != nil {
		s.fail(w, r, err)
		return
	}
	http.Redirect(w, r, "/special/trash", http.StatusSeeOther)
}

// ---- 特別ページ ----

func (s *Server) recent(w http.ResponseWriter, r *http.Request) {
	revs, err := s.svc.Recent(r.Context(), 200)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "recent", "最近の更新", revs)
}

func (s *Server) all(w http.ResponseWriter, r *http.Request) {
	pages, err := s.svc.AllPages(r.Context(), userFrom(r) != nil)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "list", "すべてのページ", pages)
}

func (s *Server) categories(w http.ResponseWriter, r *http.Request) {
	cats, err := s.svc.Categories(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "categories", "カテゴリ", cats)
}

func (s *Server) wanted(w http.ResponseWriter, r *http.Request) {
	pages, err := s.svc.WantedPages(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "wanted", "まだ無いページ", pages)
}

type searchData struct {
	Query string
	Hits  []wiki.PageRef
	Exact string // 同じ名前のページがあればそのページ名
}

func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	d := searchData{Query: q}
	if q != "" {
		if slug, err := wiki.NormalizeSlug(q); err == nil {
			if p, err := s.svc.Page(r.Context(), slug); err == nil && (p.Public() || userFrom(r) != nil) {
				if r.URL.Query().Get("go") == "1" {
					http.Redirect(w, r, s.pagePath(r, slug), http.StatusFound)
					return
				}
				d.Exact = slug
			}
		}
		hits, err := s.svc.Search(r.Context(), q, userFrom(r) != nil, 100)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		d.Hits = hits
	}
	s.render(w, r, http.StatusOK, "search", "検索", d)
}

// ---- メディア ----

type mediaData struct {
	Items    []wiki.Media
	Uploaded string
	Error    string
}

func (s *Server) mediaList(w http.ResponseWriter, r *http.Request) {
	items, err := s.svc.MediaList(r.Context(), 2000)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if r.URL.Query().Get("format") == "json" { // 画像を選ぶ画面
		names := []string{}
		for _, m := range items {
			if strings.HasPrefix(m.MIME, "image/") {
				names = append(names, m.Name)
			}
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(names)
		return
	}
	s.render(w, r, http.StatusOK, "media", "メディア", mediaData{Items: items, Uploaded: r.URL.Query().Get("uploaded")})
}

func (s *Server) upload(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, wiki.MaxMediaSize+1<<20)
	asJSON := r.Header.Get("Accept") == "application/json" // 編集画面からの貼り付けとドロップ
	reply := func(code int, v map[string]string) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	fail := func(msg string) {
		if asJSON {
			reply(http.StatusUnprocessableEntity, map[string]string{"error": msg})
			return
		}
		items, _ := s.svc.MediaList(r.Context(), 500)
		s.render(w, r, http.StatusUnprocessableEntity, "media", "メディア", mediaData{Items: items, Error: msg})
	}
	file, hdr, err := r.FormFile("file")
	if err != nil {
		fail("ファイルを選んでください（20 MB まで）")
		return
	}
	defer file.Close()
	name := strings.TrimSpace(r.PostFormValue("name"))
	if name == "" {
		name = hdr.Filename
	}
	m, err := s.svc.SaveMedia(r.Context(), name, file, userFrom(r))
	if err != nil {
		fail(err.Error())
		return
	}
	if asJSON {
		reply(http.StatusOK, map[string]string{"name": m.Name})
		return
	}
	http.Redirect(w, r, "/special/media?uploaded="+url.QueryEscape(m.Name), http.StatusSeeOther)
}

type externalData struct {
	Hosts  []wiki.ExternalHost
	Host   string // 取り込んだサイト
	Report *wiki.FetchReport
}

func (s *Server) external(w http.ResponseWriter, r *http.Request) {
	s.renderExternal(w, r, externalData{})
}

func (s *Server) renderExternal(w http.ResponseWriter, r *http.Request, d externalData) {
	var err error
	if d.Hosts, err = s.svc.ExternalHosts(r.Context()); err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "external", "外部の画像", d)
}

func (s *Server) fetchExternal(w http.ResponseWriter, r *http.Request) {
	host := r.PostFormValue("host")
	// 応答の制限時間（2 分）より先に切り上げ、取り込めた分を保存して結果を見せる
	ctx, cancel := context.WithTimeout(r.Context(), 75*time.Second)
	defer cancel()
	rep, err := s.svc.FetchExternal(ctx, host, userFrom(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderExternal(w, r, externalData{Host: host, Report: rep})
}

func (s *Server) media(w http.ResponseWriter, r *http.Request) {
	f, m, err := s.svc.OpenMedia(r.Context(), r.PathValue("name"))
	if err != nil {
		if errors.Is(err, wiki.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		s.fail(w, r, err)
		return
	}
	defer f.Close()
	h := w.Header()
	h.Set("Content-Type", m.MIME)
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	scope := "public"
	if s.private(r) {
		scope = "private" // 途中のキャッシュ（CDN など）に残さない
	}
	h.Set("Cache-Control", scope+", max-age=86400")
	if !strings.HasPrefix(m.MIME, "image/") {
		h.Set("Content-Disposition", `attachment; filename*=UTF-8''`+url.PathEscape(m.Name))
	}
	http.ServeContent(w, r, "", m.CreatedAt, f)
}

// ---- ログイン ----

type loginData struct {
	Next      string
	Name      string
	Error     string
	Providers []AuthProvider
}

func safeNext(next string) string {
	if !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.HasPrefix(next, `/\`) {
		return "/"
	}
	return next
}

func (s *Server) loginForm(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, http.StatusOK, "login", "ログイン", loginData{Next: safeNext(r.URL.Query().Get("next")), Providers: s.providers(r.Context())})
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	d := loginData{Next: safeNext(r.PostFormValue("next")), Name: r.PostFormValue("name"), Providers: s.providers(r.Context())}
	if !s.limiter.allow(s.clientIP(r)) {
		d.Error = "ログインの試行が多すぎます。しばらく待ってからやり直してください。"
		s.render(w, r, http.StatusTooManyRequests, "login", "ログイン", d)
		return
	}
	token, _, err := s.svc.Login(r.Context(), d.Name, r.PostFormValue("password"))
	if err != nil {
		if !errors.Is(err, wiki.ErrBadLogin) {
			s.fail(w, r, err)
			return
		}
		d.Error = err.Error()
		s.render(w, r, http.StatusUnauthorized, "login", "ログイン", d)
		return
	}
	s.setSession(w, token)
	http.Redirect(w, r, d.Next, http.StatusSeeOther)
}

func (s *Server) setSession(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: token, Path: "/", HttpOnly: true, Secure: s.opts.SecureCookie,
		SameSite: http.SameSiteLaxMode, MaxAge: int(wiki.SessionTTL.Seconds()),
	})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		if err := s.svc.Logout(r.Context(), c.Value); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", HttpOnly: true, Secure: s.opts.SecureCookie, MaxAge: -1})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func defaultTitle(slug string) string {
	if i := strings.LastIndexByte(slug, '/'); i >= 0 {
		return slug[i+1:]
	}
	return slug
}

func yamlQuote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}
