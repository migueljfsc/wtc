# testdata/ — frozen real payloads

**Fixture-first rule:** no normalizer exists without a golden
test against a real captured payload. These files are the contract between
the outside world and `internal/ingest/*` — never hand-edit one to make a
test pass; re-capture instead.

## How they were captured

`wtc serve --capture-dir ./testdata/raw` dumps every raw ingest body +
headers (`raw/` is gitignored). Fixtures here are curated copies:

- `github/rest/` — poller API responses from the real repos
  (migueljfsc/{wtc,motorcycle-journey,...}), July 2026. Covers the full
  workflow_run lifecycle (queued/in_progress/completed × success/failure —
  the queued/in_progress pair captured by re-running a live build under a
  5s poll), a merged PR, a PR file list, a default-branch commit, and empty
  responses.
  `tags.json` is from December 2026.
- `flux/` — notification-controller deliveries from a kind cluster
  running Flux v2.9 (podinfo reconciles): Kustomization success + failure,
  HelmRelease install. These pinned the real `X-Signature: sha256=<hex>`
  format and the `metadata.revision` shape (`master@sha1:<sha>`).
  From Flux v2.10: `helmrelease_upgrade_v8.json` and `_v9.json` (two upgrades to other
  values of the same chart version), `image_automation_up_to_date.json` and
  `image_automation_pushed.json` (the text after the first line is the commit message,
  which `messageTemplate` decides on), and `image_automation_failed.json` (a repository that
  allows only reading).
  From Flux v2.10 in a kind cluster, to link HelmReleases to commits:
  `kustomization_changed_release.json`, `_changed_values.json` (a ConfigMap that holds a
  release's values), `_deleted_release.json` and `_changed_release_partly.json` (a quota
  stopped the apply halfway; the message doesn't say that `HelmRelease/apps/api` had been
  changed), and what helm-controller sent: `helmrelease_upgrade_same_chart.json`,
  `_upgrade_failed.json`, `_rollback.json`, `_uninstall.json`.
  `sequence_chart_from_git.json` (an array, in the order of arrival) has the deliveries for
  two releases whose charts come from a git repo with `reconcileStrategy: Revision`, one of
  them with `valuesFiles`: commits to the chart, to the release, and to both.
  `sequence_retries.json` (an array as well) has releases that broke: with `strategy:
  RetryOnFailure` (`web`, `boot`, and `loose`, which no Kustomization applies), with
  `remediation` (`cart`, `mail`) and with failing Helm tests (`tests`). The fix for `web`
  landed during its last retry. Some of the retries in the middle are left out.
  From Flux v2.10, what is removed: `helmrelease_uninstall_remediation.json` (after a failed
  install), `kustomization_finalized.json` (a deleted Kustomization),
  `kustomization_finalized_echo.json` (what it still says right after that) and
  `kustomization_finalized_kept.json` (all of its objects are excluded from pruning).
  From Flux v2.10 with an `OCIRepository`: `kustomization_oci_progressing.json` and
  `kustomization_oci.json` (pushed with `flux push artifact --revision`),
  `helmrelease_oci_upgraded.json` (its chart is from a registry, too) and
  `kustomization_oci_no_origin.json` (pushed without a revision).
  From Flux v2.10, what a reconcile changed: `kustomization_nothing_changed.json`; a broken
  image and its repair with `kustomization_changed_deployment.json`, `_health_failed.json`,
  `_changed_deployment_fixed.json`, `_health_passed.json` and
  `_changed_deployment_succeeded.json`; `kustomization_pruned_objects.json` and
  `kustomization_build_failed.json`. Changes made with kubectl to a HelmRelease with
  `driftDetection`: `helmrelease_drift_detected.json` (its severity is `error`),
  `_drift_corrected.json`, `_drift_removed.json` and `_drift_recreated.json`. A source:
  `gitrepository_new_artifact.json`, `_failed.json` and `_recovered.json`, and
  `helmchart_failed.json` (no such version, from v2.10). What waits for
  another Kustomization, whose name it doesn't say: `kustomization_waits_for_dependency.json`.
  A HelmRelease does: `helmrelease_waits_for_dependency.json`, and
  `helmrelease_dependency_missing.json` for one that doesn't exist.
  Commits that only set Flux up (`kustomization_changed_automation.json`) and one of
  Crossplane's objects that has a kind of the same name (`kustomization_changed_crossplane.json`).
  From Flux v2.10 with the Flux Operator, previews of pull requests:
  `helmrelease_preview_installed.json`, `_upgraded.json` and `_uninstalled.json` (annotated
  as its guide does), `helmrelease_preview_by_namespace.json` (without annotations) and
  `kustomization_preview_pinned.json` (its source is pinned to a commit).
  `kubectl_get_ks_hr.json` is no delivery but what `kubectl get ks,hr -A -o json` prints,
  for `wtc init flux`.
- `argocd/` — notifications-controller webhook deliveries from Argo CD
  v3.4.5 (kind cluster, `argocd` namespace) driven by
  `docs/setup/argocd-notifications.yaml` against three guestbook
  (argoproj/argocd-example-apps) Applications wired to exercise each tier of
  the env-inference matrix: `sync_succeeded.json`/`sync_running.json`
  (`wtc-guestbook-labeled`, `labels.env=staging`), `sync_failed.json`
  (`wtc-guestbook-ns`, path pointed at a nonexistent dir — Argo calls this
  `operationPhase: Error`, not `Failed`, when manifest generation itself
  can't run), `health_degraded.json` (`demo-api-staging`, live image patched
  to a nonexistent tag — health degrades independent of any new sync;
  `operationPhase` stays `Succeeded`, the last real one),
  `sync_succeeded_env_from_namespace.json` (`wtc-guestbook-ns`,
  `destNamespace: staging`, no label) and
  `sync_succeeded_env_from_name_suffix.json` (`demo-api-staging`,
  `destNamespace: prod` — neither label nor namespace signal "staging", only
  the app name suffix does). `envLabel` is a field wtc's canonical template
  adds beyond the originally-specified list (app/project/revision/.../
  triggeredBy) — no field in that list carries Application labels, and the
  "env app label" inference tier is untestable without it; flagged for
  operator confirmation before the parser stage.
  From Argo CD v3.6.7, with the template that sends `syncedRevision`:
  `first_sync_running.json` (no `revision` yet), `first_sync_succeeded.json`,
  `unsynced_revision.json` (the same app pointed at another commit without a sync) and
  `multi_source_succeeded.json` (a chart from a Helm repo plus a git source).
  With the template that sends `deletedAt`: `app_deleted.json`, `app_deleted_kept.json`
  (its resources stay), `app_deleted_never_synced.json`, `app_deleted_adopted.json` (its
  resources were there before it, so it was never synced either),
  `app_deleted_mid_sync.json` and `app_deleted_mid_sync_done.json` (the same app 43
  seconds later).
- `gitlab/api/` — poller REST responses from a real gitlab.com project
  (`migueljfsc/wtc-demo-gitlab`, GitLab 19.x): pipeline detail
  success/failed, the sparse pipelines list, merged MRs, an MR *changes* diff
  carrying the kustomize `newTag` bump (`sha-0000000`→`sha-190b65d7`), a
  commit, all captured via `curl` with `PRIVATE-TOKEN`. `tags.json` is from the public
  project `gitlab-org/gitlab-runner`, with the names and email addresses replaced.
- `gitlab/webhook/` — Pipeline / Merge Request / Push hook bodies read back
  from the project **hook-events log** (`GET
  /projects/:id/hooks/:id/events` — GitLab records the real request body even
  when delivery to an unreachable URL fails, so no tunnel is needed;
  `X-Gitlab-Token` comes back `[REDACTED]`, never a secret on disk).
  `push_root_only.json` touches only a root file → the `env=""` case. `tag_push.json` is
  the sample from GitLab's documentation.
- `github/webhook/` — real deliveries from `migueljfsc/wtc` read back via the
  **hook-deliveries API** (`GET /repos/:o/:r/hooks/:id/deliveries/:id` —
  GitHub records the request body even when the target 404s, so no tunnel is
  needed): `workflow_run_completed_success.json` (a `ci` run on a PR branch),
  `workflow_run_completed_failure.json` (a real scheduled `demo-web` failure),
  `push.json` (one commit, file paths present), and `pull_request_opened.json`
  (the drop path — only merges are change intents). The nested
  `workflow_run`/`pull_request` objects are field-identical to the poller's
  REST structs, so the envelope parsers reuse them. `X-Hub-Signature` is
  derived from the secret (safe to keep), never a raw token.
- `migrations/` — what migration tools wrote (stdout, then stderr), December 2026, run in
  containers against Postgres 16 or SQLite: Flyway 13, its Maven and Gradle plugins 11.8,
  Liquibase 4.33, golang-migrate, goose, dbmate, Atlas, Alembic, Django, Prisma 6, Knex,
  Sequelize, TypeORM, Rails, Laravel, sqlx and Entity Framework 9. `-applied` ran two
  migrations, `-nothing` is the same run again, `-failed` has a good and a broken one, and
  `-down` goes back. An empty file is a tool that says nothing when there is nothing to do.
- `helm/` — what `helm history -o json` and `helm get manifest` of Helm 4 said about a small
  chart in a kind cluster, December 2026: right after an install, a failed upgrade, a
  rollback, and an upgrade with `--rollback-on-failure`. All values are made up. Helm 3.16
  writes the same fields.
- `kubectl/` — what `kubectl get -o json` of v1.37 said about workloads in a kind cluster,
  December 2026: one Deployment, and two with a CronJob. `get_deployment_of_flux.json` is one
  that Flux 2.10 applied, `get_kustomization.json` what applied it, and
  `get_helmrelease.json` a HelmRelease with drift detection. All values are made up.
- `terraform/` — what `apply` and `destroy` of Terraform 1.16 and OpenTofu 1.13 wrote to
  stdout, with and without `-json`, December 2026. All resources are `terraform_data`, so
  no provider or account is involved. In `-failed` a provisioner fails after other
  resources were done.

## Gaps (deliberate)

- **Terraform actions** (`Actions: 1 invoked.`) need a provider that has some. The tests
  use the line as Terraform's source builds it.

- **`flyway undo`** needs a paid edition. wtc records it without knowing what ran.

- **ArgoCD `triggeredBy`** — `null` in every captured fixture. Every sync in
  this batch was triggered by patching `Application.operation` directly via
  `kubectl` (cluster-admin, no Argo user session), which never populates
  `operation.initiatedBy.username`. Needs a sync triggered through an
  authenticated `argocd` CLI/UI session (or Argo's own auto-sync) to pin the
  populated shape.

Golden tests live next to their normalizers
(`internal/ingest/github/normalize_test.go`, `internal/ingest/flux/flux_test.go`,
`internal/ingest/argocd/argocd_test.go`,
`internal/wrap/migrations_test.go`, `internal/wrap/terraform_test.go`,
`internal/wrap/helm_test.go`).
