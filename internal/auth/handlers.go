package auth

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"log/slog"
	"net/http"

	"github.com/andyleap/booker/internal/config"
	"github.com/andyleap/booker/internal/httpx"
	"github.com/andyleap/booker/internal/store"
)

// Handlers wires auth-related HTTP routes (login, callback, logout, share-token redeem).
type Handlers struct {
	db        *sql.DB
	cfg       *config.Config
	svc       *Service
	templates *httpx.Templates
	log       *slog.Logger
}

func NewHandlers(db *sql.DB, cfg *config.Config, svc *Service, t *httpx.Templates, log *slog.Logger) *Handlers {
	return &Handlers{db: db, cfg: cfg, svc: svc, templates: t, log: log}
}

func (h *Handlers) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /login", h.loginPage)
	mux.HandleFunc("GET /auth/oidc/login", h.oidcLogin)
	mux.HandleFunc("GET /auth/oidc/callback", h.oidcCallback)
	mux.HandleFunc("POST /auth/logout", h.logout)
	mux.HandleFunc("GET /auth/share/{token}", h.shareRedirect)
}

type loginPageData struct {
	Title     string
	Viewer    *Viewer
	CSRFValue string
	Next      string
}

func (h *Handlers) loginPage(w http.ResponseWriter, r *http.Request) {
	h.render(w, "login.tmpl", loginPageData{
		Title:     "Log in",
		Viewer:    ViewerOf(r),
		CSRFValue: CSRFCookieValue(r),
		Next:      r.URL.Query().Get("next"),
	})
}

// oidcLogin starts the OIDC flow: persist state + PKCE verifier, redirect to provider.
func (h *Handlers) oidcLogin(w http.ResponseWriter, r *http.Request) {
	url, err := h.svc.BeginLogin(r.Context(), h.db, r.URL.Query().Get("next"))
	if err != nil {
		h.log.Error("begin oidc login", "err", err)
		http.Error(w, "login init failed", 500)
		return
	}
	http.Redirect(w, r, url, http.StatusSeeOther)
}

// oidcCallback finishes the OIDC flow: exchange code, verify token, create session.
func (h *Handlers) oidcCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if e := q.Get("error"); e != "" {
		h.log.Warn("oidc error response", "err", e, "desc", q.Get("error_description"))
		http.Error(w, "login failed: "+e, http.StatusUnauthorized)
		return
	}
	state := q.Get("state")
	code := q.Get("code")
	if state == "" || code == "" {
		http.Error(w, "missing state or code", http.StatusBadRequest)
		return
	}
	user, redirectTo, err := h.svc.FinishLogin(r.Context(), h.db, state, code)
	if err != nil {
		h.log.Warn("finish oidc login", "err", err)
		http.Error(w, "login failed", http.StatusUnauthorized)
		return
	}
	id, exp, err := CreateSession(r.Context(), h.db, user.ID, r.UserAgent())
	if err != nil {
		http.Error(w, "internal error", 500)
		return
	}
	SetSessionCookie(w, id, exp, isSecureRequest(r))
	http.Redirect(w, r, redirectTo, http.StatusSeeOther)
}

func (h *Handlers) logout(w http.ResponseWriter, r *http.Request) {
	if !CheckCSRF(w, r) {
		return
	}
	if c, err := r.Cookie(SessionCookieName); err == nil && c.Value != "" {
		_ = store.DeleteSession(r.Context(), h.db, c.Value)
	}
	ClearSessionCookie(w, isSecureRequest(r))
	if r.Header.Get("Accept") == "application/json" {
		writeJSON(w, 200, map[string]any{"ok": true})
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// shareRedirect validates a share token and sets a cookie scoped to /b/<slug>, then 302s.
func (h *Handlers) shareRedirect(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	t, err := store.GetShareToken(r.Context(), h.db, token)
	if err != nil || t.Expired() || t.Exhausted() {
		http.NotFound(w, r)
		return
	}
	if err := store.IncrementShareTokenUse(r.Context(), h.db, token); err != nil {
		http.NotFound(w, r)
		return
	}
	SetShareTokenCookie(w, t.BookSlug, token, isSecureRequest(r), t.ExpiresAt)
	http.Redirect(w, r, "/b/"+t.BookSlug, http.StatusSeeOther)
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

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if v != nil {
		_ = json.NewEncoder(w).Encode(v)
	}
}
