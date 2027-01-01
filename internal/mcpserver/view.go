package mcpserver

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/query"
)

// The shapes an assistant reads. They leave out what it has no use for, since it
// pays for every word.

// maxTitle is where a title is cut, in bytes.
const maxTitle = 200

type event struct {
	ID       string       `json:"id"`
	Time     time.Time    `json:"time"`
	Kind     model.Kind   `json:"kind"`
	Status   model.Status `json:"status"`
	Title    string       `json:"title"`
	Version  string       `json:"version,omitempty"` // that a deploy brought
	Env      string       `json:"env,omitempty"`
	Cluster  string       `json:"cluster,omitempty"`
	Service  string       `json:"service,omitempty"`
	Repo     string       `json:"repo,omitempty"`
	Owner    string       `json:"owner,omitempty"`
	Actor    string       `json:"actor,omitempty"`
	Ref      string       `json:"ref,omitempty"`
	Artifact string       `json:"artifact,omitempty"`
	URL      string       `json:"url,omitempty"`
	Took     string       `json:"took,omitempty"`
	Source   model.Source `json:"source"`
	// Every place it changes, when that is more than env and service say.
	Places []model.Place `json:"places,omitempty"`
}

type eventList struct {
	Events []event `json:"events"`
	More   bool    `json:"more,omitempty"` // there are more; narrow the question
}

type journey struct {
	Commit string    `json:"commit"`
	Builds []event   `json:"builds"`
	Envs   []arrival `json:"envs"`
	Notes  []string  `json:"notes,omitempty"`
}

type arrival struct {
	Env      string   `json:"env"`
	Deployed *event   `json:"deployed,omitempty"`
	Merged   *event   `json:"merged,omitempty"` // the merge that asked for it
	Unknown  []string `json:"unknown,omitempty"`

	Removed    *event `json:"not_there_since_removal,omitempty"`
	RolledBack *event `json:"not_there_since_rollback,omitempty"` // or a deploy of an earlier version
	Again      *event `json:"brought_back,omitempty"`             // the last time, after another version ran
	Replaced   *event `json:"replaced_by,omitempty"`              // a later version
}

type comparison struct {
	A         string    `json:"a"`
	B         string    `json:"b"`
	Different []diffRow `json:"different"`
	InSync    int       `json:"in_sync"` // services running the same version in both
	// Nothing in the manifests differs, or the chart is the same, but the images aren't known.
	Unsure []string `json:"same_manifests_or_chart_but_images_unknown,omitempty"`
}

type diffRow struct {
	Service string     `json:"service"`
	A       string     `json:"version_in_a,omitempty"`
	B       string     `json:"version_in_b,omitempty"`
	ATime   *time.Time `json:"deployed_in_a,omitempty"`
	BTime   *time.Time `json:"deployed_in_b,omitempty"`
	OnlyIn  string     `json:"only_in,omitempty"`
	Actor   string     `json:"last_actor,omitempty"`
	By      string     `json:"compared_by"` // image, commit, manifests (their commit) or chart
	// When the clusters of an environment don't all run the same.
	AClusters []query.ClusterVersion `json:"clusters_of_a,omitempty"`
	BClusters []query.ClusterVersion `json:"clusters_of_b,omitempty"`
}

type causes struct {
	Anchor    *event    `json:"anchor,omitempty"`
	Began     time.Time `json:"began"`
	Direction string    `json:"direction"` // causes; or effects, when the id was a change
	Suspects  []suspect `json:"suspects"`
	LastQuiet *quiet    `json:"last_version_without_alerts,omitempty"` // of the first suspect's service
	Notes     []string  `json:"notes,omitempty"`
}

type suspect struct {
	Event event    `json:"event"`
	Score int      `json:"score"`
	Why   []string `json:"why"`
}

type quiet struct {
	Version  string    `json:"version"`
	Deployed time.Time `json:"deployed"`
	Ran      string    `json:"ran"`
}

type promotion struct {
	Summary  string     `json:"summary"`
	Services []shipment `json:"services"`
	Same     []string   `json:"same_in_both"`
	Unknown  []string   `json:"same_manifests_commit_but_images_unknown,omitempty"`
	OnlyInTo []string   `json:"nothing_to_promote,omitempty"`
	Note     string     `json:"note,omitempty"` // migrations that can't be told
}

type shipment struct {
	Service string    `json:"service"`
	Current string    `json:"current_version,omitempty"`
	Next    string    `json:"next_version"`
	Age     string    `json:"age,omitempty"`
	Changes []shipped `json:"changes"`
	Remarks []string  `json:"remarks,omitempty"` // gaps in the list, alerts, failures
	Compare string    `json:"compare_url,omitempty"`
}

type shipped struct {
	Number string `json:"number"`
	Title  string `json:"title"`
	Actor  string `json:"actor,omitempty"`
	URL    string `json:"url,omitempty"`
	Unsure bool   `json:"may_not_affect_service,omitempty"`

	Migrations []string `json:"database_migrations,omitempty"`
}

type overdueList struct {
	Summary string         `json:"summary"`
	Items   []overdueThing `json:"items"`
}

type overdueThing struct {
	Problem string `json:"problem"` // such as "Merged, never deployed"
	Subject string `json:"subject"`
	Env     string `json:"env,omitempty"`
	What    string `json:"what"`
	Detail  string `json:"detail"`
	Note    string `json:"note,omitempty"`
	Commit  string `json:"commit,omitempty"`
	URL     string `json:"url,omitempty"`
}

type shift struct {
	Since      time.Time      `json:"since"`
	NeedsALook int            `json:"needs_a_look"` // how many entries the next five lists have
	Firing     []alarm        `json:"alerts_firing"`
	Broken     []breakage     `json:"broken"`
	RolledBack []detour       `json:"rolled_back"`
	ByHand     []detour       `json:"deployed_by_hand_past_flux"`
	Overdue    []overdueThing `json:"overdue"`

	New       []arrivals     `json:"new_versions"`
	Elsewhere map[string]int `json:"deploys_to_earlier_stages,omitempty"` // by environment
	Previews  int            `json:"deploys_to_previews,omitempty"`

	Resolved    []resolved `json:"resolved"`
	Others      []event    `json:"other_changes"`
	NewServices []string   `json:"new_services,omitempty"`

	LeftOut map[string]int `json:"left_out,omitempty"` // entries that are too many for one answer, by list
}

type alarm struct {
	Event       event  `json:"event"`
	For         string `json:"firing_for"`
	Times       int    `json:"times"`
	LikelyCause *event `json:"likely_cause,omitempty"`
}

type breakage struct {
	Event      event     `json:"event"`
	Why        string    `json:"why,omitempty"`
	Times      int       `json:"times"`
	Since      time.Time `json:"since"`
	RolledBack *event    `json:"rolled_back_to,omitempty"`
}

type detour struct {
	Event event  `json:"event"`
	From  string `json:"version_before,omitempty"`
	Note  string `json:"note,omitempty"`
}

type resolved struct {
	Event       event  `json:"event"`
	Times       int    `json:"times,omitempty"`
	Lasted      string `json:"lasted,omitempty"`
	LikelyCause *event `json:"likely_cause,omitempty"`
	EndedBy     *event `json:"ended_by,omitempty"`
}

type arrivals struct {
	Env       string `json:"env"`
	Deploys   int    `json:"deploys"`
	Failed    int    `json:"failed,omitempty"`
	Rollbacks int    `json:"rollbacks,omitempty"`
	Services  []step `json:"services"` // that run another version than at the beginning
	// What else was deployed, by change.
	SameVersion []redeploy `json:"deployed_without_a_new_version,omitempty"`
}

type redeploy struct {
	Services []string `json:"services"`
	Deploy   *event   `json:"deploy"`
}

type step struct {
	Service string    `json:"service"`
	Before  string    `json:"version_before,omitempty"`
	Now     string    `json:"version_now"`
	Older   bool      `json:"went_back,omitempty"` // the changes are out again
	Changes []shipped `json:"changes"`
	More    int       `json:"more_changes,omitempty"`
}

type changeList struct {
	Changes []change `json:"changes"`
	More    bool     `json:"more,omitempty"`
}

type change struct {
	Commit   string   `json:"commit"`
	Title    string   `json:"title"`
	Author   string   `json:"author,omitempty"`
	Services []string `json:"services"`
	Owners   []string `json:"owners,omitempty"`
	Build    *stage   `json:"build,omitempty"`
	Stages   []stage  `json:"stages"`
}

type stage struct {
	Env    string       `json:"env,omitempty"`
	Status model.Status `json:"status"`
	Time   time.Time    `json:"time"`
	URL    string       `json:"url,omitempty"`

	RolledBack *time.Time `json:"rolled_back,omitempty"` // an earlier version runs there since
}

// shorten keeps the first line of a title, up to maxTitle bytes.
func shorten(title string) string {
	title, _, _ = strings.Cut(title, "\n")
	if len(title) <= maxTitle {
		return title
	}
	cut := maxTitle
	for !utf8.RuneStart(title[cut]) {
		cut--
	}
	return title[:cut] + "…"
}

func viewEvent(e model.Event) event {
	out := event{
		ID: e.ID, Time: e.TS, Kind: e.Kind, Status: e.Status, Title: shorten(e.Headline()),
		Env: e.Env, Cluster: e.Cluster, Service: e.Service, Repo: e.Repo, Owner: e.Owner,
		Actor: e.Actor, Ref: e.Ref, Artifact: e.Artifact, URL: e.Link(), Source: e.Source, Places: e.Places,
	}
	if e.Cluster == e.Env {
		out.Cluster = ""
	}
	if e.Deployed != nil {
		out.Version = e.Deployed.Version
	}
	if e.DurationMS != nil {
		out.Took = (time.Duration(*e.DurationMS) * time.Millisecond).Round(time.Second).String()
	}
	return out
}

func viewEventPtr(e *model.Event) *event {
	if e == nil {
		return nil
	}
	v := viewEvent(*e)
	return &v
}

func viewEvents(events []model.Event) []event {
	out := make([]event, len(events))
	for i, e := range events {
		out[i] = viewEvent(e)
	}
	return out
}

func viewJourney(r query.WhereReport) journey {
	out := journey{Commit: r.Sha, Builds: viewEvents(r.Builds), Envs: []arrival{}, Notes: r.Notes}
	for _, e := range r.Envs {
		out.Envs = append(out.Envs, arrival{
			Env: e.Env, Deployed: viewEventPtr(e.Applied), Merged: viewEventPtr(e.Intent), Unknown: e.Unknown,
			Removed: viewEventPtr(e.Removed), RolledBack: viewEventPtr(e.RolledBack),
			Again: viewEventPtr(e.Again), Replaced: viewEventPtr(e.Replaced),
		})
	}
	return out
}

func viewComparison(r query.DiffReport) comparison {
	out := comparison{A: r.EnvA, B: r.EnvB, Different: []diffRow{}}
	for _, row := range r.Rows {
		switch {
		case row.Unsure():
			out.Unsure = append(out.Unsure, row.Service)
			continue
		case row.InSync:
			out.InSync++
			continue
		}
		a, b := row.Versions()
		out.Different = append(out.Different, diffRow{
			Service: row.Service, A: a, B: b, ATime: row.ATS, BTime: row.BTS,
			OnlyIn: row.OnlyIn, Actor: row.LastActor, By: row.Basis, AClusters: row.AClusters, BClusters: row.BClusters,
		})
	}
	return out
}

func viewCauses(r query.BlastReport) causes {
	out := causes{
		Anchor: viewEventPtr(r.Anchor), Began: r.AnchorTS, Direction: r.Direction,
		Suspects: []suspect{}, Notes: r.Notes,
	}
	for _, s := range r.Suspects {
		out.Suspects = append(out.Suspects, suspect{Event: viewEvent(s.Event), Score: s.Score, Why: s.Reasons})
	}
	if q := r.LastQuiet; q != nil {
		out.LastQuiet = &quiet{q.Version, q.Event.TS, model.Span(time.Duration(q.RanMS) * time.Millisecond)}
	}
	return out
}

func viewOverdue(r *query.OverdueReport) overdueList {
	out := overdueList{Summary: r.Headline(), Items: []overdueThing{}}
	for _, i := range r.Items {
		out.Items = append(out.Items, viewOverdueThing(i))
	}
	return out
}

func viewOverdueThing(i query.OverdueItem) overdueThing {
	return overdueThing{query.OverdueTitle(i.Check), i.Subject, i.Env, shorten(i.What), i.Detail, i.Note, i.Ref, i.URL}
}

// How much of a handoff goes into one answer.
const (
	shiftEntries = 20 // of each list
	shiftChanges = 5  // of each service
)

func viewShift(r *query.HandoffReport) shift {
	out := shift{
		Since: r.Since, Firing: []alarm{}, Broken: []breakage{}, RolledBack: []detour{}, ByHand: []detour{}, Overdue: []overdueThing{},
		New: []arrivals{}, Elsewhere: map[string]int{}, Previews: r.Previews.Total,
		Resolved: []resolved{}, Others: viewEvents(r.Others), NewServices: r.NewServices, LeftOut: map[string]int{},
	}
	for _, a := range r.Alerts {
		var cause *event
		if a.Cause != nil {
			cause = viewEventPtr(a.Cause.Event)
		}
		if a.Firing {
			out.Firing = append(out.Firing, alarm{viewEvent(a.Event), model.Span(r.Until.Sub(a.Event.Began())), a.Times, cause})
			continue
		}
		lasted := model.Span(time.Duration(a.LastedMS) * time.Millisecond)
		if a.Unsure {
			lasted = "nobody knows"
		}
		out.Resolved = append(out.Resolved, resolved{Event: viewEvent(a.Event), Times: a.Times, Lasted: lasted, LikelyCause: cause})
	}
	for _, f := range r.Failures {
		if f.Fixed != nil {
			out.Resolved = append(out.Resolved, resolved{Event: viewEvent(f.Event), Times: f.Times, EndedBy: viewEventPtr(f.Fixed)})
			continue
		}
		out.Broken = append(out.Broken, breakage{viewEvent(f.Event), query.Plain.Reason(f.Reason, maxTitle), f.Times, f.Since, viewEventPtr(f.RolledBack)})
	}
	away := func(list []query.HandoffDetour, open *[]detour, note string) {
		for _, d := range list {
			if d.Until != nil {
				out.Resolved = append(out.Resolved, resolved{Event: viewEvent(d.Event), EndedBy: viewEventPtr(d.Until)})
				continue
			}
			v := detour{viewEvent(d.Event), d.From, note}
			if d.Stopped != nil {
				v.Note = fmt.Sprintf("Flux may be suspended there: %s, %s", d.Stopped.What, d.Stopped.Detail)
			}
			*open = append(*open, v)
		}
	}
	away(r.Rollbacks, &out.RolledBack, "")
	away(r.Hotfixes, &out.ByHand, "Flux puts its own version back unless git has this one")
	for _, i := range r.Overdue {
		out.Overdue = append(out.Overdue, viewOverdueThing(i))
	}
	for _, e := range r.Envs {
		if e.Changed == nil {
			out.Elsewhere[e.Env] = e.Total
			continue
		}
		v := arrivals{Env: e.Env, Deploys: e.Total, Failed: e.Failed, Rollbacks: e.Rollbacks, Services: []step{}}
		for _, s := range e.Changed {
			changes := viewShipped(s.Changes[:min(len(s.Changes), shiftChanges)])
			v.Services = append(v.Services, step{s.Service, s.Current, s.Next, s.Back, changes, s.Total - len(changes)})
		}
		v.Services = keep(v.Services, "new_versions in "+e.Env, out.LeftOut)
		for _, c := range e.SameVersion {
			v.SameVersion = append(v.SameVersion, redeploy{c.Services, viewEventPtr(&c.Deploy)})
		}
		v.SameVersion = keep(v.SameVersion, "deployed_without_a_new_version in "+e.Env, out.LeftOut)
		out.New = append(out.New, v)
	}
	out.NeedsALook = len(out.Firing) + len(out.Broken) + len(out.RolledBack) + len(out.ByHand) + len(out.Overdue)
	out.Firing = keep(out.Firing, "alerts_firing", out.LeftOut)
	out.Broken = keep(out.Broken, "broken", out.LeftOut)
	out.RolledBack = keep(out.RolledBack, "rolled_back", out.LeftOut)
	out.ByHand = keep(out.ByHand, "deployed_by_hand_past_flux", out.LeftOut)
	out.Overdue = keep(out.Overdue, "overdue", out.LeftOut)
	out.Resolved = keep(out.Resolved, "resolved", out.LeftOut)
	out.Others = keep(out.Others, "other_changes", out.LeftOut)
	if r.MoreOthers > 0 {
		out.LeftOut["other_changes"] += r.MoreOthers
	}
	return out
}

// keep cuts a list, and counts what is left out.
func keep[T any](list []T, name string, leftOut map[string]int) []T {
	if more := len(list) - shiftEntries; more > 0 {
		leftOut[name] = more
		return list[:shiftEntries]
	}
	return list
}

func viewShipped(changes []query.PendingChange) []shipped {
	out := []shipped{}
	for _, c := range changes {
		out = append(out, shipped{c.Number, shorten(c.Title), c.Actor, c.URL, c.Unsure, c.Migrations})
	}
	return out
}

func viewPromotion(r *query.PendingReport) promotion {
	out := promotion{Summary: r.Headline(), Services: []shipment{}, Same: r.Same, Unknown: slices.Concat(r.SameManifests, r.SameChart), OnlyInTo: r.OnlyInTo, Note: r.Unchecked()}
	for _, s := range r.Services {
		v := shipment{
			Service: s.Service, Current: s.Current, Next: s.Next, Age: r.Age(s),
			Changes: viewShipped(s.Changes), Remarks: r.Remarks(s), Compare: s.CompareURL,
		}
		out.Services = append(out.Services, v)
	}
	return out
}

func viewChanges(sets []query.Changeset) []change {
	out := make([]change, len(sets))
	for i, c := range sets {
		out[i] = change{
			Commit: c.Sha, Title: shorten(c.Title), Author: c.Author, Services: c.Services,
			Owners: c.Owners, Stages: []stage{},
		}
		if c.Build != nil {
			out[i].Build = &stage{Status: c.Build.Status, Time: c.Build.TS, URL: c.Build.URL}
		}
		for _, s := range c.Stages {
			out[i].Stages = append(out[i].Stages, stage{Env: s.Env, Status: s.Status, Time: s.TS, RolledBack: s.RolledBack, URL: s.URL})
		}
	}
	return out
}

// waitingFor keeps the changes that run in some lasting environment but not in env, unless
// something newer took their place there.
func waitingFor(env string, sets []query.Changeset, previews model.Previews) []query.Changeset {
	lasting := func(e string) bool { return !previews.Match(e) }
	var out []query.Changeset
	for _, c := range sets {
		if len(c.OnlyFor) > 0 && !slices.Contains(c.OnlyFor, env) {
			continue
		}
		if slices.ContainsFunc(c.Envs, lasting) && !slices.Contains(slices.Concat(c.Envs, c.Unchanged, c.Replaced), env) {
			out = append(out, c)
		}
	}
	return out
}
