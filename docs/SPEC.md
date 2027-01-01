# wtc — Technical Specification (v1)

Authoritative for schema, config, API, and query semantics.

## 1. Event model

One table. One row = one logical change. Status transitions update the row in place (keyed by `dedup_key`).

```sql
CREATE TABLE events (
  id          TEXT PRIMARY KEY,            -- ULID
  ts          TEXT NOT NULL,               -- RFC3339 UTC, source event time
  ingested_at TEXT NOT NULL,               -- RFC3339 UTC
  source      TEXT NOT NULL,               -- github | gitlab | flux | argocd | helm | kubectl | terraform | manual | generic | alertmanager
  kind        TEXT NOT NULL,               -- build | merge | push | deploy | config_change | infra_change | schema_change | rollback | removal | reconcile | alert | manual
  status      TEXT NOT NULL DEFAULT 'unknown', -- started | succeeded | failed | degraded | unknown
  env         TEXT NOT NULL DEFAULT '',    -- prod | staging | dev | pr-123 | '' (unmapped)
  cluster     TEXT NOT NULL DEFAULT '',
  namespace   TEXT NOT NULL DEFAULT '',
  service     TEXT NOT NULL DEFAULT '',    -- deploy unit; '' when a change maps to no single service (e.g. a cross-app monorepo PR)
  repo        TEXT NOT NULL DEFAULT '',    -- source repo owner/name; '' for flux (its payloads name no source repo)
  actor       TEXT NOT NULL DEFAULT '',    -- human login, bot name, or 'flux'
  ref         TEXT NOT NULL DEFAULT '',    -- git sha / revision (manifest repo revision for flux events, also when they come from an OCI artifact)
  artifact    TEXT NOT NULL DEFAULT '',    -- primary artifact, e.g. registry/app:tag or chart@version
  title       TEXT NOT NULL,               -- one line, human-readable
  url         TEXT NOT NULL DEFAULT '',    -- deep link into the source system
  duration_ms INTEGER,
  dedup_key   TEXT NOT NULL UNIQUE,
  payload     TEXT,                        -- redacted raw JSON; may include "artifacts": [...]
  places      TEXT                         -- every [env, cluster, service, owner] the change reaches; NULL unless the columns can't name them all
);
CREATE INDEX idx_events_ts         ON events(ts);
CREATE INDEX idx_events_env_ts     ON events(env, ts);
CREATE INDEX idx_events_service_ts ON events(service, ts);
CREATE INDEX idx_events_repo_ts    ON events(repo, ts);
CREATE INDEX idx_events_ref        ON events(ref);
CREATE INDEX idx_events_kind_ts    ON events(kind, ts);
CREATE INDEX idx_events_places_ts  ON events(ts, kind) WHERE places IS NOT NULL;
```

`places`: a change can touch files of several environments and services, while `env`, `cluster`, `service` and `owner` hold one value each, from the first rules that match any file. The rules therefore also run for every changed file by itself, and all distinct results are kept (one that says less than another, such as a shared base, is left out). The API returns them as `places: [{env, cluster, service, owner}]`. Filters on those four fields, notification matches and the correlation of `wtc blast` look at every place, and all their conditions have to hold for the same one. With an incomplete file list, the files that are known still count.

Full-text search: FTS5 external-content table over `(title, service, actor, artifact)` maintained by triggers, plus a substring match on the facet columns `ref/env/cluster/repo/owner` and on `places` (so a query also matches a sha, environment, cluster, repo or owning team); backs `wtc log -q <text>`.

Upsert rule: `INSERT ... ON CONFLICT(dedup_key) DO UPDATE` — only when the incoming status **strictly outranks** the stored one (`unknown < started < succeeded|failed < degraded`; equal rank never overwrites, so a stale terminal replay cannot flip `succeeded↔failed` or move `ts` backward). `degraded` (argocd on-health-degraded) outranks the terminal pair by design: a health regression is observed AFTER the sync operation's row already completed and must win the upsert; a fix arrives as a new revision (or a retry — a new operation, hence a new row), so recovery stays visible. On update: `status`, `ts`, `title` always; `duration_ms`, `payload`, `url`, and identity fields (`env`, `cluster`, `namespace`, `service`, `repo`, `actor`, `ref`, `artifact`) follow **non-empty-wins merge** — a later event enriches the row but never blanks what an earlier event recorded. `kind` and `source` are set by the first event. The one update that an upsert makes is to `reconcile`, for a run that turned out to have nothing to do (what a Flux Kustomization changed can arrive after its outcome, or make a `deploy` a `reconcile`; that is an amendment of the row). One exception at equal rank: a repeat with the same status fills in the empty fields, and if it knows more about the changed files than the row (webhook first, then the poller with the PR's files), its labels win over those made from the repo alone. Another: an alert that somebody ended by hand takes what its source reports afterwards, be it that it still fires or when it really ended. Rules that change later label the row again (§3).

### kind semantics

| kind | meaning | typical producer |
|---|---|---|
| build | CI produced/attempted an artifact | GH `workflow_run` on app repos |
| merge | change intent approved; a merged revert is one, too, recognized by its title | GH `pull_request` closed+merged |
| push | a commit (incl. flux image-automation bot). One that is there as a `merge`, too, or that Flux says it made, is left out where that is listed, unless only the commit names an env | GH `push` on manifests repo |
| deploy | change applied to a runtime env | Flux reconcile that changed something; `wtc wrap -- helm ...` or `kubectl set image ...`; a GitHub deployment to an environment that a rule names |
| config_change | non-image config edit reaching an env | manifests-repo changes not matching a tag bump |
| infra_change | cloud/infra mutation | `wtc wrap -- terraform apply`; Crossplane-related manifests |
| schema_change | migrations of a database | `wtc wrap -- flyway migrate` and the other tools in docs/setup/schema-changes.md |
| rollback | a service went back to an earlier version where it runs, and that is what runs from then on, as after a deploy | `wtc wrap -- helm rollback ...` or `kubectl rollout undo ...`; a HelmRelease that Flux rolls back; `wtc record` |
| removal | what a deploy brought was taken away; `ref`/`artifact` say what ran until then | Flux uninstall or deleted Kustomization; Argo CD app deleted with its resources; `wtc wrap -- helm uninstall ...`; `wtc gone`, whose one removal names everything that ran in an env or cluster |
| reconcile | a GitOps engine applied a commit that changed nothing there, or only objects that report themselves, or that fails for the same reason as the commit before (`failed`); a Flux source that can't be fetched, or can again; an image automation that fails, or works again without a commit; or a migration tool had nothing to do. Left out of every list and count unless asked for by kind; kept for 30 days, and longer where it tells what a deploy brought | Flux reconcile without changes; `wtc wrap` of a migration tool |
| alert | monitoring signal (correlation only) | Alertmanager webhook |
| manual | anything a human records, and what was changed outside of git | `wtc record`; Flux drift detection |

### dedup_key derivation (stable, source-side)

- github workflow_run → `gh:run:<repo>:<run_id>:<run_attempt>`
- github pull_request merged → `gh:pr:<repo>:<number>:merged`
- github push → `gh:push:<repo>:<after_sha>`
- github deployment → `gh:deployment:<repo>:<deployment_id>`, one row from `in_progress` to its end. What only waited (`waiting`, `queued`, `pending`) has none yet, and never gets one if it ends as `error` then. A webhook doesn't say what was before the `error`, so the row that `in_progress` opened decides. `inactive` only says that another one replaced it.
- gitlab pipeline → `gl:pipeline:<project>:<pipeline_id>` — the pipeline id is stable across queued→running→completed, so one row is upserted through the lifecycle. A *retried* pipeline gets a new id from GitLab and is a truthful second row (a job-retry keeps the id and upserts the one row). `<project>` is the `path_with_namespace`.
- gitlab merge_request merged → `gl:mr:<project>:<iid>:merged`
- gitlab push → `gl:push:<project>:<commit_sha>` — one event per commit, so a push webhook and the poller's commit list coalesce on the same key.
- flux → `flux:<cluster>:<kind>/<ns>/<name>:<revision>:<reason>:<timestamp>` (the event's own time, RFC3339 UTC). A Kustomization lists the objects it changes in a `Progressing` event, which opens a `started` row; its outcome finishes that row under the same key. Kustomizations repeat their state on every interval: an event is stored only when revision or status differ from the latest row up to its time whose key begins with `flux:<cluster>:<kind>/<ns>/<name>:`, and a failure at another revision is a `reconcile` unless its message differs. A key without the time would lose recoveries and rollbacks, which bring back a state that was there before (equal ranks never overwrite; found live). HelmRelease actions (`InstallSucceeded`, `UpgradeFailed`, …) are reported once each. A failed install or upgrade is the retry of an earlier one if commit and chart are the same (and the reason, when no commit is known) and nothing but remediation happened since; a rollback or uninstall repeats the one before that retry. Those are counted on the first one's row (`attempts`, `last_attempt`, `last_message` in the payload, and the title), which keeps its `ts`; all others are stored. Drift gets `…:drift:<reason>:<timestamp>`. A deleted Kustomization gets `…:deleted:<uid>:<timestamp>`; anything else that the object with this uid still reports is a repeat. Flux gives up on a message after half a minute. The first entry of a Kustomization since the server started, or after a silence of more than two intervals, therefore gets `missed_since` in its payload, as does the latest one if HelmReleases that it changed could still have been busy. At the next success, 5 minutes later or more, the commits between the last unmarked entry and this one are read from the ledger. A HelmRelease whose latest deploy lacks one that is about its place gets an entry `<object>missed:<commit>`, or the right `ref` if only the Kustomization's message was missing; a Kustomization that deploys by itself has its `reconcile` turned into a `deploy`. As long as the commit isn't in the ledger, the mark stays.
- argocd → `argocd:[<cluster>/]<app>:deleted:<deletedAt>` for a deleted app, else `argocd:[<cluster>/]<app>:<startedAt>` (RFC3339 UTC) — one row per sync **operation**, which is the "logical change" for Argo: a retry of the same revision IS a new change and the ledger shows both attempts. Keying on (app, revision) alone freezes rows — a Failed sync followed by a Succeeded retry of the same revision can never update (equal terminal ranks never overwrite; found live). The revision is not part of the key: Argo has none while an app's first sync runs, and has the next one as soon as somebody commits. `ref` is the revision the operation applied (`syncedRevision`), never the wanted one. Within one operation startedAt is constant, so Running→Succeeded/Error still upserts a single row; health-degraded carries the previous operation's startedAt and lands on that row. A zero startedAt (pre-first-sync health events) uses the revision instead. The suppression-window key appends `:<phase|Degraded>`; the window plus Argo's own trigger-hash gating (`notified.notifications.argoproj.io` annotation) bound beyond-window resync rows.
- wrap/record → `local:<ulid>` generated at start, reused for the completion update (a `wtc record` retry without an explicit `--dedup-key` is a NEW event)
- alertmanager → `am:<fingerprint>:<startsAt>`

## 2. Configuration (`wtc.yaml`)

```yaml
server:
  listen: ":8484"
  db: /var/lib/wtc/wtc.db
  portal_url: https://wtc.example.com   # where people open the portal; alert notifications link to it (optional, WTC_PORTAL_URL)
  capture_dir: ""                        # non-empty => dump raw ingest bodies (dev only)

auth:
  api_tokens:                            # bearer tokens for /api/* and /ingest/generic
    - ${WTC_API_TOKEN}
  read_tokens:                           # same reads, but 403 on rule changes, /ingest/* and /backup
    - ${WTC_READ_TOKEN}

sources:
  github:
    base_url: https://github.com         # where people open GitHub; set for GitHub Enterprise (WTC_GH_BASE_URL)
    webhook_secret: ${WTC_GH_WEBHOOK_SECRET}   # only needed if webhooks are wired (public endpoint)
    api_token: ${WTC_GH_API_TOKEN}       # enables the poller (primary ingest when private) + PR-diff enrichment
    poll_interval: 60s                   # 0 disables the poller (webhook-only mode)
    repos:                               # poller scope; OMIT to auto-discover every repo the token can access
      - org/app-api
      - org/app-web

  gitlab:                                # SCM/CI-axis peer of github
    base_url: https://gitlab.com         # instance root; set for self-managed GitLab
    webhook_secret: ${WTC_GITLAB_WEBHOOK_SECRET}  # static X-Gitlab-Token (GitLab can't HMAC-sign bodies) — same shape as argocd
    api_token: ${WTC_GITLAB_API_TOKEN}   # PRIVATE-TOKEN; enables the poller (primary when private) + MR-diff enrichment
    poll_interval: 60s                   # 0 disables the poller (webhook-only mode)
    projects:                            # poller scope, group/service paths (no auto-discovery analog)
      - group/app-api
      - group/app-web

  flux:
    hmac_key: ${WTC_FLUX_HMAC_KEY}
    suppression_window: 10m

  argocd:
    webhook_secret: ${WTC_ARGOCD_WEBHOOK_SECRET}  # static shared secret (X-WTC-Token); Argo templates can't HMAC-sign bodies
    suppression_window: 10m              # drop repeats of (app,revision,phase|health) — Argo re-notifies on every resync

tag_patterns:                            # more ways to find the commit in an image tag; a regex with a <sha> group, tried in order
  - '^build(?P<sha>[0-9a-f]{7})of\d+$'                  # buildabc1234of77

image_patterns:                          # more ways to write an image version in a PR's files, on top of newTag/tag/digest/image
  - key: imageTag                                       # name before ":" or "="; all YAML files unless `files` is set
  - regex: 'release\("(?P<tag>[^"]+)"\)'                # tried per line; needs a <tag> group, can have <env> and <service>
    files: ["**/*.hcl"]
  - path: "{env}.image.tag"                             # one YAML/JSON file for several envs, read whole; `files` required
    files: ["apps/*/values.yaml"]
    names: { production: prod }                         # file name → wtc name, others stay as they are

migration_files:                         # more files that hold database migrations, on top of those of the usual tools; "!" takes some out
  - "schema/**/*.sql"

rules:                                   # ordered; see §3
  - match: { source: flux, cluster: prod }
    set:   { env: prod }
  - match: { source: flux, cluster: staging }
    set:   { env: staging }
  - match: { source: flux, cluster: dev }
    set:   { env: dev }
  - match: { source: github, event: workflow_run }
    set:   { kind: build, service: "{{ trimPrefix .Repo \"org/\" }}" }
  - match: { source: github, paths: ["infrastructure/overlays/prod/**"] }
    set:   { env: prod, service: "{{ trimPrefix .Repo \"org/\" }}" }
  - match: { source: github, paths: ["infrastructure/overlays/staging/**"] }
    set:   { env: staging, service: "{{ trimPrefix .Repo \"org/\" }}" }
  - match: { source: github, paths: ["infrastructure/overlays/dev/**"] }
    set:   { env: dev, service: "{{ trimPrefix .Repo \"org/\" }}" }
  - match: { source: flux, object_kind: HelmRelease }
    set:   { service: "{{ .ObjectName }}" }
  # ArgoCD: env label > destination namespace > app-name suffix — NEVER
  # cluster=env (one Argo instance manages many clusters; destServer is a URL).
  - match: { source: argocd }
    set:   { env: "{{ .EnvLabel }}" }    # no label → empty render → tier falls through
  - match: { source: argocd, namespace: prod }
    set:   { env: prod }
  - match: { source: argocd, namespace: staging }
    set:   { env: staging }
  - match: { source: argocd, namespace: dev }
    set:   { env: dev }
  - match: { source: argocd, object_name: "*-prod" }
    set:   { env: prod, service: '{{ trimSuffix .ObjectName "-prod" }}' }
  - match: { source: argocd, object_name: "*-staging" }
    set:   { env: staging, service: '{{ trimSuffix .ObjectName "-staging" }}' }
  - match: { source: argocd, object_name: "*-dev" }
    set:   { env: dev, service: '{{ trimSuffix .ObjectName "-dev" }}' }
  - match: { source: argocd }
    set:   { service: "{{ .ObjectName }}" }

env_order: [dev, staging, prod]          # optional promotion order for the portal; the last one is where changes head

preview_envs: ["pr-*", "mr-*", "preview-*", "review-*", "review/*"]   # environments of pull requests (default); see setup/previews.md

retention:
  keep: 180d
  preview_keep: 30d                      # shorter for previews (default = keep)

digest:                                  # optional serve-side Slack digest
  slack_webhook: ${WTC_SLACK_WEBHOOK}    # unset disables
  at: ["09:00"]                          # times of day (default); each covers what came since the one before
  timezone: Europe/Lisbon                # default UTC
  omit_reason: false                     # true: leave out why something failed
```

Env expansion `${VAR}` at load. `WTC_SERVER_LISTEN`-style overrides win over file values. A key that no setting has is a startup error that names its line and the likely one: ignored, a condition that is misspelled would match everything.

## 3. Normalization rules engine

Runs after each source-specific parser produces a partially-filled Event plus a **fact map** (repo, branch, event, paths[], cluster, object_kind, object_name, namespace, actor, reason…; argocd adds project, dest_server, source_path, env_label — templates render them as `.Project`/`.DestServer`/`.SourcePath`/`.EnvLabel`; an alert has its name as event, its workload as object, its severity as reason, and `.Labels`). `match` keys: source, repo, branch, event, workflow, cluster, object_kind, object_name, namespace, change_request, environment, paths.

- Rules evaluate **in order**. A rule matches when every `match` key matches its fact (globs `*`/`**` allowed on strings and path lists; `paths` matches if ANY changed path matches ANY pattern).
- A matching rule sets only fields **not yet set** (first-writer-wins per field). Evaluation continues through all rules (no short-circuit) so later rules can fill remaining fields.
- A preview says which pull request it is made of (`change_request`; Flux: the annotation `event.toolkit.fluxcd.io/change_request`). The rules that match `change_request` go first for it, and without an env from them it gets `pr-<number>`: it runs in the cluster of an env that lasts, whose rule would take it for one of its deploys.
- A GitHub deployment says which `environment` it goes to, which is compared without regard to case. It is stored only if a rule with `environment` matches it: jobs also create deployments when they only need the secrets of an environment.
- `set` values support minimal Go templates over the fact map: `trimPrefix`, `trimSuffix`, `lower`, `regexReplace`.
- Truncated path lists (GitHub cap) ⇒ path-based matches are skipped for that event, not treated as non-matching; event lands with `env=""` and is counted by `doctor`.
- After rules: redaction pass over `title` and `payload`, also if a rule failed. In titles from Flux and Argo CD, the name of the object is no key (`HelmRelease shop/api-token: UpgradeFailed`). A word that a commit message begins with isn't redacted after a colon either (`auth-token: fix login`): `commitVerbs` in `internal/normalize/redact.go`.
- A key that a rule doesn't have is an error, as a rule without its condition matches everything.
- **Rules go for stored events as well.** An event keeps the fact map (redacted, without anything a rule made of it) and which of its fields were empty before the rules, so the same function can label it again. That happens after rules are saved or reset, and at every start of the server, for rules that changed in the config file. What the source or an earlier delivery said itself stays, and so does the owner of an event whose service stays. If a rule fails for an event, the event stays as it is. Nothing is sent to notification sinks or the live stream. Events without facts (generic, record, wrap) never change.

## 4. HTTP surface

Ingest (serve only):

```
POST /ingest/github     HMAC X-Hub-Signature-256 (webhook_secret)
POST /ingest/flux       HMAC X-Signature (flux generic-hmac)
POST /ingest/argocd     Static shared secret X-WTC-Token (sources.argocd.webhook_secret), constant-time compare — Argo's notification
                        templates cannot HMAC-sign the body. Body = the canonical shape shipped in docs/setup/argocd-notifications.yaml.
POST /ingest/generic    Bearer token; body = Event JSON subset (kind, title, env?, service?, cluster?, namespace?, actor?, ts?, ref?, artifact?, artifacts?, files?, status?, duration_ms?, url?, source?, dedup_key?)
                        source restricted to generic|manual|helm|kubectl|terraform; dedup_key prefixes gh:/flux:/argocd:/am: rejected (reserved for dedicated ingest paths).
                        Omitting dedup_key ⇒ server generates a random key: the delivery is NOT idempotent — clients needing retry-safety must send a stable key.
POST /ingest/alertmanager   Bearer token. Alerts with the label origin=wtc are accepted and not stored: they come from the rules about wtc's own metrics
GET  /healthz
GET  /metrics               # Prometheus; Bearer (read token is enough). Without a token on a port of its own, if metrics.listen is set
GET  /api/openapi.json      # OpenAPI 3.0 spec of the query API (public; the portal generates its typed client from it)
```

Query API (Bearer), for the CLI, the portal and your own scripts:

```
GET /api/v1/events?env=&service=&kind=&status=&actor=&since=&until=&q=&limit=&cursor=
GET /api/v1/where/{ref}          # ref = full/short sha or image tag
GET /api/v1/diff?a=staging&b=prod
GET /api/v1/handoff?since=<rfc3339>&env=&cluster=&service=&owner=
POST /api/v1/events/{id}/resolve # ends an alert; {at, actor}, both optional
GET /api/v1/gone?env=&cluster=&service=       # what would be gone; POST with {envs, clusters, services, title, actor} records it
GET /api/v1/doctor
GET /api/v1/auth/verify          # 200 {ok, read_only} if the bearer token is valid, else 401 (portal login)
GET /api/v1/stats/activity?since=&until=&bucket=day|hour   # gap-filled event-count buckets (portal dashboard)
GET /api/v1/stats/deploys?since=&until=                    # per-env deploy count/failures/health
GET /api/v1/facets                                          # distinct source/env/cluster/service/repo/owner/actor values (filter dropdowns)
GET /api/v1/matrix?envs=dev,staging,prod                    # services × envs current-deploy grid (portal diff view)
GET    /api/v1/stream            # SSE: newly-stored events pushed live (text/event-stream; consume with fetch)
GET    /api/v1/config            # effective rules + tag_patterns (+ overridden flags)
PUT    /api/v1/config/rules          # replace rules; validated, persisted (DB), hot-reloaded — no restart; stored events follow
POST   /api/v1/config/rules/preview  # what a rule set would change about the stored events; saves nothing
DELETE /api/v1/config/rules          # drop the override; revert to the YAML baseline
PUT    /api/v1/config/tag_patterns   # same, for tag_patterns
DELETE /api/v1/config/tag_patterns
PUT    /api/v1/config/image_patterns # same, for image_patterns
DELETE /api/v1/config/image_patterns
```

All timestamps RFC3339 (UTC). Cursor pagination on `(ts, id)`. `q` is FTS5 over
title/service/actor/artifact; `actor=` is an exact-match facet. Stats windows
are inclusive of `until`.

**Editable config.** `rules`, `tag_patterns` and `image_patterns` may be edited from the
portal. Edits are validated (compiled), persisted to a `config_overrides` DB
table, and hot-reloaded by atomically swapping the engine/resolver — every
ingest path (webhook handlers + poller) re-routes at once, no restart, and it
works when `wtc.yaml` is mounted read-only. New rules go for stored events as well (§3);
`relabelling` in `GET /api/v1/config` is true until they are through. Precedence: a DB override wins over
the YAML value; deleting it reverts to the YAML baseline. The YAML remains the
source for everything else (server/auth/sources). Tokens are NOT UI-editable in
v1 (they bootstrap auth; the RBAC non-goal stands).

## 5. CLI surface

```
wtc init                        # scaffold wtc.yaml, print wiring checklists
wtc init flux --cluster C [--address URL] [--skip-namespace G] [--check]   # Flux Provider + Alert for all objects in `kubectl get ks,hr -A -o json` on stdin, and their sources
wtc serve [--config wtc.yaml]
wtc log [--env E] [--cluster C] [--service S] [--repo R] [--owner O] [--actor A] [--source S] [--kind K] [--status S]
        [--since 2h] [--until T] [-q text] [--json]
wtc where <sha|tag> [--json]
wtc diff <envA> <envB> [--json]
wtc pending [<from> <to>] [--service S] [--owner O] [--at T] [--markdown|--json]
wtc overdue [--service S] [--owner O] [--exit-code] [--json]
wtc handoff [--since 7d] [--env E] [--cluster C] [--service S] [--owner O] [--markdown|--json] [--slack-webhook URL]
wtc record --kind K --env E --service S --title "..." [--ref R] [--artifact A] [--status S] [--ts T]
wtc gone [--env E] [--cluster C] [--service S] [--title T] [--actor A] [--yes] [--json]   # at least one of the first three; without --yes it only lists
wtc resolve [event-id]... [--at T] [--actor A] [--json]   # without ids it lists the alerts that fire
wtc wrap [--env E] [--cluster C] [--service S] [--actor A] -- <command...>
wtc doctor [--json]
wtc config [--json]             # the server's effective configuration, secrets masked
wtc config check <file> [--json]   # what the rules in a config or Helm values file would change about the stored events
wtc completion bash|zsh|fish|powershell   # Tab also completes the ledger's names
```

Client resolution: `--server`/`WTC_SERVER` + `WTC_API_TOKEN`; default `http://localhost:8484`.
`--actor`/`WTC_ACTOR` is the actor of `wrap`, `record` and `gone`; either can be empty for nobody.

### `wtc wrap` behavior

1. Emits `started` event (dedup_key `local:<ulid>`), runs the command inheriting stdio, then upserts `succeeded|failed` with `duration_ms` and exit code in payload.
2. Arg sniffers prefill fields when flags are absent:
   - `helm upgrade|install <release> <chart>` → kind=deploy, service=release, namespace from `-n`, artifact=the image from `--set image.tag=...`, or else the chart.
   - `helm rollback <release> [revision]` → kind=rollback, service=release, namespace from `-n`.
   - After an `install`, `upgrade` or `rollback`, wtc asks Helm which release runs now (`helm history`, `helm get manifest`, with the connection flags of the command, 10 s at most): its images become the artifacts, and the payload gets revision, chart and, if it failed, Helm's reason. **Never** store the manifest; only the names of images leave the function that reads it. If Helm doesn't answer, what the arguments say stands.
   - A dry run of any of them is `manual`.
   - `helm uninstall <release>` → kind=removal, service=release, namespace from `-n`. Two releases at once name no service.
   - `kubectl set image <workload> …` → kind=deploy, `kubectl rollout undo <workload>` → kind=rollback; service=workload, namespace from `-n`. Every kubectl command has source=kubectl. All others are `manual`, and so are dry runs and changes to a Pod or ReplicaSet.
   - After either of the two, the output says which objects changed: none makes it a `reconcile`; of several, each gets a row of its own (dedup key `local:<ulid>/<name>`), unless `--service` makes them one. wtc asks for their images with `kubectl get -o json` and the connection flags of the command, on the same terms as with Helm. The image named like the workload or the service is the artifact, or else that of the first container. The labels that Flux puts on what it applies name the object that will undo the change; wtc asks for that one, too (`suspend`, `interval`, `ignore`, `driftDetection`), warns on stderr, and puts it into the payload as `managed_by` (`Kustomization/<ns>/<name>`) unless Flux leaves the image alone. If kubectl failed, its first error is the `message`.
   - `terraform apply|destroy` → kind=infra_change; the resources added, changed and destroyed are counted into the title, from the last line of the output or, when it failed, from those that were done by then; **never** store plan/resource bodies. An apply that changed no resource or was cancelled ends as a `reconcile`.
   - Migration tools (`flyway migrate`, `goose up`, …), also behind `npx`, `docker run` and the like → kind=schema_change. The title is the command without its arguments, plus the migrations that the tool's output names; they are in `changes` of the payload, too, at most 100. If the output says there was nothing to do, the row ends as a `reconcile`. A failed run names the migration that failed, never those before it, which may have been undone. Output that wtc doesn't know leaves a schema_change without names.
   - `--kind` and `--title` override all of it.
   - The actor is, without `--actor` and `WTC_ACTOR`: in GitHub Actions `GITHUB_TRIGGERING_ACTOR`, in GitLab CI `GITLAB_USER_LOGIN`, but nobody on a schedule; nobody in any other CI (`CI`), a container or a pod; else `SUDO_USER` or the login name, except `root`.
   - The payload has `run`, the title without the outcome. A `schema_change` that fails like the last run of the same command in the same place, and began at most 15 minutes after it, is counted on that row (`attempts`, `last_attempt`, title `…, 3 times`), and its own `started` row is removed.
3. If the server is unreachable: print a warning, still run the command, exit with the command's code. wtc must never block operations.

## 6. Query semantics

### `wtc log`
Filtered scan ordered by `ts desc`. Default `--since 24h`, limit 100. `-q` uses FTS5.

A deploy or rollback goes by what it brought, computed per request and never stored: `deployed` in the API, with the `version` (its image tag, else chart version or commit) and the `ref`, `number`, `title`, `author` and `url` of the newest change in it that the deploy before it in that place didn't have. That is the pull request of the image's commit, else its push, or the one before if that only raises the version; with the same image as before, the one of the manifests or the chart. Only titles that a tool made up are replaced (Flux, Argo CD, a command from `wtc wrap`), and none of an object that was already running or that Flux put back. The same goes for `blast`, `show`, `where`, `/feed`, the MCP tools, the portal and notifications.

A merge or push that sets environments and services has the ids of its deploys in `deploys`: per place and cluster, the first deploy or rollback within 24h that brought its commit or one of its image tags, whether it worked or not. If nothing of that service did, and the merge sets no image tag, it is what Flux or Argo CD deployed from that very commit to the env, whatever its name. It stays empty until every place has one. `wtc log`, the portal's timeline and the MCP tool `what_changed` leave such a merge out if they list one of its deploys, and give its actor to those that name nobody; so does `blast`, in its answer. `wtc overdue` recognizes the deploy of a merge by the same rule. `--json` and the API list every event.

### `wtc where <ref>`
Composed picture of a change's journey:

1. **BUILD** — events kind=build with `ref = sha` or sha-prefix match, or `artifact/artifacts[]` containing `<ref>`. Image tags resolve to shas through `tag_patterns` (§2), then through what is built in, so `where` accepts either form. Built in is a sha that is a part of the tag by itself, between `-`, `_` or `.`: `sha-abc1234`, `abc1234`, `1.4.2-abc1234`, `102-abc1234`, `main-abc1234-1700000000`, `1.4.2-14-gabc1234`. The last one counts, those with a letter before those without; dates, timestamps and run ids don't. A version without a sha (`1.4.2`) resolves through a git tag of the repo that has the name of the service or image, or whose events are filed under the service (table `git_tags`, from the pollers and webhooks). `auth-v1.4.2` is a version of the service or image `auth` only. If several repos have the version, `where` names them and traces nothing.
2. **INTENT** — merge/push events whose payload references the sha or the image tag produced by step 1 (tag set comes from build-event `artifacts[]`; enrichment in §7 makes this reliable).
3. **APPLIED** — deploy events per env whose `ref` equals the manifest-repo revision(s) from step 2, or whose `artifact` matches a step-1 tag. `removed` is the `removal` that ended them, once none of the objects and clusters has the change any more. `rolled_back` is the rollback or deploy with which an earlier version took its place, by the same measure, and `replaced` the deploy with which a newer one did. A deploy of a later version has the commit as well, if that is an ancestor of the version's commit (see `wtc changes` below). `applied` is the first arrival, on every cluster if there are several, and what the lag counts to; `again` is the latest one, if it was undone in between.

Output: staged tree grouped BUILD → per-env (INTENT ts, APPLIED ts/status), with explicit `unknown` markers and intent→applied lag. A preview needs no INTENT, since it is deployed before its pull request is merged. Accepts an image tag as input (skips step 1). Envs with only a `reconcile` of the commit itself are listed as `unchanged`, or their objects as `still_failing`. `only_for` has the envs that all of its files belong to.

### `wtc show <event-id>`
One event. If it is failed or degraded: the reason, which is `message` in its payload (Flux, Argo CD, `wtc record --reason`, or `details.message` on `/ingest/generic`), else the exit code from `wtc wrap`. For a Flux Kustomization, the objects it changed. For a deploy or rollback with an env and a service, also the newest succeeded one before it (same cluster, if it has one), the changes between the two versions as in `wtc pending`, for a broken one the first that succeeded after it, and for one that succeeded the first of the failures that it ended (`repaired`), which a Slack message names even if the subscription is for failures only. For an alert, `cause`: the change that probably set it off, as in the notification about it. API: `GET /api/v1/events/{id}`.

### `wtc diff <a> <b>`
Per service present in either env: latest `deploy` or `rollback` with status=succeeded in each that no later `removal` ended (of the same Flux or Argo CD object, if both name one, since a service can have several); compare images, all of them if an event lists several (fallback `ref`). Columns: service, a-artifact, b-artifact, drift age (ts delta), last actor. Flag services deployed in exactly one env. When the clusters of an env run different versions, the row says so and lists them.

A Flux or Argo CD deploy names only the manifests commit, which in a repo with all overlays is applied to every env. Its image tag is the one that the nearest merge or push up to that commit set for the same service and env, or else the one that the next replaced. Unknown when a bump in between names no service or env, changed several files, or set several tags; when the commit itself never arrived; never guessed. A HelmRelease deploy names only its chart's version; its commit is the last one with which a Kustomization changed the release, or a ConfigMap or Secret in its namespace, before the install or upgrade (table `flux_releases`). It stays empty when it could be one of several that arrived since the previous one. A failure tells when it began, in the first line of Helm's log: if that was before the latest commit, it is about the one before. A chart from git with `reconcileStrategy: Revision` has the first 12 characters of its own commit in its version (`+<sha>`): `chart_commit` in the payload. If the upgrade brought another chart and no change of the release, that is the `ref`, and `manifests_commit` is the release's. `where` finds a deploy by either. The commit isn't a part of the chart's version when images are compared; without them, it is. With both images known, the row also needs equal chart versions to be in sync. `basis` in the API says what a row went by: `image`, `commit`, `manifests` ("same manifests", not "in sync", also for two commits if none in between is about either env, see `wtc pending`) or `chart` ("same chart", with `in_sync: false` if merges set tags for the service). `where`, `pending`, the matrix, changesets, lead time and `overdue` use the same lookup, so a deploy of a commit's manifests that runs another image doesn't count as that commit.

### `wtc changes`
One row per change, with where it is ([details](setup/changesets.md)). A deploy brings every commit that its version holds and the version before it in the same place didn't: the ancestors of the version's commit, by the parents in the recorded facts of pushes. The default branch is followed by first parents, what a merge brought counts from that merge on, and a commit on another branch is in a version only if it is an ancestor. Without known parents, the order of the merges decides. If the relation to what runs now can't be told, `replaced` says where something newer runs. `only_for` has the envs that all files of a change belong to, if it was ever deployed to envs of these names; it waits for no other. `waiting=true` adds what `pending` says from every earlier stage to the last one (at most 100 per service), and `absent`, the services that don't run there.

In a repo that several services are built from, a change is in an env once all services there that it can be about have it. Commits that touch only manifests (files next to those that the repo's merges set image tags in) arrive when they are applied, whatever image runs.

Left out as changes: merges and pushes that only set image tags, commits whose title has the version of their git tag, commits marked to skip CI that nothing was built from, and those that came with a merged pull request. A bump that was deployed by itself, or that is known to change something else as well, stays. `where` answers for all of them.

### `wtc pending [<from> <to>]`
Without environments, it is about the one that changes head to (the last one of `env_order` that exists, else `prod` by its name, else the last known stage) and the stage before it.

Per service whose version differs: the merges in its repo that the version running in `<from>` holds and the one in `<to>` doesn't (pushes, then builds, stand in when there are no merges), ordered by merge time. Image-tag and version bumps are left out, and so are manifests that arrive without an image. Where nothing but the commit of the manifests is known, the commits in between count that an env didn't get without effect and that aren't only about others (`internal/query/applied.go`): files that rules give to other envs (`placed` in the facts), or a `reconcile` of the Kustomization, which for a HelmRelease is the one that applies it. With an `OCIRepository`, a Kustomization isn't told of commits that leave its files alone, so what others in the cluster applied counts as well, 10 minutes later and while it isn't failing itself. Adds time in `<from>`, alerts since, failed builds and failed deploys of that version. Marks changes whose files hold database migrations: numbered ones in the folders of the usual tools, and `migration_files`. States what it can't know ([details](setup/pending.md)).

### `wtc overdue`
Computed per request, never stored as events. Eight checks over the last 30 days: image bumps merged for an env with no deploy after them, builds/deploys/infra changes still `started`, Flux sources and image automations that keep failing, Flux objects that wait for a dependency, Flux Kustomizations that stopped reconciling, the newest version of an env that the next env never had, and sources silent for 1.5× their longest silence (pollers: failing for 3 rounds). Late = over twice the p90 of the last 20 cases; fixed limits below 5 cases ([details](setup/overdue.md)).

Flux sends nothing when an object is suspended, but a Kustomization ends each run with "next run in 10m0s". Table `flux_reconcilers` has that interval and when it was last heard of, also for repeats that are dropped. It has stopped once the latest message from its cluster is over 1 h and three intervals newer than its own. After silence of the whole cluster, the time starts anew. A reported deletion takes it off the table. HelmReleases and sources promise no next run, so theirs can't be noticed.

A source (`GitRepository`, `HelmChart`, …) deploys nothing, so its events are never deploys. Only a failure and the recovery from it are stored, as `reconcile` without `ref`; later failures count as attempts on the first (`last_attempt`). It is overdue after 15 min, until a Kustomization deletes it or it has said nothing for 1 h while others in its cluster have. Errors that only a change of the object can repair (`InvalidChartReference`, `URLInvalid`, …) aren't retried by Flux, so silence means nothing there. An `ImageUpdateAutomation` that made no commit is treated alike (check `not_updated`), and one that did is a `push`. A HelmChart gets service, env and owner of the HelmRelease that it is named after, and any success of that ends its failure.

An object with `dependsOn` says `DependencyNotReady` every 5 minutes while it waits. That is a state and no event: table `flux_blocked` has since when, the last time, and env, service and owner as the rules tell, since the object may never have run. Anything else that it says ends it, as does the success of the HelmRelease that it waits for, since one that goes on and has nothing to change says nothing. So do 11 min of silence. After 15 min it is overdue, as one item for each cluster, env and message (`objects`, `places`). The message of a HelmRelease names the other one. That of a Kustomization doesn't, so the item names the Kustomizations of that cluster whose latest entry failed, or else those that stopped.

### `wtc gone`
For what disappears without a source saying so. Lists what stands in the given envs, clusters and services: their latest deploys that weren't removed, and what failed there last. `--yes` records one `removal` with all of that as its `places`, each of which it ends. An env or cluster where wtc knows no service can be gone, too, but not one it never heard of. An env is gone once its last removal is newer than any deploy or reconcile there, and nothing runs in it: the matrix leaves it out by default, and `gone` in the facets says since when. API: `GET /api/v1/gone` lists, `POST /api/v1/gone` records.

### `wtc resolve <event-id>...`
Ends an alert that nobody reported the end of. `POST /api/v1/events/{id}/resolve` sets the alert's own row to `succeeded`, with `ended_by_hand` in the payload. Without a time, the row keeps its `ts` and has no `duration_ms`, so DORA leaves it out and the handoff says that nobody knows. It refuses what is no alert, a time before the alert began and one in the future; an alert that is over stays as it is. The source has the last word: whatever it reports about the alert afterwards replaces the manual end, although that has an equal or lower rank.

### `wtc handoff --since 7d`
For whoever takes over. First what is the case now, whenever it began: alerts that fire, deploys and migrations that nothing that worked followed (a run of failures in one place is one entry), rollbacks and deploys by hand past Flux that nothing replaced, and what is overdue except for what only waits longer than usual. A stopped Kustomization that manages a deploy by hand is named there (`stopped`) instead of on its own. Then, per env, the deploys, and for the last stage of `env_order` and envs that are no stage, or for those asked for, the services that run another version than at the beginning, with the changes in between (as in `pending`). Then what was resolved meanwhile, other changes by hand, to configs, infrastructure and databases, removals, services heard of for the first time (unless the whole ledger is younger than the period) and the unmapped-event count (as in `wtc doctor`). Alerts come with their likely cause, five at most. Text, Markdown and Slack messages are written by the same code ([details](setup/handoff.md)).

### `wtc doctor`
Per source: last event age and 24h counts, including sources that are set up and have sent nothing yet; pollers that fail, since when and why; deliveries refused or incomplete in the last day (wrong key or token, source not configured, unreadable body, outdated Argo CD template) with the latest reason, kept in memory; Flux objects that a Kustomization changed over an hour ago and that never reported (`unheard`: the Alert leaves out their namespace, unless `scope` does); services that Flux deploys in several namespaces to one env (`conflicts`); services whose repo has another name for them (`aliases`: the commits of the current deploys, of manifests and image, lead to a repo that nothing else is deployed from, and whose latest builds and merges the current rules all give one other name; not if that name is deployed too, if another repo builds the service, or if the deployed name only adds the env), with the rule that joins them; unmapped (`env=""`) counts with 3 sample titles (builds, merges and pushes normally have no env and don't count), events dated more than 10 minutes in the future with the sources that sent them, db size, retention stats. Exit non-zero if any source silent > threshold.

### Metrics

`/metrics` has the state of the ledger (versions, failed deploys, pending, overdue, DORA over 30 days, doctor's findings) and of wtc. The state comes from the same queries as the CLI. It is read when somebody scrapes, at most once a minute, and at most 1/20 of the time; a scrape waits 5 seconds for it, then takes the previous numbers. If one part fails, its metrics are missing and `wtc_report_success` is 0. Previews are left out of the state and are one env, `preview`, in counters, which bounds the number of series. `wtc_changes_total` counts a change once it ends, unless its `ts` is more than a day ago (backfill). Its series exist from the start for what happened in the last 90 days, since `increase()` can't see a series that begins at 1. The list is in docs/setup/metrics.md.

## 7. GitHub API integration (requires `api_token`)

**Poller — primary ingest when wtc has no public endpoint.** Every `poll_interval`, for each configured repo: list workflow runs, merged PRs, and default-branch commits since the per-repo high-water mark (persisted in the DB), and deployments if a rule names an environment of the repo; normalize through the same parsers and rules pipeline as webhooks. Idempotent via dedup_key, so poller and webhooks can run simultaneously — the poller doubles as the webhook-loss sweeper. First run backfills a bounded window (default 24h).

**Requests.** A listing that fit on one page is asked for with its ETag once its events are stored; GitHub answers 304 while nothing changed and doesn't count that. New `image_patterns`, a different start time and unread files make it a full request again. New rules don't, as they work on the stored events (§3). On 429, a rate-limit 403 or 401 the sweep ends, nothing is asked until the time that the reply gives (`Retry-After`, or the reset of the limit; else 1 minute, doubling, 1 hour at most), and the next sweep begins with the repo that it stopped at. Other 403s, 404, 410 and 451 are asked again after 10 minutes. The same goes for GitLab, except for the ETags.

**Changed files.** For merged PRs, and for commits of the default branch that came without one (a commit that is the first parent of the next, and no merge): fetch the changed files, extract image versions from YAML (`newTag`, `tag`, `digest`, and `image` if its name fits the service) and from what `image_patterns` describes, store old→new tags in payload. For a `path`, the file is fetched at the head commit of the PR, or at the pushed commit, and compared with itself before the diff, so that every tag has the env and service that the file names; those go before the rules. If that fails, the bump is kept without a version, which reads as "unknown". The rules also run for each of those files alone, and their env and service are stored with the tag, since one PR can change several of both. This creates the tag↔manifest-revision link that `where` step 2/3 depends on. Diffs and files beyond the matched values are not stored. What a PR did is kept in memory while sweeps still return it, so its files are fetched once.

**Webhook parity.** `/ingest/github` normalizes `workflow_run`/`push`/`pull_request`/`deployment_status` deliveries through the *same* normalizers as the poller — the nested resource objects are field-identical to the REST structs — so both modes converge on identical Events + dedup keys. Webhook and poller are peer modes: run the webhook for latency and the poller as the idempotent loss-recovery sweeper, or either alone (posture is per-installation; see docs/setup/onboarding.md). Auth is `X-Hub-Signature-256` (HMAC-SHA256 over the raw body), constant-time.

### 7a. GitLab API integration (requires `sources.gitlab.api_token`)

Parity with the GitHub poller on the SCM/CI axis. Every `poll_interval`, for each configured project (`group/service` path): list pipelines, merged MRs, and default-branch commits since the per-project high-water mark; normalize through the same parsers + rules pipeline as the `/ingest/gitlab` webhook, so the two modes converge on identical Events + dedup keys and the poller doubles as the webhook-loss sweeper. First run backfills 24h; each poll re-reads a 1h overlap. Pipeline list items are sparse, so each in-window pipeline gets one detail fetch (finished_at/duration/actor). Auth is `PRIVATE-TOKEN`; `base_url` targets self-managed instances. **MR-diff enrichment** uses the MR *changes* API (same bump regexes as GitHub) to attach real paths + image bumps to the merge event.

## 8. Retention

Daily job: delete events older than `keep` (`preview_keep` for envs matching `preview_envs`), oldest first and in batches, then `PRAGMA incremental_vacuum`.

What says how things are now stays, however old it is (`query.Needed`): the latest successful deploy per env, service, cluster and object that wasn't removed since, the latest outcome there if it is a failure, a failed migration that none followed, and the merges and pushes that tell the images of these deploys, of all that are younger than `keep`, and of the next ones. `ledger_state.complete_since` is the moment before which events were deleted, and queries that list what lies between two versions say when they reach further back.

## 9. Wiring artifacts to ship in docs/setup/

- `github-webhook.md` — org/repo webhook: URL `/ingest/github`, content-type json, secret, events: `workflow_run, push, pull_request` (+ `deployment_status` for deploys by GitHub Actions, see `github-deployments.md`).
- `flux-provider.yaml` — per cluster: `Provider` (type generic-hmac → `/ingest/flux`, secretRef) + `Alert` (eventSeverity: info, sources: Kustomization/*, HelmRelease/*, ImageUpdateAutomation/*) + note to set a cluster identifier (Alert `eventMetadata` or summary) so the fact map carries `cluster`. Validate exact field names against captured fixtures before finalizing.
- `argocd-notifications.yaml` — per Argo instance: notifications-controller webhook service (`X-WTC-Token` from `argocd-notifications-secret`) + the canonical body template `/ingest/argocd` parses (Argo's webhook body is operator-templated — this file IS the contract) + triggers (sync succeeded/failed/running, deployed, health-degraded), merged into the existing ConfigMap with `kubectl patch`; `argocd-subscriptions.yaml` — the global default subscription. Verified against Argo CD v3.4.5 and v3.6.7 captures.
- `gha-report-step.md` — optional composite-action/curl step POSTing `/ingest/generic` with `{kind: build, ref: $GITHUB_SHA, artifacts: [...]}` for pipelines whose tags don't embed the sha (not needed by the operator; kept for generality).
- `Dockerfile` + Helm chart under `deploy/helm/` (primary, in-cluster) + `deploy/compose/docker-compose.yaml` (VMs/local).
