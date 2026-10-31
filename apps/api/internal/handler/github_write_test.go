package handler

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/klados/api/internal/model"
)

// newWriteEnv は書き込みを許可した連携と、同期済みのリポジトリを用意する
func newWriteEnv(t *testing.T, files map[string]string) *syncEnv {
	e := newSyncEnv(t, false)
	e.db.Model(&model.GitHubConnection{}).Where("id = ?", e.conn.ID).Update("allow_write", true)
	e.gh.set(files)
	e.sync()
	return e
}

func (e *syncEnv) file(path string) string {
	e.gh.mu.Lock()
	defer e.gh.mu.Unlock()
	return string(e.gh.files[path])
}

func (e *syncEnv) hasFile(path string) bool {
	e.gh.mu.Lock()
	defer e.gh.mu.Unlock()
	_, ok := e.gh.files[path]
	return ok
}

func (e *syncEnv) lastCommit() fakeCommit {
	e.gh.mu.Lock()
	defer e.gh.mu.Unlock()
	if len(e.gh.commits) == 0 {
		return fakeCommit{}
	}
	return e.gh.commits[len(e.gh.commits)-1]
}

func (e *syncEnv) commitCount() int {
	e.gh.mu.Lock()
	defer e.gh.mu.Unlock()
	return len(e.gh.commits)
}

func (e *syncEnv) patchPage(id string, body map[string]any) *httptest.ResponseRecorder {
	e.t.Helper()
	w := e.do("PATCH", "/v1/pages/"+id, e.token(e.owner), body)
	e.h.WaitIdle()
	return w
}

func TestEditCommitsAndKeepsFrontmatter(t *testing.T) {
	doc := "---\n# keep this comment\ntitle: 火球\ncustom: value\ncategories: [魔法]\n---\n\n# 火球\n\n本文\n"
	e := newWriteEnv(t, map[string]string{"Skills/fire.md": doc})
	page := e.page("Skills/fire")
	id := page.ID.String()

	w := e.patchPage(id, map[string]any{"content": "# 火球\n\n新しい本文\n", "commit_message": "火球の説明を修正"})
	if w.Code != 200 {
		t.Fatalf("edit: %d %s", w.Code, w.Body.String())
	}
	got := e.file("Skills/fire.md")
	want := "---\n# keep this comment\ntitle: 火球\ncustom: value\ncategories: [魔法]\n---\n\n# 火球\n\n新しい本文\n"
	if got != want {
		t.Fatalf("file:\n%q\nwant:\n%q", got, want)
	}
	commit := e.lastCommit()
	if commit.Message != "火球の説明を修正" {
		t.Errorf("message = %q", commit.Message)
	}
	if email, _ := commit.Author["email"].(string); strings.Contains(email, "example.com") || !strings.Contains(email, "noreply") {
		t.Errorf("real email must not be committed: %v", commit.Author)
	}

	// DB も更新され、履歴と更新者は編集した本人になる
	after := e.page("Skills/fire")
	if !strings.Contains(after.Content, "新しい本文") || after.SourceSHA != gitBlobSHA([]byte(want)) || *after.UpdatedByID != e.owner.ID {
		t.Fatalf("db: %+v", after)
	}
	var versions []model.PageVersion
	e.db.Where("page_id = ?", page.ID).Find(&versions)
	if len(versions) != 1 || versions[0].UserID != e.owner.ID {
		t.Fatalf("versions: %+v", versions)
	}

	// 自分のコミットの webhook が戻っても履歴を増やさず、コミットもしない
	commits := e.commitCount()
	e.webhook("push", map[string]any{"ref": "refs/heads/main", "repository": map[string]any{"id": testRepoID}}, "")
	e.db.Where("page_id = ?", page.ID).Find(&versions)
	if len(versions) != 1 || e.commitCount() != commits {
		t.Fatalf("echo: versions=%d commits=%d", len(versions), e.commitCount())
	}

	// 内容が同じ保存はコミットを作らない
	w = e.patchPage(id, map[string]any{"content": "# 火球\n\n新しい本文\n"})
	if w.Code != 200 || e.commitCount() != commits {
		t.Errorf("no-op save: %d commits=%d", w.Code, e.commitCount())
	}
}

func TestEditKeepsCRLFAndBOM(t *testing.T) {
	e := newWriteEnv(t, map[string]string{"a.md": "\xef\xbb\xbf---\r\ntitle: T\r\n---\r\n\r\nline1\r\nline2\r\n"})
	w := e.patchPage(e.page("a").ID.String(), map[string]any{"content": "line1\nchanged\n"})
	if w.Code != 200 {
		t.Fatalf("edit: %d %s", w.Code, w.Body.String())
	}
	want := "\xef\xbb\xbf---\r\ntitle: T\r\n---\r\n\r\nline1\r\nchanged\r\n"
	if got := e.file("a.md"); got != want {
		t.Fatalf("file %q, want %q", got, want)
	}
}

func TestTitleCategoriesAndDraftGoToFrontmatter(t *testing.T) {
	e := newWriteEnv(t, map[string]string{"a.md": "---\nauthor: me\n---\n# 見出し\n\n[[Category:本文側]]\n"})
	id := e.page("a").ID.String()

	if w := e.patchPage(id, map[string]any{"title": "新しい: タイトル"}); w.Code != 200 {
		t.Fatalf("title: %d %s", w.Code, w.Body.String())
	}
	if got := e.file("a.md"); !strings.Contains(got, "author: me") || !strings.Contains(got, "title: '新しい: タイトル'") {
		t.Fatalf("title not in frontmatter:\n%s", got)
	}
	if p := e.page("a"); p.Title != "新しい: タイトル" {
		t.Errorf("title = %q", p.Title)
	}

	// 本文の [[Category:...]] は frontmatter へ複製しない
	if w := e.patchPage(id, map[string]any{"categories": []string{"本文側", "追加"}}); w.Code != 200 {
		t.Fatalf("categories: %d", w.Code)
	}
	got := e.file("a.md")
	if !strings.Contains(got, "追加") || strings.Contains(strings.SplitN(got, "---\n", 3)[1], "本文側") {
		t.Fatalf("categories:\n%s", got)
	}

	// 下書きへの切り替えと公開
	if w := e.patchPage(id, map[string]any{"status": "draft"}); w.Code != 200 {
		t.Fatalf("draft: %d", w.Code)
	}
	if !strings.Contains(e.file("a.md"), "draft: true") || e.page("a").Status != model.PageStatusDraft {
		t.Fatalf("draft not applied:\n%s", e.file("a.md"))
	}
	if w := e.patchPage(id, map[string]any{"status": "published"}); w.Code != 200 {
		t.Fatalf("publish: %d", w.Code)
	}
	if strings.Contains(e.file("a.md"), "draft") || e.page("a").Status != model.PageStatusPublished {
		t.Fatalf("publish not applied:\n%s", e.file("a.md"))
	}

	// frontmatter のないファイルにも追加できる
	e2 := newWriteEnv(t, map[string]string{"b.md": "# B\n"})
	if w := e2.patchPage(e2.page("b").ID.String(), map[string]any{"status": "draft"}); w.Code != 200 {
		t.Fatalf("draft plain: %d", w.Code)
	}
	if got := e2.file("b.md"); got != "---\ndraft: true\n---\n\n# B\n" {
		t.Fatalf("plain file: %q", got)
	}
}

func TestConflictIsDetectedAndCanBeOverridden(t *testing.T) {
	e := newWriteEnv(t, map[string]string{"a.md": "---\ntitle: T\n---\n元の本文\n"})
	page := e.page("a")
	id := page.ID.String()
	base := page.SourceSHA
	commits := e.commitCount()

	// 編集中に GitHub 側が更新された（同期で DB も更新済み）
	e.gh.set(map[string]string{"a.md": "---\ntitle: T\n---\nGitHub の本文\n"})
	e.sync()

	w := e.patchPage(id, map[string]any{"content": "Klados の本文\n", "base_sha": base})
	if w.Code != 409 {
		t.Fatalf("expected conflict: %d %s", w.Code, w.Body.String())
	}
	var resp struct {
		Code          string `json:"code"`
		RemoteContent string `json:"remote_content"`
		RemoteSHA     string `json:"remote_sha"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	if resp.Code != commitCodeConflict || resp.RemoteContent != "GitHub の本文\n" || resp.RemoteSHA == "" {
		t.Fatalf("conflict payload: %+v", resp)
	}
	if e.commitCount() != commits || !strings.Contains(e.file("a.md"), "GitHub の本文") {
		t.Fatal("conflict must not change the repository")
	}
	if p := e.page("a"); !strings.Contains(p.Content, "GitHub の本文") {
		t.Fatalf("conflict must not change the page: %q", p.Content)
	}

	// 差分を確認した上で、最新の SHA を基準に上書きできる
	w = e.patchPage(id, map[string]any{"content": "Klados の本文\n", "base_sha": resp.RemoteSHA})
	if w.Code != 200 || e.file("a.md") != "---\ntitle: T\n---\nKlados の本文\n" {
		t.Fatalf("override: %d %q", w.Code, e.file("a.md"))
	}

	// 同期前に GitHub 側が進んでいた場合（DB は古いまま）も上書きしない
	e.gh.set(map[string]string{"a.md": "---\ntitle: T\n---\n同期前の更新\n"})
	if w := e.patchPage(id, map[string]any{"content": "x\n"}); w.Code != 409 {
		t.Fatalf("stale db: %d", w.Code)
	}

	// GitHub 側で削除された場合
	e.gh.set(map[string]string{"z.md": "# z\n"})
	if w := e.patchPage(id, map[string]any{"content": "x\n"}); w.Code != 409 {
		t.Fatalf("removed upstream: %d", w.Code)
	}
}

func TestRaceDuringCommitRetriesWithoutForce(t *testing.T) {
	e := newWriteEnv(t, map[string]string{"a.md": "A\n", "b.md": "B\n"})

	// 別ファイルへのコミットが割り込む: 再試行して両方の変更が残る
	e.gh.raceOnce = func() {
		files := mapFromFiles(e.gh)
		files["b.md"] = "B changed by someone\n"
		e.gh.set(files)
	}
	w := e.patchPage(e.page("a").ID.String(), map[string]any{"content": "A changed\n"})
	if w.Code != 200 {
		t.Fatalf("retry: %d %s", w.Code, w.Body.String())
	}
	if e.file("a.md") != "A changed\n" || e.file("b.md") != "B changed by someone\n" {
		t.Fatalf("lost update: a=%q b=%q", e.file("a.md"), e.file("b.md"))
	}

	// 同じファイルへのコミットが割り込む: 上書きせず衝突にする
	e.gh.raceOnce = func() {
		files := mapFromFiles(e.gh)
		files["a.md"] = "A changed by someone\n"
		e.gh.set(files)
	}
	w = e.patchPage(e.page("a").ID.String(), map[string]any{"content": "A mine\n"})
	if w.Code != 409 || e.file("a.md") != "A changed by someone\n" {
		t.Fatalf("same file race: %d %q", w.Code, e.file("a.md"))
	}
}

func TestRenameDeleteRestoreCreateCommit(t *testing.T) {
	e := newWriteEnv(t, map[string]string{"Skills/fire.md": "---\ncustom: x\n---\n# Fire\n", "Skills/README.md": "# Skills\n"})
	token := e.token(e.owner)
	page := e.page("Skills/fire")
	id := page.ID.String()

	// スラッグ変更はファイルの移動。1コミットで消去と追加を行う
	if w := e.patchPage(id, map[string]any{"slug": "Magic/fire"}); w.Code != 200 {
		t.Fatalf("rename: %d %s", w.Code, w.Body.String())
	}
	if e.hasFile("Skills/fire.md") || !strings.Contains(e.file("Magic/fire.md"), "custom: x") {
		t.Fatal("file not moved")
	}
	moved := e.page("Magic/fire")
	if moved == nil || moved.ID != page.ID || moved.SourcePath != "Magic/fire.md" {
		t.Fatalf("page: %+v", moved)
	}

	// README のページは README のまま移動する
	readme := e.page("Skills")
	if w := e.patchPage(readme.ID.String(), map[string]any{"slug": "Arts"}); w.Code != 200 {
		t.Fatalf("rename readme: %d %s", w.Code, w.Body.String())
	}
	if !e.hasFile("Arts/README.md") {
		t.Fatal("README form not kept")
	}

	// ファイル名にできないスラッグは拒否する
	if w := e.patchPage(id, map[string]any{"slug": ".hidden/x"}); w.Code != 400 {
		t.Errorf("hidden slug: %d", w.Code)
	}

	// 削除はファイルの削除コミット。ゴミ箱から戻すと同じ内容のファイルが戻る
	if w := e.do("DELETE", "/v1/pages/"+id, token, nil); w.Code != 200 {
		t.Fatalf("delete: %d %s", w.Code, w.Body.String())
	}
	e.h.WaitIdle()
	if e.hasFile("Magic/fire.md") {
		t.Fatal("file not deleted")
	}
	if p := e.page("Magic/fire"); p.DeletedAt == nil || p.Status != model.PageStatusTrashed {
		t.Fatalf("not trashed: %+v", p)
	}
	if w := e.do("POST", "/v1/pages/"+id+"/restore", token, nil); w.Code != 200 {
		t.Fatalf("restore: %d %s", w.Code, w.Body.String())
	}
	e.h.WaitIdle()
	if !strings.Contains(e.file("Magic/fire.md"), "custom: x") {
		t.Fatal("frontmatter not restored")
	}
	if p := e.page("Magic/fire"); p.DeletedAt != nil || p.Status != model.PageStatusPublished {
		t.Fatalf("not restored: %+v", p)
	}

	// 新規ページはファイルとしてコミットされ、最初は下書き
	w := e.do("POST", "/v1/sites/"+e.site.ID.String()+"/pages", token, map[string]any{
		"slug": "Mobs/ドラゴン", "title": "ドラゴン", "content": "# ドラゴン\n", "categories": []string{"敵"},
	})
	e.h.WaitIdle()
	if w.Code != 201 {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	got := e.file("Mobs/ドラゴン.md")
	if !strings.Contains(got, "draft: true") || !strings.Contains(got, "title: ドラゴン") || !strings.Contains(got, "- 敵") {
		t.Fatalf("created file:\n%s", got)
	}
	created := e.page("Mobs/ドラゴン")
	if created == nil || created.Source != model.PageSourceGitHub || created.Status != model.PageStatusDraft {
		t.Fatalf("created page: %+v", created)
	}

	// Revert も新しいコミットになる
	e.patchPage(created.ID.String(), map[string]any{"content": "# 変更後\n"})
	if w := e.do("POST", "/v1/pages/"+created.ID.String()+"/revert/1", token, nil); w.Code != 200 {
		t.Fatalf("revert: %d %s", w.Code, w.Body.String())
	}
	e.h.WaitIdle()
	if got := e.file("Mobs/ドラゴン.md"); !strings.Contains(got, "# ドラゴン") || strings.Contains(got, "変更後") {
		t.Fatalf("revert file:\n%s", got)
	}
}

func TestFolderMoveCommitsAllFilesAtOnce(t *testing.T) {
	e := newWriteEnv(t, map[string]string{
		"Skills/README.md":    "# Skills\n",
		"Skills/fire.md":      "# Fire\n![x](images/a.png)\n",
		"Skills/images/a.png": "\x89PNG\r\n\x1a\n0000000000",
		"Skills/notes.txt":    "keep\n",
		"Other/keep.md":       "# Keep\n",
	})
	token := e.token(e.owner)
	fireID := e.page("Skills/fire").ID
	before := e.commitCount()

	w := e.do("POST", "/v1/sites/"+e.site.ID.String()+"/folders/move", token, map[string]any{"from": "Skills", "to": "Arts/Skills"})
	e.h.WaitIdle()
	if w.Code != 200 {
		t.Fatalf("move: %d %s", w.Code, w.Body.String())
	}
	if e.commitCount() != before+1 {
		t.Errorf("should be a single commit: %d", e.commitCount()-before)
	}
	for _, p := range []string{"Arts/Skills/README.md", "Arts/Skills/fire.md", "Arts/Skills/images/a.png", "Arts/Skills/notes.txt", "Other/keep.md"} {
		if !e.hasFile(p) {
			t.Errorf("%s missing", p)
		}
	}
	if e.hasFile("Skills/fire.md") {
		t.Error("old file remains")
	}
	p := e.page("Arts/Skills/fire")
	if p == nil || p.ID != fireID || p.SourcePath != "Arts/Skills/fire.md" {
		t.Fatalf("page: %+v", p)
	}
	if w := e.do("GET", "/v1/public/assets/"+e.site.Slug+"/Arts/Skills/images/a.png", "", nil); w.Code != 200 {
		t.Errorf("moved image: %d", w.Code)
	}
}

func TestWriteFailuresLeaveEverythingUnchanged(t *testing.T) {
	e := newWriteEnv(t, map[string]string{"a.md": "A\n"})
	id := e.page("a").ID.String()

	// App に書き込み権限がない
	e.gh.readOnlyApp = true
	w := e.patchPage(id, map[string]any{"content": "B\n"})
	if w.Code != 403 || !strings.Contains(w.Body.String(), "Read and write") {
		t.Fatalf("read-only app: %d %s", w.Code, w.Body.String())
	}
	if e.page("a").Content != "A\n" {
		t.Fatal("must not change the page")
	}
	e.gh.readOnlyApp = false

	// ブランチ保護で拒否
	e.gh.protected = true
	w = e.patchPage(id, map[string]any{"content": "B\n"})
	if w.Code != 403 || !strings.Contains(w.Body.String(), "ブランチ保護") {
		t.Fatalf("protected: %d %s", w.Code, w.Body.String())
	}
	if e.file("a.md") != "A\n" || e.page("a").Content != "A\n" {
		t.Fatal("protected branch must not change anything")
	}
	e.gh.protected = false

	// 書き込みを無効にした連携では従来どおり読み取り専用
	e.db.Model(&model.GitHubConnection{}).Where("id = ?", e.conn.ID).Update("allow_write", false)
	w = e.patchPage(id, map[string]any{"content": "B\n"})
	if w.Code != 409 || !strings.Contains(w.Body.String(), commitCodeReadOnly) {
		t.Fatalf("write disabled: %d %s", w.Code, w.Body.String())
	}
	if w := e.do("DELETE", "/v1/pages/"+id, e.token(e.owner), nil); w.Code != 409 {
		t.Errorf("delete with write disabled: %d", w.Code)
	}
	e.db.Model(&model.GitHubConnection{}).Where("id = ?", e.conn.ID).Update("allow_write", true)

	// 権限のない人はコミットできない
	if w := e.do("PATCH", "/v1/pages/"+id, e.token(e.other), map[string]any{"content": "evil\n"}); w.Code != 403 {
		t.Errorf("non-member edit: %d", w.Code)
	}
	if e.file("a.md") != "A\n" {
		t.Fatal("non-member changed the file")
	}
}

func TestWriteTokenIsRequestedOnlyForWrites(t *testing.T) {
	e := newWriteEnv(t, map[string]string{"a.md": "A\n"})
	e.gh.mu.Lock()
	for _, body := range e.gh.tokens {
		perms := body["permissions"].(map[string]any)
		if perms["contents"] != "read" {
			t.Errorf("sync must use a read-only token: %v", body)
		}
	}
	e.gh.tokens = nil
	e.gh.mu.Unlock()

	e.patchPage(e.page("a").ID.String(), map[string]any{"content": "B\n"})
	e.gh.mu.Lock()
	defer e.gh.mu.Unlock()
	if len(e.gh.tokens) == 0 {
		t.Fatal("no token requested")
	}
	raw, _ := json.Marshal(e.gh.tokens[0])
	if !strings.Contains(string(raw), `"contents":"write"`) || !strings.Contains(string(raw), `"repository_ids":[4242]`) {
		t.Errorf("write token not scoped: %s", raw)
	}
}

func TestAutoMergeWithRemoteChanges(t *testing.T) {
	doc := "---\ntitle: T\n---\n1\n2\n3\n4\n5\n"
	e := newWriteEnv(t, map[string]string{"a.md": doc})
	page := e.page("a")
	id := page.ID.String()
	base := page.SourceSHA

	// GitHub 側は5行目、Klados 側は1行目を編集: 両方残る
	e.gh.set(map[string]string{"a.md": "---\ntitle: T2\n---\n1\n2\n3\n4\nGitHub\n"})
	w := e.patchPage(id, map[string]any{"content": "Klados\n2\n3\n4\n5\n", "base_sha": base})
	if w.Code != 200 {
		t.Fatalf("merge: %d %s", w.Code, w.Body.String())
	}
	var resp struct {
		Merged bool `json:"merged"`
		Data   struct {
			Content   string `json:"content"`
			SourceSHA string `json:"source_sha"`
		} `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	want := "Klados\n2\n3\n4\nGitHub\n"
	if !resp.Merged || resp.Data.Content != want {
		t.Fatalf("response: %+v", resp)
	}
	// GitHub 側の frontmatter の変更も残る
	if got := e.file("a.md"); got != "---\ntitle: T2\n---\n"+want {
		t.Fatalf("file: %q", got)
	}
	if e.page("a").Content != want || e.page("a").Title != "T2" {
		t.Fatalf("page: %+v", e.page("a"))
	}

	// 基準が最新なら merged は false
	w = e.patchPage(id, map[string]any{"content": want + "6\n", "base_sha": resp.Data.SourceSHA})
	resp.Merged = true
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	if w.Code != 200 || resp.Merged {
		t.Fatalf("fast path: %d %+v", w.Code, resp)
	}

	// 同じ行がぶつかると衝突区間を返し、何も変更しない
	current := e.page("a")
	e.gh.set(map[string]string{"a.md": "---\ntitle: T2\n---\nGitHub2\n2\n3\n4\nGitHub\n6\n"})
	commits := e.commitCount()
	w = e.patchPage(id, map[string]any{"content": "Mine\n2\n3\n4\nGitHub\n6\n7\n", "base_sha": current.SourceSHA})
	if w.Code != 409 {
		t.Fatalf("conflict: %d %s", w.Code, w.Body.String())
	}
	var conflict struct {
		RemoteSHA string `json:"remote_sha"`
		Segments  []struct {
			Text     string `json:"text"`
			Conflict bool   `json:"conflict"`
			Ours     string `json:"ours"`
			Theirs   string `json:"theirs"`
		} `json:"segments"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &conflict)
	if len(conflict.Segments) != 2 || !conflict.Segments[0].Conflict || conflict.Segments[0].Ours != "Mine\n" || conflict.Segments[0].Theirs != "GitHub2\n" {
		t.Fatalf("segments: %+v", conflict.Segments)
	}
	// 統合できた行（7行目の追加）は衝突の外に入っている
	if !strings.Contains(conflict.Segments[1].Text, "7\n") {
		t.Fatalf("clean part: %+v", conflict.Segments[1])
	}
	if e.commitCount() != commits {
		t.Fatal("conflict must not commit")
	}

	// 選んだ内容を最新の SHA を基準に保存できる
	w = e.patchPage(id, map[string]any{"content": "GitHub2\n2\n3\n4\nGitHub\n6\n7\n", "base_sha": conflict.RemoteSHA})
	if w.Code != 200 || !strings.HasSuffix(e.file("a.md"), "GitHub2\n2\n3\n4\nGitHub\n6\n7\n") {
		t.Fatalf("resolved: %d %q", w.Code, e.file("a.md"))
	}
}

func TestMergeKeepsCRLFAndHandlesRace(t *testing.T) {
	e := newWriteEnv(t, map[string]string{"a.md": "1\r\n2\r\n3\r\n"})
	page := e.page("a")
	e.gh.set(map[string]string{"a.md": "1\r\n2\r\nGitHub\r\n"})
	if w := e.patchPage(page.ID.String(), map[string]any{"content": "Klados\n2\n3\n", "base_sha": page.SourceSHA}); w.Code != 200 {
		t.Fatalf("crlf merge: %d %s", w.Code, w.Body.String())
	}
	if got := e.file("a.md"); got != "Klados\r\n2\r\nGitHub\r\n" {
		t.Fatalf("crlf: %q", got)
	}

	// コミットの直前に同じファイルの別の行が更新されても、再試行で統合する
	e2 := newWriteEnv(t, map[string]string{"b.md": "1\n2\n3\n"})
	p2 := e2.page("b")
	e2.gh.raceOnce = func() { e2.gh.set(map[string]string{"b.md": "1\n2\nGitHub\n"}) }
	w := e2.patchPage(p2.ID.String(), map[string]any{"content": "Klados\n2\n3\n", "base_sha": p2.SourceSHA})
	if w.Code != 200 || e2.file("b.md") != "Klados\n2\nGitHub\n" {
		t.Fatalf("race merge: %d %q", w.Code, e2.file("b.md"))
	}
}

func TestMetadataEditsApplyOnTopOfRemote(t *testing.T) {
	e := newWriteEnv(t, map[string]string{"a.md": "# A\n\nold\n"})
	id := e.page("a").ID.String()

	// 同期前に GitHub 側の本文が進んでいても、タイトルの変更で本文を巻き戻さない
	e.gh.set(map[string]string{"a.md": "# A\n\nnew from github\n"})
	if w := e.patchPage(id, map[string]any{"title": "新タイトル"}); w.Code != 200 {
		t.Fatalf("title: %d %s", w.Code, w.Body.String())
	}
	got := e.file("a.md")
	if !strings.Contains(got, "new from github") || !strings.Contains(got, "title: 新タイトル") {
		t.Fatalf("file: %q", got)
	}
}
