// Package httpx contains router setup, middleware, and shared template loading.
package httpx

import (
	"embed"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"strings"
	"time"
)

// Templates is a thin wrapper around a parsed template set.
type Templates struct {
	t *template.Template
}

// LoadTemplates parses every *.tmpl under the given embedded fs root.
func LoadTemplates(efs embed.FS, root string) (*Templates, error) {
	funcs := template.FuncMap{
		"safeHTML": func(s string) template.HTML { return template.HTML(s) },
		"upper":    strings.ToUpper,
		"add1":     func(i int) int { return i + 1 },
		"unixTime": func(t int64) string {
			if t == 0 {
				return "never"
			}
			return formatRelTime(t)
		},
	}
	t := template.New("").Funcs(funcs)
	err := fs.WalkDir(efs, root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(p, ".tmpl") {
			return nil
		}
		body, err := efs.ReadFile(p)
		if err != nil {
			return err
		}
		name := strings.TrimPrefix(p, root+"/")
		if _, err := t.New(name).Parse(string(body)); err != nil {
			return fmt.Errorf("parse %s: %w", name, err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &Templates{t: t}, nil
}

// Render executes the named template into w with the given data.
func (t *Templates) Render(w io.Writer, name string, data any) error {
	return t.t.ExecuteTemplate(w, name, data)
}

func formatRelTime(unix int64) string {
	t := time.Unix(unix, 0)
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	case d < 30*24*time.Hour:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	default:
		return t.Format("2006-01-02")
	}
}
