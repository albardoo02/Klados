package render

import (
	"fmt"
	"html/template"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/albardoo02/klados/internal/markup"
)

// Kind は属性の型
type Kind int

const (
	String Kind = iota
	Int
	Bool
	Enum
	Color // テーマの色名か #rgb
	Src   // media/<name> か https:// の URL
	Href  // ページ内・サイト内のパスか http(s) の URL
)

// AttrSpec は属性 1 つの定義。編集画面のフォームもこれから作る
type AttrSpec struct {
	Name     string
	Kind     Kind
	Required bool
	Values   []string // Enum の選択肢
	Default  string
	Min, Max int    // Int の範囲（両方 0 なら制限なし）
	Title    string // 編集画面での表示名。空なら Name
}

// Schema はブロックの属性定義
type Schema []AttrSpec

// Values は検証済みの属性
type Values map[string]string

// Bool は真偽属性を返す
func (v Values) Bool(k string) bool { return v[k] == "true" }

// Int は整数属性を返す
func (v Values) Int(k string) int { n, _ := strconv.Atoi(v[k]); return n }

// Block はブロックディレクティブの定義
type Block struct {
	Name      string
	Container bool
	Attrs     Schema
	// ここから下は編集画面のための説明。無くてもよい
	Title     string // 表示名。空なら Name
	LabelHint string // ラベル（[…]）の使い道。空ならラベルを使わない
	Child     string // 中に置けるブロックを 1 種類に限るとき、その名前（columns の column など）
	Parent    string // 決まったブロックの中にだけ置けるとき、その名前
	Render    func(*Context) (template.HTML, error)
}

// InlineBlock はテキストディレクティブ（:name[…]{…}）の定義
type InlineBlock struct {
	Name  string
	Attrs Schema
	// Markup が true なら、ラベルを Markdown として描画した安全な HTML を Render の label に渡す。
	// false なら書かれた文字のまま渡すので、Render でエスケープすること
	Markup bool
	Render func(label string, v Values, r *Renderer) (template.HTML, error)
}

// Context はブロックの描画に渡す情報
type Context struct {
	st        *state
	Directive *markup.Directive
	Attrs     Values
}

// Children は子ノードを描画する
func (c *Context) Children() template.HTML { return c.st.renderChildren(c.Directive.Children) }

// Headings はページ全体の見出しを返す
func (c *Context) Headings() []Heading { return c.st.headings }

// Issue は描画中に見つかった問題を記録する
func (c *Context) Issue(msg string) { c.st.issue(c.Directive.Line, c.Directive.Name+": "+msg) }

// MediaURL はメディアの参照を URL にする
func (c *Context) MediaURL(src string) string { return c.st.r.mediaURL(src) }

// Register はブロックを登録する（同じ名前なら置き換える）
func (r *Renderer) Register(b *Block) { r.blocks[b.Name] = b }

// RegisterInline はテキストディレクティブを登録する
func (r *Renderer) RegisterInline(b *InlineBlock) { r.inline[b.Name] = b }

// Blocks は登録済みのブロック定義を返す（編集画面用）
func (r *Renderer) Blocks() map[string]*Block { return r.blocks }

var (
	hexColorRe   = regexp.MustCompile(`^#(?:[0-9a-fA-F]{3}|[0-9a-fA-F]{4}|[0-9a-fA-F]{6}|[0-9a-fA-F]{8})$`)
	themeColors  = []string{"red", "blue", "green", "yellow", "purple", "pink", "orange", "gray", "black", "white", "cyan", "surface", "muted", "accent"}
	themeColorOK = func() map[string]bool {
		m := map[string]bool{}
		for _, c := range themeColors {
			m[c] = true
		}
		return m
	}()
)

// validate は属性を検証する。不正な属性は捨てて既定値を使い、理由を返す
func (s Schema) validate(attrs markup.Attrs) (Values, []string) {
	vals := Values{}
	var errs []string
	known := map[string]bool{}
	for _, spec := range s {
		known[spec.Name] = true
		raw, ok := attrs.Get(spec.Name)
		if !ok {
			if spec.Required {
				errs = append(errs, spec.Name+" は必須です")
			}
			if spec.Default != "" {
				vals[spec.Name] = spec.Default
			}
			continue
		}
		v, err := spec.check(raw)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s=%q: %v", spec.Name, raw, err))
			if spec.Default != "" {
				vals[spec.Name] = spec.Default
			}
			continue
		}
		vals[spec.Name] = v
	}
	for _, a := range attrs {
		if !known[a.Key] {
			errs = append(errs, "知らない属性です: "+a.Key)
		}
	}
	return vals, errs
}

func (spec AttrSpec) check(raw string) (string, error) {
	switch spec.Kind {
	case Int:
		n, err := strconv.Atoi(raw)
		if err != nil {
			return "", fmt.Errorf("整数ではありません")
		}
		if (spec.Min != 0 || spec.Max != 0) && (n < spec.Min || n > spec.Max) {
			return "", fmt.Errorf("%d〜%d の範囲で指定してください", spec.Min, spec.Max)
		}
		return strconv.Itoa(n), nil
	case Bool:
		switch raw {
		case "true", "":
			return "true", nil
		case "false":
			return "false", nil
		}
		return "", fmt.Errorf("true か false を指定してください")
	case Enum:
		for _, v := range spec.Values {
			if v == raw {
				return raw, nil
			}
		}
		return "", fmt.Errorf("%s のどれかを指定してください", strings.Join(spec.Values, " / "))
	case Color:
		if themeColorOK[raw] || hexColorRe.MatchString(raw) {
			return raw, nil
		}
		return "", fmt.Errorf("テーマの色名か #rgb 形式で指定してください")
	case Src:
		if strings.HasPrefix(raw, "media/") && len(raw) > len("media/") && !strings.Contains(raw, "..") {
			return raw, nil
		}
		if u, err := url.Parse(raw); err == nil && u.Scheme == "https" && u.Host != "" {
			return raw, nil
		}
		return "", fmt.Errorf("media/ で始まる名前か https:// の URL を指定してください")
	case Href:
		if strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//") || strings.HasPrefix(raw, "#") {
			return raw, nil
		}
		if u, err := url.Parse(raw); err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" {
			return raw, nil
		}
		return "", fmt.Errorf("/ で始まるパスか http(s):// の URL を指定してください")
	}
	return raw, nil
}

func (r *Renderer) mediaURL(src string) string {
	if strings.HasPrefix(src, "media/") {
		return r.opts.MediaURL(strings.TrimPrefix(src, "media/"))
	}
	return src
}

// colorAttr は色をクラス名か style にする（テーマの色はクラス、#rgb は style）
func colorAttr(prefix, v string) (class string, style string) {
	if v == "" {
		return "", ""
	}
	if themeColorOK[v] {
		return "k-" + prefix + "-" + v, ""
	}
	prop := map[string]string{"c": "color", "bg": "background-color"}[prefix]
	return "", prop + ":" + v
}

func execTemplate(t *template.Template, data any) (template.HTML, error) {
	var b strings.Builder
	if err := t.Execute(&b, data); err != nil {
		return "", err
	}
	return template.HTML(b.String()), nil
}

var tpl = template.Must(template.New("blocks").Funcs(template.FuncMap{
	"css": func(s string) template.CSS { return template.CSS(s) },
}).Parse(`
{{define "section"}}<section class="k-section{{if .Bg}} k-bg-{{.Bg}}{{end}}{{if .Pad}} k-pad-{{.Pad}}{{end}}{{if .Align}} k-text-{{.Align}}{{end}}">
{{.Children}}</section>{{end}}

{{define "columns"}}<div class="k-columns k-columns-{{.Ratio}}">
{{.Children}}</div>{{end}}

{{define "column"}}<div class="k-column">
{{.Children}}</div>{{end}}

{{define "hero"}}<section class="k-hero k-hero-{{.Height}} k-text-{{.Align}}{{if .Image}} k-hero-image{{end}}">
{{- if .Image}}<img class="k-hero-bg" src="{{.Image}}" alt="">{{end}}<div class="k-hero-in">
{{.Children}}</div></section>{{end}}

{{define "cards"}}<div class="k-cards k-cols-{{.Cols}}">
{{.Children}}</div>{{end}}

{{define "card"}}<div class="k-card">{{if .Image}}<img class="k-card-image" src="{{.Image}}" alt="" loading="lazy">{{end}}<div class="k-card-in">
{{- if .Title}}<p class="k-card-title">{{if .Href}}<a href="{{.Href}}">{{.Title}}</a>{{else}}{{.Title}}{{end}}</p>{{end}}
{{.Children}}</div></div>{{end}}

{{define "gallery"}}<div class="k-gallery k-cols-{{.Cols}}">
{{.Children}}</div>{{end}}

{{define "image"}}<figure class="k-image{{if .Align}} k-align-{{.Align}}{{end}}{{if .Frame}} k-frame-{{.Frame}}{{end}}">
{{- if .Link}}<a href="{{.Link}}">{{end -}}
<img src="{{.Src}}" alt="{{.Alt}}"{{if .Width}} width="{{.Width}}"{{end}}{{if .Height}} height="{{.Height}}"{{end}} loading="lazy">
{{- if .Link}}</a>{{end -}}
{{if .Caption}}<figcaption>{{.Caption}}</figcaption>{{end}}</figure>{{end}}

{{define "note"}}<div class="k-note k-note-{{.Type}}"><p class="k-note-title">{{.Title}}</p>
{{.Children}}</div>{{end}}

{{define "details"}}<details class="k-details"{{if .Open}} open{{end}}><summary>{{.Summary}}</summary>
{{.Children}}</details>{{end}}

{{define "toc"}}<nav class="k-toc"><p class="k-toc-title">目次</p><ol>
{{- range .Items}}<li class="k-toc-{{.Level}}"><a href="#{{.ID}}">{{.Text}}</a></li>{{end -}}
</ol></nav>{{end}}

{{define "spacer"}}<div class="k-spacer k-spacer-{{.Size}}" aria-hidden="true"></div>{{end}}

{{define "button"}}<p class="k-button-wrap"><a class="k-button k-button-{{.Style}}" href="{{.Href}}">{{.Label}}</a></p>{{end}}

{{define "embed"}}<div class="k-embed"><iframe src="{{.Src}}" title="{{.Title}}" loading="lazy" allowfullscreen referrerpolicy="strict-origin-when-cross-origin"></iframe></div>{{end}}

{{define "span"}}<span{{if .Class}} class="{{.Class}}"{{end}}{{if .Style}} style="{{css .Style}}"{{end}}>{{.Text}}</span>{{end}}

{{define "inline-image"}}<img class="k-inline-image" src="{{.Src}}" alt="{{.Alt}}"{{if .Width}} width="{{.Width}}"{{end}}{{if .Height}} height="{{.Height}}"{{end}} loading="lazy">{{end}}
`))

func block(name string) *template.Template { return tpl.Lookup(name) }

var youtubeRe = regexp.MustCompile(`^https://(?:www\.)?(?:youtube\.com/watch\?v=|youtu\.be/|youtube\.com/embed/)([A-Za-z0-9_-]{11})`)

var imageSchema = Schema{
	{Name: "src", Kind: Src, Required: true},
	{Name: "alt", Kind: String},
	{Name: "align", Kind: Enum, Values: []string{"left", "right", "center", "none"}},
	{Name: "width", Kind: Int, Min: 1, Max: 4096},
	{Name: "height", Kind: Int, Min: 1, Max: 4096},
	{Name: "frame", Kind: Enum, Values: []string{"thumb", "frame", "frameless", "border"}},
	{Name: "link", Kind: Href},
}

func registerBuiltins(r *Renderer) {
	r.Register(&Block{
		Name: "section", Container: true,
		Attrs: Schema{
			{Name: "bg", Kind: Enum, Values: []string{"surface", "muted", "accent"}},
			{Name: "pad", Kind: Enum, Values: []string{"sm", "md", "lg"}},
			{Name: "align", Kind: Enum, Values: []string{"left", "center"}},
		},
		Render: func(c *Context) (template.HTML, error) {
			return execTemplate(block("section"), map[string]any{"Bg": c.Attrs["bg"], "Pad": c.Attrs["pad"], "Align": c.Attrs["align"], "Children": c.Children()})
		},
	})
	r.Register(&Block{
		Name: "columns", Container: true,
		Attrs: Schema{{Name: "ratio", Kind: Enum, Values: []string{"1:1", "2:1", "1:2", "1:1:1"}, Default: "1:1"}},
		Render: func(c *Context) (template.HTML, error) {
			for _, ch := range c.Directive.Children {
				switch t := ch.(type) {
				case *markup.Directive:
					if t.Name != "column" {
						c.Issue("columns の中には :::column だけを置いてください")
					}
				case *markup.Markdown:
					if strings.TrimSpace(t.Source) != "" {
						c.Issue("columns の中には :::column だけを置いてください")
					}
				}
			}
			ratio := strings.ReplaceAll(c.Attrs["ratio"], ":", "-")
			return execTemplate(block("columns"), map[string]any{"Ratio": ratio, "Children": c.Children()})
		},
	})
	r.Register(&Block{
		Name: "column", Container: true,
		Render: func(c *Context) (template.HTML, error) {
			return execTemplate(block("column"), map[string]any{"Children": c.Children()})
		},
	})
	r.Register(&Block{
		Name: "hero", Container: true,
		Attrs: Schema{
			{Name: "image", Kind: Src},
			{Name: "height", Kind: Enum, Values: []string{"sm", "md", "lg"}, Default: "md"},
			{Name: "align", Kind: Enum, Values: []string{"left", "center"}, Default: "center"},
		},
		Render: func(c *Context) (template.HTML, error) {
			return execTemplate(block("hero"), map[string]any{"Image": c.MediaURL(c.Attrs["image"]), "Height": c.Attrs["height"], "Align": c.Attrs["align"], "Children": c.Children()})
		},
	})
	r.Register(&Block{
		Name: "cards", Container: true,
		Attrs: Schema{{Name: "cols", Kind: Enum, Values: []string{"2", "3", "4"}, Default: "3"}},
		Render: func(c *Context) (template.HTML, error) {
			for _, ch := range c.Directive.Children {
				d, ok := ch.(*markup.Directive)
				if m, isText := ch.(*markup.Markdown); ok && d.Name != "card" || isText && strings.TrimSpace(m.Source) != "" {
					c.Issue("cards の中には :::card だけを置いてください")
				}
			}
			return execTemplate(block("cards"), map[string]any{"Cols": c.Attrs["cols"], "Children": c.Children()})
		},
	})
	r.Register(&Block{
		Name: "card", Container: true,
		Attrs: Schema{{Name: "image", Kind: Src}, {Name: "href", Kind: Href}},
		Render: func(c *Context) (template.HTML, error) {
			return execTemplate(block("card"), map[string]any{"Title": c.Directive.Label, "Image": c.MediaURL(c.Attrs["image"]), "Href": c.Attrs["href"], "Children": c.Children()})
		},
	})
	r.Register(&Block{
		Name: "gallery", Container: true,
		Attrs: Schema{{Name: "cols", Kind: Enum, Values: []string{"2", "3", "4"}, Default: "3"}},
		Render: func(c *Context) (template.HTML, error) {
			return execTemplate(block("gallery"), map[string]any{"Cols": c.Attrs["cols"], "Children": c.Children()})
		},
	})
	r.Register(&Block{
		Name: "image", Attrs: imageSchema,
		Render: func(c *Context) (template.HTML, error) {
			if c.Attrs["src"] == "" {
				return "", fmt.Errorf("画像がありません")
			}
			alt := c.Attrs["alt"]
			if alt == "" {
				alt = c.Directive.Label
			}
			return execTemplate(block("image"), map[string]any{
				"Src": c.MediaURL(c.Attrs["src"]), "Alt": alt, "Caption": c.Directive.Label,
				"Align": c.Attrs["align"], "Frame": c.Attrs["frame"], "Link": c.Attrs["link"],
				"Width": c.Attrs["width"], "Height": c.Attrs["height"],
			})
		},
	})
	r.Register(&Block{
		Name: "note", Container: true,
		Attrs: Schema{
			{Name: "type", Kind: Enum, Values: []string{"note", "tip", "important", "warning", "caution"}, Default: "note"},
			{Name: "title", Kind: String},
		},
		Render: func(c *Context) (template.HTML, error) {
			title := c.Attrs["title"]
			if title == "" {
				title = c.Directive.Label
			}
			if title == "" {
				title = alertTitles[c.Attrs["type"]]
			}
			return execTemplate(block("note"), map[string]any{"Type": c.Attrs["type"], "Title": title, "Children": c.Children()})
		},
	})
	r.Register(&Block{
		Name: "details", Container: true,
		Attrs: Schema{{Name: "open", Kind: Bool}},
		Render: func(c *Context) (template.HTML, error) {
			summary := c.Directive.Label
			if summary == "" {
				summary = "詳細"
			}
			return execTemplate(block("details"), map[string]any{"Open": c.Attrs.Bool("open"), "Summary": summary, "Children": c.Children()})
		},
	})
	r.Register(&Block{
		Name:  "toc",
		Attrs: Schema{{Name: "depth", Kind: Int, Min: 1, Max: 6, Default: "3"}},
		Render: func(c *Context) (template.HTML, error) {
			depth := c.Attrs.Int("depth")
			var items []Heading
			for _, h := range c.Headings() {
				if h.Level <= depth {
					items = append(items, h)
				}
			}
			return execTemplate(block("toc"), map[string]any{"Items": items})
		},
	})
	r.Register(&Block{
		Name:  "spacer",
		Attrs: Schema{{Name: "size", Kind: Enum, Values: []string{"sm", "md", "lg"}, Default: "md"}},
		Render: func(c *Context) (template.HTML, error) {
			return execTemplate(block("spacer"), map[string]any{"Size": c.Attrs["size"]})
		},
	})
	r.Register(&Block{
		Name: "button",
		Attrs: Schema{
			{Name: "href", Kind: Href, Required: true},
			{Name: "style", Kind: Enum, Values: []string{"primary", "secondary"}, Default: "primary"},
		},
		Render: func(c *Context) (template.HTML, error) {
			if c.Attrs["href"] == "" {
				return "", fmt.Errorf("リンク先がありません")
			}
			label := c.Directive.Label
			if label == "" {
				label = c.Attrs["href"]
			}
			return execTemplate(block("button"), map[string]any{"Href": c.Attrs["href"], "Style": c.Attrs["style"], "Label": label})
		},
	})
	r.Register(&Block{
		Name:  "embed",
		Attrs: Schema{{Name: "src", Kind: Src, Required: true}},
		Render: func(c *Context) (template.HTML, error) {
			m := youtubeRe.FindStringSubmatch(c.Attrs["src"])
			if m == nil {
				return "", fmt.Errorf("埋め込めるのは YouTube の動画だけです")
			}
			return execTemplate(block("embed"), map[string]any{
				"Src": "https://www.youtube-nocookie.com/embed/" + m[1], "Title": c.Directive.Label,
			})
		},
	})

	r.RegisterInline(&InlineBlock{
		Name:   "span",
		Markup: true,
		Attrs: Schema{
			{Name: "color", Kind: Color},
			{Name: "bg", Kind: Color},
			{Name: "underline", Kind: Bool},
		},
		Render: func(label string, v Values, _ *Renderer) (template.HTML, error) {
			var classes, styles []string
			for _, p := range [][2]string{{"c", v["color"]}, {"bg", v["bg"]}} {
				cl, st := colorAttr(p[0], p[1])
				if cl != "" {
					classes = append(classes, cl)
				}
				if st != "" {
					styles = append(styles, st)
				}
			}
			if v.Bool("underline") {
				classes = append(classes, "k-underline")
			}
			return execTemplate(block("span"), map[string]any{
				"Class": strings.Join(classes, " "), "Style": strings.Join(styles, ";"), "Text": template.HTML(label),
			})
		},
	})
	r.RegisterInline(&InlineBlock{
		Name:  "image",
		Attrs: imageSchema,
		Render: func(label string, v Values, r *Renderer) (template.HTML, error) {
			if v["src"] == "" {
				return "", fmt.Errorf("画像がありません")
			}
			alt := v["alt"]
			if alt == "" {
				alt = label
			}
			return execTemplate(block("inline-image"), map[string]any{
				"Src": r.mediaURL(v["src"]), "Alt": alt, "Width": v["width"], "Height": v["height"],
			})
		},
	})
}
