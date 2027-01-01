<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/logo-dark.svg">
  <img src="docs/assets/logo-light.svg" alt="wtc" width="250">
</picture>

### What the change? `git log` for production.

One self-hosted place that records every build, deploy, config change and alert,<br>
whatever tool it came from, and tells you what changed, where, and what it broke.

[![CI](https://github.com/migueljfsc/wtc/actions/workflows/ci.yml/badge.svg)](https://github.com/migueljfsc/wtc/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/migueljfsc/wtc?color=FFA63D)](https://github.com/migueljfsc/wtc/releases)
[![License](https://img.shields.io/badge/license-Apache--2.0-5B7BFF)](LICENSE)

**[Open the live demo](https://wtc.migueljfsc.dev)**

[Try it](#try-it) ·
[What it answers](#what-it-answers) ·
[Sources](#what-it-listens-to) ·
[Run it for real](#run-it-for-real) ·
[Docs](#documentation)

</div>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/board-dark.webp">
  <img src="docs/assets/board-light.webp" alt="The wtc board: one row per change, showing which environments it has reached, what waits for prod, and an open alert on top">
</picture>

<p align="center"><sub>The board: every change on its way to prod. Color is age, from yellow (just now) to blue (days ago).</sub></p>

## Try it

**[wtc.migueljfsc.dev](https://wtc.migueljfsc.dev)** opens on a week of made-up
history, with no sign-in. The real server runs [inside your browser](deploy/demo/README.md),
so you can change anything and nobody else sees it.

Or run it on your machine:

```bash
git clone https://github.com/migueljfsc/wtc && cd wtc
docker compose up --build
```

Open <http://localhost:8484> and sign in with `demo-token`. You get the API, the
portal and a week of made-up history. Nothing connects to your systems, and the
data is gone when you stop it.

To run it in your cluster, there is a Helm chart:
`helm install wtc oci://ghcr.io/migueljfsc/charts/wtc`. The
[onboarding guide](docs/setup/onboarding.md) connects it to GitHub or GitLab, and to Flux or
Argo CD.

## What it answers

### What changed?

```console
$ wtc log --env prod --since 14h
TIME              ENV   KIND    STATUS     SERVICE   VERSION      TITLE                                         ACTOR
2026-12-24 06:03  prod  deploy  succeeded  catalog   sha-546fe97  feat: sort products by rating (#45 by alice)  bob
2026-12-24 05:10  prod  deploy  succeeded  checkout  sha-c871dbd  feat: add express checkout (#46 by bob)       bob
2026-12-24 00:55  prod  alert   started    api       -            HighErrorRate: 6% of requests to api fail     -
2026-12-24 00:43  prod  deploy  succeeded  api       sha-3899501  feat: rate limit by API key (#216 by carol)   alice
```

A deploy goes by the pull request that it brought, even if the tool that made it only
knows a commit of the manifests.

In the portal, the same question reads at a glance: one line per service, one dot
per deploy, red while an alert fires.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/timeline-dark.webp">
  <img src="docs/assets/timeline-light.webp" alt="The timeline: a line per service with a dot and a commit title for each deploy to prod over a week, a failed deploy, and an alert that started right after a deploy">
</picture>

### What broke it?

`wtc blast <alert>` ranks the changes before an alert by how likely they caused
it, and the Slack message about an alert
[names the likeliest one](docs/setup/notifications.md#alerts-name-their-likely-cause),
with the last version that ran without alerts. In the portal, **Investigate**
shows the hours around the alert with those causes numbered.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/alert-dark.webp">
  <img src="docs/assets/alert-light.webp" alt="The hours around an open alert: the line of the api service turns red 12 minutes after a deploy, which is numbered as the most likely cause">
</picture>

### Where is this commit?

`wtc where 3899501` follows a commit from build to merge to each environment, says what
is missing on the way, and what has replaced it since. It takes a sha, an image tag or a
full image name.

### How do two environments differ?

`wtc diff staging prod` compares what runs right now. Add `--at 3d` to compare
what ran three days ago.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/diff-dark.webp">
  <img src="docs/assets/diff-light.webp" alt="Versions per service across dev, staging and prod: joined bars run the same version, outlined ones are behind">
</picture>

### What am I about to ship?

`wtc pending` lists the pull requests a promotion would bring to prod,
who made them, which ones bring a database migration, and how they have done in staging.
`--markdown` makes it [ready for the promotion PR](docs/setup/pending.md).

### What didn't happen?

`wtc overdue` lists promotions that were merged but never deployed, runs that never
finished, repositories and charts that Flux can't fetch, image tags that it can't update,
what waits for a dependency, Kustomizations that somebody may have left suspended, versions
that wait longer than usual and sources that went quiet. It learns what is usual by itself,
and can [tell you in Slack](docs/setup/overdue.md#get-told).

### What do I hand over?

`wtc handoff --since 8h` says what still fires, is broken, rolled back or overdue, what is
new in prod and who changed something by hand. The portal has a page for it, and the server can
[post it to Slack](docs/setup/handoff.md#post-it-to-slack) every day.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/handoff-dark.webp">
  <img src="docs/assets/handoff-light.webp" alt="The handoff: an alert that fires with its likely cause, a failed deploy with the reason, a promotion that was merged but never deployed, and what is new in prod">
</picture>

### How is this service doing?

Versions, deploys and alerts on one time axis, delivery time, and what is still
waiting.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/services-dark.webp">
  <img src="docs/assets/services-light.webp" alt="One service's page: versions per environment, deploys and alerts over a week, build-to-prod time and history">
</picture>

### Ask your AI assistant

`wtc mcp` lets Claude Code, Cursor and other assistants ask all of this while you
work. It can only look, never change anything ([set it up](docs/setup/mcp.md)).

## What it listens to

| Source | How it arrives | Guide |
|---|---|---|
| **GitHub** | API poller (outbound only) or webhooks | [poller](docs/setup/github-poller.md), [webhooks](docs/setup/github-webhook.md) |
| **Deploys by GitHub Actions** | the same, for the environments you name | [github-deployments.md](docs/setup/github-deployments.md) |
| **GitLab** | API poller or webhooks | [gitlab.md](docs/setup/gitlab.md) |
| **Flux** | notification-controller | [flux.md](docs/setup/flux.md) |
| **Argo CD** | notifications-controller | [argocd.md](docs/setup/argocd.md) |
| **Alertmanager** | webhook receiver | [alertmanager.md](docs/setup/alertmanager.md) |
| **Helm, kubectl, Terraform, scripts** | `wtc wrap -- helm upgrade …` | [wrap.md](docs/setup/wrap.md) |
| **Database migrations** | `wtc wrap -- flyway migrate` | [schema-changes.md](docs/setup/schema-changes.md) |
| **Anything that sends JSON** | a mapping in the config, no code | [mapping-webhook.md](docs/setup/mapping-webhook.md) |
| **A person** | `wtc record --kind manual …` | |

It sends changes on, too: to Slack, webhooks and Grafana annotations
([notifications](docs/setup/notifications.md)), a
[Slack digest](docs/setup/handoff.md#post-it-to-slack), an Atom feed and
[Prometheus metrics](docs/setup/metrics.md) about your deploys and wtc itself, with
Grafana dashboards and alert rules.

## Why wtc

- **Neutral.** New Relic, Datadog and Harness track changes inside their own
  platforms. wtc stands on its own and works with whatever tools you use.
- **Private.** It can run with no public endpoint: the pollers only make outbound
  calls. Tokens and passwords are redacted before anything is stored.
- **Small.** One static Go binary with SQLite inside. Postgres, MySQL and MariaDB are optional.
- **Honest.** An event whose environment can't be worked out is flagged by
  `wtc doctor`, never guessed. `wtc explain` shows which rule set each field.
- **Repeatable.** Every event has a stable key, so lost webhooks, re-reads and
  controller re-sends never create duplicates.

## Run it for real

**In a cluster:** the [onboarding guide](docs/setup/onboarding.md) goes from a
fresh cluster to live data, with the Helm chart, GitHub, and Flux or Argo CD.

**On a VM:** start from [deploy/compose](deploy/compose) and
[deploy.md](docs/setup/deploy.md).

**From source** (Go, and Node for the portal):

```bash
make build
./bin/wtc init                        # writes wtc.yaml and prints a checklist
export WTC_API_TOKEN=$(openssl rand -hex 16)
export WTC_GH_API_TOKEN=<github PAT>  # read-only: Actions, Contents, Pull requests
./bin/wtc serve --config wtc.yaml &
./bin/wtc doctor                      # is every source reporting?
```

Prebuilt binaries for Linux and macOS are on the
[releases page](https://github.com/migueljfsc/wtc/releases); the image is
`ghcr.io/migueljfsc/wtc`. Both have the portal in them, on port 8484.

## Command line

Every command that reads data takes `--json`.

| | |
|---|---|
| `log` | the timeline, newest first, with full-text search (`-q`) |
| `where` | one commit's journey through the environments |
| `diff` | what two environments run, now or in the past |
| `changes` | builds and deploys grouped into one line per commit |
| `blast` | what happened before a moment or an alert, the likely causes first |
| `dora` | change failure rate, time to recover and lead time |
| `handoff` | what to look at, and what happened, for whoever takes over |
| `record`, `wrap` | add a change by hand, or by running a command |
| `gone` | mark an environment, cluster or service that doesn't exist any more |
| `resolve` | end an alert that nobody reported the end of |
| `show` | one event: why it failed, and what a deploy brought |
| `doctor`, `explain` | source health, and why an event was classified the way it was |
| `export`, `backup` | take the data with you |
| `mcp` | let an AI assistant ask these questions |
| `completion` | Tab completion for your shell |

Tab also completes the names in your ledger, such as `wtc log --env <Tab>` or
`wtc diff staging <Tab>`, `wtc blast <Tab>` lists the newest alerts and
`wtc show <Tab>` the newest events. Add this to
`~/.zshrc` (after `compinit`), or the same with `bash` to `~/.bashrc` (needs the
`bash-completion` package):

```bash
source <(wtc completion zsh)
```

The names come from the server in `WTC_SERVER`, with the token in `WTC_API_TOKEN`; a
read-only one is enough. Without them, Tab completes only commands and flags.

## How it works

```mermaid
flowchart LR
  subgraph Sources
    A["GitHub, GitLab"]
    B["Flux, Argo CD"]
    C["Alertmanager"]
    D["wrap, record, any JSON"]
  end
  A --> N
  B --> N
  C --> N
  D --> N
  N["Normalize<br/>environment, service and owner rules,<br/>redaction"] --> S[("One events table<br/>SQLite, Postgres or MySQL")]
  S --> API["JSON API"]
  API --> CLI["CLI"]
  API --> UI["Portal"]
  S --> OUT["Slack, Grafana,<br/>Prometheus, Atom"]
```

Each logical change is one row that is updated as it progresses, not one row per
status. The command line and the portal only talk to the API; nothing but the
server opens the database. The schema and the API are described in
[docs/SPEC.md](docs/SPEC.md).

## Documentation

| Set up | Understand | Operate |
|---|---|---|
| [Onboarding](docs/setup/onboarding.md) | [Changesets](docs/setup/changesets.md) | [Deploying](docs/setup/deploy.md) |
| [Portal](docs/setup/portal.md) | [DORA metrics](docs/setup/dora.md) | [Retention](docs/setup/retention.md) |
| [Many clusters](docs/setup/multi-cluster.md) | [Ownership](docs/setup/ownership.md) | [Backups](docs/setup/backup.md), [export](docs/setup/export.md) |
| [Build reports from CI](docs/setup/gha-report-step.md), [previews](docs/setup/previews.md) | [Schema and API](docs/SPEC.md) | [Postgres, MySQL, MariaDB](docs/setup/databases.md) |
| [AI assistants](docs/setup/mcp.md) | [Before you promote](docs/setup/pending.md) | [What didn't happen](docs/setup/overdue.md) |

Working on wtc itself: the [engine](internal/README.md), the
[portal](ui/README.md), the [live demo](deploy/demo/README.md), the
[test fixtures](testdata/README.md) and the
[workflows](.github/workflows/README.md) each have their own README. `make test`
and `make lint` must pass.

## License

[Apache-2.0](LICENSE)
