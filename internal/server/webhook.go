package server

import (
	"cmp"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/migueljfsc/wtc/internal/ingest/mapping"
	"github.com/migueljfsc/wtc/internal/metrics"
	"github.com/migueljfsc/wtc/internal/normalize"
)

// handleIngestWebhook is the config-declared mapping webhook. It resolves
// the source by path name, authenticates (static token or HMAC per the source's
// config), captures the raw body, then maps payload→Event via the operator's
// templates and runs the standard pipeline (rules → redaction → upsert).
func (s *Server) handleIngestWebhook(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	m, ok := s.mappers[name]
	if !ok {
		s.writeError(w, http.StatusNotFound, "no mapping webhook named "+name)
		return
	}

	body, ok := s.readBody(w, r)
	if !ok {
		return
	}

	if !authorizeWebhook(m.AuthConfig(), r, body) {
		s.refuse(w, name, http.StatusUnauthorized, "webhook authentication failed")
		return
	}

	s.capture(r, "webhook", name, body)

	var root any
	if err := json.Unmarshal(body, &root); err != nil {
		s.refuse(w, name, http.StatusBadRequest, "body is not valid JSON")
		return
	}

	ef, err := m.Normalize(root, time.Now())
	if err != nil {
		// Template/mapping failure: surface it (doctor) and reject so the sender
		// can retry — never a silent drop.
		metrics.MappingErrors.WithLabelValues(name).Inc()
		s.mapErrs.record(name, err.Error(), time.Now())
		s.log.Error("mapping webhook", "source", name, "error", err)
		s.writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}

	n, ok := s.ingestAll(w, r, name, []normalize.EventFacts{ef})
	if !ok {
		return
	}
	s.log.Info("webhook delivery", "source", name, "deduped", n.Deduped > 0)
	s.writeJSON(w, n.status(), n)
}

// authorizeWebhook verifies a mapping webhook request against its configured
// auth: a static shared secret in a header (constant-time compare, default
// X-WTC-Token) or an HMAC the sender computed over the raw body.
func authorizeWebhook(a mapping.Auth, r *http.Request, body []byte) bool {
	if a.HMAC != nil && a.HMAC.Secret != "" {
		got := strings.TrimPrefix(r.Header.Get(a.HMAC.Header), a.HMAC.Prefix)
		return validHexHMAC(a.HMAC.Algo, a.HMAC.Secret, got, body)
	}
	return sameSecret(a.Token, r.Header.Get(cmp.Or(a.Header, wtcTokenHeader))) // no token: fail closed
}
