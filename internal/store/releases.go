package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/migueljfsc/wtc/internal/model"
)

// What is known of Flux HelmReleases. Reads go to the write connection, because the
// next event of a release builds on what the last one left.

const releaseColumns = `cluster, namespace, name, kustomization, applied, value_ref, applied_at,
	prior_ref, prior_at, waiting, chart, last_ref, running_ref, early_id, early_at, early_failed`

// Release returns what is known of a HelmRelease, which can be nothing but its name.
func (s *Store) Release(ctx context.Context, cluster, namespace, name string) (model.Release, error) {
	found, err := s.releases(ctx, `cluster = ? AND namespace = ? AND name = ?`, cluster, namespace, name)
	if err != nil || len(found) == 0 {
		return model.Release{Cluster: cluster, Namespace: namespace, Name: name}, err
	}
	return found[0], nil
}

// ReleasesOf returns the HelmReleases that a Kustomization applies.
func (s *Store) ReleasesOf(ctx context.Context, cluster, kustomization string) ([]model.Release, error) {
	return s.releases(ctx, `cluster = ? AND kustomization = ?`, cluster, kustomization)
}

func (s *Store) releases(ctx context.Context, cond string, args ...any) ([]model.Release, error) {
	rows, err := s.writeDB.QueryContext(ctx,
		`SELECT `+releaseColumns+` FROM flux_releases WHERE `+cond+` ORDER BY namespace, name`, args...)
	if err != nil {
		return nil, fmt.Errorf("read releases: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []model.Release
	for rows.Next() {
		var (
			r                           model.Release
			appliedAt, priorAt, earlyAt string
			earlyFailed                 int
		)
		if err := rows.Scan(&r.Cluster, &r.Namespace, &r.Name, &r.Kustomization, &r.Applied, &r.Values, &appliedAt,
			&r.Prior, &priorAt, &r.Waiting, &r.Chart, &r.Last, &r.Running, &r.Early, &earlyAt, &earlyFailed); err != nil {
			return nil, fmt.Errorf("scan release: %w", err)
		}
		if r.AppliedAt, err = model.ParseTS(appliedAt); err != nil {
			return nil, err
		}
		if r.PriorAt, err = model.ParseTS(priorAt); err != nil {
			return nil, err
		}
		if r.EarlyAt, err = model.ParseTS(earlyAt); err != nil {
			return nil, err
		}
		r.EarlyFailed = earlyFailed != 0
		out = append(out, r)
	}
	return out, rows.Err()
}

// SaveRelease stores what is known of a HelmRelease.
func (s *Store) SaveRelease(ctx context.Context, r model.Release) error {
	earlyFailed := 0
	if r.EarlyFailed {
		earlyFailed = 1
	}
	_, err := s.writeDB.ExecContext(ctx, `
INSERT INTO flux_releases (`+releaseColumns+`)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`+s.dialect.orUpdate("cluster, namespace, name", "", replace(
		"kustomization", "applied", "value_ref", "applied_at", "prior_ref", "prior_at", "waiting", "chart",
		"last_ref", "running_ref", "early_id", "early_at", "early_failed")),
		r.Cluster, r.Namespace, r.Name, r.Kustomization, r.Applied, r.Values, model.FormatTS(r.AppliedAt),
		r.Prior, model.FormatTS(r.PriorAt), r.Waiting, r.Chart, r.Last, r.Running, r.Early, model.FormatTS(r.EarlyAt), earlyFailed)
	if err != nil {
		return fmt.Errorf("save release %s/%s: %w", r.Namespace, r.Name, err)
	}
	return nil
}

// DeleteRelease forgets a HelmRelease.
func (s *Store) DeleteRelease(ctx context.Context, cluster, namespace, name string) error {
	if _, err := s.writeDB.ExecContext(ctx,
		`DELETE FROM flux_releases WHERE cluster = ? AND namespace = ? AND name = ?`, cluster, namespace, name); err != nil {
		return fmt.Errorf("delete release %s/%s: %w", namespace, name, err)
	}
	return nil
}

// SetRef corrects the commit of a stored event, and tells subscribers.
func (s *Store) SetRef(ctx context.Context, id, ref string) error {
	_, err := s.correct(ctx, id, `UPDATE events SET ref = ? WHERE id = ?`, ref)
	return err
}

// Amend corrects the kind of a stored event and what it says, and tells subscribers.
// What was a reconcile until now is news to the notifications as well.
func (s *Store) Amend(ctx context.Context, e *model.Event) error {
	before, err := s.EventByID(ctx, e.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // retention has taken it
	}
	if err != nil {
		return err
	}
	after, err := s.correct(ctx, e.ID, `UPDATE events SET kind = ?, title = ?, payload = ? WHERE id = ?`, string(e.Kind), e.Title, e.Payload)
	if err == nil && after != nil && before.Kind == model.KindReconcile && after.Kind != before.Kind {
		s.changed(*after, false)
	}
	return err
}

// Absorb amends an entry that counts another attempt, and removes the one that this
// attempt had while it ran.
func (s *Store) Absorb(ctx context.Context, e *model.Event, key string) error {
	if _, err := s.writeDB.ExecContext(ctx, `DELETE FROM events WHERE dedup_key = ? AND id <> ?`, key, e.ID); err != nil {
		return fmt.Errorf("absorb %s: %w", key, err)
	}
	return s.Amend(ctx, e)
}

func (s *Store) correct(ctx context.Context, id, update string, args ...any) (*model.Event, error) {
	if _, err := s.writeDB.ExecContext(ctx, update, append(args, id)...); err != nil {
		return nil, fmt.Errorf("correct %s: %w", id, err)
	}
	ev, err := s.EventByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil // retention has taken it
	}
	if err != nil {
		return nil, err
	}
	ev.Payload, ev.Facts = "", ""
	s.broadcast.publish(*ev)
	return ev, nil
}

// HasKey reports whether an event with this dedup key is stored.
func (s *Store) HasKey(ctx context.Context, key string) (bool, error) {
	var id string
	err := s.idByDedupStmt.QueryRowContext(ctx, key).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("look up key: %w", err)
	}
	return true, nil
}
