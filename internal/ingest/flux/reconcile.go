package flux

import (
	"cmp"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
)

// Change is an object that Flux or somebody else changed. Namespace is empty for one
// that belongs to the whole cluster.
type Change struct {
	Kind, Namespace, Name string
	Action                string // created, configured or deleted; changed or removed by somebody else
}

// String is the change as Flux writes it, such as "Deployment/shop/api configured".
func (c Change) String() string {
	if c.Namespace == "" {
		return fmt.Sprintf("%s/%s %s", c.Kind, c.Name, c.Action)
	}
	return fmt.Sprintf("%s/%s/%s %s", c.Kind, c.Namespace, c.Name, c.Action)
}

// changedLine is how kustomize-controller lists an object that it changed, and
// helm-controller one that differs from the release.
var changedLine = regexp.MustCompile(`(?m)^([A-Z]\w*)/(?:([^/\s]+)/)?([^/\s]+) (created|configured|deleted|changed|removed)(?: \(.*\))?$`)

func changesIn(message string) []Change {
	var out []Change
	for _, m := range changedLine.FindAllStringSubmatch(message, -1) {
		out = append(out, Change{Kind: m[1], Namespace: m[2], Name: m[3], Action: m[4]})
	}
	return out
}

// maxChanges bounds how many changed objects an entry lists.
const maxChanges = 200

// ChangesOf are the objects that a stored deploy changed.
func ChangesOf(e model.Event) []Change {
	return changesIn(strings.Join(said(e).Changes, "\n"))
}

func summary(changes []Change) string {
	say := func(c Change) string { return fmt.Sprintf("%s %s %s", c.Kind, c.Name, c.Action) }
	switch n := len(changes); n {
	case 1:
		return say(changes[0])
	case 2:
		return say(changes[0]) + ", " + say(changes[1])
	default:
		return fmt.Sprintf("%s and %d more", say(changes[0]), n-1)
	}
}

// drift is what helm-controller says when a release isn't what it installed. It looks
// for that with spec.driftDetection, and undoes it if that says so.
var drift = map[string]bool{"DriftDetected": true, "DriftCorrected": true}

// drifted turns an event about drift into the change that somebody made. Whether it was
// undone, too, is no other change.
func drifted(fe *Event, ev *model.Event, report *Report) {
	changes := changesIn(fe.Message)
	report.undone = fe.Reason == "DriftCorrected"
	what := "outside of git"
	for i, c := range changes {
		switch c.Action {
		case "configured":
			changes[i].Action = "changed"
		case "created":
			changes[i].Action = "removed"
		}
	}
	if report.undone {
		what = model.Undone
	}
	if len(changes) == 0 {
		return // in other words than those we know
	}
	ev.Kind, ev.Status, ev.Actor, ev.Artifact = model.KindManual, model.StatusSucceeded, "", ""
	ev.Title = report.prefix + summary(changes) + " " + what
	edit(ev, func(p map[string]any) { p["changes"], p["undone"] = lines(changes), report.undone })
	report.Same, report.drift = report.Object+"drift:", changes
}

// setup are the kinds of Flux's own objects that run nothing, beside the sources.
var setup = []string{model.FluxImageAutomation, "Alert", "Provider", "Receiver"}

// isSetup reports whether a change is about where Flux gets things from, what it commits or
// whom it tells. All these objects are in a namespace. A Bucket or Provider that isn't is one
// of Crossplane's, and those do run something.
func isSetup(c Change) bool {
	return c.Namespace != "" && (model.IsFluxSource(c.Kind) || slices.Contains(setup, c.Kind))
}

// passesOn tells the objects that run nothing by themselves (Flux's own, and what holds the
// values of a HelmRelease), and which of them report what they do.
func passesOn(c Change) (ok, reports bool) {
	reports = c.Kind == "HelmRelease" || c.Kind == "Kustomization"
	return reports || isSetup(c) || c.Kind == "ConfigMap" || c.Kind == "Secret", reports
}

// Carried are the HelmReleases and Kustomizations among the changes, if all the others
// are only there for them. Whatever happens next is up to these, and they report it
// themselves. Empty when something else was changed as well.
func Carried(changes []Change) []Change {
	var out []Change
	for _, c := range changes {
		ok, reports := passesOn(c)
		if !ok {
			return nil
		}
		if reports {
			out = append(out, c)
		}
	}
	return out
}

// DeploysItself reports whether a deploy of a Kustomization is known to have changed something
// beside what other objects of Flux deploy.
func DeploysItself(e model.Event) bool {
	changes := ChangesOf(e)
	return len(changes) > 0 && len(Carried(changes)) == 0
}

// OnlySetup reports whether nothing was changed that runs.
func OnlySetup(changes []Change) bool {
	return !slices.ContainsFunc(changes, func(c Change) bool { return !isSetup(c) })
}

// Report ties an event to the entries of the ledger about the same object. The strings
// are beginnings of dedup keys.
type Report struct {
	Object  string   // all entries about it
	Same    string   // those at the same revision
	Gone    string   // the one that says that this very object was deleted
	Changes []Change // what a Kustomization is applying
	Action  string   // what helm-controller did, such as UpgradeFailed. It says so once
	// Replaced is the latest deploy of the object if somebody deployed something else there
	// since, without Flux. What Flux changes back then is no repetition.
	Replaced *model.Event
	// Began is when a Kustomization's reconcile started that worked and didn't say yet
	// whether it changed anything. Zero for all other events.
	Began time.Time
	// Blocked is set if the object waits for another. That is no entry of the ledger.
	Blocked *model.Blocked
	// Away is since when wtc may have missed something about the Kustomization, zero if it
	// didn't.
	Away time.Time
	// Heard is when the message before this one arrived, whatever it said.
	Heard time.Time
	// Frees is the reason of the HelmReleases that waited for this one, which works now.
	Frees string

	kustomization bool
	name          string   // namespace/name
	idle          bool     // it is about a source, or an image automation that pushed nothing
	drift         []Change // what somebody changed
	undone        bool     // and Flux changed back
	prefix        string   // of titles
}

// Name is the namespace and the name of the object, as in "shop/api".
func (r Report) Name() string { return r.name }

// finishedIn is what kustomize-controller says about how long it took.
var finishedIn = regexp.MustCompile(`^Reconciliation finished in ([0-9a-zµ.]+),`)

func finished(message string) (took time.Duration, ok bool) {
	m := finishedIn.FindStringSubmatch(message)
	if m == nil {
		return 0, false
	}
	took, err := time.ParseDuration(m[1])
	return took, err == nil
}

// Settle decides what an event adds to the ledger, given the latest entry about its
// object (nil when there is none). False means nothing. Otherwise the event finishes
// that entry, whose key it gets, or is one of its own.
//
// Flux applies each commit of a repo to all of its Kustomizations, and reports success
// for each. That is only a deploy where something changed.
func (r Report) Settle(ev, last *model.Event) bool {
	if last != nil && r.Gone != "" && strings.HasPrefix(last.DedupKey, r.Gone) {
		return false
	}
	if ev.Kind == model.KindRemoval {
		return true
	}
	if len(r.drift) > 0 {
		if r.Replaced != nil {
			r.putBack(ev)
			return true
		}
		// Something in the cluster may change it again and again. That is news once.
		return last == nil || !strings.HasPrefix(last.DedupKey, r.Same) || !slices.Equal(ChangesOf(*last), r.drift)
	}
	ok := ev.Status == model.StatusSucceeded
	if r.idle { // only whether it works is news
		failing := last != nil && last.Status == model.StatusFailed
		return failing && ok || !failing && ev.Status == model.StatusFailed
	}
	if last == nil || last.Kind == model.KindRemoval {
		if r.kustomization && ok {
			ev.Title = r.prefix + model.AlreadyRunning
		}
		return true
	}

	same := strings.HasPrefix(last.DedupKey, r.Same)
	switch {
	case ev.Status == model.StatusStarted:
		if !same || last.Status != model.StatusSucceeded {
			return true
		}
		// Somebody changed it by hand, or the Kustomization itself is another now. A
		// tug-of-war with something else in the cluster is news once.
		if r.Replaced == nil && said(*last).SameCommit && slices.Equal(ChangesOf(*last), r.Changes) {
			return false
		}
		ev.Title += ", at the same commit"
		edit(ev, func(p map[string]any) { p["same_commit"] = true })
	case r.Continues(last):
		r.finish(ev, last)
	case r.kustomization && ok && last.Status == model.StatusStarted:
		// Its outcome got lost. A later commit that works includes what it changed.
		r.finish(ev, last)
	case !r.Began.IsZero() && r.Replaced != nil && last.Status == model.StatusSucceeded:
		ev.Title = r.prefix + model.PutBack
		took := ev.TS.Sub(r.Began).Milliseconds()
		ev.DurationMS = &took
	case last.Status == ev.Status && same:
		return false
	case !ok && sameFailure(ev, last):
		// This commit doesn't repair it. That is no news, but good to know about the commit.
		ev.Kind = model.KindReconcile
		edit(ev, func(p map[string]any) { p["repeats"] = brokeAs(last) })
	case !r.kustomization || !ok:
	case last.Status == model.StatusSucceeded:
		ev.Kind = model.KindReconcile
		ev.Title = r.prefix + "nothing changed"
	case last.Status == model.StatusFailed:
		ev.Kind = brokeAs(last)
		ev.Title = r.prefix + "recovered"
	}
	return true
}

// Counted reports whether each repetition of the event counts: Helm's actions, and failures of
// a source or an image automation.
func (r Report) Counted(ev *model.Event) bool {
	return r.Action != "" || r.idle && ev.Status == model.StatusFailed
}

// FailsAgain reports whether one of these still fails after the latest entry about it, which
// then counts another attempt. That is how to tell one that was suspended or deleted since:
// Flux doesn't report that, but it does repeat the failures.
func (r Report) FailsAgain(ev, last *model.Event) bool {
	return r.idle && ev.Status == model.StatusFailed && last != nil && last.Status == ev.Status &&
		ev.TS.After(last.TS) && ev.TS.After(last.Attempts().Last)
}

// Restores reports whether the event can be about something that somebody else changed.
func (r Report) Restores() bool { return len(r.Changes)+len(r.drift) > 0 || !r.Began.IsZero() }

// Undid tells from what others deployed since, newest first, whether Flux put its own
// version back. If it says which objects it changed, it did. The notification-controller
// drops that when it said the same within the last five minutes, though, as after a hotfix
// for a bad deploy. Then it takes a reconcile that began later, of the Kustomization that is
// known to apply what was changed. Wait is true when the next one can be that.
func (r Report) Undid(others []model.Event) (did, wait bool) {
	if len(others) == 0 || r.Began.IsZero() {
		return len(others) > 0, false
	}
	if !slices.ContainsFunc(others, func(e model.Event) bool { return about(r.Object, e.ManagedBy()) }) {
		return false, false
	}
	did = others[0].TS.Before(r.Began)
	return did, !did
}

// about reports whether the beginning of a dedup key is that of an object, on whatever cluster.
func about(key, object string) bool { return object != "" && strings.HasSuffix(key, ":"+object+":") }

// Continues reports whether the latest entry about the object is the same reconcile,
// still under way.
func (r Report) Continues(last *model.Event) bool {
	return last != nil && last.Status == model.StatusStarted && strings.HasPrefix(last.DedupKey, r.Same)
}

// Undoes reports whether the event says that what the latest entry is about was changed
// back.
func (r Report) Undoes(last *model.Event) bool {
	return r.undone && r.Replaced == nil && last != nil && strings.HasPrefix(last.DedupKey, r.Same) && slices.Equal(ChangesOf(*last), r.drift) && !said(*last).Undone
}

// putBack makes a deploy of an event about drift that was undone: the version from before
// runs again.
func (r Report) putBack(ev *model.Event) {
	if !r.undone {
		return
	}
	ev.Kind, ev.Ref, ev.Artifact, ev.Actor = model.KindDeploy, r.Replaced.Ref, r.Replaced.Artifact, "flux"
	chart, manifests := r.Replaced.ChartFromGit()
	edit(ev, func(p map[string]any) {
		if chart != "" {
			p["chart_commit"], p["manifests_commit"] = chart, manifests
		}
	})
}

func (r Report) finish(ev, last *model.Event) {
	ev.DedupKey, ev.Kind = last.DedupKey, last.Kind
	if ev.Status == model.StatusSucceeded {
		ev.Title = last.Title
	}
	if !r.Continues(last) {
		ev.Ref, ev.Artifact, ev.Payload = last.Ref, last.Artifact, last.Payload
		return
	}
	took := ev.TS.Sub(last.TS)
	edit(ev, func(p map[string]any) {
		if d, ok := finished(said(*ev).Message); ok {
			took = d
		}
		if changes := ChangesOf(*last); len(changes) > 0 {
			p["changes"] = lines(changes)
		}
		if said(*last).SameCommit {
			p["same_commit"] = true
		}
	})
	ms := took.Round(time.Millisecond).Milliseconds()
	ev.DurationMS = &ms
}

// Amend adds the changes to an entry that is there already, and reports whether any of
// them were missing.
func (r Report) Amend(e *model.Event) bool {
	changes := ChangesOf(*e)
	known := len(changes)
	for _, c := range r.Changes {
		if !slices.Contains(changes, c) {
			changes = append(changes, c)
		}
	}
	if len(changes) == known {
		return false
	}
	edit(e, func(p map[string]any) { p["changes"] = lines(changes) })
	if e.Status != model.StatusFailed {
		e.Title = r.prefix + summary(changes)
	}
	return true
}

// brokeAs is the kind of the entry that a failure was first recorded with.
func brokeAs(e *model.Event) model.Kind { return cmp.Or(said(*e).Repeats, e.Kind) }

// Repairs returns the kind of the failure that an entry ends or tries to, given the latest ones
// about its object, newest first. It is "" if the one before it worked.
func Repairs(e model.Event, entries []model.Event) model.Kind {
	for _, before := range entries {
		switch {
		case before.DedupKey == e.DedupKey || before.Status == model.StatusStarted:
		case before.Status == model.StatusFailed:
			return brokeAs(&before)
		default:
			return ""
		}
	}
	return ""
}

// beside the reason of a failure, there are the action and the log of Helm, whether Flux still
// waited for something unhealthy or Kubernetes had given up on it, the time it took, and the
// name of a temporary folder.
var beside = regexp.MustCompile(`(?s)^Helm \w+ failed for release \S+ with chart \S+: |\n\nLast Helm logs:.*|` +
	`^health check failed after \S+: (?:timeout waiting for|failed early due to stalled resources): | status: '\w+'|[0-9]+`)

// sameFailure reports whether two failures have the same reason. One that is stored has
// lost its secrets already.
func sameFailure(a, b *model.Event) bool {
	why := func(e *model.Event) string {
		return beside.ReplaceAllString(said(model.Event{Payload: normalize.Redact(e.Payload)}).Message, "")
	}
	return a.Status == model.StatusFailed && why(a) != "" && why(a) == why(b)
}

// payload is what an entry about a Flux object says.
type payload struct {
	Message    string     `json:"message"`
	Changes    []string   `json:"changes"`
	SameCommit bool       `json:"same_commit"` // as the one before it
	Undone     bool       `json:"undone"`      // what somebody else had changed
	Repeats    model.Kind `json:"repeats"`     // of the failure that an earlier commit began

	MissedSince time.Time `json:"missed_since"` // when wtc wasn't listening, until somebody has looked into it
}

func said(e model.Event) (p payload) {
	_ = json.Unmarshal([]byte(e.Payload), &p)
	return p
}

func lines(changes []Change) []string {
	out := []string{}
	for _, c := range changes[:min(len(changes), maxChanges)] {
		out = append(out, c.String())
	}
	return out
}

// edit changes what an event's payload says.
func edit(e *model.Event, change func(p map[string]any)) {
	p := map[string]any{}
	_ = json.Unmarshal([]byte(e.Payload), &p)
	change(p)
	e.Payload = normalize.Redact(mustPayload(p))
}
