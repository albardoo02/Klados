package server

import (
	"crypto/sha256"
	"encoding/hex"
	"html/template"
	"net/http"
	"strings"

	"github.com/albardoo02/klados/internal/wiki"
)

// themeStyle は設定した色や丸みを、CSS の変数にする。値は保存するときに確かめてある
func themeStyle(st wiki.Settings) template.CSS {
	var root, light strings.Builder
	if st.Accent != "" {
		root.WriteString("--accent:" + st.Accent + ";")
	}
	if st.Radius != "" {
		root.WriteString("--radius:" + st.Radius + "px;")
	}
	if st.Background != "" {
		// 面や線の色は、背景と文字の色から混ぜて作る
		light.WriteString("--bg:" + st.Background + ";--surface:color-mix(in srgb," + st.Background + " 60%,#fff);--muted:color-mix(in srgb," + st.Background + " 94%,var(--text));" +
			"--line:color-mix(in srgb," + st.Background + " 86%,var(--text));--side-head:color-mix(in srgb," + st.Background + " 88%,var(--text));")
	}
	if st.TextColor != "" {
		light.WriteString("--text:" + st.TextColor + ";--text-sub:color-mix(in srgb," + st.TextColor + " 68%,var(--bg));")
	}
	var out strings.Builder
	if root.Len() > 0 {
		out.WriteString(":root{" + strings.TrimSuffix(root.String(), ";") + "}")
	}
	if light.Len() > 0 {
		l := strings.TrimSuffix(light.String(), ";")
		if st.Dark == "off" {
			out.WriteString(":root{" + l + "}")
		} else { // 暗い表示の色は変えない
			out.WriteString(`:root[data-theme="light"]{` + l + "}@media (prefers-color-scheme:light){:root:not([data-theme=\"dark\"]){" + l + "}}")
		}
	}
	return template.CSS(out.String())
}

// cssVersion は自由に書いた CSS が変わったときに、古いものが使われないようにする印
func cssVersion(st wiki.Settings) string {
	sum := sha256.Sum256([]byte(st.CSS))
	return hex.EncodeToString(sum[:6])
}

func (s *Server) customCSS(w http.ResponseWriter, r *http.Request) {
	st, err := s.svc.Settings(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Header().Set("Cache-Control", "private, max-age=86400")
	_, _ = w.Write([]byte(st.CSS))
}
