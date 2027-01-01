package github

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/migueljfsc/wtc/internal/ingest/poll"
	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/store"
)

// A deployment is what GitHub makes of a job with an environment, or of a tool that says
// so through the API. Most are no deploys: see normalize.Engine.Deploys.

type restDeployment struct {
	ID          int64     `json:"id"`
	SHA         string    `json:"sha"`
	Ref         string    `json:"ref"` // branch, git tag or commit
	Task        string    `json:"task"`
	Environment string    `json:"environment"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"` // moves with every status
	Creator     restUser  `json:"creator"`
}

type restDeploymentStatus struct {
	State          string    `json:"state"`
	CreatedAt      time.Time `json:"created_at"`
	LogURL         string    `json:"log_url"`
	TargetURL      string    `json:"target_url"`
	EnvironmentURL string    `json:"environment_url"`
}

// errorState is how a job ends that was cancelled, or whose approval was refused.
const errorState = "error"

// MayNotHaveBegun reports whether a deployment that failed may only have waited. A webhook
// doesn't say what came before the error.
func MayNotHaveBegun(f normalize.Facts) bool {
	return f.Environment != "" && f.Reason == errorState && f.Workflow != ""
}

const deploymentKeys = "gh:deployment:"

func deploymentKey(repo string, id int64) string {
	return fmt.Sprintf("%s%s:%d", deploymentKeys, repo, id)
}

// normalizeDeployment makes a deploy of a deployment and its statuses, newest first. It
// returns nil for one that hasn't begun, or never did. over is false as long as its
// statuses can say more.
func normalizeDeployment(repo string, d restDeployment, statuses []restDeploymentStatus, workflow string, now time.Time) (ef *normalize.EventFacts, over bool) {
	if len(statuses) == 0 {
		return nil, false
	}
	// One that was replaced is inactive, but it did work.
	statuses = slices.DeleteFunc(slices.Clone(statuses), func(s restDeploymentStatus) bool { return s.State == "inactive" })
	if len(statuses) == 0 {
		return nil, true // GitHub deletes them after 90 days
	}
	last := statuses[0]
	began := slices.IndexFunc(statuses, func(s restDeploymentStatus) bool { return s.State == "in_progress" })
	var status model.Status
	switch last.State {
	case "in_progress":
		status = model.StatusStarted
	case "success":
		status = model.StatusSucceeded
	case "failure":
		status = model.StatusFailed
	case errorState:
		if began < 0 && len(statuses) > 1 {
			return nil, true // it only waited
		}
		status = model.StatusFailed
	default: // waiting, queued, pending
		return nil, false
	}
	over = status != model.StatusStarted

	ev := &model.Event{
		ID:         model.NewID(),
		TS:         last.CreatedAt.UTC(),
		IngestedAt: now.UTC(),
		Source:     model.SourceGitHub,
		Kind:       model.KindDeploy,
		Status:     status,
		Actor:      d.Creator.Login,
		Ref:        d.SHA,
		Title:      cmp.Or(d.Task, "deploy") + " to " + d.Environment,
		URL:        cmp.Or(last.LogURL, last.TargetURL, last.EnvironmentURL),
		DedupKey:   deploymentKey(repo, d.ID),
	}
	if over && began > 0 {
		took := last.CreatedAt.Sub(statuses[began].CreatedAt).Milliseconds()
		ev.DurationMS = &took
	}
	facts := deploymentFacts(repo, d, workflow)
	facts.Reason = last.State
	return &normalize.EventFacts{Event: ev, Facts: facts}, over
}

func deploymentFacts(repo string, d restDeployment, workflow string) normalize.Facts {
	return normalize.Facts{
		Source:      "github",
		Repo:        repo,
		Branch:      d.Ref,
		Event:       "deployment",
		Workflow:    workflow,
		Actor:       d.Creator.Login,
		Environment: d.Environment,
		// It doesn't say which files the commit changed.
		PathsTruncated: true,
	}
}

// deployments is what the poller knows of those of a repo, besides the ledger.
type deployments struct {
	rules *normalize.Engine
	open  map[int64]openDeployment
	over  map[int64]time.Time // those that are done with, and when they last changed
}

// openDeployment goes on, or waits to begin.
type openDeployment struct {
	created time.Time
	etag    string // of its statuses
}

// pollDeployments reads what was deployed to the environments that a rule names. Without
// such a rule it asks nothing.
func (p *Poller) pollDeployments(ctx context.Context, repo string) error {
	rules := p.Engine.Load()
	named := rules.Environments(repo)
	if len(named) == 0 {
		delete(p.deployments, repo)
		return nil
	}
	known := p.deployments[repo]
	if known == nil || known.rules != rules {
		open, err := p.startedDeployments(ctx, repo)
		if err != nil {
			return err
		}
		if known != nil {
			maps.Copy(open, known.open)
		}
		known = &deployments{rules: rules, open: open, over: map[int64]time.Time{}}
		if p.deployments == nil {
			p.deployments = map[string]*deployments{}
		}
		p.deployments[repo] = known
		p.Forget(repo, "deployments")
	}
	if err := p.refreshDeployments(ctx, repo, known); err != nil {
		return err
	}

	// An environment that wasn't named before has its own past to read.
	names := fnv.New32a()
	_, _ = names.Write([]byte(strings.ToLower(strings.Join(named, "\n"))))
	watermark := fmt.Sprintf("deployments:%08x", names.Sum32())
	return p.Resource(ctx, repo, "deployments", watermark, func(ctx context.Context, q poll.Query) (poll.Page, error) {
		a, err := p.client.ListDeployments(ctx, repo, q.Page, q.ETag)
		if err != nil || a.Unchanged {
			return poll.Page{Answer: a}, err
		}
		var list []restDeployment
		if err := json.Unmarshal(a.Body, &list); err != nil {
			return poll.Page{}, fmt.Errorf("decode deployments: %w", err)
		}
		maps.DeleteFunc(known.over, func(_ int64, at time.Time) bool { return at.Before(q.Since) })
		// Last created first.
		out := poll.Page{Answer: a, More: len(list) >= poll.PerPage && !list[len(list)-1].CreatedAt.Before(q.Since)}
		for _, d := range list {
			_, open := known.open[d.ID]
			if _, over := known.over[d.ID]; over {
				known.over[d.ID] = d.UpdatedAt
				continue
			}
			if open || d.UpdatedAt.Before(q.Since) || !rules.CouldDeploy(deploymentFacts(repo, d, "")) {
				continue
			}
			a, err := p.client.ListDeploymentStatuses(ctx, repo, d.ID, "")
			if poll.NotFound(err) {
				continue // deleted since
			}
			if err != nil {
				return poll.Page{}, err
			}
			ts, err := p.storeDeployment(ctx, repo, d, a, known)
			if err != nil {
				return poll.Page{}, err
			}
			if !ts.IsZero() {
				out.Stored = append(out.Stored, ts)
			}
		}
		return out, nil
	})
}

// startedDeployments finds those in the ledger that haven't ended.
func (p *Poller) startedDeployments(ctx context.Context, repo string) (map[int64]openDeployment, error) {
	started, _, err := p.Store.ListEvents(ctx, store.Filter{
		Sources:  []string{string(model.SourceGitHub)},
		Repos:    []string{repo},
		Kinds:    []string{string(model.KindDeploy)},
		Statuses: []string{string(model.StatusStarted)},
		Since:    time.Now().Add(-openRunMaxAge),
		Limit:    maxOpenRuns,
	})
	if err != nil {
		return nil, err
	}
	open := map[int64]openDeployment{}
	for _, ev := range started {
		if id, err := strconv.ParseInt(strings.TrimPrefix(ev.DedupKey, deploymentKeys+repo+":"), 10, 64); err == nil {
			open[id] = openDeployment{created: ev.TS}
		}
	}
	return open, nil
}

// refreshDeployments looks up those that haven't ended, which the list may not reach. One
// can wait for an approval while many others go on.
func (p *Poller) refreshDeployments(ctx context.Context, repo string, known *deployments) error {
	for _, id := range slices.Sorted(maps.Keys(known.open)) {
		was := known.open[id]
		if time.Since(was.created) > openRunMaxAge {
			delete(known.open, id)
			continue
		}
		statuses, err := p.client.ListDeploymentStatuses(ctx, repo, id, was.etag)
		if err == nil && statuses.Unchanged {
			continue
		}
		var a poll.Answer
		if err == nil {
			a, err = p.client.GetDeployment(ctx, repo, id)
		}
		if poll.NotFound(err) {
			delete(known.open, id) // deleted; its outcome is gone
			continue
		}
		if err != nil {
			return err
		}
		var d restDeployment
		if err := json.Unmarshal(a.Body, &d); err != nil {
			return fmt.Errorf("decode deployment: %w", err)
		}
		if _, err := p.storeDeployment(ctx, repo, d, statuses, known); err != nil {
			return err
		}
	}
	return nil
}

// actionsRun finds the workflow run in the address of its log.
var actionsRun = regexp.MustCompile(`/actions/runs/(\d+)`)

// storeDeployment stores the deploy that a deployment is by its statuses, and returns its
// time. That is zero if it is none, or hasn't begun.
func (p *Poller) storeDeployment(ctx context.Context, repo string, d restDeployment, a poll.Answer, known *deployments) (ts time.Time, err error) {
	var statuses []restDeploymentStatus
	if err := json.Unmarshal(a.Body, &statuses); err != nil {
		return ts, fmt.Errorf("decode deployment statuses: %w", err)
	}
	ef, over := normalizeDeployment(repo, d, statuses, "", time.Now())
	if ef != nil {
		if ef.Facts.Workflow, err = p.workflowOf(ctx, repo, statuses[0]); err != nil {
			return ts, err
		}
		if known.rules.Deploys(ef.Facts) {
			if err := p.Ingest(ctx, *ef); err != nil {
				return ts, err
			}
			ts = ef.Event.TS
		} else {
			over = true
		}
	}
	delete(known.open, d.ID)
	if over {
		known.over[d.ID] = d.UpdatedAt
	} else {
		known.open[d.ID] = openDeployment{created: d.CreatedAt, etag: a.ETag}
	}
	return ts, nil
}

// workflowOf names the workflow that a deployment belongs to, "" if it belongs to none.
func (p *Poller) workflowOf(ctx context.Context, repo string, s restDeploymentStatus) (string, error) {
	m := actionsRun.FindStringSubmatch(s.LogURL)
	if m == nil {
		return "", nil
	}
	a, err := p.client.GetWorkflowRun(ctx, repo, m[1])
	if poll.NotFound(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var run restWorkflowRun
	if err := json.Unmarshal(a.Body, &run); err != nil {
		return "", fmt.Errorf("decode run: %w", err)
	}
	return run.Name, nil
}
