package wiki

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

func TestReplaceImage(t *testing.T) {
	const u = "https://x.example/a.png?b=1&c=2"
	in := "![図[1]](" + u + ") ![t](<" + u + "> \"題\") [link](" + u + ") " + u + "\n" +
		"::image[説明]{align=\"left\" src=\"" + u + "\"}\n<img alt='x' src=\"https://x.example/a.png?b=1&amp;c=2\">\n![別](" + u + "0)\n"
	want := "![図[1]](media/a%20$1.png) ![t](<media/a%20$1.png> \"題\") [link](" + u + ") " + u + "\n" +
		"::image[説明]{align=\"left\" src=\"media/a $1.png\"}\n<img alt='x' src=\"/media/a%20$1.png\">\n![別](" + u + "0)\n"
	if got := replaceImage(in, u, "a $1.png"); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

func TestIsPublicAddr(t *testing.T) {
	for a, want := range map[string]bool{
		"8.8.8.8": true, "2606:4700::1": true,
		"127.0.0.1": false, "10.0.0.1": false, "192.168.1.1": false, "172.16.0.1": false, "169.254.169.254": false,
		"100.100.100.100": false, "0.0.0.0": false, "::1": false, "fd00::1": false, "fe80::1": false,
		"::ffff:192.168.1.1": false, "64:ff9b::c0a8:101": false, "224.0.0.1": false, "255.255.255.255": false,
	} {
		if got := isPublicAddr(netip.MustParseAddr(a)); got != want {
			t.Errorf("isPublicAddr(%s) = %v", a, got)
		}
	}
}

func TestFetchExternal(t *testing.T) {
	const png = "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/a/pic.png", "/b/pic.png":
			w.Write([]byte(png + r.URL.Path))
		case "/page.png":
			w.Write([]byte("<html>"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	s := newService(t)
	ctx := context.Background()
	src := "![a](" + ts.URL + "/a/pic.png) ![b](" + ts.URL + "/b/pic.png)\n\n![html](" + ts.URL + "/page.png) ![無い](" + ts.URL + "/gone.png)\n"
	for _, slug := range []string{"p1", "p2"} {
		if _, err := s.Save(ctx, SaveInput{Slug: slug, Source: src, UserName: "t"}); err != nil {
			t.Fatal(err)
		}
	}
	host := strings.TrimPrefix(ts.URL, "http://")
	hosts, err := s.ExternalHosts(ctx)
	if err != nil || len(hosts) != 1 || hosts[0] != (ExternalHost{Host: host, Images: 4, Pages: 2}) {
		t.Fatalf("hosts = %+v %v", hosts, err)
	}

	// 家のネットワークの中（ここではループバック）には接続しない
	rep, err := s.FetchExternal(ctx, host, nil)
	if err != nil || rep.Images != 0 || len(rep.Failures) != 4 || rep.Failures[0].Reason != errPrivateAddr.Error() {
		t.Fatalf("private address: %+v %v", rep, err)
	}

	s.fetch = ts.Client()
	rep, err = s.FetchExternal(ctx, host, nil)
	if err != nil || rep.Images != 2 || rep.Pages != 2 || len(rep.Failures) != 2 {
		t.Fatalf("report = %+v %v", rep, err)
	}
	p, _ := s.Page(ctx, "p1")
	if !strings.HasPrefix(p.Source, "![a](media/pic.png) ![b](media/pic-") || !strings.Contains(p.Source, ts.URL+"/gone.png") {
		t.Errorf("source:\n%s", p.Source)
	}
	if rep, _ = s.FetchExternal(ctx, "other.example", nil); rep.Images != 0 {
		t.Errorf("other host: %+v", rep)
	}
	// もう一度同じ画像を使っても、増やさずに同じものを使う
	if _, err := s.Save(ctx, SaveInput{Slug: "p3", Source: "![a](" + ts.URL + "/a/pic.png)\n", UserName: "t"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.FetchExternal(ctx, host, nil); err != nil {
		t.Fatal(err)
	}
	if items, _ := s.MediaList(ctx, 10); len(items) != 2 {
		t.Errorf("media = %+v", items)
	}
}

func TestReplaceImageLinks(t *testing.T) {
	const u = "https://x.example/full.png"
	in := "[![図](media/s.png)](" + u + ") [原寸](" + u + ")\n::image[a]{src=\"media/s.png\" link=\"" + u + "\"}\n<a href=\"" + u + "\"><img src=\"/media/s.png\"></a>\n"
	want := "[![図](media/s.png)](media/full.png) [原寸](" + u + ")\n::image[a]{src=\"media/s.png\" link=\"/media/full.png\"}\n<a href=\"/media/full.png\"><img src=\"/media/s.png\"></a>\n"
	if got := replaceImage(in, u, "full.png"); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	s := newService(t)
	ctx := context.Background()
	if _, err := s.Save(ctx, SaveInput{Slug: "a", Source: in, UserName: "t"}); err != nil {
		t.Fatal(err)
	}
	hosts, _ := s.ExternalHosts(ctx)
	if len(hosts) != 1 || hosts[0].Images != 1 {
		t.Errorf("hosts = %+v", hosts)
	}
	if _, err := s.Save(ctx, SaveInput{Slug: "a", Source: want, UserName: "t"}); err != nil {
		t.Fatal(err)
	}
	if hosts, _ = s.ExternalHosts(ctx); len(hosts) != 0 {
		t.Errorf("hosts after replacing = %+v", hosts)
	}
}
