// Package api implements the JSON endpoints used by the reader JS (progress, bookmarks).
package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/andyleap/booker/internal/auth"
	"github.com/andyleap/booker/internal/store"
)

type Handlers struct {
	db  *sql.DB
	log *slog.Logger
}

func NewHandlers(db *sql.DB, log *slog.Logger) *Handlers {
	return &Handlers{db: db, log: log}
}

func (h *Handlers) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/me", h.me)

	mux.HandleFunc("GET /api/books/{slug}/progress", h.getProgress)
	mux.HandleFunc("PUT /api/books/{slug}/progress", h.putProgress)

	mux.HandleFunc("GET /api/books/{slug}/bookmarks", h.listBookmarks)
	mux.HandleFunc("POST /api/books/{slug}/bookmarks", h.createBookmark)
	mux.HandleFunc("DELETE /api/books/{slug}/bookmarks/{id}", h.deleteBookmark)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if v != nil {
		_ = json.NewEncoder(w).Encode(v)
	}
}

func (h *Handlers) me(w http.ResponseWriter, r *http.Request) {
	v := auth.ViewerOf(r)
	if !v.IsAuthed() {
		writeJSON(w, 200, map[string]any{"user": nil})
		return
	}
	writeJSON(w, 200, map[string]any{
		"user": map[string]any{
			"id":           v.User.ID,
			"username":     v.User.Username,
			"display_name": v.User.DisplayName,
			"is_admin":     v.User.IsAdmin,
		},
	})
}

func (h *Handlers) getProgress(w http.ResponseWriter, r *http.Request) {
	v := auth.ViewerOf(r)
	if !v.IsAuthed() {
		http.Error(w, "unauthorized", 401)
		return
	}
	slug := r.PathValue("slug")
	p, err := store.GetProgress(r.Context(), h.db, v.UserID(), slug)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		http.Error(w, "internal error", 500)
		return
	}
	writeJSON(w, 200, map[string]any{
		"chapter_id": p.ChapterID,
		"scroll_pct": p.ScrollPct,
		"updated_at": p.UpdatedAt,
	})
}

type progressReq struct {
	ChapterID string  `json:"chapter_id"`
	ScrollPct float64 `json:"scroll_pct"`
}

func (h *Handlers) putProgress(w http.ResponseWriter, r *http.Request) {
	if !auth.CheckCSRF(w, r) {
		return
	}
	v := auth.ViewerOf(r)
	if !v.IsAuthed() {
		http.Error(w, "unauthorized", 401)
		return
	}
	slug := r.PathValue("slug")
	var req progressReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad request", 400)
		return
	}
	if req.ChapterID == "" {
		http.Error(w, "bad request", 400)
		return
	}
	if req.ScrollPct < 0 {
		req.ScrollPct = 0
	}
	if req.ScrollPct > 1 {
		req.ScrollPct = 1
	}
	if err := store.UpsertProgress(r.Context(), h.db, &store.Progress{
		UserID:    v.UserID(),
		BookSlug:  slug,
		ChapterID: req.ChapterID,
		ScrollPct: req.ScrollPct,
	}); err != nil {
		http.Error(w, "internal error", 500)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type bookmarkOut struct {
	ID        string `json:"id"`
	ChapterID string `json:"chapter_id"`
	Fragment  string `json:"fragment"`
	Label     string `json:"label"`
	CreatedAt int64  `json:"created_at"`
}

func (h *Handlers) listBookmarks(w http.ResponseWriter, r *http.Request) {
	v := auth.ViewerOf(r)
	if !v.IsAuthed() {
		http.Error(w, "unauthorized", 401)
		return
	}
	slug := r.PathValue("slug")
	bms, err := store.ListBookmarks(r.Context(), h.db, v.UserID(), slug)
	if err != nil {
		http.Error(w, "internal error", 500)
		return
	}
	out := make([]bookmarkOut, 0, len(bms))
	for _, b := range bms {
		out = append(out, bookmarkOut{
			ID:        b.ID(),
			ChapterID: b.ChapterID,
			Fragment:  b.Fragment,
			Label:     b.Label,
			CreatedAt: b.CreatedAt.Unix(),
		})
	}
	writeJSON(w, 200, out)
}

type createBookmarkReq struct {
	ChapterID string `json:"chapter_id"`
	Fragment  string `json:"fragment"`
	Label     string `json:"label"`
}

func (h *Handlers) createBookmark(w http.ResponseWriter, r *http.Request) {
	if !auth.CheckCSRF(w, r) {
		return
	}
	v := auth.ViewerOf(r)
	if !v.IsAuthed() {
		http.Error(w, "unauthorized", 401)
		return
	}
	slug := r.PathValue("slug")
	var req createBookmarkReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad request", 400)
		return
	}
	if req.ChapterID == "" {
		http.Error(w, "bad request", 400)
		return
	}
	b := &store.Bookmark{
		UserID:    v.UserID(),
		BookSlug:  slug,
		ChapterID: req.ChapterID,
		Fragment:  req.Fragment,
		Label:     req.Label,
	}
	if err := store.UpsertBookmark(r.Context(), h.db, b); err != nil {
		http.Error(w, "internal error", 500)
		return
	}
	writeJSON(w, 201, bookmarkOut{
		ID:        b.ID(),
		ChapterID: b.ChapterID,
		Fragment:  b.Fragment,
		Label:     b.Label,
	})
}

func (h *Handlers) deleteBookmark(w http.ResponseWriter, r *http.Request) {
	if !auth.CheckCSRF(w, r) {
		return
	}
	v := auth.ViewerOf(r)
	if !v.IsAuthed() {
		http.Error(w, "unauthorized", 401)
		return
	}
	slug := r.PathValue("slug")
	id := r.PathValue("id")
	chapterID, fragment, ok := splitBookmarkID(id)
	if !ok {
		http.Error(w, "bad id", 400)
		return
	}
	if err := store.DeleteBookmark(r.Context(), h.db, v.UserID(), slug, chapterID, fragment); err != nil {
		http.Error(w, "internal error", 500)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// splitBookmarkID parses "<chapter>:<fragment>" produced by store.Bookmark.ID().
func splitBookmarkID(s string) (chapterID, fragment string, ok bool) {
	for i, r := range s {
		if r == ':' {
			return s[:i], s[i+1:], true
		}
	}
	return s, "", true // fragment may be empty
}
