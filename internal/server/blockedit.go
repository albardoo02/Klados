package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"sort"
	"strings"

	"github.com/albardoo02/klados/internal/render"
	"github.com/albardoo02/klados/internal/wiki"
)

// ブロックの編集画面。見た目の上で部品を選んで並べ替え、保存するのは Markdown のまま。
// 描画も記法の読み書きもサーバーだけが行い、画面の JavaScript は部品の一覧を動かすだけにする。

type blockInfo struct {
	Name      string     `json:"name"`
	Title     string     `json:"title"`
	Container bool       `json:"container"`
	Label     string     `json:"label"`
	Child     string     `json:"child"`
	Parent    string     `json:"parent"`
	Attrs     []attrInfo `json:"attrs"`
}

type attrInfo struct {
	Name     string   `json:"name"`
	Title    string   `json:"title"`
	Kind     string   `json:"kind"`
	Required bool     `json:"required"`
	Values   []string `json:"values"`
	Default  string   `json:"default"`
	Min      int      `json:"min"`
	Max      int      `json:"max"`
}

var kindNames = map[render.Kind]string{render.String: "text", render.Int: "int", render.Bool: "bool", render.Enum: "enum", render.Color: "text", render.Src: "src", render.Href: "href"}

func (s *Server) blockInfos() []blockInfo {
	var out []blockInfo
	for name, b := range s.svc.Renderer().Blocks() {
		i := blockInfo{Name: name, Title: s.svc.Renderer().BlockTitle(name), Container: b.Container, Label: b.LabelHint, Child: b.Child, Parent: b.Parent, Attrs: []attrInfo{}}
		for _, a := range b.Attrs {
			t := a.Title
			if t == "" {
				t = a.Name
			}
			i.Attrs = append(i.Attrs, attrInfo{Name: a.Name, Title: t, Kind: kindNames[a.Kind], Required: a.Required, Values: a.Values, Default: a.Default, Min: a.Min, Max: a.Max})
		}
		out = append(out, i)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

type blockEditData struct {
	Slug   string
	Base   int64
	Exists bool
	View   *wiki.EditView
	Blocks []blockInfo
}

func (s *Server) blockEditor(w http.ResponseWriter, r *http.Request) {
	slug, ok := s.slugParam(w, r, "/blocks/")
	if !ok {
		return
	}
	if err := s.svc.CanEdit(r.Context(), userFrom(r), slug); err != nil {
		s.fail(w, r, err)
		return
	}
	d := blockEditData{Slug: slug, Blocks: s.blockInfos()}
	source := strings.Replace(newPageTemplate, "%s", yamlQuote(defaultTitle(slug)), 1)
	page, err := s.svc.Page(r.Context(), slug)
	switch {
	case err == nil:
		source, d.Base, d.Exists = page.Source, page.RevisionID, true
	case !errors.Is(err, wiki.ErrNotFound):
		s.fail(w, r, err)
		return
	}
	doc, err := wiki.ParseEdit(source)
	if err == nil {
		d.View, err = s.svc.Edit(r.Context(), doc)
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	d.View.HTML = inertForms(d.View.HTML)
	s.render(w, r, http.StatusOK, "blocks", "ブロックで編集: "+slug, d)
}

// blockRender は編集中の内容を受け取り、本文と見た目を返す
func (s *Server) blockRender(w http.ResponseWriter, r *http.Request) {
	reply := func(code int, v any) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	var d wiki.EditDoc
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&d); err != nil {
		reply(http.StatusBadRequest, map[string]string{"error": "送信内容を読めません"})
		return
	}
	if !validNodes(d.Nodes, 0) {
		reply(http.StatusUnprocessableEntity, map[string]string{"error": "ブロックの入れ子が深すぎるか、名前が正しくありません"})
		return
	}
	v, err := s.svc.Edit(r.Context(), d)
	if err != nil {
		reply(http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
		return
	}
	v.HTML = inertForms(v.HTML)
	reply(http.StatusOK, v)
}

const maxBlockDepth = 20

var blockNameRe = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]*$`)

func validNodes(nodes []wiki.EditNode, depth int) bool {
	if depth > maxBlockDepth {
		return false
	}
	for _, n := range nodes {
		if n.Name != "" && !blockNameRe.MatchString(n.Name) {
			return false
		}
		for _, a := range n.Attrs {
			if !blockNameRe.MatchString(a.Key) {
				return false
			}
		}
		if !validNodes(n.Children, depth+1) {
			return false
		}
	}
	return true
}
