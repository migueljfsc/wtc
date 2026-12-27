package server

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"time"

	"github.com/migueljfsc/wtc/internal/ingest/generic"
	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store"
)

// retryWithin is how soon a failed migration runs again if something restarts it.
// Kubernetes waits for up to 6 minutes, and then has to start a pod.
const retryWithin = 15 * time.Minute

// countRetry finds the entry of a migration that failed the same way shortly before, and
// counts this attempt there: something restarts it until it works. That is one failed
// change. It returns "" when this one is news.
func (s *Server) countRetry(ctx context.Context, ev *model.Event) (id string, err error) {
	run := runOf(ev)
	if ev.Kind != model.KindSchemaChange || ev.Status != model.StatusFailed || run == "" || !strings.HasPrefix(ev.DedupKey, generic.LocalKey) {
		return "", nil
	}
	f := store.Filter{
		Sources:  []string{string(ev.Source)},
		Kinds:    []string{string(model.KindSchemaChange), string(model.KindReconcile)}, // the latter had nothing to do
		Statuses: []string{string(model.StatusFailed), string(model.StatusSucceeded)},
		Limit:    recentEntries,
	}
	if ev.Env != "" {
		f.Envs = []string{ev.Env}
	}
	if ev.Service != "" {
		f.Services = []string{ev.Service}
	}
	entries, _, err := s.store.ListEvents(ctx, f)
	if err != nil {
		return "", err
	}
	began := ev.TS
	if ev.DurationMS != nil {
		began = began.Add(-time.Duration(*ev.DurationMS) * time.Millisecond)
	}
	for i := range entries {
		e := &entries[i]
		if e.Env != ev.Env || e.Service != ev.Service || e.Cluster != ev.Cluster || e.Namespace != ev.Namespace || runOf(e) != run {
			continue
		}
		last := e.TS
		if a := e.Attempts(); a.Last.After(last) {
			last = a.Last
		}
		if e.DedupKey == ev.DedupKey || !alike(e, ev) || began.Sub(last) > retryWithin {
			return "", nil
		}
		e.CountAttempt(ev.TS, "")
		return e.ID, s.store.Absorb(ctx, e, ev.DedupKey)
	}
	return "", nil
}

// runOf is what wtc wrap ran, as its title says it without the outcome.
func runOf(e *model.Event) string {
	var p struct {
		Run string `json:"run"`
	}
	_ = json.Unmarshal([]byte(e.Payload), &p) // others may use the word for something else
	return p.Run
}

// alike reports whether an attempt failed like those that an entry stands for.
func alike(e, attempt *model.Event) bool {
	first := *e
	first.ForgetAttempts()
	var a, b any
	return first.Status == attempt.Status && first.Title == attempt.Title &&
		json.Unmarshal([]byte(first.Payload), &a) == nil && json.Unmarshal([]byte(attempt.Payload), &b) == nil && reflect.DeepEqual(a, b)
}
