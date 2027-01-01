package store

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
)

// Applied is what Flux said about a commit that it brought to one of its objects.
type Applied struct {
	Object  string // such as Kustomization/shop/api
	Service string
	Kind    model.Kind // a reconcile changed nothing
	Status  model.Status
	Ref     string
	TS      time.Time
	Fetched bool     // the object gets an artifact, and nothing when that stays the same
	Changes []string // what it changed, such as "HelmRelease/shop/api configured"
}

// fluxObject is the one that an entry with this dedup key is about.
func fluxObject(key, cluster string) string {
	object, _ := strings.CutPrefix(key, "flux:"+cluster+":")
	object, _, _ = strings.Cut(object, ":")
	return object
}

// AppliedIn returns what Flux said about commits in one environment of a cluster, oldest
// first. A zero until means now.
func (s *Store) AppliedIn(ctx context.Context, env, cluster string, since, until time.Time) ([]Applied, error) {
	and, args := "", []any{env, cluster, model.FormatTS(since)}
	if !until.IsZero() {
		and = ` AND ts <= ?`
		args = append(args, model.FormatTS(until))
	}
	rows, err := s.readDB.QueryContext(ctx, `
SELECT dedup_key, service, kind, status, ref, ts,
	CASE WHEN payload LIKE '%"originRevision":"%' THEN 1 ELSE 0 END,
	CASE WHEN kind = 'reconcile' THEN '' ELSE payload END
FROM events
WHERE env = ? AND cluster = ? AND ts >= ?`+and+` AND source = 'flux' AND ref <> '' AND (`+deploying+` OR kind = 'reconcile')
ORDER BY ts, id`, args...)
	if err != nil {
		return nil, fmt.Errorf("applied commits: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Applied
	for rows.Next() {
		var a Applied
		var key, ts, payload string
		var fetched int
		if err := rows.Scan(&key, &a.Service, &a.Kind, &a.Status, &a.Ref, &ts, &fetched, &payload); err != nil {
			return nil, fmt.Errorf("applied commits: %w", err)
		}
		if a.TS, err = model.ParseTS(ts); err != nil {
			return nil, err
		}
		a.Object = fluxObject(key, cluster)
		a.Fetched = fetched == 1
		if payload != "" {
			var said struct {
				Changes []string `json:"changes"`
			}
			_ = json.Unmarshal([]byte(payload), &said) // what isn't there is unknown
			a.Changes = said.Changes
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// Carriers returns which Kustomization applies each HelmRelease of a cluster, both by their
// namespace and name.
func (s *Store) Carriers(ctx context.Context, cluster string) (map[string]string, error) {
	rows, err := s.readDB.QueryContext(ctx, `SELECT namespace, name, kustomization FROM flux_releases WHERE cluster = ? AND kustomization <> ''`, cluster)
	if err != nil {
		return nil, fmt.Errorf("what applies releases: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var namespace, name, by string
		if err := rows.Scan(&namespace, &name, &by); err != nil {
			return nil, fmt.Errorf("what applies releases: %w", err)
		}
		out[namespace+"/"+name] = by
	}
	return out, rows.Err()
}

// LatestApplied returns the last that Flux said about each object of a commit that changed
// nothing, unless it changed something later.
func (s *Store) LatestApplied(ctx context.Context) ([]model.Event, error) {
	latest, err := s.latestPer(ctx, s.perObject(), `source = 'flux' AND (`+deploying+` OR kind = 'reconcile') AND status = 'succeeded' AND ref <> ''`, nil)
	return slices.DeleteFunc(latest, func(e model.Event) bool { return e.Kind != model.KindReconcile }), err
}
