package server

import (
	"net/http"

	"github.com/migueljfsc/wtc/internal/capture"
)

// capture dumps an incoming ingest request's body and headers when a capture
// directory is configured, so real payloads can be frozen into testdata/ fixtures.
// Dev-only by design; never fails the request.
//
// Only Content-Type, User-Agent and the headers named are written. Never name one
// that carries a secret as is (X-Gitlab-Token, X-WTC-Token).
func (s *Server) capture(r *http.Request, source, name string, body []byte, headers ...string) {
	if s.captureDir == "" {
		return
	}
	kept := map[string]string{}
	for _, h := range append([]string{"Content-Type", "User-Agent"}, headers...) {
		if v := r.Header.Get(h); v != "" {
			kept[h] = v
		}
	}
	if err := capture.Body(s.captureDir, source, name, kept, body); err != nil {
		s.log.Error("capture", "source", source, "name", name, "error", err)
	}
}
