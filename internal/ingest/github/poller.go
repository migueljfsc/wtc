package github

import (
	"context"
	"encoding/json"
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

// Poller periodically pulls workflow runs, merged PRs, default-branch commits, git tags
// and deployments for the configured repos and feeds them through the normalization
// pipeline. Idempotent by dedup_key, so it doubles as the webhook-loss
// sweeper and can run alongside webhooks.
type Poller struct {
	poll.Poller
	client *Client
	repos  []string
	exact  []string         // scope entries without globs
	globs  []*regexp.Regexp // compiled glob entries, rules dialect

	open        map[string]map[string]string // ETags of the unfinished runs, by repo and dedup key
	deployments map[string]*deployments      // by repo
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
		open:   map[string]map[string]string{},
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

// Sweep polls every (repo, resource) pair once. When no repos are configured, or
// entries carry globs, the accessible set is (re)discovered each sweep, so repos
// added to/removed from the token — or newly created ones matching a pattern — are
// picked up automatically.
func (p *Poller) Sweep(ctx context.Context) {
	p.Poller.Sweep(ctx, p.resolveScope,
		poll.Step{Name: "runs", Read: p.pollRuns},
		poll.Step{Name: "open runs", Read: p.refreshOpenRuns},
		poll.Step{Name: "prs", Read: p.pollPRs},
		poll.Step{Name: "commits", Read: p.pollCommits},
		poll.Step{Name: "tags", Read: p.pollTags},
		poll.Step{Name: "deployments", Read: p.pollDeployments})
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
	return p.Resource(ctx, repo, "runs", "runs", func(ctx context.Context, q poll.Query) (poll.Page, error) {
		a, err := p.client.ListWorkflowRuns(ctx, repo, q.Since, until, q.Page-first+1, q.ETag)
		if err != nil || a.Unchanged {
			return poll.Page{Answer: a}, err
		}
		var list restWorkflowRunList
		if err := json.Unmarshal(a.Body, &list); err != nil {
			return poll.Page{}, fmt.Errorf("decode runs: %w", err)
		}
		out := poll.Page{Answer: a, More: len(list.WorkflowRuns) >= poll.PerPage}
		for _, run := range list.WorkflowRuns {
			ev, facts := NormalizeWorkflowRun(run, time.Now())
			out.Events = append(out.Events, normalize.EventFacts{Event: ev, Facts: facts})
		}
		if out.More && q.Page-first+1 == maxRunPages {
			// Past the last page of one search the rest is reached by a new
			// search that ends at the oldest run seen.
			oldest := list.WorkflowRuns[len(list.WorkflowRuns)-1].CreatedAt
			out.More = !oldest.Equal(until)
			until, first = oldest, q.Page+1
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
	known, waiting := p.open[repo], map[string]string{}
	p.open[repo] = waiting
	for _, ev := range open {
		id, attempt, ok := parseRunKey(ev.DedupKey, repo)
		if !ok {
			continue
		}
		a, err := p.client.GetWorkflowRunAttempt(ctx, repo, id, attempt, known[ev.DedupKey])
		if poll.NotFound(err) {
			continue // deleted; its outcome is gone
		}
		if err != nil {
			return err
		}
		if a.Unchanged {
			waiting[ev.DedupKey] = a.ETag
			continue
		}
		var run restWorkflowRun
		if err := json.Unmarshal(a.Body, &run); err != nil {
			return fmt.Errorf("decode run: %w", err)
		}
		if run.Status != "completed" {
			waiting[ev.DedupKey] = a.ETag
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
	return p.Resource(ctx, repo, "prs", "prs", func(ctx context.Context, q poll.Query) (poll.Page, error) {
		a, err := p.client.ListClosedPRs(ctx, repo, q.Page, q.ETag)
		if err != nil || a.Unchanged {
			return poll.Page{Answer: a}, err
		}
		var list []restPullRequest
		if err := json.Unmarshal(a.Body, &list); err != nil {
			return poll.Page{}, fmt.Errorf("decode prs: %w", err)
		}
		out := poll.Page{Answer: a, More: len(list) >= poll.PerPage}
		for _, pr := range list {
			// Last updated first, and merging updates a PR: everything after this
			// one was merged even earlier.
			if pr.UpdatedAt.Before(q.Since) {
				out.More = false
				break
			}
			if pr.MergedAt == nil || pr.MergedAt.Before(q.Since) {
				continue
			}
			ev, facts := NormalizeMergedPR(pr, repo, time.Now())
			ef := normalize.EventFacts{Event: ev, Facts: facts}
			// Failing to read the files degrades to an unenriched event, never a drop.
			if err := p.enrich(ctx, &ef, repo, pr); err != nil {
				if poll.Stops(err) {
					return poll.Page{}, err // all of it comes again after the wait
				}
				out.ETag = ""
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
	return p.Resource(ctx, repo, "commits", "commits", func(ctx context.Context, q poll.Query) (poll.Page, error) {
		a, err := p.client.ListCommits(ctx, repo, q.Since, q.Page, q.ETag)
		if err != nil || a.Unchanged {
			return poll.Page{Answer: a}, err
		}
		var list []restCommit
		if err := json.Unmarshal(a.Body, &list); err != nil {
			return poll.Page{}, fmt.Errorf("decode commits: %w", err)
		}
		out := poll.Page{Answer: a, More: len(list) >= poll.PerPage}
		for _, c := range list {
			ev, facts := NormalizeCommit(c, repo, time.Now())
			out.Events = append(out.Events, normalize.EventFacts{Event: ev, Facts: facts})
		}
		whole, err := p.EnrichPushed(ctx, q, out.Events, func(sha string) (enrich.Change, error) {
			return p.client.CommitChange(ctx, repo, sha)
		})
		if !whole {
			out.ETag = ""
		}
		return out, err
	})
}

func (p *Poller) pollTags(ctx context.Context, repo string) error {
	return p.Tags(ctx, repo, false, func(ctx context.Context, page int, etag string) (poll.TagPage, error) {
		a, err := p.client.ListTags(ctx, repo, page, etag)
		if err != nil || a.Unchanged {
			return poll.TagPage{Answer: a}, err
		}
		tags, err := parseTags(a.Body, repo)
		return poll.TagPage{Answer: a, Tags: tags}, err
	})
}

func parseTags(raw []byte, repo string) ([]model.GitTag, error) {
	var list []struct {
		Name   string `json:"name"`
		Commit struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("decode tags: %w", err)
	}
	out := make([]model.GitTag, len(list))
	for i, t := range list {
		out[i] = model.GitTag{Source: model.SourceGitHub, Repo: repo, Name: t.Name, Commit: t.Commit.SHA}
	}
	return out, nil
}
