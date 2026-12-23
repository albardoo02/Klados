package starter

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/albardoo02/klados/internal/db"
	"github.com/albardoo02/klados/internal/wiki"
)

// ひな形はどれも、記法の注意も、行き先の無いリンクも無い状態で始まること
func TestStartersAreClean(t *testing.T) {
	ctx := context.Background()
	for _, s := range All {
		t.Run(s.ID, func(t *testing.T) {
			d, err := db.Open(filepath.Join(t.TempDir(), "klados.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			svc := wiki.New(d, t.TempDir())
			if _, err := svc.Save(ctx, wiki.SaveInput{Slug: "about", Source: "元からあるページ\n", UserName: "t"}); err != nil {
				t.Fatal(err)
			}
			res, err := Apply(ctx, svc, s, nil)
			if err != nil || len(res.Added) < 3 {
				t.Fatalf("%+v %v", res, err)
			}
			if p, _ := svc.Page(ctx, "about"); p.Source != "元からあるページ\n" {
				t.Error("overwrote an existing page")
			}
			pages, _ := svc.PublicSources(ctx)
			for slug, src := range pages {
				if _, issues := svc.Preview(ctx, src); len(issues) != 0 {
					t.Errorf("%s: %v", slug, issues)
				}
			}
			if missing, _ := svc.WantedPages(ctx); len(missing) != 0 {
				t.Errorf("missing pages: %v", missing)
			}
			if st, _ := svc.Settings(ctx); st.Kind != s.Kind || st.Accent != s.Accent {
				t.Errorf("settings = %+v", st)
			}
			if _, err := svc.Page(ctx, "index"); err != nil {
				t.Error("no front page")
			}
			again, err := Apply(ctx, svc, s, nil)
			if err != nil || len(again.Added) != 0 {
				t.Errorf("applied twice: %+v %v", again, err)
			}
		})
	}
}
