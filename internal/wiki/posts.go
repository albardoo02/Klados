package wiki

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"html/template"
	"regexp"
	"strings"
	"time"

	"github.com/albardoo02/klados/internal/render"
)

// TypePost は記事のページの type（frontmatter の type: post）
const TypePost = "post"

// visible は、ログインしていない人にも見せるページの条件。
// 予約の時刻はデータベースの時計で比べるので、時刻が来れば何もしなくても公開される。
const visible = `(p.draft = 0 AND p.publish_at <= unixepoch())`

// Public はログインしていない人にも見えるページかを返す（下書きと、公開予約の時刻の前は false）
func (p *Page) Public() bool { return !p.Draft && !p.PublishAt.After(time.Now()) }

// Scheduled は公開予約の時刻を待っているページかを返す
func (p *Page) Scheduled() bool { return !p.Draft && p.PublishAt.After(time.Now()) }

// IsPost は記事かを返す
func (p *Page) IsPost() bool { return p.Type == TypePost }

// State は一覧に付ける「下書き」「予約」の印を返す。公開中なら空
func (p PageRef) State() string {
	switch {
	case p.Draft:
		return "下書き"
	case p.PublishAt.After(time.Now()):
		return "予約"
	}
	return ""
}

var errBadDate = errors.New("date は 2026-01-31 09:00 のように書いてください")

// parseDate は frontmatter の date を読む。時差の指定が無ければサーバーの時刻とみなす
func parseDate(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	for _, f := range []string{"2006-01-02 15:04:05", "2006-01-02 15:04", "2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02"} {
		if t, err := time.ParseInLocation(f, s, time.Local); err == nil {
			return t, nil
		}
	}
	return time.Time{}, errBadDate
}

func fromUnix(n int64) time.Time {
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(n, 0).UTC()
}

// publishAt は公開する時刻（UNIX 秒）を決める。普通のページで date が無ければ 0（いつでも公開）。
// 記事で date が無いときは、初めて公開した時刻を使い、その後の編集では変えない。
func publishAt(m meta, cur *Page, now time.Time) int64 {
	switch {
	case !m.Date.IsZero():
		return m.Date.Unix()
	case m.Type != TypePost:
		return 0
	case cur != nil && cur.IsPost() && cur.Public() && !cur.PublishAt.IsZero():
		return cur.PublishAt.Unix()
	}
	return now.Unix()
}

// Post は一覧に出す記事
type Post struct {
	PageRef
	Excerpt string // description か、本文の先頭（文字だけ）
}

// PostQuery は記事の探し方
type PostQuery struct {
	Category   string
	Limit      int
	Offset     int
	WithHidden bool // 下書きと予約も含める
}

const excerptLen = 120

// Posts は記事を新しい順に返す
func (s *Service) Posts(ctx context.Context, q PostQuery) ([]Post, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT p.slug, p.title, p.draft, p.publish_at, p.updated_at,
			CASE WHEN p.description <> '' THEN p.description ELSE COALESCE((SELECT substr(f.body, 1, ?) FROM pages_fts f WHERE f.rowid = p.id), '') END
		FROM pages p WHERE p.type = 'post' AND p.redirect_to IS NULL AND (`+visible+` OR ?)
			AND (? = '' OR EXISTS (SELECT 1 FROM page_categories c WHERE c.page_id = p.id AND c.name = ?))
		ORDER BY p.publish_at DESC, p.id DESC LIMIT ? OFFSET ?`,
		excerptLen+1, q.WithHidden, q.Category, q.Category, q.Limit, q.Offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Post
	for rows.Next() {
		var p Post
		var at int64
		var updated string
		if err := rows.Scan(&p.Slug, &p.Title, &p.Draft, &at, &updated, &p.Excerpt); err != nil {
			return nil, err
		}
		p.PublishAt, p.UpdatedAt = fromUnix(at), parseTime(updated)
		if r := []rune(p.Excerpt); len(r) > excerptLen {
			p.Excerpt = string(r[:excerptLen]) + "…"
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ---- ::posts ブロック ----

// 記事の一覧は、ほかのページの保存や予約の時刻で変わる。そのため保存時の HTML には目印だけを入れ、表示のたびに置き換える。
// 本文の HTML コメントは無害化で消えるので、利用者がこの目印を直接書くことはできない。
var postsMarkRe = regexp.MustCompile(`<!--klados:posts (\{[^\n]*?\})-->`)

type postsMark struct {
	Category string `json:"category,omitempty"`
	Limit    int    `json:"limit"`
}

var postsBlock = &render.Block{
	Name:  "posts",
	Title: "記事の一覧",
	Attrs: render.Schema{
		{Name: "category", Title: "カテゴリ（空ならすべて）", Kind: render.String},
		{Name: "limit", Title: "件数", Kind: render.Int, Min: 1, Max: 50, Default: "5"},
	},
	Render: func(c *render.Context) (template.HTML, error) {
		// encoding/json は < > を < のように書くので、コメントは途中で終わらない
		b, err := json.Marshal(postsMark{Category: strings.TrimSpace(c.Attrs["category"]), Limit: c.Attrs.Int("limit")})
		return template.HTML("<!--klados:posts " + string(b) + "-->"), err
	},
}

var postsTpl = template.Must(template.New("posts").Funcs(template.FuncMap{
	"pageURL": URL,
	"day":     func(t time.Time) string { return t.Local().Format("2006-01-02") },
}).Parse(`{{if .}}<ul class="k-posts">{{range .}}<li><time datetime="{{day .PublishAt}}">{{day .PublishAt}}</time> <a href="{{pageURL .Slug}}">{{.Title}}</a>{{if .Excerpt}}<p>{{.Excerpt}}</p>{{end}}</li>{{end}}</ul>{{else}}<p class="k-posts-empty">記事はまだありません。</p>{{end}}`))

// Expand は保存時の HTML に入っている目印を、いまの内容に置き換える。ページの HTML を見せるときは必ず通すこと
func (s *Service) Expand(ctx context.Context, h template.HTML) (template.HTML, error) {
	src := string(h)
	marks := postsMarkRe.FindAllStringSubmatchIndex(src, -1)
	if marks == nil {
		return h, nil
	}
	var b strings.Builder
	last := 0
	for _, m := range marks {
		b.WriteString(src[last:m[0]])
		last = m[1]
		var mark postsMark
		if err := json.Unmarshal([]byte(src[m[2]:m[3]]), &mark); err != nil {
			return "", err
		}
		posts, err := s.Posts(ctx, PostQuery{Category: mark.Category, Limit: mark.Limit})
		if err != nil {
			return "", err
		}
		var out bytes.Buffer
		if err := postsTpl.Execute(&out, posts); err != nil {
			return "", err
		}
		b.Write(out.Bytes())
	}
	b.WriteString(src[last:])
	return template.HTML(b.String()), nil
}
