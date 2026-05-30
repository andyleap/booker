// Package book defines the manifest format for a book in S3.
package book

import (
	"fmt"

	"gopkg.in/yaml.v3"
)

// Manifest is the book.yaml at the root of a book's S3 prefix.
type Manifest struct {
	Title       string                 `yaml:"title"`
	Author      string                 `yaml:"author"`
	Description string                 `yaml:"description"`
	Format      string                 `yaml:"format"` // "markdown" (default)
	Cover       string                 `yaml:"cover"`
	Chapters    []Chapter              `yaml:"chapters"`
	Extras      map[string]any         `yaml:"extras"`
}

// Chapter is one entry in Manifest.Chapters.
type Chapter struct {
	ID    string `yaml:"id"`    // url-safe id, used in URLs and cache keys
	Title string `yaml:"title"`
	Path  string `yaml:"path"`  // path relative to the book's s3 prefix
}

// Parse reads a manifest from YAML bytes and validates required fields.
func Parse(data []byte) (*Manifest, error) {
	var m Manifest
	if err := yaml.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("yaml: %w", err)
	}
	if m.Format == "" {
		m.Format = "markdown"
	}
	if m.Title == "" {
		return nil, fmt.Errorf("manifest missing title")
	}
	if len(m.Chapters) == 0 {
		return nil, fmt.Errorf("manifest has no chapters")
	}
	seen := map[string]bool{}
	for i, ch := range m.Chapters {
		if ch.ID == "" {
			return nil, fmt.Errorf("chapter %d missing id", i)
		}
		if ch.Path == "" {
			return nil, fmt.Errorf("chapter %s missing path", ch.ID)
		}
		if seen[ch.ID] {
			return nil, fmt.Errorf("duplicate chapter id %s", ch.ID)
		}
		seen[ch.ID] = true
		if ch.Title == "" {
			m.Chapters[i].Title = ch.ID
		}
	}
	return &m, nil
}

// FindChapter returns the chapter with the matching id, or nil.
func (m *Manifest) FindChapter(id string) *Chapter {
	for i := range m.Chapters {
		if m.Chapters[i].ID == id {
			return &m.Chapters[i]
		}
	}
	return nil
}

// ChapterIndex returns the index of the chapter with the given id, or -1.
func (m *Manifest) ChapterIndex(id string) int {
	for i := range m.Chapters {
		if m.Chapters[i].ID == id {
			return i
		}
	}
	return -1
}
