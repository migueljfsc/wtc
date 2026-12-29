// Package generic implements the /ingest/generic schema shared by the HTTP
// endpoint and the `wtc record` client.
package generic

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
)

// allowedSources are the sources a generic-ingest client may claim. github,
// flux, argocd, and alertmanager are reserved for their own ingest paths so a
// bearer token cannot spoof or overwrite rows those sources own.
var allowedSources = map[model.Source]bool{
	model.SourceGeneric:   true,
	model.SourceManual:    true,
	model.SourceHelm:      true,
	model.SourceKubectl:   true,
	model.SourceTerraform: true,
}

// reservedDedupPrefixes namespace the dedup keys of dedicated ingest paths
// (SPEC §1). Generic clients may not collide with them.
var reservedDedupPrefixes = []string{"gh:", "flux:", "argocd:", "am:"}

// LocalKey begins the dedup keys that wtc wrap and wtc record make up.
const LocalKey = "local:"

// Request is the JSON body accepted by POST /ingest/generic — an Event
// subset; the server fills id, ingested_at, and defaults.
type Request struct {
	Source     string   `json:"source,omitempty"` // default "generic"
	Kind       string   `json:"kind"`
	Status     string   `json:"status,omitempty"` // default "unknown"
	Env        string   `json:"env,omitempty"`
	Cluster    string   `json:"cluster,omitempty"`
	Namespace  string   `json:"namespace,omitempty"`
	Service    string   `json:"service,omitempty"`
	Repo       string   `json:"repo,omitempty"` // source repo (owner/name); facet dimension
	Actor      string   `json:"actor,omitempty"`
	Ref        string   `json:"ref,omitempty"`
	Artifact   string   `json:"artifact,omitempty"`
	Artifacts  []string `json:"artifacts,omitempty"` // stored in payload
	Files      []string `json:"files,omitempty"`     // that a merge or push changed; stored in payload
	Title      string   `json:"title"`
	URL        string   `json:"url,omitempty"`
	TS         string   `json:"ts,omitempty"` // RFC3339; default now
	DurationMS *int64   `json:"duration_ms,omitempty"`
	DedupKey   string   `json:"dedup_key,omitempty"` // default "generic:<id>"
	// Details are small structured facts (exit codes, change counts) stored
	// in the event payload alongside artifacts. Redacted before storage.
	Details map[string]any `json:"details,omitempty"`
}

// ToEvent converts the request into a validated Event. now is used for
// ingested_at and as the ts fallback.
func (r *Request) ToEvent(now time.Time) (*model.Event, error) {
	ev := &model.Event{
		ID:         model.NewID(),
		IngestedAt: now.UTC(),
		Source:     model.Source(r.Source),
		Kind:       model.Kind(r.Kind),
		Status:     model.Status(r.Status),
		Env:        r.Env,
		Cluster:    r.Cluster,
		Namespace:  r.Namespace,
		Service:    r.Service,
		Repo:       r.Repo,
		Actor:      r.Actor,
		Ref:        r.Ref,
		Artifact:   r.Artifact,
		Title:      r.Title,
		URL:        r.URL,
		DurationMS: r.DurationMS,
		DedupKey:   r.DedupKey,
	}

	if ev.Source == "" {
		ev.Source = model.SourceGeneric
	}
	if !allowedSources[ev.Source] {
		return nil, fmt.Errorf("source %q is reserved for its own ingest path (allowed: generic, manual, helm, kubectl, terraform)", ev.Source)
	}
	if ev.Status == "" {
		ev.Status = model.StatusUnknown
	}
	for _, prefix := range reservedDedupPrefixes {
		if strings.HasPrefix(ev.DedupKey, prefix) {
			return nil, fmt.Errorf("dedup_key prefix %q is reserved for its ingest path", prefix)
		}
	}
	if ev.DedupKey == "" {
		// No source-side identifier to derive from: a random key means this
		// delivery is NOT idempotent — retries create new rows. Clients that
		// need retry-safety must supply their own stable dedup_key.
		ev.DedupKey = "generic:" + ev.ID
	}

	if r.TS == "" {
		ev.TS = now.UTC()
	} else {
		ts, err := model.ParseTS(r.TS)
		if err != nil {
			return nil, err
		}
		ev.TS = ts
	}

	if len(r.Artifacts)+len(r.Files)+len(r.Details) > 0 {
		body := map[string]any{}
		for k, v := range r.Details {
			body[k] = v
		}
		if len(r.Artifacts) > 0 {
			body["artifacts"] = r.Artifacts
		}
		if len(r.Files) > 0 {
			body["files"] = r.Files
		}
		payload, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("encode payload: %w", err)
		}
		ev.Payload = string(payload)
	}

	if err := ev.Validate(); err != nil {
		return nil, err
	}
	return ev, nil
}
