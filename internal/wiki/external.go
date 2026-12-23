package wiki

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"
)

// ExternalHost は、ページから直接表示している外部の画像をサイトごとに数えたもの
type ExternalHost struct {
	Host   string
	Images int // 画像の数（同じ URL は 1 つと数える）
	Pages  int // 使っているページの数
}

// FetchFailure は取り込めなかった画像
type FetchFailure struct {
	URL    string
	Reason string
}

// FetchReport は外部の画像を取り込んだ結果
type FetchReport struct {
	Images   int // 保存した画像の数
	Pages    int // 書き換えたページの数
	Failures []FetchFailure
}

var imgSrcRe = regexp.MustCompile(`<img\b[^>]*?\ssrc="(https?://[^"]+)"`)

// imgLinkRe は画像を囲むリンクのうち、行き先も画像のもの（縮小した画像から原寸を開くリンク）
var imgLinkRe = regexp.MustCompile(`(?i)<a\b[^>]*?\shref="(https?://[^"?#]+\.(?:png|jpe?g|gif|webp))"[^>]*>\s*<img\b`)

// externalImages は外部の画像の URL ごとに、使っているページを返す
func (s *Service) externalImages(ctx context.Context) (map[string][]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT slug, html FROM pages ORDER BY slug`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var slug, body string
		if err := rows.Scan(&slug, &body); err != nil {
			return nil, err
		}
		seen := map[string]bool{}
		for _, m := range append(imgSrcRe.FindAllStringSubmatch(body, -1), imgLinkRe.FindAllStringSubmatch(body, -1)...) {
			u := html.UnescapeString(m[1])
			if !seen[u] {
				seen[u] = true
				out[u] = append(out[u], slug)
			}
		}
	}
	return out, rows.Err()
}

func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Host)
}

// ExternalHosts は外部の画像があるサイトの一覧を返す
func (s *Service) ExternalHosts(ctx context.Context) ([]ExternalHost, error) {
	images, err := s.externalImages(ctx)
	if err != nil {
		return nil, err
	}
	count := map[string]int{}
	pages := map[string]map[string]bool{}
	for u, slugs := range images {
		h := hostOf(u)
		if h == "" {
			continue
		}
		count[h]++
		if pages[h] == nil {
			pages[h] = map[string]bool{}
		}
		for _, p := range slugs {
			pages[h][p] = true
		}
	}
	var out []ExternalHost
	for h, n := range count {
		out = append(out, ExternalHost{Host: h, Images: n, Pages: len(pages[h])})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Host < out[j].Host })
	return out, nil
}

// FetchExternal は host にある画像をメディアへ保存し、ページの画像をそちらへ差し替える。
// ctx が途中で終わったときは、それまでに保存した分だけを差し替える（もう一度呼べば続きから取り込む）。
func (s *Service) FetchExternal(ctx context.Context, host string, user *User) (*FetchReport, error) {
	images, err := s.externalImages(ctx)
	if err != nil {
		return nil, err
	}
	var urls []string
	for u := range images {
		if hostOf(u) == strings.ToLower(host) {
			urls = append(urls, u)
		}
	}
	sort.Strings(urls)
	rep := &FetchReport{}
	fail := func(u string, err error) {
		rep.Failures = append(rep.Failures, FetchFailure{URL: u, Reason: err.Error()})
	}
	saved := map[string]string{} // URL → メディアの名前
	byPage := map[string][]string{}
	for _, u := range urls {
		if ctx.Err() != nil {
			fail(u, errors.New("時間切れです。もう一度実行すると続きから取り込みます"))
			continue
		}
		name, err := s.fetchImage(ctx, u, user)
		if err != nil {
			fail(u, err)
			continue
		}
		saved[u] = name
		rep.Images++
		for _, slug := range images[u] {
			byPage[slug] = append(byPage[slug], u)
		}
	}

	save := context.WithoutCancel(ctx)
	for slug, list := range byPage {
		p, err := s.Page(save, slug)
		if err != nil {
			fail(slug, err)
			continue
		}
		source := p.Source
		for _, u := range list {
			next := replaceImage(source, u, saved[u])
			if next == source {
				fail(u, fmt.Errorf("保存しましたが、%s の本文で URL を見つけられず、差し替えられませんでした", slug))
			}
			source = next
		}
		res, err := s.Save(save, SaveInput{Slug: slug, Source: source, User: user, UserName: "klados",
			BaseRevision: p.RevisionID, Summary: host + " の画像を取り込み"})
		if err != nil {
			fail(slug, err)
			continue
		}
		if res.Changed {
			rep.Pages++
		}
	}
	return rep, nil
}

// replaceImage は本文の中で、画像か、画像を囲むリンクとして使われている URL だけを
// メディアに差し替える（文字のリンクや、文字として書かれた URL は変えない）
func replaceImage(source, rawURL, name string) string {
	escaped := "media/" + url.PathEscape(name)
	for _, u := range []string{rawURL, html.EscapeString(rawURL)} {
		q := regexp.QuoteMeta(u)
		for _, r := range []struct{ re, to string }{
			{`(!\[(?:[^\[\]\n]|\[[^\[\]\n]*\])*\]\(\s*<?)` + q + `([\s>)])`, escaped},
			{`(:image(?:\[[^\n]*?\])?\{[^}\n]*?\bsrc=")` + q + `(")`, "media/" + name},
			{`(<img\b[^>]*?\bsrc=["'])` + q + `(["'])`, "/" + escaped},
			{`(!\[(?:[^\[\]\n]|\[[^\[\]\n]*\])*\]\([^()\n]*\)\s*\]\(\s*<?)` + q + `([\s>)])`, escaped},
			{`(:image(?:\[[^\n]*?\])?\{[^}\n]*?\blink=")` + q + `(")`, "/" + escaped},
			{`(<a\b[^>]*?\bhref=["'])` + q + `(["'][^>]*>\s*<img\b)`, "/" + escaped},
		} {
			to := strings.ReplaceAll(r.to, "$", "$$")
			source = regexp.MustCompile(r.re).ReplaceAllString(source, "${1}"+to+"${2}")
		}
	}
	return source
}

// errPrivateAddr は公開されていないアドレスへの接続を断ったときのエラー
var errPrivateAddr = errors.New("公開されていないアドレスには接続しません")

// publicOnly は接続する直前に、名前を引いた後のアドレスを確かめる。
// ページに書かれた URL を使って、家や社内のネットワークの機器へ接続させられるのを防ぐ。
func publicOnly(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	if !isPublicAddr(ap.Addr()) {
		return errPrivateAddr
	}
	return nil
}

var reservedNets = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"), // CGNAT（Tailscale など）
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"), // IPv4 への変換
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("2001::/32"),
}

func isPublicAddr(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsGlobalUnicast() || a.IsPrivate() {
		return false
	}
	for _, n := range reservedNets {
		if n.Contains(a) {
			return false
		}
	}
	return true
}

func newFetchClient() *http.Client {
	d := &net.Dialer{Timeout: 10 * time.Second, Control: publicOnly}
	return &http.Client{
		Timeout: 30 * time.Second,
		// 環境変数のプロキシは使わない（接続先の確認をすり抜けるため）
		Transport: &http.Transport{DialContext: d.DialContext, TLSHandshakeTimeout: 10 * time.Second, ForceAttemptHTTP2: true},
		CheckRedirect: func(_ *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("転送が多すぎます")
			}
			return nil
		},
	}
}

func (s *Service) fetchImage(ctx context.Context, rawURL string, user *User) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Klados")
	req.Header.Set("Accept", "image/*")
	res, err := s.fetch.Do(req)
	if err != nil {
		if errors.Is(err, errPrivateAddr) {
			return "", errPrivateAddr
		}
		return "", fmt.Errorf("接続できません: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("相手のサイトが %d を返しました", res.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, MaxMediaSize+1))
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(http.DetectContentType(data), "image/") {
		return "", errors.New("画像ではありません")
	}

	base := "image"
	if b := path.Base(req.URL.Path); b != "/" && b != "." {
		base = strings.TrimLeft(b, ".")
	}
	name, err := MediaName(base)
	if err != nil || len(name) > 150 {
		name = "image"
	}
	if s.sameMedia(ctx, name, data) {
		return name, nil // 前に途中で終わったときなどに保存した、同じ画像
	}
	var one int
	if s.db.QueryRowContext(ctx, `SELECT 1 FROM media WHERE name = ?`, name).Scan(&one) == nil {
		sum := sha256.Sum256(data)
		ext := path.Ext(name)
		name = strings.TrimSuffix(name, ext) + "-" + hex.EncodeToString(sum[:4]) + ext
		if s.sameMedia(ctx, name, data) {
			return name, nil
		}
	}
	m, err := s.SaveMedia(ctx, name, bytes.NewReader(data), user)
	if err != nil {
		return "", err
	}
	return m.Name, nil
}

// sameMedia は name のメディアがあり、中身が data と同じかを返す
func (s *Service) sameMedia(ctx context.Context, name string, data []byte) bool {
	f, _, err := s.OpenMedia(ctx, name)
	if err != nil {
		return false
	}
	defer f.Close()
	old, err := io.ReadAll(f)
	return err == nil && bytes.Equal(old, data)
}
