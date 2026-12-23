package wiki

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Revision はページの版
type Revision struct {
	ID        int64
	PageID    int64
	Slug      string
	Title     string
	Source    string
	UserName  string
	Summary   string
	CreatedAt time.Time
	// Size は版の文字数、Delta は前の版との差（履歴の一覧用）
	Size, Delta int
}

// History はページの版を新しい順に返す
func (s *Service) History(ctx context.Context, pageID int64, limit int) ([]Revision, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, page_id, slug, title, length(source), user_name, summary, created_at,
			length(source) - COALESCE(LAG(length(source)) OVER (ORDER BY id), 0)
		FROM revisions WHERE page_id = ? ORDER BY id DESC LIMIT ?`, pageID, limit)
	if err != nil {
		return nil, err
	}
	return scanRevisions(rows)
}

// Recent はサイト全体の最近の更新を返す
func (s *Service) Recent(ctx context.Context, limit int) ([]Revision, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT r.id, r.page_id, p.slug, r.title, length(r.source), r.user_name, r.summary, r.created_at,
			length(r.source) - COALESCE((SELECT length(o.source) FROM revisions o WHERE o.page_id = r.page_id AND o.id < r.id ORDER BY o.id DESC LIMIT 1), 0)
		FROM revisions r JOIN pages p ON p.id = r.page_id
		WHERE `+visible+` ORDER BY r.created_at DESC, r.id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	return scanRevisions(rows)
}

func scanRevisions(rows *sql.Rows) ([]Revision, error) {
	defer rows.Close()
	var out []Revision
	for rows.Next() {
		var r Revision
		var created string
		if err := rows.Scan(&r.ID, &r.PageID, &r.Slug, &r.Title, &r.Size, &r.UserName, &r.Summary, &created, &r.Delta); err != nil {
			return nil, err
		}
		r.CreatedAt = parseTime(created)
		out = append(out, r)
	}
	return out, rows.Err()
}

// Revision は版を 1 つ返す
func (s *Service) Revision(ctx context.Context, id int64) (*Revision, error) {
	r := &Revision{}
	var created string
	// ページを移動していても今の名前を返す
	err := s.db.QueryRowContext(ctx, `SELECT r.id, r.page_id, p.slug, r.title, r.source, r.user_name, r.summary, r.created_at
		FROM revisions r JOIN pages p ON p.id = r.page_id WHERE r.id = ?`, id).
		Scan(&r.ID, &r.PageID, &r.Slug, &r.Title, &r.Source, &r.UserName, &r.Summary, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	r.CreatedAt = parseTime(created)
	r.Size = len(r.Source)
	return r, nil
}

// PreviousRevision は同じページの 1 つ前の版を返す（無ければ ErrNotFound）
func (s *Service) PreviousRevision(ctx context.Context, rev *Revision) (*Revision, error) {
	var id int64
	err := s.db.QueryRowContext(ctx, `SELECT id FROM revisions WHERE page_id = ? AND id < ? ORDER BY id DESC LIMIT 1`, rev.PageID, rev.ID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return s.Revision(ctx, id)
}

// DiffOp は差分の行の種類
type DiffOp byte

const (
	Same   DiffOp = '='
	Insert DiffOp = '+'
	Delete DiffOp = '-'
	Skip   DiffOp = '~' // 省略した変更の無い行
)

// DiffLine は差分の 1 行
type DiffLine struct {
	Op      DiffOp
	Text    string
	OldLine int
	NewLine int
	Skipped int // Op が Skip のとき、省略した行数
}

// Class は差分の行の種類を表すクラス名を返す
func (l DiffLine) Class() string {
	switch l.Op {
	case Insert:
		return "ins"
	case Delete:
		return "del"
	case Skip:
		return "skip"
	}
	return "same"
}

// IsSkip は省略した行のまとまりかを返す
func (l DiffLine) IsSkip() bool { return l.Op == Skip }

const (
	diffContext  = 3
	maxDiffCells = 4_000_000
)

// Diff は行単位の差分を返す。変更の無い行は前後 3 行を残して省略する。
func Diff(oldText, newText string) []DiffLine {
	a, b := splitLines(oldText), splitLines(newText)
	// 先頭と末尾の共通部分は計算から外す
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		pre++
	}
	suf := 0
	for suf < len(a)-pre && suf < len(b)-pre && a[len(a)-1-suf] == b[len(b)-1-suf] {
		suf++
	}
	ma, mb := a[pre:len(a)-suf], b[pre:len(b)-suf]

	var lines []DiffLine
	oldN, newN := 1, 1
	emit := func(op DiffOp, text string) {
		l := DiffLine{Op: op, Text: text}
		switch op {
		case Same:
			l.OldLine, l.NewLine = oldN, newN
			oldN++
			newN++
		case Delete:
			l.OldLine = oldN
			oldN++
		case Insert:
			l.NewLine = newN
			newN++
		}
		lines = append(lines, l)
	}
	for _, t := range a[:pre] {
		emit(Same, t)
	}
	if len(ma)*len(mb) > maxDiffCells {
		for _, t := range ma {
			emit(Delete, t)
		}
		for _, t := range mb {
			emit(Insert, t)
		}
	} else {
		// 最長共通部分列（LCS）の表
		n, m := len(ma), len(mb)
		dp := make([][]int32, n+1)
		for i := range dp {
			dp[i] = make([]int32, m+1)
		}
		for i := n - 1; i >= 0; i-- {
			for j := m - 1; j >= 0; j-- {
				if ma[i] == mb[j] {
					dp[i][j] = dp[i+1][j+1] + 1
				} else if dp[i+1][j] >= dp[i][j+1] {
					dp[i][j] = dp[i+1][j]
				} else {
					dp[i][j] = dp[i][j+1]
				}
			}
		}
		i, j := 0, 0
		for i < n && j < m {
			switch {
			case ma[i] == mb[j]:
				emit(Same, ma[i])
				i++
				j++
			case dp[i+1][j] >= dp[i][j+1]:
				emit(Delete, ma[i])
				i++
			default:
				emit(Insert, mb[j])
				j++
			}
		}
		for ; i < n; i++ {
			emit(Delete, ma[i])
		}
		for ; j < m; j++ {
			emit(Insert, mb[j])
		}
	}
	for _, t := range a[len(a)-suf:] {
		emit(Same, t)
	}
	return collapse(lines)
}

func collapse(lines []DiffLine) []DiffLine {
	keep := make([]bool, len(lines))
	for i, l := range lines {
		if l.Op != Same {
			for k := max(0, i-diffContext); k <= min(len(lines)-1, i+diffContext); k++ {
				keep[k] = true
			}
		}
	}
	var out []DiffLine
	for i := 0; i < len(lines); {
		if keep[i] {
			out = append(out, lines[i])
			i++
			continue
		}
		j := i
		for j < len(lines) && !keep[j] {
			j++
		}
		out = append(out, DiffLine{Op: Skip, Skipped: j - i, OldLine: lines[i].OldLine, NewLine: lines[i].NewLine})
		i = j
	}
	return out
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}
