package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
)

// Targeted read queries backing wtc where / diff / handoff (internal/query).

func kindPlaceholders(kinds []model.Kind) (string, []any) {
	ph := make([]string, len(kinds))
	args := make([]any, len(kinds))
	for i, k := range kinds {
		ph[i] = "?"
		args[i] = string(k)
	}
	return strings.Join(ph, ","), args
}

func (s *Store) queryEvents(ctx context.Context, q string, args ...any) ([]model.Event, error) {
	rows, err := s.readDB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("query events: %w", err)
	}
	defer func() { _ = rows.Close() }()
	// Non-nil so callers that marshal these lists emit [] — the openapi
	// contract types them as required arrays, and clients index them.
	events := []model.Event{}
	for rows.Next() {
		ev, err := scanEvent(rows)
		if err != nil {
			return nil, err
		}
		events = append(events, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("query events: %w", err)
	}
	return events, nil
}

// EventsByRefPrefix returns events of the given kinds whose ref starts with
// prefix (a full or short git sha), oldest first. A stored ref can be the shorter one, too.
func (s *Store) EventsByRefPrefix(ctx context.Context, prefix string, kinds []model.Kind) ([]model.Event, error) {
	ph, args := kindPlaceholders(kinds)
	args = append(args, escapeLike(prefix)+"%", ShortRefLen, prefix)
	return s.queryEvents(ctx,
		`SELECT `+eventColumns+` FROM events
		 WHERE kind IN (`+ph+`) AND (ref LIKE ? ESCAPE '\' OR length(ref) >= ? AND substr(?, 1, length(ref)) = ref)
		 ORDER BY ts ASC`, args...)
}

// ShortRefLen is how much of a ref EventsByShortRefs compares: a short git sha.
const ShortRefLen = 7

// shortRefBatch keeps the number of refs in one statement well under what the
// databases accept.
const shortRefBatch = 500

// EventsByShortRefs returns events of the given kinds whose ref starts with one of the
// short shas, oldest first.
func (s *Store) EventsByShortRefs(ctx context.Context, short []string, kinds []model.Kind) ([]model.Event, error) {
	out := []model.Event{}
	for batch := range slices.Chunk(short, shortRefBatch) {
		ph, args := kindPlaceholders(kinds)
		var conds []string
		for _, ref := range batch {
			// A range can use the index in every database. No hex digit comes after an f,
			// however the database sorts.
			conds = append(conds, "ref >= ? AND ref < ?")
			args = append(args, ref, ref+"g")
		}
		events, err := s.queryEvents(ctx,
			`SELECT `+eventColumns+` FROM `+s.dialect.byRef("events")+` WHERE (`+strings.Join(conds, " OR ")+`) AND kind IN (`+ph+`)`,
			append(args[len(kinds):], args[:len(kinds)]...)...)
		if err != nil {
			return nil, err
		}
		out = append(out, events...)
	}
	slices.SortFunc(out, func(a, b model.Event) int { return cmp.Or(a.TS.Compare(b.TS), cmp.Compare(a.ID, b.ID)) })
	return out, nil
}

// FilesRead reports whether the files that a commit changed were read, and with them the
// image tags that it set. A webhook doesn't tell those.
func (s *Store) FilesRead(ctx context.Context, commit string) (bool, error) {
	var n int
	err := s.readDB.QueryRowContext(ctx,
		`SELECT count(*) FROM `+s.dialect.byRef("events")+` WHERE ref >= ? AND ref < ? AND (payload LIKE '%"image_bumps"%' OR facts LIKE '%"files_read":true%')`,
		commit, commit+"g").Scan(&n)
	if err != nil {
		return false, fmt.Errorf("files of %s: %w", commit, err)
	}
	return n > 0, nil
}

// EventsPayloadContaining returns events of the given kinds whose payload
// contains needle (cheap pre-filter; callers verify precisely), oldest first.
func (s *Store) EventsPayloadContaining(ctx context.Context, needle string, kinds []model.Kind) ([]model.Event, error) {
	ph, args := kindPlaceholders(kinds)
	args = append(args, "%"+escapeLike(needle)+"%")
	return s.queryEvents(ctx,
		`SELECT `+eventColumns+` FROM events
		 WHERE kind IN (`+ph+`) AND payload LIKE ? ESCAPE '\'
		 ORDER BY ts ASC`, args...)
}

// EventsArtifactContaining is EventsPayloadContaining over the artifact column and, for what
// was done with Helm or kubectl, the list of images.
func (s *Store) EventsArtifactContaining(ctx context.Context, needle string, kinds []model.Kind) ([]model.Event, error) {
	ph, args := kindPlaceholders(kinds)
	args = append(args, "%"+escapeLike(needle)+"%", "%"+escapeLike(needle)+"%")
	return s.queryEvents(ctx,
		`SELECT `+eventColumns+` FROM events
		 WHERE kind IN (`+ph+`) AND (artifact LIKE ? ESCAPE '\' OR source IN ('helm', 'kubectl') AND payload LIKE ? ESCAPE '\')
		 ORDER BY ts ASC`, args...)
}

// FluxChanges returns the events since a moment in which Flux says that it changed
// other Flux objects, oldest first.
func (s *Store) FluxChanges(ctx context.Context, since time.Time) ([]model.Event, error) {
	return s.queryEvents(ctx, `
SELECT `+eventColumns+` FROM events
WHERE source = ? AND ts >= ? AND payload LIKE '%"changes":[%'
  AND (payload LIKE '%"HelmRelease/%' OR payload LIKE '%"Kustomization/%')
ORDER BY ts, id`, string(model.SourceFlux), model.FormatTS(since))
}

// FluxFailures returns the failures between two moments that were no deploys, but for those of
// Kustomizations, newest first.
func (s *Store) FluxFailures(ctx context.Context, since, until time.Time) ([]model.Event, error) {
	return s.queryEvents(ctx, `
SELECT `+eventColumns+` FROM events
WHERE source = ? AND kind = ? AND status = ? AND ts >= ? AND ts <= ? AND dedup_key NOT LIKE '%:Kustomization/%'
ORDER BY ts DESC, id DESC`, string(model.SourceFlux), string(model.KindReconcile), string(model.StatusFailed), model.FormatTS(since), model.FormatTS(until))
}

// FailedKustomizations returns the failures of a cluster's Kustomizations between two moments,
// newest first.
func (s *Store) FailedKustomizations(ctx context.Context, cluster string, since, until time.Time) ([]model.Event, error) {
	return s.queryEvents(ctx, `
SELECT `+eventColumns+` FROM events
WHERE source = ? AND cluster = ? AND status = ? AND ts >= ? AND ts <= ? AND dedup_key LIKE '%:Kustomization/%'
ORDER BY ts DESC, id DESC`, string(model.SourceFlux), cluster, string(model.StatusFailed), model.FormatTS(since), model.FormatTS(until))
}

// FluxDeletions returns the events since a moment in which Flux says that it deleted
// something.
func (s *Store) FluxDeletions(ctx context.Context, since time.Time) ([]model.Event, error) {
	return s.queryEvents(ctx, `
SELECT `+eventColumns+` FROM events
WHERE source = ? AND ts >= ? AND payload LIKE '% deleted%'`, string(model.SourceFlux), model.FormatTS(since))
}

// deploying is the condition for model.DeployKinds.
const deploying = `kind IN ('deploy', 'rollback')`

// RetriedSince returns the deploys, rollbacks and migrations that failed before a moment and were
// tried again after it, newest first.
func (s *Store) RetriedSince(ctx context.Context, since time.Time) ([]model.Event, error) {
	found, err := s.queryEvents(ctx, `
SELECT `+eventColumns+` FROM events
WHERE (`+deploying+` OR kind = ?) AND ts < ? AND status = ? AND payload LIKE '%"last_attempt":"%'
ORDER BY ts DESC, id DESC`, string(model.KindSchemaChange), model.FormatTS(since), string(model.StatusFailed))
	return slices.DeleteFunc(found, func(e model.Event) bool { return e.Attempts().Last.Before(since) }), err
}

// LatestByKey returns the latest event up to a moment whose dedup key begins with
// prefix, nil when there is none.
func (s *Store) LatestByKey(ctx context.Context, prefix string, until time.Time) (*model.Event, error) {
	return first(s.RecentByKey(ctx, prefix, until, 1))
}

// RecentByKey is LatestByKey for more than one, newest first.
func (s *Store) RecentByKey(ctx context.Context, prefix string, until time.Time, limit int) ([]model.Event, error) {
	return s.byKey(ctx, prefix, `ts <= ? ORDER BY ts DESC, id DESC`, until, limit)
}

// LatestDeployByKey is LatestByKey for deploys that worked. A Kustomization can have many entries
// since that say that nothing changed.
func (s *Store) LatestDeployByKey(ctx context.Context, prefix string, until time.Time) (*model.Event, error) {
	return first(s.byKey(ctx, prefix, deploying+` AND status = 'succeeded' AND ts <= ? ORDER BY ts DESC, id DESC`, until, 1))
}

// FirstByKey returns the first event since a moment whose dedup key begins with
// prefix, nil when there is none.
func (s *Store) FirstByKey(ctx context.Context, prefix string, since time.Time) (*model.Event, error) {
	return first(s.byKey(ctx, prefix, `ts >= ? ORDER BY ts, id`, since, 1))
}

func first(found []model.Event, err error) (*model.Event, error) {
	if err != nil || len(found) == 0 {
		return nil, err
	}
	return &found[0], nil
}

func (s *Store) byKey(ctx context.Context, prefix, when string, at time.Time, limit int) ([]model.Event, error) {
	collate := ""
	if s.dialect == dialectPostgres {
		collate = ` COLLATE "C"` // byte order; the database's own may skip punctuation
	}
	last := len(prefix) - 1
	return s.queryEvents(ctx, `
SELECT `+eventColumns+` FROM events
WHERE dedup_key`+collate+` >= ? AND dedup_key`+collate+` < ? AND `+when+` LIMIT ?`,
		prefix, prefix[:last]+string(prefix[last]+1), model.FormatTS(at), limit)
}

// ImageBumps returns the merges and pushes that set image tags, oldest first. A
// push by Flux image automation is one even when its message names no tag. A
// non-zero since leaves out earlier ones, and until later ones.
func (s *Store) ImageBumps(ctx context.Context, since, until time.Time) ([]model.Event, error) {
	ph, args := kindPlaceholders([]model.Kind{model.KindMerge, model.KindPush})
	cond := ""
	if !since.IsZero() {
		cond = ` AND ts >= ?`
		args = append(args, model.FormatTS(since))
	}
	if !until.IsZero() {
		cond += ` AND ts <= ?`
		args = append(args, model.FormatTS(until))
	}
	return s.queryEvents(ctx,
		`SELECT `+aggColumns+` FROM events
		 WHERE kind IN (`+ph+`)`+cond+` AND status <> 'failed'
		   AND (source = 'flux' OR payload LIKE '%"image_bumps"%')
		 ORDER BY ts ASC, id ASC`, args...)
}

// Deployed returns those of the names that a service was ever deployed under.
func (s *Store) Deployed(ctx context.Context, names []string) ([]string, error) {
	var out []string
	for batch := range slices.Chunk(names, shortRefBatch) {
		args := make([]any, len(batch))
		for i, name := range batch {
			args[i] = name
		}
		rows, err := s.readDB.QueryContext(ctx,
			`SELECT DISTINCT service FROM events WHERE service IN (`+placeholders(len(batch))+`) AND `+deploying, args...)
		if err != nil {
			return nil, fmt.Errorf("services by name: %w", err)
		}
		found, err := scanNames(rows)
		if err != nil {
			return nil, fmt.Errorf("services by name: %w", err)
		}
		out = append(out, found...)
	}
	return out, nil
}

// LatestSucceededDeploys returns, for each (env, service) pair in envs, the
// most recent successful deploy or rollback of something that wasn't removed since. Those
// without a service are skipped — diff is per-service by definition. A non-zero
// asOf bounds the search to what happened at or before that instant, reconstructing
// the state that was running then; the zero value means "now" (no upper bound).
func (s *Store) LatestSucceededDeploys(ctx context.Context, envs []string, asOf time.Time, scope AggScope) ([]model.Event, error) {
	return s.latestSucceeded(ctx, false, envs, asOf, scope)
}

// LatestSucceededPerCluster is LatestSucceededDeploys for each cluster of an env.
func (s *Store) LatestSucceededPerCluster(ctx context.Context, envs []string, asOf time.Time, scope AggScope) ([]model.Event, error) {
	return s.latestSucceeded(ctx, true, envs, asOf, scope)
}

func (s *Store) latestSucceeded(ctx context.Context, perCluster bool, envs []string, asOf time.Time, scope AggScope) ([]model.Event, error) {
	// No envs => no query: `env IN ()` is a syntax error on postgres (and sqlite).
	// This happens legitimately for a point-in-time `at` before any env existed.
	if len(envs) == 0 {
		return []model.Event{}, nil
	}
	ph := make([]string, len(envs))
	args := make([]any, len(envs))
	for i, e := range envs {
		ph[i] = "?"
		args[i] = e
	}
	where := `status = 'succeeded'
		   AND env IN (` + strings.Join(ph, ",") + `) AND service != ''`
	if !asOf.IsZero() {
		where += ` AND ts <= ?`
		args = append(args, model.FormatTS(asOf))
	}
	// scope narrows by service/owner (env is the caller's column axis above).
	if own, _, cargs := scope.conds(s.dialect); own != "" {
		where += ` AND ` + own
		args = append(args, cargs...)
	}
	const deploys = deploying + ` AND `
	per := "env, service"
	if perCluster {
		per += ", cluster"
	}
	latest, err := s.latestPer(ctx, per, deploys+where, args)
	if err != nil {
		return nil, err
	}
	removals, err := s.latestPer(ctx, s.perObject(), `kind = 'removal' AND `+where, args)
	if err != nil {
		return nil, err
	}
	placed, err := s.placedRemovals(ctx, asOf)
	if err != nil {
		return nil, err
	}
	removals = append(removals, placed...)

	// A service can consist of several objects, so where one was removed, the latest
	// deploy of every other one counts.
	some := map[string]bool{}
	in := ""
	for _, r := range removals {
		for _, p := range r.Everywhere() {
			if p.Service != "" && !some[p.Service] && slices.Contains(envs, p.Env) {
				some[p.Service] = true
				in += ",?"
				args = append(args, p.Service)
			}
		}
	}
	if len(some) == 0 {
		return latest, nil
	}
	objects, err := s.latestPer(ctx, s.perObject(), deploys+where+` AND service IN (`+in[1:]+`)`, args)
	if err != nil {
		return nil, err
	}
	out := slices.DeleteFunc(latest, func(d model.Event) bool { return some[d.Service] })
	seen := map[[3]string]bool{}
	for _, d := range objects {
		at := [3]string{d.Env, d.Service}
		if perCluster {
			at[2] = d.Cluster
		}
		if !seen[at] && !slices.ContainsFunc(removals, func(r model.Event) bool { return Removed(r, d) }) {
			seen[at] = true
			out = append(out, d)
		}
	}
	slices.SortFunc(out, func(a, b model.Event) int {
		return cmp.Or(b.TS.Compare(a.TS), cmp.Compare(b.ID, a.ID))
	})
	return out, nil
}

// LatestOutcomes returns the last thing that came to an end about each service, per
// environment and cluster: a deploy, a rollback or a removal.
func (s *Store) LatestOutcomes(ctx context.Context) ([]model.Event, error) {
	out, err := s.latestPer(ctx, "env, service, cluster",
		`kind IN ('deploy', 'rollback', 'removal') AND status IN ('succeeded', 'failed', 'degraded') AND env != '' AND service != ''`, nil)
	if err != nil {
		return nil, err
	}
	placed, err := s.placedRemovals(ctx, time.Time{})
	return withoutRemoved(out, placed), err
}

// withoutRemoved leaves out what is gone since one of the removals.
func withoutRemoved(events, removals []model.Event) []model.Event {
	return slices.DeleteFunc(events, func(d model.Event) bool {
		return slices.ContainsFunc(removals, func(r model.Event) bool { return Removed(r, d) })
	})
}

// Standing returns what is still the case, however long ago it happened: the latest
// deploy that worked of everything that wasn't removed since, and the deploys and database
// migrations that failed without another one since. A non-zero asOf asks for what was the
// case then.
func (s *Store) Standing(ctx context.Context, asOf time.Time) ([]model.Event, error) {
	until, args := untilSQL(asOf)
	latest := func(group, what string) ([]model.Event, error) {
		return s.latestPer(ctx, group, what+` AND env != '' AND service != ''`+until, args)
	}
	out, err := latest(s.perObject(), deploying+` AND status = 'succeeded'`)
	if err != nil {
		return nil, err
	}
	deploys, err := latest(s.perObject(), deploying+` AND status IN ('succeeded', 'failed', 'degraded')`)
	if err != nil {
		return nil, err
	}
	migrations, err := latest(`env, service, cluster, namespace`, `kind = 'schema_change' AND status IN ('succeeded', 'failed')`)
	if err != nil {
		return nil, err
	}
	for _, e := range slices.Concat(deploys, migrations) {
		if e.Status.Broken() {
			out = append(out, e)
		}
	}

	return s.withoutGone(ctx, out, asOf)
}

// Firing returns the alerts that nobody reported the end of, newest first. What was
// removed since doesn't fire any more, and neither does anything in an env that is gone.
func (s *Store) Firing(ctx context.Context) ([]model.Event, error) {
	alerts, err := s.queryEvents(ctx, `SELECT `+eventColumns+` FROM events
		WHERE kind = 'alert' AND status = 'started' ORDER BY ts DESC, id DESC`)
	if err != nil || len(alerts) == 0 {
		return nil, err
	}
	gone, err := s.Emptied(ctx, "env", time.Time{})
	if err != nil {
		return nil, err
	}
	alerts = slices.DeleteFunc(alerts, func(a model.Event) bool { return gone[a.Env].After(a.TS) })
	return s.withoutGone(ctx, alerts, time.Time{})
}

// withoutGone leaves out what was removed since, up to a moment if that is set.
func (s *Store) withoutGone(ctx context.Context, events []model.Event, asOf time.Time) ([]model.Event, error) {
	until, args := untilSQL(asOf)
	removals, err := s.latestPer(ctx, s.perObject(), `kind = 'removal' AND status = 'succeeded' AND env != '' AND service != ''`+until, args)
	if err != nil {
		return nil, err
	}
	placed, err := s.placedRemovals(ctx, asOf)
	if err != nil {
		return nil, err
	}
	gone := map[[2]string][]model.Event{}
	for _, r := range append(removals, placed...) {
		for _, p := range r.Everywhere() {
			at := [2]string{p.Env, p.Service}
			gone[at] = append(gone[at], r)
		}
	}
	return slices.DeleteFunc(events, func(d model.Event) bool {
		return slices.ContainsFunc(gone[[2]string{d.Env, d.Service}], func(r model.Event) bool { return Removed(r, d) })
	}), nil
}

// latestPer returns the newest matching event of each group, newest first.
func (s *Store) latestPer(ctx context.Context, group, where string, args []any) ([]model.Event, error) {
	return s.queryEvents(ctx,
		`SELECT `+eventColumns+` FROM events WHERE id IN (
			SELECT id FROM (
				SELECT id, ROW_NUMBER() OVER (PARTITION BY `+group+` ORDER BY ts DESC, id DESC) AS n
				FROM events WHERE `+where+`
			) AS ranked WHERE n = 1
		 ) ORDER BY ts DESC, id DESC`, args...)
}

// object is what a GitOps engine deployed, such as a HelmRelease. Other sources
// report none.
type object struct {
	Kind string `json:"object_kind"`
	Name string `json:"object_name"`
}

func objectOf(e model.Event) object {
	var record struct {
		Facts object `json:"facts"`
	}
	_ = json.Unmarshal([]byte(e.Facts), &record) // "" for old rows
	return record.Facts
}

// perObject groups events by place and object. Facts that aren't valid JSON must not
// fail the query.
func (s *Store) perObject() string {
	fact := func(name string) string {
		if s.dialect == dialectPostgres {
			return `substring(facts from '"` + name + `":"([^"]*)"')`
		}
		return `CASE WHEN json_valid(facts) THEN json_extract(facts, '$.facts.` + name + `') END`
	}
	return `env, service, cluster, namespace, ` + fact("object_kind") + `, ` + fact("object_name")
}

// Removed reports whether what a deploy brought to its environment is gone since r.
func Removed(r, d model.Event) bool { return Follows(r, d) }

// Follows reports whether r happened after d, and to the same thing: the same service or
// object in the same place. A cluster, namespace or object that one of them doesn't name
// can't tell them apart, and neither can the namespaces of a GitOps engine's object and of
// what it deploys. Without a service, only the object tells that it is the same.
func Follows(r, d model.Event) bool {
	if cmp.Or(d.TS.Compare(r.TS), cmp.Compare(d.ID, r.ID)) > 0 || !slices.ContainsFunc(r.Everywhere(), func(p model.Place) bool {
		return p.Env == d.Env && p.Service == d.Service && (p.Cluster == "" || d.Cluster == "" || p.Cluster == d.Cluster)
	}) {
		return false
	}
	of, by := objectOf(r), objectOf(d)
	switch {
	case d.Service == "" && by == object{}:
		return false
	case of != by:
		return d.Service != "" && (of == object{} || by == object{})
	}
	return r.Namespace == "" || d.Namespace == "" || r.Namespace == d.Namespace
}

// EventsInWindow returns every event in [since, until], oldest-first and
// uncapped — for aggregations that must see all rows, not a page. No kinds means
// all but reconciles, which change nothing, and what is toldTwice; a zero until means no
// end. Events come without facts, and few but merges and pushes carry their payload.
func (s *Store) EventsInWindow(ctx context.Context, since, until time.Time, kinds []model.Kind) ([]model.Event, error) {
	return s.eventsInWindow(ctx, aggColumns, `ts >= ?`, []any{model.FormatTS(since)}, until, kinds)
}

// HistoryInWindow is EventsInWindow with the facts of merges and pushes.
func (s *Store) HistoryInWindow(ctx context.Context, since, until time.Time, kinds []model.Kind) ([]model.Event, error) {
	return s.eventsInWindow(ctx, commitColumns, `ts >= ?`, []any{model.FormatTS(since)}, until, kinds)
}

// HistoryOf is HistoryInWindow for what is about one of the services or comes from one of the
// repos.
func (s *Store) HistoryOf(ctx context.Context, services, repos []string, since, until time.Time, kinds []model.Kind) ([]model.Event, error) {
	var about []string
	args := []any{model.FormatTS(since)}
	in := func(column string, values []string) {
		if len(values) == 0 {
			return
		}
		about = append(about, column+` IN (`+placeholders(len(values))+`)`)
		for _, v := range values {
			args = append(args, v)
		}
	}
	in("service", services)
	in("repo", repos)
	if len(about) == 0 {
		return nil, nil
	}
	return s.eventsInWindow(ctx, commitColumns, `ts >= ? AND (`+strings.Join(about, " OR ")+`)`, args, until, kinds)
}

// WholeEventsInWindow is EventsInWindow with everything that is known of the events.
func (s *Store) WholeEventsInWindow(ctx context.Context, since, until time.Time, kinds []model.Kind) ([]model.Event, error) {
	return s.eventsInWindow(ctx, eventColumns, `ts >= ?`, []any{model.FormatTS(since)}, until, kinds)
}

// RepoEventsInWindow is EventsInWindow for the events of one repo, with the facts of
// its commits.
func (s *Store) RepoEventsInWindow(ctx context.Context, repo string, since, until time.Time, kinds []model.Kind) ([]model.Event, error) {
	return s.eventsInWindow(ctx, commitColumns, `repo = ? AND ts >= ?`, []any{repo, model.FormatTS(since)}, until, kinds)
}

func (s *Store) eventsInWindow(ctx context.Context, columns, where string, args []any, until time.Time, kinds []model.Kind) ([]model.Event, error) {
	if !until.IsZero() {
		where += ` AND ts <= ?`
		args = append(args, model.FormatTS(until))
	}
	if len(kinds) > 0 {
		ph, kargs := kindPlaceholders(kinds)
		where += ` AND kind IN (` + ph + `)`
		args = append(args, kargs...)
	} else {
		where += ` AND ` + s.dialect.listed()
	}
	return s.queryEvents(ctx, `SELECT `+columns+` FROM events WHERE `+where+` ORDER BY ts ASC, id ASC`, args...)
}

func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

// EventByID fetches one event; sql.ErrNoRows when absent.
func (s *Store) EventByID(ctx context.Context, id string) (*model.Event, error) {
	events, err := s.queryEvents(ctx,
		`SELECT `+eventColumns+` FROM events WHERE id = ?`, id)
	if err != nil {
		return nil, err
	}
	if len(events) == 0 {
		return nil, sql.ErrNoRows
	}
	return &events[0], nil
}

// DeploysBefore finds what worked in the same place before each of the deploys, by the id
// of the later one. Those that were the first there are left out.
func (s *Store) DeploysBefore(ctx context.Context, deploys []model.Event) (map[string]model.Event, error) {
	out := make(map[string]model.Event, len(deploys))
	for batch := range slices.Chunk(deploys, shortRefBatch) {
		ids := make([]any, len(batch))
		for i, d := range batch {
			ids[i] = d.ID
		}
		before, err := s.idsBefore(ctx, ids)
		if err != nil {
			return nil, fmt.Errorf("earlier deploys: %w", err)
		}
		if len(before) == 0 {
			continue
		}
		earlier := make([]any, 0, len(before))
		for _, id := range before {
			earlier = append(earlier, id)
		}
		found, err := s.queryEvents(ctx, `SELECT `+eventColumns+` FROM events WHERE id IN (`+placeholders(len(earlier))+`)`, earlier...)
		if err != nil {
			return nil, err
		}
		byID := make(map[string]model.Event, len(found))
		for _, e := range found {
			byID[e.ID] = e
		}
		for id, of := range before {
			if e, ok := byID[of]; ok {
				out[id] = e
			}
		}
	}
	return out, nil
}

func (s *Store) idsBefore(ctx context.Context, ids []any) (map[string]string, error) {
	rows, err := s.readDB.QueryContext(ctx, `
SELECT d.id, (
	SELECT e.id FROM events AS e
	WHERE e.service = d.service AND e.env = d.env AND e.ts <= d.ts AND (e.ts < d.ts OR e.id < d.id)
	  AND e.`+deploying+` AND e.status = 'succeeded' AND (d.cluster = '' OR e.cluster IN ('', d.cluster))
	ORDER BY e.ts DESC, e.id DESC LIMIT 1)
FROM events AS d WHERE d.env <> '' AND d.service <> '' AND d.id IN (`+placeholders(len(ids))+`)`, ids...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	before := map[string]string{}
	for rows.Next() {
		var id string
		var of sql.NullString
		if err := rows.Scan(&id, &of); err != nil {
			return nil, err
		}
		if of.Valid {
			before[id] = of.String
		}
	}
	return before, rows.Err()
}

func placeholders(n int) string { return strings.TrimSuffix(strings.Repeat("?,", n), ",") }

// Span is a while in the life of a service in one environment.
type Span struct {
	Env, Service string
	From, To     time.Time
}

// spanBatch keeps the conditions of one query few enough for every database.
const spanBatch = 100

// DeploysIn finds the deploys and rollbacks in all the spans, whatever came of them,
// oldest first. The spans can overlap.
func (s *Store) DeploysIn(ctx context.Context, spans []Span) ([]model.Event, error) {
	var out []model.Event
	for batch := range slices.Chunk(spans, spanBatch) {
		var where []string
		var args []any
		for _, p := range batch {
			where = append(where, `(service = ? AND env = ? AND ts >= ? AND ts <= ?)`)
			args = append(args, p.Service, p.Env, model.FormatTS(p.From), model.FormatTS(p.To))
		}
		found, err := s.queryEvents(ctx, `SELECT `+eventColumns+` FROM events WHERE `+deploying+` AND (`+strings.Join(where, " OR ")+`)`, args...)
		if err != nil {
			return nil, fmt.Errorf("deploys of merges: %w", err)
		}
		out = append(out, found...)
	}
	slices.SortFunc(out, func(a, b model.Event) int { return cmp.Or(a.TS.Compare(b.TS), cmp.Compare(a.ID, b.ID)) })
	return slices.CompactFunc(out, func(a, b model.Event) bool { return a.ID == b.ID }), nil
}

// NextSuccess returns the first deploy or rollback after e that worked in the same
// place: its env, service and, if it has one, cluster. It returns nil when none has.
func (s *Store) NextSuccess(ctx context.Context, e model.Event) (*model.Event, error) {
	where, args := deploying+` AND status = 'succeeded' AND env = ? AND service = ? AND ts > ?`,
		[]any{e.Env, e.Service, model.FormatTS(e.TS)}
	if e.Cluster != "" {
		where += ` AND cluster IN (?, '')` // some don't name theirs
		args = append(args, e.Cluster)
	}
	events, err := s.queryEvents(ctx, `SELECT `+eventColumns+` FROM events WHERE `+where+` ORDER BY ts, id LIMIT 1`, args...)
	if err != nil || len(events) == 0 {
		return nil, err
	}
	return &events[0], nil
}

// AnyBefore reports whether the ledger has anything from before a moment.
func (s *Store) AnyBefore(ctx context.Context, t time.Time) (bool, error) {
	var found bool
	err := s.readDB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM events WHERE ts < ?)`, model.FormatTS(t)).Scan(&found)
	if err != nil {
		return false, fmt.Errorf("how old the ledger is: %w", err)
	}
	return found, nil
}

// ServicesFirstSeenSince lists services whose earliest event ever falls
// inside the window — genuinely new services, not just recently active ones.
func (s *Store) ServicesFirstSeenSince(ctx context.Context, since time.Time) ([]string, error) {
	rows, err := s.readDB.QueryContext(ctx, `
SELECT service FROM events
WHERE service != '' AND `+isService+`
GROUP BY service
HAVING MIN(ts) >= ?
ORDER BY service`, model.FormatTS(since))
	if err != nil {
		return nil, fmt.Errorf("first-seen services: %w", err)
	}
	return scanNames(rows)
}

// scanNames reads and closes rows of one column.
func scanNames(rows *sql.Rows) ([]string, error) {
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out = append(out, name)
	}
	return out, rows.Err()
}
