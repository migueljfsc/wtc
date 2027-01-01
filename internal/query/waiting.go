package query

import (
	"context"
	"slices"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/store"
)

// AddWaiting adds the changes that got somewhere and not to the last environment of the
// promotion order, however long ago. A change doesn't stop waiting when the period is over.
func (r *ChangesetsReport) AddWaiting(ctx context.Context, st *store.Store, tags *normalize.TagResolver, scope store.AggScope, previews model.Previews, order []string) error {
	envs, err := st.Envs(ctx, r.Until)
	if err != nil {
		return err
	}
	envs = slices.DeleteFunc(envs, previews.Match)
	target := Target(envs, order)
	stages := Stages(envs, order)
	stages = stages[:max(0, slices.Index(stages, target))]
	if len(stages) == 0 {
		return nil
	}

	listed, missing, absent := map[string]int{}, set{}, set{}
	var oldest time.Time
	services, repos := set{}, set{}
	for i, c := range r.Changesets {
		listed[short(c.Sha)] = i
		for _, s := range c.Services {
			absent.add(s)
		}
		if !c.FirstTS.Before(r.Since) || slices.Contains(c.Envs, target) {
			continue
		}
		// It went only a part of its way in the period, and may have been in the target before.
		missing.add(short(c.Sha))
		for _, s := range c.Services {
			services.add(s)
		}
		for _, repo := range c.Repos {
			repos.add(repo)
		}
		if oldest.IsZero() || c.FirstTS.Before(oldest) {
			oldest = c.FirstTS
		}
	}
	for _, from := range stages {
		p, err := Pending(ctx, st, tags, PendingInput{From: from, To: target, At: r.Until, Now: r.Until, Scope: scope, ChangesOnly: true})
		if err != nil {
			return err
		}
		for _, s := range p.Services {
			absent.add(s.Service)
			if s.Current == "" || s.Back {
				continue
			}
			for _, c := range s.Changes {
				if _, ok := listed[short(c.Ref)]; ok {
					continue
				}
				missing.add(short(c.Ref))
				services.add(s.Service)
				repos.add(s.Repo)
				if oldest.IsZero() || c.TS.Before(oldest) {
					oldest = c.TS
				}
			}
		}
	}
	there, err := st.LatestSucceededDeploys(ctx, []string{target}, r.Until, store.AggScope{})
	if err != nil {
		return err
	}
	for _, d := range there {
		delete(absent, d.Service)
	}
	r.Absent = absent.sorted()
	if len(missing) == 0 {
		return nil
	}

	events, err := st.HistoryOf(ctx, services.sorted(), repos.sorted(), oldest, r.Until, changeKinds)
	if err != nil {
		return err
	}
	older, err := changesetsOf(ctx, st, tags, events, oldest, r.Until, scope, previews)
	if err != nil {
		return err
	}
	for _, c := range older.Changesets { // newest first, and before all others
		if !missing[short(c.Sha)] {
			continue
		}
		if i, ok := listed[short(c.Sha)]; ok {
			r.Changesets[i] = c
		} else {
			r.Changesets = append(r.Changesets, c)
		}
	}
	return nil
}
