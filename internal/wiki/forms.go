package wiki

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/mail"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/albardoo02/klados/internal/markup"
	"github.com/albardoo02/klados/internal/render"
)

// Submission はフォームから届いた内容
type Submission struct {
	ID        int64
	Form      string
	Title     string // フォームの題
	Page      string
	Fields    []Field
	Done      bool // 対応済み
	CreatedAt time.Time
}

func saveForms(ctx context.Context, tx *sql.Tx, pageID int64, doc *markup.Document) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM forms WHERE page_id = ?`, pageID); err != nil {
		return err
	}
	for _, f := range render.Forms(doc) {
		if !render.ValidFormName(f.Name) {
			continue
		}
		def, err := json.Marshal(f)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO forms (page_id, name, hash, def) VALUES (?, ?, ?, ?)`, pageID, f.Name, f.Hash(), string(def)); err != nil {
			return err
		}
	}
	return nil
}

// FormNames は公開中のページにあるフォームと、これまでに届いたフォームの名前を返す
func (s *Service) FormNames(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT name FROM forms UNION SELECT form FROM submissions ORDER BY 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// Form は公開中のページにあるフォームの定義と、そのページの名前を返す。
// 同じ名前のフォームが複数あるときは hash が合うものを、無ければ新しいものを選ぶ
func (s *Service) Form(ctx context.Context, name, hash string) (*render.FormDef, string, error) {
	var def, page string
	err := s.db.QueryRowContext(ctx, `SELECT f.def, p.slug FROM forms f JOIN pages p ON p.id = f.page_id
		WHERE f.name = ? AND `+visible+` ORDER BY f.hash = ? DESC, p.updated_at DESC LIMIT 1`, name, hash).Scan(&def, &page)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", ErrNotFound
	}
	if err != nil {
		return nil, "", err
	}
	var d render.FormDef
	err = json.Unmarshal([]byte(def), &d)
	return &d, page, err
}

const maxFieldLen = 5000

// Submit はフォームの内容を確かめて保存し、知らせる。直してもらうことがあれば problems を返す
func (s *Service) Submit(ctx context.Context, def *render.FormDef, page string, values func(string) []string) (problems []string, err error) {
	sub := Submission{Form: def.Name, Title: def.Title, Page: page}
	for _, f := range def.Fields {
		var got []string
		for _, v := range values(render.FieldInput(f.Key)) {
			if v = strings.TrimSpace(strings.ReplaceAll(v, "\r\n", "\n")); v != "" {
				got = append(got, strings.ToValidUTF8(v, ""))
			}
		}
		if p := checkField(f, got); p != "" {
			problems = append(problems, "「"+f.Label+"」"+p)
			continue
		}
		sub.Fields = append(sub.Fields, Field{Name: f.Key, Label: f.Label, Value: strings.Join(got, "、")})
	}
	if len(problems) > 0 {
		return problems, nil
	}
	data, err := json.Marshal(sub.Fields)
	if err != nil {
		return nil, err
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO submissions (form, title, page, data, created_at) VALUES (?, ?, ?, ?, ?)`,
		sub.Form, sub.Title, sub.Page, string(data), s.now().Format(timeFormat)); err != nil {
		return nil, err
	}
	s.Emit(ctx, Event{Kind: "form", Title: sub.Title, Page: page, Form: sub.Form, Fields: sub.Fields, Link: "/special/inbox"})
	return nil, nil
}

func checkField(f render.FormField, got []string) string {
	if len(got) == 0 {
		if f.Required {
			return "を入力してください"
		}
		return ""
	}
	if len(got) > 1 && f.Type != "checkbox" {
		return "の内容が正しくありません"
	}
	for _, v := range got {
		if utf8.RuneCountInString(v) > maxFieldLen {
			return "は 5000 文字までです"
		}
		switch f.Type {
		case "email":
			if a, err := mail.ParseAddress(v); err != nil || a.Address != v {
				return "のメールアドレスを確かめてください"
			}
		case "url":
			if u, err := url.Parse(v); err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" {
				return "は https:// から始まる URL を入力してください"
			}
		case "number":
			if _, err := strconv.ParseFloat(v, 64); err != nil {
				return "は数字で入力してください"
			}
		case "date":
			if _, err := time.Parse("2006-01-02", v); err != nil {
				return "の日付を確かめてください"
			}
		case "select", "radio", "checkbox":
			if len(f.Options) > 0 && !contains(f.Options, v) || len(f.Options) == 0 && v != "はい" {
				return "は選択肢から選んでください"
			}
		}
	}
	return ""
}

// SubmissionQuery は届いた内容の探し方
type SubmissionQuery struct {
	Form   string
	Done   bool // 対応済みのものを出す
	All    bool // 対応済みかどうかを問わない
	Limit  int
	Offset int
}

// Submissions は届いた内容を新しい順に返す
func (s *Service) Submissions(ctx context.Context, q SubmissionQuery) ([]Submission, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, form, title, page, data, done, created_at FROM submissions
		WHERE (? = '' OR form = ?) AND (? OR done = ?) ORDER BY id DESC LIMIT ? OFFSET ?`, q.Form, q.Form, q.All, q.Done, q.Limit, q.Offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Submission
	for rows.Next() {
		var x Submission
		var data, created string
		if err := rows.Scan(&x.ID, &x.Form, &x.Title, &x.Page, &data, &x.Done, &created); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(data), &x.Fields); err != nil {
			return nil, err
		}
		x.CreatedAt = parseTime(created)
		out = append(out, x)
	}
	return out, rows.Err()
}

// PendingSubmissions は、まだ対応していないものの数を返す
func (s *Service) PendingSubmissions(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM submissions WHERE done = 0`).Scan(&n)
	return n, err
}

// SetSubmissionDone は対応済みの印を変える
func (s *Service) SetSubmissionDone(ctx context.Context, id int64, done bool) error {
	_, err := s.db.ExecContext(ctx, `UPDATE submissions SET done = ? WHERE id = ?`, done, id)
	return err
}

// DeleteSubmission は届いた内容を消す
func (s *Service) DeleteSubmission(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM submissions WHERE id = ?`, id)
	return err
}
