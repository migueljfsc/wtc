# DORA — change-failure rate, MTTR & lead time

wtc turns the change ledger into deploy-quality metrics: **change-failure rate**
and **MTTR** (overall and grouped by environment and owning team), plus **lead
time** to each environment.

```bash
wtc dora --since 30d
wtc dora --since 90d --window 2h --json
```

## What it measures

**Deploys** — every deploy that succeeded or failed. Flux and Argo CD report each commit
they apply, even one that changes nothing for the app, and report again when an app
recovers. Those only count when they bring a version the environment didn't have: another
image tag, or another commit where wtc
[can't tell the image](flux.md#which-image-an-environment-runs). What was running when you
connected Flux doesn't count, either. The rest is shown as
"not counted" (`unchanged` in the API). A change to configuration alone, such as replicas,
is therefore not a deploy here, even if it fails. Going back to an earlier version in git is one, a
`rollback` is not: it is the failure of the deploy before it.
A HelmRelease counts with every install and upgrade.

[Previews](previews.md) of pull requests don't count at all, nor do alerts about them.
Ask for one with `env` to see its numbers.

**Change-failure rate** — of these deploys, the fraction that "failed": the
deploy failed outright, its version stopped working within `--window`, **or** an
`alert` began in the **same env** within `--window` after it (default `1h`), **or**
it was rolled back in that time. An alert that was already firing before the deploy doesn't
count. A rollback, or a merged revert, that names its service counts against the last deploy
of that service only; one without a service counts like an alert. For alerts, env is the
correlation key — alerts often carry no clean
service, so matching on env keeps the signal robust. Tune the window to your
alerting latency.

**MTTR** — the mean firing→resolved duration of resolved alerts in the window.
This comes straight from Alertmanager episodes (`endsAt − startsAt`), so it's
only populated once [Alertmanager ingest](alertmanager.md) is wired.

CFR and MTTR are reported three ways: **overall**, **by env**, and **by owner**
(the team from your [service catalog](ownership.md)). A group appears only when
it has a non-empty key, so unmapped env/owner rows still count toward the
overall totals but don't create noise groups.

**Lead time** — how long a change took to reach an environment, from when it
first entered the pipeline (its earliest `build`/`merge`/`push`) to its first
succeeded deploy there. wtc groups every event carrying one app commit sha (the
same tag↔sha join `wtc where` performs) and reports the **median** and **p90**
per env. This is pipeline lead time, not literal first-commit→deploy — the
commit's authored time would need compare-API enrichment. It's windowed like
the rest of DORA, so use a window at least as long as your promotion cycle: a
build that falls outside the window can't anchor a change's start.

## Prerequisites

- **MTTR and alert-driven failures** need [Alertmanager ingest](alertmanager.md).
  Without it, change-failure rate still counts failed deploys and rollbacks.
- **By-team** grouping needs [ownership](ownership.md) configured.

## Surfaces

- **CLI:** `wtc dora [--since 30d] [--until …] [--window 60m] [--json]`.
- **API:** `GET /api/v1/dora?since=…&until=…&window=60m`.
- **Portal:** a *Delivery quality (DORA)* section on Insights — change-
  failure rate, MTTR, lead time to production, incident count, and a per-env
  breakdown (CFR / MTTR / lead time).

The failure attribution, MTTR, and lead time are a documented, deterministic
computation — no ML, no external service.
