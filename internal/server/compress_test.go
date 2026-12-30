package server

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLargeTextIsCompressed(t *testing.T) {
	big := `{"items":"` + strings.Repeat("change ", 1000) + `"}`
	for name, c := range map[string]struct {
		accept, contentType, body string
		status                    int
		compressed                bool
	}{
		"large json":            {"gzip, deflate, br", "application/json", big, 200, true},
		"large json error":      {"gzip", "application/json", big, 500, true},
		"client can't":          {"", "application/json", big, 200, false},
		"client refuses":        {"gzip;q=0", "application/json", big, 200, false},
		"not worth it":          {"gzip", "application/json", `{"ok":true}`, 200, false},
		"the portal's code":     {"gzip", "text/javascript; charset=utf-8", big, 200, true},
		"the portal's page":     {"gzip", "text/html; charset=utf-8", big, 200, true},
		"a font":                {"gzip", "font/woff2", big, 200, false},
		"live stream":           {"gzip", "text/event-stream", big, 200, false},
		"nothing in the answer": {"gzip", "application/json", "", 204, false},
	} {
		t.Run(name, func(t *testing.T) {
			h := withCompression(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", c.contentType)
				w.WriteHeader(c.status)
				if c.body != "" {
					_, _ = io.WriteString(w, c.body)
				}
			}))
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.Header.Set("Accept-Encoding", c.accept)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != c.status {
				t.Errorf("status %d, want %d", rec.Code, c.status)
			}
			if got := rec.Header().Get("Content-Encoding") == "gzip"; got != c.compressed {
				t.Fatalf("compressed %v, want %v", got, c.compressed)
			}
			var body io.Reader = rec.Body
			if c.compressed {
				if rec.Body.Len() > len(c.body)/5 {
					t.Errorf("still %d of %d bytes", rec.Body.Len(), len(c.body))
				}
				zr, err := gzip.NewReader(rec.Body)
				if err != nil {
					t.Fatal(err)
				}
				body = zr
			}
			if got, err := io.ReadAll(body); err != nil || string(got) != c.body {
				t.Errorf("body differs (err %v)", err)
			}
			if c.compressed && rec.Header().Get("Vary") != "Accept-Encoding" {
				t.Errorf("Vary is %q", rec.Header().Get("Vary"))
			}
		})
	}
}

// An export is written piece by piece and must arrive that way.
func TestCompressedAnswerCanBeFlushed(t *testing.T) {
	srv := httptest.NewServer(withCompression(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, strings.Repeat("a", 2*compressFrom))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})))
	defer srv.Close()
	res, err := srv.Client().Get(srv.URL) // Go asks for gzip and unpacks it
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	if !res.Uncompressed {
		t.Error("not compressed")
	}
	if _, err := io.ReadFull(res.Body, make([]byte, 2*compressFrom)); err != nil {
		t.Error(err)
	}
}
