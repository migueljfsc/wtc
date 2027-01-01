# wtc — vendor-neutral change ledger ("git log for production")

> Working name `wtc` ("what the change" / "what changed"). Rename is a find-replace; do not bikeshed it mid-build.

## Mission

A single self-hosted binary that ingests change events (CI builds, GitOps reconciles, helm/terraform runs, manual changes) from heterogeneous sources, normalizes them into one schema, and answers three questions fast:

1. **What changed?** — `wtc log --env prod --since 2h`
2. **Where is this commit?** — `wtc where <sha>` (build → PR merged → reconciled per env)
3. **How do two environments differ right now?** — `wtc diff staging prod`

Differentiator: vendor-neutral, self-hosted, CLI-first. New Relic, Datadog, and Harness sell change tracking locked inside their platforms. Nothing neutral, standalone, and open exists. That neutrality is the product; never add a hard dependency on any single vendor's ecosystem.

## Operator context (the first user — build for this stack first)

- CI: GitHub Actions. Terraform runs in CI only (never locally).
- Deploys:
  - Feature branches: manual/scripted `helm install` into ephemeral envs (e.g. `pr-123`).
  - dev: Flux image automation auto-commits new image tags; Flux reconciles.
  - staging/prod: a human opens a PR bumping the image tag; merge → Flux reconciles.
- Repo layout: **microservices** — one repo per service; each repo carries its deploy/infra manifests under `./infrastructure`, kustomize-style: `infrastructure/base/**` + `infrastructure/overlays/<env>/**`. No central manifests monorepo.
- Image tags **embed the git sha**: `<run_number>-<shortsha>`, `sha-<shortsha>` and `<semver>-<sha>` all occur. wtc finds a sha that is a part of the tag by itself, and `tag_patterns` adds other conventions — never hardcode one.
- Clusters: **cluster-per-env** — `dev`, `staging`, `prod`. Default mapping: cluster name = env name. Kubernetes on AWS and Hetzner. Flux v2.x everywhere (notification-controller with Provider/Alert CRDs, generic-hmac, image-automation on dev).
- GitOps engines: the operator runs **Flux only**. Argo CD ingest (P11, the vendor-neutrality proof) is **fixture-supported, not operator-stack** — validated against a kind-local Argo v3.4.5, wired via the canonical template in `docs/setup/argocd-notifications.yaml`. Env inference for argocd never uses cluster=env (its destServer is a URL; one Argo manages many clusters).
- Network: the **operator's own** wtc deploys inside the org's private environment (EKS or similar) with no public endpoint → for them the **GitHub API poller is the primary GitHub ingest path**. But (operator decision 2026-07-16) the **product is designed as if wtc may be reachable from anywhere** — exposure is a per-installation choice, webhook and poller are peer first-class ingest modes (P13), and SaaS webhook senders are in scope (P14 mapping webhook). Flux notification traffic is in-cluster and unaffected either way.
- IaC: mostly YAML manifests managed by Flux, including Crossplane resources. Occasional Terraform (CI only).
- Packaging: **Helm chart first** (in-cluster), docker-compose for VMs/local. No systemd unit in v1.

Consequence: the two highest-value ingest paths are the **GitHub API poller** and **Flux notification-controller**. Crossplane changes are covered indirectly (they flow through git + Flux). Helm-for-feature-branches and Terraform are covered by `wtc wrap` (shipped in P4).

## Hard decisions — do not relitigate without operator approval

- **Language:** Go >= 1.22. Single static binary. **No CGO** — use `modernc.org/sqlite`.
- **Storage:** SQLite, WAL mode, single writer (the serve process). Migrations are embedded sequential SQL files via `go:embed`, append-only, never edited after being applied. Amendment (operator-approved 2026-07-17, P15): an **opt-in Postgres backend** (`storage.backend: postgres`, `jackc/pgx/v5`) for stateless-pod deployments — SQLite remains the default and the single-binary story; per-dialect migration dirs, same append-only rule; still one replica. Amendment (operator-approved 2026-12-26): **MySQL and MariaDB** as well (`storage.backend: mysql` for both, `go-sql-driver/mysql`), on the same terms. No MongoDB: it has no SQL, so every query would need a second implementation. See docs/PLAN.md "Storage & operations track".
- **Process model:** one binary, subcommands. `wtc serve` is the daemon (ingest HTTP + query API + retention job). Every other subcommand is a thin HTTP client of the serve API. **The CLI never opens the DB file directly.**
- **CLI framework:** `spf13/cobra`. Config: single YAML file + `WTC_*` env overrides. No viper; use koanf or hand-rolled loading.
- **IDs:** ULID. **Time:** stored UTC RFC3339; `ts` = source event time, `ingested_at` = ours; timelines sort by `ts`; CLI renders local time.
- **Ingestion is at-least-once.** Idempotency via a `dedup_key` UNIQUE index + upsert. Every normalizer MUST derive a stable `dedup_key` from source-side identifiers (run id, delivery id, object+revision+reason) — never from received-at time. This is what makes webhook loss recoverable by a later sweeper/poller.
- **Auth:** per-source HMAC on webhook paths (GitHub `X-Hub-Signature-256`; Flux `generic-hmac` provider). Exception (operator-approved 2026-07-16): `/ingest/argocd` uses a static `X-WTC-Token` shared secret, constant-time compared — Argo's notification templates cannot HMAC-sign bodies. Static bearer tokens for `/ingest/generic` and all `/api/*`. No users, no RBAC in v1. Amendment (operator-approved 2026-12-24): `auth.read_tokens` may look at everything but not change rules, post events or download a backup (403, never 401). Two fixed levels, not per-token permissions.
- **Redaction before storage:** raw payloads pass a regex deny-list (AWS keys, `ghp_`/`github_pat_` tokens, bearer tokens, `password|secret|token[:=]` values). Terraform plan bodies are never stored — summary counts only.
- **One portal, inside the binary (operator decision 2026-12-30;** it replaces the two UIs of 2026-07-14). `ui/` is a React + TS + Vite + Tailwind app, a client of `/api/v1/*` like the CLI. `npm run build` writes it to `web/static/portal` (not in git), and `web/` embeds that. One image, one pod, one version, always the same origin, so there is no CORS. Node is only needed for the portal: `go build ./cmd/wtc` works without it and serves a page that says so.
- **License:** Apache-2.0.

## Non-goals for v1 — do not build

Multi-tenancy/RBAC, feature-flag providers, in-cluster Kubernetes agent, Slack slash-commands, AI summaries, ClickHouse (evaluated for metrics 2026-07-17 and rejected — change-event volumes never warrant it; see PLAN P16 note).

Moved into scope for the post-v1 UI Platform track (docs/PLAN.md P7–P10, operator decision 2026-07-14): an SPA portal (React) and DORA-style dashboards/metrics. Moved into scope for the Storage & operations track (P15, operator decision 2026-07-17): the opt-in Postgres backend — previously a non-goal. The data plane stays a single Go binary; SQLite remains its default embedded store.

## Repository layout

```
cmd/wtc/              main.go + cobra command definitions
internal/model/       Event struct, kind/status enums, validation
internal/config/      wtc.yaml loader, ${VAR} expansion (unset = fatal), WTC_* overrides
internal/store/       db open (sqlite default / postgres, mysql opt-in), per-dialect migrations/, write queue, queries, watermarks
internal/store/testdb/ a ledger per test: sqlite, or the server in WTC_TEST_DSN
internal/dsn/         addresses of database servers
internal/server/      http server, routing, middleware (hmac, bearer), capture mode
internal/ingest/
    github/           REST payload structs, normalizers, API poller, PR enrichment
    flux/             eventv1 payload, dedup/suppression, normalizer
    generic/          /ingest/generic + `wtc record`/`wrap` schema
internal/normalize/   rules engine (env/service/cluster inference), redaction, tag_patterns, migration files
internal/query/       where, diff, handoff logic
internal/client/      thin HTTP client for all non-serve subcommands
internal/mcpserver/   `wtc mcp`: read-only tools for AI assistants, over internal/client
internal/wrap/        `wtc wrap` command runner + helm/kubectl/terraform arg sniffers, migration tools
internal/suggest/     "did you mean" for the CLI and the config
deploy/               Dockerfile context, helm chart, docker-compose
ui/                   the portal (React/TS/Vite)
web/                  go:embed of the built portal
cmd/wtc-demo/, deploy/demo/, ui/demo/   live demo: the server compiled to run in the browser
                      (own sqlite driver, store/driver_js.go; not a supported way to run wtc)
testdata/             captured real payloads as golden fixtures, per source
docs/                 SPEC.md, PLAN.md, setup/ wiring guides
```

## Engineering conventions

- **Fixture-first development.** `wtc serve --capture-dir ./testdata/raw` dumps every raw ingest body (+headers) to disk. Workflow for every new source/event type: wire the real source → capture real payloads → freeze curated fixtures under `testdata/<source>/` → write the normalizer test against fixtures → then implement. No normalizer merges without golden-fixture tests (`fixture.json` → expected normalized `Event`).
- Table-driven tests. `go test ./...` and `golangci-lint run` must pass before any phase is called done.
- E2E smoke: `httptest` replays fixtures through the full server into a temp DB, then asserts `log`/`where`/`diff` outputs.
- No panics on server paths; wrap errors with `%w` and context.
- Every query subcommand supports `--json`.
- Minimal dependencies; justify each new module in its commit message. Conventional commits.
- Tests open a store with `store.Connect(testdb.New(t))`, so that CI can run them on every database. A query that needs to differ asks for `s.dialect`; try it on MySQL 8.0 and MariaDB, too, which refuse or misread what the others take.
- Whatever lists deploys calls `query.NameDeploys` and shows `Event.Headline()`: a GitOps tool's own title names only its object. `Deployed` is never stored.
- A promotion and the deploy that it led to are two rows, linked by `query.LinkDeploys`. What lists changes for people shows them as one (`model.JoinMerges`; `joinMerges` in the portal), as soon as one of its deploys is in the list. A merge that stands alone was never deployed only if the list has all environments and enough time after it. `--json` has both.
- Which environment changes head to is `query.Target`, never a literal `prod`. A number about all environments together is mostly about dev.
- What isn't in the ledger may only not have been heard of yet: say "no earlier deploy is known", never "new" or "never deployed".
- Which commit a deploy brought is only worked out in `internal/query/origins.go`, and so is which commits are no changes (`noChange`). What else a version holds comes from the parents of the commits (`lineage.go`), and where that got to from `journey.go`: the board, `where`, lead time, `pending` and `overdue` all ask there, and the portal never guesses. Compare versions with `lineage.within`, never with `==`: a deploy of 0.6.0 has everything that was merged before it. Every ledger that the tests build with `newHistory` is checked for views that disagree (`history.agree`).
- What waits is what `Pending` says, whatever the time range (`internal/query/waiting.go`), with its whole journey. Lead time counts only what comes in an image: manifests are applied as soon as they are merged.
- The `service` and `pod` of an alert name who measured it. Which workload it is about is worked out in `internal/ingest/alertmanager/subject.go`, and only if no rule says so.
- A GitHub deployment counts only if a rule names its `environment` (`Engine.Deploys`), since most jobs with an environment deploy nothing. Its service and env come from the rules like everything else.
- Two commits of manifests can be the same for an environment. `internal/query/applied.go` says which commits changed nothing there: those whose files are all for others (`placed` in the facts), and those that were applied without effect. Ask `pending.same` or `pending.elsewhere`, never compare the refs. `Changeset.OnlyFor` counts only if something was ever deployed to an environment of each name.
- Text for Slack, Grafana or a Markdown file goes through `query.Markup`, which escapes it; notifications and `wtc handoff` share it.
- Single write goroutine consumes an ingest channel; SQLite opened with `_journal_mode=WAL`, `_busy_timeout=5000`; separate read-only pool for queries.

## Known traps — respect these while implementing

1. **Flux event spam.** notification-controller re-emits on every reconcile, and every commit reaches all Kustomizations of a repo. Success alone proves nothing: only a `Progressing` event that lists changed objects makes a Kustomization's reconcile a deploy (`internal/ingest/flux/reconcile.go`), or that it ends a failure (`flux.Repairs`), otherwise it is a `reconcile`, which every list and count leaves out unless asked for by kind. A repeat has the revision and status of the latest row for that object, not of any earlier row, or recoveries and rollbacks vanish; a failure that goes on at later commits is a failed `reconcile`, whose payload says what it `repeats`. A HelmRelease's action is news even with the same chart version (values can change), but a failed one that Flux retries at the same commit is counted on the first (`internal/ingest/flux/retry.go`); real setups retry every 2 minutes for hours. Drift is somebody's `manual` change, although Flux sends it with severity `error`. A suppression window (default 10m, configurable) sheds repeats before the ledger is asked. Without this the timeline is unusable. A HelmRelease's own events name no git commit but that of a chart from git (`reconcileStrategy: Revision`, `model.ChartFromGit`): that of the manifests comes from the `Progressing` event of the Kustomization that applied it, which can arrive after the upgrade's (`internal/ingest/flux/release.go`). What ends is a `removal`, not a deploy: Flux uninstalls after failed installs, too, and a deleted Kustomization reports one more success afterwards, so its uid decides whether it is a new one. The first success ever heard of a Kustomization (`already running`, `Event.WasThere`) says what runs where, but whatever counts or blames deploys leaves it out. A source (`GitRepository`, `HelmChart`, …, `model.FluxSources`) deploys nothing: only its failure and recovery are stored, as `reconcile` without a commit, and `wtc overdue` shows it while it lasts (`internal/query/sources.go`). So it is with an `ImageUpdateAutomation`, unless it pushed something, which is a `push`. A HelmRelease whose chart can't be fetched says nothing itself. Flux repeats a failure every 15 minutes at the latest, unless only a change can repair it, so `last_attempt` tells a source that still fails from one that was deleted or suspended. Suspending an object sends nothing. Only a Kustomization's "next run in …" gives it away once it stays out, so note it before any repeat is dropped (`noteSchedule`, table `flux_reconcilers`). An object that waits for a dependency repeats `DependencyNotReady` every 5 minutes, until it says something else or, if a HelmRelease has nothing to change then, nothing at all. That is a state (table `flux_blocked`), not an event, and dozens can wait for the same one, so `wtc overdue` puts them together (`internal/query/blocked.go`). Flux gives up on a message after half a minute, so the first word about a Kustomization after a restart or a long silence marks its entry (`missed_since`), and its next success compares git with what was heard (`internal/server/flux_missed.go`). With an `OCIRepository` the revision is a digest, and the commit is in `metadata.originRevision`, in whatever format CI wrote it.
2. **Env/service inference is the product's hard problem.** Never trust payload fields directly; every event passes through the ordered rules engine (see SPEC). Unmatched events get `env=""` and are surfaced by `wtc doctor` — never guess silently. Rules act only in `Engine.Apply`, on recorded facts, because changed rules label stored events again (`internal/normalize/relabel.go`): whatever a rule should see belongs into the facts, as the source said it.
3. **GitHub push payloads truncate file lists** on large pushes. Path-based env inference must treat a truncated list as "unknown", not "no match". Accurate backfill via the compare API comes with the phase-4 sweeper (requires an API token).
4. **Webhook loss.** Not the operator's problem in v1 (the poller is the primary path), but for webhook-mode deployments: stable dedup keys (done by design), GitHub redelivery, and the poller doubling as a sweeper that re-ingests idempotently.
5. **status lifecycle.** `workflow_run` fires requested → in_progress → completed for the same run id. Model: ONE row per logical change; upsert on dedup_key updates `status`, `ts`, `duration_ms`. Do not create a row per transition.
6. **Out-of-order arrival and clock skew.** Sort by source `ts`; keep `ingested_at`; doctor flags events dated > 10m in the future. `ts` far behind `ingested_at` proves nothing (backfill, late delivery), and neither does `ts` ahead of it: `ingested_at` stays at first arrival while a finishing run moves `ts` on.
7. **Previews** (`pr-123`, `pr-124`, …). `preview_envs` says which environments they are, and whatever looks at the state of things (`diff`, matrix, overdue, DORA, handoff) leaves them out; there can be more of them than a list has room for. They run in the cluster of an environment that lasts, so its cluster rule must not name them: an object with `event.toolkit.fluxcd.io/change_request` gets `pr-<number>` before the rules run.
8. **The tag↔sha join** powers `wtc where`. A sha that is a part of the tag by itself is found out of the box (`commitIn`, `internal/normalize/tags.go`; dates, timestamps and run ids are no shas); `tag_patterns` go first and add other conventions. A version such as `0.6.0` holds none: it leads to its commit through a git tag (`internal/normalize/releases.go`, table `git_tags`), so ask `s.commits(ctx)` in the server and pass the service (`tags.Commit(image, service)`), since many repos have a `0.6.0`. Build events should still carry produced tags in `artifacts[]` when available — patterns are the general mechanism, not an excuse to skip explicit artifact reporting.
9. **Flux payload shape.** Treat the notification event structure (`involvedObject`, `reason`, `message`, `metadata` incl. revision key) as unverified until real fixtures are captured from the operator's cluster. Build parsers against captured fixtures, not documentation memory.
10. **Argo notifications gate on an annotation hash, both ways.** The notifications-controller's `notified.notifications.argoproj.io` annotation (trigger+condition hash) re-fires on every observed state flip — spam, handled by `sources.argocd.suppression_window` — but also sends NOTHING for a same-revision resync whose transitions the controller never observed. wtc can legitimately miss such a resync; no poller-analog exists for Argo in v1. `status.sync.revision` is what Argo WANTS, not what runs: only `syncedRevision` (the last operation's) may say "deployed". Row keys are per sync operation (`argocd:[<cluster>/]<app>:<startedAt>`) so a failed→succeeded retry of the same revision is two truthful rows, never a stuck `failed`. A deleted app is reported once, when its deletion begins, by a notification that is otherwise about its last sync; only the finalizers tell whether its resources go, too.
11. **Retention must not change an answer about the present.** `query.Needed` names the old events that stay. A query that reads more than the latest deploys to say what runs, such as the merges behind an image, needs its events in there, too (`history.age` in the tests checks that), and one that lists what happened since some moment compares it with `store.CompleteSince`. A `reconcile` is deleted after 30 days, but for those that `telling` in `internal/store/retain.go` keeps.
12. **A `rollback` is what runs from then on**, so whatever asks for the latest deploys asks for `model.DeployKinds` (`deploying` in SQL); only DORA doesn't count it as a deploy. It is always something that happened where a service runs. A merged revert is a `merge` (`Event.Reverts`). With Helm and kubectl, only the cluster knows the version: `internal/wrap` asks after the command, and nothing but the names of images and of the Flux object that applies them (`managed_by`) may leave the answer.
13. **What is done by hand has no cluster and no Flux object**, and the namespace of the workload instead of the one that the Flux object is in. A query that looks for what came before or after in one place uses `store.Follows` or `maybeOn`, never an equal cluster alone. Flux puts its own version back, and `Report.Replaced` tells that from a tug-of-war, which is news once. Minutes after a deploy it does so without a word, since the notification-controller drops a message that it sent within 5 minutes. Only `Reconciliation finished in …` still comes, so one that began after a change to something `managed_by` that Kustomization is the proof (`Report.Undid`).
14. **Migration tools run with every deploy** and mostly have nothing to do. `internal/wrap/migrations.go` reads that from their output, which differs in every tool: some are silent then, some write to stderr, and some say that a migration was applied before they undo it. Change a pattern only with captured output in `testdata/migrations/`. What isn't recognized stays a `schema_change`. Kubernetes repeats a failing one until it works: that is one entry (`internal/server/retries.go`).

## Definition of done, per phase (see docs/PLAN.md)

Code + tests + fixtures + a docs/setup snippet showing how to wire the real source + CHANGELOG entry. A phase is not done if the operator cannot wire it to real infrastructure using only the docs.

## Make targets

`make build` · `make test` · `make lint` · `make run` (serve with `./dev/wtc.yaml`) · `make fixtures` (golden tests only)
