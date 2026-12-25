package query

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/store"
)

// EventReport is one event and, when it brought a version somewhere, what was
// there before and what came with it.
type EventReport struct {
	Event  model.Event `json:"event"`
	Reason string      `json:"reason,omitempty"` // why it failed, in the source's words

	// Only for a deploy or rollback of a known service in a known env.
	Previous *model.Event    `json:"previous,omitempty"` // the last one that worked there before
	Later    *model.Event    `json:"later,omitempty"`    // after a failed one: the first that worked again
	Brought  *PendingService `json:"brought,omitempty"`  // from the previous version to this one
}

// LaterVersion is the version that worked again, or "" when none has.
func (r *EventReport) LaterVersion() string {
	if r.Later == nil {
		return ""
	}
	return versionOf(*r.Later)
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

// AboutEvent reports on one event.
func AboutEvent(ctx context.Context, st *store.Store, tags *normalize.TagResolver, e model.Event) (*EventReport, error) {
	r := &EventReport{Event: e, Reason: Reason(e)}
	if !changesVersion(e) || e.Env == "" || e.Service == "" {
		return r, nil
	}
	var err error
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
	}
	r.Brought, err = broughtBy(ctx, st, tags, e, r.Previous)
	return r, err
}

// previousSuccess finds the last deploy that worked where e went before it.
func previousSuccess(ctx context.Context, st *store.Store, e model.Event) (*model.Event, error) {
	f := store.Filter{
		Kinds:    []string{string(model.KindDeploy), string(model.KindRollback)},
		Statuses: []string{string(model.StatusSucceeded)},
		Envs:     []string{e.Env}, Services: []string{e.Service},
		Until: e.TS, Limit: 2, // one of them may be e
	}
	if e.Cluster != "" {
		f.Clusters = []string{e.Cluster}
	}
	found, _, err := st.ListEvents(ctx, f)
	if err != nil {
		return nil, fmt.Errorf("earlier deploys: %w", err)
	}
	for _, d := range found {
		if d.ID != e.ID {
			return withoutBody(d), nil
		}
	}
	return nil, nil
}

// broughtBy lists what a deploy changed compared with the one before it.
func broughtBy(ctx context.Context, st *store.Store, tags *normalize.TagResolver, e model.Event, previous *model.Event) (*PendingService, error) {
	p := pending{ctx: ctx, st: st, tags: tags, in: PendingInput{From: e.Env, To: e.Env}, deployed: set{}}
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
	to, err := p.commitOf(e)
	if err != nil {
		return nil, err
	}
	var current model.Event
	var from commit
	if previous != nil {
		current = *previous
		if from, err = p.commitOf(current); err != nil {
			return nil, err
		}
		if same, _ := p.img.same(e, current); same || refsMatch(from.sha, to.sha) {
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
