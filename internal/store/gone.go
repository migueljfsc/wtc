package store

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
)

// placedRemovals are the removals that name several places, as of a moment if that is set.
func (s *Store) placedRemovals(ctx context.Context, asOf time.Time) ([]model.Event, error) {
	until, args := untilSQL(asOf)
	return s.queryEvents(ctx, `SELECT `+eventColumns+` FROM `+s.dialect.placedEvents()+`
		WHERE `+s.dialect.hasPlaces()+` AND kind = 'removal' AND status = 'succeeded'`+until, args...)
}

// untilSQL is the condition that leaves out what happened after a moment, unless that is zero.
func untilSQL(asOf time.Time) (string, []any) {
	if asOf.IsZero() {
		return "", nil
	}
	return ` AND ts <= ?`, []any{model.FormatTS(asOf)}
}

// Emptied tells from which envs or clusters, as column says, everything was removed, and
// when. A deploy or reconcile since then proves that one is in use again. A merge doesn't:
// the manifests of an environment often go after the environment.
func (s *Store) Emptied(ctx context.Context, column string, asOf time.Time) (map[string]time.Time, error) {
	name := func(p model.Place) string {
		if column == "cluster" {
			return p.Cluster
		}
		return p.Env
	}
	gone, err := s.latestBy(ctx, column, `kind = 'removal' AND status = 'succeeded'`, nil, asOf)
	if err != nil {
		return nil, err
	}
	placed, err := s.placedRemovals(ctx, asOf)
	if err != nil {
		return nil, err
	}
	for _, r := range placed {
		for _, p := range r.Places {
			if n := name(p); n != "" && r.TS.After(gone[n]) {
				gone[n] = r.TS
			}
		}
	}
	if len(gone) == 0 {
		return gone, nil
	}

	names := []any{}
	for n := range gone {
		names = append(names, n)
	}
	used, err := s.latestBy(ctx, column, `kind IN ('deploy', 'rollback', 'reconcile') AND `+
		column+` IN (?`+strings.Repeat(",?", len(names)-1)+`)`, names, asOf)
	if err != nil {
		return nil, err
	}
	maps.DeleteFunc(gone, func(n string, at time.Time) bool { return used[n].After(at) })
	if len(gone) == 0 {
		return gone, nil
	}

	// Something else can still run there.
	envs := slices.Collect(maps.Keys(gone))
	if column != "env" {
		if envs, err = s.envs(ctx, asOf); err != nil {
			return nil, err
		}
	}
	running, err := s.LatestSucceededPerCluster(ctx, envs, asOf, AggScope{})
	for _, d := range running {
		delete(gone, name(d.Place()))
	}
	return gone, err
}

// latestBy returns when the last matching event of each value of a column happened.
func (s *Store) latestBy(ctx context.Context, column, where string, args []any, asOf time.Time) (map[string]time.Time, error) {
	until, more := untilSQL(asOf)
	rows, err := s.readDB.QueryContext(ctx,
		`SELECT `+column+`, MAX(ts) FROM events WHERE `+column+` != '' AND `+where+until+` GROUP BY `+column, append(args, more...)...)
	if err != nil {
		return nil, fmt.Errorf("latest by %s: %w", column, err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]time.Time{}
	for rows.Next() {
		var name, ts string
		if err := rows.Scan(&name, &ts); err != nil {
			return nil, fmt.Errorf("latest by %s: %w", column, err)
		}
		if out[name], err = model.ParseTS(ts); err != nil {
			return nil, err
		}
	}
	return out, rows.Err()
}
