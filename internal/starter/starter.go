// Package starter は、サイトを始めるときのひな形を持つ。
package starter

import (
	"context"
	"embed"
	"errors"
	"io/fs"
	"path"
	"sort"
	"strings"

	"github.com/albardoo02/klados/internal/wiki"
)

//go:embed files
var files embed.FS

// Starter はひな形
type Starter struct {
	ID, Title, Description string
	Kind                   string // サイトの種類（wiki.Settings.Kind）
	Accent                 string
	Font                   string
}

// All は選べるひな形（画面に出す順）
var All = []Starter{
	{"shop", "お店・サービス", "表紙、メニューと料金、営業時間と場所、よくある質問", "site", "#c2571a", ""},
	{"portfolio", "作品集・自己紹介", "表紙、作品の一覧、プロフィール", "site", "#0f766e", ""},
	{"community", "コミュニティ・ゲームサーバー", "表紙、参加方法、ルール、お知らせ", "site", "#4f46e5", ""},
	{"blog", "ブログ・お知らせ", "新しい記事の一覧と、最初の記事", "site", "#2563eb", ""},
	{"wiki", "Wiki", "トップページ、書き方の案内、左メニュー", "", "", ""},
}

// Find は ID からひな形を探す
func Find(id string) (Starter, bool) {
	for _, s := range All {
		if s.ID == id {
			return s, true
		}
	}
	return Starter{}, false
}

// Result はひな形を入れた結果
type Result struct {
	Added   []string // 作ったページ
	Skipped []string // 同じ名前のページがすでにあったので、作らなかったもの
}

// Apply はひな形のページを作る。すでにあるページは書き換えない。
// サイトの種類はひな形に合わせ、色と書体は決めていないときだけ設定する
func Apply(ctx context.Context, svc *wiki.Service, s Starter, user *wiki.User) (*Result, error) {
	dir := path.Join("files", s.ID)
	entries, err := fs.ReadDir(files, dir)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	res := &Result{}
	for _, n := range names {
		slug := wiki.PageFromFile(strings.TrimSuffix(n, ".md"))
		if _, err := svc.Page(ctx, slug); err == nil {
			res.Skipped = append(res.Skipped, slug)
			continue
		} else if !errors.Is(err, wiki.ErrNotFound) {
			return nil, err
		}
		b, err := files.ReadFile(path.Join(dir, n))
		if err != nil {
			return nil, err
		}
		if _, err := svc.Save(ctx, wiki.SaveInput{Slug: slug, Source: string(b), Summary: "ひな形「" + s.Title + "」から作成", User: user, UserName: "klados"}); err != nil {
			return nil, err
		}
		res.Added = append(res.Added, slug)
	}
	st, err := svc.Settings(ctx)
	if err != nil {
		return nil, err
	}
	st.Kind = s.Kind
	if st.Accent == "" {
		st.Accent = s.Accent
	}
	if st.Font == "" {
		st.Font = s.Font
	}
	return res, svc.SaveSettings(ctx, st)
}
