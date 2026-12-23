package wiki

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// ImportUser は取り込みで作った版の、編集者の欄に入れる名前
const ImportUser = "import"

// LoadReport は取り込みの結果
type LoadReport struct {
	Pages, Media int
	Skipped      []string
}

// Load は `klados import legacy` の出力（content/ と media/）を取り込む。
// 既にあるページには新しい版として重ね、同じ内容なら何もしない。
func (s *Service) Load(ctx context.Context, dir string) (*LoadReport, error) {
	rep := &LoadReport{}
	mediaDir := filepath.Join(dir, "media")
	if entries, err := os.ReadDir(mediaDir); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			f, err := os.Open(filepath.Join(mediaDir, e.Name()))
			if err != nil {
				return nil, err
			}
			_, err = s.SaveMedia(ctx, e.Name(), f, nil)
			f.Close()
			if err != nil {
				rep.Skipped = append(rep.Skipped, fmt.Sprintf("media/%s: %v", e.Name(), err))
				continue
			}
			rep.Media++
		}
	}

	content := filepath.Join(dir, "content")
	err := filepath.WalkDir(content, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.EqualFold(filepath.Ext(p), ".md") {
			return nil
		}
		rel, err := filepath.Rel(content, p)
		if err != nil {
			return err
		}
		slug := strings.TrimSuffix(filepath.ToSlash(rel), path.Ext(rel))
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		source := string(data)
		at := time.Time{}
		if fmSlug, updated := loadMeta(source); fmSlug != "" || !updated.IsZero() {
			if fmSlug != "" {
				slug = fmSlug
			}
			at = updated
		}
		res, err := s.Save(ctx, SaveInput{Slug: slug, Source: source, Summary: "旧 Klados から移行", UserName: ImportUser, At: at})
		if err != nil {
			rep.Skipped = append(rep.Skipped, fmt.Sprintf("%s: %v", rel, err))
			return nil
		}
		if res.Changed {
			rep.Pages++
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return rep, nil
}

func loadMeta(source string) (slug string, updated time.Time) {
	if !strings.HasPrefix(source, "---\n") {
		return "", time.Time{}
	}
	end := strings.Index(source[3:], "\n---\n")
	if end < 0 {
		return "", time.Time{}
	}
	var m struct {
		Slug    string `yaml:"slug"`
		Updated string `yaml:"updated"`
	}
	if yaml.Unmarshal([]byte(source[4:3+end]), &m) != nil {
		return "", time.Time{}
	}
	t, _ := time.Parse(time.RFC3339, m.Updated)
	return m.Slug, t
}
