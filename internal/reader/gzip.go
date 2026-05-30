package reader

import (
	"bytes"
	"compress/gzip"
	"io"
)

func gzipReader(b []byte) (io.Reader, error) {
	return gzip.NewReader(bytes.NewReader(b))
}
