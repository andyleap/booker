// Package app is the composition root for booker — builds dependencies and the HTTP server.
package app

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/andyleap/booker/internal/admin"
	"github.com/andyleap/booker/internal/api"
	"github.com/andyleap/booker/internal/auth"
	"github.com/andyleap/booker/internal/config"
	"github.com/andyleap/booker/internal/content"
	"github.com/andyleap/booker/internal/httpx"
	"github.com/andyleap/booker/internal/reader"
	"github.com/andyleap/booker/internal/render"
	"github.com/andyleap/booker/internal/render/markdown"
)

// App is the assembled booker server.
type App struct {
	Cfg    *config.Config
	DB     *sql.DB
	Server *http.Server
	Log    *slog.Logger
}

// New builds the app. webFS must contain the templates + static assets.
func New(ctx context.Context, cfg *config.Config, db *sql.DB, log *slog.Logger, webFS embed.FS) (*App, error) {
	// Renderer registry.
	rd := render.NewRegistry()
	rd.Register(markdown.New())

	// S3.
	s3, err := content.NewS3(
		cfg.S3.AccessKey, cfg.S3.SecretKey,
		cfg.S3.Region, cfg.S3.Bucket, cfg.S3.Endpoint,
		cfg.S3.Prefix, cfg.S3.UsePathBuckets,
	)
	if err != nil {
		return nil, fmt.Errorf("s3: %w", err)
	}

	// Content service.
	contentSvc, err := content.New(s3, rd, cfg.CachePath, cfg.ManifestTTL)
	if err != nil {
		return nil, fmt.Errorf("content: %w", err)
	}

	// Templates + static.
	templates, err := httpx.LoadTemplates(webFS, "templates")
	if err != nil {
		return nil, fmt.Errorf("templates: %w", err)
	}

	// Auth service (performs OIDC discovery — needs a context).
	authSvc, err := auth.NewService(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("auth: %w", err)
	}

	// Handlers.
	authH := auth.NewHandlers(db, cfg, authSvc, templates, log)
	readerH := reader.NewHandlers(db, contentSvc, templates, log)
	apiH := api.NewHandlers(db, log)
	adminH := admin.NewHandlers(db, cfg, contentSvc, templates, log)

	// Mux.
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", httpx.Healthz())
	mux.HandleFunc("GET /readyz", httpx.Readyz(db))

	// Static (served unauthenticated).
	staticFS := mustSub(webFS, "static")
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServer(staticFS)))

	// Reader, auth, api routes (handlers register themselves).
	readerH.Register(mux)
	authH.Register(mux)
	apiH.Register(mux)

	// Admin: register on a sub-mux wrapped with RequireAdmin middleware.
	adminMux := http.NewServeMux()
	adminH.Register(adminMux)
	mux.Handle("/admin", auth.RequireAdmin(adminMux))
	mux.Handle("/admin/", auth.RequireAdmin(adminMux))

	// Middleware chain (outermost first).
	secure := strings.HasPrefix(cfg.BaseURL, "https://")
	chain := httpx.Chain{
		httpx.Recovery(log),
		httpx.AccessLog(log),
		auth.SessionLoader(db, cfg),
		auth.EnsureCSRF([]byte(cfg.SessionSecret), secure),
	}

	srv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           chain.Then(mux),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	a := &App{Cfg: cfg, DB: db, Server: srv, Log: log}

	// Periodic janitor: expired sessions + webauthn sessions.
	go a.janitor(ctx)

	return a, nil
}

func (a *App) janitor(ctx context.Context) {
	tick := time.NewTicker(15 * time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			// best-effort
			cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			_ = janitorRun(cleanupCtx, a.DB)
			cancel()
		}
	}
}

// janitorRun is split out for tests (none yet) and to keep imports localized.
func janitorRun(ctx context.Context, db *sql.DB) error {
	// avoid importing store from the goroutine field above to keep coupling visible here
	if _, err := db.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at < ?`, time.Now().Unix()); err != nil {
		return err
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM oidc_states WHERE expires_at < ?`, time.Now().Unix()); err != nil {
		return err
	}
	return nil
}

func mustSub(fs embed.FS, dir string) http.FileSystem {
	return embedFS{fs, dir}
}

type embedFS struct {
	fs  embed.FS
	dir string
}

func (e embedFS) Open(name string) (http.File, error) {
	name = strings.TrimLeft(name, "/")
	return embedFile{fs: e.fs, path: e.dir + "/" + name}.open()
}

type embedFile struct {
	fs   embed.FS
	path string
}

func (f embedFile) open() (http.File, error) {
	// http.FileSystem requires http.File; reuse http.FS for files via Open.
	// Simpler: just return http.FS(embed.FS).Open(prefixed).
	return http.FS(f.fs).Open(f.path)
}
