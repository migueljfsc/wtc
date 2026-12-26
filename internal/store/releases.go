package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/migueljfsc/wtc/internal/model"
)

// What is known of Flux HelmReleases. Reads go to the write connection, because the
// next event of a release builds on what the last one left.

const releaseColumns = `cluster, namespace, name, kustomization, applied, value_ref, applied_at,
	waiting, last_ref, running_ref, early_id, early_at, early_failed`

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
			r                  model.Release
			appliedAt, earlyAt string
			earlyFailed        int
		)
		if err := rows.Scan(&r.Cluster, &r.Namespace, &r.Name, &r.Kustomization, &r.Applied, &r.Values, &appliedAt,
			&r.Waiting, &r.Last, &r.Running, &r.Early, &earlyAt, &earlyFailed); err != nil {
			return nil, fmt.Errorf("scan release: %w", err)
		}
		if r.AppliedAt, err = model.ParseTS(appliedAt); err != nil {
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
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(cluster, namespace, name) DO UPDATE SET
  kustomization = excluded.kustomization,
  applied       = excluded.applied,
  value_ref     = excluded.value_ref,
  applied_at    = excluded.applied_at,
  waiting       = excluded.waiting,
  last_ref      = excluded.last_ref,
  running_ref   = excluded.running_ref,
  early_id      = excluded.early_id,
  early_at      = excluded.early_at,
  early_failed  = excluded.early_failed`,
		r.Cluster, r.Namespace, r.Name, r.Kustomization, r.Applied, r.Values, model.FormatTS(r.AppliedAt),
		r.Waiting, r.Last, r.Running, r.Early, model.FormatTS(r.EarlyAt), earlyFailed)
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
	return s.setRef(ctx, id, ref, `UPDATE events SET ref = ? WHERE id = ?`)
}

func (s *Store) setRef(ctx context.Context, id, ref, update string) error {
	if _, err := s.writeDB.ExecContext(ctx, update, ref, id); err != nil {
		return fmt.Errorf("set ref of %s: %w", id, err)
	}
	ev, err := s.EventByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // retention has taken it
	}
	if err != nil {
		return err
	}
	ev.Payload, ev.Facts = "", ""
	s.broadcast.publish(*ev)
	return nil
}

// SetManifestsCommit names the commit of a deploy that is only known by the digest of
// its manifests, like one that was stored with it from the start. It leaves all other
// deploys alone.
func (s *Store) SetManifestsCommit(ctx context.Context, id, ref string) error {
	ev, err := s.EventByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if ref == "" || ev.Ref != "" || !strings.Contains(ev.Artifact, "@sha256:") {
		return nil
	}
	return s.setRef(ctx, id, ref, `UPDATE events SET ref = ?, artifact = '' WHERE id = ?`)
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
