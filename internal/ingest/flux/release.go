package flux

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
)

// Object is a namespaced Kubernetes object.
type Object struct{ Namespace, Name string }

// Applied is what a Kustomization changed about HelmReleases when it applied a commit.
type Applied struct {
	Cluster       string
	Kustomization string // namespace/name
	Ref           string // the commit
	At            time.Time

	Releases []Object // created or changed
	Deleted  []Object // releases that are gone
	Values   []string // namespaces with a changed ConfigMap or Secret, which can hold values
	Partly   bool     // it failed on the way, and doesn't say what it had changed by then
	Ready    bool     // it waited for all of its objects, and none has anything left to do
}

// AppliedBy reads what a Kustomization changed from its event. It returns nil when
// that doesn't matter to a HelmRelease, or when no commit is named.
func AppliedBy(fe *Event) *Applied {
	commit := fe.commit()
	if fe.InvolvedObject.Kind != "Kustomization" || commit == "" {
		return nil
	}
	a := &Applied{
		Cluster:       fe.Metadata["cluster"],
		Kustomization: fe.InvolvedObject.Namespace + "/" + fe.InvolvedObject.Name,
		Ref:           commit,
		At:            fe.Timestamp.UTC(),
		// A dry run comes first, and fails with other words.
		Partly: fe.Severity == "error" && strings.Contains(fe.Message, " apply failed: "),
		Ready:  strings.HasPrefix(fe.Message, "Health check passed"),
	}
	for _, c := range changesIn(fe.Message) {
		o := Object{c.Namespace, c.Name}
		switch {
		case c.Kind == "HelmRelease" && c.Action == "deleted":
			a.Deleted = append(a.Deleted, o)
		case c.Kind == "HelmRelease":
			a.Releases = append(a.Releases, o)
		case c.Kind != "ConfigMap" && c.Kind != "Secret" || c.Action == "deleted":
		case !slices.Contains(a.Values, o.Namespace):
			a.Values = append(a.Values, o.Namespace)
		}
	}
	if len(a.Releases)+len(a.Deleted)+len(a.Values) == 0 && !a.Partly && !a.Ready {
		return nil
	}
	return a
}

// overtaking is how long after an upgrade the event with its commit can still come: a
// Kustomization sends it when all of its objects are applied, and a small chart is
// upgraded faster than that.
const overtaking = 10 * time.Second

// upgrading is more than an install or upgrade takes. A commit that didn't cause any
// by then changed something else about the release, such as its interval.
const upgrading = time.Hour

// Note adds the commit to what is known of a release that the Kustomization applies.
// It returns the id of an event that turns out to be about this commit, or "".
func (a *Applied) Note(r *model.Release) (early string) {
	if a.Ready {
		if a.Ref == cmp.Or(r.Values, r.Applied) {
			r.Waiting = 0 // whether it took an upgrade or not
		}
		return ""
	}
	if a.At.Before(r.AppliedAt) || a.Ref == cmp.Or(r.Values, r.Applied) {
		return "" // an old delivery, or the same commit again
	}
	changed := slices.Contains(a.Releases, Object{r.Namespace, r.Name})
	if !changed && !a.Partly && !slices.Contains(a.Values, r.Namespace) {
		return ""
	}
	if a.At.Sub(r.AppliedAt) > upgrading {
		r.Waiting = 0
	}
	r.Prior, r.PriorAt, r.AppliedAt = cmp.Or(r.Values, r.Applied), r.AppliedAt, a.At
	if changed {
		r.Applied, r.Values = a.Ref, ""
	} else {
		r.Values = a.Ref
	}
	if r.Early != "" && a.At.Sub(r.EarlyAt) <= overtaking {
		early = r.Early
		r.Early, r.Last = "", a.Ref
		if !r.EarlyFailed {
			r.Running = a.Ref
		}
		return early
	}
	if changed && (r.Chart == "" || !strings.HasPrefix(a.Ref, r.Chart)) { // else the chart was faster
		r.Waiting++
	}
	return ""
}

// NameCommit sets the commit that a HelmRelease's event is about, if it can be told.
//
// An upgrade can take minutes, and other commits may be applied meanwhile. When there
// was more than one since the last upgrade, or one and then other values, this one can
// be about any of them, unless it says when it began.
//
// A chart from git can bring a commit as well. It is what the event is about unless the
// release itself changed.
//
// The failing entry is that of the install or upgrade that the release is stuck with, if
// it is.
func NameCommit(r *model.Release, ev *model.Event, reason string, failing *model.Event) error {
	action := helmAction.FindStringSubmatch(reason)
	if action == nil || action[1] != "Install" && action[1] != "Upgrade" {
		// What it says is about the version that runs, or about one that can't.
		if action != nil || ev.Status == model.StatusSucceeded {
			ev.Ref = r.Running
		}
		return nil
	}

	chart, _ := ev.ChartFromGit()
	start, whole := began(ev)
	if early := r.AppliedAt.Sub(start); !start.IsZero() && early > 0 && (early > overtaking || r.Waiting > 1 || failing != nil && sameFailure(ev, failing)) {
		return nameEarlier(r, ev, chart, start)
	}
	last := whole && start.After(r.AppliedAt.Add(time.Second)) // there is no later one that it could be about

	unmoved := r.Waiting > 0 && ev.TS.Sub(r.AppliedAt) > upgrading
	if last || unmoved || r.Waiting == 0 || r.Waiting == 1 && r.Values == "" {
		ev.Ref = cmp.Or(r.Values, r.Applied)
	}
	newChart := chart != "" && chart != r.Chart
	again := chart != "" && chart == r.Last && r.Waiting == 0
	if again || newChart && (r.Waiting == 0 || unmoved || ev.Ref == "") {
		if err := ev.CausedByChart(ev.Ref); err != nil {
			return err
		}
	}
	r.Chart = chart
	r.Early = ""
	if !newChart && (unmoved || r.Waiting == 0 && ev.Ref == r.Last && ev.Ref == r.Running) {
		r.Early, r.EarlyAt, r.EarlyFailed = ev.ID, ev.TS, ev.Status == model.StatusFailed
	}
	r.Waiting = 0
	r.Last = ev.Ref
	if ev.Status == model.StatusSucceeded {
		r.Running = ev.Ref
	}
	return nil
}

// nameEarlier is NameCommit for an attempt that was under way when the latest commit came,
// which stays to be tried.
func nameEarlier(r *model.Release, ev *model.Event, chart string, start time.Time) error {
	switch {
	case !start.Before(r.PriorAt):
		ev.Ref = r.Prior
	case r.Waiting <= 2:
		ev.Ref = r.Last // both came meanwhile
	}
	if chart != "" && (chart == r.Last || chart != r.Chart && r.Waiting <= 1) {
		if err := ev.CausedByChart(ev.Ref); err != nil {
			return err
		}
	}
	if !start.Before(r.PriorAt) {
		r.Waiting = min(r.Waiting, 1)
		if r.Values != "" {
			r.Waiting = 0
		}
	}
	r.Chart, r.Last, r.Early = chart, ev.Ref, ""
	return nil
}
