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

That is a handful of events per service and environment. They go with the first cleanup
after something else took their place. Previews aren't kept longer, and neither is anything
that has no environment or service.

A service that is gone without wtc hearing of it, such as with its whole cluster, stays
as well. Tell wtc with
`wtc record --kind removal --env <env> --service <service> --status succeeded --title "..."`.

What lies between two versions can be deleted already. `wtc pending` and `wtc show` say so
instead of listing too few changes.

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
