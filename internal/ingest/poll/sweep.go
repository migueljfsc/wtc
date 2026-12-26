package poll

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"
)

const (
	// refusedFor is how long something isn't asked again that the API refuses, for
	// example because the token lacks a permission.
	refusedFor = 10 * time.Minute

	// firstWait is how long to wait when the API was asked too often and doesn't say
	// how long. It doubles each time.
	firstWait = time.Minute
	// longestWait bounds every wait. The limits of GitHub and GitLab last an hour at most.
	longestWait = time.Hour
)

// Step reads one thing of a repo.
type Step struct {
	Name string
	Read func(ctx context.Context, repo string) error
}

// pause is how a poller waits after it was told to stop.
type pause struct {
	until   time.Time
	unasked int    // waits in a row whose length the API didn't say
	repo    string // the one to go on with
}

type refusal struct {
	until time.Time
	err   error
}

// Sweep takes all steps for every repo in scope. Failures are logged and skipped: a
// watermark only moves on success, so nothing is lost. At the limit of the API it ends
// early, and the next one goes on from there.
func (p *Poller) Sweep(ctx context.Context, scope func(context.Context) ([]string, []Failure), steps ...Step) {
	if p.clock().Before(p.pause.until) {
		return
	}
	repos, failed := scope(ctx)
	if ctx.Err() != nil {
		return
	}
	for i, f := range failed {
		if Stops(f.Err) {
			failed[i].Err = p.stop(f.Err, p.pause.repo)
			p.Status.Swept(p.Source, p.Interval, failed, p.clock())
			return
		}
	}
	if i := slices.Index(repos, p.pause.repo); i > 0 {
		repos = slices.Concat(repos[i:], repos[:i])
	}
	for i, repo := range repos {
		for _, step := range steps {
			key := repo + " " + step.Name
			if r, ok := p.refused[key]; ok && p.clock().Before(r.until) {
				failed = append(failed, Failure{Repo: repo, Err: r.err})
				continue
			}
			delete(p.refused, key)
			err := step.Read(ctx, repo)
			if err == nil {
				continue
			}
			if ctx.Err() != nil {
				return
			}
			if Stops(err) {
				err = p.stop(err, repo)
				for _, unread := range repos[i:] {
					failed = append(failed, Failure{Repo: unread, Err: err})
				}
				p.Status.Swept(p.Source, p.Interval, failed, p.clock())
				return
			}
			if refused(err) {
				if p.refused == nil {
					p.refused = map[string]refusal{}
				}
				p.refused[key] = refusal{p.clock().Add(refusedFor), err}
			}
			p.Log.Error("poll failed", "source", p.Source, "repo", repo, "resource", step.Name, "error", err)
			failed = append(failed, Failure{Repo: repo, Err: err})
		}
	}
	p.pause = pause{}
	p.Status.Swept(p.Source, p.Interval, failed, p.clock())
}

// stop ends the sweeps until the API can be asked again, beginning with repo. It
// returns err with the time that this will be.
func (p *Poller) stop(err error, repo string) error {
	var e *StatusError
	errors.As(err, &e)
	wait := e.Wait
	switch {
	case !e.Limited:
		wait = refusedFor
	case wait <= 0:
		wait = firstWait << min(p.pause.unasked, 10)
		p.pause.unasked++
	}
	wait = min(wait, longestWait)
	p.pause.until, p.pause.repo = p.clock().Add(wait), repo
	err = fmt.Errorf("%w; asks again at %s UTC", err, p.pause.until.UTC().Format("15:04"))
	p.Log.Warn("polling stops", "source", p.Source, "repo", repo, "error", err)
	return err
}

func (p *Poller) clock() time.Time {
	if p.now != nil {
		return p.now()
	}
	return time.Now()
}
