# Wiring Argo CD notifications

Argo CD's notifications-controller pushes sync/health events to wtc from
inside the cluster — outbound only, works in fully private deployments.
Unlike Flux, Argo has **no fixed webhook schema**: the body is templated by
the operator, so wtc ships the template:
[`argocd-notifications.yaml`](argocd-notifications.yaml) IS the
contract `/ingest/argocd` parses. Verified against Argo CD v3.4 and v3.6 with
captured deliveries.

## 1. Config (wtc side)

```yaml
sources:
  argocd:
    webhook_secret: ${WTC_ARGOCD_WEBHOOK_SECRET}
    suppression_window: 10m   # drop resync re-notifications of the same (app,revision,phase|health)
```

Unset secret ⇒ `/ingest/argocd` fails closed (503).

### Scope: only track the apps you care about

Restrict which Applications enter the ledger with an allow/deny list matched on
**raw facts** (`namespace` = destNamespace, `object_name` = app name,
`object_kind` = `Application`, `project`). Empty ⇒ ingest every notification.

```yaml
sources:
  argocd:
    webhook_secret: ${WTC_ARGOCD_WEBHOOK_SECRET}
    suppression_window: 10m
    scope:
      allow:                          # empty ⇒ ingest everything
        - { project: "team-a" }       # fields within an entry are AND
        - { object_name: "payments-*" }
      deny:                           # deny wins over allow
        - { object_name: "*-preview" }
```

**Deny wins** over allow; empty `allow` allows all; empty `deny` denies none;
fields within an entry are AND, entries are OR; globs are `*`/`**`. Dropped
events are never stored (counted by `wtc_filtered_total{source="argocd"}`); a
bad pattern or an all-empty entry fails `wtc serve` at startup. It is a scope
declaration, not a query filter — Argo has no poller, so widening it later does
not recover past events.

Auth is a **static shared secret** sent verbatim as the `X-WTC-Token` header
and compared constant-time — Argo's notification templates cannot compute a
body HMAC like Flux's generic-hmac provider. Treat the value like a password;
it is deliberately excluded from capture-mode header dumps.

## 2. Cluster side

Argo CD already has the Secret and the ConfigMap that notifications are set up in, so
these steps add to them. **Don't use `kubectl apply` here**, with or without
`--server-side`: it can delete notifications you already have.

1. **The token**, the same value as `webhook_secret`:

   ```bash
   kubectl -n argocd patch secret argocd-notifications-secret --type merge \
     -p '{"stringData":{"wtc-token":"'"$ARGOCD_TOKEN"'"}}'
   ```

2. **The template and its triggers.** In
   [`argocd-notifications.yaml`](argocd-notifications.yaml), set the `url` under
   `service.webhook.wtc` to wtc's base URL as that cluster reaches it, such as
   `http://wtc.wtc.svc.cluster.local:8484` or your ingress. Then:

   ```bash
   kubectl -n argocd patch configmap argocd-notifications-cm --type merge \
     --patch-file docs/setup/argocd-notifications.yaml
   ```

3. **Which apps report.** See whether you have subscriptions already:

   ```bash
   kubectl -n argocd get configmap argocd-notifications-cm -o jsonpath='{.data.subscriptions}'
   ```

   - It prints nothing: make every Application report to wtc.

     ```bash
     kubectl -n argocd patch configmap argocd-notifications-cm --type merge \
       --patch-file docs/setup/argocd-subscriptions.yaml
     ```

   - It prints yours: add the entry in
     [`argocd-subscriptions.yaml`](argocd-subscriptions.yaml) to them, with
     `kubectl -n argocd edit configmap argocd-notifications-cm`.
   - To choose the apps one by one, skip both and annotate each Application:

     ```yaml
     notifications.argoproj.io/subscribe.wtc-sync-succeeded.wtc: ""
     notifications.argoproj.io/subscribe.wtc-sync-failed.wtc: ""
     notifications.argoproj.io/subscribe.wtc-sync-running.wtc: ""
     notifications.argoproj.io/subscribe.wtc-deployed.wtc: ""
     notifications.argoproj.io/subscribe.wtc-health-degraded.wtc: ""
     ```

If Argo CD itself is managed from git or with its Helm chart, put the same entries
there instead.

**wtc's certificate comes from an internal CA?** Argo CD has to trust it: add an entry
named after wtc's host, such as `wtc.example.com`, with the CA's certificate (PEM) to the
ConfigMap `argocd-tls-certs-cm`, then run
`kubectl -n argocd rollout restart deploy/argocd-notifications-controller`.

### Updating an older template

`wtc doctor` says when the template in Argo CD is out of date. Do step 2 again; the
token and your subscriptions stay as they are. Templates from before wtc 0.52 don't say
which commit was synced, only which one Argo CD wants. For an app that is synced by hand,
that can be a commit nobody has deployed yet, so wtc then leaves the commit out unless
the sync has just finished. Versions before 0.52 reported it as deployed; entries
recorded that way stay in the ledger.

Templates that don't send `deletedAt` never report a deleted app, so its services seem to
run on. `wtc doctor` says so, too. For apps that were deleted before you updated, use
`wtc record --kind removal --env <env> --service <service> --status succeeded --title "..."`.

The triggers were called `on-…` before 0.52 and are `wtc-…` now. Old subscriptions keep
working, because the old triggers are still there and send the new template. To move to
the new ones, do step 3 again if your subscriptions came from wtc's file; otherwise
change the names in your subscriptions or annotations.

Gotchas the shipped files already handle (all found by live-testing — keep
them if you adapt them):

- Argo CD's install manifest needs `kubectl apply --server-side` (the
  ApplicationSet CRD blows the client-side annotation limit).
- Webhook subscription recipients are the *name* half of
  `service.webhook.<name>` (`wtc`), not `webhook:wtc` — the wrong form fails
  with only a controller-log line, no delivery ever attempted.
- Trigger `when` clauses need `?.` after `status`, `operationState` and `health` —
  all are absent on a brand-new app, and the controller logs an error for each trigger
  without the guard.
- The triggers have names of their own (`wtc-…`): `on-sync-failed` and the like are in
  Argo CD's catalog, and may already send your team's messages.
- `index .app.metadata.labels "env"` hard-errors on apps with no labels at
  all (untyped nil, not an empty map); the template guards with
  `{{if .app.metadata.labels}}`.

## 3. Rules that make Argo events useful

One Argo instance manages many clusters and its "cluster" is a destination
*server URL* — so env inference **never** uses cluster=env (unlike Flux).
The shipped tiers: explicit `env` app label > destination namespace >
app-name suffix. Unmatched apps land `env=""` and show up in `wtc doctor` —
wtc never guesses.

If you run **one Argo per env** instead of one Argo for all, set the template's
`cluster` field to a stable per-instance name (`argo-dev`, …) — it's a static
literal you fill in, since Argo can't emit its own identity. That gives a
cluster tier for env inference (`match: { source: argocd, cluster: argo-dev }
→ set: { env: dev }`) and populates the `cluster` facet. See
[multi-cluster.md](multi-cluster.md) §4. A single-Argo install leaves it unset.

```yaml
rules:
  - match: { source: argocd }
    set:   { env: "{{ .EnvLabel }}" }    # no label → empty render → tier falls through
  - match: { source: argocd, namespace: prod }
    set:   { env: prod }
  - match: { source: argocd, object_name: "*-prod" }
    set:   { env: prod, service: '{{ trimSuffix .ObjectName "-prod" }}' }
  - match: { source: argocd }
    set:   { service: "{{ .ObjectName }}" }
```

(Repeat the namespace/suffix pairs for staging/dev — full block in SPEC §2.)
Also available to templates: `.Project`, `.DestServer`, `.SourcePath`,
`.Cluster` (the per-instance label above, empty unless set).

## 4. Verify

```bash
argocd app sync <app>        # or the kubectl fallback below
wtc log --env <env> --kind deploy --since 10m
```

No `argocd` CLI session? Trigger a sync with kubectl alone:

```bash
kubectl -n argocd patch application <app> --type merge \
  -p '{"operation":{"sync":{"revision":"HEAD"}}}'
```

## 5. Troubleshooting

- **First diagnostic, always** — the notifications-controller log says which
  triggers fired, which deliveries were attempted, and why templating failed:

  ```bash
  kubectl -n argocd logs deploy/argocd-notifications-controller
  ```

- **"It notified once, then never again":** the controller records sent
  notifications in a `notified.notifications.argoproj.io` annotation on the
  Application (keyed by trigger+condition hash). Clear it to force re-sending:

  ```bash
  kubectl -n argocd annotate application <app> notified.notifications.argoproj.io-
  ```

- **No delivery attempted at all:** check the recipient format (`wtc`, not
  `webhook:wtc`) and the trigger `when` guards — both fail with only a log
  line (see the gotchas in §2).

## Behavior notes (from captured payloads)

- The commit in `ref` is the one the last sync applied (`syncedRevision`), not the one
  Argo CD wants (`revision`) —
  `wtc where <sha>` reports Argo-applied envs exactly like Flux reconciles,
  in the same picture.
- `operationPhase` mapping: `Running` → started, `Succeeded` → succeeded,
  `Error` **and** `Failed` → failed. A sync that never starts applying (bad
  path, unresolvable revision) reports `Error`, not `Failed` — observed live.
- `healthStatus: Degraded` wins over the phase and upserts the sync
  operation's own row to status `degraded` — the notification carries the
  *previous* sync's phase and `startedAt` (which keys it to that row), so the
  degradation is stamped with receipt time. **Recovery on the SAME revision
  is invisible by design**: `degraded` outranks the terminal statuses, so
  nothing lower can overwrite that row — expect recovery to show as the next
  operation's row (a retry or a new revision), and treat a lingering
  `degraded` row as "this deploy went bad", not "still bad now".
- A deleted app is recorded as `removal`, and its service no longer counts as running
  there, unless another app of the same service still is. That happens when the deletion
  begins; Argo CD doesn't say when it is done, or that it hangs.
- If an app is deleted without its resources (`--cascade=false`, or no
  `resources-finalizer.argocd.argoproj.io`), they keep running, and wtc says so.
- One row per sync **operation** (`app`+`startedAt`, and `cluster` when set): a Running →
  Succeeded/Error transition updates its row in place, while a *retry* of the
  same revision is a new operation → a new row — the ledger shows the failed
  attempt AND the successful retry.
- Identity fields (`env`, `service`, `actor`, …) on a completed row never
  regress — rows are historical facts (non-empty-wins merge, SPEC §1).
  Post-completion changes appear as new rows via the per-operation key.
- Argo *can* re-notify on resyncs of an unchanged revision (fresh operation
  timestamps defeat its rendered-body hash dedup — observed live), and the
  suppression window sheds those; even disabled, the dedup upsert stores one
  row per operation. But the inverse limitation also holds: the controller's
  `notified.notifications.argoproj.io` annotation is keyed by
  trigger+condition hash, so a fast resync whose `Running` phase the
  controller never observed may send **nothing at all** — wtc can miss a
  legitimate same-revision resync entirely. That is an Argo-side limitation,
  not a wtc dedup artifact.
- `triggeredBy` is only populated for syncs initiated through the Argo
  API/UI with a logged-in user; controller- or kubectl-driven syncs report
  actor `argocd`.
- Apps with several sources (2.6+), such as a chart from a Helm repo with values from
  git: the first revision that is a commit lands in `ref`, with the repo it is from.
  All revisions are kept in the payload.
