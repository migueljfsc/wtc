package query

import (
	"context"
	"regexp"
	"sort"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/store"
)

// DiffRow compares one service between two environments.
type DiffRow struct {
	Service      string     `json:"service"`
	A            string     `json:"a"` // artifact (fallback ref) in env A; "" = not deployed
	B            string     `json:"b"` // same for env B
	ATS          *time.Time `json:"a_ts,omitempty"`
	BTS          *time.Time `json:"b_ts,omitempty"`
	DriftSeconds *int64     `json:"drift_seconds,omitempty"` // |aTS - bTS| when both exist and differ
	LastActor    string     `json:"last_actor,omitempty"`    // actor of the newer side
	InSync       bool       `json:"in_sync"`
	OnlyIn       string     `json:"only_in,omitempty"` // env name when deployed to exactly one side
	RevisionOnly bool       `json:"revision_only"`     // compared refs because artifact data is missing
	Basis        string     `json:"basis"`             // what was compared: image, commit, manifests or chart
	AChart       string     `json:"a_chart,omitempty"` // version of the Helm chart, from a Flux HelmRelease
	BChart       string     `json:"b_chart,omitempty"`

	// What each cluster runs, when those of an env don't all run the same. The row
	// is then not in sync, and compares the latest deploy of either env.
	AClusters []ClusterVersion `json:"a_clusters,omitempty"`
	BClusters []ClusterVersion `json:"b_clusters,omitempty"`
}

// Unsure reports whether both sides are on the same manifests or chart version, and that
// is all that is known: the images can still differ.
func (r DiffRow) Unsure() bool {
	if r.Basis == BasisChart && r.AClusters == nil && r.BClusters == nil && r.AChart != "" && r.AChart == r.BChart {
		return true
	}
	return r.InSync && (r.Basis == BasisManifests || r.Basis == BasisChart)
}

// longDigest is a digest with more digits than anybody reads.
var longDigest = regexp.MustCompile(`(\bsha256:[0-9a-f]{12})[0-9a-f]+`)

// Versions are A and B in words, with the chart's version where that differs as well.
func (r DiffRow) Versions() (a, b string) {
	a, b = longDigest.ReplaceAllString(r.A, "$1"), longDigest.ReplaceAllString(r.B, "$1")
	if r.Basis != BasisImage || r.AChart == "" || r.BChart == "" || r.AChart == r.BChart {
		return a, b
	}
	return a + " (chart " + r.AChart + ")", b + " (chart " + r.BChart + ")"
}

// DiffReport is the full A-vs-B comparison.
type DiffReport struct {
	EnvA string    `json:"env_a"`
	EnvB string    `json:"env_b"`
	Rows []DiffRow `json:"rows"`
}

// compareAll prepares for comparing any of these deploys with each other.
func compareAll(ctx context.Context, st *store.Store, tags *normalize.TagResolver, deploys []model.Event, asOf time.Time) (*pending, error) {
	p := &pending{ctx: ctx, st: st, tags: tags, in: PendingInput{At: asOf, Now: time.Now()}, deployed: set{}}
	for _, d := range deploys {
		p.deployed.add(d.Service)
	}
	return p, p.loadCommits(deploys)
}

// Diff compares the latest successful deploy of every service present in
// either env (SPEC §6), by image where it is known. When a side lacks that, the refs
// are compared and the row is flagged revision-only.
// A non-zero asOf reconstructs the comparison as of that instant (point-in-time
// state); the zero value compares current state.
func Diff(ctx context.Context, st *store.Store, tags *normalize.TagResolver, envA, envB string, asOf time.Time, scope store.AggScope) (*DiffReport, error) {
	latest, err := st.LatestSucceededPerCluster(ctx, []string{envA, envB}, asOf, scope)
	if err != nil {
		return nil, err
	}
	p, err := compareAll(ctx, st, tags, latest, asOf)
	if err != nil {
		return nil, err
	}
	img := p.img

	type pair struct{ a, b []model.Event } // per cluster, newest first
	services := map[string]*pair{}
	for _, d := range latest {
		run := services[d.Service]
		if run == nil {
			run = &pair{}
			services[d.Service] = run
		}
		if d.Env == envA {
			run.a = append(run.a, d)
		} else {
			run.b = append(run.b, d)
		}
	}

	r := &DiffReport{EnvA: envA, EnvB: envB, Rows: []DiffRow{}} // rows: [] on empty, never null
	for svc, run := range services {
		row := DiffRow{Service: svc}
		if row.AClusters, err = p.clusters(run.a); err != nil {
			return nil, err
		}
		if row.BClusters, err = p.clusters(run.b); err != nil {
			return nil, err
		}
		if len(run.a) > 0 {
			row.A, row.Basis = img.version(run.a[0])
			row.AChart = chart(run.a[0])
			row.ATS = &run.a[0].TS
		}
		if len(run.b) > 0 {
			row.B, row.Basis = img.version(run.b[0])
			row.BChart = chart(run.b[0])
			row.BTS = &run.b[0].TS
		}

		switch {
		case len(run.a) == 0:
			row.OnlyIn = envB
			row.B, _ = shortNames(row.B, "", false)
			row.LastActor = run.b[0].Actor
		case len(run.b) == 0:
			row.OnlyIn = envA
			row.A, _ = shortNames(row.A, "", false)
			row.LastActor = run.a[0].Actor
		default:
			a, b := run.a[0], run.b[0]
			if row.InSync, row.Basis, err = p.same(a, b); err != nil {
				return nil, err
			}
			row.InSync = row.InSync && row.AClusters == nil && row.BClusters == nil
			switch { // one of the tags is unknown
			case row.Basis == BasisManifests && manifestsOnly(a) && manifestsOnly(b):
				row.A, row.B = short(a.Ref), short(b.Ref)
			case row.Basis == BasisImage && row.A == row.B && !sameImages(a, b):
				row.A, row.B = apart(a, b)
			case row.Basis == BasisImage:
				row.A, row.B = shortNames(row.A, row.B, row.InSync)
			case row.Basis == BasisChart && row.AChart != "" && row.BChart != "":
				row.A, row.B = a.Artifact, b.Artifact
				row.AChart, row.BChart = chartBuild(a), chartBuild(b)
			}
			if row.InSync && img.unsure(a, b) {
				row.InSync = false // as far as anyone knows
			} else if !row.InSync {
				d := int64(a.TS.Sub(b.TS).Abs().Seconds())
				row.DriftSeconds = &d
			}
			newer := a
			if b.TS.After(a.TS) {
				newer = b
			}
			row.LastActor = newer.Actor
		}
		row.RevisionOnly = row.Basis == BasisManifests || row.Basis == BasisCommit
		r.Rows = append(r.Rows, row)
	}

	sort.Slice(r.Rows, func(i, j int) bool { return r.Rows[i].Service < r.Rows[j].Service })
	return r, nil
}

// shortNames leaves only the tags of two images, as long as those say what differs.
func shortNames(a, b string, same bool) (nameA, nameB string) {
	nameA, nameB = versionOf(model.Event{Artifact: a}), versionOf(model.Event{Artifact: b})
	if nameA == nameB && !same {
		return a, b
	}
	return nameA, nameB
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
