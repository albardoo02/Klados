package wiki

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestPublishAt(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	save := func(src string, at time.Time) *Page {
		t.Helper()
		res, err := s.Save(ctx, SaveInput{Slug: "p", Source: src, UserName: "t", At: at})
		if err != nil {
			t.Fatal(err)
		}
		return res.Page
	}
	if p := save("---\ntype: post\ndraft: true\n---\na\n", t0); p.Public() {
		t.Error("draft is public")
	}
	// 下書きを書き始めた日ではなく、公開した日になる
	t1 := t0.Add(48 * time.Hour)
	if p := save("---\ntype: post\n---\na\n", t1); !p.PublishAt.Equal(t1) || !p.Public() {
		t.Errorf("publish = %v", p.PublishAt)
	}
	// その後の編集では変わらない
	if p := save("---\ntype: post\n---\nb\n", t1.Add(time.Hour)); !p.PublishAt.Equal(t1) {
		t.Errorf("publish after edit = %v", p.PublishAt)
	}
	// 予約を消したら、すぐに公開する
	if p := save("---\ntype: post\ndate: 2999-01-01\n---\nb\n", t1); !p.Scheduled() {
		t.Error("not scheduled")
	}
	t2 := t1.Add(2 * time.Hour)
	if p := save("---\ntype: post\n---\nb\n", t2); !p.PublishAt.Equal(t2) {
		t.Errorf("publish after unscheduling = %v", p.PublishAt)
	}
	// 普通のページでも予約できる
	if p := save("---\ndate: 2999-01-01 09:30\n---\nb\n", t2); !p.Scheduled() || p.PublishAt.Local().Format("2006-01-02 15:04") != "2999-01-01 09:30" {
		t.Errorf("page publish = %v", p.PublishAt)
	}
	if p := save("c\n", t2); !p.PublishAt.IsZero() || !p.Public() {
		t.Errorf("plain page = %+v", p)
	}
}

func TestParseDateUsesLocalTime(t *testing.T) {
	old := time.Local
	time.Local = time.FixedZone("JST", 9*3600)
	defer func() { time.Local = old }()
	for in, want := range map[string]string{
		"2026-01-31": "2026-01-30T15:00:00Z", "2026-01-31 09:00": "2026-01-31T00:00:00Z", "2026-01-31 09:00:30": "2026-01-31T00:00:30Z",
		"2026-01-31T09:00:00Z": "2026-01-31T09:00:00Z", "\"2026-01-31 09:00\"": "2026-01-31T00:00:00Z",
	} {
		m, err := parseMeta("---\ndate: " + in + "\n---\n")
		if err != nil || m.Date.UTC().Format(time.RFC3339) != want {
			t.Errorf("%s = %v %v", in, m.Date.UTC(), err)
		}
	}
}

func TestPostsMarkCannotBeForged(t *testing.T) {
	s := newService(t)
	html, _ := s.Preview(context.Background(), "<!--klados:posts {\"limit\":50}-->\n\na <!--klados:posts {\"limit\":50}--> b\n\n::posts{category=\"--><script>x</script>\"}\n")
	if strings.Count(string(html), "k-posts-empty") != 1 || strings.Contains(string(html), "<script") {
		t.Errorf("html:\n%s", html)
	}
}
