# Notifications — push, don't just store

wtc can push change events out as they land: one subscription engine, three
sink types, plus a pull-based Atom feed. Notifications fire on **new events**
and on **status transitions** (a deploy's row upserting `started → failed`
fires a `status: failed` subscription), and never on redeliveries that change
nothing — idempotency comes from the same rank-guarded upsert that keeps the
ledger to one row per logical change.

A deploy or build is announced once, when it has ended. To hear when it begins, too,
subscribe to `status: started` or to `status: "*"`. Alerts are announced when they start
firing and when they resolve.

What a poller looks up at the first start is history, and isn't sent. Neither is anything older
than a day, but for an alert that still fires. If wtc was down for a while, messages about that
time say how long ago it was.

## Subscriptions

```yaml
notifications:
  # Slack message for every prod deploy or rollback
  - name: prod-deploys
    match:
      env: prod
      kind: deploy            # rollbacks, too; `rollback` is only those
    sink:
      type: slack
      url: ${WTC_NOTIFY_SLACK}   # incoming-webhook URL — a secret, use ${VAR}

  # Page-worthy: anything failing anywhere. In Slack, also when it works again
  - name: failures
    match:
      status: failed
    sink:
      type: webhook
      url: https://automation.internal/hooks/wtc
      token: ${WTC_NOTIFY_WEBHOOK_TOKEN}   # optional; sent as Authorization: Bearer

  # Alerts, with what probably set them off
  - name: prod-alerts
    match:
      env: prod
      kind: alert
      status: started         # leave out to hear when they resolve, too
    sink:
      type: slack
      url: ${WTC_NOTIFY_SLACK}

  # Overlay deploys on Grafana dashboards
  - name: grafana-overlay
    match:
      kind: deploy
    sink:
      type: grafana-annotation
      url: https://grafana.internal        # base URL; wtc appends /api/annotations
      token: ${WTC_GRAFANA_SA_TOKEN}       # service-account token, role Editor
      tags: [deploys]                      # extra tags; wtc always adds
                                           # "wtc", the kind, env:<env>, service:<svc>
```

- `match` fields (`env`, `service`, `repo`, `kind`, `status`) use the same
  glob dialect as `rules[].match`: `*` is one segment, `**` any depth. Empty fields are
  unconstrained; an empty
  match subscribes to everything. Matching runs against the **post-merge
  row**, so a lifecycle completion that omits env still matches `env: prod`
  via what the ledger kept. A pull request that changes several environments or
  services matches if one of them does; `env`, `service` and `owner` then have to fit
  the same one, and it is sent once.
- Config is validated at startup: an unknown sink type or missing URL/token
  fails `wtc serve`, never a delivery.
- Sink URLs and tokens are secrets: masked in `wtc config` and `/api/v1/config`.

## Deploys name what they brought

```
• [prod] deploy api 103-d129238 succeeded — Fix the price cache (#6 by bob) and 2 more
• [prod] rollback api 101-08f50e5 by dave succeeded — back to List orders (#1 by alice)
```

That is the version, the newest pull request in it that wasn't there before, with a link,
and how many others came with it. If only the manifests changed, it is the pull request to
those. This works for Flux, Argo CD and `wtc wrap`; a title from `wtc record` or
`/ingest/generic` stays as you wrote it.

Flux can deploy a pull request before the poller has heard that it was merged. Messages to
Slack and Grafana about a deploy that went well then wait for it, for two
`poll_interval`s at most. Failures and webhooks never wait.

## Alerts name their likely cause

When an alert starts firing, its notification says what changed before it and
which version ran without trouble:

```
• [prod] alert api firing — HighErrorRate: 6% of requests to api fail
> Likely cause: deploy api 102-3daa59b, Cache prices (#4 by bob), 12 min before · same environment, same service
> Last version without alerts: 101-08f50e5, ran 3 days
> Investigate
```

This needs no setting: every subscription that matches a firing alert gets it.
Set `server.portal_url` (or `WTC_PORTAL_URL`) to the address where you open the
portal, and "Investigate" links to the alert there. `wtc show <alert-id>` says the same in
the terminal.

- **Likely cause** uses the ranking of
  [`wtc blast`](alertmanager.md#incident-forensics-from-alert-to-cause) over the 2
  hours before, but is stricter. It only names a deploy, rollback, removal, or config, infra
  or manual change in the alert's environment. If the alert has no environment, it
  goes by service. It is correlation, not proof. When nothing fits, the message says
  so: "No change to prod in the 2 h before."
- **Last version without alerts** is the newest earlier version of that service in
  that environment during which no alert on the service began. Nobody checked that it
  was good. It is left out when there is none, or when the cause isn't a deploy.
- The cause can only be as fresh as the ledger. A change that a poller reports after
  the alert was sent isn't in the message, but it is in the portal.

It works best when alerts carry a `service` and an environment; see
[alertmanager.md](alertmanager.md).

## Failures say why

When something fails, the Slack message says why, and which version worked before:

```
• [prod] deploy worker 102-6e6e3ca failed — Batch the exports (#12 by carol)
> Why: health check failed after 5m0s: timeout waiting for: [Deployment/prod/worker …
> Last one that worked: 101-1c1b4bc, 23 h before
```

The reason is what the source sent, put on one line and cut to 300 characters.
`wtc show <event-id>` and the portal have all of it. Flux and `wtc wrap` send one
without any setup, Argo CD with the current [template](argocd.md), and
`wtc record --reason` or `details.message` on `/ingest/generic` add your own.

When a later deploy works, the message about it says so, also to a subscription with
`status: failed`, which gets no others about deploys that worked:

```
• [prod] deploy worker 103-d129238 succeeded — Smaller batches (#13 by carol)
> Works again, it was broken for 25 min
```

Webhooks and Grafana with `status: failed` only hear of failures.

Secrets that wtc recognizes are removed before anything is stored, but an error
message can still name internal hosts and settings. To keep reasons out of a channel:

```yaml
    sink:
      type: slack
      url: ${WTC_NOTIFY_SLACK}
      omit_reason: true
```

Webhooks get no reason; they can fetch `/api/v1/events/<id>`.

## Things that didn't happen

`kind: overdue` subscribes to promotions that never arrived, runs that never finished,
what Flux can't fetch, image tags that it can't update, what waits for a dependency,
Kustomizations that stopped reconciling, versions that wait too long and sources that went
quiet, instead of to events.
See [overdue.md](overdue.md).

## Sinks

**slack** — posts one mrkdwn message per event to an incoming webhook
(`api.slack.com` → "Incoming Webhooks"). Same webhook kind as the digest;
use a channel like `#deploys`.

**webhook** — POSTs JSON to any endpoint:

```json
{
  "notification": "failures",
  "transition": true,
  "event": { "id": "01J…", "env": "prod", "kind": "deploy", "status": "failed", "...": "…" }
}
```

`transition: true` means a status change on an existing row (vs first
sighting). `event` is the normalized row without the raw payload; fetch
`/api/v1/events/<id>` if you need more. A deploy or rollback says in `event.deployed` what it
brought, as far as that is known when it is sent:

```json
{ "version": "102-3daa59b", "number": "#4", "title": "Cache prices", "author": "bob", "url": "https://github.com/acme/api/pull/4" }
```

A firing alert also carries `cause`, and `investigate_url` if `server.portal_url` is
set:

```json
{
  "cause": {
    "event": { "id": "01J…", "kind": "deploy", "deployed": { "version": "102-3daa59b", "...": "…" }, "...": "…" },
    "brought": 1,
    "reasons": ["12m0s before", "same env (prod)", "same service (api)", "deploy"],
    "others": 0,
    "window_ms": 7200000,
    "last_quiet_version": { "version": "101-08f50e5", "ran_ms": 262800000, "event": { "...": "…" } }
  },
  "investigate_url": "https://wtc.example.com/timeline?alert=01J…"
}
```

`event` is missing when no change fits, `brought` (the number of changes that came with
it) when that isn't known, and `cause` when the alert has neither an
environment nor a service.

**grafana-annotation** — POSTs to Grafana's `POST /api/annotations` so "what
changed" overlays dashboards (round-trip captured against Grafana 11.3.0;
fixtures in `testdata/grafana/`). Setup: Administration → Service accounts →
add account (role **Editor**) → add token. On a dashboard, add an annotation
query for tag `wtc` (or `env:prod`, or your extra tags) — deploys appear as
vertical markers.

## Delivery semantics

Best-effort, at-least-once: a bounded in-memory queue off the ingest path
(ingest is never blocked or slowed), 4 attempts with backoff (1s/4s/16s),
then the delivery is dropped and logged. Watch:

- `wtc_notify_sent_total{notification,sink}`
- `wtc_notify_failed_total` — failed attempts; alert on sustained rate
- `wtc_notify_dropped_total{reason="queue_full"|"retries_exhausted"}` — any
  increase is a lost notification

Queued deliveries are lost on restart (no durable outbox in v1). If a
notification is compliance-critical, consume the Atom feed or `/api/v1/events`
instead — the ledger itself is the durable record.

## Atom feed (pull)

`GET /feed` serves the latest events as Atom for feed readers — no sink
config needed. It takes the same filters as `/api/v1/events` (`env`, `service`,
`repo`, `kind`, `status`, …, each a comma-separated list, plus `since` and
`until`) and `limit` (default 50, max 200). Auth is any of wtc's tokens, accepted as a
`?token=` query parameter because feed readers can't set headers:

```
https://wtc.internal/feed?env=prod&kind=deploy&token=<read_token>
```

Entry ids carry the status (`urn:wtc:<id>:<status>`), so a status transition
shows up as a new entry instead of being swallowed by reader-side dedup. The
token ends up in your reader's config, so use one from `auth.read_tokens`: it can't
change anything. Take it out of the list to revoke it.
