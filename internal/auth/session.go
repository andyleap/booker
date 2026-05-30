package auth

import (
	"context"
	"database/sql"
	"net/http"
	"time"

	"github.com/andyleap/booker/internal/store"
)

const (
	SessionCookieName = "booker_session"
	SessionTTL        = 30 * 24 * time.Hour
)

// CreateSession persists a new session row and returns its id.
func CreateSession(ctx context.Context, db *sql.DB, userID int64, userAgent string) (string, time.Time, error) {
	id, err := RandomHex(32)
	if err != nil {
		return "", time.Time{}, err
	}
	now := time.Now()
	exp := now.Add(SessionTTL)
	err = store.CreateSession(ctx, db, &store.Session{
		ID:         id,
		UserID:     userID,
		CreatedAt:  now,
		ExpiresAt:  exp,
		LastSeenAt: now,
		UserAgent:  userAgent,
	})
	return id, exp, err
}

// SetSessionCookie writes the session cookie on the response.
func SetSessionCookie(w http.ResponseWriter, id string, exp time.Time, secure bool) {
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    id,
		Path:     "/",
		Expires:  exp,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
}

// ClearSessionCookie sets a past-dated cookie to log out.
func ClearSessionCookie(w http.ResponseWriter, secure bool) {
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    "",
		Path:     "/",
		Expires:  time.Unix(0, 0),
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
}
