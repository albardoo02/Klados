package server

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/albardoo02/klados/internal/wiki"
)

type githubData struct {
	wiki.GitHubConfig
	Sent  int
	Busy  bool
	Error string
	Done  string
}

func (s *Server) github(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.svc.GitHub(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderGitHub(w, r, http.StatusOK, githubData{GitHubConfig: cfg})
}

func (s *Server) renderGitHub(w http.ResponseWriter, r *http.Request, code int, d githubData) {
	files, err := s.svc.GitHubFiles(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	d.Sent, d.Busy = len(files), s.opts.GitHub != nil && s.opts.GitHub.Busy()
	s.render(w, r, code, "github", "GitHub への記録", d)
}

func (s *Server) githubPost(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	cfg, err := s.svc.GitHub(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	bad := func(msg string) {
		s.renderGitHub(w, r, http.StatusUnprocessableEntity, githubData{GitHubConfig: cfg, Error: msg})
	}
	if s.opts.GitHub == nil {
		bad("このサーバーでは GitHub への記録が動いていません")
		return
	}
	done := "同期を始めました。少し待ってから、この画面を開き直してください"
	switch r.PostFormValue("action") {
	case "sync":
	case "save":
		saved := cfg
		cfg = wiki.GitHubConfig{Repo: r.PostFormValue("repo"), Branch: r.PostFormValue("branch"), Dir: r.PostFormValue("dir"),
			Token: r.PostFormValue("token"), Media: r.PostFormValue("media") == "1", Enabled: r.PostFormValue("enabled") == "1"}
		if err := s.svc.SaveGitHub(ctx, cfg); err != nil {
			var se wiki.SettingsError
			if !errors.As(err, &se) {
				s.fail(w, r, err)
				return
			}
			cfg.Token = saved.Token // 画面には「設定済み」かどうかだけが出る
			bad(se.Error())
			return
		}
		if cfg, err = s.svc.GitHub(ctx); err != nil {
			s.fail(w, r, err)
			return
		}
		if !cfg.Ready() {
			done = "保存しました"
			break
		}
		c, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		public, err := s.opts.GitHub.Check(c, cfg)
		if err != nil {
			bad("保存しましたが、GitHub を確かめられませんでした: " + err.Error())
			return
		}
		done = "保存して、同期を始めました"
		if public {
			done += "。このリポジトリは公開されているので、記録した内容は誰でも見られます"
		}
	default:
		s.status(w, r, http.StatusBadRequest, "知らない操作です")
		return
	}
	s.opts.GitHub.Poke()
	s.renderGitHub(w, r, http.StatusOK, githubData{GitHubConfig: cfg, Done: done})
}
