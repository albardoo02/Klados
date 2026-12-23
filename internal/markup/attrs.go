package markup

import (
	"errors"
	"strings"
)

// Attr はディレクティブの属性 1 つ。Flag は値なしの真偽属性（{underline}）
type Attr struct {
	Key   string
	Value string
	Flag  bool
}

// Attrs は書かれた順を保つ属性の並び
type Attrs []Attr

// Get は属性の値を返す。真偽属性は "true" を返す
func (a Attrs) Get(key string) (string, bool) {
	for _, at := range a {
		if at.Key == key {
			if at.Flag {
				return "true", true
			}
			return at.Value, true
		}
	}
	return "", false
}

// Has は属性があるかを返す
func (a Attrs) Has(key string) bool {
	_, ok := a.Get(key)
	return ok
}

var errAttrs = errors.New("invalid attributes")

// parseAttrs は s[0]=='{' から始まる属性を読み、読んだバイト数を返す。
//
//	{key="value" key='value' key=value flag}
//
// 値の中の &quot; は " として読む。
func parseAttrs(s string) (Attrs, int, error) {
	if !strings.HasPrefix(s, "{") {
		return nil, 0, errAttrs
	}
	var attrs Attrs
	seen := map[string]bool{}
	i := 1
	for {
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i >= len(s) {
			return nil, 0, errAttrs
		}
		if s[i] == '}' {
			return attrs, i + 1, nil
		}
		key := nameRe.FindString(s[i:])
		if key == "" || seen[key] {
			return nil, 0, errAttrs
		}
		seen[key] = true
		i += len(key)
		if i < len(s) && s[i] == '=' {
			i++
			if i >= len(s) {
				return nil, 0, errAttrs
			}
			var val string
			if q := s[i]; q == '"' || q == '\'' {
				end := strings.IndexByte(s[i+1:], q)
				if end < 0 {
					return nil, 0, errAttrs
				}
				val = s[i+1 : i+1+end]
				i += end + 2
			} else {
				start := i
				for i < len(s) && s[i] != ' ' && s[i] != '\t' && s[i] != '}' && s[i] != '"' && s[i] != '\'' {
					i++
				}
				if i == start {
					return nil, 0, errAttrs
				}
				val = s[start:i]
			}
			attrs = append(attrs, Attr{Key: key, Value: strings.ReplaceAll(val, "&quot;", `"`)})
		} else {
			attrs = append(attrs, Attr{Key: key, Flag: true})
		}
		if i < len(s) && s[i] != ' ' && s[i] != '\t' && s[i] != '}' {
			return nil, 0, errAttrs
		}
	}
}

// ParseAttrs は {…} 形式の属性を読む（インラインのディレクティブ用）
func ParseAttrs(s string) (Attrs, int, error) { return parseAttrs(s) }

// String は正規形（key="value"、真偽属性は key のみ）で書き出す
func (a Attrs) String() string {
	if len(a) == 0 {
		return ""
	}
	parts := make([]string, len(a))
	for i, at := range a {
		if at.Flag {
			parts[i] = at.Key
		} else {
			parts[i] = at.Key + `="` + strings.ReplaceAll(at.Value, `"`, "&quot;") + `"`
		}
	}
	return "{" + strings.Join(parts, " ") + "}"
}
