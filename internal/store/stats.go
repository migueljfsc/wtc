package store

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
)

// AggScope narrows a dashboard/changeset/diff aggregation to a subset of
// environments, services and owners — this is how the global scope bar filters
// every view, not just the timeline. Empty slices are unconstrained.
type AggScope struct {
	Envs     []string
	Clusters []string
	Services []string
	Owners   []string
}

// sqlConds builds the ` AND col IN (…)` fragment + args for SQL-side filtering.
// Columns are fixed literals, never user input. ("", nil) when unconstrained.
func (a AggScope) sqlConds() (string, []any) {
	var frags []string
	var args []any
	in := func(col string, vals []string) {
		if len(vals) == 0 {
			return
		}
		ph := make([]string, len(vals))
		for i, v := range vals {
			ph[i] = "?"
			args = append(args, v)
		}
		frags = append(frags, col+" IN ("+strings.Join(ph, ",")+")")
	}
	in("env", a.Envs)
	in("cluster", a.Clusters)
	in("service", a.Services)
	in("owner", a.Owners)
	if len(frags) == 0 {
		return "", nil
	}
	return " AND " + strings.Join(frags, " AND "), args
}

// Match reports whether (env, cluster, service, owner) is in scope — for
// Go-side filtering (DORA/changesets, which aggregate in memory).
func (a AggScope) Match(env, cluster, service, owner string) bool {
	return inSet(a.Envs, env) && inSet(a.Clusters, cluster) &&
		inSet(a.Services, service) && inSet(a.Owners, owner)
}

func inSet(set []string, v string) bool {
	if len(set) == 0 {
		return true
	}
	for _, s := range set {
		if s == v {
			return true
		}
	}
	return false
}

// Dashboard aggregations (DORA-ish portal metrics). All grouping is
// done in SQL over the events table; ts is stored as sortable fixed-width UTC
// ISO-8601 text, so substr slices the bucket label directly (portable across
// sqlite and postgres). Buckets are UTC — the client formats to local for
// display.

// maxBuckets caps a single activity request so an hour-bucketed multi-year
// window can't allocate an unbounded slice.
const maxBuckets = 2000

// ErrInvalidBucket marks an unknown bucket, or one too small for the window —
// client input error, not a storage failure. Handlers map it to 400.
var ErrInvalidBucket = errors.New("invalid bucket")

// ActivityBucket is one time slice of overall event activity.
type ActivityBucket struct {
	TS        string `json:"ts"`        // bucket start: "2006-01-02" (day) or "2006-01-02T15:00" (hour), UTC
	Total     int    `json:"total"`     // all events in the slice
	Succeeded int    `json:"succeeded"` // status = succeeded
	Failed    int    `json:"failed"`    // status = failed
}

// ActivityStats is the events-over-time series for the dashboard.
type ActivityStats struct {
	Since   time.Time        `json:"since"`
	Until   time.Time        `json:"until"`
	Bucket  string           `json:"bucket"` // "day" | "hour"
	Buckets []ActivityBucket `json:"buckets"`
}

type bucketSpec struct {
	sqlExpr string // SQL expression producing the bucket label from ts
	goFmt   string // matching Go layout
	step    time.Duration
}

// bucketSpecFor builds the bucket label straight from the stored text: ts is
// canonical fixed-width UTC ("2006-01-02T15:04:05.000Z"), so substr slices the
// day/hour prefix without any datetime function — portable across sqlite and
// postgres, replacing the sqlite-only strftime.
func bucketSpecFor(bucket string) (bucketSpec, error) {
	switch bucket {
	case "day":
		return bucketSpec{sqlExpr: "substr(ts, 1, 10)", goFmt: "2006-01-02", step: 24 * time.Hour}, nil
	case "hour":
		return bucketSpec{sqlExpr: "substr(ts, 1, 13) || ':00'", goFmt: "2006-01-02T15:00", step: time.Hour}, nil
	default:
		return bucketSpec{}, fmt.Errorf("%w %q: want day or hour", ErrInvalidBucket, bucket)
	}
}

// ActivityStats returns a contiguous (gap-filled) event-count series in
// [since, until) at day or hour granularity.
func (s *Store) ActivityStats(ctx context.Context, since, until time.Time, bucket string, scope AggScope) (*ActivityStats, error) {
	spec, err := bucketSpecFor(bucket)
	if err != nil {
		return nil, err
	}
	since, until = since.UTC(), until.UTC()
	if !until.After(since) {
		return &ActivityStats{Since: since, Until: until, Bucket: bucket, Buckets: []ActivityBucket{}}, nil
	}
	// Guard against an unbounded gap-fill (e.g. hour buckets over years).
	start := since.Truncate(spec.step)
	if until.Sub(start)/spec.step > maxBuckets {
		return nil, fmt.Errorf("%w: window too large for %s buckets (max %d), narrow the range", ErrInvalidBucket, bucket, maxBuckets)
	}

	cond, cargs := scope.sqlConds()
	args := append([]any{model.FormatTS(since), model.FormatTS(until)}, cargs...)
	rows, err := s.readDB.QueryContext(ctx, `
SELECT `+spec.sqlExpr+` AS bucket,
       COUNT(*),
       SUM(CASE WHEN status = 'succeeded' THEN 1 ELSE 0 END),
       SUM(CASE WHEN status = 'failed' THEN 1 ELSE 0 END)
FROM events
WHERE ts >= ? AND ts <= ?`+cond+`
GROUP BY bucket`, args...)
	if err != nil {
		return nil, fmt.Errorf("activity stats: %w", err)
	}
	defer func() { _ = rows.Close() }()

	counts := map[string]ActivityBucket{}
	for rows.Next() {
		var b ActivityBucket
		if err := rows.Scan(&b.TS, &b.Total, &b.Succeeded, &b.Failed); err != nil {
			return nil, fmt.Errorf("activity stats scan: %w", err)
		}
		counts[b.TS] = b
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("activity stats: %w", err)
	}

	// Gap-fill so the chart is contiguous — bucket labels are generated in the
	// same UTC layout strftime produced, so lookups line up.
	buckets := make([]ActivityBucket, 0, int(until.Sub(start)/spec.step)+1)
	for t := start; t.Before(until); t = t.Add(spec.step) {
		label := t.Format(spec.goFmt)
		if b, ok := counts[label]; ok {
			buckets = append(buckets, b)
		} else {
			buckets = append(buckets, ActivityBucket{TS: label})
		}
	}
	return &ActivityStats{Since: since, Until: until, Bucket: bucket, Buckets: buckets}, nil
}

// EnvDeployStats is per-environment deploy activity for the dashboard's
// frequency/failure tiles and env-health cards.
type EnvDeployStats struct {
	Env        string     `json:"env"`
	Total      int        `json:"total"` // deploy events in the window
	Succeeded  int        `json:"succeeded"`
	Failed     int        `json:"failed"`
	Services   int        `json:"services"`          // distinct services deployed
	LastTS     *time.Time `json:"last_ts,omitempty"` // most recent deploy
	LastStatus string     `json:"last_status,omitempty"`
}

// DeployStats is the per-env deploy summary over a window.
type DeployStats struct {
	Since time.Time        `json:"since"`
	Until time.Time        `json:"until"`
	Envs  []EnvDeployStats `json:"envs"`
}

// DeployStats aggregates deploy events per (mapped) environment in
// [since, until). Unmapped (env="") deploys are excluded — the dashboard is
// per-environment; env="" is surfaced by doctor instead.
func (s *Store) DeployStats(ctx context.Context, since, until time.Time, scope AggScope) (*DeployStats, error) {
	since, until = since.UTC(), until.UTC()
	cond, cargs := scope.sqlConds()
	args := append([]any{model.FormatTS(since), model.FormatTS(until)}, cargs...)
	rows, err := s.readDB.QueryContext(ctx, `
SELECT env, status, ts, service
FROM events
WHERE kind = 'deploy' AND env != '' AND ts >= ? AND ts <= ?`+cond+`
ORDER BY ts DESC`, args...)
	if err != nil {
		return nil, fmt.Errorf("deploy stats: %w", err)
	}
	defer func() { _ = rows.Close() }()

	type acc struct {
		st       EnvDeployStats
		services map[string]struct{}
	}
	byEnv := map[string]*acc{}
	for rows.Next() {
		var env, status, tsStr, service string
		if err := rows.Scan(&env, &status, &tsStr, &service); err != nil {
			return nil, fmt.Errorf("deploy stats scan: %w", err)
		}
		a := byEnv[env]
		if a == nil {
			a = &acc{st: EnvDeployStats{Env: env}, services: map[string]struct{}{}}
			byEnv[env] = a
		}
		a.st.Total++
		switch model.Status(status) {
		case model.StatusSucceeded:
			a.st.Succeeded++
		case model.StatusFailed:
			a.st.Failed++
		}
		if service != "" {
			a.services[service] = struct{}{}
		}
		// Rows arrive newest-first, so the first one seen per env is the latest.
		if a.st.LastTS == nil {
			if ts, err := model.ParseTS(tsStr); err == nil {
				a.st.LastTS = &ts
				a.st.LastStatus = status
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("deploy stats: %w", err)
	}

	envs := make([]EnvDeployStats, 0, len(byEnv))
	for _, a := range byEnv {
		a.st.Services = len(a.services)
		envs = append(envs, a.st)
	}
	sort.Slice(envs, func(i, j int) bool { return envs[i].Env < envs[j].Env })
	return &DeployStats{Since: since, Until: until, Envs: envs}, nil
}

// Facets are the distinct dimension values present in the ledger, for the
// timeline's filter dropdowns. Kind and status are fixed enums (the client
// knows them); env/cluster/service/actor are dynamic.
type Facets struct {
	Sources  []string `json:"sources"`
	Envs     []string `json:"envs"`
	Clusters []string `json:"clusters"`
	Services []string `json:"services"`
	Repos    []string `json:"repos"`
	Owners   []string `json:"owners"`
	Actors   []string `json:"actors"`
	// Links are the service/repo/owner combinations seen on one event, so a
	// client can narrow one filter by another. Any of the three can be empty.
	Links []FacetLink `json:"links"`
}

// FacetLink is one service, repo and owner that occur together.
type FacetLink struct {
	Service string `json:"service"`
	Repo    string `json:"repo"`
	Owner   string `json:"owner"`
}

// maxFacetValues caps each dimension so a high-cardinality column (many
// actors/ephemeral envs) can't return an unbounded list.
const maxFacetValues = 500

// maxFacetLinks caps the combinations the same way.
const maxFacetLinks = 5000

// Facets returns the sorted distinct non-empty source/env/cluster/service/repo/owner/actor values.
func (s *Store) Facets(ctx context.Context) (*Facets, error) {
	distinct := func(col string) ([]string, error) {
		// col is a fixed literal from the call sites below, never user input.
		rows, err := s.readDB.QueryContext(ctx,
			`SELECT DISTINCT `+col+` FROM events WHERE `+col+` != '' ORDER BY `+col+` LIMIT ?`,
			maxFacetValues)
		if err != nil {
			return nil, fmt.Errorf("facets %s: %w", col, err)
		}
		defer func() { _ = rows.Close() }()
		out := []string{} // marshals as [], never null — clients index facet lists
		for rows.Next() {
			var v string
			if err := rows.Scan(&v); err != nil {
				return nil, fmt.Errorf("facets %s scan: %w", col, err)
			}
			out = append(out, v)
		}
		return out, rows.Err()
	}

	f := &Facets{}
	var err error
	if f.Sources, err = distinct("source"); err != nil {
		return nil, err
	}
	if f.Envs, err = distinct("env"); err != nil {
		return nil, err
	}
	if f.Clusters, err = distinct("cluster"); err != nil {
		return nil, err
	}
	if f.Services, err = distinct("service"); err != nil {
		return nil, err
	}
	if f.Repos, err = distinct("repo"); err != nil {
		return nil, err
	}
	if f.Owners, err = distinct("owner"); err != nil {
		return nil, err
	}
	if f.Actors, err = distinct("actor"); err != nil {
		return nil, err
	}
	if f.Links, err = s.facetLinks(ctx); err != nil {
		return nil, err
	}
	return f, nil
}

func (s *Store) facetLinks(ctx context.Context) ([]FacetLink, error) {
	rows, err := s.readDB.QueryContext(ctx,
		`SELECT DISTINCT service, repo, owner FROM events
		 WHERE service != '' OR (repo != '' AND owner != '')
		 ORDER BY service, repo, owner LIMIT ?`, maxFacetLinks)
	if err != nil {
		return nil, fmt.Errorf("facet links: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []FacetLink{}
	for rows.Next() {
		var l FacetLink
		if err := rows.Scan(&l.Service, &l.Repo, &l.Owner); err != nil {
			return nil, fmt.Errorf("facet links scan: %w", err)
		}
		out = append(out, l)
	}
	return out, rows.Err()
}
