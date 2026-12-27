package query

import (
	"context"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store"
)

// Matrix is store.Matrix with what the cells' deploys run.
type Matrix struct {
	Envs     []string    `json:"envs"` // column order as requested
	Services []MatrixRow `json:"services"`
}

// MatrixRow is one service across all requested envs.
type MatrixRow struct {
	Service string                `json:"service"`
	Cells   map[string]MatrixCell `json:"cells"` // keyed by env
}

// MatrixCell is one service's current deploy in one environment.
type MatrixCell struct {
	store.MatrixCell
	Tag      string           `json:"tag,omitempty"`      // the image tag, when only pull requests tell it
	Chart    string           `json:"chart,omitempty"`    // version of the Helm chart, from a Flux HelmRelease
	Basis    string           `json:"basis"`              // what identifies the version
	Clusters []ClusterVersion `json:"clusters,omitempty"` // when they don't all run the same
	Versions []string         `json:"-"`                  // what the clusters run, each version once
}

// VersionMatrix returns what every service runs in each environment.
func VersionMatrix(ctx context.Context, st *store.Store, envs []string, asOf time.Time, scope store.AggScope, previews model.Previews) (*Matrix, error) {
	grid, err := st.Matrix(ctx, envs, asOf, scope, previews)
	if err != nil {
		return nil, err
	}
	var deploys []model.Event
	for _, row := range grid.Services {
		for _, c := range row.Cells {
			deploys = append(deploys, c.Deploys...)
		}
	}
	img, err := imagesFor(ctx, st, deploys, asOf)
	if err != nil {
		return nil, err
	}
	out := &Matrix{Envs: grid.Envs, Services: make([]MatrixRow, len(grid.Services))}
	for n, row := range grid.Services {
		cells := make(map[string]MatrixCell, len(row.Cells))
		for env, c := range row.Cells {
			_, basis := img.version(c.Deploys[0])
			clusters, versions := img.clusters(c.Deploys), set{}
			for i, d := range c.Deploys {
				if i == 0 || clusters != nil && d.Cluster != "" {
					versions.add(img.label(d))
				}
			}
			cells[env] = MatrixCell{MatrixCell: c, Tag: img.tag(c.Deploys[0]), Chart: chart(c.Deploys[0]), Basis: basis, Clusters: clusters, Versions: versions.sorted()}
		}
		out.Services[n] = MatrixRow{Service: row.Service, Cells: cells}
	}
	return out, nil
}
