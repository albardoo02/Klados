package cli

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"github.com/albardoo02/klados/ext"
	"github.com/albardoo02/klados/internal/wiki"
)

// host は拡張 1 つに渡す ext.Host の実装
type host struct {
	name      string
	log       *slog.Logger
	svc       *wiki.Service
	notify    bool
	providers *[]ext.AuthProvider
	err       error
}

func (h *host) Logger() *slog.Logger { return h.log }

func (h *host) Setting(key string) string {
	env := "KLADOS_" + h.name + "_" + key
	return os.Getenv(strings.ToUpper(strings.ReplaceAll(env, "-", "_")))
}

func (h *host) RegisterBlock(b *ext.Block)        { h.svc.Renderer().Register(b) }
func (h *host) RegisterInline(b *ext.InlineBlock) { h.svc.Renderer().RegisterInline(b) }
func (h *host) AddEditPolicy(p ext.EditPolicy)    { h.svc.AddEditPolicy(p) }

func (h *host) AddAuthProvider(p ext.AuthProvider) {
	for _, o := range *h.providers {
		if o.Name() == p.Name() {
			h.err = fmt.Errorf("ログイン方法 %q が重なっています", p.Name())
			return
		}
	}
	*h.providers = append(*h.providers, p)
}

func (h *host) RegisterEvent(k ext.EventKind) {
	if !h.svc.RegisterEvent(k) {
		h.err = fmt.Errorf("出来事の種類 %q が正しくないか、重なっています", k.Kind)
	}
}

func (h *host) Emit(ctx context.Context, ev ext.Event) {
	if h.notify {
		h.svc.Emit(ctx, ev)
	}
}

func (h *host) OnEvent(fn func(context.Context, ext.Event)) {
	if h.notify {
		h.svc.OnEvent(fn)
	}
}

func (h *host) OnSaved(fn func(context.Context, ext.SavedEvent)) {
	if h.notify {
		h.svc.OnSaved(fn)
	}
}

// setupExtensions は拡張を順に準備し、加えられたログイン方法を返す。
// notify が false なら保存後の通知を登録しない（取り込みで大量の通知を出さないため）。
func setupExtensions(exts []ext.Extension, svc *wiki.Service, log *slog.Logger, notify bool) ([]ext.AuthProvider, error) {
	var providers []ext.AuthProvider
	for _, e := range exts {
		h := &host{name: e.Name(), log: log.With("ext", e.Name()), svc: svc, notify: notify, providers: &providers}
		err := e.Setup(h)
		if err == nil {
			err = h.err
		}
		if err != nil {
			return nil, fmt.Errorf("拡張 %s を準備できません: %w", e.Name(), err)
		}
	}
	return providers, nil
}
