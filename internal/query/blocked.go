package query

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store"
)

// blocked finds the Flux objects that have been waiting for a dependency for a while. Dozens can
// wait for the same one, so those in one place that give the same reason are one item.
func (o *overdue) blocked(ctx context.Context, st *store.Store, stopped []OverdueItem) ([]OverdueItem, error) {
	all, err := st.Blocked(ctx)
	if err != nil {
		return nil, err
	}
	all = slices.DeleteFunc(all, func(b model.Blocked) bool { return o.in.Now.Sub(b.Heard) > model.BlockedSilence })

	type wait struct{ cluster, env, reason string }
	var waits []wait
	who := map[wait][]model.Blocked{}
	for _, b := range all {
		if o.in.Now.Sub(b.Since) <= lateFloor || b.Env != "" && !o.lasting(b.Env) {
			continue
		}
		i := o.blockedItem([]model.Blocked{b})
		if _, known := o.halted[place{b.Service, b.Env}]; !known {
			o.halted[place{b.Service, b.Env}] = i
		}
		if o.leftOut(i) {
			continue
		}
		w := wait{b.Cluster, b.Env, b.Reason}
		if who[w] == nil {
			waits = append(waits, w)
		}
		who[w] = append(who[w], b)
	}

	var out []OverdueItem
	for _, w := range waits {
		i := o.blockedItem(who[w])
		if w.reason == "" {
			if i.Note, err = o.holdsUp(ctx, st, w.cluster, all, stopped); err != nil {
				return nil, err
			}
			if i.Note == "" {
				_, name, _ := strings.Cut(who[w][0].Object, "/")
				i.Note = "Flux doesn't report which one; flux get ks -n " + strings.Replace(name, "/", " ", 1) + " does"
			}
		}
		out = append(out, i)
	}
	return out, nil
}

// blockedItem is one item for all that wait for the same. Its key is that of the place and the
// reason, since some go on earlier than others.
func (o *overdue) blockedItem(bs []model.Blocked) OverdueItem {
	first := bs[0]
	kind, _, _ := strings.Cut(first.Object, "/")
	since, service, owner := first.Since, first.Service, first.Owner
	var names, objects []string
	var places []model.Place
	for _, b := range bs {
		if b.Since.Before(since) {
			since = b.Since
		}
		if b.Service != service {
			service = ""
		}
		if b.Owner != owner {
			owner = ""
		}
		names, objects = append(names, strings.TrimPrefix(b.Object, kind+"/")), append(objects, b.Object)
		if p := (model.Place{Env: b.Env, Cluster: b.Cluster, Service: b.Service, Owner: b.Owner}); !slices.Contains(places, p) {
			places = append(places, p)
		}
	}
	i := o.item(CheckBlocked, model.Event{Source: model.SourceFlux, Cluster: first.Cluster, Env: first.Env, Service: service, Owner: owner}, since, lateFloor)
	i.Key = strings.Join([]string{CheckBlocked, first.Cluster, first.Env, first.Reason}, "|")
	i.Detail, i.Note = "for "+o.ago(since), first.Reason
	if len(bs) == 1 {
		i.Object = first.Object
	} else {
		kind += "s"
		i.Objects = objects
	}
	if len(places) > 1 {
		i.Places = places
	}
	i.What = i.at(kind + " " + model.Names(names))
	return i
}

// holdsUp says what the Kustomizations of a cluster may be waiting for: the ones that fail, or
// else those that stopped, since they stay at an old commit. "" if there are none.
func (o *overdue) holdsUp(ctx context.Context, st *store.Store, cluster string, blocked []model.Blocked, stopped []OverdueItem) (string, error) {
	failed, err := st.FailedKustomizations(ctx, cluster, o.in.Now.Add(-overdueWindow), o.in.Now)
	if err != nil {
		return "", err
	}
	seen := set{}
	for _, b := range blocked {
		if b.Cluster == cluster {
			seen.add(b.Object) // it waits itself, whatever became of it before
		}
	}
	var names []string
	for _, e := range failed {
		_, object, ok := fluxObject(e)
		if !ok || seen[object] {
			continue
		}
		seen.add(object)
		last, err := st.LatestByKey(ctx, model.Reconciler{Cluster: cluster, Object: object}.Key(), o.in.Now)
		if err != nil {
			return "", err
		}
		if last != nil && last.ID == e.ID {
			names = append(names, strings.TrimPrefix(object, "Kustomization/"))
		}
	}
	say := func(one, many string) string {
		if len(names) == 1 {
			return "Kustomization " + names[0] + one + ", which may be why"
		}
		return "Kustomizations " + model.Names(names) + many + ", which may be why"
	}
	if len(names) > 0 {
		return say(" fails there", " fail there"), nil
	}
	for _, i := range stopped {
		if i.Cluster == cluster {
			names = append(names, strings.TrimPrefix(i.Object, "Kustomization/"))
		}
	}
	if len(names) > 0 {
		return say(" stopped reconciling", " stopped reconciling"), nil
	}
	return "", nil
}

// at adds where an object is to what is said about it.
func (i OverdueItem) at(what string) string {
	if where := cmp.Or(i.Env, i.Cluster); where != "" {
		return fmt.Sprintf("%s in %s", what, where)
	}
	return what
}
