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
| `wtc_environment_order` | `env` | Place in the promotion order, from 1. To sort by; environments without a place come last |
| `wtc_pending_changes` | `from`, `to`, `service` | Changes in one environment that the next one lacks, as in `wtc pending`. Missing when wtc doesn't know the commits, or the service was never deployed to the next one |
| `wtc_pending_oldest_timestamp_seconds` | `from`, `to`, `service` | When the oldest of them was merged |
| `wtc_overdue` | `check`, `env`, `service`, `source` | What should have happened by now, as in [`wtc overdue`](overdue.md): `not_deployed`, `not_finished`, `not_fetched`, `not_updated`, `blocked`, `stopped`, `waiting`, `quiet` |
| `wtc_dora_deployments` | `env` | Deploys of the last 30 days that brought another version |
| `wtc_dora_change_failure_ratio` | `env` | Share of them that failed or caused trouble, 0 to 1 |
| `wtc_dora_time_to_restore_seconds` | `env` | Average time that an alert fired, last 30 days |
| `wtc_dora_lead_time_median_seconds`, `wtc_dora_lead_time_p90_seconds` | `env` | From push or build to deploy, last 30 days. Changes to manifests [don't count](dora.md#what-it-measures) |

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
| `wtc_events`, `wtc_oldest_event_timestamp_seconds` | | How much the ledger holds, and how far it goes back, apart from what [stays longer](retention.md#what-stays) |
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
  prometheusRule:
    enabled: false             # see Alerts below
  dashboards:
    enabled: false             # see Dashboards below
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

## Dashboards

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="../assets/grafana-dark.webp">
  <img src="../assets/grafana-light.webp" alt="The Deployments dashboard in Grafana: failed and overdue deploys, the version of each service in dev, staging and prod, deploys over a week by outcome, DORA metrics, and changes that wait to be promoted">
</picture>

Two dashboards for Grafana are in [`deploy/helm/wtc/files/dashboards`](../../deploy/helm/wtc/files/dashboards):

- **wtc / Deployments**: failed deploys and what is overdue, the version of each service
  in each environment, deploys over time, what waits to be promoted, the DORA metrics, and
  the slowest builds. For all environments and services, or those you pick.
- **wtc / Health**: sources and what is wrong with them, `wtc doctor`'s findings, events
  over time, the database, notifications, slow requests, memory and CPU.

With the Helm chart, let the sidecar of Grafana load them. The one in kube-prometheus-stack
does without further settings:

```yaml
metrics:
  dashboards:
    enabled: true
```

Elsewhere, use **Dashboards → New → Import** in Grafana and upload the files. Pick your
Prometheus at the top of the dashboard.

## Alerts

[`deploy/helm/wtc/files/alerts.yaml`](../../deploy/helm/wtc/files/alerts.yaml) has rules
for both kinds of metrics:

| Alert | Fires when |
|---|---|
| `DeployFailed` | the latest deploy to production failed 15 minutes ago, and none has worked since |
| `DeployMissing` | a version was merged for an environment and not deployed in the usual time |
| `RunNeverFinished` | a build or deploy takes much longer than usual |
| `FluxSourceFailing` (warning) | Flux can't fetch a source for over 15 minutes, so nothing new gets deployed from it |
| `FluxImageUpdateFailing` (warning) | A Flux `ImageUpdateAutomation` has failed for over 15 minutes, so new images don't get there |
| `FluxDependencyNotReady` (warning) | Kustomizations or HelmReleases have waited for a dependency for over 15 minutes |
| `FluxStoppedReconciling` (info) | a Kustomization reports no more runs, so it may be suspended |
| `PromotionOverdue` (info) | the newest version waits for the next environment for longer than usual |
| `ChangeFailureRateHigh` (info) | over 30 % of at least 10 production deploys in 30 days went wrong |
| `WtcDown` | Prometheus can't reach wtc |
| `WtcSourceQuiet` | nothing came from a source for much longer than usual |
| `WtcPollFails` | a poller can't read some repos |
| `WtcPollQuotaLow` (info) | the hourly limit of GitHub's API is nearly used up |
| `WtcRefusesDeliveries` | deliveries come with a wrong key or token, or a mapping fails |
| `WtcDoctorFindings` (info) | `wtc doctor` finds something else |
| `WtcLosesEvents`, `WtcLosesNotifications` | the database didn't take events, or wtc gave up on a notification |
| `WtcReportFails` | wtc can't read some of its numbers from the ledger |

What is usual comes from the last 30 days, see [overdue.md](overdue.md). With the Helm chart
and the Prometheus Operator:

```yaml
metrics:
  serviceMonitor:
    enabled: true
    labels: {release: kube-prometheus-stack}
  prometheusRule:
    enabled: true
    labels: {release: kube-prometheus-stack}
    environments: prod|production|prd|live   # whose failed deploys matter
    disabled: []                             # e.g. [ChangeFailureRateHigh]
```

Elsewhere, list the file under `rule_files` in the config of Prometheus. `WtcDown` expects
the scrape job to be called `wtc`.

All of them have the label `origin: wtc`. When Alertmanager sends such an alert back to wtc
([alertmanager.md](alertmanager.md)), it isn't recorded: it only says what the ledger knows,
and would count as an incident of the service it names. Keep the label if you write your
own rules with these metrics.

wtc can tell some of this itself, without Prometheus: see [notifications](notifications.md).
