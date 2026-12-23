// Package ghsync は公開中のページを GitHub のリポジトリに記録する。
//
// Wiki が正本で、GitHub から取り込むことはしない。git コマンドは使わず、GitHub の API だけでコミットを作る。
package ghsync

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type api struct {
	http  *http.Client
	base  string
	repo  string
	token string
}

// apiError は GitHub が返した失敗
type apiError struct {
	Code    int
	Message string
}

func (e *apiError) Error() string {
	switch {
	case e.Code == http.StatusUnauthorized:
		return "トークンが正しくないか、期限が切れています（401）"
	case e.Code == http.StatusNotFound:
		return "リポジトリが見つからないか、トークンに権限がありません（404）"
	case e.Code == http.StatusTooManyRequests || e.Code == http.StatusForbidden && strings.Contains(strings.ToLower(e.Message), "rate limit"):
		return "GitHub の利用制限にかかりました。しばらくしてから自動で続きを送ります"
	case e.Code == http.StatusForbidden:
		return "トークンに書き込みの権限がありません（403）。Contents の Read and write が必要です"
	}
	return fmt.Sprintf("GitHub が %d を返しました: %s", e.Code, e.Message)
}

func isCode(err error, codes ...int) bool {
	var e *apiError
	if errors.As(err, &e) {
		for _, c := range codes {
			if e.Code == c {
				return true
			}
		}
	}
	return false
}

func (a *api) call(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, a.base+"/repos/"+a.repo+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+a.token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "Klados")
	res, err := a.http.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("GitHub に接続できません: %w", err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 64<<20))
	if err != nil {
		return fmt.Errorf("GitHub の応答を読めません: %w", err)
	}
	if res.StatusCode >= 300 {
		var m struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(b, &m)
		if r := []rune(m.Message); len(r) > 200 {
			m.Message = string(r[:200])
		}
		return &apiError{Code: res.StatusCode, Message: m.Message}
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(b, out)
}

type repoInfo struct {
	Private       bool   `json:"private"`
	DefaultBranch string `json:"default_branch"`
	Permissions   struct {
		Push bool `json:"push"`
	} `json:"permissions"`
}

func (a *api) info(ctx context.Context) (repoInfo, error) {
	var r repoInfo
	err := a.call(ctx, http.MethodGet, "", nil, &r)
	return r, err
}

type object struct {
	SHA string `json:"sha"`
}

func refPath(branch string) string {
	segs := strings.Split(branch, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return "/heads/" + strings.Join(segs, "/")
}

// head はブランチの先頭のコミットを返す。空のリポジトリなら最初のコミットを、ブランチが無ければブランチを作る
func (a *api) head(ctx context.Context, branch, defaultBranch string) (string, error) {
	get := func(b string) (string, error) {
		var r struct {
			Object object `json:"object"`
		}
		err := a.call(ctx, http.MethodGet, "/git/ref"+refPath(b), nil, &r)
		return r.Object.SHA, err
	}
	sha, err := get(branch)
	if !isCode(err, http.StatusNotFound, http.StatusConflict) {
		return sha, err
	}
	from, err := get(defaultBranch)
	if isCode(err, http.StatusNotFound, http.StatusConflict) { // 空のリポジトリには、ファイルを 1 つ置く方法でしか始められない
		readme := "# Wiki の記録\n\n[Klados](https://github.com/albardoo02/Klados) が自動で記録しています。正本は Wiki なので、ここでの変更は Wiki に反映されません。\n\n復元: `klados load -data ./data .`\n"
		var r struct {
			Commit object `json:"commit"`
		}
		if err := a.call(ctx, http.MethodPut, "/contents/README.md", map[string]any{"message": "最初のコミット", "content": base64.StdEncoding.EncodeToString([]byte(readme))}, &r); err != nil {
			return "", err
		}
		from = r.Commit.SHA
		if branch == defaultBranch {
			return from, nil
		}
	} else if err != nil {
		return "", err
	}
	return from, a.call(ctx, http.MethodPost, "/git/refs", map[string]string{"ref": "refs/heads/" + branch, "sha": from}, nil)
}

type treeEntry struct {
	Path    string  `json:"path"`
	Mode    string  `json:"mode"`
	Type    string  `json:"type"`
	SHA     *string `json:"sha,omitempty"`
	Content *string `json:"content,omitempty"`
	remove  bool
}

// MarshalJSON は、消すファイルのときに "sha": null を書く
func (t treeEntry) MarshalJSON() ([]byte, error) {
	type plain treeEntry
	if t.remove {
		return json.Marshal(map[string]any{"path": t.Path, "mode": t.Mode, "type": t.Type, "sha": nil})
	}
	return json.Marshal(plain(t))
}

// tree はコミットの木と、その中のファイルのハッシュを返す
func (a *api) tree(ctx context.Context, commit string) (string, map[string]string, error) {
	var c struct {
		Tree object `json:"tree"`
	}
	if err := a.call(ctx, http.MethodGet, "/git/commits/"+commit, nil, &c); err != nil {
		return "", nil, err
	}
	var t struct {
		Tree []struct {
			Path string `json:"path"`
			Type string `json:"type"`
			SHA  string `json:"sha"`
		} `json:"tree"`
		Truncated bool `json:"truncated"`
	}
	if err := a.call(ctx, http.MethodGet, "/git/trees/"+c.Tree.SHA+"?recursive=1", nil, &t); err != nil {
		return "", nil, err
	}
	if t.Truncated {
		return "", nil, errors.New("リポジトリのファイルが多すぎます。Wiki 専用のリポジトリを使ってください")
	}
	files := map[string]string{}
	for _, f := range t.Tree {
		if f.Type == "blob" {
			files[f.Path] = f.SHA
		}
	}
	return c.Tree.SHA, files, nil
}

func (a *api) blob(ctx context.Context, data []byte) (string, error) {
	var o object
	err := a.callInto(ctx, "/git/blobs", map[string]string{"encoding": "base64", "content": base64.StdEncoding.EncodeToString(data)}, &o)
	return o.SHA, err
}

func (a *api) callInto(ctx context.Context, path string, in any, o *object) error {
	return a.call(ctx, http.MethodPost, path, in, o)
}

type person struct {
	Name  string    `json:"name"`
	Email string    `json:"email"`
	Date  time.Time `json:"date"`
}

// commit は parent の次のコミットを作り、ブランチを進める。強制はしないので、
// その間にほかの人が push していたら 422 になる
func (a *api) commit(ctx context.Context, branch, parent, baseTree string, entries []treeEntry, message string, by person) (string, error) {
	var tree, c object
	if err := a.callInto(ctx, "/git/trees", map[string]any{"base_tree": baseTree, "tree": entries}, &tree); err != nil {
		return "", err
	}
	if tree.SHA == baseTree {
		return "", nil // 中身が変わらない
	}
	if err := a.callInto(ctx, "/git/commits", map[string]any{"message": message, "tree": tree.SHA, "parents": []string{parent}, "author": by}, &c); err != nil {
		return "", err
	}
	return c.SHA, a.call(ctx, http.MethodPatch, "/git/refs"+refPath(branch), map[string]any{"sha": c.SHA, "force": false}, nil)
}
