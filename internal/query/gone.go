package query

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store"
)

// GoneReport is what doesn't run any more once an environment, a cluster or a service is
// gone.
type GoneReport struct {
	Title string     `json:"title"`
	Items []GoneItem `json:"items"` // sorted by place; none if nothing is known to be there
}

// GoneItem is one service in one place.
type GoneItem struct {
	model.Place
	Version string       `json:"version,omitempty"` // the last one that worked, else the one that failed
	Status  model.Status `json:"status,omitempty"`  // of the last deploy or migration; "" if there was none
	Since   time.Time    `json:"since,omitzero"`
}

// Gone finds what runs, or is supposed to, in a part of the estate. Someone who names
// just an environment or a cluster may mean one that wtc knows no service of: that is an
// item without a service.
func Gone(ctx context.Context, st *store.Store, scope store.AggScope) (*GoneReport, error) {
	r := &GoneReport{Title: goneTitle(scope), Items: []GoneItem{}}
	standing, err := st.Standing(ctx, time.Time{})
	if err != nil {
		return nil, err
	}
	standing = slices.DeleteFunc(standing, func(e model.Event) bool {
		return !anyIn(scope.Envs, []string{e.Env}) || !anyIn(scope.Clusters, []string{e.Cluster}) || !anyIn(scope.Services, []string{e.Service})
	})
	img, err := imagesFor(ctx, st, standing, time.Time{})
	if err != nil {
		return nil, err
	}
	at := map[model.Place]int{}
	for _, e := range standing { // those that worked first, then the broken ones
		p := e.Place()
		p.Owner = ""
		n, known := at[p]
		if !known {
			n = len(r.Items)
			at[p] = n
			r.Items = append(r.Items, GoneItem{Place: e.Place(), Status: e.Status, Since: e.TS})
			if e.Kind != model.KindSchemaChange {
				r.Items[n].Version = img.label(e)
			}
		}
		if e.Status.Broken() {
			r.Items[n].Status = e.Status
		}
	}

	if len(scope.Services) == 0 && (len(scope.Envs) == 0 || len(scope.Clusters) == 0) {
		if err := r.addEmpty(ctx, st, scope); err != nil {
			return nil, err
		}
	}
	slices.SortFunc(r.Items, func(a, b GoneItem) int {
		return cmp.Or(cmp.Compare(a.Env, b.Env), cmp.Compare(a.Cluster, b.Cluster), cmp.Compare(a.Service, b.Service))
	})
	return r, nil
}

// addEmpty adds the envs and clusters asked for that are known, though no service of
// theirs is, and that nobody said are gone.
func (r *GoneReport) addEmpty(ctx context.Context, st *store.Store, scope store.AggScope) error {
	known, err := st.Facets(ctx, nil)
	if err != nil {
		return err
	}
	clusters, err := st.Emptied(ctx, "cluster", time.Time{})
	if err != nil {
		return err
	}
	for _, env := range scope.Envs {
		if slices.Contains(known.Envs, env) && known.Gone[env].IsZero() &&
			!slices.ContainsFunc(r.Items, func(i GoneItem) bool { return i.Env == env }) {
			r.Items = append(r.Items, GoneItem{Place: model.Place{Env: env}})
		}
	}
	for _, cluster := range scope.Clusters {
		if slices.Contains(known.Clusters, cluster) && clusters[cluster].IsZero() &&
			!slices.ContainsFunc(r.Items, func(i GoneItem) bool { return i.Cluster == cluster }) {
			r.Items = append(r.Items, GoneItem{Place: model.Place{Cluster: cluster}})
		}
	}
	return nil
}

func goneTitle(scope store.AggScope) string {
	what, names, where := "service", scope.Services, ""
	in := func(preposition string, names []string) {
		if len(names) > 0 {
			where += preposition + model.Names(names)
		}
	}
	switch {
	case len(names) > 0:
		in(" in ", scope.Envs)
		in(" on ", scope.Clusters)
	case len(scope.Envs) > 0:
		what, names = "environment", scope.Envs
		in(" on ", scope.Clusters)
	default:
		what, names = "cluster", scope.Clusters
	}
	if len(names) == 1 {
		return what + " " + names[0] + where + " is gone"
	}
	return what + "s " + model.Names(names) + where + " are gone"
}

// Event is the one removal that says so. It names every place, so that a deploy to one of
// them afterwards brings back that one alone.
func (r *GoneReport) Event() model.Event {
	ev := model.Event{Kind: model.KindRemoval, Status: model.StatusSucceeded, Title: r.Title}
	for _, i := range r.Items {
		ev.Places = append(ev.Places, i.Place)
	}
	if len(ev.Places) == 0 {
		return ev
	}
	p := ev.Places[0]
	if slices.ContainsFunc(ev.Places, func(q model.Place) bool { return q.Service != p.Service }) {
		p.Service, p.Owner = "", ""
	}
	ev.Env, ev.Cluster, ev.Service, ev.Owner = p.Env, p.Cluster, p.Service, p.Owner
	if len(ev.Places) == 1 {
		ev.Places = nil
	}
	return ev
}
