package server

import (
	"context"
	"log/slog"
	"time"

	"github.com/migueljfsc/wtc/internal/notify"
	"github.com/migueljfsc/wtc/internal/query"
	"github.com/migueljfsc/wtc/internal/store"
)

// DigestScheduler posts a Slack handoff digest on a fixed interval. Simple
// ticker, not cron — a low-traffic self-hosted tool doesn't need calendar
// scheduling, and it keeps the dependency list minimal.
type DigestScheduler struct {
	report HandoffFunc
	Digest
	log *slog.Logger
}

// HandoffFunc makes the report, such as Server.Handoff.
type HandoffFunc func(ctx context.Context, since time.Time, scope store.AggScope) (*query.HandoffReport, error)

// Digest says where to post which digest, and when.
type Digest struct {
	Webhook    string
	Interval   time.Duration
	Window     time.Duration // the interval if not set
	OmitReason bool          // why something failed can name what not everybody in the channel should see
}

// NewDigestScheduler returns nil (disabled) unless both webhook and a
// positive interval are configured.
func NewDigestScheduler(report HandoffFunc, d Digest, log *slog.Logger) *DigestScheduler {
	if d.Webhook == "" || d.Interval <= 0 {
		return nil
	}
	if d.Window <= 0 {
		d.Window = d.Interval
	}
	if log == nil {
		log = slog.Default()
	}
	return &DigestScheduler{report: report, Digest: d, log: log}
}

// Run posts a digest every interval until ctx is cancelled. It does NOT fire
// immediately on start (avoids a digest on every restart); the first one
// lands one interval in.
func (d *DigestScheduler) Run(ctx context.Context) {
	d.log.Info("digest scheduler started", "interval", d.Interval, "window", d.Window)
	ticker := time.NewTicker(d.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			d.post(ctx)
		}
	}
}

func (d *DigestScheduler) post(ctx context.Context) {
	report, err := d.report(ctx, time.Now().Add(-d.Window), store.AggScope{})
	if err != nil {
		d.log.Error("digest: build report", "error", err)
		return
	}
	if err := notify.Slack(ctx, d.Webhook, report.SlackText(!d.OmitReason)); err != nil {
		d.log.Error("digest: post to slack", "error", err)
		return
	}
	d.log.Info("digest posted to slack")
}
