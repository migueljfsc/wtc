package query

import (
	"context"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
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
	Tag   string `json:"tag,omitempty"`   // the image tag, when only pull requests tell it
	Chart string `json:"chart,omitempty"` // version of the Helm chart, from a Flux HelmRelease
	Basis string `json:"basis"`           // what identifies the version
	// A commit for which those of other cells stand as well, if nothing in between is known to
	// have changed anything. Only where nothing but the commit of the manifests is known.
	Manifests string           `json:"manifests,omitempty"`
	Clusters  []ClusterVersion `json:"clusters,omitempty"` // when they don't all run the same
	Versions  []string         `json:"-"`                  // what the clusters run, each version once
}

// VersionMatrix returns what every service runs in each environment.
func VersionMatrix(ctx context.Context, st *store.Store, tags *normalize.TagResolver, envs []string, asOf time.Time, scope store.AggScope, previews model.Previews) (*Matrix, error) {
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
	p, err := compareAll(ctx, st, tags, deploys, asOf)
	if err != nil {
		return nil, err
	}
	img := p.img
	out := &Matrix{Envs: grid.Envs, Services: make([]MatrixRow, len(grid.Services))}
	for n, row := range grid.Services {
		cells := make(map[string]MatrixCell, len(row.Cells))
		var others []model.Event // that differ from each other
		for _, env := range grid.Envs {
			c, there := row.Cells[env]
			if !there {
				continue
			}
			_, basis := img.version(c.Deploys[0])
			clusters, err := p.clusters(c.Deploys)
			if err != nil {
				return nil, err
			}
			manifests, versions := "", set{}
			if basis == BasisManifests && manifestsOnly(c.Deploys[0]) {
				if manifests, err = p.firstAlike(c.Deploys[0], &others); err != nil {
					return nil, err
				}
			}
			for i, d := range c.Deploys {
				if i == 0 || clusters != nil && d.Cluster != "" {
					versions.add(img.label(d))
				}
			}
			cells[env] = MatrixCell{MatrixCell: c, Tag: img.tag(c.Deploys[0]), Chart: chart(c.Deploys[0]), Basis: basis, Manifests: manifests, Clusters: clusters, Versions: versions.sorted()}
		}
		out.Services[n] = MatrixRow{Service: row.Service, Cells: cells}
	}
	return out, nil
}

// firstAlike returns the commit of the first deploy that had the same manifests. Those that
// differ are collected in others.
func (p *pending) firstAlike(d model.Event, others *[]model.Event) (string, error) {
	for _, o := range *others {
		same, _, err := p.same(o, d)
		if err != nil {
			return "", err
		}
		if same {
			return o.Ref, nil
		}
	}
	*others = append(*others, d)
	return d.Ref, nil
}
