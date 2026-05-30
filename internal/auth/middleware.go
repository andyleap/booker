package auth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"net/http"
	"strings"
	"time"

	"github.com/andyleap/booker/internal/config"
	"github.com/andyleap/booker/internal/store"
)

type ctxKey int

const (
	ctxKeyUser ctxKey = iota
)

// Viewer describes the current request's identity for authorization.
// Zero value = anonymous.
type Viewer struct {
	User *store.User // nil if anonymous (token or no auth)
}

func (v *Viewer) IsAuthed() bool { return v.User != nil }
func (v *Viewer) IsAdmin() bool  { return v.User != nil && v.User.IsAdmin }
func (v *Viewer) UserID() int64 {
	if v.User != nil {
		return v.User.ID
	}
	return 0
}

// ViewerOf extracts the viewer from the request context (zero if missing).
func ViewerOf(r *http.Request) *Viewer {
	if v, ok := r.Context().Value(ctxKeyUser).(*Viewer); ok && v != nil {
		return v
	}
	return &Viewer{}
}

// SessionLoader is middleware that resolves the session cookie to a Viewer on the context.
func SessionLoader(db *sql.DB, cfg *config.Config) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			v := &Viewer{}
			cookie, err := r.Cookie(SessionCookieName)
			if err == nil && cookie.Value != "" {
				if u, ok := loadUserBySession(r.Context(), db, cfg, cookie.Value); ok {
					v.User = u
				} else {
					ClearSessionCookie(w, isSecureRequest(r))
				}
			}
			ctx := context.WithValue(r.Context(), ctxKeyUser, v)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func loadUserBySession(ctx context.Context, db *sql.DB, cfg *config.Config, sessID string) (*store.User, bool) {
	s, err := store.GetSession(ctx, db, sessID)
	if err != nil || time.Now().After(s.ExpiresAt) {
		return nil, false
	}
	u, err := store.GetUser(ctx, db, s.UserID)
	if err != nil {
		return nil, false
	}
	// Re-apply admin from config (lets admin_usernames promote on next request).
	desired := cfg.IsAdmin(u.Username) || u.IsAdmin
	if desired != u.IsAdmin {
		_ = store.SetUserAdmin(ctx, db, u.ID, desired)
		u.IsAdmin = desired
	}
	// Sliding expiry: extend if more than 1 day has passed since last_seen.
	if time.Since(s.LastSeenAt) > 24*time.Hour {
		_ = store.TouchSession(ctx, db, sessID, time.Now().Add(SessionTTL))
	}
	return u, true
}

// RequireUser is middleware that 401s if no authenticated user.
func RequireUser(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !ViewerOf(r).IsAuthed() {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RequireAdmin is middleware that 404s (not 403) if the viewer isn't admin — avoids leaking routes.
func RequireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !ViewerOf(r).IsAdmin() {
			http.NotFound(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// ---------- CSRF (double-submit cookie) ----------

const csrfCookieName = "booker_csrf"
const csrfHeaderName = "X-CSRF-Token"

// EnsureCSRF middleware sets the CSRF cookie if missing.
func EnsureCSRF(secretKey []byte, secure bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if c, err := r.Cookie(csrfCookieName); err != nil || c.Value == "" {
				tok, _ := RandomHex(16)
				http.SetCookie(w, &http.Cookie{
					Name:     csrfCookieName,
					Value:    tok,
					Path:     "/",
					HttpOnly: false, // must be readable by JS to mirror in header / form
					Secure:   secure,
					SameSite: http.SameSiteLaxMode,
				})
			}
			next.ServeHTTP(w, r)
		})
	}
}

// CheckCSRF verifies the X-CSRF-Token header or "_csrf" form field matches the cookie.
// Returns true if OK, otherwise writes 403 and returns false.
func CheckCSRF(w http.ResponseWriter, r *http.Request) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
		return true
	}
	cookie, err := r.Cookie(csrfCookieName)
	if err != nil || cookie.Value == "" {
		http.Error(w, "missing csrf cookie", http.StatusForbidden)
		return false
	}
	provided := r.Header.Get(csrfHeaderName)
	if provided == "" {
		if err := r.ParseForm(); err == nil {
			provided = r.Form.Get("_csrf")
		}
	}
	if provided == "" || !hmac.Equal([]byte(provided), []byte(cookie.Value)) {
		http.Error(w, "csrf mismatch", http.StatusForbidden)
		return false
	}
	return true
}

// CSRFCookieValue returns the current CSRF cookie value (or "") — used by templates to embed in forms.
func CSRFCookieValue(r *http.Request) string {
	if c, err := r.Cookie(csrfCookieName); err == nil {
		return c.Value
	}
	return ""
}

// CSRFCookieName returns the cookie name (exposed for templates/tests).
func CSRFCookieName() string { return csrfCookieName }

// CSRFHeaderName returns the header name (exposed for tests).
func CSRFHeaderName() string { return csrfHeaderName }

// ---------- helpers ----------

// SignedToken is a small HMAC helper for any places we want a tamper-evident token outside the DB.
func SignedToken(secret, payload []byte) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write(payload)
	sum := mac.Sum(nil)
	return hex.EncodeToString(payload) + "." + hex.EncodeToString(sum)
}

func VerifySignedToken(secret []byte, token string) ([]byte, bool) {
	dot := strings.IndexByte(token, '.')
	if dot < 0 {
		return nil, false
	}
	payload, err := hex.DecodeString(token[:dot])
	if err != nil {
		return nil, false
	}
	want := SignedToken(secret, payload)
	if !hmac.Equal([]byte(want), []byte(token)) {
		return nil, false
	}
	return payload, true
}

func isSecureRequest(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	return strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}
