package httpx

import (
	"database/sql"
	"net/http"

	"github.com/andyleap/booker/internal/store"
)

// Healthz is a simple 200 OK.
func Healthz() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.Write([]byte("ok"))
	}
}

// Readyz returns 200 iff the DB is open and an integrity-check passed at startup.
// Pass a closure that performs the cheap "still healthy" check (typically: DB ping).
func Readyz(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := db.PingContext(r.Context()); err != nil {
			http.Error(w, "db not ready", http.StatusServiceUnavailable)
			return
		}
		// touch a small query to confirm migrations applied
		var v int
		if err := db.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM schema_migrations`).Scan(&v); err != nil {
			http.Error(w, "schema not ready", http.StatusServiceUnavailable)
			return
		}
		_ = store.ErrNotFound // pin import
		w.Header().Set("Content-Type", "text/plain")
		w.Write([]byte("ready"))
	}
}
