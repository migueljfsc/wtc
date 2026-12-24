package server

import (
	"net/http"
	"time"

	"github.com/migueljfsc/wtc/internal/ingest/alertmanager"
)

// handleIngestAlertmanager receives Alertmanager webhook deliveries (bearer
// auth via the webhook's http_config). One event per alert episode:
// firing → started, resolved → succeeded on the same row.
func (s *Server) handleIngestAlertmanager(w http.ResponseWriter, r *http.Request) {
	body, ok := s.readBody(w, r)
	if !ok {
		return
	}
	s.capture(r, "alertmanager", "delivery", body)

	efs, err := alertmanager.Normalize(body, time.Now())
	if err != nil {
		s.writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	n, ok := s.ingestAll(w, r, "alertmanager", efs)
	if !ok {
		return
	}
	s.log.Info("alertmanager delivery", "alerts", n.Ingested)
	s.writeJSON(w, http.StatusAccepted, map[string]any{"status": "accepted", "alerts": n.Ingested})
}
