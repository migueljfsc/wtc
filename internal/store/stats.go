package store

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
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

// Match reports whether (env, cluster, service, owner) is in scope — for
// Go-side filtering (DORA/changesets, which aggregate in memory).
func (a AggScope) Match(env, cluster, service, owner string) bool {
	return inSet(a.Envs, env) && inSet(a.Clusters, cluster) &&
		inSet(a.Services, service) && inSet(a.Owners, owner)
}

func inSet(set []string, v string) bool { return len(set) == 0 || slices.Contains(set, v) }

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

	window := ` WHERE ts >= ? AND ts <= ? AND ` + s.dialect.listed()
	from := `events` + window
	args := []any{model.FormatTS(since), model.FormatTS(until)}
	if own, places, cargs := scope.conds(s.dialect); own != "" {
		args = append(args, cargs...)
		from = `(SELECT ts, status FROM ` + from + ` AND ` + own + ` UNION ALL
SELECT ts, status FROM ` + s.dialect.placedEvents() + window + ` AND ` + places + ` AND NOT (` + own + `)) AS scoped`
		args = slices.Concat(args, args, cargs)
	}
	rows, err := s.readDB.QueryContext(ctx, `
SELECT `+spec.sqlExpr+` AS bucket,
       COUNT(*),
       SUM(CASE WHEN status = 'succeeded' THEN 1 ELSE 0 END),
       SUM(CASE WHEN status = 'failed' THEN 1 ELSE 0 END)
FROM `+from+`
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
	where := `kind = 'deploy' AND env != '' AND ts >= ? AND ts <= ?`
	args := []any{model.FormatTS(since), model.FormatTS(until)}
	if own, _, cargs := scope.conds(s.dialect); own != "" {
		where += ` AND ` + own
		args = append(args, cargs...)
	}
	rows, err := s.readDB.QueryContext(ctx,
		`SELECT env, status, ts, service, source, title FROM events WHERE `+where+` ORDER BY ts DESC`, args...)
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
		var e model.Event
		if err := rows.Scan(&env, &status, &tsStr, &service, &e.Source, &e.Title); err != nil {
			return nil, fmt.Errorf("deploy stats scan: %w", err)
		}
		if e.WasThere() {
			continue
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
	// Gone are the envs that everything was removed from, and since when.
	Gone map[string]time.Time `json:"gone,omitempty"`
}

// FacetLink is one service, repo and owner that occur together.
type FacetLink struct {
	Service string `json:"service"`
	Repo    string `json:"repo"`
	Owner   string `json:"owner"`
}

// MaxFacetValues caps each dimension so a high-cardinality column (many
// actors/previews) can't return an unbounded list.
const MaxFacetValues = 500

// maxFacetLinks caps the combinations the same way.
const maxFacetLinks = 5000

// isService is the condition for events whose service is one. A rule can name it after each
// object of a GitOps engine, also after one that only fetches charts, passes commits on or
// commits new image tags.
const isService = `(kind <> 'reconcile' AND NOT (kind = 'push' AND source = 'flux'))`

// Facets returns the sorted distinct non-empty source/env/cluster/service/repo/owner/actor values.
// One pass over the events finds them all; each on its own would take one as well.
// Previews are the last envs, so that they can't push out the others.
func (s *Store) Facets(ctx context.Context, previews model.Previews) (*Facets, error) {
	rows, err := s.readDB.QueryContext(ctx,
		`SELECT DISTINCT source, env, cluster, CASE WHEN `+isService+` THEN service ELSE '' END, repo, owner, actor, coalesce(places, '') FROM events`)
	if err != nil {
		return nil, fmt.Errorf("facets: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var seen [7]map[string]bool
	for i := range seen {
		seen[i] = map[string]bool{}
	}
	links := map[FacetLink]bool{}
	for rows.Next() {
		var v [7]string
		var encoded string
		if err := rows.Scan(&v[0], &v[1], &v[2], &v[3], &v[4], &v[5], &v[6], &encoded); err != nil {
			return nil, fmt.Errorf("facets scan: %w", err)
		}
		places, err := decodePlaces(encoded)
		if err != nil {
			return nil, fmt.Errorf("facets: %w", err)
		}
		ev := model.Event{Env: v[1], Cluster: v[2], Service: v[3], Owner: v[5], Places: places}
		for _, p := range ev.Everywhere() {
			v[1], v[2], v[3], v[5] = p.Env, p.Cluster, p.Service, p.Owner
			for i := range v {
				seen[i][v[i]] = true
			}
			if l := (FacetLink{Service: v[3], Repo: v[4], Owner: v[5]}); l.Service != "" || l.Repo != "" && l.Owner != "" {
				links[l] = true
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("facets: %w", err)
	}

	values := func(i int) []string {
		delete(seen[i], "")
		out := slices.AppendSeq([]string{}, maps.Keys(seen[i])) // [] in JSON, never null
		slices.Sort(out)
		if i == 1 {
			preview := slices.DeleteFunc(slices.Clone(out), func(env string) bool { return !previews.Match(env) })
			out = append(slices.DeleteFunc(out, previews.Match), preview...)
		}
		return out[:min(len(out), MaxFacetValues)]
	}
	f := &Facets{
		Sources: values(0), Envs: values(1), Clusters: values(2), Services: values(3),
		Repos: values(4), Owners: values(5), Actors: values(6),
		Links: slices.AppendSeq([]FacetLink{}, maps.Keys(links)),
	}
	if f.Gone, err = s.Emptied(ctx, "env", time.Time{}); err != nil {
		return nil, err
	}
	slices.SortFunc(f.Links, func(a, b FacetLink) int {
		return cmp.Or(cmp.Compare(a.Service, b.Service), cmp.Compare(a.Repo, b.Repo), cmp.Compare(a.Owner, b.Owner))
	})
	f.Links = f.Links[:min(len(f.Links), maxFacetLinks)]
	return f, nil
}
