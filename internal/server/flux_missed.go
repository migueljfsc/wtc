package server

import (
	"context"
	"slices"
	"time"

	"github.com/migueljfsc/wtc/internal/ingest/flux"
	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/query"
)

// catchUp looks into what wtc missed about a Kustomization that works at time at, if its
// latest entry says so. What was merged since the last commit that wtc has seen it apply is
// deployed by now. It returns the latest entry, which can be another one then.
func (s *Server) catchUp(ctx context.Context, report flux.Report, last *model.Event, at time.Time) (*model.Event, error) {
	if !flux.IsMarked(last) {
		return last, nil
	}
	entries, err := s.store.RecentByKey(ctx, report.Object, at, recentEntries)
	if err != nil {
		return nil, err
	}
	missed := flux.MissedIn(entries)
	if missed == nil {
		return last, nil
	}
	if at.Sub(missed.Entry.TS) < flux.Settling {
		s.fluxSuppressor.Forget(report.Object)
		return last, nil
	}
	between, err := query.CommitsBetween(ctx, s.store, missed.After, missed.Entry.Ref)
	if err != nil {
		return nil, err
	}
	if between == nil { // nobody has told of the commit yet
		s.fluxSuppressor.Forget(report.Object)
		return last, nil
	}

	releases, err := s.store.ReleasesOf(ctx, missed.Entry.Cluster, report.Name())
	if err != nil {
		return nil, err
	}
	own, err := s.store.LatestDeployByKey(ctx, report.Object, at)
	if err != nil {
		return nil, err
	}
	// One that applies releases may deploy nothing else, although it can have failed or been
	// there before wtc.
	direct := own != nil && (len(releases) == 0 || flux.DeploysItself(*own))
	itself := direct && missed.Entry.Kind == model.KindReconcile && len(flux.ChangesOf(*missed.Entry)) == 0 && !between.Missing(*own).IsZero()
	// Commits often have the name of the repo, as the Kustomization does, and not that of the
	// release. That one is meant if there is nothing else.
	var alias string
	if len(releases) == 1 && !direct {
		alias = missed.Entry.Service
	}
	for _, r := range releases {
		last, err := s.catchUpRelease(ctx, missed, between, r, alias, at)
		if err != nil {
			return nil, err
		}
		if itself && last != nil && last.Service == own.Service {
			itself = false // the release speaks for it
		}
	}
	missed.Close(report, itself)
	return missed.Entry, s.store.Amend(ctx, missed.Entry)
}

// catchUpRelease is catchUp for a HelmRelease that the Kustomization applies, whose service can
// have an alias. It returns the latest entry about it from before, nil if there is none.
func (s *Server) catchUpRelease(ctx context.Context, missed *flux.Missed, between *query.Between, r model.Release, alias string, at time.Time) (*model.Event, error) {
	entries, err := s.store.RecentByKey(ctx, flux.Key(r.Cluster, "HelmRelease", r.Namespace, r.Name), at, recentEntries)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(entries, func(e model.Event) bool { return e.Kind != model.KindManual })
	if i < 0 {
		return nil, nil
	}
	last := &entries[i]
	if !last.Kind.Deploys() || last.Status != model.StatusSucceeded {
		return last, nil // Flux repeats what fails
	}
	committed := between.Missing(*last, alias)
	if committed.IsZero() {
		return last, nil
	}
	switch heard := last.IngestedAt.After(missed.Since) && last.TS.After(committed); {
	case heard && last.Kind == model.KindRollback:
		return last, nil // that is what became of it
	case heard:
		// Only the Kustomization's message is missing, so it got the wrong commit.
		missed.Note(&r)
		err = s.store.SetRef(ctx, last.ID, missed.Entry.Ref)
	default:
		_, _, err = s.store.Ingest(ctx, missed.Deploy(&r, *last, time.Now()))
	}
	if err != nil {
		return nil, err
	}
	return last, s.store.SaveRelease(ctx, r)
}
