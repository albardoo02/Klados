package wiki

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// ErrForbidden は編集ポリシーに拒否された操作
var ErrForbidden = errors.New("この操作は許可されていません")

// EditPolicy は利用者がページを編集してよいかを決める。拒否するときは利用者に見せる理由を error で返す。
// 保存・移動・削除の前と、編集画面を開くときに呼ばれる。
type EditPolicy interface {
	CanEdit(ctx context.Context, user *User, slug string) error
}

// EditPolicyFunc は関数を EditPolicy にする
type EditPolicyFunc func(ctx context.Context, user *User, slug string) error

// CanEdit は f を呼ぶ
func (f EditPolicyFunc) CanEdit(ctx context.Context, user *User, slug string) error {
	return f(ctx, user, slug)
}

// SavedEvent はページが保存されたときの通知
type SavedEvent struct {
	Page    *Page
	User    *User // CLI からの取り込みなどでは nil
	Summary string
	Created bool // 新しく作られたページ
	// Published は、この保存で（または予約の時刻が来て）初めて公開されたとき true
	Published bool
}

// DeletedEvent はページが削除されたときの通知
type DeletedEvent struct {
	Page *Page // 削除する直前の内容
	User *User
}

const hookTimeout = 30 * time.Second

// AddEditPolicy は編集ポリシーを加える。すべてのポリシーが許可したときだけ編集できる。
// リクエストを受け始める前に呼ぶこと。
func (s *Service) AddEditPolicy(p EditPolicy) { s.policies = append(s.policies, p) }

// OnSaved は保存のあとに呼ぶ関数を加える。保存した人を待たせないよう別の goroutine で呼ぶ。
// リクエストを受け始める前に呼ぶこと。
func (s *Service) OnSaved(fn func(context.Context, SavedEvent)) { s.onSaved = append(s.onSaved, fn) }

// CanEdit はすべての編集ポリシーを確かめる。拒否されたら ErrForbidden を包んだ理由を返す
func (s *Service) CanEdit(ctx context.Context, user *User, slug string) error {
	for _, p := range s.policies {
		if err := p.CanEdit(ctx, user, slug); err != nil {
			if errors.Is(err, ErrForbidden) {
				return err
			}
			return fmt.Errorf("%w: %w", ErrForbidden, err)
		}
	}
	return nil
}

// OnDeleted は削除のあとに呼ぶ関数を加える。OnSaved と同じく別の goroutine で呼ぶ
func (s *Service) OnDeleted(fn func(context.Context, DeletedEvent)) {
	s.onDeleted = append(s.onDeleted, fn)
}

func (s *Service) notifySaved(ctx context.Context, ev SavedEvent) {
	notify(s, ctx, s.onSaved, ev, ev.Page)
}

func (s *Service) notifyDeleted(ctx context.Context, ev DeletedEvent) {
	notify(s, ctx, s.onDeleted, ev, ev.Page)
}

func notify[E any](s *Service, ctx context.Context, fns []func(context.Context, E), ev E, page *Page) {
	for _, fn := range fns {
		s.hooks.Add(1)
		go func() {
			defer s.hooks.Done()
			defer func() {
				if v := recover(); v != nil {
					s.log.Error("保存や削除の後の通知で問題が起きました", "slug", page.Slug, "panic", v)
				}
			}()
			hctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), hookTimeout)
			defer cancel()
			fn(hctx, ev)
		}()
	}
}

// Wait は実行中の保存後の通知が終わるまで待つ（終了時に呼ぶ）
func (s *Service) Wait() { s.hooks.Wait() }
