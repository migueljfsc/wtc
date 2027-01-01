package query

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/store"
)

// NameDeploys fills in what the deploys and rollbacks among the events brought.
func NameDeploys(ctx context.Context, st *store.Store, tags *normalize.TagResolver, events []model.Event) error {
	var deploys []model.Event
	for _, e := range events {
		if e.Kind.Deploys() {
			deploys = append(deploys, e)
		}
	}
	if len(deploys) == 0 {
		return nil
	}
	before, err := st.DeploysBefore(ctx, deploys)
	if err != nil {
		return err
	}
	p := pending{ctx: ctx, st: st, tags: tags, deployed: set{}, few: true}
	if err := p.loadCommits(slices.AppendSeq(deploys, maps.Values(before))); err != nil {
		return err
	}
	for i := range events {
		if e := &events[i]; e.Kind.Deploys() {
			previous, there := before[e.ID]
			if e.Deployed, err = p.brought(*e, previous, there); err != nil {
				return err
			}
		}
	}
	return nil
}

// nameEach is NameDeploys for events that aren't in a list, some of which can be nil.
func nameEach(ctx context.Context, st *store.Store, tags *normalize.TagResolver, events ...*model.Event) error {
	events = slices.DeleteFunc(events, func(e *model.Event) bool { return e == nil })
	list := make([]model.Event, len(events))
	for i, e := range events {
		list[i] = *e
	}
	if err := NameDeploys(ctx, st, tags, list); err != nil {
		return err
	}
	for i, e := range events {
		e.Deployed = list[i].Deployed
	}
	return nil
}

// brought names the version of a deploy, and the newest change in it that wasn't there
// before. With the same image as before, that is one to the manifests or the chart.
func (p *pending) brought(e, previous model.Event, there bool) (*model.Deployed, error) {
	to, err := p.commitOf(e)
	if err != nil {
		return nil, err
	}
	d := &model.Deployed{Version: p.versionFrom(e, to), Ref: to.sha}
	if d.Version == "" {
		return nil, nil
	}
	if !titledByTool(e) {
		return d, nil
	}
	var from commit
	if there {
		if from, err = p.commitOf(previous); err != nil {
			return nil, err
		}
	}
	var commits []string
	if !there || !p.sameVersion(e, previous, to, from) {
		commits = append(commits, p.released(to.sha, from.sha), to.sha)
	}
	if manifestsOnly(e) {
		for _, ref := range madeOf(e) {
			if !there || !slices.ContainsFunc(madeOf(previous), func(r string) bool { return refsMatch(r, ref) }) {
				commits = append(commits, ref)
			}
		}
	}
	for _, sha := range commits {
		if sha == "" {
			continue
		}
		events, err := p.eventsOf(sha)
		if err != nil {
			return nil, err
		}
		d.Unknown = true
		if c := changeOf(events); c != nil {
			d.Ref, d.Number, d.Title, d.Author, d.URL, d.Unknown = c.Ref, c.Number, c.Title, c.Actor, c.URL, false
			break
		}
	}
	return d, nil
}

// released returns the newest change in a version whose own commit is none, "" if nobody has
// told of one since the version before it.
func (p *pending) released(sha, since string) string {
	at := p.beneath(sha)
	for range releasedSteps {
		if at == "" || refsMatch(at, since) {
			break
		}
		next := p.beneath(at)
		if next == "" {
			return at
		}
		at = next
	}
	return ""
}

// sameVersion reports whether a deploy runs what the one before it did, as far as anyone
// can tell from their images or commits.
func (p *pending) sameVersion(e, previous model.Event, to, from commit) bool {
	return p.img.again(e, previous) && !otherChartCommit(e, previous) || refsMatch(from.sha, to.sha) && !otherChart(e, previous)
}

// changeOf is what is known of a commit: its pull request or, failing that, its push.
func changeOf(events []model.Event) *PendingChange {
	var push *PendingChange
	for _, e := range events {
		if e.Kind != model.KindMerge && e.Kind != model.KindPush {
			continue
		}
		c := changeFrom(e, false)
		if e.Kind == model.KindMerge {
			return &c
		}
		push = &c
	}
	return push
}

// titledByTool reports whether the title of a deploy is only what a tool calls it, and no
// more than its version says. Others were written by somebody, or say how it came to it.
func titledByTool(e model.Event) bool {
	switch e.Source {
	case model.SourceFlux:
		return !slices.ContainsFunc([]string{model.AlreadyRunning, model.PutBack, model.Undone}, func(end string) bool { return strings.HasSuffix(e.Title, end) })
	case model.SourceArgoCD, model.SourceGitHub:
		return true
	case model.SourceHelm, model.SourceKubectl:
		return strings.HasPrefix(e.Title, string(e.Source)+" ") // the command
	}
	return false
}
