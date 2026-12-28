package query

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store"
)

// HandoffReport is the digest for `wtc handoff` (SPEC §6).
type HandoffReport struct {
	Since         time.Time           `json:"since"`
	DeploysByEnv  map[string]EnvStats `json:"deploys_by_env"`
	Previews      EnvStats            `json:"previews"`                // deploys to all previews, which count nowhere else
	Failures      []model.Event       `json:"failures,omitempty"`      // failed deploys and rollbacks in window
	StillFailing  []model.Event       `json:"still_failing,omitempty"` // deploys and migrations that failed before it, were tried again in it, and nothing followed
	InfraChanges  int                 `json:"infra_changes"`
	SchemaChanges int                 `json:"schema_changes"`
	Rollbacks     int                 `json:"rollbacks"`
	Removals      int                 `json:"removals"`
	Unmapped      int                 `json:"unmapped"`
	TopActors     []ActorCount        `json:"top_actors,omitempty"`
	NewServices   []string            `json:"new_services,omitempty"` // first ever seen inside the window
}

// EnvStats counts one env's deploys.
type EnvStats struct {
	Total  int `json:"total"`
	Failed int `json:"failed"`
}

func (s *EnvStats) add(deploy model.Event) {
	s.Total++
	if deploy.Status == model.StatusFailed {
		s.Failed++
	}
}

// ActorCount is one leaderboard entry.
type ActorCount struct {
	Actor string `json:"actor"`
	Count int    `json:"count"`
}

// handoffTopActors is how many of the busiest people a handoff names.
const handoffTopActors = 5

// Handoff aggregates the window's activity.
func Handoff(ctx context.Context, st *store.Store, since time.Time, previews model.Previews) (*HandoffReport, error) {
	all, err := st.EventsInWindow(ctx, since, time.Time{}, nil)
	if err != nil {
		return nil, err
	}

	r := &HandoffReport{Since: since.UTC(), DeploysByEnv: map[string]EnvStats{}}
	actorCounts := map[string]int{}
	for _, ev := range slices.Backward(all) { // newest failures first
		if ev.Actor != "" {
			actorCounts[ev.Actor]++
		}
		if ev.Env == "" && !slices.Contains(model.NoEnvKinds, ev.Kind) {
			r.Unmapped++
		}
		if ev.WasThere() {
			continue
		}
		if previews.Match(ev.Env) {
			if ev.Kind == model.KindDeploy {
				r.Previews.add(ev)
			}
			continue
		}
		switch ev.Kind {
		case model.KindDeploy:
			s := r.DeploysByEnv[ev.Env]
			s.add(ev)
			if ev.Status == model.StatusFailed {
				r.Failures = append(r.Failures, ev)
			}
			r.DeploysByEnv[ev.Env] = s
		case model.KindInfraChange:
			r.InfraChanges++
		case model.KindSchemaChange:
			r.SchemaChanges++
		case model.KindRollback:
			r.Rollbacks++
			if ev.Status == model.StatusFailed {
				r.Failures = append(r.Failures, ev)
			}
		case model.KindRemoval:
			r.Removals++
		}
	}

	retried, err := st.RetriedSince(ctx, since)
	if err != nil {
		return nil, err
	}
	for _, ev := range retried {
		if previews.Match(ev.Env) {
			continue
		}
		replaced, err := deployedSince(ctx, st, ev, ev.Attempts().Last)
		if err != nil {
			return nil, err
		}
		if !replaced {
			r.StillFailing = append(r.StillFailing, *withoutBody(ev))
		}
	}

	for actor, n := range actorCounts {
		r.TopActors = append(r.TopActors, ActorCount{Actor: actor, Count: n})
	}
	slices.SortFunc(r.TopActors, func(a, b ActorCount) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Actor, b.Actor))
	})
	r.TopActors = r.TopActors[:min(len(r.TopActors), handoffTopActors)]

	newSvcs, err := st.ServicesFirstSeenSince(ctx, since)
	if err != nil {
		return nil, err
	}
	r.NewServices = newSvcs
	return r, nil
}

// deployedSince reports whether anything happened to a deploy's service in its place after
// a moment. After a migration, that is another one, or the end of the service.
func deployedSince(ctx context.Context, st *store.Store, deploy model.Event, last time.Time) (bool, error) {
	if deploy.Env == "" || deploy.Service == "" {
		return false, nil
	}
	f := store.Filter{
		Kinds: append([]string{string(model.KindRemoval)}, deployKinds...),
		Envs:  []string{deploy.Env}, Services: []string{deploy.Service},
		Since: last.Add(time.Millisecond), Limit: 1,
	}
	if deploy.Kind == model.KindSchemaChange {
		f.Kinds = []string{string(deploy.Kind), string(model.KindRemoval)}
	}
	if deploy.Cluster != "" {
		f.Clusters = []string{deploy.Cluster}
	}
	later, _, err := st.ListEvents(ctx, f)
	return len(later) > 0, err
}

// SlackText renders the digest as Slack mrkdwn (which is not CommonMark:
// *bold*, no headers, `-` bullets render fine). Kept structurally parallel
// to Markdown so the two don't drift.
func (r *HandoffReport) SlackText() string {
	var b strings.Builder
	fmt.Fprintf(&b, "*Change handoff — since %s*\n", r.Since.Local().Format("2006-01-02 15:04"))

	fmt.Fprintf(&b, "\n*Deploys*\n")
	if len(r.DeploysByEnv) == 0 {
		b.WriteString("_no deploys in window_\n")
	}
	for _, env := range sortedEnvs(r.DeploysByEnv) {
		s := r.DeploysByEnv[env]
		name := env
		if name == "" {
			name = "(unmapped)"
		}
		warn := ""
		if s.Failed > 0 {
			warn = " :warning:"
		}
		fmt.Fprintf(&b, "• *%s*: %d deploys, %d failed%s\n", name, s.Total, s.Failed, warn)
	}
	if r.Previews.Total > 0 {
		fmt.Fprintf(&b, "_%d deploys to previews, %d failed_\n", r.Previews.Total, r.Previews.Failed)
	}
	if len(r.Failures) > 0 {
		b.WriteString("\n*Failures*\n")
		for _, ev := range r.Failures {
			fmt.Fprintf(&b, "• [%s] %s\n", ev.Env, ev.Title)
		}
	}
	if len(r.StillFailing) > 0 {
		b.WriteString("\n*Still failing*\n")
		for _, ev := range r.StillFailing {
			fmt.Fprintf(&b, "• [%s] %s\n", ev.Env, ev.Title)
		}
	}
	fmt.Fprintf(&b, "\n_infra %d · schema %d · rollbacks %d · removals %d · unmapped %d_\n", r.InfraChanges, r.SchemaChanges, r.Rollbacks, r.Removals, r.Unmapped)
	if len(r.TopActors) > 0 {
		var parts []string
		for _, a := range r.TopActors {
			parts = append(parts, fmt.Sprintf("%s (%d)", a.Actor, a.Count))
		}
		fmt.Fprintf(&b, "*Top actors:* %s\n", strings.Join(parts, ", "))
	}
	if len(r.NewServices) > 0 {
		fmt.Fprintf(&b, "*First-seen:* %s\n", strings.Join(r.NewServices, ", "))
	}
	return b.String()
}

func sortedEnvs(m map[string]EnvStats) []string {
	return slices.Sorted(maps.Keys(m))
}

// Markdown renders the digest for terminals.
func (r *HandoffReport) Markdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Change handoff — since %s\n\n", r.Since.Local().Format("2006-01-02 15:04"))

	fmt.Fprintf(&b, "## Deploys\n\n")
	if len(r.DeploysByEnv) == 0 {
		b.WriteString("no deploys in window\n")
	}
	for _, env := range sortedEnvs(r.DeploysByEnv) {
		s := r.DeploysByEnv[env]
		name := env
		if name == "" {
			name = "(unmapped)"
		}
		fmt.Fprintf(&b, "- **%s**: %d deploys, %d failed\n", name, s.Total, s.Failed)
	}
	if r.Previews.Total > 0 {
		fmt.Fprintf(&b, "\n%d deploys to previews, %d failed\n", r.Previews.Total, r.Previews.Failed)
	}
	if len(r.Failures) > 0 {
		fmt.Fprintf(&b, "\n### Failures\n\n")
		for _, ev := range r.Failures {
			fmt.Fprintf(&b, "- [%s] %s (%s)\n", ev.Env, ev.Title, ev.TS.Local().Format("Jan 2 15:04"))
		}
	}

	if len(r.StillFailing) > 0 {
		fmt.Fprintf(&b, "\n### Still failing\n\n")
		for _, ev := range r.StillFailing {
			fmt.Fprintf(&b, "- [%s] %s (since %s)\n", ev.Env, ev.Title, ev.TS.Local().Format("Jan 2 15:04"))
		}
	}

	fmt.Fprintf(&b, "\n## Other changes\n\n- infra changes: %d\n- schema changes: %d\n- rollbacks: %d\n- removals: %d\n- unmapped events: %d\n",
		r.InfraChanges, r.SchemaChanges, r.Rollbacks, r.Removals, r.Unmapped)

	if len(r.TopActors) > 0 {
		fmt.Fprintf(&b, "\n## Top actors\n\n")
		for _, a := range r.TopActors {
			fmt.Fprintf(&b, "- %s (%d)\n", a.Actor, a.Count)
		}
	}
	if len(r.NewServices) > 0 {
		fmt.Fprintf(&b, "\n## First-seen services\n\n")
		for _, s := range r.NewServices {
			fmt.Fprintf(&b, "- %s\n", s)
		}
	}
	return b.String()
}
