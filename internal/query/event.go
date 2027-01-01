package query

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/store"
)

// EventReport is one event and, when it brought a version somewhere, what was
// there before and what came with it.
type EventReport struct {
	Event  model.Event `json:"event"`
	Reason string      `json:"reason,omitempty"` // why it failed, in the source's words

	// If Flux tried it more than once. The event's own time is that of the first attempt.
	Attempts    int        `json:"attempts,omitempty"`
	LastAttempt *time.Time `json:"last_attempt,omitempty"`
	LastReason  string     `json:"last_reason,omitempty"` // if it isn't the same as at first

	// The objects that a GitOps engine changed, such as "Deployment/shop/api configured".
	Changed []string `json:"changed,omitempty"`

	Cause *Cause `json:"cause,omitempty"` // of an alert, unless it has neither env nor service

	// Only for a deploy or rollback of a known service in a known env.
	Previous *model.Event    `json:"previous,omitempty"` // the last one that worked there before
	Later    *model.Event    `json:"later,omitempty"`    // after a failed one: the first that worked again
	Brought  *PendingService `json:"brought,omitempty"`  // from the previous version to this one
	Repaired *model.Event    `json:"repaired,omitempty"` // the first of the failures that it ended
}

// LaterVersion is the version that worked again, or "" when none has.
func (r *EventReport) LaterVersion() string {
	switch {
	case r.Later == nil:
		return ""
	case r.Later.Deployed != nil:
		return r.Later.Deployed.Version
	}
	return labelOf(*r.Later)
}

// Reason is what the source said about a failed event, or "" when it said nothing.
func Reason(e model.Event) string {
	if !e.Status.Broken() {
		return ""
	}
	var said struct {
		Message  any  `json:"message"`
		ExitCode *int `json:"exit_code"`
	}
	if json.Unmarshal([]byte(e.Payload), &said) != nil {
		return ""
	}
	if message, ok := said.Message.(string); ok && strings.TrimSpace(message) != "" {
		return strings.TrimSpace(message)
	}
	if said.ExitCode != nil {
		return fmt.Sprintf("It ended with exit code %d.", *said.ExitCode)
	}
	return ""
}

// changedObjects are the ones that a GitOps engine said it changed.
func changedObjects(e model.Event) []string {
	var said struct {
		Changes []string `json:"changes"`
	}
	_ = json.Unmarshal([]byte(e.Payload), &said) // others may use the word for something else
	return said.Changes
}

// AboutEvent reports on one event.
func AboutEvent(ctx context.Context, st *store.Store, tags *normalize.TagResolver, migrations *normalize.MigrationFiles, e model.Event) (*EventReport, error) {
	r := &EventReport{Event: e, Reason: Reason(e), Changed: changedObjects(e)}
	if a := e.Attempts(); a.Times > 1 {
		r.Attempts, r.LastAttempt, r.LastReason = a.Times, &a.Last, strings.TrimSpace(a.LastMessage)
	}
	var err error
	if e.Kind == model.KindAlert {
		r.Cause, err = AlertCause(ctx, st, tags, e)
		return r, err
	}
	if !e.Kind.Deploys() {
		return r, nil
	}
	if e.Env == "" || e.Service == "" {
		return r, r.nameDeploys(ctx, st, tags)
	}
	if r.Previous, err = previousSuccess(ctx, st, e); err != nil {
		return nil, err
	}
	if e.Status.Broken() {
		later, err := st.NextSuccess(ctx, e)
		if err != nil {
			return nil, err
		}
		if later != nil {
			r.Later = withoutBody(*later)
		}
	} else if e.Status == model.StatusSucceeded {
		if r.Repaired, err = repairedBy(ctx, st, e); err != nil {
			return nil, err
		}
	}
	if r.Brought, err = broughtBy(ctx, st, tags, migrations, e, r.Previous); err != nil {
		return nil, err
	}
	if err := r.nameDeploys(ctx, st, tags); err != nil {
		return nil, err
	}
	if r.Previous != nil {
		r.Previous = withoutBody(*r.Previous) // not sooner: it can hold the commits
	}
	return r, nil
}

func (r *EventReport) nameDeploys(ctx context.Context, st *store.Store, tags *normalize.TagResolver) error {
	if err := nameEach(ctx, st, tags, &r.Event, r.Previous, r.Later); err != nil {
		return err
	}
	if r.Event.Deployed == nil || !manifestsOnly(r.Event) {
		return nil
	}
	for _, ref := range madeOf(r.Event) {
		read, err := st.FilesRead(ctx, ref)
		if err != nil {
			return err
		}
		if !read { // it may have set another tag
			r.Event.Deployed.Version, r.Event.Deployed.Unknown = labelOf(r.Event), true
		}
	}
	return nil
}

// repairedBy finds the first of the failures since it last worked. An object can fail while
// others of its service are deployed.
func repairedBy(ctx context.Context, st *store.Store, e model.Event) (found *model.Event, err error) {
	before, _, err := st.ListEvents(ctx, store.Filter{
		Kinds: deployKinds, Envs: []string{e.Env}, Services: []string{e.Service}, Clusters: maybeOn(e.Cluster), Until: e.TS, Limit: recentDeploys,
	})
	if err != nil {
		return nil, fmt.Errorf("failures before: %w", err)
	}
	for _, d := range before {
		switch {
		case d.ID == e.ID || !store.Follows(e, d):
		case d.Status.Broken():
			found = withoutBody(d)
		case d.Status == model.StatusSucceeded:
			return found, nil
		}
	}
	return found, nil
}

// recentDeploys are more than there are of one service between a failure and its repair.
const recentDeploys = 200

// previousSuccess finds the last deploy that worked where e went before it.
func previousSuccess(ctx context.Context, st *store.Store, e model.Event) (*model.Event, error) {
	f := store.Filter{
		Kinds:    deployKinds,
		Statuses: []string{string(model.StatusSucceeded)},
		Envs:     []string{e.Env}, Services: []string{e.Service},
		Until: e.TS, Limit: 2, // one of them may be e
	}
	f.Clusters = maybeOn(e.Cluster)
	found, _, err := st.ListEvents(ctx, f)
	if err != nil {
		return nil, fmt.Errorf("earlier deploys: %w", err)
	}
	for _, d := range found {
		if d.ID != e.ID {
			return &d, nil
		}
	}
	return nil, nil
}

// broughtBy lists what a deploy changed compared with the one before it.
func broughtBy(ctx context.Context, st *store.Store, tags *normalize.TagResolver, migrations *normalize.MigrationFiles, e model.Event, previous *model.Event) (*PendingService, error) {
	p := pending{ctx: ctx, st: st, tags: tags, in: PendingInput{From: e.Env, To: e.Env, Migrations: migrations}, deployed: set{}, few: true}
	// Unscoped, because telling services of one repo apart needs all of them.
	neighbours, err := st.LatestSucceededDeploys(ctx, []string{e.Env}, e.TS, store.AggScope{})
	if err != nil {
		return nil, err
	}
	for _, d := range neighbours {
		p.deployed.add(d.Service)
	}
	of := []model.Event{e}
	if previous != nil {
		of = append(of, *previous)
	}
	if err := p.loadCommits(of); err != nil {
		return nil, err
	}
	var current model.Event
	if previous != nil {
		current = *previous
	}
	to, from, err := p.commitsOf(e, current, previous != nil)
	if err != nil {
		return nil, err
	}
	if previous != nil {
		if p.sameVersion(e, current, to, from) {
			return &PendingService{
				Service: e.Service, Repo: to.repo, Current: p.versionFrom(current, from), Next: p.versionFrom(e, to),
				Changes: []PendingChange{}, Complete: true, Alerts: []model.Event{}, FailedBuilds: failedBuilds(to.events),
				Notes: []string{"the same version had worked there before"},
			}, nil
		}
	}
	s, err := p.step(e, to, current, from, previous != nil)
	return &s, err
}
