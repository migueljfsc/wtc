package server

import (
	"cmp"
	"encoding/json"
	"net/http"
	"time"

	"github.com/migueljfsc/wtc/internal/ingest/argocd"
	"github.com/migueljfsc/wtc/internal/normalize"
)

// handleIngestArgoCD verifies the static X-WTC-Token shared secret, captures
// the raw notification body, and runs the full pipeline: parse → normalize →
// rules → suppress → ingest. Argo CD's notifications-controller templates the
// webhook body per operator (docs/setup/argocd-notifications.yaml ships the
// canonical shape the parser targets) and cannot compute a body HMAC like
// Flux's generic-hmac provider, so auth here is a static shared secret
// compared in constant time.
func (s *Server) handleIngestArgoCD(w http.ResponseWriter, r *http.Request) {
	if s.argocdWebhookToken == "" {
		// Fail closed: without a shared secret we cannot authenticate Argo CD.
		s.refuse(w, "argocd", http.StatusServiceUnavailable, "argocd webhooks not configured (sources.argocd.webhook_secret)")
		return
	}

	body, ok := s.readBody(w, r)
	if !ok {
		return
	}

	if !sameSecret(s.argocdWebhookToken, r.Header.Get(wtcTokenHeader)) {
		s.refuse(w, "argocd", http.StatusUnauthorized, "invalid argocd webhook token: it is not the one in sources.argocd.webhook_secret")
		return
	}

	s.capture(r, "argocd", argoCDCaptureName(body), body)

	n, err := argocd.Parse(body)
	if err != nil {
		s.refuse(w, "argocd", http.StatusBadRequest, err.Error())
		return
	}
	if missing := n.Missing(); missing != "" {
		s.incomplete.record("argocd", "the notification template doesn't say "+missing+"; "+
			"update it as in docs/setup/argocd.md, section 2", time.Now())
	}
	ev, facts, suppressKey := argocd.Normalize(n, time.Now())
	if ev == nil {
		s.writeStatus(w, "ignored")
		return
	}
	ef := normalize.EventFacts{Event: ev, Facts: facts}
	if !s.permitted(w, "argocd", s.argocdScope, ef) {
		return
	}
	key := cmp.Or(suppressKey, ev.DedupKey)
	if s.shed(w, "argocd", s.argocdSuppressor, key, "") {
		return
	}
	if !s.storeReconcile(w, r, "argocd", ef) {
		s.argocdSuppressor.Forget(key) // not stored: let the sender's retry through
	}
}

// argoCDCaptureName best-effort extracts app+trigger identity from the
// canonical notification body (docs/setup/argocd-notifications.yaml) so
// captured fixtures get a readable filename. Returns "" on any parse miss —
// capture.SanitizeFilename falls back to a generated ID, same as every
// other source when identity can't be recovered.
func argoCDCaptureName(body []byte) string {
	var f struct {
		App            string `json:"app"`
		OperationPhase string `json:"operationPhase"`
		SyncStatus     string `json:"syncStatus"`
		HealthStatus   string `json:"healthStatus"`
	}
	if err := json.Unmarshal(body, &f); err != nil || f.App == "" {
		return ""
	}
	trigger := f.OperationPhase
	if trigger == "" {
		trigger = f.SyncStatus
	}
	if trigger == "" {
		trigger = f.HealthStatus
	}
	if trigger == "" {
		return f.App
	}
	return f.App + "-" + trigger
}
