# Prometheus metrics

`wtc serve` exposes `/metrics` for Prometheus, with two kinds of numbers: how **your
platform** is doing (what runs where, failed deploys, overdue and pending changes, DORA)
and how **wtc** is doing (ingest, pollers, database, notifications).

There are two ways to scrape it:

| Port | Token | For |
|---|---|---|
| main port, `:8484/metrics` | one from `auth.read_tokens` | anything outside the cluster |
| a port of its own, `:9091/metrics` | none | inside the cluster; the Helm chart opens it by default |

The metrics name your services, environments, versions and repos. Keep the port without a
token inside the cluster, behind a NetworkPolicy, and never route it through the ingress.

## Your platform

These come from the ledger and match what the CLI and the portal say. wtc reads them when
Prometheus asks, at most once a minute, and less often if that takes more than 3 seconds.
[Previews](previews.md) are left out.

| Metric | Labels | Meaning |
|---|---|---|
| `wtc_deployment_info` | `env`, `service`, `version` | Always 1: the version that runs there. Two series when the clusters of an environment differ |
| `wtc_deployment_timestamp_seconds` | `env`, `service` | When the latest deploy that worked was |
| `wtc_deployment_failed` | `env`, `service` | 1 when the latest deploy failed or broke afterwards, until one works; else 0 |
| `wtc_pending_changes` | `from`, `to`, `service` | Changes in one environment that the next one lacks, as in `wtc pending`. Missing when wtc doesn't know the commits, or the service was never deployed to the next one |
| `wtc_pending_oldest_timestamp_seconds` | `from`, `to`, `service` | When the oldest of them was merged |
| `wtc_overdue` | `check`, `env`, `service`, `source` | What should have happened by now, as in [`wtc overdue`](overdue.md): `not_deployed`, `not_finished`, `waiting`, `quiet` |
| `wtc_dora_deployments` | `env` | Deploys of the last 30 days that brought another version |
| `wtc_dora_change_failure_ratio` | `env` | Share of them that failed or caused trouble, 0 to 1 |
| `wtc_dora_time_to_restore_seconds` | `env` | Average time that an alert fired, last 30 days |
| `wtc_dora_lead_time_median_seconds`, `wtc_dora_lead_time_p90_seconds` | `env` | From push or build to deploy, last 30 days |

[DORA metrics](dora.md) says how these are counted. Which environment is next goes by
`env_order`.

Two more count as things happen:

| Metric | Labels | Meaning |
|---|---|---|
| `wtc_changes_total` | `kind`, `env`, `service`, `status` | Changes that came to an end: `deploy`, `build`, `merge`, `schema_change`, … `status` is `succeeded`, `failed`, `degraded` or `unknown` |
| `wtc_change_duration_seconds` | `kind`, `env`, `service` | Time that the successful ones took (`_sum` and `_count`), where the source says so |

All previews count as `env="preview"`. A deploy that worked and broke later counts once as
`succeeded` and once as `degraded`. Changes that arrive more than a day late aren't
counted, so that a poller's first look at a repo is no burst. `increase()` misses the very
first change of a service that wtc has never seen in an environment.

### Queries to start with

```promql
# Deploys to prod per day, by service
sum by (service) (increase(wtc_changes_total{kind="deploy", env="prod", status="succeeded"}[1d]))

# How old is what runs in prod?
time() - wtc_deployment_timestamp_seconds{env="prod"}

# Average build time over a week, by service
sum by (service) (increase(wtc_change_duration_seconds_sum{kind="build"}[7d]))
  / sum by (service) (increase(wtc_change_duration_seconds_count{kind="build"}[7d]))

# Your own error rate, with the version that runs (if your metric has the same service names)
sum by (service) (rate(http_requests_total{status=~"5.."}[5m]))
  * on (service) group_left (version) topk by (service) (1, wtc_deployment_info{env="prod"})
```

For deploy markers in Grafana, add an annotation with
`changes(wtc_deployment_timestamp_seconds{env="prod"}[$__interval]) > 0`, or let wtc
[send annotations](notifications.md), which have the exact time and the title.

## wtc itself

| Metric | Labels | Meaning |
|---|---|---|
| `wtc_build_info` | `version`, `goversion` | Always 1: the version of wtc |
| `wtc_ingested_total` | `source` | Events stored as **new** rows |
| `wtc_deduped_total` | `source` | Deliveries merged into an existing row (poller sweeps, redeliveries, status updates) |
| `wtc_suppressed_total` | `source` | Repeats dropped inside a suppression window (Flux, Argo CD) |
| `wtc_filtered_total` | `source` | Events dropped by an allow or deny list (Flux, Argo CD) |
| `wtc_refused_total` | `source` | Deliveries turned away, mostly for a wrong signature or token |
| `wtc_mapping_errors_total` | `source` | Mapping webhook templates that failed; the sender can retry |
| `wtc_last_event_timestamp_seconds` | `source` | When the latest event from a source was |
| `wtc_poll_failing_repos` | `source` | Repos that the latest sweep couldn't read |
| `wtc_poll_interval_seconds` | `source` | Time between two sweeps |
| `wtc_poll_last_success_timestamp_seconds` | `source`, `repo`, `resource` | When each repo was last read, whether or not anything was new |
| `wtc_poll_requests_remaining` | `source` | Requests left until GitHub (per hour) or GitLab (per minute) refuses more |
| `wtc_notify_sent_total`, `wtc_notify_failed_total` | `notification`, `sink` | Notifications sent, and attempts that failed |
| `wtc_notify_dropped_total` | `notification`, `sink`, `reason` | Notifications that were lost |
| `wtc_notify_waiting` | | Notifications in the queue, which holds 256 |
| `wtc_doctor_findings` | `check` | What `wtc doctor` has to say, such as `unmapped`, `refused` or `unheard`; 0 when all is well |
| `wtc_events`, `wtc_oldest_event_timestamp_seconds` | | How much the ledger holds, and how far it goes back |
| `wtc_db_size_bytes` | `backend` | Size of the database. MySQL updates its own figure once a day |
| `wtc_writes_waiting` | | Events waiting for the only writer |
| `wtc_write_duration_seconds` | | Histogram of how long the database took to store an event |
| `wtc_write_errors_total` | | Events that the database didn't take |
| `go_sql_*` | `db_name` | Connections to the database, `read` and `write` |
| `wtc_retention_deleted_total`, `wtc_retention_last_success_timestamp_seconds` | | The [prune job](retention.md); 0 when it hasn't run since the start |
| `wtc_http_request_duration_seconds` | `path`, `method`, `status` | Histogram of requests; `path` is the route (`/api/v1/where/{ref}`) |
| `wtc_sse_connections` | | Open live views |
| `wtc_report_success`, `wtc_report_duration_seconds` | `report` | Whether the numbers from the ledger could be read, and how long it took. The metrics of a report that fails are missing |
| `wtc_report_timestamp_seconds` | | When they were read |

The usual `go_*` and `process_*` metrics are there, too. Expect about 25 series per service
that runs in three environments.

## Scrape config (bearer-authed, main port)

```yaml
scrape_configs:
  - job_name: wtc
    metrics_path: /metrics
    honor_labels: true      # wtc's "service" is yours, not the scrape target's
    authorization:
      type: Bearer
      credentials: <a token from auth.read_tokens>
    static_configs:
      - targets: ["wtc:8484"]
```

`honor_labels` matters where the scrape job has a `service` or `env` label of its own, as
with the Prometheus Operator. Without it, `service="api"` becomes `exported_service="api"`.
The chart's ServiceMonitor sets it.

## Separate unauthenticated listener (in-cluster only)

Set `metrics.listen` to open a second listener that serves **only** `/metrics`,
with no auth. Keep it in-cluster behind a NetworkPolicy — never route it through
the ingress.

```yaml
metrics:
  listen: ":9091"     # empty (default) = no extra listener; /metrics stays on :8484 bearer-authed
```

Env override: `WTC_METRICS_LISTEN=:9091`. A configured listener that cannot bind
is fatal, like the main one — silently running without metrics defeats the point
of asking for them.

## Helm

```yaml
metrics:
  port: 9091                   # shipped default. <n> = unauth listener on <n>; 0 = main port only (bearer).
  serviceMonitor:
    enabled: false
    interval: 30s
    labels: {}                 # e.g. {release: kube-prometheus-stack} for Prometheus discovery
  scrapeAnnotations: false     # prometheus.io/* pod annotations (only with metrics.port set)
```

Two scrape models:

1. **`metrics.port: 9091` (shipped default)** — wtc opens the unauthenticated
   listener, the chart adds a `metrics` container/Service port (ClusterIP, so
   in-cluster only), and the ServiceMonitor scrapes it without credentials.
   Annotation-based discovery (`scrapeAnnotations: true`) is available in this
   model only — annotation scrapes cannot carry bearer auth.
2. **`metrics.port: 0`** — no extra listener; scrape the main port. The
   ServiceMonitor reads the bearer token from the `existingSecret` key named by
   `serviceMonitor.tokenKey` (default `WTC_API_TOKEN`), so `existingSecret` is
   **required** when `serviceMonitor.enabled` in this model (the chart errors
   otherwise). Set `tokenKey: WTC_READ_TOKEN` so Prometheus can't change anything.

The ServiceMonitor selector matches only the API Service; the portal `-ui`
Service carries a different name label and is never scraped.

## Example alerts

```yaml
groups:
  - name: platform
    rules:
      - alert: DeployFailed
        expr: wtc_deployment_failed{env="prod"} == 1
        for: 15m # time for a retry or a rollback
        annotations:
          summary: "The latest deploy of {{ $labels.service }} to {{ $labels.env }} failed, and none has worked since"

      - alert: DeployOverdue
        expr: sum by (check, env, service) (wtc_overdue{check=~"not_deployed|not_finished"}) > 0
        annotations:
          summary: "{{ $labels.service }} in {{ $labels.env }}: {{ $labels.check }}; wtc overdue says more"

      - alert: ChangesWaitTooLong
        expr: time() - wtc_pending_oldest_timestamp_seconds{to="prod"} > 14 * 86400
        annotations:
          summary: "{{ $labels.service }} has changes in {{ $labels.from }} that were merged {{ $value | humanizeDuration }} ago"

      - alert: ChangeFailureRateHigh
        expr: wtc_dora_change_failure_ratio{env="prod"} > 0.3 and wtc_dora_deployments{env="prod"} >= 10
        annotations:
          summary: "{{ $value | humanizePercentage }} of the deploys to {{ $labels.env }} went wrong in the last 30 days"

  - name: wtc
    rules:
      - alert: WtcDown
        expr: up{job="wtc"} == 0
        for: 5m

      - alert: WtcPollFails
        expr: wtc_poll_failing_repos > 0
        for: 30m
        annotations:
          summary: "wtc can't read {{ $value }} repos from {{ $labels.source }}; wtc doctor says why"

      # The token's limit is nearly used up; at 0 the poller waits until it is reset.
      - alert: WtcPollQuotaLow
        expr: wtc_poll_requests_remaining{source="github"} < 500
        for: 5m

      # A wrong secret on either side: these events are lost.
      - alert: WtcRefusesDeliveries
        expr: increase(wtc_refused_total[15m]) > 0 or increase(wtc_mapping_errors_total[15m]) > 0

      # For a source that reports every day. wtc_overdue{check="quiet"} goes by what is usual.
      - alert: WtcSourceSilent
        expr: time() - wtc_last_event_timestamp_seconds{source="flux"} > 86400

      - alert: WtcEventsWithoutEnvironment
        expr: wtc_doctor_findings{check="unmapped"} > 0
        for: 1h
        annotations:
          summary: "{{ $value }} events of the last day have no environment; wtc doctor names them"

      - alert: WtcLosesNotifications
        expr: increase(wtc_notify_dropped_total[15m]) > 0

      - alert: WtcReportFails
        expr: wtc_report_success == 0
        for: 10m
        annotations:
          summary: "wtc can't read {{ $labels.report }} from the ledger, so these metrics are missing"
```

wtc can send some of this itself, without Prometheus: see [notifications](notifications.md).
