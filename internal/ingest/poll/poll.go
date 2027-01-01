// Package poll is what the API pollers have in common: the sweep loop, and
// reading one resource of one repo from its watermark to now. The GitHub and
// GitLab packages supply the requests and the parsing.
package poll

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/migueljfsc/wtc/internal/capture"
	"github.com/migueljfsc/wtc/internal/ingest/enrich"
	"github.com/migueljfsc/wtc/internal/metrics"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/store"
)

const (
	// PerPage is the page size asked for, the most both APIs allow.
	PerPage = 100

	// Overlap is subtracted from the watermark on every query, so runs that were
	// still going when last seen get their outcome and borderline timestamps are
	// never skipped. Dedup makes reading them again free.
	Overlap = time.Hour

	// defaultBackfill bounds the first poll of a repo with no watermark, so a
	// fresh install doesn't ingest its whole history.
	defaultBackfill = 24 * time.Hour
)

// Query asks for one page of a listing.
type Query struct {
	Since time.Time
	Page  int
	ETag  string // of the answer that was stored last, "" if it has to come again
}

// Page is one page of a listing.
type Page struct {
	Answer
	Events []normalize.EventFacts
	More   bool // ask for the next page
	// Stored are the times of events that fetch stored itself, since each takes requests of
	// its own: a sweep that fails halfway doesn't have to read them again.
	Stored []time.Time
}

// listing is what a poller knows about one resource of one repo, besides its watermark.
type listing struct {
	began time.Time // stands in for the watermark until there is one

	// The last answer, once all of it is stored, and what it was read with. Another
	// since is another question, and other patterns find something else in the files.
	etag   string
	since  time.Time
	images *enrich.Patterns
}

// Poller feeds listings through the normalization pipeline. Idempotent by
// dedup_key, so it doubles as the webhook-loss sweeper.
type Poller struct {
	Source     string // metrics label and log prefix: github, gitlab
	Store      *store.Store
	Engine     *normalize.EngineHolder
	Images     *enrich.PatternsHolder // the user's ways to write an image version; may be nil
	Interval   time.Duration
	Backfill   time.Duration // first-poll history window; <= 0 uses the default
	CaptureDir string        // "" disables capture
	Status     *Status       // told how each sweep went; may be nil
	Log        *slog.Logger

	// One sweep runs at a time.
	onBranch string              // the commit of the default branch that its next page goes on with
	known    map[string]*change  // by id
	listings map[string]*listing // by repo and resource
	tagPages map[string][]string // the ETags of the pages of git tags, by repo
	refused  map[string]refusal  // by repo and step
	pause    pause
	now      func() time.Time // for tests; nil = time.Now
}

// Run sweeps until ctx is cancelled, starting immediately.
func (p *Poller) Run(ctx context.Context, sweep func(context.Context)) {
	p.Status.Swept(p.Source, p.Interval, nil, time.Now()) // it exists
	ticker := time.NewTicker(p.Interval)
	defer ticker.Stop()
	for {
		sweep(ctx)
		select {
		case <-ctx.Done():
			p.Log.Info(p.Source + " poller stopping")
			return
		case <-ticker.C:
		}
	}
}

// Resource reads one resource of repo since its watermark, page by page. The
// watermark moves only after the last page is stored: a sweep that fails halfway
// starts over, and nothing in between is lost.
//
// An answer that fits on one page isn't read again while it stays the same. fetch leaves
// out its ETag if something of it is still missing.
func (p *Poller) Resource(ctx context.Context, repo, resource, watermarkKey string, fetch func(context.Context, Query) (Page, error)) error {
	list := p.listings[repo+" "+resource]
	if list == nil {
		if p.listings == nil {
			p.listings = map[string]*listing{}
		}
		list = &listing{}
		p.listings[repo+" "+resource] = list
	}
	watermark, err := p.Store.PollWatermark(ctx, repo, watermarkKey)
	if err != nil {
		return err
	}
	if watermark.IsZero() {
		backfill := p.Backfill
		if backfill <= 0 {
			backfill = defaultBackfill
		}
		if list.began.IsZero() {
			list.began = time.Now().Add(-backfill)
		}
		watermark = list.began
	}
	since := watermark.Add(-Overlap)
	images := p.Images.Load()
	q := Query{Since: since}
	if list.since.Equal(since) && list.images == images {
		q.ETag = list.etag
	}

	newest, stored := watermark, 0
	for q.Page = 1; ; q.Page++ {
		pg, err := fetch(ctx, q)
		if err != nil {
			return err
		}
		if pg.Unchanged {
			break
		}
		p.capture(repo, resource, pg.Body)
		for _, ef := range pg.Events {
			if err := p.Ingest(ctx, ef); err != nil {
				return err
			}
			stored++
			if ef.Event.TS.After(newest) {
				newest = ef.Event.TS
			}
		}
		stored += len(pg.Stored)
		for _, ts := range pg.Stored {
			if ts.After(newest) {
				newest = ts
			}
		}
		if q.ETag = ""; !pg.More {
			if q.Page > 1 {
				pg.ETag = "" // it would only tell about the last page
			}
			list.etag, list.since, list.images = pg.ETag, since, images
			break
		}
	}

	// Lag alerts derive from time() minus this gauge.
	metrics.PollLastSuccess.WithLabelValues(p.Source, repo, resource).SetToCurrentTime()
	if stored > 0 {
		p.Log.Info("polled", "source", p.Source, "repo", repo, "resource", resource, "stored", stored)
	}
	// Commit dates come from the author's machine. A watermark in the future
	// would hide everything until that day, and it never moves back.
	if now := time.Now(); newest.After(now) {
		newest = now
	}
	if newest.After(watermark) {
		return p.Store.SetPollWatermark(ctx, repo, watermarkKey, newest)
	}
	return nil
}

// Forget makes the next Resource read all of it again that its watermark leaves, for another
// question than before.
func (p *Poller) Forget(repo, resource string) { delete(p.listings, repo+" "+resource) }

// Ingest applies the rules to one event and stores it.
func (p *Poller) Ingest(ctx context.Context, ef normalize.EventFacts) error {
	return p.Engine.Use(func(rules *normalize.Engine) error {
		if err := rules.Apply(ef.Event, ef.Facts); err != nil {
			// Rules failing must not drop the event; it lands unenriched.
			p.Log.Error("rules apply", "dedup_key", ef.Event.DedupKey, "error", err)
		}
		if _, _, err := p.Store.Ingest(ctx, ef.Event); err != nil {
			return fmt.Errorf("ingest %s: %w", ef.Event.DedupKey, err)
		}
		return nil
	})
}

func (p *Poller) capture(repo, resource string, raw []byte) {
	if p.CaptureDir == "" {
		return
	}
	if err := capture.Body(p.CaptureDir, p.Source+"-api", repo+"-"+resource, nil, raw); err != nil {
		p.Log.Error("poller capture", "repo", repo, "resource", resource, "error", err)
	}
}
