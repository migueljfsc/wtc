# Retention

Prune old events so the ledger (and the SQLite file) stay bounded. The whole
job is **opt-in**: it does nothing until you set `keep`, so a fresh install
never silently deletes.

Add to `wtc.yaml`:

```yaml
retention:
  keep: 180d          # events older than this go, unless they still say how things are
  preview_keep: 30d   # shorter window for previews of pull requests; defaults to keep
  interval: 24h       # run cadence; default 24h once keep is set
```

Durations accept `s`/`m`/`h` plus standalone `d`/`w` (`180d`, `2w`).

## What stays

Some services aren't deployed for months, and `wtc diff`, the board and the metrics still
have to know what they run. So these stay, however old they are:

- the latest deploy that worked of each service, per environment and cluster. If a service
  has several releases or apps, that of each one
- deploys and database migrations that failed, as long as nothing followed them there
- the pull requests and pushes that tell which image these deploys brought

- of the commits that Flux applied without changing anything, the ones that tell what
  a deploy brought. The others are deleted after 30 days, whatever `keep` is

That is a handful of events per service and environment. They go with the first cleanup
after something else took their place. Previews aren't kept longer, and neither is anything
that has no environment or service.

What is gone without wtc hearing of it, such as a whole cluster, stays as well, until you
[tell wtc](#when-something-is-gone).

What lies between two versions can be deleted already. `wtc pending` and `wtc show` say so
instead of listing too few changes.

## When something is gone

Flux, Argo CD and `wtc wrap -- helm uninstall` report what they remove. Nobody reports a
cluster that was switched off, so what ran there still counts as running. Say so with
`wtc gone`, which first lists what that means:

```
$ wtc gone --env old
environment old is gone

ENV  CLUSTER  SERVICE  VERSION      STATUS     SINCE
old  eks-1    api      sha-aaaaaaa  succeeded  2026-03-02 14:10
old  eks-1    web      sha-ccccccc  failed     2026-04-11 09:32

Nothing is recorded yet. To mark this as gone (2 services), add --yes.
```

`--env`, `--cluster` and `--service` take several names, and together they narrow it down:
`--service legacy-api --env staging,prod`. With `--yes` it is one `removal` in the
timeline. From then on:

- `wtc diff`, the board, `wtc overdue`, the handoff and the metrics leave out what is gone.
  An environment that nothing runs in any more is no column in the portal, except when you
  look at a time before.
- `wtc log` and the filters still find its history, until the cleanup deletes it.
- Whatever is deployed there later counts as running again. There is no other way to take
  it back, so read the list first.

It needs a token that may write. Over HTTP, it is `GET` and `POST /api/v1/gone`.

## Behaviour

- Two windows: rows of [previews](previews.md) (`preview_envs`) are pruned at
  `preview_keep`; everything else — including unmapped `env=""` rows — at `keep`,
  except for what stays.
- Runs once on startup (cleans stale rows even on a box that restarts daily),
  then every `interval`.
- Deletes on the single writer connection, so it serializes with ingest — no
  `SQLITE_BUSY`. In SQLite, freed pages are reclaimed with `PRAGMA incremental_vacuum`
  (the DB is opened `auto_vacuum=INCREMENTAL`). The full-text index stays in
  sync automatically.
- Deletes a few hundred events at a time, the oldest first, so that what arrives meanwhile
  doesn't have to wait.
- Disabled entirely when `keep` is unset or zero.

## Check it

`wtc doctor` reports total events, DB size, and how far back the ledger goes, which should
be about `keep`. It doesn't count what stays longer:

```
events: 12043 total · db 4.2 MiB · oldest 179h ago
```
