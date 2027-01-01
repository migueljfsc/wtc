package store

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
)

// The env matrix (portal "diff visualized"): the current running version of
// every service across a set of environments. "Current" = latest succeeded
// deploy, matching the semantics of `wtc diff`.

// MatrixCell is one service's current deploy in one environment. A missing env
// key in a row means the service is not deployed there.
type MatrixCell struct {
	ID       string    `json:"id"`                 // event id, for deep-linking
	Ref      string    `json:"ref,omitempty"`      // git sha / revision
	Artifact string    `json:"artifact,omitempty"` // registry/app:tag
	TS       time.Time `json:"ts"`                 // deploy time
	Title    string    `json:"title"`              // of the deploy

	Deploys []model.Event `json:"-"` // the latest per cluster, newest first
}

// MatrixRow is one service across all requested envs.
type MatrixRow struct {
	Service string                `json:"service"`
	Cells   map[string]MatrixCell `json:"cells"` // keyed by env
}

// Matrix is the services × environments grid.
type Matrix struct {
	Envs     []string    `json:"envs"` // column order as requested
	Services []MatrixRow `json:"services"`
}

// Matrix returns the current-deploy grid for envs (order preserved). When envs
// is empty it defaults to all that are no previews and not gone, alphabetical. A non-zero asOf reconstructs the grid as it stood at that
// instant (point-in-time state); the zero value means "now".
func (s *Store) Matrix(ctx context.Context, envs []string, asOf time.Time, scope AggScope, previews model.Previews) (*Matrix, error) {
	if len(envs) == 0 {
		var err error
		if envs, err = s.Envs(ctx, asOf); err != nil {
			return nil, err
		}
		gone, err := s.Emptied(ctx, "env", asOf)
		if err != nil {
			return nil, err
		}
		envs = slices.DeleteFunc(envs, func(env string) bool { return previews.Match(env) || !gone[env].IsZero() })
		envs = envs[:min(len(envs), MaxFacetValues)]
	}

	latest, err := s.LatestSucceededPerCluster(ctx, envs, asOf, scope)
	if err != nil {
		return nil, err
	}

	rows := map[string]*MatrixRow{}
	for i := range latest {
		ev := latest[i]
		row := rows[ev.Service]
		if row == nil {
			row = &MatrixRow{Service: ev.Service, Cells: map[string]MatrixCell{}}
			rows[ev.Service] = row
		}
		cell, ok := row.Cells[ev.Env]
		if !ok { // newest first
			cell = MatrixCell{ID: ev.ID, Ref: ev.Ref, Artifact: ev.Artifact, TS: ev.TS, Title: ev.Title}
		}
		cell.Deploys = append(cell.Deploys, ev)
		row.Cells[ev.Env] = cell
	}

	out := make([]MatrixRow, 0, len(rows))
	for _, r := range rows {
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Service < out[j].Service })
	// Never return a nil envs slice (JSON null); an empty ledger => empty grid.
	if envs == nil {
		envs = []string{}
	}
	return &Matrix{Envs: envs, Services: out}, nil
}

// Envs lists the environments that something is recorded about, up to asOf if that is
// set: a grid of the past has no column for an env that did not exist yet.
func (s *Store) Envs(ctx context.Context, asOf time.Time) ([]string, error) {
	q, args := `SELECT DISTINCT env FROM events WHERE env != ''`, []any{}
	if !asOf.IsZero() {
		q += ` AND ts <= ?`
		args = append(args, model.FormatTS(asOf))
	}
	return s.envs(ctx, q, args...)
}

// DeployedEnvs are those that something was ever deployed to.
func (s *Store) DeployedEnvs(ctx context.Context) ([]string, error) {
	return s.envs(ctx, `SELECT DISTINCT env FROM events WHERE env != '' AND `+deploying)
}

func (s *Store) envs(ctx context.Context, q string, args ...any) ([]string, error) {
	rows, err := s.readDB.QueryContext(ctx, q+` ORDER BY env`, args...)
	if err != nil {
		return nil, fmt.Errorf("envs: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var e string
		if err := rows.Scan(&e); err != nil {
			return nil, fmt.Errorf("envs scan: %w", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
