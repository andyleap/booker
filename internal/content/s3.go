// Package content wraps S3 access plus rendered-chapter caching for booker.
package content

import (
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"

	s3 "github.com/jhunt/go-s3"
)

// S3 wraps jhunt/go-s3 with the small surface booker needs.
type S3 struct {
	cli    *s3.Client
	prefix string // optional bucket-global prefix joined under all keys
}

// NewS3 constructs an S3 client. endpoint is the host (e.g. "us-east-1.linodeobjects.com").
func NewS3(accessKey, secretKey, region, bucket, endpoint, prefix string, usePathBuckets bool) (*S3, error) {
	c := &s3.Client{
		AccessKeyID:     accessKey,
		SecretAccessKey: secretKey,
		Region:          region,
		Bucket:          bucket,
		Domain:          endpoint,
		Protocol:        "https",
		UsePathBuckets:  usePathBuckets,
		SignatureVersion: 4,
	}
	cli, err := s3.NewClient(c)
	if err != nil {
		return nil, fmt.Errorf("s3 client: %w", err)
	}
	return &S3{cli: cli, prefix: strings.TrimRight(prefix, "/")}, nil
}

// Key joins the optional bucket-global prefix with the given key.
func (s *S3) Key(key string) string {
	key = strings.TrimLeft(key, "/")
	if s.prefix == "" {
		return key
	}
	return s.prefix + "/" + key
}

// Get fetches an object's bytes by key.
func (s *S3) Get(key string) ([]byte, error) {
	r, err := s.cli.Get(s.Key(key))
	if err != nil {
		return nil, err
	}
	b, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", key, err)
	}
	return b, nil
}

// GetStream returns the object body as an io.Reader for streaming assets.
func (s *S3) GetStream(key string) (io.Reader, error) {
	return s.cli.Get(s.Key(key))
}

// ListPrefixObject lists objects under a key prefix and returns the single object
// matching the exact key, or an empty Object (with empty ETag) if missing.
// We use this as a HEAD-like operation: one List call gives us the ETag.
func (s *S3) ListObject(key string) (Object, bool, error) {
	fullKey := s.Key(key)
	// jhunt/go-s3's List operates on the client's bucket; it returns all objects, no prefix arg.
	// In practice we want the manifest's metadata. We list the whole bucket and find it.
	// (Bucket sizes are small for personal use; if this grows, swap for a HEAD via raw HTTP.)
	objects, err := s.cli.List()
	if err != nil {
		return Object{}, false, err
	}
	for _, o := range objects {
		if o.Key == fullKey {
			return Object{Key: o.Key, ETag: cleanETag(o.ETag), Size: int64(o.Size), LastModified: o.LastModified.Unix()}, true, nil
		}
	}
	return Object{}, false, nil
}

// Object is our compact view of an S3 object's metadata.
type Object struct {
	Key          string
	ETag         string
	Size         int64
	LastModified int64
}

// ContentMeta carries metadata used when streaming an asset.
type ContentMeta struct {
	ContentType   string
	ContentLength int64
	ETag          string
}

// GuessContentType uses a small extension switch for assets.
func GuessContentType(name string) string {
	ext := strings.ToLower(path.Ext(name))
	switch ext {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".svg":
		return "image/svg+xml"
	case ".pdf":
		return "application/pdf"
	}
	return "application/octet-stream"
}

// cleanETag strips surrounding quotes from an S3 ETag.
func cleanETag(e string) string {
	return strings.Trim(e, `"`)
}

// httpStatusFromErr is a best-effort extractor for jhunt/go-s3 errors.
func httpStatusFromErr(err error) int {
	if err == nil {
		return 0
	}
	// jhunt/go-s3 wraps HTTP errors with status codes in the message; just check for 404.
	if strings.Contains(err.Error(), "404") || strings.Contains(strings.ToLower(err.Error()), "not found") {
		return http.StatusNotFound
	}
	return 0
}
