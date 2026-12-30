# What didn't happen

A promotion that was merged and never applied, a deploy that hung or a Kustomization that
somebody suspended leaves no event behind, so no list of events shows it.
`wtc overdue` does:

```console
$ wtc overdue
Merged, never deployed
  api     sha-6118df8 to prod                PR #231 by bob, merged 2 h ago; usually there within 5 min
Started, never finished
  worker  deploy to staging                  started 3 h ago; usually takes up to 2 min
Stopped reconciling
  cart    Kustomization shop/cart            last heard of 26 h ago, runs every 10 min
                                             it may be suspended or deleted, which Flux doesn't report
Waiting longer than usual
  web     sha-8aa12a4 in staging, not in prod  for 6 days; usually in prod within 20 h
Gone quiet
  flux    staging                            last heard 2 days ago; never over 9 h in the last 30 days
```

- **Portal:** a line on the Board under the open alerts, which opens into the list.
- **Handover:** [`wtc handoff`](handoff.md) has it, too, except for what only waits.
- **API:** `GET /api/v1/overdue`, with `service` and `owner` filters.
- **AI assistants:** the `overdue` tool ([mcp.md](mcp.md)).
- **Scripts:** `--exit-code` fails when anything is listed. Also `--service`, `--owner`
  and `--json`.

## Get told

```yaml
notifications:
  - name: overdue
    match:
      kind: overdue          # env, service, repo and owner narrow it down
    sink:
      type: slack            # or webhook
      url: ${WTC_NOTIFY_SLACK}
```

The server looks every 5 minutes and sends each thing once. Only a subscription that
says `kind: overdue` gets these; one that matches every kind doesn't. A webhook
receives `{"notification": "…", "overdue": {…}}` with the same fields as the API.

What was sent is only kept in memory. After a restart, nothing that was already overdue
is sent again, so something that became overdue while the server was down shows in the
list but isn't sent.

## When something counts as overdue

It is compared with how long the same thing took in the last 30 days, for the same
service and environment. "Usually within 5 min" means 9 in 10 of the last 20 did it in
that time, and twice that is overdue.

| Check | Never sooner than | With fewer than 5 past cases |
|---|---|---|
| **Merged, never deployed**: an image bump for an environment, and no deploy there after it | 15 min | 1 h |
| **Started, never finished**: builds, deploys and infrastructure runs | 15 min | 1 h |
| **Stopped reconciling**: a Flux Kustomization that reports no more runs, while others in its cluster do | 1 h and three of its intervals | the same |
| **Waiting longer than usual**: the newest version of one environment that the next one never had | 1 day | 7 days |
| **Gone quiet**: a source, per cluster, silent for half again its longest silence | 1 h | not judged |

A source needs 20 events over at least a week before it is judged, so weekends are
part of what is usual. Repeats that wtc drops count as signs of life. GitHub and GitLab
are judged by their poller when there is one: it shows up once it has failed for three
rounds, and at least 15 minutes.

Flux doesn't say when somebody suspends an object. But a Kustomization says after each run
when the next one is due, so wtc notices when it doesn't come. The item goes away with the
next run, once a removal is recorded ([`wtc gone`](retention.md#when-something-is-gone)), and
after 30 days. HelmReleases and sources report only what changes, so wtc can't tell when one
of those is suspended. The same goes for a Kustomization whose Alert leaves out the messages
about runs that changed nothing (`exclusionList`).

Not listed:

- [previews](previews.md) of pull requests
- anything a newer version has overtaken
- failures, which did happen and show elsewhere
- alertmanager and hand-recorded changes going quiet
- a service that never ran in the next environment
- a promotion whose service or environment wtc couldn't tell, or to an environment that
  no deploys are reported from

The order of the environments is `env_order`, or else the usual names
([portal.md](portal.md)).

## Leave something out

For a service that is meant to stay in staging, or a cluster you took down:

```yaml
overdue:
  ignore:
    - {service: docs, check: waiting}
    - {source: flux, cluster: old-staging}
```

An entry hides what matches all of its fields: `check` (`not_deployed`,
`not_finished`, `stopped`, `waiting`, `quiet`), `env` (the one where it's missing), `service`,
`repo`, `owner`, `source` and `cluster`, with the same globs as `notifications`.

## When to doubt it

wtc can only say what it has heard. A lost webhook looks exactly like a deploy that
never came, so check the cluster before you act. When the source that would have
reported it has gone quiet or stopped reconciling as well, the item says so.
