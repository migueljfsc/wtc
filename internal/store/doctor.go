package store

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
)

// SourceHealth summarizes one ingest source's recent activity.
type SourceHealth struct {
	Source   string    `json:"source"`
	Count24h int       `json:"count_24h"`
	LastTS   time.Time `json:"last_ts"`
}

// PollState is one poller high-water mark row.
type PollState struct {
	Repo      string    `json:"repo"`
	Resource  string    `json:"resource"`
	Watermark time.Time `json:"watermark"`
	UpdatedAt time.Time `json:"updated_at"`
}

// WebhookChurn flags a likely-unstable mapping-webhook dedup_key: rows
// sharing (source, title, kind, status) that landed inside a tight window but
// under DISTINCT dedup_keys — the signature of a sender retrying with a key
// that varies per delivery (e.g. embeds a timestamp). Legitimate distinct
// changes do not cluster this tightly. Heuristic, meant to be eyeballed.
type WebhookChurn struct {
	Source  string `json:"source"`
	Title   string `json:"title"`
	Rows    int    `json:"rows"`     // distinct dedup_keys in the cluster
	WindowS int    `json:"window_s"` // seconds the cluster spans
}

// SourceError counts the recent deliveries of a source that had a problem.
// Populated by the server (in-memory) and merged into the doctor report.
type SourceError struct {
	Source    string    `json:"source"`
	Count     int       `json:"count"`
	LastError string    `json:"last_error"`
	LastAt    time.Time `json:"last_at"`
}

// PollFailure is a poller that can't read some of its repos.
type PollFailure struct {
	Source    string    `json:"source"`
	Since     time.Time `json:"since"`
	Repos     []string  `json:"repos"` // the ones failing the longest first
	LastError string    `json:"last_error"`
}

// Unheard are Flux objects of one namespace that a Kustomization changed, but that never
// reported anything themselves. Their namespace is missing from the Alert.
type Unheard struct {
	Cluster   string    `json:"cluster"`
	Kind      string    `json:"kind"`
	Namespace string    `json:"namespace"`
	Objects   []string  `json:"objects"`
	Since     time.Time `json:"since"` // the first change
}

// Alias is a service that has one name where it is deployed, and another in its repo.
type Alias struct {
	Service string `json:"service"` // as it is deployed
	Called  string `json:"called"`  // what its builds and merges are filed under
	Repo    string `json:"repo"`
	Source  string `json:"source"` // of the builds and merges
}

// Conflict is a service of one environment that is several objects of the same kind, in
// different namespaces. Whichever changed last counts as what the service runs.
type Conflict struct {
	Env     string   `json:"env"`
	Cluster string   `json:"cluster"`
	Service string   `json:"service"`
	Objects []string `json:"objects"` // such as "HelmRelease shop/web"
}

// maxClockSkew is how far ahead of the server an event's time may be before
// doctor calls the sender's clock wrong.
const maxClockSkew = 10 * time.Minute

// ClockSkew is a source that sent events dated in the future. The latest one's
// title helps to find the sender behind a source shared by many, like generic.
type ClockSkew struct {
	Source      string    `json:"source"`
	Count       int       `json:"count"`
	LatestTitle string    `json:"latest_title"`
	LatestTS    time.Time `json:"latest_ts"`
}

// DoctorReport is the /api/v1/doctor payload (SPEC §6). OldestEvent lets an
// operator eyeball retention (how far back the ledger reaches vs. keep), so it leaves out
// what is older and kept because it is still the case; a
// dedup-drop counter is still not tracked.
type DoctorReport struct {
	TotalEvents          int64          `json:"total_events"`
	DBSizeBytes          int64          `json:"db_size_bytes"`
	OldestEvent          *time.Time     `json:"oldest_event,omitempty"` // nil on an empty ledger
	Sources              []SourceHealth `json:"sources"`
	Waiting              []string       `json:"waiting,omitempty"`          // set up, but nothing has arrived yet
	WaitingClusters      []string       `json:"waiting_clusters,omitempty"` // named in the rules, but the ledger has nothing from them
	PollFailures         []PollFailure  `json:"poll_failures,omitempty"`    // pollers that don't get through
	Refused              []SourceError  `json:"refused,omitempty"`          // deliveries turned away, by the reason of the latest
	Incomplete           []SourceError  `json:"incomplete,omitempty"`       // stored, but the sender leaves something out
	Unheard              []Unheard      `json:"unheard,omitempty"`          // Flux objects that an Alert leaves out
	Conflicts            []Conflict     `json:"conflicts,omitempty"`        // services that are several objects
	Aliases              []Alias        `json:"aliases,omitempty"`          // services with another name in their repo
	Unmapped24h          int            `json:"unmapped_24h"`
	UnmappedSamples      []string       `json:"unmapped_samples,omitempty"` // the latest title of each sender
	UnownedServices      []string       `json:"unowned_services,omitempty"` // services absent from the catalog (only when a catalog is in use)
	ClockSkew24h         int            `json:"clock_skew_24h"`
	ClockSkewSources     []ClockSkew    `json:"clock_skew_sources,omitempty"` // who sent them
	Poll                 []PollState    `json:"poll,omitempty"`
	WebhookChurn         []WebhookChurn `json:"webhook_churn,omitempty"`          // unstable dedup_key heuristic
	WebhookMappingErrors []SourceError  `json:"webhook_mapping_errors,omitempty"` // recent template eval failures
}

// Findings counts what there is to look at, by the report's name for it.
func (r *DoctorReport) Findings() map[string]int {
	return map[string]int{
		"waiting":                len(r.Waiting) + len(r.WaitingClusters),
		"poll_failures":          len(r.PollFailures),
		"refused":                len(r.Refused),
		"incomplete":             len(r.Incomplete),
		"unheard":                len(r.Unheard),
		"conflicts":              len(r.Conflicts),
		"aliases":                len(r.Aliases),
		"unmapped":               r.Unmapped24h,
		"unowned_services":       len(r.UnownedServices),
		"clock_skew":             r.ClockSkew24h,
		"webhook_churn":          len(r.WebhookChurn),
		"webhook_mapping_errors": len(r.WebhookMappingErrors),
	}
}

// SizeBytes returns the database size in bytes (per-dialect query). Shared by
// the doctor report and the wtc_db_size_bytes metric.
func (s *Store) SizeBytes(ctx context.Context) (int64, error) {
	sizeSQL := map[dialect]string{
		dialectSQLite:   `SELECT page_count * page_size FROM pragma_page_count(), pragma_page_size()`,
		dialectPostgres: `SELECT pg_database_size(current_database())`,
		dialectMySQL: `SELECT CAST(coalesce(SUM(data_length + index_length), 0) AS SIGNED)
			FROM information_schema.tables WHERE table_schema = DATABASE()`,
	}[s.dialect]
	var n int64
	if err := s.readDB.QueryRowContext(ctx, sizeSQL).Scan(&n); err != nil {
		return 0, fmt.Errorf("db size: %w", err)
	}
	return n, nil
}

// Backend returns the storage backend name, as in the config — metric
// label and diagnostics only.
func (s *Store) Backend() string { return string(s.dialect) }

// oldestEvent tells how far back the ledger goes, nil when it is empty. What retention
// left of the time before says little about that, unless there is nothing else.
func (s *Store) oldestEvent(ctx context.Context) (*time.Time, error) {
	complete, err := s.CompleteSince(ctx)
	if err != nil {
		return nil, err
	}
	for _, since := range []time.Time{complete, {}} {
		var oldest sql.NullString
		if err := s.readDB.QueryRowContext(ctx, `SELECT MIN(ts) FROM events WHERE ts >= ?`, model.FormatTS(since)).Scan(&oldest); err != nil {
			return nil, err
		}
		if oldest.Valid {
			t, err := model.ParseTS(oldest.String)
			return &t, err
		}
	}
	return nil, nil
}

// Doctor gathers source health from the read pool (poll state from writeDB,
// where that table lives — a single cheap row scan).
func (s *Store) Doctor(ctx context.Context, now time.Time) (*DoctorReport, error) {
	r := &DoctorReport{Sources: []SourceHealth{}} // sources: [] on an empty ledger, never null
	dayAgo := model.FormatTS(now.Add(-24 * time.Hour))

	if err := s.readDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM events`).Scan(&r.TotalEvents); err != nil {
		return nil, fmt.Errorf("doctor: total: %w", err)
	}
	size, err := s.SizeBytes(ctx)
	if err != nil {
		return nil, fmt.Errorf("doctor: %w", err)
	}
	r.DBSizeBytes = size

	if r.OldestEvent, err = s.oldestEvent(ctx); err != nil {
		return nil, fmt.Errorf("doctor: oldest: %w", err)
	}

	rows, err := s.readDB.QueryContext(ctx, `
SELECT source,
       SUM(CASE WHEN ts >= ? THEN 1 ELSE 0 END),
       MAX(ts)
FROM events GROUP BY source ORDER BY source`, dayAgo)
	if err != nil {
		return nil, fmt.Errorf("doctor: sources: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var sh SourceHealth
		var last string
		if err := rows.Scan(&sh.Source, &sh.Count24h, &last); err != nil {
			return nil, fmt.Errorf("doctor: scan source: %w", err)
		}
		if sh.LastTS, err = model.ParseTS(last); err != nil {
			return nil, err
		}
		r.Sources = append(r.Sources, sh)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("doctor: sources: %w", err)
	}

	// Unmapped: env inference failed — surfaced, never guessed.
	noEnv, args := kindPlaceholders(model.NoEnvKinds)
	args = append(args, dayAgo)
	unmapped := `FROM events WHERE env = '' AND kind NOT IN (` + noEnv + `) AND ts >= ?`
	if err := s.readDB.QueryRowContext(ctx,
		`SELECT COUNT(*) `+unmapped, args...,
	).Scan(&r.Unmapped24h); err != nil {
		return nil, fmt.Errorf("doctor: unmapped: %w", err)
	}
	if r.Unmapped24h > 0 {
		samples, err := s.readDB.QueryContext(ctx,
			`SELECT title, source, cluster FROM (
			   SELECT title, source, cluster, ts, id,
			          ROW_NUMBER() OVER (PARTITION BY source, cluster ORDER BY ts DESC, id DESC) AS latest
			   `+unmapped+`
			 ) AS senders WHERE latest = 1 ORDER BY ts DESC, id DESC LIMIT 5`, args...)
		if err != nil {
			return nil, fmt.Errorf("doctor: samples: %w", err)
		}
		defer func() { _ = samples.Close() }()
		for samples.Next() {
			var title, sender, cluster string
			if err := samples.Scan(&title, &sender, &cluster); err != nil {
				return nil, err
			}
			switch source := model.Source(sender); {
			case cluster != "":
				sender += ", cluster " + cluster
			case source == model.SourceFlux || source == model.SourceArgoCD:
				sender += ", no cluster name"
			}
			r.UnmappedSamples = append(r.UnmappedSamples, fmt.Sprintf("%s (%s)", title, sender))
		}
		if err := samples.Err(); err != nil {
			return nil, err
		}
	}

	// Owner gaps: services that appear without an owner while a catalog is
	// clearly in use (some event carries one). Actionable — add them to the
	// catalog. Skipped entirely when no owner is set anywhere (no catalog),
	// so this never fires as noise on installs that don't use ownership.
	var owned int
	if err := s.readDB.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM events WHERE owner != ''`).Scan(&owned); err != nil {
		return nil, fmt.Errorf("doctor: owned count: %w", err)
	}
	if owned > 0 {
		unowned, err := s.readDB.QueryContext(ctx, `
SELECT DISTINCT service FROM events
WHERE service != '' AND owner = '' AND `+isService+`
  AND service NOT IN (SELECT service FROM events WHERE service != '' AND owner != '')
ORDER BY service LIMIT 50`)
		if err != nil {
			return nil, fmt.Errorf("doctor: unowned services: %w", err)
		}
		defer func() { _ = unowned.Close() }()
		for unowned.Next() {
			var svc string
			if err := unowned.Scan(&svc); err != nil {
				return nil, err
			}
			r.UnownedServices = append(r.UnownedServices, svc)
		}
		if err := unowned.Err(); err != nil {
			return nil, err
		}
	}

	// Only a time in the future proves a wrong clock. One in the past can also
	// be a late delivery or a backfill, and ts moves on from ingested_at when a
	// long run finishes.
	if err := s.clockSkew(ctx, r, now); err != nil {
		return nil, err
	}

	poll, err := s.writeDB.QueryContext(ctx,
		`SELECT repo, resource, watermark, updated_at FROM github_poll_state ORDER BY repo, resource`)
	if err != nil {
		return nil, fmt.Errorf("doctor: poll state: %w", err)
	}
	defer func() { _ = poll.Close() }()
	for poll.Next() {
		var ps PollState
		var wm, up string
		if err := poll.Scan(&ps.Repo, &ps.Resource, &wm, &up); err != nil {
			return nil, fmt.Errorf("doctor: scan poll state: %w", err)
		}
		if ps.Watermark, err = model.ParseTS(wm); err != nil {
			return nil, err
		}
		if ps.UpdatedAt, err = model.ParseTS(up); err != nil {
			return nil, err
		}
		// What follows a colon is what the resource was read for, which can change.
		ps.Resource, _, _ = strings.Cut(ps.Resource, ":")
		if last := len(r.Poll) - 1; last >= 0 && r.Poll[last].Repo == ps.Repo && r.Poll[last].Resource == ps.Resource {
			if ps.Watermark.After(r.Poll[last].Watermark) {
				r.Poll[last] = ps
			}
			continue
		}
		r.Poll = append(r.Poll, ps)
	}
	if err := poll.Err(); err != nil {
		return nil, fmt.Errorf("doctor: poll state: %w", err)
	}

	if err := s.webhookChurn(ctx, r, dayAgo); err != nil {
		return nil, err
	}

	return r, nil
}

// clockSkew counts the events dated in the future, per source.
func (s *Store) clockSkew(ctx context.Context, r *DoctorReport, now time.Time) error {
	rows, err := s.readDB.QueryContext(ctx, `
SELECT source, n, title, ts FROM (
  SELECT source, title, ts,
         COUNT(*) OVER (PARTITION BY source) AS n,
         ROW_NUMBER() OVER (PARTITION BY source ORDER BY ts DESC, id DESC) AS latest
  FROM events WHERE ts > ?
) AS ahead
WHERE latest = 1 ORDER BY source`, model.FormatTS(now.Add(maxClockSkew)))
	if err != nil {
		return fmt.Errorf("doctor: clock skew: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var c ClockSkew
		var ts string
		if err := rows.Scan(&c.Source, &c.Count, &c.LatestTitle, &ts); err != nil {
			return fmt.Errorf("doctor: scan clock skew: %w", err)
		}
		if c.LatestTS, err = model.ParseTS(ts); err != nil {
			return err
		}
		r.ClockSkew24h += c.Count
		r.ClockSkewSources = append(r.ClockSkewSources, c)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("doctor: clock skew: %w", err)
	}
	return nil
}

// churn heuristic thresholds: a cluster of >= churnMinRows rows sharing
// (source,title,kind,status) but with distinct dedup_keys, spanning less than
// churnWindow, is flagged as a probable unstable dedup_key.
const (
	churnMinRows = 5
	churnWindow  = 5 * time.Minute

	churnMaxGroups = 10 // to report
)

// webhookChurn detects likely-unstable mapping-webhook dedup keys. It groups
// 24h events by (source,title,kind,status) and flags groups whose distinct
// dedup_keys number >= churnMinRows within a churnWindow span — rows that
// SHOULD have collapsed onto one row but did not. Runs over all sources (the
// signal is meaningful for any parser), but the footgun it targets is the
// operator-authored mapping-webhook dedup_key template.
func (s *Store) webhookChurn(ctx context.Context, r *DoctorReport, dayAgo string) error {
	rows, err := s.readDB.QueryContext(ctx, `
SELECT source, title, COUNT(DISTINCT dedup_key) AS deliveries, MIN(ts), MAX(ts)
FROM events
WHERE ts >= ?
GROUP BY source, title, kind, status
HAVING COUNT(DISTINCT dedup_key) >= ?
ORDER BY deliveries DESC`, dayAgo, churnMinRows)
	if err != nil {
		return fmt.Errorf("doctor: webhook churn: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() && len(r.WebhookChurn) < churnMaxGroups {
		var c WebhookChurn
		var first, last string
		if err := rows.Scan(&c.Source, &c.Title, &c.Rows, &first, &last); err != nil {
			return fmt.Errorf("doctor: scan churn: %w", err)
		}
		from, err := model.ParseTS(first)
		if err != nil {
			return err
		}
		to, err := model.ParseTS(last)
		if err != nil {
			return err
		}
		if span := to.Sub(from); span <= churnWindow {
			c.WindowS = int(span.Seconds())
			r.WebhookChurn = append(r.WebhookChurn, c)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("doctor: webhook churn: %w", err)
	}
	return nil
}

// Clusters returns the names of all clusters with events.
func (s *Store) Clusters(ctx context.Context) ([]string, error) {
	rows, err := s.readDB.QueryContext(ctx, `SELECT DISTINCT cluster FROM events WHERE cluster != ''`)
	if err != nil {
		return nil, fmt.Errorf("clusters: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("clusters: %w", err)
		}
		out = append(out, name)
	}
	return out, rows.Err()
}

// Conflicts finds the services that Flux deploys in several namespaces under one name
// and to one environment, as far as they are still there.
func (s *Store) Conflicts(ctx context.Context, since time.Time) ([]Conflict, error) {
	rows, err := s.readDB.QueryContext(ctx, `
SELECT env, cluster, service FROM events
WHERE source = 'flux' AND `+deploying+` AND env != '' AND service != '' AND ts >= ?
GROUP BY env, cluster, service HAVING COUNT(DISTINCT namespace) > 1
ORDER BY env, cluster, service`, model.FormatTS(since))
	if err != nil {
		return nil, fmt.Errorf("conflicts: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var found []Conflict
	for rows.Next() {
		var c Conflict
		if err := rows.Scan(&c.Env, &c.Cluster, &c.Service); err != nil {
			return nil, fmt.Errorf("conflicts scan: %w", err)
		}
		found = append(found, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("conflicts: %w", err)
	}

	var out []Conflict
	for _, c := range found {
		events, err := s.queryEvents(ctx, `
SELECT `+eventColumns+` FROM events
WHERE source = 'flux' AND (`+deploying+` OR kind = 'removal') AND env = ? AND cluster = ? AND service = ? AND ts >= ?
ORDER BY ts DESC, id DESC`, c.Env, c.Cluster, c.Service, model.FormatTS(since))
		if err != nil {
			return nil, err
		}
		seen := map[string]bool{}
		byKind := map[string][]string{}
		for _, e := range events {
			object, _, _ := strings.Cut(e.Title, ": ") // HelmRelease shop/web: UpgradeSucceeded
			kind, _, ok := strings.Cut(object, " ")
			if !ok || seen[object] {
				continue
			}
			seen[object] = true
			if e.Kind != model.KindRemoval {
				byKind[kind] = append(byKind[kind], object)
			}
		}
		// A Kustomization and the HelmRelease that it applies can share the name.
		for _, kind := range slices.Sorted(maps.Keys(byKind)) {
			namespaces := map[string]bool{}
			for _, o := range byKind[kind] {
				ns, _, _ := strings.Cut(strings.TrimPrefix(o, kind+" "), "/")
				namespaces[ns] = true
			}
			if len(namespaces) > 1 {
				slices.Sort(byKind[kind])
				c.Objects = byKind[kind]
				out = append(out, c)
			}
		}
	}
	return out, nil
}
