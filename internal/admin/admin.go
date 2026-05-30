// Package admin implements the admin-only HTML routes for booker.
package admin

import (
	"bytes"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/andyleap/booker/internal/auth"
	"github.com/andyleap/booker/internal/config"
	"github.com/andyleap/booker/internal/content"
	"github.com/andyleap/booker/internal/httpx"
	"github.com/andyleap/booker/internal/store"
)

type Handlers struct {
	db        *sql.DB
	cfg       *config.Config
	content   *content.Service
	templates *httpx.Templates
	log       *slog.Logger
	baseURL   string
}

func NewHandlers(db *sql.DB, cfg *config.Config, c *content.Service, t *httpx.Templates, log *slog.Logger) *Handlers {
	return &Handlers{db: db, cfg: cfg, content: c, templates: t, log: log, baseURL: cfg.BaseURL}
}

func (h *Handlers) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /admin", h.dashboard)
	mux.HandleFunc("GET /admin/books", h.listBooks)
	mux.HandleFunc("GET /admin/books/new", h.newBookForm)
	mux.HandleFunc("POST /admin/books", h.createBook)
	mux.HandleFunc("GET /admin/books/{slug}", h.editBookForm)
	mux.HandleFunc("POST /admin/books/{slug}", h.updateBook)
	mux.HandleFunc("POST /admin/books/{slug}/delete", h.deleteBook)
	mux.HandleFunc("POST /admin/books/{slug}/bust-cache", h.bustCache)

	mux.HandleFunc("GET /admin/books/{slug}/tokens", h.listTokens)
	mux.HandleFunc("POST /admin/books/{slug}/tokens", h.createToken)
	mux.HandleFunc("POST /admin/books/{slug}/tokens/{token}/revoke", h.revokeToken)

	mux.HandleFunc("GET /admin/books/{slug}/grants", h.listGrants)
	mux.HandleFunc("POST /admin/books/{slug}/grants", h.addGrant)
	mux.HandleFunc("POST /admin/books/{slug}/grants/{userID}/remove", h.removeGrant)

	mux.HandleFunc("GET /admin/users", h.listUsers)

	mux.HandleFunc("GET /admin/render-errors", h.renderErrors)
}

type baseData struct {
	Title     string
	Viewer    *auth.Viewer
	CSRFValue string
	CSRFName  string
	BaseURL   string
	Flash     string
}

func (h *Handlers) base(r *http.Request) baseData {
	return baseData{
		Title:     "admin · books",
		Viewer:    auth.ViewerOf(r),
		CSRFValue: auth.CSRFCookieValue(r),
		CSRFName:  auth.CSRFCookieName(),
		BaseURL:   h.baseURL,
	}
}

// ---------- Dashboard ----------

type dashboardData struct {
	baseData
	BookCount    int
	RecentErrors []*store.RenderError
}

func (h *Handlers) dashboard(w http.ResponseWriter, r *http.Request) {
	books, err := store.ListBooks(r.Context(), h.db)
	if err != nil {
		http.Error(w, "internal error", 500)
		return
	}
	errs, _ := store.ListRecentRenderErrors(r.Context(), h.db, 10)
	h.render(w, "admin/dashboard.tmpl", dashboardData{
		baseData:     h.base(r),
		BookCount:    len(books),
		RecentErrors: errs,
	})
}

// ---------- Books ----------

type listBooksData struct {
	baseData
	Books []*store.Book
}

func (h *Handlers) listBooks(w http.ResponseWriter, r *http.Request) {
	books, err := store.ListBooks(r.Context(), h.db)
	if err != nil {
		http.Error(w, "internal error", 500)
		return
	}
	h.render(w, "admin/books.tmpl", listBooksData{baseData: h.base(r), Books: books})
}

type bookFormData struct {
	baseData
	Book    *store.Book
	IsNew   bool
	Error   string
}

func (h *Handlers) newBookForm(w http.ResponseWriter, r *http.Request) {
	h.render(w, "admin/book_form.tmpl", bookFormData{
		baseData: h.base(r),
		Book:     &store.Book{Visibility: "private", Format: "markdown"},
		IsNew:    true,
	})
}

func (h *Handlers) createBook(w http.ResponseWriter, r *http.Request) {
	if !auth.CheckCSRF(w, r) {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", 400)
		return
	}
	b, errMsg := bookFromForm(r, true)
	if errMsg != "" {
		h.render(w, "admin/book_form.tmpl", bookFormData{baseData: h.base(r), Book: b, IsNew: true, Error: errMsg})
		return
	}
	if err := store.CreateBook(r.Context(), h.db, b); err != nil {
		msg := "failed to create"
		if store.IsUniqueViolation(err) {
			msg = "slug already exists"
		}
		h.render(w, "admin/book_form.tmpl", bookFormData{baseData: h.base(r), Book: b, IsNew: true, Error: msg})
		return
	}
	http.Redirect(w, r, "/admin/books/"+b.Slug, http.StatusSeeOther)
}

func (h *Handlers) editBookForm(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	b, err := store.GetBook(r.Context(), h.db, slug)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	h.render(w, "admin/book_form.tmpl", bookFormData{baseData: h.base(r), Book: b, IsNew: false})
}

func (h *Handlers) updateBook(w http.ResponseWriter, r *http.Request) {
	if !auth.CheckCSRF(w, r) {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", 400)
		return
	}
	slug := r.PathValue("slug")
	existing, err := store.GetBook(r.Context(), h.db, slug)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	b, errMsg := bookFromForm(r, false)
	if errMsg != "" {
		h.render(w, "admin/book_form.tmpl", bookFormData{baseData: h.base(r), Book: b, IsNew: false, Error: errMsg})
		return
	}
	b.Slug = existing.Slug
	if err := store.UpdateBook(r.Context(), h.db, b); err != nil {
		http.Error(w, "update failed", 500)
		return
	}
	// Source-of-truth fields may have changed (s3_prefix) — bust the cache for safety.
	_ = h.content.PurgeBook(slug)
	http.Redirect(w, r, "/admin/books/"+slug, http.StatusSeeOther)
}

func bookFromForm(r *http.Request, isNew bool) (*store.Book, string) {
	b := &store.Book{
		Slug:        strings.TrimSpace(r.PostFormValue("slug")),
		Visibility:  strings.TrimSpace(r.PostFormValue("visibility")),
		Format:      strings.TrimSpace(r.PostFormValue("format")),
		S3Prefix:    strings.TrimSpace(r.PostFormValue("s3_prefix")),
		CoverPath:   strings.TrimSpace(r.PostFormValue("cover_path")),
		Title:       strings.TrimSpace(r.PostFormValue("title")),
		Author:      strings.TrimSpace(r.PostFormValue("author")),
		Description: strings.TrimSpace(r.PostFormValue("description")),
	}
	if b.Format == "" {
		b.Format = "markdown"
	}
	if isNew {
		if !validSlug(b.Slug) {
			return b, "slug must be 1-64 chars of [a-z0-9-]"
		}
	}
	if b.Visibility != "public" && b.Visibility != "unlisted" && b.Visibility != "private" {
		return b, "visibility must be public, unlisted, or private"
	}
	if b.S3Prefix == "" {
		return b, "s3_prefix is required"
	}
	return b, ""
}

func validSlug(s string) bool {
	if len(s) < 1 || len(s) > 64 {
		return false
	}
	for _, r := range s {
		ok := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-'
		if !ok {
			return false
		}
	}
	return true
}

func (h *Handlers) deleteBook(w http.ResponseWriter, r *http.Request) {
	if !auth.CheckCSRF(w, r) {
		return
	}
	slug := r.PathValue("slug")
	if err := store.DeleteBook(r.Context(), h.db, slug); err != nil {
		http.Error(w, "delete failed", 500)
		return
	}
	_ = h.content.PurgeBook(slug)
	http.Redirect(w, r, "/admin/books", http.StatusSeeOther)
}

func (h *Handlers) bustCache(w http.ResponseWriter, r *http.Request) {
	if !auth.CheckCSRF(w, r) {
		return
	}
	slug := r.PathValue("slug")
	if err := h.content.PurgeBook(slug); err != nil {
		http.Error(w, "purge failed", 500)
		return
	}
	http.Redirect(w, r, "/admin/books", http.StatusSeeOther)
}

// ---------- Tokens ----------

type tokensData struct {
	baseData
	Book     *store.Book
	Tokens   []*store.ShareToken
	NewToken string
	Error    string
}

func (h *Handlers) listTokens(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	b, err := store.GetBook(r.Context(), h.db, slug)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	tokens, err := store.ListShareTokens(r.Context(), h.db, slug)
	if err != nil {
		http.Error(w, "internal error", 500)
		return
	}
	h.render(w, "admin/tokens.tmpl", tokensData{baseData: h.base(r), Book: b, Tokens: tokens})
}

func (h *Handlers) createToken(w http.ResponseWriter, r *http.Request) {
	if !auth.CheckCSRF(w, r) {
		return
	}
	slug := r.PathValue("slug")
	b, err := store.GetBook(r.Context(), h.db, slug)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", 400)
		return
	}
	label := strings.TrimSpace(r.PostFormValue("label"))
	maxUses, _ := strconv.Atoi(r.PostFormValue("max_uses"))
	expiresIn := r.PostFormValue("expires_in")

	t := &store.ShareToken{BookSlug: slug, Label: label, MaxUses: maxUses}
	if v := auth.ViewerOf(r); v.IsAuthed() {
		t.CreatedBy.Int64 = v.UserID()
		t.CreatedBy.Valid = true
	}
	if expiresIn != "" && expiresIn != "never" {
		if d, err := time.ParseDuration(expiresIn); err == nil {
			t.ExpiresAt = time.Now().Add(d)
		}
	}
	tok, err := auth.RandomBase64URL(24)
	if err != nil {
		http.Error(w, "internal error", 500)
		return
	}
	t.Token = tok
	if err := store.CreateShareToken(r.Context(), h.db, t); err != nil {
		http.Error(w, "create failed", 500)
		return
	}
	tokens, _ := store.ListShareTokens(r.Context(), h.db, slug)
	h.render(w, "admin/tokens.tmpl", tokensData{
		baseData: h.base(r),
		Book:     b,
		Tokens:   tokens,
		NewToken: tok,
	})
}

func (h *Handlers) revokeToken(w http.ResponseWriter, r *http.Request) {
	if !auth.CheckCSRF(w, r) {
		return
	}
	slug := r.PathValue("slug")
	tok := r.PathValue("token")
	if err := store.DeleteShareToken(r.Context(), h.db, tok); err != nil {
		http.Error(w, "delete failed", 500)
		return
	}
	http.Redirect(w, r, "/admin/books/"+slug+"/tokens", http.StatusSeeOther)
}

// ---------- Grants ----------

type grantsData struct {
	baseData
	Book   *store.Book
	Users  []*store.User
	Error  string
}

func (h *Handlers) listGrants(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	b, err := store.GetBook(r.Context(), h.db, slug)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	users, err := store.ListBookGrants(r.Context(), h.db, slug)
	if err != nil {
		http.Error(w, "internal error", 500)
		return
	}
	h.render(w, "admin/grants.tmpl", grantsData{baseData: h.base(r), Book: b, Users: users})
}

func (h *Handlers) addGrant(w http.ResponseWriter, r *http.Request) {
	if !auth.CheckCSRF(w, r) {
		return
	}
	slug := r.PathValue("slug")
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", 400)
		return
	}
	username := strings.TrimSpace(r.PostFormValue("username"))
	u, err := store.GetUserByUsername(r.Context(), h.db, username)
	if err != nil {
		b, _ := store.GetBook(r.Context(), h.db, slug)
		users, _ := store.ListBookGrants(r.Context(), h.db, slug)
		h.render(w, "admin/grants.tmpl", grantsData{baseData: h.base(r), Book: b, Users: users, Error: "user not found"})
		return
	}
	v := auth.ViewerOf(r)
	if err := store.GrantBook(r.Context(), h.db, slug, u.ID, v.UserID()); err != nil {
		http.Error(w, "grant failed", 500)
		return
	}
	http.Redirect(w, r, "/admin/books/"+slug+"/grants", http.StatusSeeOther)
}

func (h *Handlers) removeGrant(w http.ResponseWriter, r *http.Request) {
	if !auth.CheckCSRF(w, r) {
		return
	}
	slug := r.PathValue("slug")
	uid, err := strconv.ParseInt(r.PathValue("userID"), 10, 64)
	if err != nil {
		http.Error(w, "bad user id", 400)
		return
	}
	if err := store.RevokeBook(r.Context(), h.db, slug, uid); err != nil {
		http.Error(w, "revoke failed", 500)
		return
	}
	http.Redirect(w, r, "/admin/books/"+slug+"/grants", http.StatusSeeOther)
}

// ---------- Users / Render errors ----------

type usersData struct {
	baseData
	Users []*store.User
}

func (h *Handlers) listUsers(w http.ResponseWriter, r *http.Request) {
	us, err := store.ListUsers(r.Context(), h.db)
	if err != nil {
		http.Error(w, "internal error", 500)
		return
	}
	h.render(w, "admin/users.tmpl", usersData{baseData: h.base(r), Users: us})
}

type renderErrorsData struct {
	baseData
	Errors []*store.RenderError
}

func (h *Handlers) renderErrors(w http.ResponseWriter, r *http.Request) {
	errs, err := store.ListRecentRenderErrors(r.Context(), h.db, 100)
	if err != nil {
		http.Error(w, "internal error", 500)
		return
	}
	h.render(w, "admin/render_errors.tmpl", renderErrorsData{baseData: h.base(r), Errors: errs})
}

// ---------- helpers ----------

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

// silence unused
var _ = errors.New
