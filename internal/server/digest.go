package server

import (
	"context"
	"log/slog"
	"slices"
	"time"

	"github.com/migueljfsc/wtc/internal/notify"
	"github.com/migueljfsc/wtc/internal/query"
	"github.com/migueljfsc/wtc/internal/store"
)

// DigestScheduler posts the handoff to Slack at fixed times of the day.
type DigestScheduler struct {
	st     *store.Store
	report HandoffFunc
	Digest
	log *slog.Logger
}

// HandoffFunc makes the report, such as Server.Handoff.
type HandoffFunc func(ctx context.Context, since time.Time, scope store.AggScope) (*query.HandoffReport, error)

// Digest says where to post which digest, and when.
type Digest struct {
	Webhook    string
	At         []time.Time // only the time of day counts
	Zone       *time.Location
	OmitReason bool // why something failed can name what not everybody in the channel should see
}

const (
	digestRetry = 5 * time.Minute    // if it can't be posted
	digestReach = 7 * 24 * time.Hour // if there was none for long
)

// NewDigestScheduler returns one that Run starts.
func NewDigestScheduler(st *store.Store, report HandoffFunc, d Digest, log *slog.Logger) *DigestScheduler {
	return &DigestScheduler{st: st, report: report, Digest: d, log: log}
}

// Run posts digests until ctx is cancelled.
func (d *DigestScheduler) Run(ctx context.Context) {
	for {
		now := time.Now()
		_, next := d.around(now)
		if err := d.post(ctx, now); err != nil {
			d.log.Error("digest", "error", err, "again_in", digestRetry)
			next = now.Add(digestRetry)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Until(next)):
		}
	}
}

// around returns the last time until now at which a digest is due, and the next one.
func (d *DigestScheduler) around(now time.Time) (due, next time.Time) {
	now = now.In(d.Zone)
	var all []time.Time
	for day := -1; day <= 1; day++ {
		for _, at := range d.At {
			all = append(all, time.Date(now.Year(), now.Month(), now.Day()+day, at.Hour(), at.Minute(), 0, 0, d.Zone))
		}
	}
	slices.SortFunc(all, time.Time.Compare)
	i := slices.IndexFunc(all, func(t time.Time) bool { return t.After(now) })
	return all[i-1], all[i]
}

// post posts what happened since the last digest, if another is due. That is remembered, so
// that a restart neither moves a digest nor loses one. None is due at the very first start.
func (d *DigestScheduler) post(ctx context.Context, now time.Time) error {
	since, err := d.st.DigestSent(ctx)
	if err != nil {
		return err
	}
	if since.IsZero() {
		return d.st.NoteDigest(ctx, now)
	}
	if due, _ := d.around(now); !since.Before(due) {
		return nil
	}
	if reach := now.Add(-digestReach); since.Before(reach) {
		since = reach
	}
	report, err := d.report(ctx, since, store.AggScope{})
	if err != nil {
		return err
	}
	if err := notify.Slack(ctx, d.Webhook, report.SlackText(!d.OmitReason, d.Zone)); err != nil {
		return err
	}
	d.log.Info("digest posted to slack", "since", since)
	return d.st.NoteDigest(ctx, now)
}
