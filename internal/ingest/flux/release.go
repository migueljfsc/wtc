package flux

import (
	"cmp"
	"regexp"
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
}

// changedLine is how kustomize-controller lists an object that it changed.
var changedLine = regexp.MustCompile(`(?m)^(HelmRelease|ConfigMap|Secret)/([^/\s]+)/(\S+) (created|configured|deleted)$`)

// AppliedBy reads what a Kustomization changed from its event. It returns nil when
// that doesn't matter to a HelmRelease, or when no commit is named.
func AppliedBy(fe *Event) *Applied {
	commit := gitRevision.FindStringSubmatch(fe.Metadata["revision"])
	if fe.InvolvedObject.Kind != "Kustomization" || commit == nil {
		return nil
	}
	a := &Applied{
		Cluster:       fe.Metadata["cluster"],
		Kustomization: fe.InvolvedObject.Namespace + "/" + fe.InvolvedObject.Name,
		Ref:           commit[1],
		At:            fe.Timestamp.UTC(),
		// A dry run comes first, and fails with other words.
		Partly: fe.Severity == "error" && strings.Contains(fe.Message, " apply failed: "),
	}
	for _, m := range changedLine.FindAllStringSubmatch(fe.Message, -1) {
		o := Object{m[2], m[3]}
		switch {
		case m[1] != "HelmRelease":
			if m[4] != "deleted" && !slices.Contains(a.Values, o.Namespace) {
				a.Values = append(a.Values, o.Namespace)
			}
		case m[4] == "deleted":
			a.Deleted = append(a.Deleted, o)
		default:
			a.Releases = append(a.Releases, o)
		}
	}
	if len(a.Releases)+len(a.Deleted)+len(a.Values) == 0 && !a.Partly {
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
	r.AppliedAt = a.At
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
	if changed {
		r.Waiting++
	}
	return ""
}

// NameCommit sets the commit that a HelmRelease's event is about, if it can be told.
//
// An upgrade can take minutes, and other commits may be applied meanwhile. When there
// was more than one since the last upgrade, or one and then other values, this one can
// be about any of them.
func NameCommit(r *model.Release, ev *model.Event, reason string) {
	action := helmAction.FindStringSubmatch(reason)
	if action == nil || action[1] != "Install" && action[1] != "Upgrade" {
		// What it says is about the version that runs, or about one that can't.
		if action != nil || ev.Status == model.StatusSucceeded {
			ev.Ref = r.Running
		}
		return
	}

	unmoved := r.Waiting > 0 && ev.TS.Sub(r.AppliedAt) > upgrading
	if unmoved || r.Waiting == 0 || r.Waiting == 1 && r.Values == "" {
		ev.Ref = cmp.Or(r.Values, r.Applied)
	}
	r.Early = ""
	if unmoved || r.Waiting == 0 && ev.Ref == r.Last && ev.Ref == r.Running {
		r.Early, r.EarlyAt, r.EarlyFailed = ev.ID, ev.TS, ev.Status == model.StatusFailed
	}
	r.Waiting = 0
	r.Last = ev.Ref
	if ev.Status == model.StatusSucceeded {
		r.Running = ev.Ref
	}
}
