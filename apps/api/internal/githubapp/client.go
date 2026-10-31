// Package githubapp は GitHub App として GitHub API を呼び出す薄いクライアント。
//
// 長期トークンは一切保持しない。App の秘密鍵（環境変数）から短命な App JWT を作り、
// リポジトリ単位に絞った読み取り専用のインストールトークンをメモリ上でのみ扱う。
package githubapp

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Config は GitHub App の設定値
type Config struct {
	AppID         string
	AppSlug       string
	ClientID      string
	ClientSecret  string
	PrivateKeyPEM string
	WebhookSecret string
	APIBaseURL    string
	WebBaseURL    string
}

// Client は GitHub App クライアント。ゼロ値では Enabled() が false を返す。
type Client struct {
	cfg  Config
	key  *rsa.PrivateKey
	http *http.Client

	mu     sync.Mutex
	tokens map[string]cachedToken
}

type cachedToken struct {
	value     string
	expiresAt time.Time
}

// New は設定から Client を作る。必須項目が欠けている場合は無効なクライアントを返し、
// 秘密鍵が不正な場合のみエラーを返す。
func New(cfg Config) (*Client, error) {
	if cfg.APIBaseURL == "" {
		cfg.APIBaseURL = "https://api.github.com"
	}
	if cfg.WebBaseURL == "" {
		cfg.WebBaseURL = "https://github.com"
	}
	cfg.APIBaseURL = strings.TrimRight(cfg.APIBaseURL, "/")
	cfg.WebBaseURL = strings.TrimRight(cfg.WebBaseURL, "/")
	c := &Client{
		cfg:    cfg,
		http:   &http.Client{Timeout: 30 * time.Second},
		tokens: make(map[string]cachedToken),
	}
	if cfg.PrivateKeyPEM != "" {
		key, err := parsePrivateKey(cfg.PrivateKeyPEM)
		if err != nil {
			return c, err
		}
		c.key = key
	}
	return c, nil
}

// parsePrivateKey は PEM 文字列（\n エスケープまたは base64 も可）から RSA 秘密鍵を読み込む
func parsePrivateKey(raw string) (*rsa.PrivateKey, error) {
	text := strings.ReplaceAll(strings.TrimSpace(raw), `\n`, "\n")
	if !strings.Contains(text, "-----BEGIN") {
		decoded, err := base64.StdEncoding.DecodeString(text)
		if err != nil {
			return nil, errors.New("GITHUB_APP_PRIVATE_KEY is neither PEM nor base64")
		}
		text = string(decoded)
	}
	block, _ := pem.Decode([]byte(text))
	if block == nil {
		return nil, errors.New("GITHUB_APP_PRIVATE_KEY contains no PEM block")
	}
	if key, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return key, nil
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("GITHUB_APP_PRIVATE_KEY parse: %w", err)
	}
	key, ok := parsed.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("GITHUB_APP_PRIVATE_KEY is not an RSA key")
	}
	return key, nil
}

// Enabled はリポジトリ同期に必要な設定がすべて揃っているかを返す
func (c *Client) Enabled() bool {
	return c != nil && c.key != nil && c.cfg.AppID != "" && c.cfg.ClientID != "" &&
		c.cfg.ClientSecret != "" && c.cfg.WebhookSecret != ""
}

// WebBaseURL は github.com 相当のベース URL を返す
func (c *Client) WebBaseURL() string { return c.cfg.WebBaseURL }

// ClientSecret は App の Client Secret を返す（state 署名鍵の導出用）
func (c *Client) ClientSecret() string { return c.cfg.ClientSecret }

// InstallURL は App のインストール画面の URL を返す
func (c *Client) InstallURL() string {
	if c.cfg.AppSlug == "" {
		return ""
	}
	return fmt.Sprintf("%s/apps/%s/installations/new", c.cfg.WebBaseURL, url.PathEscape(c.cfg.AppSlug))
}

// AuthorizeURL はユーザー認可画面の URL を返す
func (c *Client) AuthorizeURL(state, redirectURI string) string {
	q := url.Values{}
	q.Set("client_id", c.cfg.ClientID)
	q.Set("state", state)
	if redirectURI != "" {
		q.Set("redirect_uri", redirectURI)
	}
	return c.cfg.WebBaseURL + "/login/oauth/authorize?" + q.Encode()
}

// VerifySignature は X-Hub-Signature-256 ヘッダーを定数時間で検証する
func (c *Client) VerifySignature(body []byte, header string) bool {
	return VerifySignature(c.cfg.WebhookSecret, body, header)
}

// VerifySignature は webhook 本文の HMAC-SHA256 署名を検証する
func VerifySignature(secret string, body []byte, header string) bool {
	if secret == "" || !strings.HasPrefix(header, "sha256=") {
		return false
	}
	got, err := hex.DecodeString(strings.TrimPrefix(header, "sha256="))
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return hmac.Equal(got, mac.Sum(nil))
}

// APIError は GitHub API のエラー応答
type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("GitHub API %d: %s", e.Status, e.Message)
}

// IsNotFound は対象が存在しないかアクセス権を失った場合に true を返す
func IsNotFound(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && (apiErr.Status == http.StatusNotFound || apiErr.Status == http.StatusForbidden)
}

func (c *Client) do(ctx context.Context, method, path, bearer string, body any, out any) error {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.cfg.APIBaseURL+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "Klados-Sync")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		var payload struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(raw, &payload)
		return &APIError{Status: resp.StatusCode, Message: payload.Message}
	}
	if out == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 256<<20)).Decode(out)
}

func (c *Client) appJWT() (string, error) {
	if c.key == nil {
		return "", errors.New("GitHub App private key is not configured")
	}
	now := time.Now()
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
		"iat": now.Add(-60 * time.Second).Unix(),
		"exp": now.Add(9 * time.Minute).Unix(),
		"iss": c.cfg.AppID,
	})
	return token.SignedString(c.key)
}

// InstallationToken はリポジトリ1つ・読み取り専用に絞ったインストールトークンを返す。
// トークンは失効の5分前までメモリにキャッシュされ、永続化されない。
func (c *Client) InstallationToken(ctx context.Context, installationID, repoID int64) (string, error) {
	return c.installationToken(ctx, installationID, repoID, "read")
}

// InstallationWriteToken はリポジトリ1つへの書き込み用トークンを返す。コミットする時だけ使う。
func (c *Client) InstallationWriteToken(ctx context.Context, installationID, repoID int64) (string, error) {
	return c.installationToken(ctx, installationID, repoID, "write")
}

func (c *Client) installationToken(ctx context.Context, installationID, repoID int64, contents string) (string, error) {
	cacheKey := fmt.Sprintf("%d/%d/%s", installationID, repoID, contents)
	c.mu.Lock()
	cached, ok := c.tokens[cacheKey]
	c.mu.Unlock()
	if ok && time.Now().Before(cached.expiresAt.Add(-5*time.Minute)) {
		return cached.value, nil
	}

	appToken, err := c.appJWT()
	if err != nil {
		return "", err
	}
	var out struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	err = c.do(ctx, http.MethodPost, fmt.Sprintf("/app/installations/%d/access_tokens", installationID), appToken, map[string]any{
		"repository_ids": []int64{repoID},
		"permissions":    map[string]string{"contents": contents, "metadata": "read"},
	}, &out)
	if err != nil {
		return "", err
	}
	c.mu.Lock()
	c.tokens[cacheKey] = cachedToken{value: out.Token, expiresAt: out.ExpiresAt}
	c.mu.Unlock()
	return out.Token, nil
}

// Repository は GitHub 上のリポジトリ情報
type Repository struct {
	ID            int64  `json:"id"`
	FullName      string `json:"full_name"`
	Private       bool   `json:"private"`
	DefaultBranch string `json:"default_branch"`
	HTMLURL       string `json:"html_url"`
}

// GetRepository はリポジトリ情報を ID で取得する（改名・移管に追従できる）
func (c *Client) GetRepository(ctx context.Context, token string, repoID int64) (*Repository, error) {
	var repo Repository
	if err := c.do(ctx, http.MethodGet, fmt.Sprintf("/repositories/%d", repoID), token, nil, &repo); err != nil {
		return nil, err
	}
	return &repo, nil
}

func repoPath(fullName string) string {
	parts := strings.SplitN(fullName, "/", 2)
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	return strings.Join(parts, "/")
}

// BranchHead はブランチ先頭のコミット SHA を返す
func (c *Client) BranchHead(ctx context.Context, token, fullName, branch string) (string, error) {
	head, _, err := c.Branch(ctx, token, fullName, branch)
	return head, err
}

// Branch はブランチ先頭のコミット SHA とそのツリー SHA を返す
func (c *Client) Branch(ctx context.Context, token, fullName, branch string) (commitSHA, treeSHA string, err error) {
	var out struct {
		Commit struct {
			SHA    string `json:"sha"`
			Commit struct {
				Tree struct {
					SHA string `json:"sha"`
				} `json:"tree"`
			} `json:"commit"`
		} `json:"commit"`
	}
	path := fmt.Sprintf("/repos/%s/branches/%s", repoPath(fullName), url.PathEscape(branch))
	if err := c.do(ctx, http.MethodGet, path, token, nil, &out); err != nil {
		return "", "", err
	}
	return out.Commit.SHA, out.Commit.Commit.Tree.SHA, nil
}

// FileSHA は ref 時点のファイルの blob SHA を返す。ファイルがなければ空文字を返す。
func (c *Client) FileSHA(ctx context.Context, token, fullName, filePath, ref string) (string, error) {
	segments := strings.Split(filePath, "/")
	for i, s := range segments {
		segments[i] = url.PathEscape(s)
	}
	var out struct {
		SHA string `json:"sha"`
	}
	path := fmt.Sprintf("/repos/%s/contents/%s?ref=%s", repoPath(fullName), strings.Join(segments, "/"), url.QueryEscape(ref))
	err := c.do(ctx, http.MethodGet, path, token, nil, &out)
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
		return "", nil
	}
	return out.SHA, err
}

// CommitAuthor はコミットの作者
type CommitAuthor struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

// TreeChange は1コミットに含めるファイルの変更。Content で内容を、SHA で既存の blob を指定する。
type TreeChange struct {
	Path    string
	Content string
	SHA     string
	Mode    string
	Type    string
	Delete  bool
}

// ErrNotFastForward はコミット作成中にブランチが進み、更新できなかったことを表す
var ErrNotFastForward = errors.New("branch moved during commit")

// CommitChanges は parent の上に変更を1コミットとして積み、ブランチを早送りする。
// force は使わないので、他の人のコミットを上書きすることはない。
func (c *Client) CommitChanges(ctx context.Context, token, fullName, branch, parent, baseTree, message string, author CommitAuthor, changes []TreeChange) (string, error) {
	tree := make([]map[string]any, 0, len(changes))
	for _, change := range changes {
		mode, kind := change.Mode, change.Type
		if mode == "" {
			mode = "100644"
		}
		if kind == "" {
			kind = "blob"
		}
		entry := map[string]any{"path": change.Path, "mode": mode, "type": kind}
		switch {
		case change.Delete:
			entry["sha"] = nil
		case change.SHA != "":
			entry["sha"] = change.SHA
		default:
			entry["content"] = change.Content
		}
		tree = append(tree, entry)
	}
	var newTree struct {
		SHA string `json:"sha"`
	}
	base := "/repos/" + repoPath(fullName) + "/git"
	if err := c.do(ctx, http.MethodPost, base+"/trees", token, map[string]any{"base_tree": baseTree, "tree": tree}, &newTree); err != nil {
		return "", err
	}
	var commit struct {
		SHA string `json:"sha"`
	}
	err := c.do(ctx, http.MethodPost, base+"/commits", token, map[string]any{
		"message": message,
		"tree":    newTree.SHA,
		"parents": []string{parent},
		"author":  author,
	}, &commit)
	if err != nil {
		return "", err
	}
	err = c.do(ctx, http.MethodPatch, base+"/refs/heads/"+url.PathEscape(branch), token, map[string]any{"sha": commit.SHA, "force": false}, nil)
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.Status == http.StatusUnprocessableEntity && strings.Contains(strings.ToLower(apiErr.Message), "fast forward") {
		return "", ErrNotFastForward
	}
	if err != nil {
		return "", err
	}
	return commit.SHA, nil
}

// TreeEntry は Git ツリーの1エントリ
type TreeEntry struct {
	Path string `json:"path"`
	Mode string `json:"mode"`
	Type string `json:"type"`
	SHA  string `json:"sha"`
	Size int64  `json:"size"`
}

// Tree はコミット配下の全ファイルを返す。truncated が true の場合は結果が不完全。
func (c *Client) Tree(ctx context.Context, token, fullName, commitSHA string) (entries []TreeEntry, truncated bool, err error) {
	var out struct {
		Tree      []TreeEntry `json:"tree"`
		Truncated bool        `json:"truncated"`
	}
	path := fmt.Sprintf("/repos/%s/git/trees/%s?recursive=1", repoPath(fullName), url.PathEscape(commitSHA))
	if err := c.do(ctx, http.MethodGet, path, token, nil, &out); err != nil {
		return nil, false, err
	}
	return out.Tree, out.Truncated, nil
}

// Blob は blob の内容をデコードして返す
func (c *Client) Blob(ctx context.Context, token, fullName, sha string) ([]byte, error) {
	var out struct {
		Content  string `json:"content"`
		Encoding string `json:"encoding"`
	}
	path := fmt.Sprintf("/repos/%s/git/blobs/%s", repoPath(fullName), url.PathEscape(sha))
	if err := c.do(ctx, http.MethodGet, path, token, nil, &out); err != nil {
		return nil, err
	}
	if out.Encoding == "base64" {
		return base64.StdEncoding.DecodeString(strings.ReplaceAll(out.Content, "\n", ""))
	}
	return []byte(out.Content), nil
}

// CompareRenames は2コミット間でリネームされたファイルを 新パス→旧パス で返す
func (c *Client) CompareRenames(ctx context.Context, token, fullName, base, head string) (map[string]string, error) {
	var out struct {
		Files []struct {
			Filename         string `json:"filename"`
			PreviousFilename string `json:"previous_filename"`
			Status           string `json:"status"`
		} `json:"files"`
	}
	path := fmt.Sprintf("/repos/%s/compare/%s...%s", repoPath(fullName), url.PathEscape(base), url.PathEscape(head))
	if err := c.do(ctx, http.MethodGet, path, token, nil, &out); err != nil {
		return nil, err
	}
	renames := make(map[string]string)
	for _, f := range out.Files {
		if f.Status == "renamed" && f.PreviousFilename != "" {
			renames[f.Filename] = f.PreviousFilename
		}
	}
	return renames, nil
}

// ExchangeCode はユーザー認可コードをトークンに交換する。
// 呼び出し側は権限確認にのみ使い、保存してはならない。
func (c *Client) ExchangeCode(ctx context.Context, code, redirectURI string) (string, error) {
	form := url.Values{}
	form.Set("client_id", c.cfg.ClientID)
	form.Set("client_secret", c.cfg.ClientSecret)
	form.Set("code", code)
	if redirectURI != "" {
		form.Set("redirect_uri", redirectURI)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.WebBaseURL+"/login/oauth/access_token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var out struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
		Description string `json:"error_description"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return "", err
	}
	if out.AccessToken == "" {
		return "", fmt.Errorf("GitHub OAuth: %s %s", out.Error, out.Description)
	}
	return out.AccessToken, nil
}

// AccessibleRepository はユーザーがアクセスできる、App インストール済みのリポジトリ
type AccessibleRepository struct {
	Repository
	InstallationID int64 `json:"installation_id"`
}

const maxListPages = 5

// ListAccessibleRepositories はユーザートークンから、この App 経由でアクセス可能なリポジトリを列挙する。
// /user/installations の結果はトークンのユーザー権限で絞られるため、他人のインストールは含まれない。
func (c *Client) ListAccessibleRepositories(ctx context.Context, userToken string) ([]AccessibleRepository, error) {
	var installs []int64
	for page := 1; page <= maxListPages; page++ {
		var out struct {
			Installations []struct {
				ID int64 `json:"id"`
			} `json:"installations"`
		}
		if err := c.do(ctx, http.MethodGet, "/user/installations?per_page=100&page="+strconv.Itoa(page), userToken, nil, &out); err != nil {
			return nil, err
		}
		for _, inst := range out.Installations {
			installs = append(installs, inst.ID)
		}
		if len(out.Installations) < 100 {
			break
		}
	}

	repos := make([]AccessibleRepository, 0)
	for _, id := range installs {
		for page := 1; page <= maxListPages; page++ {
			var out struct {
				Repositories []Repository `json:"repositories"`
			}
			path := fmt.Sprintf("/user/installations/%d/repositories?per_page=100&page=%d", id, page)
			if err := c.do(ctx, http.MethodGet, path, userToken, nil, &out); err != nil {
				return nil, err
			}
			for _, r := range out.Repositories {
				repos = append(repos, AccessibleRepository{Repository: r, InstallationID: id})
			}
			if len(out.Repositories) < 100 {
				break
			}
		}
	}
	return repos, nil
}
