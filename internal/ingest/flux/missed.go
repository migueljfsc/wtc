package flux

import (
	"cmp"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
)

// Flux tries four times to deliver a message, for half a minute. What it did while wtc was
// down for longer only shows from the next reconcile of the Kustomization, which works at a
// commit that nobody said it was applying.

// Settling is how long an upgrade can take that a Kustomization doesn't wait for: Helm's
// timeout, unless the HelmRelease has another.
const Settling = 5 * time.Minute

// NoteMissed marks an entry about a Kustomization if wtc may have missed something before
// it. The entry passes on the mark of the one before, as long as nobody has looked into that.
func (r Report) NoteMissed(ev, last *model.Event) (marked bool) {
	if !r.kustomization || last == nil || ev.Kind == model.KindRemoval || last.Kind == model.KindRemoval {
		return false
	}
	since := cmp.Or(said(*last).MissedSince, r.Away)
	if since.IsZero() {
		return false
	}
	edit(ev, func(p map[string]any) { p["missed_since"] = since.UTC() })
	return true
}

// NoteLost marks the latest entry about a Kustomization if it can be that HelmReleases were
// still busy with it when wtc went away.
func (r Report) NoteLost(last *model.Event) (marked bool) {
	if IsMarked(last) || r.Heard.Sub(last.IngestedAt) > Settling || len(Carried(ChangesOf(*last))) == 0 {
		return false
	}
	return r.NoteMissed(last, last)
}

// IsMarked reports whether an entry has the mark.
func IsMarked(e *model.Event) bool { return !said(*e).MissedSince.IsZero() }

// Missed is what wtc may have missed about a Kustomization that works.
type Missed struct {
	Entry *model.Event // the latest
	Since time.Time    // no message before that was missed
	After string       // the last commit before that which it worked at, "" if it isn't known
}

// MissedIn finds that in the entries about the Kustomization, newest first. It returns nil
// when there is nothing to look into.
func MissedIn(entries []model.Event) *Missed {
	if len(entries) == 0 || entries[0].Status != model.StatusSucceeded {
		return nil
	}
	m := &Missed{Entry: &entries[0], Since: said(entries[0]).MissedSince}
	if m.Since.IsZero() {
		return nil
	}
	for _, e := range entries[1:] {
		if e.Status == model.StatusSucceeded && said(e).MissedSince.IsZero() {
			m.After = e.Ref
			break
		}
	}
	return m
}

// Close removes the mark. If the Kustomization deployed something itself, the entry is about
// that.
func (m *Missed) Close(report Report, deployed bool) {
	edit(m.Entry, func(p map[string]any) { delete(p, "missed_since") })
	if deployed {
		m.Entry.Kind, m.Entry.Title = model.KindDeploy, report.prefix+model.Missed
	}
}

// Deploy is the entry that a HelmRelease should have got at the commit. last is the latest
// about a version of it that worked. The next one can have another version of the chart.
func (m *Missed) Deploy(r *model.Release, last model.Event, now time.Time) *model.Event {
	e := last
	e.ID, e.TS, e.IngestedAt, e.Ref = model.NewID(), m.Entry.TS, now.UTC(), m.Entry.Ref
	e.Kind, e.Actor, e.Artifact, e.URL, e.DurationMS = model.KindDeploy, "flux", "", "", nil
	e.Title = "HelmRelease " + r.Namespace + "/" + r.Name + ": " + model.Missed
	e.DedupKey = Key(r.Cluster, "HelmRelease", r.Namespace, r.Name) + "missed:" + e.Ref
	e.Payload = mustPayload(map[string]any{"message": "Kustomization " + r.Kustomization + " has worked at this commit since"})
	m.Note(r)
	return &e
}

// Note says that a release runs what is in the commit.
func (m *Missed) Note(r *model.Release) {
	applied := Applied{Ref: m.Entry.Ref, At: m.Entry.TS, Releases: []Object{{r.Namespace, r.Name}}}
	applied.Note(r)
	r.Waiting, r.Last, r.Running, r.Early = 0, m.Entry.Ref, m.Entry.Ref, ""
}
