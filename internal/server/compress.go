package server

import (
	"compress/gzip"
	"io"
	"net/http"
	"strings"
	"sync"
)

// compressFrom is the size in bytes from which compressing is worth it.
const compressFrom = 1024

var gzipWriters = sync.Pool{New: func() any {
	zw, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed) // only fails for an unknown level
	return zw
}}

// compressed are the content types worth it. The live stream isn't one of them.
var compressed = map[string]bool{
	"application/json": true, "text/html": true, "text/css": true, "text/javascript": true, "image/svg+xml": true,
}

// withCompression sends large answers gzipped to clients that accept it. Other content
// passes through untouched, such as the live stream and /metrics.
func withCompression(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cw := &compressWriter{ResponseWriter: w, accepted: acceptsGzip(r)}
		defer cw.finish()
		next.ServeHTTP(cw, r)
	})
}

func acceptsGzip(r *http.Request) bool {
	for part := range strings.SplitSeq(r.Header.Get("Accept-Encoding"), ",") {
		name, q, _ := strings.Cut(strings.ReplaceAll(part, " ", ""), ";q=")
		if name == "gzip" {
			return strings.Trim(q, "0.") != "" || q == ""
		}
	}
	return false
}

// compressWriter holds the status back until the first write, whose size and
// content type decide whether to compress.
type compressWriter struct {
	http.ResponseWriter
	accepted bool
	status   int
	started  bool
	zw       *gzip.Writer // nil = passing through
}

func (w *compressWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
}

func (w *compressWriter) start(size int) {
	if w.started {
		return
	}
	w.started = true
	h := w.Header()
	if kind, _, _ := strings.Cut(h.Get("Content-Type"), ";"); compressed[kind] && size > 0 {
		h.Add("Vary", "Accept-Encoding")
		if w.accepted && size >= compressFrom && h.Get("Content-Encoding") == "" {
			h.Set("Content-Encoding", "gzip")
			h.Del("Content-Length")
			w.zw = gzipWriters.Get().(*gzip.Writer)
			w.zw.Reset(w.ResponseWriter)
		}
	}
	if w.status != 0 {
		w.ResponseWriter.WriteHeader(w.status)
	}
}

func (w *compressWriter) Write(p []byte) (int, error) {
	w.start(len(p))
	if w.zw != nil {
		return w.zw.Write(p)
	}
	return w.ResponseWriter.Write(p)
}

// Flush sends what was written so far, for answers that arrive piece by piece.
func (w *compressWriter) Flush() {
	w.start(0)
	if w.zw != nil {
		_ = w.zw.Flush()
	}
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (w *compressWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *compressWriter) finish() {
	w.start(0)
	if w.zw != nil {
		_ = w.zw.Close() // the client is gone when this fails
		gzipWriters.Put(w.zw)
	}
}
