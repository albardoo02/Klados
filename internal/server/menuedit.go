package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/albardoo02/klados/internal/markup"
	"github.com/albardoo02/klados/internal/wiki"
)

// 左メニューの編集画面。正本は Klados:Sidebar の Markdown のままで、
// 見出しと箇条書きだけでできているときに、項目の一覧として編集できるようにする。

type menuItem struct {
	Title  string `json:"title"`
	Target string `json:"target"` // ページ名か URL。空なら文字だけ（開閉する見出しに使う）
	Depth  int    `json:"depth"`
}

type menuSection struct {
	Title string     `json:"title"`
	Level int        `json:"level"`
	Items []menuItem `json:"items"`
}

const (
	maxMenuItems = 1000
	maxMenuDepth = 5
)

var (
	menuHeadRe = regexp.MustCompile(`^(#{1,3}) +(.+?)(?: +#+)? *$`)
	menuItemRe = regexp.MustCompile(`^( *)[-*+] +(.+?) *$`)
	menuWikiRe = regexp.MustCompile(`^\[\[([^\[\]|]+)(?:\|([^\[\]]+))?\]\]$`)
	menuLinkRe = regexp.MustCompile(`^\[((?:[^\[\]\\]|\\.)+)\]\(([^\s()<>]+)\)$`)
	urlLikeRe  = regexp.MustCompile(`^(?:https?://|mailto:|/|#)`)
	entityRe   = regexp.MustCompile(`&(#?[0-9A-Za-z]+;)`)
	leadRe     = regexp.MustCompile(`^(?:[-+=]|[0-9]+[.)])`)
)

// parseMenu は本文を項目の一覧にする。形が合わない行があれば ok は false。
// 形は合っていても意味が変わることがあるので、使う前に sameMenu で確かめること
func parseMenu(body string) (out []menuSection, ok bool) {
	var indents []int
	for _, line := range strings.Split(body, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if m := menuHeadRe.FindStringSubmatch(line); m != nil {
			out = append(out, menuSection{Title: menuUnescape(m[2]), Level: len(m[1])})
			indents = nil
			continue
		}
		m := menuItemRe.FindStringSubmatch(line)
		if m == nil {
			return nil, false
		}
		n := len(m[1])
		for len(indents) > 0 && n < indents[len(indents)-1]+2 { // 「- 」の幅だけ下がっていなければ、中には入らない
			indents = indents[:len(indents)-1]
		}
		it := menuItem{Depth: len(indents)}
		indents = append(indents, n)
		if w := menuWikiRe.FindStringSubmatch(m[2]); w != nil {
			it.Target, it.Title = strings.TrimSpace(w[1]), strings.TrimSpace(w[2])
			if it.Title == "" {
				it.Title = it.Target
			}
		} else if l := menuLinkRe.FindStringSubmatch(m[2]); l != nil {
			it.Title, it.Target = menuUnescape(l[1]), l[2]
		} else {
			it.Title = menuUnescape(m[2])
		}
		if len(out) == 0 {
			out = append(out, menuSection{Level: 2})
		}
		s := &out[len(out)-1]
		s.Items = append(s.Items, it)
	}
	return out, true
}

func menuUnescape(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) && s[i+1] < utf8.RuneSelf && (unicode.IsPunct(rune(s[i+1])) || unicode.IsSymbol(rune(s[i+1]))) {
			i++
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

var menuEscaper = strings.NewReplacer(`\`, `\\`, "`", "\\`", `*`, `\*`, `_`, `\_`, `[`, `\[`, `]`, `\]`, `<`, `\<`, `>`, `\>`, `~`, `\~`, `#`, `\#`, `==`, `\=\=`)

func menuEscape(s string) string {
	s = entityRe.ReplaceAllString(menuEscaper.Replace(s), `\&$1`)
	if m := leadRe.FindString(s); m != "" {
		s = m[:len(m)-1] + `\` + s[len(m)-1:]
	}
	return s
}

// writeMenu は項目の一覧を Markdown にする。直してもらう必要があれば理由を返す
func writeMenu(secs []menuSection) (string, error) {
	var b strings.Builder
	total := 0
	for i, s := range secs {
		s.Title = strings.Join(strings.Fields(s.Title), " ")
		if s.Title == "" && (i > 0 || len(s.Items) == 0) {
			return "", wiki.SettingsError("名前の無いセクションがあります")
		}
		if s.Title != "" {
			level := s.Level
			if level < 1 || level > 3 {
				level = 2
			}
			b.WriteString(strings.Repeat("#", level) + " " + menuEscape(s.Title) + "\n\n")
		}
		depth := -1
		for _, it := range s.Items {
			total++
			line, err := menuLine(it)
			if err != nil {
				return "", err
			}
			depth = max(0, min(it.Depth, depth+1, maxMenuDepth))
			b.WriteString(strings.Repeat("  ", depth) + "- " + line + "\n")
		}
		if len(s.Items) > 0 {
			b.WriteString("\n")
		}
	}
	if total > maxMenuItems {
		return "", wiki.SettingsError("項目が多すぎます（1000 個まで）")
	}
	return strings.TrimRight(b.String(), "\n") + "\n", nil
}

func menuLine(it menuItem) (string, error) {
	title, target := strings.Join(strings.Fields(it.Title), " "), strings.TrimSpace(it.Target)
	if title == "" {
		if title = target; title == "" {
			return "", wiki.SettingsError("名前の無い項目があります")
		}
	}
	if utf8.RuneCountInString(title) > 200 || len(target) > 2000 {
		return "", wiki.SettingsError("「" + cut(title, 30) + "」の名前かリンク先が長すぎます")
	}
	if target == "" {
		return menuEscape(title), nil
	}
	if urlLikeRe.MatchString(target) {
		if u, err := url.Parse(target); err != nil || strings.HasPrefix(target, "http") && u.Host == "" {
			return "", wiki.SettingsError("「" + title + "」のリンク先が正しい URL ではありません")
		}
		target = strings.NewReplacer(" ", "%20", "(", "%28", ")", "%29", "<", "%3C", ">", "%3E").Replace(target)
		return "[" + menuEscape(title) + "](" + target + ")", nil
	}
	page, frag, _ := strings.Cut(target, "#")
	slug, err := wiki.NormalizeSlug(page)
	if err != nil || strings.ContainsAny(frag, "[]|") {
		return "", wiki.SettingsError("「" + title + "」のリンク先「" + target + "」は、ページ名に使えない文字を含んでいます。外部のサイトなら https:// から書いてください")
	}
	if frag != "" {
		slug += "#" + frag
	}
	switch {
	case title == slug:
		return "[[" + slug + "]]", nil
	case strings.ContainsAny(title, "[]|"):
		return "[" + menuEscape(title) + "](" + wiki.URL(slug) + ")", nil
	}
	return "[[" + slug + "|" + title + "]]", nil
}

var (
	menuGapRe  = regexp.MustCompile(`>\s+|\s+<`)
	menuParaRe = regexp.MustCompile(`</?p>`)
)

// sameMenu は 2 つの本文が同じメニューとして表示されるかを返す
func (s *Server) sameMenu(r *http.Request, a, b string) bool {
	norm := func(src string) string {
		h, _ := s.svc.Preview(r.Context(), src)
		return menuGapRe.ReplaceAllStringFunc(menuParaRe.ReplaceAllString(string(h), ""), strings.TrimSpace)
	}
	return norm(a) == norm(b)
}

type menuData struct {
	Sections []menuSection
	Pages    []wiki.PageRef
	Base     int64
	Fallback bool // 画面では編集できない書き方が含まれている
	Error    string
	Saved    bool
}

const newMenuHead = "---\ntitle: 左メニュー\n---\n\n"

func (s *Server) menuForm(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.CanEdit(r.Context(), userFrom(r), SidebarPage); err != nil {
		s.fail(w, r, err)
		return
	}
	d := menuData{Saved: r.URL.Query().Get("saved") == "1", Sections: []menuSection{}}
	page, err := s.svc.Page(r.Context(), SidebarPage)
	if err != nil && !errors.Is(err, wiki.ErrNotFound) {
		s.fail(w, r, err)
		return
	}
	if page != nil {
		d.Base = page.RevisionID
		doc, _ := markup.Parse(page.Source)
		body, found := strings.CutPrefix(page.Source, doc.Frontmatter)
		secs, ok := parseMenu(body)
		if ok && found {
			again, err := writeMenu(secs)
			ok = err == nil && s.sameMenu(r, body, again)
		}
		if d.Fallback = !ok || !found; !d.Fallback && secs != nil {
			d.Sections = secs
		}
	}
	s.renderMenu(w, r, http.StatusOK, d)
}

func (s *Server) renderMenu(w http.ResponseWriter, r *http.Request, code int, d menuData) {
	var err error
	if d.Pages, err = s.svc.AllPages(r.Context(), true); err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, code, "menu", "左メニューの編集", d)
}

func (s *Server) menuSave(w http.ResponseWriter, r *http.Request) {
	var secs []menuSection
	if err := json.Unmarshal([]byte(r.PostFormValue("menu")), &secs); err != nil {
		s.status(w, r, http.StatusBadRequest, "送信内容を読めません")
		return
	}
	base, _ := strconv.ParseInt(r.PostFormValue("base_revision"), 10, 64)
	body, err := writeMenu(secs)
	if r.PostFormValue("action") == "preview" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err != nil {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(err.Error()))
			return
		}
		h, _ := s.svc.Preview(r.Context(), body)
		_, _ = w.Write([]byte(sidebarTree(h, "")))
		return
	}
	again := func(code int, msg string) {
		s.renderMenu(w, r, code, menuData{Sections: secs, Base: base, Error: msg})
	}
	if err != nil {
		again(http.StatusUnprocessableEntity, err.Error())
		return
	}
	page, err := s.svc.Page(r.Context(), SidebarPage)
	if err != nil && !errors.Is(err, wiki.ErrNotFound) {
		s.fail(w, r, err)
		return
	}
	head := newMenuHead
	if page != nil {
		if base != page.RevisionID {
			base = page.RevisionID
			again(http.StatusConflict, "編集中に、ほかの人が左メニューを変えました。このまま保存すると、その変更を上書きします。")
			return
		}
		doc, _ := markup.Parse(page.Source)
		head = doc.Frontmatter
	}
	if _, err := s.svc.Save(r.Context(), wiki.SaveInput{Slug: SidebarPage, Source: head + body, Summary: "左メニューを編集", User: userFrom(r), BaseRevision: base}); err != nil {
		if errors.Is(err, wiki.ErrConflict) {
			again(http.StatusConflict, "編集中に、ほかの人が左メニューを変えました。もう一度保存してください。")
			return
		}
		s.fail(w, r, err)
		return
	}
	http.Redirect(w, r, "/special/menu?saved=1", http.StatusSeeOther)
}
