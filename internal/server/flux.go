package server

import (
	"net/http"
	"strings"
	"time"

	"github.com/migueljfsc/wtc/internal/ingest/flux"
	"github.com/migueljfsc/wtc/internal/normalize"
)

// handleIngestFlux verifies the notification-controller generic-hmac
// signature (X-Signature: sha256=<hex>, pinned by captured deliveries) and
// runs the full pipeline: parse → normalize → rules → suppress → ingest.
func (s *Server) handleIngestFlux(w http.ResponseWriter, r *http.Request) {
	if s.fluxHMACKey == "" {
		s.refuse(w, "flux", http.StatusServiceUnavailable, "flux ingest not configured (sources.flux.hmac_key)")
		return
	}

	body, ok := s.readBody(w, r)
	if !ok {
		return
	}

	// The generic-hmac provider signs the raw body; accept the hex signature with
	// or without its "sha256=" prefix.
	sig := strings.TrimPrefix(r.Header.Get("X-Signature"), "sha256=")
	if !validHexHMAC("sha256", s.fluxHMACKey, sig, body) {
		// Capture even rejected deliveries (marked) so a mistaken assumption
		// about the header format is visible in the capture dir instead of
		// silently dropping everything. Auth still fails closed.
		s.capture(r, "flux", "unverified", body, "X-Signature", "Gotk-Component")
		s.refuse(w, "flux", http.StatusUnauthorized, "invalid flux signature: the sender's key is not the one in sources.flux.hmac_key")
		return
	}
	s.capture(r, "flux", "event", body, "X-Signature", "Gotk-Component")

	fe, err := flux.Parse(body)
	if err != nil {
		s.refuse(w, "flux", http.StatusBadRequest, err.Error())
		return
	}
	ev, facts := flux.Normalize(fe, time.Now())
	if ev == nil {
		// Progressing pre-events carry no outcome; the reconcile result
		// arrives seconds later.
		s.writeStatus(w, "ignored")
		return
	}
	s.ingestReconcile(w, r, "flux", normalize.EventFacts{Event: ev, Facts: facts}, s.fluxScope, s.fluxSuppressor, ev.DedupKey)
}
