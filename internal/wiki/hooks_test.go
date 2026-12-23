package wiki

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestEditPolicy(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	save(t, s, "保護", "x\n")
	save(t, s, "普通", "x\n")
	u, err := s.CreateUser(ctx, "alice", "correct horse battery", RoleEditor)
	if err != nil {
		t.Fatal(err)
	}
	s.AddEditPolicy(EditPolicyFunc(func(_ context.Context, _ *User, slug string) error {
		if slug == "保護" {
			return errors.New("保護されています")
		}
		return nil
	}))
	_, err = s.Save(ctx, SaveInput{Slug: "保護", Source: "y", User: u})
	if !errors.Is(err, ErrForbidden) || !strings.Contains(err.Error(), "保護されています") {
		t.Errorf("save = %v", err)
	}
	if err := s.Move(ctx, "保護", "別名", u, ""); !errors.Is(err, ErrForbidden) {
		t.Errorf("move away = %v", err)
	}
	if err := s.Delete(ctx, "保護", u); !errors.Is(err, ErrForbidden) {
		t.Errorf("delete = %v", err)
	}
	if _, err := s.Save(ctx, SaveInput{Slug: "普通", Source: "y", User: u}); err != nil {
		t.Errorf("other pages must stay editable: %v", err)
	}
	if p, _ := s.Page(ctx, "保護"); p == nil || p.Source != "x\n" {
		t.Errorf("page changed: %+v", p)
	}
}

func TestOnSaved(t *testing.T) {
	s := newService(t)
	got := make(chan SavedEvent, 10)
	s.OnSaved(func(context.Context, SavedEvent) { panic("壊れた拡張") })
	s.OnSaved(func(ctx context.Context, ev SavedEvent) {
		if ctx.Err() == nil {
			got <- ev
		}
	})
	// 保存したリクエストが終わっても通知は続く
	ctx, cancel := context.WithCancel(context.Background())
	if _, err := s.Save(ctx, SaveInput{Slug: "a", Source: "1", Summary: "作成", UserName: "t"}); err != nil {
		t.Fatal(err)
	}
	cancel()
	save(t, s, "a", "1") // 変更なしは通知しない
	s.Wait()
	close(got)
	var evs []SavedEvent
	for ev := range got {
		evs = append(evs, ev)
	}
	if len(evs) != 1 || !evs[0].Created || evs[0].Page.Slug != "a" || evs[0].Summary != "作成" {
		t.Errorf("events = %+v", evs)
	}
}

func TestLoginExternal(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	if _, err := s.CreateUser(ctx, "admin", "correct horse battery", RoleAdmin); err != nil {
		t.Fatal(err)
	}
	// 既存の利用者と同じ名前でも別人として作る
	tok, u, err := s.LoginExternal(ctx, Identity{Provider: "p", Subject: "1", Name: "admin"})
	if err != nil || u.Name != "admin-2" || u.Role != RoleEditor {
		t.Fatalf("user = %+v, %v", u, err)
	}
	if got, _ := s.SessionUser(ctx, tok); got == nil || got.ID != u.ID {
		t.Errorf("session = %+v", got)
	}
	_, again, err := s.LoginExternal(ctx, Identity{Provider: "p", Subject: "1", Name: "renamed"})
	if err != nil || again.ID != u.ID || again.Name != "admin-2" {
		t.Errorf("again = %+v, %v", again, err)
	}
	if _, other, _ := s.LoginExternal(ctx, Identity{Provider: "q", Subject: "1", Name: "a b/c"}); other == nil || other.ID == u.ID || other.Name != "a_b_c" {
		t.Errorf("other provider = %+v", other)
	}
	if _, _, err := s.Login(ctx, "admin-2", ""); !errors.Is(err, ErrBadLogin) {
		t.Errorf("external users have no password: %v", err)
	}
	if err := s.SetRole(ctx, "admin-2", RoleAdmin); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.SessionUser(ctx, tok); !got.IsAdmin() {
		t.Error("role change must apply to open sessions")
	}
	if err := s.DeleteUser(ctx, "admin-2"); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.SessionUser(ctx, tok); got != nil {
		t.Error("deleting a user must end sessions")
	}
	if err := s.DeleteUser(ctx, "nobody"); !errors.Is(err, ErrNoUser) {
		t.Errorf("delete unknown = %v", err)
	}
}
