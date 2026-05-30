// Package markdown is a goldmark-based Renderer.
package markdown

import (
	"bytes"
	"context"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/text"

	"github.com/andyleap/booker/internal/render"
)

// Renderer is the goldmark-backed markdown renderer.
type Renderer struct {
	md goldmark.Markdown
}

// New constructs a Renderer with GFM + footnotes + auto-anchored headings.
func New() *Renderer {
	md := goldmark.New(
		goldmark.WithExtensions(
			extension.GFM,
			extension.Footnote,
			extension.Typographer,
		),
		goldmark.WithParserOptions(
			parser.WithAutoHeadingID(),
		),
		goldmark.WithRendererOptions(
			html.WithHardWraps(),
			html.WithXHTML(),
			html.WithUnsafe(), // we trust our own content
		),
	)
	return &Renderer{md: md}
}

func (r *Renderer) Name() string { return "markdown" }

func (r *Renderer) RenderChapter(_ context.Context, src []byte, opts render.RenderOpts) (render.RenderedChapter, error) {
	reader := text.NewReader(src)
	pc := parser.NewContext()
	doc := r.md.Parser().Parse(reader, parser.WithContext(pc))

	// Extract title from first H1 and collect headings.
	var title string
	var headings []render.Heading
	wordCount := 0

	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch v := n.(type) {
		case *ast.Heading:
			text := nodeText(v, src)
			id, _ := v.AttributeString("id")
			idStr := ""
			if b, ok := id.([]byte); ok {
				idStr = string(b)
			}
			if v.Level == 1 && title == "" {
				title = text
			}
			headings = append(headings, render.Heading{
				Level: v.Level,
				Text:  text,
				ID:    idStr,
			})
		case *ast.Text:
			wordCount += countWords(string(v.Segment.Value(src)))
		}
		return ast.WalkContinue, nil
	})

	var buf bytes.Buffer
	if err := r.md.Renderer().Render(&buf, src, doc); err != nil {
		return render.RenderedChapter{}, err
	}

	htmlBytes := buf.Bytes()
	// Rewrite relative asset URLs if a resolver is provided.
	if opts.AssetURL != nil {
		htmlBytes = rewriteAssets(htmlBytes, opts.AssetURL)
	}

	return render.RenderedChapter{
		HTML:      htmlBytes,
		Title:     title,
		WordCount: wordCount,
		Headings:  headings,
	}, nil
}

func nodeText(n ast.Node, src []byte) string {
	var sb strings.Builder
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		if t, ok := c.(*ast.Text); ok {
			sb.Write(t.Segment.Value(src))
		} else {
			sb.WriteString(nodeText(c, src))
		}
	}
	return strings.TrimSpace(sb.String())
}

func countWords(s string) int {
	n := 0
	inWord := false
	for _, r := range s {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' {
			if inWord {
				n++
				inWord = false
			}
		} else {
			inWord = true
		}
	}
	if inWord {
		n++
	}
	return n
}

// rewriteAssets walks the HTML and rewrites src="..." attributes on <img> tags
// whose values are relative paths. Intentionally simple — goldmark output is well-formed.
func rewriteAssets(htmlBytes []byte, resolve func(string) string) []byte {
	const needle = `<img `
	out := bytes.Buffer{}
	out.Grow(len(htmlBytes))
	i := 0
	for {
		idx := bytes.Index(htmlBytes[i:], []byte(needle))
		if idx < 0 {
			out.Write(htmlBytes[i:])
			break
		}
		out.Write(htmlBytes[i : i+idx+len(needle)])
		// find the closing '>'
		j := i + idx + len(needle)
		end := bytes.IndexByte(htmlBytes[j:], '>')
		if end < 0 {
			out.Write(htmlBytes[j:])
			break
		}
		tag := htmlBytes[j : j+end]
		out.Write(rewriteImgSrc(tag, resolve))
		out.WriteByte('>')
		i = j + end + 1
	}
	return out.Bytes()
}

func rewriteImgSrc(tag []byte, resolve func(string) string) []byte {
	const srcKey = `src="`
	idx := bytes.Index(tag, []byte(srcKey))
	if idx < 0 {
		return tag
	}
	start := idx + len(srcKey)
	endRel := bytes.IndexByte(tag[start:], '"')
	if endRel < 0 {
		return tag
	}
	end := start + endRel
	src := string(tag[start:end])
	if isAbsoluteURL(src) {
		return tag
	}
	resolved := resolve(src)
	out := bytes.Buffer{}
	out.Grow(len(tag) + len(resolved))
	out.Write(tag[:start])
	out.WriteString(resolved)
	out.Write(tag[end:])
	return out.Bytes()
}

func isAbsoluteURL(s string) bool {
	return strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "//") || strings.HasPrefix(s, "data:")
}

