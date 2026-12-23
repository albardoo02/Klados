package wiki

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/albardoo02/klados/internal/db"
)

func newService(t *testing.T) *Service {
	t.Helper()
	dir := t.TempDir()
	d, err := db.Open(filepath.Join(dir, "klados.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	s := New(d, filepath.Join(dir, "media"))
	clock := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	s.now = func() time.Time { clock = clock.Add(time.Second); return clock }
	return s
}

func save(t *testing.T, s *Service, slug, source string) *SaveResult {
	t.Helper()
	res, err := s.Save(context.Background(), SaveInput{Slug: slug, Source: source, UserName: "test"})
	if err != nil {
		t.Fatalf("save %s: %v", slug, err)
	}
	return res
}

func TestSaveCreatesRevisionsAndSkipsNoop(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	r1 := save(t, s, "  遊び方 / はじめに ", "---\ntitle: はじめに\ncategories: [入門, 案内]\n---\n\n本文\n")
	if r1.Page.Slug != "遊び方/はじめに" || r1.Page.Title != "はじめに" || fmt.Sprint(r1.Page.Categories) != "[入門 案内]" {
		t.Fatalf("page = %+v", r1.Page)
	}
	if r := save(t, s, "遊び方 / はじめに", r1.Page.Source); r.Changed {
		t.Error("saving the same source must not create a revision")
	}
	r2 := save(t, s, "遊び方/はじめに", "本文を変えた\n")
	if r2.Page.Title != "はじめに" {
		t.Errorf("title = %q", r2.Page.Title)
	}
	hist, err := s.History(ctx, r1.Page.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(hist) != 2 || hist[0].ID != r2.Page.RevisionID || hist[1].Delta != hist[1].Size {
		t.Errorf("history = %+v", hist)
	}
	if _, err := s.Save(ctx, SaveInput{Slug: "遊び方/はじめに", Source: "x", BaseRevision: r1.Page.RevisionID}); !errors.Is(err, ErrConflict) {
		t.Errorf("want conflict, got %v", err)
	}
	if _, err := s.Save(ctx, SaveInput{Slug: "../x", Source: "x"}); !errors.Is(err, ErrBadSlug) {
		t.Errorf("want bad slug, got %v", err)
	}
}

func TestLinksTurnBlueAndBacklinks(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	save(t, s, "トップ", "[[ルール]] と [[Category:入門]]\n")
	p, _ := s.Page(ctx, "トップ")
	if !strings.Contains(string(p.HTML), "wikilink-new") {
		t.Fatalf("link to a missing page must be red: %s", p.HTML)
	}
	wanted, _ := s.WantedPages(ctx)
	if len(wanted) != 1 || wanted[0].Name != "ルール" {
		t.Errorf("wanted = %+v", wanted)
	}
	save(t, s, "ルール", "守ること\n")
	p, _ = s.Page(ctx, "トップ")
	if strings.Contains(string(p.HTML), "wikilink-new") {
		t.Errorf("link must turn blue after the page is created: %s", p.HTML)
	}
	back, err := s.Backlinks(ctx, "ルール", false)
	if err != nil || len(back) != 1 || back[0].Slug != "トップ" {
		t.Errorf("backlinks = %+v, %v", back, err)
	}
	if err := s.Delete(ctx, "ルール", nil); err != nil {
		t.Fatal(err)
	}
	p, _ = s.Page(ctx, "トップ")
	if !strings.Contains(string(p.HTML), "wikilink-new") {
		t.Errorf("link must turn red after the page is deleted: %s", p.HTML)
	}
}

func TestMoveLeavesRedirect(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	orig := save(t, s, "旧名", "中身\n")
	save(t, s, "参照元", "[[新名]]\n")
	if err := s.Move(ctx, "旧名", "新名", nil, "整理"); err != nil {
		t.Fatal(err)
	}
	moved, err := s.Page(ctx, "新名")
	if err != nil || moved.ID != orig.Page.ID {
		t.Fatalf("moved = %+v, %v", moved, err)
	}
	old, err := s.Page(ctx, "旧名")
	if err != nil || old.RedirectTo != "新名" {
		t.Fatalf("redirect = %+v, %v", old, err)
	}
	ref, _ := s.Page(ctx, "参照元")
	if strings.Contains(string(ref.HTML), "wikilink-new") {
		t.Errorf("link to the new name must be blue: %s", ref.HTML)
	}
	if err := s.Move(ctx, "新名", "参照元", nil, ""); !errors.Is(err, ErrExists) {
		t.Errorf("want exists, got %v", err)
	}
}

func TestCategoriesAndSearch(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	save(t, s, "参加方法", "---\ncategories: [入門]\nposition: 2\n---\nサーバーに参加する手順です。\n")
	save(t, s, "ルール", "---\ncategories: [入門]\nposition: 1\n---\n荒らしは禁止。\n")
	save(t, s, "下書き", "---\ndraft: true\ncategories: [入門]\n---\n参加する前の秘密\n")

	members, _ := s.CategoryMembers(ctx, "入門", false)
	if len(members) != 2 || members[0].Slug != "ルール" {
		t.Errorf("members = %+v", members)
	}
	cats, _ := s.Categories(ctx)
	if len(cats) != 1 || cats[0].Count != 2 {
		t.Errorf("categories = %+v", cats)
	}

	hits, err := s.Search(ctx, "参加する", false, 10)
	if err != nil || len(hits) != 1 || hits[0].Slug != "参加方法" || !strings.Contains(hits[0].Snippet, "参加する") {
		t.Errorf("search = %+v, %v", hits, err)
	}
	if hits, _ := s.Search(ctx, "参加する", true, 10); len(hits) != 2 {
		t.Errorf("drafts must be searchable for editors: %+v", hits)
	}
	// 2 文字以下は部分一致で探す
	if hits, err := s.Search(ctx, "荒ら", false, 10); err != nil || len(hits) != 1 || hits[0].Slug != "ルール" {
		t.Errorf("short search = %+v, %v", hits, err)
	}
	if hits, err := s.Search(ctx, `"); DROP`, false, 10); err != nil || len(hits) != 0 {
		t.Errorf("quoted search = %+v, %v", hits, err)
	}
}

func TestDiff(t *testing.T) {
	old := "a\nb\nc\nd\ne\nf\ng\nh\ni\nj\n"
	neu := "a\nb\nc\nd\ne\nF\ng\nh\ni\nj\nk\n"
	var got []string
	for _, l := range Diff(old, neu) {
		if l.Op == Skip {
			got = append(got, fmt.Sprintf("~%d", l.Skipped))
		} else {
			got = append(got, string(l.Op)+l.Text)
		}
	}
	if strings.Join(got, " ") != "~2 =c =d =e -f +F =g =h =i =j +k" {
		t.Errorf("diff = %v", got)
	}
}

func TestAuth(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	if _, err := s.CreateUser(ctx, "admin", "short", RoleAdmin); !errors.Is(err, ErrWeakPass) {
		t.Errorf("want weak password, got %v", err)
	}
	if _, err := s.CreateUser(ctx, "admin", "correct horse battery", RoleAdmin); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateUser(ctx, "ADMIN", "correct horse battery", RoleEditor); !errors.Is(err, ErrUserExists) {
		t.Errorf("names must be unique ignoring case, got %v", err)
	}
	if _, _, err := s.Login(ctx, "admin", "wrong password!!"); !errors.Is(err, ErrBadLogin) {
		t.Errorf("want bad login, got %v", err)
	}
	if _, _, err := s.Login(ctx, "nobody", "whatever12345"); !errors.Is(err, ErrBadLogin) {
		t.Errorf("want bad login, got %v", err)
	}
	token, u, err := s.Login(ctx, "admin", "correct horse battery")
	if err != nil || !u.IsAdmin() {
		t.Fatalf("login = %+v, %v", u, err)
	}
	if got, _ := s.SessionUser(ctx, token); got == nil || got.Name != "admin" {
		t.Errorf("session user = %+v", got)
	}
	if got, _ := s.SessionUser(ctx, token+"x"); got != nil {
		t.Error("a wrong token must not log in")
	}
	if err := s.SetPassword(ctx, "admin", "another long password"); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.SessionUser(ctx, token); got != nil {
		t.Error("changing the password must end existing sessions")
	}
}

var png1x1 = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00\x1f\x15\xc4\x89\x00\x00\x00\rIDATx\x9cc\xf8\x0f\x00\x00\x01\x01\x00\x05\x18\xd8N\x00\x00\x00\x00IEND\xaeB`\x82")

func TestMedia(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	m, err := s.SaveMedia(ctx, "../サーバー室.jpg", bytes.NewReader(png1x1), nil)
	if err != nil {
		t.Fatal(err)
	}
	if m.Name != "サーバー室.jpg.png" || m.MIME != "image/png" {
		t.Errorf("media = %+v", m)
	}
	if _, err := s.SaveMedia(ctx, "x.svg", strings.NewReader(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`), nil); !errors.Is(err, ErrMediaType) {
		t.Errorf("svg must be refused, got %v", err)
	}
	if _, err := s.SaveMedia(ctx, "サーバー室.jpg.png", bytes.NewReader(png1x1), nil); err == nil {
		t.Error("duplicate names must be refused")
	}
	f, got, err := s.OpenMedia(ctx, m.Name)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	if got.Size != int64(len(png1x1)) {
		t.Errorf("size = %d", got.Size)
	}
}

func TestLoadImportedDirectory(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	dir := t.TempDir()
	write := func(p, body string) {
		full := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("content/index.md", "---\ntitle: トップ\nslug: index\nupdated: \"2026-02-03T04:05:06Z\"\n---\n\n![](media/a.png) [[Skills/hoge]]\n")
	write("content/Skills/hoge.md", "---\ntitle: 技\nslug: Skills/hoge\n---\n\n::image[]{src=\"media/a.png\"}\n")
	write("media/a.png", string(png1x1))

	rep, err := s.Load(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Pages != 2 || rep.Media != 1 || len(rep.Skipped) != 0 {
		t.Fatalf("report = %+v", rep)
	}
	top, err := s.Page(ctx, "index")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(top.HTML), `src="/media/a.png"`) || strings.Contains(string(top.HTML), "wikilink-new") {
		t.Errorf("index html = %s", top.HTML)
	}
	if top.UpdatedAt.Year() != 2026 || top.UpdatedAt.Month() != 2 {
		t.Errorf("updated = %v", top.UpdatedAt)
	}
	// 2 回目は何も変わらない
	if rep, _ := s.Load(ctx, dir); rep.Pages != 0 {
		t.Errorf("reload = %+v", rep)
	}
}
