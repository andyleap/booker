// Package render defines the Renderer interface plus shared types.
package render

import (
	"context"
	"fmt"
	"sync"
)

// Renderer converts a chapter's source bytes into HTML.
type Renderer interface {
	Name() string
	RenderChapter(ctx context.Context, src []byte, opts RenderOpts) (RenderedChapter, error)
}

// RenderOpts carries per-render context (chapter id, asset URL resolver).
type RenderOpts struct {
	BookSlug  string
	ChapterID string
	// AssetURL rewrites a relative asset path (e.g. "images/foo.png") into an absolute URL.
	AssetURL func(relPath string) string
}

// RenderedChapter is the output of a chapter render.
type RenderedChapter struct {
	HTML      []byte
	Title     string
	WordCount int
	Headings  []Heading
}

// Heading is one entry in the in-chapter table of contents.
type Heading struct {
	Level int    // 1..6
	Text  string
	ID    string // anchor id ("#h-...")
}

// Registry is a name -> Renderer map. Populate at startup, read concurrently.
type Registry struct {
	mu  sync.RWMutex
	all map[string]Renderer
}

func NewRegistry() *Registry { return &Registry{all: map[string]Renderer{}} }

func (r *Registry) Register(rd Renderer) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.all[rd.Name()] = rd
}

func (r *Registry) Get(name string) (Renderer, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	rd, ok := r.all[name]
	if !ok {
		return nil, fmt.Errorf("renderer %q not registered", name)
	}
	return rd, nil
}
