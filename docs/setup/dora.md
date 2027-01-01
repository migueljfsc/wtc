# DORA — change-failure rate, MTTR & lead time

wtc turns the change ledger into deploy-quality metrics: **change-failure rate**
and **MTTR** (of production, there per owning team, and of every environment), plus
**lead time** to each environment.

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
deploy failed outright, its version stopped working within `--window` (default `1h`), an
`alert` that began in that time counts against it, or it was rolled back in that time. Tune
the window to your alerting latency.

An alert counts against one deploy: the last one in the same env before it began. If it names
a service that was deployed there within the window, it is the last deploy of that service.
Of several clusters, the alert's own comes first. This is a guess, like the likely cause that
wtc names in a [notification](notifications.md). An alert that was already firing before the
deploy doesn't count.

A rollback, or a merged revert, that names its service counts against the last deploy of that
service only. One without a service counts like an alert.

**MTTR** — the mean firing→resolved duration of resolved alerts in the window. One that
somebody [marked as over](alertmanager.md#an-alert-that-never-ends) without a time doesn't
count. This comes straight from Alertmanager episodes (`endsAt − startsAt`), so it's
only populated once [Alertmanager ingest](alertmanager.md) is wired.

The numbers at the top, and those **by team** (from your
[service catalog](ownership.md)), are about the environment that changes head to, which they
name: the last one of `env_order` that exists or, without that setting, `prod` and the like.
Dev has many more deploys, and mixing them in would hide what goes wrong in production. The
table **by env** has all of them. With an `env` filter, it is the last one of those. If wtc
can't tell, because none has a known name, they are about all environments.

**Lead time** — how long a change took to reach an environment, from when it
first entered the pipeline (its earliest `build`/`merge`/`push`) to its first
succeeded deploy there. A deploy counts for every change that
[its version brought](changesets.md#how-grouping-works), so a release of ten pull requests
gives ten lead times. wtc reports the **median** and **p90**
per env.

Only changes that came in an image count. One to manifests is there as soon as Flux or
Argo CD applies it, minutes after the merge, and says nothing about how long a feature waits
for its release. wtc says how many it left out (`applied` in the API). In an environment
where it knows the commit of no image, such as that of a platform team, they are all there
is, and count.

This is pipeline lead time, not literal first-commit→deploy — the
commit's authored time would need compare-API enrichment. The deploys are those of the
window, and the changes in them can be older.

## Prerequisites

- **MTTR and alert-driven failures** need [Alertmanager ingest](alertmanager.md).
  Without it, change-failure rate still counts failed deploys and rollbacks.
- **By-team** grouping needs [ownership](ownership.md) configured.

## Surfaces

- **CLI:** `wtc dora [--since 30d] [--until …] [--window 60m] [--json]`.
- **API:** `GET /api/v1/dora?since=…&until=…&window=60m`.
- **Portal:** *Delivery to prod* on Insights has the change failure rate, lead time, time
  to recover and incidents, and then the same per environment. The page of a service
  counts its deploys to that environment, too.

The failure attribution, MTTR, and lead time are a documented, deterministic
computation — no ML, no external service.
