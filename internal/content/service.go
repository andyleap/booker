package content

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/andyleap/booker/internal/book"
	"github.com/andyleap/booker/internal/render"
)

// Service is the read-side coordinator: S3 fetch + manifest cache + render cache.
type Service struct {
	s3         *S3
	renderers  *render.Registry
	cachePath  string
	manifestTTL time.Duration

	mu sync.RWMutex
	// per-book manifest cache, keyed by book slug
	manifests map[string]*manifestEntry
	// cached full-bucket listing (jhunt/go-s3 has no prefix List)
	listing       []Object
	listingByKey  map[string]Object
	listingAt     time.Time
}

type manifestEntry struct {
	manifest  *book.Manifest
	etag      string
	fetchedAt time.Time
}

// New creates a Service. cachePath must exist (or be creatable).
func New(s3c *S3, renderers *render.Registry, cachePath string, manifestTTL time.Duration) (*Service, error) {
	if err := os.MkdirAll(cachePath, 0o755); err != nil {
		return nil, fmt.Errorf("mkdir %s: %w", cachePath, err)
	}
	return &Service{
		s3:          s3c,
		renderers:   renderers,
		cachePath:   cachePath,
		manifestTTL: manifestTTL,
		manifests:   map[string]*manifestEntry{},
		listingByKey: map[string]Object{},
	}, nil
}

// PurgeBook drops the in-memory manifest entry and the on-disk render cache for the book.
func (s *Service) PurgeBook(slug string) error {
	s.mu.Lock()
	delete(s.manifests, slug)
	s.mu.Unlock()
	dir := filepath.Join(s.cachePath, sanitizeSlug(slug))
	return os.RemoveAll(dir)
}

// PurgeAll drops the bucket listing + all manifest cache entries (admin "Bust everything").
func (s *Service) PurgeAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.manifests = map[string]*manifestEntry{}
	s.listing = nil
	s.listingByKey = map[string]Object{}
	s.listingAt = time.Time{}
}

// GetManifest returns the manifest + its ETag, refreshing from S3 if the TTL has elapsed.
func (s *Service) GetManifest(ctx context.Context, b *Book) (*book.Manifest, string, error) {
	s.mu.RLock()
	entry, ok := s.manifests[b.Slug]
	cacheFresh := ok && time.Since(entry.fetchedAt) < s.manifestTTL
	s.mu.RUnlock()
	if cacheFresh {
		return entry.manifest, entry.etag, nil
	}

	// Refresh bucket listing if its TTL has also elapsed.
	if err := s.refreshListingIfStale(); err != nil {
		// If we have a stale entry, prefer serving it over failing.
		if ok {
			return entry.manifest, entry.etag, nil
		}
		return nil, "", fmt.Errorf("list bucket: %w", err)
	}

	manifestKey := joinPrefix(b.S3Prefix, "book.yaml")
	s.mu.RLock()
	obj, found := s.listingByKey[s.s3.Key(manifestKey)]
	s.mu.RUnlock()
	if !found {
		return nil, "", fmt.Errorf("manifest not found at %s", manifestKey)
	}

	// ETag unchanged → reuse cached manifest body.
	if ok && entry.etag == obj.ETag {
		s.mu.Lock()
		entry.fetchedAt = time.Now()
		s.mu.Unlock()
		return entry.manifest, entry.etag, nil
	}

	// Fetch fresh manifest.
	body, err := s.s3.Get(manifestKey)
	if err != nil {
		return nil, "", fmt.Errorf("get manifest: %w", err)
	}
	m, err := book.Parse(body)
	if err != nil {
		return nil, "", fmt.Errorf("parse manifest: %w", err)
	}

	newEntry := &manifestEntry{manifest: m, etag: obj.ETag, fetchedAt: time.Now()}
	s.mu.Lock()
	s.manifests[b.Slug] = newEntry
	s.mu.Unlock()

	// If etag changed, schedule old render-cache directory for cleanup (best-effort).
	if ok && entry.etag != "" && entry.etag != obj.ETag {
		oldDir := filepath.Join(s.cachePath, sanitizeSlug(b.Slug), sanitizeETag(entry.etag))
		go os.RemoveAll(oldDir)
	}

	return m, obj.ETag, nil
}

// Chapter is the result of GetChapter: gzipped HTML + metadata.
type Chapter struct {
	GZippedHTML []byte
	ETag        string // strong validator combining manifest etag + chapter id
}

// GetChapter fetches (cache-first, S3-fallback) the rendered, gzipped chapter HTML.
func (s *Service) GetChapter(ctx context.Context, b *Book, chapterID string) (*Chapter, error) {
	m, manifestETag, err := s.GetManifest(ctx, b)
	if err != nil {
		return nil, err
	}
	ch := m.FindChapter(chapterID)
	if ch == nil {
		return nil, ErrChapterNotFound
	}

	cacheDir := filepath.Join(s.cachePath, sanitizeSlug(b.Slug), sanitizeETag(manifestETag))
	cachePath := filepath.Join(cacheDir, sanitizeSlug(chapterID)+".html.gz")
	if data, err := os.ReadFile(cachePath); err == nil {
		return &Chapter{GZippedHTML: data, ETag: chapterETag(manifestETag, chapterID)}, nil
	}

	// Cache miss — fetch source, render, gzip, persist.
	src, err := s.s3.Get(joinPrefix(b.S3Prefix, ch.Path))
	if err != nil {
		return nil, fmt.Errorf("get chapter source: %w", err)
	}
	rd, err := s.renderers.Get(m.Format)
	if err != nil {
		return nil, err
	}
	rendered, err := rd.RenderChapter(ctx, src, render.RenderOpts{
		BookSlug:  b.Slug,
		ChapterID: chapterID,
		AssetURL:  s.assetURLFor(b),
	})
	if err != nil {
		return nil, err
	}

	gz, err := gzipBytes(rendered.HTML)
	if err != nil {
		return nil, err
	}

	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return nil, fmt.Errorf("mkdir cache: %w", err)
	}
	tmp := cachePath + ".tmp"
	if err := os.WriteFile(tmp, gz, 0o644); err != nil {
		return nil, fmt.Errorf("write cache: %w", err)
	}
	if err := os.Rename(tmp, cachePath); err != nil {
		return nil, fmt.Errorf("rename cache: %w", err)
	}

	return &Chapter{GZippedHTML: gz, ETag: chapterETag(manifestETag, chapterID)}, nil
}

// GetAsset streams an asset from S3.
func (s *Service) GetAsset(ctx context.Context, b *Book, relPath string) (io.Reader, ContentMeta, error) {
	relPath = strings.TrimLeft(relPath, "/")
	r, err := s.s3.GetStream(joinPrefix(b.S3Prefix, relPath))
	if err != nil {
		return nil, ContentMeta{}, err
	}
	return r, ContentMeta{ContentType: GuessContentType(relPath)}, nil
}

// Book is the small view of a registered book that content.Service needs.
type Book struct {
	Slug     string
	S3Prefix string
}

func (s *Service) assetURLFor(b *Book) func(string) string {
	prefix := "/b/" + b.Slug + "/assets/"
	return func(rel string) string {
		return prefix + strings.TrimLeft(rel, "/")
	}
}

func (s *Service) refreshListingIfStale() error {
	s.mu.RLock()
	stale := time.Since(s.listingAt) >= s.manifestTTL
	s.mu.RUnlock()
	if !stale {
		return nil
	}
	objects, found, err := listAll(s.s3)
	if err != nil {
		return err
	}
	if !found {
		// Empty bucket is fine; treat as empty listing.
		objects = nil
	}
	byKey := make(map[string]Object, len(objects))
	for _, o := range objects {
		byKey[o.Key] = o
	}
	s.mu.Lock()
	s.listing = objects
	s.listingByKey = byKey
	s.listingAt = time.Now()
	s.mu.Unlock()
	return nil
}

// listAll wraps S3.List and adapts to our Object struct.
func listAll(s *S3) ([]Object, bool, error) {
	raw, err := s.cli.List()
	if err != nil {
		return nil, false, err
	}
	out := make([]Object, 0, len(raw))
	for _, o := range raw {
		out = append(out, Object{
			Key:          o.Key,
			ETag:         cleanETag(o.ETag),
			Size:         int64(o.Size),
			LastModified: o.LastModified.Unix(),
		})
	}
	return out, true, nil
}

func joinPrefix(prefix, rel string) string {
	prefix = strings.TrimRight(prefix, "/")
	rel = strings.TrimLeft(rel, "/")
	if prefix == "" {
		return rel
	}
	return prefix + "/" + rel
}

func chapterETag(manifestETag, chapterID string) string {
	sum := sha256.Sum256([]byte(manifestETag + ":" + chapterID))
	return `"` + hex.EncodeToString(sum[:16]) + `"`
}

func sanitizeSlug(s string) string {
	// Slugs are admin-controlled and validated on create, but be defensive.
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return b.String()
}

func sanitizeETag(e string) string {
	// ETag may contain quotes/hex; strip anything not safe for a directory name.
	var b strings.Builder
	for _, r := range e {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "none"
	}
	return b.String()
}

func gzipBytes(in []byte) ([]byte, error) {
	var buf bytes.Buffer
	w, err := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(in); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ErrChapterNotFound is returned when a chapter id is not in the manifest.
var ErrChapterNotFound = errors.New("chapter not found")

// AssetNotFound reports whether err is an S3 404.
func AssetNotFound(err error) bool {
	return httpStatusFromErr(err) == 404
}
