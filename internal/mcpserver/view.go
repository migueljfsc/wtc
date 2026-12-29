package mcpserver

import (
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
	// Applied from the same commit or chart in both, which can still hold another image for each.
	Unsure []string `json:"same_commit_or_chart_but_images_unknown,omitempty"`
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
	What    string `json:"what"`
	Detail  string `json:"detail"`
	Note    string `json:"note,omitempty"`
	Commit  string `json:"commit,omitempty"`
	URL     string `json:"url,omitempty"`
}

type changeList struct {
	Changes []change `json:"changes"`
	More    bool     `json:"more,omitempty"`
}

type change struct {
	Commit   string   `json:"commit"`
	Title    string   `json:"title"`
	Services []string `json:"services"`
	Owners   []string `json:"owners,omitempty"`
	Actors   []string `json:"actors,omitempty"`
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
		out.Items = append(out.Items, overdueThing{query.OverdueTitle(i.Check), i.Subject, shorten(i.What), i.Detail, i.Note, i.Ref, i.URL})
	}
	return out
}

func viewPromotion(r *query.PendingReport) promotion {
	out := promotion{Summary: r.Headline(), Services: []shipment{}, Same: r.Same, Unknown: slices.Concat(r.SameCommit, r.SameChart), OnlyInTo: r.OnlyInTo, Note: r.Unchecked()}
	for _, s := range r.Services {
		v := shipment{
			Service: s.Service, Current: s.Current, Next: s.Next, Age: r.Age(s),
			Changes: []shipped{}, Remarks: r.Remarks(s), Compare: s.CompareURL,
		}
		for _, c := range s.Changes {
			v.Changes = append(v.Changes, shipped{c.Number, shorten(c.Title), c.Actor, c.URL, c.Unsure, c.Migrations})
		}
		out.Services = append(out.Services, v)
	}
	return out
}

func viewChanges(sets []query.Changeset) []change {
	out := make([]change, len(sets))
	for i, c := range sets {
		out[i] = change{
			Commit: c.Sha, Title: shorten(c.Title), Services: c.Services,
			Owners: c.Owners, Actors: c.Actors, Stages: []stage{},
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

// waitingFor keeps the changes that run in some lasting environment but not in
// env, unless a newer change to the same services got there first.
func waitingFor(env string, sets []query.Changeset, previews model.Previews) []query.Changeset {
	lasting := func(e string) bool { return !previews.Match(e) }
	replaced := func(c query.Changeset) bool {
		return len(c.Services) > 0 && !slices.ContainsFunc(c.Services, func(svc string) bool {
			return !slices.ContainsFunc(sets, func(o query.Changeset) bool {
				return o.FirstTS.After(c.FirstTS) && slices.Contains(o.Services, svc) && slices.Contains(o.Envs, env)
			})
		})
	}
	var out []query.Changeset
	for _, c := range sets {
		if slices.ContainsFunc(c.Envs, lasting) && !slices.Contains(c.Envs, env) && !slices.Contains(c.Unchanged, env) && !replaced(c) {
			out = append(out, c)
		}
	}
	return out
}
