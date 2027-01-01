# Wiring Alertmanager

Alerts become correlation anchors: `wtc blast <alert>` shows what changed
before an alert fired, the likely causes first. Alerts are `kind=alert` — they never appear
in `diff` or `where`.

## wtc side

Nothing to configure — `/ingest/alertmanager` uses the same bearer tokens as
the rest of `/api/*` and `/ingest/generic` (`auth.api_tokens`).

## Alertmanager side

Add a webhook receiver pointing at wtc, authenticated with an API token:

```yaml
receivers:
  - name: wtc
    webhook_configs:
      - url: http://wtc.wtc.svc.cluster.local:8484/ingest/alertmanager
        http_config:
          authorization:
            credentials: <one of auth.api_tokens>
route:
  receiver: wtc          # or add wtc as a continue: true sibling route
```

The safest shape is a `continue: true` sibling route, so wtc observes alerts
without stealing them from your paging receivers:

```yaml
route:
  routes:
    - receiver: wtc
      continue: true
      # optionally add matchers: [...] here — see below
    # ...your existing paging routes...
```

## Which alerts are worth sending

wtc attaches no meaning to what an alert is about — every delivered episode
is one `kind=alert` row, and `blast` correlates purely on *when* and *where*
(timestamp, env, service). So the useful dividing line is: **could a change
wtc knows about — a deploy, config change, infra change — plausibly have
caused this alert within hours?**

High signal (the kube-prometheus-stack names; map to your own rules):

- `KubePodCrashLooping` — a new image/config that crashes on boot
- `KubeContainerWaiting` — `ImagePullBackOff` / image not found: a bad tag
  reached the manifests
- `KubeDeploymentReplicasMismatch`, `KubeStatefulSetReplicasMismatch`,
  rollout-stuck style alerts — a rollout that never converged
- `KubePodNotReady` — failing readiness after a change
- app-level SLO alerts (error rate, latency burn) that
  [name their service](#which-service-and-env-an-alert-is-about) — the classic "regression
  shipped" signal

Low signal — capacity/hardware trends that a fresh change rarely explains:
node CPU/memory pressure, `NodeFilesystemSpaceFillingUp`, cert expiry,
backup-job failures, `Watchdog`/`InfoInhibitor` (never send these two — the
Watchdog fires forever by design and becomes a permanent timeline row).

A per-service `HighCpu`/`HighMemory` is the middle ground: as a *node* alert
it's noise, but about one service it catches "the new version eats CPU"
— send it if it pages you anyway.

Filtering is Alertmanager's job (wtc has no alert-side scope config). Either
enumerate the high-signal names:

```yaml
    - receiver: wtc
      continue: true
      matchers:
        - alertname =~ "KubePodCrashLooping|KubeContainerWaiting|KubeDeploymentReplicasMismatch|KubeStatefulSetReplicasMismatch|KubePodNotReady|HighErrorRate|LatencyBurn.*"
```

or just send everything that pages (`severity =~ "warning|critical"`) and let
retention handle volume — over-sending is harmless (rows, not pages);
under-sending costs you the anchor exactly when you need it.

You don't have to leave out the [alerts about wtc's own metrics](metrics.md#alerts): wtc
doesn't record what has the label `origin: wtc`.

One duplication note: if the Flux (or Argo CD) notification source is wired,
reconcile failures already land as first-class `deploy/failed` events —
Prometheus alerts *about* Flux objects (`HelmReleaseNotReady`-style) add a
second, less precise row for the same fact. Skip them.

## Behavior (from a captured Alertmanager 0.33 payload)

- One event per alert **episode**, keyed `am:<fingerprint>:<startsAt>`:
  a `firing` delivery lands `started`, the later `resolved` delivery upserts
  the same row to `succeeded` with `duration = endsAt − startsAt`.
- `cluster` and `namespace` come from the alert's labels, and the service, too: see below.
  `env` is only set by a rule.

## Which service and env an alert is about

Without either, `wtc blast` can only go by the time. The service is the first of these that
there is:

1. **The label `service` that your rule sets.** Prometheus puts a `service` on alerts as
   well, the one that it scraped, and wtc tells them apart: it ends with what is in `job`, or
   is an exporter such as kube-state-metrics.
2. **What one of wtc's `rules` says.** They see the workload as `object_kind` and
   `object_name`, the name of the alert as `event`, and all labels in templates.
3. **The workload that the alert names**, in `deployment`, `statefulset`, `daemonset`,
   `cronjob`, `job_name`, `horizontalpodautoscaler`, `workload` or `pod`. So
   `KubePodCrashLooping` for `checkout-api-55df46b8f7-6mcs8` is about `checkout-api`.
4. **What Prometheus scraped**, if that isn't an exporter.

An env needs a rule, like that of a deploy. And a workload that isn't called like its service
needs one, too:

```yaml
rules:
  - match: { source: alertmanager, cluster: prod }      # one cluster per env
    set:   { env: prod }
  - match: { source: alertmanager, namespace: "shop-*" } # one namespace per env
    set:   { env: '{{ trimPrefix .Namespace "shop-" }}' }
  - match: { source: alertmanager }                     # your alerts have a label env
    set:   { env: "{{ .Labels.env }}" }
  - match: { source: alertmanager, object_kind: Deployment, object_name: "*-web" }
    set:   { service: '{{ trimSuffix .ObjectName "-web" }}' }
```

The names of envs have to be those that your deploys have. `wtc explain <alert-event-id>`
says where each value came from.

## An alert that never ends

If wtc is down when Alertmanager reports that an alert is over, wtc never hears of it, and
the alert fires for good. `wtc resolve` lists the alerts that fire, and ends those that you
name:

```bash
wtc resolve                                       # which ones fire, with their ids
wtc resolve 01KXGA0ZP6QQ9M129XYAR1KTSY            # it is over, nobody knows since when
wtc resolve 01KXGA0ZP6QQ9M129XYAR1KTSY --at 2h    # it ended 2 hours ago
```

In the portal, it is **Mark as over**, on the Handoff page and next to an alert that you
investigate. Either way, you need a token that may write.

Without a time, the alert has no duration and doesn't count for the time to recover in
`wtc dora`. If you were wrong, the alert comes back with Alertmanager's next reminder
(`repeat_interval`), and if the real end arrives after all, that one counts.

## Incident forensics: from alert to cause

Anchored on an alert, `wtc blast` scores every change in the preceding window as a
suspect. It uses a fixed, documented heuristic (recency, same env as the hard signal, same
service, kind weight, a bump for failed/degraded changes), deterministic and never ML. The
merge of a promotion is no suspect of its own next to the deploy that it led to:

```bash
# 1. the alert fires — find it
wtc log --kind alert --since 2h

# 2. rank what likely caused it (id from step 1)
wtc blast <alert-event-id>                  # default --window 2h; Tab lists the newest alerts
#   SCORE  TIME      ENV   KIND    STATUS     SERVICE  VERSION      TITLE                     WHY
#   92     01:20:34  prod  deploy  succeeded  api      102-3daa59b  Cache prices (#4 by bob)  12m before · same env (prod) · same service (api) · deploy

# 3. trace the top suspect end to end
wtc where <suspect-sha-or-tag>

# the reverse question — "did my deploy cause noise?"
wtc blast <deploy-event-id> --window 1h     # alerts that fired after it
```

`wtc show <alert-event-id>` names only the likely cause. When the first suspect is a
deploy, `wtc blast` ends with the last version of that
service that ran there without an alert, a candidate to go back to. To get both
with the alert itself, see
[notifications.md](notifications.md#alerts-name-their-likely-cause).

Both commands look back from when the alert began, also once it has resolved, so
a deploy made while it was firing is never listed as a cause.

An alert whose `env` was never inferred (check `wtc doctor`) disables the
same-env signal — the output says so; pass `--env` to restore it. A bare
RFC3339 instant works as the anchor too (`wtc blast 2026-07-18T12:00:00Z
--env prod`). The portal shows the same ranking on the
Timeline when you investigate an alert.
