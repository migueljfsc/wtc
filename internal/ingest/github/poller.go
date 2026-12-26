package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"time"

	"github.com/migueljfsc/wtc/internal/ingest/enrich"
	"github.com/migueljfsc/wtc/internal/ingest/poll"
	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/store"
)

const (
	// maxRunPages is how far GitHub pages one `created` search: 1000 runs.
	maxRunPages = 10

	// openRunMaxAge is how long an unfinished run is looked up again. GitHub ends
	// a run after 35 days, waiting for approvals included.
	openRunMaxAge = 35 * 24 * time.Hour
	// maxOpenRuns bounds those lookups per repo and sweep, one request each.
	maxOpenRuns = 50
)

// Poller periodically pulls workflow runs, merged PRs, and default-branch
// commits for the configured repos and feeds them through the normalization
// pipeline. Idempotent by dedup_key, so it doubles as the webhook-loss
// sweeper and can run alongside webhooks.
type Poller struct {
	poll.Poller
	client *Client
	repos  []string
	exact  []string         // scope entries without globs
	globs  []*regexp.Regexp // compiled glob entries, rules dialect
}

// NewPoller wires a poller; captureDir "" disables capture. The engine is a
// holder so a live rule edit re-routes poller events too. repos entries
// may be globs (validated at config load) — resolved against discovery
// every sweep. backfill bounds the first poll of an unwatermarked repo;
// <= 0 uses the 24h default.
func NewPoller(client *Client, st *store.Store, engine *normalize.EngineHolder, repos []string, interval, backfill time.Duration, captureDir string, log *slog.Logger) *Poller {
	if log == nil {
		log = slog.Default()
	}
	exact, globs := normalize.SplitScope(repos)
	return &Poller{
		Poller: poll.Poller{
			Source: string(model.SourceGitHub), Store: st, Engine: engine,
			Interval: interval, Backfill: backfill, CaptureDir: captureDir, Log: log,
		},
		client: client,
		repos:  repos,
		exact:  exact,
		globs:  globs,
	}
}

// Run polls until ctx is cancelled. The first sweep starts immediately.
func (p *Poller) Run(ctx context.Context) {
	scope := "auto-discover (all accessible)"
	if len(p.repos) > 0 {
		scope = fmt.Sprintf("%v", p.repos)
	}
	p.Log.Info("github poller starting", "repos", scope, "interval", p.Interval)
	p.Poller.Run(ctx, p.Sweep)
}

// Sweep polls every (repo, resource) pair once. Failures are logged and
// skipped — the watermark only advances on success, so nothing is lost. When
// no repos are configured, or entries carry globs, the accessible set
// is (re)discovered each sweep, so repos added to/removed from the token —
// or newly created ones matching a pattern — are picked up automatically.
func (p *Poller) Sweep(ctx context.Context) {
	repos, failed := p.resolveScope(ctx)
	for _, repo := range repos {
		for _, res := range []struct {
			name string
			read func(context.Context, string) error
		}{
			{"runs", p.pollRuns},
			{"open runs", p.refreshOpenRuns},
			{"prs", p.pollPRs},
			{"commits", p.pollCommits},
		} {
			if err := res.read(ctx, repo); err != nil {
				if ctx.Err() != nil {
					return
				}
				p.Log.Error("poll failed", "repo", repo, "resource", res.name, "error", err)
				failed = append(failed, poll.Failure{Repo: repo, Err: err})
			}
		}
	}
	p.Status.Swept(p.Source, p.Interval, failed, time.Now())
}

// resolveScope returns the repos of this sweep, and what failed in finding them.
func (p *Poller) resolveScope(ctx context.Context) (repos []string, failed []poll.Failure) {
	if len(p.repos) > 0 && len(p.globs) == 0 {
		return p.exact, nil
	}
	discovered, err := p.client.ListAccessibleRepos(ctx)
	switch {
	case err != nil:
		if ctx.Err() != nil {
			return nil, nil
		}
		p.Log.Error("github repo discovery failed", "error", err)
		return p.exact, []poll.Failure{{Repo: "finding the repos", Err: err}} // the exact ones are still pollable
	case len(p.repos) == 0:
		p.Log.Info("github poller discovered repos", "count", len(discovered))
		return discovered, nil
	default:
		repos = normalize.ResolveScope(p.exact, p.globs, discovered)
		p.Log.Info("github poller resolved scope", "patterns", len(p.globs), "repos", len(repos))
		return repos, nil
	}
}

func (p *Poller) pollRuns(ctx context.Context, repo string) error {
	var until time.Time // end of the current search; zero = now
	first := 1          // page number the current search began at
	return p.Resource(ctx, repo, "runs", "runs", func(ctx context.Context, since time.Time, page int) (poll.Page, error) {
		raw, err := p.client.ListWorkflowRuns(ctx, repo, since, until, page-first+1)
		if err != nil {
			return poll.Page{}, err
		}
		var list restWorkflowRunList
		if err := json.Unmarshal(raw, &list); err != nil {
			return poll.Page{}, fmt.Errorf("decode runs: %w", err)
		}
		out := poll.Page{Raw: raw, More: len(list.WorkflowRuns) >= poll.PerPage}
		for _, run := range list.WorkflowRuns {
			ev, facts := NormalizeWorkflowRun(run, time.Now())
			out.Events = append(out.Events, normalize.EventFacts{Event: ev, Facts: facts})
		}
		if out.More && page-first+1 == maxRunPages {
			// Past the last page of one search the rest is reached by a new
			// search that ends at the oldest run seen.
			oldest := list.WorkflowRuns[len(list.WorkflowRuns)-1].CreatedAt
			out.More = !oldest.Equal(until)
			until, first = oldest, page+1
		}
		return out, nil
	})
}

// refreshOpenRuns looks up the runs still marked as started that are too old for
// pollRuns to list. Runs waiting for an approval, and long ones, end there.
func (p *Poller) refreshOpenRuns(ctx context.Context, repo string) error {
	now := time.Now()
	open, _, err := p.Store.ListEvents(ctx, store.Filter{
		Sources:  []string{string(model.SourceGitHub)},
		Repos:    []string{repo},
		Kinds:    []string{string(model.KindBuild)},
		Statuses: []string{string(model.StatusStarted)},
		Since:    now.Add(-openRunMaxAge),
		Until:    now.Add(-poll.Overlap),
		Limit:    maxOpenRuns,
	})
	if err != nil {
		return err
	}
	for _, ev := range open {
		id, attempt, ok := parseRunKey(ev.DedupKey, repo)
		if !ok {
			continue
		}
		raw, err := p.client.GetWorkflowRunAttempt(ctx, repo, id, attempt)
		if errors.Is(err, errNotFound) {
			continue // deleted; its outcome is gone
		}
		if err != nil {
			return err
		}
		var run restWorkflowRun
		if err := json.Unmarshal(raw, &run); err != nil {
			return fmt.Errorf("decode run: %w", err)
		}
		if run.Status != "completed" {
			continue
		}
		done, facts := NormalizeWorkflowRun(run, now)
		if err := p.Ingest(ctx, normalize.EventFacts{Event: done, Facts: facts}); err != nil {
			return err
		}
	}
	return nil
}

func (p *Poller) pollPRs(ctx context.Context, repo string) error {
	return p.Resource(ctx, repo, "prs", "prs", func(ctx context.Context, since time.Time, page int) (poll.Page, error) {
		raw, err := p.client.ListClosedPRs(ctx, repo, page)
		if err != nil {
			return poll.Page{}, err
		}
		var list []restPullRequest
		if err := json.Unmarshal(raw, &list); err != nil {
			return poll.Page{}, fmt.Errorf("decode prs: %w", err)
		}
		out := poll.Page{Raw: raw, More: len(list) >= poll.PerPage}
		for _, pr := range list {
			// Last updated first, and merging updates a PR: everything after this
			// one was merged even earlier.
			if pr.UpdatedAt.Before(since) {
				out.More = false
				break
			}
			if pr.MergedAt == nil || pr.MergedAt.Before(since) {
				continue
			}
			ev, facts := NormalizeMergedPR(pr, repo, time.Now())
			ef := normalize.EventFacts{Event: ev, Facts: facts}
			// Failing to read the files degrades to an unenriched event, never a drop.
			if err := p.enrich(ctx, &ef, repo, pr); err != nil {
				p.Log.Error("pr enrichment", "repo", repo, "pr", pr.Number, "error", err)
			}
			out.Events = append(out.Events, ef)
		}
		return out, nil
	})
}

func (p *Poller) enrich(ctx context.Context, ef *normalize.EventFacts, repo string, pr restPullRequest) error {
	// The head is what the diff leads to, and stays readable without its branch. The
	// merge commit can have other changes in the same file.
	id := fmt.Sprintf("%s#%d@%s", repo, pr.Number, pr.Head.SHA)
	return p.Enrich(ef, id, func() (enrich.Change, error) {
		files, truncated, err := p.client.ListPRFiles(ctx, repo, pr.Number)
		return enrich.Change{Files: files, Truncated: truncated, Read: func(file string) ([]byte, error) {
			return p.client.File(ctx, repo, pr.Head.SHA, file)
		}}, err
	})
}

func (p *Poller) pollCommits(ctx context.Context, repo string) error {
	return p.Resource(ctx, repo, "commits", "commits", func(ctx context.Context, since time.Time, page int) (poll.Page, error) {
		raw, err := p.client.ListCommits(ctx, repo, since, page)
		if err != nil {
			return poll.Page{}, err
		}
		var list []restCommit
		if err := json.Unmarshal(raw, &list); err != nil {
			return poll.Page{}, fmt.Errorf("decode commits: %w", err)
		}
		out := poll.Page{Raw: raw, More: len(list) >= poll.PerPage}
		for _, c := range list {
			ev, facts := NormalizeCommit(c, repo, time.Now())
			out.Events = append(out.Events, normalize.EventFacts{Event: ev, Facts: facts})
		}
		return out, nil
	})
}
