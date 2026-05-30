// Package reader implements the public-facing book reading handlers.
package reader

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/andyleap/booker/internal/auth"
	"github.com/andyleap/booker/internal/book"
	"github.com/andyleap/booker/internal/content"
	"github.com/andyleap/booker/internal/httpx"
	"github.com/andyleap/booker/internal/store"
)

// Handlers wires the read-side routes.
type Handlers struct {
	db        *sql.DB
	content   *content.Service
	templates *httpx.Templates
	log       *slog.Logger
}

func NewHandlers(db *sql.DB, c *content.Service, t *httpx.Templates, log *slog.Logger) *Handlers {
	return &Handlers{db: db, content: c, templates: t, log: log}
}

// Register attaches routes onto mux.
func (h *Handlers) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /{$}", h.landing)
	mux.HandleFunc("GET /b/{slug}", h.bookOverview)
	mux.HandleFunc("GET /b/{slug}/{chapterID}", h.chapter)
	mux.HandleFunc("GET /b/{slug}/assets/{path...}", h.asset)
	mux.HandleFunc("GET /b/{slug}/cover", h.cover)
}

// authorizeBook applies the visibility decision tree.
// Returns (book, allowed). Caller writes 404 on !allowed (do not reveal existence).
func (h *Handlers) authorizeBook(w http.ResponseWriter, r *http.Request, slug string) (*store.Book, bool) {
	b, err := store.GetBook(r.Context(), h.db, slug)
	if err != nil {
		http.NotFound(w, r)
		return nil, false
	}
	v := auth.ViewerOf(r)

	// public or unlisted → no auth required.
	if b.IsPublic() || b.IsUnlisted() {
		return b, true
	}
	// authed admin or granted user.
	if v.IsAdmin() {
		return b, true
	}
	if v.IsAuthed() {
		ok, _ := store.HasBookGrant(r.Context(), h.db, slug, v.UserID())
		if ok {
			return b, true
		}
	}
	// Share token cookie (or ?token=).
	if hasValidShareToken(r.Context(), h.db, r, slug) {
		return b, true
	}
	http.NotFound(w, r)
	return nil, false
}

func hasValidShareToken(ctx context.Context, db *sql.DB, r *http.Request, slug string) bool {
	if t := r.URL.Query().Get("token"); t != "" {
		if auth.PeekShareToken(ctx, db, slug, t) {
			return true
		}
	}
	c, err := r.Cookie(auth.ShareTokenCookieName(slug))
	if err == nil && c.Value != "" {
		return auth.PeekShareToken(ctx, db, slug, c.Value)
	}
	return false
}

// ---------- handlers ----------

type landingData struct {
	Title     string
	Viewer    *auth.Viewer
	CSRFValue string
	Books     []*store.Book
}

func (h *Handlers) landing(w http.ResponseWriter, r *http.Request) {
	v := auth.ViewerOf(r)
	books, err := store.ListVisibleBooks(r.Context(), h.db, v.UserID(), v.IsAdmin())
	if err != nil {
		h.log.Error("list books", "err", err)
		http.Error(w, "internal error", 500)
		return
	}
	h.render(w, "landing.tmpl", landingData{
		Title: "books", Viewer: v, CSRFValue: auth.CSRFCookieValue(r),
		Books: books,
	})
}

type bookOverviewData struct {
	Title     string
	Viewer    *auth.Viewer
	CSRFValue string
	Book      *store.Book
	Manifest  *book.Manifest
	CoverURL  string
}

func (h *Handlers) bookOverview(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	b, ok := h.authorizeBook(w, r, slug)
	if !ok {
		return
	}
	m, _, err := h.content.GetManifest(r.Context(), &content.Book{Slug: b.Slug, S3Prefix: b.S3Prefix})
	if err != nil {
		h.log.Warn("manifest", "slug", slug, "err", err)
		http.Error(w, "manifest unavailable", http.StatusServiceUnavailable)
		return
	}
	cover := ""
	if m.Cover != "" {
		cover = "/b/" + b.Slug + "/cover"
	}
	h.render(w, "book.tmpl", bookOverviewData{
		Title:     m.Title,
		Viewer:    auth.ViewerOf(r),
		CSRFValue: auth.CSRFCookieValue(r),
		Book:      b,
		Manifest:  m,
		CoverURL:  cover,
	})
}

type chapterData struct {
	Title     string
	Viewer    *auth.Viewer
	CSRFValue string
	Book      *store.Book
	Manifest  *book.Manifest
	Chapter   *book.Chapter
	HTML      string
	Prev      *book.Chapter
	Next      *book.Chapter
	Index     int
	Total     int
}

func (h *Handlers) chapter(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	chapterID := r.PathValue("chapterID")
	b, ok := h.authorizeBook(w, r, slug)
	if !ok {
		return
	}
	m, manifestETag, err := h.content.GetManifest(r.Context(), &content.Book{Slug: b.Slug, S3Prefix: b.S3Prefix})
	if err != nil {
		h.log.Warn("manifest", "slug", slug, "err", err)
		http.Error(w, "manifest unavailable", http.StatusServiceUnavailable)
		return
	}
	ch := m.FindChapter(chapterID)
	if ch == nil {
		http.NotFound(w, r)
		return
	}
	idx := m.ChapterIndex(chapterID)
	var prev, next *book.Chapter
	if idx > 0 {
		prev = &m.Chapters[idx-1]
	}
	if idx < len(m.Chapters)-1 {
		next = &m.Chapters[idx+1]
	}

	cached, err := h.content.GetChapter(r.Context(), &content.Book{Slug: b.Slug, S3Prefix: b.S3Prefix}, chapterID)
	if err != nil {
		if errors.Is(err, content.ErrChapterNotFound) {
			http.NotFound(w, r)
			return
		}
		_ = store.RecordRenderError(r.Context(), h.db, slug, chapterID, err.Error())
		h.log.Error("render chapter", "slug", slug, "ch", chapterID, "err", err)
		http.Error(w, "render error", 500)
		return
	}

	// Persist freshly seen manifest etag (best-effort).
	if b.ManifestETag != manifestETag {
		_ = store.SetBookManifestETag(r.Context(), h.db, b.Slug, manifestETag)
	}

	htmlBytes, err := ungzip(cached.GZippedHTML)
	if err != nil {
		http.Error(w, "decode error", 500)
		return
	}

	w.Header().Set("ETag", cached.ETag)
	w.Header().Set("Cache-Control", "private, max-age=60, must-revalidate")
	if match := r.Header.Get("If-None-Match"); match != "" && match == cached.ETag {
		w.WriteHeader(http.StatusNotModified)
		return
	}

	h.render(w, "chapter.tmpl", chapterData{
		Title:     ch.Title + " · " + m.Title,
		Viewer:    auth.ViewerOf(r),
		CSRFValue: auth.CSRFCookieValue(r),
		Book:      b,
		Manifest:  m,
		Chapter:   ch,
		HTML:      string(htmlBytes),
		Prev:      prev,
		Next:      next,
		Index:     idx,
		Total:     len(m.Chapters),
	})
}

func (h *Handlers) asset(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	p := r.PathValue("path")
	b, ok := h.authorizeBook(w, r, slug)
	if !ok {
		return
	}
	if strings.Contains(p, "..") {
		http.Error(w, "bad path", 400)
		return
	}
	reader, meta, err := h.content.GetAsset(r.Context(), &content.Book{Slug: b.Slug, S3Prefix: b.S3Prefix}, p)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if meta.ContentType != "" {
		w.Header().Set("Content-Type", meta.ContentType)
	}
	w.Header().Set("Cache-Control", "public, max-age=300")
	io.Copy(w, reader)
}

func (h *Handlers) cover(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	b, ok := h.authorizeBook(w, r, slug)
	if !ok {
		return
	}
	m, _, err := h.content.GetManifest(r.Context(), &content.Book{Slug: b.Slug, S3Prefix: b.S3Prefix})
	if err != nil || m.Cover == "" {
		http.NotFound(w, r)
		return
	}
	reader, meta, err := h.content.GetAsset(r.Context(), &content.Book{Slug: b.Slug, S3Prefix: b.S3Prefix}, m.Cover)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if meta.ContentType != "" {
		w.Header().Set("Content-Type", meta.ContentType)
	}
	w.Header().Set("Cache-Control", "public, max-age=600")
	io.Copy(w, reader)
}

func (h *Handlers) render(w http.ResponseWriter, name string, data any) {
	var buf bytes.Buffer
	if err := h.templates.Render(&buf, name, data); err != nil {
		h.log.Error("render", "tmpl", name, "err", err)
		http.Error(w, "template error", 500)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(buf.Bytes())
}

func ungzip(b []byte) ([]byte, error) {
	gz, err := gzipReader(b)
	if err != nil {
		return nil, err
	}
	return io.ReadAll(gz)
}
