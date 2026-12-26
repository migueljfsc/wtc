package server

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/migueljfsc/wtc/internal/ingest/flux"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/store"
)

const (
	unheardAfter  = time.Hour           // an install can take a while
	unheardWindow = 30 * 24 * time.Hour // as long as reconciles are kept
)

// unheard finds the Flux objects that a Kustomization changed and that wtc has never
// heard of from Flux, by namespace. An Alert names namespaces one by one, so one that
// comes later is easily forgotten, and nothing else would tell.
func (s *Server) unheard(ctx context.Context, now time.Time) ([]store.Unheard, error) {
	events, err := s.store.FluxChanges(ctx, now.Add(-unheardWindow))
	if err != nil {
		return nil, err
	}
	type object struct{ cluster, kind, namespace, name string }
	changed := map[object]time.Time{}
	for _, e := range events {
		for _, c := range flux.ChangesOf(e) {
			o := object{e.Cluster, c.Kind, c.Namespace, c.Name}
			switch _, known := changed[o]; {
			case c.Kind != "HelmRelease" && c.Kind != "Kustomization":
			case c.Action == "deleted":
				delete(changed, o)
			case !known:
				changed[o] = e.TS
			}
		}
	}

	type place struct{ cluster, kind, namespace string }
	heard := map[place]bool{}
	var out []store.Unheard
	for o, since := range changed {
		facts := normalize.Facts{Cluster: o.cluster, ObjectKind: o.kind, Namespace: o.namespace, ObjectName: o.name}
		if now.Sub(since) < unheardAfter || !s.fluxScope.Permit(facts) {
			continue
		}
		p := place{o.cluster, o.kind, o.namespace}
		if _, asked := heard[p]; !asked {
			last, err := s.store.LatestByKey(ctx, fmt.Sprintf("flux:%s:%s/%s/", p.cluster, p.kind, p.namespace), now)
			if err != nil {
				return nil, err
			}
			heard[p] = last != nil
		}
		if heard[p] {
			continue
		}
		i := slices.IndexFunc(out, func(u store.Unheard) bool { return place{u.Cluster, u.Kind, u.Namespace} == p })
		if i < 0 {
			i = len(out)
			out = append(out, store.Unheard{Cluster: p.cluster, Kind: p.kind, Namespace: p.namespace, Since: since})
		}
		out[i].Objects = append(out[i].Objects, o.name)
		if since.Before(out[i].Since) {
			out[i].Since = since
		}
	}
	for _, u := range out {
		slices.Sort(u.Objects)
	}
	slices.SortFunc(out, func(a, b store.Unheard) int {
		return cmp.Or(cmp.Compare(a.Cluster, b.Cluster), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Namespace, b.Namespace))
	})
	return out, nil
}
