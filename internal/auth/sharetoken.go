package auth

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/andyleap/booker/internal/store"
)

// ShareTokenCookieName returns the per-book share-token cookie name.
func ShareTokenCookieName(slug string) string {
	return "booker_share_" + slug
}

// SetShareTokenCookie writes the share-token cookie for a book.
func SetShareTokenCookie(w http.ResponseWriter, slug, token string, secure bool, expiresAt time.Time) {
	c := &http.Cookie{
		Name:     ShareTokenCookieName(slug),
		Value:    token,
		Path:     "/b/" + slug,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	}
	if !expiresAt.IsZero() {
		c.Expires = expiresAt
	} else {
		c.MaxAge = int((180 * 24 * time.Hour).Seconds())
	}
	http.SetCookie(w, c)
}

// RedeemShareToken validates a token for a book and increments its use_count atomically.
// Returns ErrShareTokenInvalid if missing, expired, exhausted, or belongs to a different book.
var ErrShareTokenInvalid = errors.New("share token invalid")

func RedeemShareToken(ctx context.Context, db *sql.DB, slug, token string) (*store.ShareToken, error) {
	t, err := store.GetShareToken(ctx, db, token)
	if err != nil {
		return nil, ErrShareTokenInvalid
	}
	if t.BookSlug != slug || t.Expired() || t.Exhausted() {
		return nil, ErrShareTokenInvalid
	}
	if err := store.IncrementShareTokenUse(ctx, db, token); err != nil {
		return nil, ErrShareTokenInvalid
	}
	return t, nil
}

// PeekShareToken validates a token for a book without incrementing usage.
// Used to authorize subsequent requests after the cookie is set.
func PeekShareToken(ctx context.Context, db *sql.DB, slug, token string) bool {
	t, err := store.GetShareToken(ctx, db, token)
	if err != nil || t.BookSlug != slug || t.Expired() || t.Exhausted() {
		return false
	}
	return true
}
