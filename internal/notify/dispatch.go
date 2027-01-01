package notify

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/migueljfsc/wtc/internal/metrics"
	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/query"
)

// queueSize bounds the delivery queue. Sized for bursts (a poller backfill
// sweep), not sustained sink outage — overflow increments the dropped counter
// instead of ever blocking ingest.
const queueSize = 256

// defaultBackoff is the wait between delivery attempts: 4 attempts total,
// then drop. Best-effort in-memory delivery; a durable outbox is a future
// enhancement.
var defaultBackoff = []time.Duration{time.Second, 4 * time.Second, 16 * time.Second}

// Why a delivery is dropped, as the metrics have it.
const (
	queueFull        = "queue_full"
	retriesExhausted = "retries_exhausted"
)

type delivery struct {
	sub          *compiledSub
	ev           model.Event
	transitioned bool
	overdue      *query.OverdueItem // set instead of ev
	repair       bool               // only worth a message if ev ended a failure

	since time.Time // when it was queued first

	// Filled in just before sending.
	report      *query.EventReport // of a deploy, a failure or a firing alert
	investigate string             // for a firing alert
}

// Dispatcher fans stored-event notifications out to configured sinks. One
// bounded queue fed by Enqueue (called from the store's ingest funnel — must
// never block) and one worker goroutine draining it with per-delivery retry.
// A slow sink therefore delays later notifications, never ingest.
type Dispatcher struct {
	subs    *Compiled
	queue   chan delivery
	backoff []time.Duration // test override; defaults to defaultBackoff
	client  *http.Client
	log     *slog.Logger

	find      func(ctx context.Context, eventID string) (*query.EventReport, error)
	portalURL string
	began     time.Time     // see OnlyNews
	patience  time.Duration // see WaitForNames
	lookAgain time.Duration
}

// NewDispatcher builds a dispatcher over a compiled subscription set. Returns
// nil when no subscriptions are configured — callers skip wiring entirely.
func NewDispatcher(c *Compiled, log *slog.Logger) *Dispatcher {
	if c.Empty() {
		return nil
	}
	if log == nil {
		log = slog.Default()
	}
	for _, sub := range c.subs { // else Prometheus can't see the first of them
		metrics.NotifySent.WithLabelValues(sub.name, sub.sink.Type)
		metrics.NotifyFailed.WithLabelValues(sub.name, sub.sink.Type)
		for _, reason := range []string{queueFull, retriesExhausted} {
			metrics.NotifyDropped.WithLabelValues(sub.name, sub.sink.Type, reason)
		}
	}
	return &Dispatcher{
		subs:    c,
		queue:   make(chan delivery, queueSize),
		backoff: defaultBackoff,

		lookAgain: 10 * time.Second,
		client:    &http.Client{Timeout: 15 * time.Second},
		log:       log,
	}
}

// Enqueue matches ev against every subscription and queues one delivery per
// match. Non-blocking: a full queue drops the delivery and moves the counter.
// Safe for concurrent use; the caller is the single-writer ingest funnel via
// store.OnChange.
func (d *Dispatcher) Enqueue(ev model.Event, transitioned bool) {
	now := time.Now()
	if d.old(ev, now) {
		return
	}
	for i := range d.subs.subs {
		sub := &d.subs.subs[i]
		if sub.overdue {
			continue
		}
		if matches := sub.matches(ev); matches || sub.awaits(ev) {
			d.queueUp(delivery{sub: sub, ev: ev, transitioned: transitioned, repair: !matches, since: now})
		}
	}
}

// newsFor is for how long something is worth a message, for example if wtc was down.
const newsFor = 24 * time.Hour

// OnlyNews leaves out what happened before the ledger began, which pollers look up at the
// first start, and what is older than a day. An alert that still fires is news however long it
// does. Call it before Run.
func (d *Dispatcher) OnlyNews(ledgerBegan time.Time) { d.began = ledgerBegan }

func (d *Dispatcher) old(ev model.Event, now time.Time) bool {
	return !d.began.IsZero() && !firing(ev) && (ev.TS.Before(d.began) || now.Sub(ev.TS) > newsFor)
}

func (d *Dispatcher) queueUp(dl delivery) {
	select {
	case d.queue <- dl:
		metrics.NotifyWaiting.Set(float64(len(d.queue)))
	default:
		metrics.NotifyDropped.WithLabelValues(dl.sub.name, dl.sub.sink.Type, queueFull).Inc()
		d.log.Warn("notify: queue full, delivery dropped",
			"notification", dl.sub.name, "sink", dl.sub.sink.Type, "about", dl.about())
	}
}

// about identifies what a delivery is for in the log.
func (dl delivery) about() string {
	if dl.overdue != nil {
		return dl.overdue.Key
	}
	return dl.ev.ID
}

// Run drains the queue until ctx is cancelled. Queued-but-undelivered items
// are lost at shutdown — the documented best-effort contract.
func (d *Dispatcher) Run(ctx context.Context) {
	d.log.Info("notification dispatcher started", "subscriptions", len(d.subs.subs))
	for {
		select {
		case <-ctx.Done():
			return
		case dl := <-d.queue:
			metrics.NotifyWaiting.Set(float64(len(d.queue)))
			d.explain(ctx, &dl)
			if dl.repair && dl.repaired() == nil {
				continue
			}
			if d.tooEarly(dl) {
				time.AfterFunc(d.lookAgain, func() { d.queueUp(dl) })
				continue
			}
			d.deliver(ctx, dl)
		}
	}
}

// deliver attempts one queued delivery with bounded exponential backoff:
// len(backoff)+1 attempts, then drop with the counter moved. At-least-once:
// a timeout whose request actually landed can re-send on retry.
func (d *Dispatcher) deliver(ctx context.Context, dl delivery) {
	for attempt := 0; ; attempt++ {
		err := d.send(ctx, dl)
		if err == nil {
			metrics.NotifySent.WithLabelValues(dl.sub.name, dl.sub.sink.Type).Inc()
			return
		}
		if ctx.Err() != nil {
			return // shutting down — not a sink failure
		}
		metrics.NotifyFailed.WithLabelValues(dl.sub.name, dl.sub.sink.Type).Inc()
		if attempt >= len(d.backoff) {
			metrics.NotifyDropped.WithLabelValues(dl.sub.name, dl.sub.sink.Type, retriesExhausted).Inc()
			d.log.Error("notify: delivery dropped after retries",
				"notification", dl.sub.name, "sink", dl.sub.sink.Type, "about", dl.about(), "error", err)
			return
		}
		d.log.Warn("notify: delivery failed, will retry",
			"notification", dl.sub.name, "sink", dl.sub.sink.Type, "attempt", attempt+1, "error", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(d.backoff[attempt]):
		}
	}
}

func (d *Dispatcher) send(ctx context.Context, dl delivery) error {
	if dl.overdue != nil {
		return d.sendOverdue(ctx, dl)
	}
	switch dl.sub.sink.Type {
	case SinkSlack:
		return Slack(ctx, dl.sub.sink.URL, slackText(dl))
	case SinkWebhook:
		return d.sendWebhook(ctx, dl)
	default: // SinkGrafana — Compile admits exactly these three
		return d.sendGrafanaAnnotation(ctx, dl)
	}
}
