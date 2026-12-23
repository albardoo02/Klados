package render

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html/template"
	"strconv"
	"strings"

	"github.com/albardoo02/klados/internal/markup"
)

// FormDef はページに書かれたフォーム（:::form）の定義。送られてきた内容は、これで確かめる
type FormDef struct {
	Name     string      `json:"name"`
	Title    string      `json:"title"`
	Thanks   string      `json:"thanks"`
	Redirect string      `json:"redirect"`
	Fields   []FormField `json:"fields"`
}

// FormField はフォームの項目
type FormField struct {
	Key      string   `json:"key"`
	Label    string   `json:"label"`
	Type     string   `json:"type"`
	Required bool     `json:"required"`
	Options  []string `json:"options,omitempty"`
}

// Hash は定義を見分ける印
func (d FormDef) Hash() string {
	b, _ := json.Marshal(d)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

// FieldTypes は項目の種類
var FieldTypes = []string{"text", "textarea", "email", "tel", "url", "number", "date", "select", "radio", "checkbox"}

func attr(d *markup.Directive, key string) string {
	v, _ := d.Attrs.Get(key)
	return strings.TrimSpace(v)
}

// Forms は文書の中のフォームを返す
func Forms(doc *markup.Document) []FormDef {
	var out []FormDef
	var walk func([]markup.Node)
	walk = func(nodes []markup.Node) {
		for _, n := range nodes {
			if d, ok := n.(*markup.Directive); ok && d.Container {
				if d.Name == "form" {
					out = append(out, formDef(d))
					continue
				}
				walk(d.Children)
			}
		}
	}
	walk(doc.Body)
	return out
}

func formDef(d *markup.Directive) FormDef {
	f := FormDef{Name: attr(d, "name"), Title: strings.TrimSpace(d.Label), Thanks: attr(d, "thanks"), Redirect: attr(d, "redirect")}
	if f.Name == "" {
		f.Name = "contact"
	}
	if f.Title == "" {
		f.Title = "お問い合わせ"
	}
	if _, err := (AttrSpec{Kind: Href}).check(f.Redirect); err != nil {
		f.Redirect = ""
	}
	for i, c := range fieldNodes(d.Children) {
		f.Fields = append(f.Fields, formField(c, i))
	}
	return f
}

// fieldNodes はフォームの中の項目を、段組みなどの中も含めて順に返す
func fieldNodes(nodes []markup.Node) []*markup.Directive {
	var out []*markup.Directive
	for _, n := range nodes {
		if d, ok := n.(*markup.Directive); ok {
			if d.Name == "field" {
				out = append(out, d)
			} else if d.Container && d.Name != "form" {
				out = append(out, fieldNodes(d.Children)...)
			}
		}
	}
	return out
}

func formField(d *markup.Directive, i int) FormField {
	f := FormField{Key: attr(d, "name"), Label: strings.TrimSpace(d.Label), Type: attr(d, "type"), Required: attr(d, "required") == "true" || d.Attrs.Has("required") && attr(d, "required") == ""}
	if f.Label == "" {
		f.Label = "項目 " + strconv.Itoa(i+1)
	}
	if f.Key == "" {
		f.Key = f.Label
	}
	known := false
	for _, t := range FieldTypes {
		known = known || t == f.Type
	}
	if !known {
		f.Type = "text"
	}
	for _, o := range strings.Split(attr(d, "options"), ",") {
		if o = strings.TrimSpace(o); o != "" {
			f.Options = append(f.Options, o)
		}
	}
	return f
}

var formTpl = template.Must(template.New("form").Parse(`
{{define "form"}}<form class="k-form" method="post" action="/forms/{{.Def.Name}}">
<input type="hidden" name="_v" value="{{.Hash}}">
<p class="k-form-trap" aria-hidden="true"><label>ここには書かないでください <input type="text" name="_website" tabindex="-1" autocomplete="off"></label></p>
{{.Children}}<p class="k-form-send"><button type="submit">{{.Submit}}</button></p></form>{{end}}

{{define "field"}}<div class="k-field k-field-{{.F.Type}}">
{{- $f := .F}}{{$name := .Name}}{{$holder := .Placeholder}}{{$rows := .Rows}}
{{- if or (eq .F.Type "radio") (and (eq .F.Type "checkbox") .F.Options)}}<fieldset><legend>{{.F.Label}}{{if .F.Required}} <span class="k-required">必須</span>{{end}}</legend>
{{- range .F.Options}}<label class="k-choice"><input type="{{$f.Type}}" name="{{$name}}" value="{{.}}"{{if and $f.Required (eq $f.Type "radio")}} required{{end}}> {{.}}</label>{{end}}</fieldset>
{{- else if eq .F.Type "checkbox"}}<label class="k-choice"><input type="checkbox" name="{{.Name}}" value="はい"{{if .F.Required}} required{{end}}> {{.F.Label}}{{if .F.Required}} <span class="k-required">必須</span>{{end}}</label>
{{- else}}<label><span>{{.F.Label}}{{if .F.Required}} <span class="k-required">必須</span>{{end}}</span>
{{- if eq .F.Type "textarea"}}<textarea name="{{.Name}}" rows="{{$rows}}" maxlength="5000"{{with $holder}} placeholder="{{.}}"{{end}}{{if .F.Required}} required{{end}}></textarea>
{{- else if eq .F.Type "select"}}<select name="{{.Name}}"{{if .F.Required}} required{{end}}><option value="">選んでください</option>{{range .F.Options}}<option>{{.}}</option>{{end}}</select>
{{- else}}<input type="{{.F.Type}}" name="{{.Name}}" maxlength="500"{{with $holder}} placeholder="{{.}}"{{end}}{{if .F.Required}} required{{end}}{{if eq .F.Type "number"}} step="any"{{end}}>{{end}}</label>{{end}}
{{- with .Help}}<small>{{.}}</small>{{end}}</div>{{end}}
`))

// FieldInput は項目の、送るときの名前を返す。利用者が決めた名前と、こちらの名前がぶつからないようにする
func FieldInput(key string) string { return "f." + key }

func registerForms(r *Renderer) {
	r.Register(&Block{
		Name: "form", Container: true, Title: "フォーム", LabelHint: "題（管理画面と通知に出ます）",
		Attrs: Schema{
			{Name: "name", Kind: String, Default: "contact", Title: "名前（英数字。通知の条件に使います）"},
			{Name: "submit", Kind: String, Default: "送る", Title: "ボタンの文字"},
			{Name: "thanks", Kind: String, Title: "送った後に出す文"},
			{Name: "redirect", Kind: Href, Title: "送った後に開くページ（文の代わり）"},
		},
		Render: func(c *Context) (template.HTML, error) {
			d := formDef(c.Directive)
			if !ValidFormName(d.Name) {
				return "", fmt.Errorf("name には英小文字・数字・- だけを使ってください")
			}
			if len(d.Fields) == 0 {
				c.Issue("項目（::field）がありません")
			}
			seen := map[string]bool{}
			for _, f := range d.Fields {
				if seen[f.Key] {
					c.Issue("同じ名前の項目が 2 つあります: " + f.Key)
				}
				seen[f.Key] = true
				if (f.Type == "select" || f.Type == "radio") && len(f.Options) == 0 {
					c.Issue("「" + f.Label + "」に選択肢（options）がありません")
				}
			}
			for _, a := range []string{"name", "submit"} {
				if c.Attrs[a] == "" {
					c.Attrs[a] = map[string]string{"name": "contact", "submit": "送る"}[a]
				}
			}
			return execTemplate(formTpl.Lookup("form"), map[string]any{"Def": d, "Hash": d.Hash(), "Submit": c.Attrs["submit"], "Children": c.Children()})
		},
	})
	r.Register(&Block{
		Name: "field", Title: "フォームの項目", LabelHint: "項目の名前",
		Attrs: Schema{
			{Name: "type", Kind: Enum, Values: FieldTypes, Default: "text", Title: "種類"},
			{Name: "required", Kind: Bool, Title: "必須にする"},
			{Name: "options", Kind: String, Title: "選択肢（, で区切る）"},
			{Name: "placeholder", Kind: String, Title: "入力例"},
			{Name: "help", Kind: String, Title: "説明"},
			{Name: "rows", Kind: Int, Min: 2, Max: 30, Default: "6", Title: "行の数（長い文のとき）"},
			{Name: "name", Kind: String, Title: "通知の文面で使う名前（空なら項目の名前）"},
		},
		Render: func(c *Context) (template.HTML, error) {
			f := formField(c.Directive, 0)
			return execTemplate(formTpl.Lookup("field"), map[string]any{"F": f, "Name": FieldInput(f.Key), "Placeholder": c.Attrs["placeholder"], "Help": c.Attrs["help"], "Rows": c.Attrs["rows"]})
		},
	})
}

// ValidFormName はフォームの名前として使えるかを返す
func ValidFormName(s string) bool {
	if s == "" || len(s) > 40 {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
			return false
		}
	}
	return true
}
