package server

import (
	"encoding/csv"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/albardoo02/klados/internal/wiki"
)

type formResultData struct {
	Title    string
	Thanks   string
	Problems []string
	Back     string // 元のページの URL
}

const defaultThanks = "送信しました。ありがとうございます。"

// formPost はページのフォームから送られた内容を受け取る
func (s *Server) formPost(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 512<<10)
	if err := r.ParseForm(); err != nil {
		s.status(w, r, http.StatusBadRequest, "送信内容を読めません")
		return
	}
	def, page, err := s.svc.Form(r.Context(), r.PathValue("name"), r.PostFormValue("_v"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if r.PostFormValue("_website") != "" { // 人には見えない欄に書くのは、自動で送ってくるもの
		http.Redirect(w, r, "/forms/"+def.Name+"/thanks", http.StatusSeeOther)
		return
	}
	back := s.pagePath(r, page)
	if !s.formLimiter.allow(s.clientIP(r)) {
		s.render(w, r, http.StatusTooManyRequests, "form", def.Title, formResultData{Title: def.Title, Back: back, Problems: []string{"短い間に何度も送られています。しばらく待ってから、もう一度送ってください"}})
		return
	}
	problems, err := s.svc.Submit(r.Context(), def, page, func(k string) []string { return r.PostForm[k] })
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if len(problems) > 0 {
		s.render(w, r, http.StatusUnprocessableEntity, "form", def.Title, formResultData{Title: def.Title, Back: back, Problems: problems})
		return
	}
	if def.Redirect != "" {
		http.Redirect(w, r, def.Redirect, http.StatusSeeOther)
		return
	}
	// 読み込み直しても二重に送られないよう、別の URL へ移る
	http.Redirect(w, r, "/forms/"+def.Name+"/thanks?v="+url.QueryEscape(def.Hash()), http.StatusSeeOther)
}

func (s *Server) formThanks(w http.ResponseWriter, r *http.Request) {
	def, page, err := s.svc.Form(r.Context(), r.PathValue("name"), r.URL.Query().Get("v"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	d := formResultData{Title: def.Title, Thanks: def.Thanks, Back: s.pagePath(r, page)}
	if d.Thanks == "" {
		d.Thanks = defaultThanks
	}
	s.render(w, r, http.StatusOK, "form", def.Title, d)
}

var (
	previewFormRe = regexp.MustCompile(`<form( data-id="[^"]*")?[^>]*>`)
	inertReplacer = strings.NewReplacer("</form>", "</div>", ` name="f.`, ` disabled data-name="f.`, ` name="_`, ` disabled data-name="_`, `<button type="submit">`, `<button type="button">`, " required>", ">")
)

// inertForms は、編集画面の中に見せるフォームを動かないものにする。編集画面自身がフォームなので、
// そのまま入れると入れ子になって壊れ、見本の入力欄まで送られてしまう
func inertForms(h string) string {
	if !strings.Contains(h, `class="k-form"`) {
		return h
	}
	return inertReplacer.Replace(previewFormRe.ReplaceAllString(h, `<div$1 class="k-form">`))
}

// ---- 届いた内容 ----

const inboxPage = 50

type inboxData struct {
	Items      []wiki.Submission
	Forms      []string
	Form, View string // View は "" か done か all
	Prev, Next string
	HasHook    bool
}

func inboxQuery(r *http.Request) wiki.SubmissionQuery {
	q := r.URL.Query()
	return wiki.SubmissionQuery{Form: q.Get("form"), Done: q.Get("view") == "done", All: q.Get("view") == "all"}
}

func (s *Server) inbox(w http.ResponseWriter, r *http.Request) {
	q := inboxQuery(r)
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	page = min(max(page, 1), 100000)
	q.Limit, q.Offset = inboxPage+1, (page-1)*inboxPage
	d := inboxData{Form: q.Form, View: r.URL.Query().Get("view")}
	var err error
	if d.Items, err = s.svc.Submissions(r.Context(), q); err == nil {
		d.Forms, err = s.svc.FormNames(r.Context())
	}
	var hooks []wiki.Webhook
	if err == nil {
		hooks, err = s.svc.WebhooksFor(r.Context(), wiki.Event{Kind: "form", Form: q.Form})
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	d.HasHook = len(hooks) > 0
	link := func(n int) string {
		return "/special/inbox?" + url.Values{"form": {d.Form}, "view": {d.View}, "page": {strconv.Itoa(n)}}.Encode()
	}
	if len(d.Items) > inboxPage {
		d.Items, d.Next = d.Items[:inboxPage], link(page+1)
	}
	if page > 1 {
		d.Prev = link(page - 1)
	}
	s.render(w, r, http.StatusOK, "inbox", "届いた内容", d)
}

func (s *Server) inboxPost(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PostFormValue("id"), 10, 64)
	var err error
	switch r.PostFormValue("action") {
	case "done":
		err = s.svc.SetSubmissionDone(r.Context(), id, true)
	case "undone":
		err = s.svc.SetSubmissionDone(r.Context(), id, false)
	case "delete":
		err = s.svc.DeleteSubmission(r.Context(), id)
	default:
		s.status(w, r, http.StatusBadRequest, "知らない操作です")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	http.Redirect(w, r, "/special/inbox?"+url.Values{"form": {r.PostFormValue("form")}, "view": {r.PostFormValue("view")}}.Encode(), http.StatusSeeOther)
}

// inboxCSV は届いた内容を表計算ソフトで開ける形で渡す
func (s *Server) inboxCSV(w http.ResponseWriter, r *http.Request) {
	q := inboxQuery(r)
	q.Limit = 100000
	items, err := s.svc.Submissions(r.Context(), q)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var labels []string
	col := map[string]int{}
	for _, x := range items {
		for _, f := range x.Fields {
			if _, ok := col[f.Label]; !ok {
				col[f.Label] = len(labels)
				labels = append(labels, f.Label)
			}
		}
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="forms-`+time.Now().Format("20060102")+`.csv"`)
	_, _ = w.Write([]byte("\ufeff")) // Excel が文字コードを取り違えないようにする
	c := csv.NewWriter(w)
	_ = c.Write(append([]string{"日時", "フォーム", "対応済み"}, labels...))
	for _, x := range items {
		row := make([]string, 3+len(labels))
		row[0], row[1] = x.CreatedAt.Local().Format("2006-01-02 15:04:05"), x.Form
		if x.Done {
			row[2] = "はい"
		}
		for _, f := range x.Fields {
			row[3+col[f.Label]] = csvSafe(f.Value)
		}
		_ = c.Write(row)
	}
	c.Flush()
}

// csvSafe は、開いたときに式として実行されないようにする
func csvSafe(v string) string {
	if v != "" && strings.ContainsRune("=+-@\t\r", rune(v[0])) {
		return "'" + v
	}
	return v
}
