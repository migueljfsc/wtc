// Package metrics owns the Prometheus registry and every instrument wtc
// exports. Package-level on purpose: wtc is a single binary with one
// serve process, so threading a metrics struct through every constructor buys
// nothing — call sites increment the exported instruments directly. Tests
// assert deltas (counters are process-global and shared across tests).
package metrics

import (
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// registry is wtc's own (never the client_golang global default) so nothing
// outside this package can register collectors and the exposition surface is
// exactly what this file declares.
var registry = prometheus.NewRegistry()

var factory = promauto.With(registry)

var (
	// Ingested counts events stored as NEW rows, by source. Together with
	// Deduped it partitions every accepted delivery: rate(Ingested) is real
	// change flow, rate(Deduped) is replay/redelivery noise.
	Ingested = factory.NewCounterVec(prometheus.CounterOpts{
		Name: "wtc_ingested_total",
		Help: "Events accepted and stored as new ledger rows, by source.",
	}, []string{"source"})

	// Deduped counts deliveries merged onto an existing row (dedup_key hit) —
	// poller sweeps, webhook redeliveries, status-lifecycle updates.
	Deduped = factory.NewCounterVec(prometheus.CounterOpts{
		Name: "wtc_deduped_total",
		Help: "Deliveries merged onto an existing row via dedup_key, by source.",
	}, []string{"source"})

	// Suppressed counts events dropped inside a suppression window (flux and
	// argocd re-notify on every reconcile/resync).
	Suppressed = factory.NewCounterVec(prometheus.CounterOpts{
		Name: "wtc_suppressed_total",
		Help: "Events dropped inside a suppression window, by source.",
	}, []string{"source"})

	// Filtered counts events dropped at ingest by a source's allow/deny scope
	// (flux and argocd only — the push sources' analog of poller repo scope).
	// Distinct from Suppressed: these never belong in the ledger at all.
	Filtered = factory.NewCounterVec(prometheus.CounterOpts{
		Name: "wtc_filtered_total",
		Help: "Events dropped at ingest by an allow/deny scope, by source.",
	}, []string{"source"})

	// MappingErrors counts mapping-webhook template failures. The
	// delivery is rejected so the sender can retry; alert on any increase.
	MappingErrors = factory.NewCounterVec(prometheus.CounterOpts{
		Name: "wtc_mapping_errors_total",
		Help: "Mapping-webhook template/normalization failures, by source.",
	}, []string{"source"})

	// NotifySent counts notification deliveries accepted by a sink, by
	// subscription name and sink type.
	NotifySent = factory.NewCounterVec(prometheus.CounterOpts{
		Name: "wtc_notify_sent_total",
		Help: "Notification deliveries accepted by the sink, by subscription and sink type.",
	}, []string{"notification", "sink"})

	// NotifyFailed counts failed delivery ATTEMPTS (each retry that fails
	// increments); a delivery that eventually succeeds still leaves its failed
	// attempts counted. Alert on sustained rate, not any single increment.
	NotifyFailed = factory.NewCounterVec(prometheus.CounterOpts{
		Name: "wtc_notify_failed_total",
		Help: "Failed notification delivery attempts, by subscription and sink type.",
	}, []string{"notification", "sink"})

	// NotifyDropped counts deliveries abandoned entirely — queue_full (bounded
	// queue overflow at enqueue) or retries_exhausted. Any increase means a
	// notification the operator subscribed to was lost.
	NotifyDropped = factory.NewCounterVec(prometheus.CounterOpts{
		Name: "wtc_notify_dropped_total",
		Help: "Notification deliveries dropped (queue_full | retries_exhausted), by subscription and sink type.",
	}, []string{"notification", "sink", "reason"})

	// PollQuota is how many more requests an API allows, as of its latest answer.
	// GitHub counts by the hour, gitlab.com by the minute.
	PollQuota = factory.NewGaugeVec(prometheus.GaugeOpts{
		Name: "wtc_poll_requests_remaining",
		Help: "Requests left before the polled API refuses more, per source.",
	}, []string{"source"})

	// PollLastSuccess is the unix time of the last successful poll per
	// (source, repo, resource). Lag is derived in PromQL:
	// time() - wtc_poll_last_success_timestamp_seconds.
	PollLastSuccess = factory.NewGaugeVec(prometheus.GaugeOpts{
		Name: "wtc_poll_last_success_timestamp_seconds",
		Help: "Unix time of the last successful poll, per source/repo/resource.",
	}, []string{"source", "repo", "resource"})

	// HTTPDuration observes request latency. The path label is the ROUTE
	// PATTERN (e.g. /api/v1/where/{ref}), never the raw URL — raw paths carry
	// shas and would explode cardinality.
	HTTPDuration = factory.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "wtc_http_request_duration_seconds",
		Help:    "HTTP request duration by route pattern, method, and status.",
		Buckets: prometheus.DefBuckets,
	}, []string{"path", "method", "status"})

	// Refused counts deliveries turned away before anything was read from them, mostly
	// for a wrong signature or token.
	Refused = factory.NewCounterVec(prometheus.CounterOpts{
		Name: "wtc_refused_total",
		Help: "Deliveries turned away, for example for a wrong signature or token, by source.",
	}, []string{"source"})

	// Changes counts what came to an end. Rates of it are only right if a series exists
	// before its first event, so the server creates those it can foresee.
	Changes = factory.NewCounterVec(prometheus.CounterOpts{
		Name: "wtc_changes_total",
		Help: "Changes that came to an end, by kind, environment, service and outcome. All previews count as env \"preview\".",
	}, []string{"kind", "env", "service", "status"})

	// ChangeDuration has no quantiles: the average per service is enough to see a build
	// get slower, and a histogram would take a dozen series for each.
	ChangeDuration = factory.NewSummaryVec(prometheus.SummaryOpts{
		Name: "wtc_change_duration_seconds",
		Help: "How long changes took that succeeded, where the source says so.",
	}, []string{"kind", "env", "service"})

	// WritesWaiting are events on their way to the only writer.
	WritesWaiting = factory.NewGauge(prometheus.GaugeOpts{
		Name: "wtc_writes_waiting",
		Help: "Events waiting to be written to the database.",
	})

	// WriteDuration observes one event each.
	WriteDuration = factory.NewHistogram(prometheus.HistogramOpts{
		Name:    "wtc_write_duration_seconds",
		Help:    "How long the database took to store an event.",
		Buckets: []float64{.0005, .001, .0025, .005, .01, .025, .05, .1, .25, 1, 5},
	})

	// WriteErrors counts events that the database didn't take.
	WriteErrors = factory.NewCounter(prometheus.CounterOpts{
		Name: "wtc_write_errors_total",
		Help: "Events that could not be written to the database.",
	})

	// NotifyWaiting are deliveries in the queue of the dispatcher, which drops them when
	// it is full.
	NotifyWaiting = factory.NewGauge(prometheus.GaugeOpts{
		Name: "wtc_notify_waiting",
		Help: "Notification deliveries waiting for the ones before them.",
	})

	// RetentionDeleted and RetentionLastSuccess tell about the prune job.
	RetentionDeleted = factory.NewCounter(prometheus.CounterOpts{
		Name: "wtc_retention_deleted_total",
		Help: "Events deleted because of their age.",
	})
	RetentionLastSuccess = factory.NewGauge(prometheus.GaugeOpts{
		Name: "wtc_retention_last_success_timestamp_seconds",
		Help: "Unix time of the last successful prune, 0 when there was none since the start.",
	})

	// SSEConnections tracks currently open /stream connections.
	SSEConnections = factory.NewGauge(prometheus.GaugeOpts{
		Name: "wtc_sse_connections",
		Help: "Currently open SSE /api/v1/stream connections.",
	})
)

func init() {
	registry.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	)
}

// Handler serves the instruments above together with those of one server. A metric that
// can't be collected doesn't take the others with it.
func Handler(server prometheus.Gatherer) http.Handler {
	return promhttp.HandlerFor(prometheus.Gatherers{registry, server}, promhttp.HandlerOpts{ErrorHandling: promhttp.ContinueOnError})
}
