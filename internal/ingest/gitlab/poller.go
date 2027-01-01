package gitlab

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

// Poller periodically pulls pipelines, merged MRs, default-branch commits and git
// tags for the configured projects and feeds them through the normalization
// pipeline. Idempotent by dedup_key, so it doubles as the webhook-loss sweeper
// and can run alongside webhooks. Mirrors internal/ingest/github.Poller.
type Poller struct {
	poll.Poller
	client     *Client
	projects   []string
	exact      []string         // scope entries without globs
	globs      []*regexp.Regexp // compiled glob entries, rules dialect
	namespaces []string         // static prefixes of the globs — the bounded discovery scopes
}

// NewPoller wires a poller; captureDir "" disables capture. The engine is a
// holder so a live rule edit re-routes poller events too. projects
// entries may be globs with a static namespace prefix (validated at
// config load) — resolved against that namespace's project list every sweep.
func NewPoller(client *Client, st *store.Store, engine *normalize.EngineHolder, projects []string, interval, backfill time.Duration, captureDir string, log *slog.Logger) *Poller {
	if log == nil {
		log = slog.Default()
	}
	exact, globs := normalize.SplitScope(projects)
	nsSeen := map[string]bool{}
	var namespaces []string
	for _, entry := range projects {
		if !normalize.IsGlob(entry) {
			continue
		}
		if ns, ok := normalize.ScopeNamespace(entry); ok && !nsSeen[ns] {
			nsSeen[ns] = true
			namespaces = append(namespaces, ns)
		}
	}
	return &Poller{
		Poller: poll.Poller{
			Source: string(model.SourceGitLab), Store: st, Engine: engine,
			Interval: interval, Backfill: backfill, CaptureDir: captureDir, Log: log,
		},
		client:     client,
		projects:   projects,
		exact:      exact,
		globs:      globs,
		namespaces: namespaces,
	}
}

// resolveScope returns this sweep's effective project list: exact entries
// plus every project in the globs' namespaces that matches a pattern. A
// failed namespace listing degrades to the exact entries (logged) — the
// watermark model makes the next successful sweep catch up. failed names the
// namespaces.
func (p *Poller) resolveScope(ctx context.Context) (projects []string, failed []poll.Failure) {
	if len(p.globs) == 0 {
		return p.exact, nil
	}
	var candidates []string
	for _, ns := range p.namespaces {
		paths, err := p.client.ListNamespaceProjects(ctx, ns)
		if err != nil {
			if ctx.Err() != nil {
				return nil, nil
			}
			p.Log.Error("gitlab scope discovery failed", "namespace", ns, "error", err)
			failed = append(failed, poll.Failure{Repo: ns, Err: err})
			continue
		}
		candidates = append(candidates, paths...)
	}
	projects = normalize.ResolveScope(p.exact, p.globs, candidates)
	p.Log.Info("gitlab poller resolved scope", "patterns", len(p.globs), "projects", len(projects))
	return projects, failed
}

// Run polls until ctx is cancelled. The first sweep starts immediately.
func (p *Poller) Run(ctx context.Context) {
	p.Log.Info("gitlab poller starting", "projects", p.projects, "interval", p.Interval)
	p.Poller.Run(ctx, p.Sweep)
}

// Sweep polls every (project, resource) pair once. Unlike GitHub there is no cheap
// "all accessible projects" discovery equivalent that maps to the poller model, so
// projects must be configured explicitly.
func (p *Poller) Sweep(ctx context.Context) {
	step := func(name string, read func(ctx context.Context, project string, q poll.Query) (poll.Page, error)) poll.Step {
		return poll.Step{Name: name, Read: func(ctx context.Context, project string) error {
			return p.Resource(ctx, project, name, "gitlab:"+name, func(ctx context.Context, q poll.Query) (poll.Page, error) {
				return read(ctx, project, q)
			})
		}}
	}
	p.Poller.Sweep(ctx, p.resolveScope, step("pipelines", p.pipelines), step("mrs", p.mergedMRs), step("commits", p.commits),
		poll.Step{Name: "tags", Read: p.tags})
}

func (p *Poller) tags(ctx context.Context, project string) error {
	return p.Tags(ctx, project, true, func(ctx context.Context, page int, _ string) (poll.TagPage, error) {
		raw, err := p.client.ListTags(ctx, project, page)
		if err != nil {
			return poll.TagPage{}, err
		}
		tags, err := parseTags(raw, project)
		return poll.TagPage{Answer: poll.Answer{Body: raw}, Tags: tags}, err
	})
}

func parseTags(raw []byte, project string) ([]model.GitTag, error) {
	var list []struct {
		Name   string `json:"name"`
		Commit struct {
			ID string `json:"id"`
		} `json:"commit"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("decode tags: %w", err)
	}
	out := make([]model.GitTag, len(list))
	for i, t := range list {
		out[i] = model.GitTag{Source: model.SourceGitLab, Repo: project, Name: t.Name, Commit: t.Commit.ID}
	}
	return out, nil
}

func (p *Poller) pipelines(ctx context.Context, project string, q poll.Query) (poll.Page, error) {
	raw, err := p.client.ListPipelines(ctx, project, q.Since, q.Page)
	if err != nil {
		return poll.Page{}, err
	}
	var list []restPipeline
	if err := json.Unmarshal(raw, &list); err != nil {
		return poll.Page{}, fmt.Errorf("decode pipelines: %w", err)
	}
	out := poll.Page{Answer: poll.Answer{Body: raw}, More: len(list) >= poll.PerPage}
	for _, item := range list {
		detail, err := p.pipelineDetail(ctx, project, item)
		if err != nil {
			return poll.Page{}, err
		}
		ev, facts := NormalizePipeline(detail, project, time.Now())
		out.Events = append(out.Events, normalize.EventFacts{Event: ev, Facts: facts})
	}
	return out, nil
}

// pipelineDetail fetches what the list item lacks: finished_at, duration and
// actor. On any failure the sparse item stands in — a path-unknown event beats a
// dropped one — unless it ends the sweep, after which all of it comes again.
func (p *Poller) pipelineDetail(ctx context.Context, project string, item restPipeline) (restPipeline, error) {
	raw, err := p.client.GetPipeline(ctx, project, item.ID)
	if err != nil {
		if poll.Stops(err) {
			return item, err
		}
		p.Log.Error("pipeline detail", "project", project, "pipeline", item.ID, "error", err)
		return item, nil
	}
	detail := item
	if err := json.Unmarshal(raw, &detail); err != nil {
		p.Log.Error("decode pipeline detail", "project", project, "pipeline", item.ID, "error", err)
		return item, nil
	}
	return detail, nil
}

func (p *Poller) mergedMRs(ctx context.Context, project string, q poll.Query) (poll.Page, error) {
	raw, err := p.client.ListMergedMRs(ctx, project, q.Since, q.Page)
	if err != nil {
		return poll.Page{}, err
	}
	var list []restMergeRequest
	if err := json.Unmarshal(raw, &list); err != nil {
		return poll.Page{}, fmt.Errorf("decode merge requests: %w", err)
	}
	out := poll.Page{Answer: poll.Answer{Body: raw}, More: len(list) >= poll.PerPage}
	for _, mr := range list {
		ev, facts := NormalizeMergedMR(mr, project, time.Now())
		if ev == nil {
			continue
		}
		ef := normalize.EventFacts{Event: ev, Facts: facts}
		// Failing to read the files degrades to an unenriched event, never a drop.
		if err := p.enrich(ctx, &ef, project, mr); err != nil {
			if poll.Stops(err) {
				return poll.Page{}, err
			}
			p.Log.Error("mr enrichment", "project", project, "mr", mr.IID, "error", err)
		}
		out.Events = append(out.Events, ef)
	}
	return out, nil
}

func (p *Poller) enrich(ctx context.Context, ef *normalize.EventFacts, project string, mr restMergeRequest) error {
	// The head is what the diff leads to, and stays readable without its branch. The
	// merge commit can have other changes in the same file.
	id := fmt.Sprintf("%s!%d@%s", project, mr.IID, mr.SHA)
	return p.Enrich(ef, id, func() (enrich.Change, error) {
		files, truncated, err := p.client.ListMRFiles(ctx, project, mr.IID)
		return enrich.Change{Files: files, Truncated: truncated, Read: func(file string) ([]byte, error) {
			return p.client.File(ctx, project, mr.SHA, file)
		}}, err
	})
}

func (p *Poller) commits(ctx context.Context, project string, q poll.Query) (poll.Page, error) {
	raw, err := p.client.ListCommits(ctx, project, q.Since, q.Page)
	if err != nil {
		return poll.Page{}, err
	}
	var list []restCommit
	if err := json.Unmarshal(raw, &list); err != nil {
		return poll.Page{}, fmt.Errorf("decode commits: %w", err)
	}
	out := poll.Page{Answer: poll.Answer{Body: raw}, More: len(list) >= poll.PerPage}
	for _, c := range list {
		ev, facts := NormalizeCommit(c, project, time.Now())
		out.Events = append(out.Events, normalize.EventFacts{Event: ev, Facts: facts})
	}
	_, err = p.EnrichPushed(ctx, q, out.Events, func(sha string) (enrich.Change, error) {
		return p.client.CommitChange(ctx, project, sha)
	})
	return out, err
}
