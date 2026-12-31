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
Can't be fetched
  search  HelmChart flux-system/shop-search in prod  failing for 40 min
                                                     invalid chart reference: no 'search' chart with version matching '2.4.0' found
Held up by a dependency
  flux    Kustomizations shop/api, shop/docs, shop/mail +4 in staging  for 50 min
                                                                       Kustomization infra/gateway fails there, which may be why
Stopped reconciling
  cart    Kustomization shop/cart in prod    last heard of 26 h ago, runs every 10 min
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

Slack gets the error of what can't be fetched or updated, unless the sink has `omit_reason: true`.
Webhooks don't get it.

## When something counts as overdue

It is compared with how long the same thing took in the last 30 days, for the same
service and environment. "Usually within 5 min" means 9 in 10 of the last 20 did it in
that time, and twice that is overdue.

| Check | Never sooner than | With fewer than 5 past cases |
|---|---|---|
| **Merged, never deployed**: an image bump for an environment, and no deploy there after it | 15 min | 1 h |
| **Started, never finished**: builds, deploys and infrastructure runs | 15 min | 1 h |
| **Can't be fetched**: a Flux source that keeps failing, such as a `GitRepository` or a `HelmChart` | 15 min | the same |
| **Can't update image tags**: a Flux `ImageUpdateAutomation` that keeps failing | 15 min | the same |
| **Held up by a dependency**: Flux Kustomizations and HelmReleases that wait for what is in their `dependsOn` | 15 min | the same |
| **Stopped reconciling**: a Flux Kustomization that reports no more runs, while others in its cluster do | 1 h and three of its intervals | the same |
| **Waiting longer than usual**: the newest version of one environment that the next one never had, by itself or in a later one | 1 day | 7 days |
| **Gone quiet**: a source, per cluster, silent for half again its longest silence | 1 h | not judged |

A source needs 20 events over at least a week before it is judged, so weekends are
part of what is usual. Repeats that wtc drops count as signs of life. GitHub and GitLab
are judged by their poller when there is one: it shows up once it has failed for three
rounds, and at least 15 minutes.

When Flux can't fetch a source, what it deploys from it stays as it is. Nothing else may say
why: a HelmRelease that asks for a chart version that doesn't exist only waits. The Alert
needs the [sources](flux.md#when-flux-cant-fetch-something) for this. An item goes away once
Flux can fetch the source again or deletes it. Flux repeats a failure every 15 minutes at the
latest, so if that stops for an hour while others in the cluster still report, somebody
suspended or deleted the source. Some errors Flux doesn't retry, such as a chart version that
doesn't exist or an invalid URL. These stay in the list until the source is changed, and for
30 days at most. All of this goes for an `ImageUpdateAutomation`, too. While one fails, for
example because its deploy key may only read, new images don't get to its environment.

A Kustomization or HelmRelease with `dependsOn` waits until the others are ready, and gets no
new version meanwhile. Whatever waits in one environment is one item, since dozens can wait for
the same: `--json` lists all of them as `objects`. A HelmRelease says which other one it waits
for, so there is an item for each of those. A Kustomization doesn't. wtc then names the
Kustomizations of the cluster that fail or stopped, or the command that tells. The item goes
away once they go on, or the HelmRelease that they wait for works again, and after 11 minutes
without another word, for example because somebody suspended or deleted them.

Flux doesn't say when somebody suspends an object. But a Kustomization says after each run
when the next one is due, so wtc notices when it doesn't come. The item goes away with the
next run, once a removal is recorded ([`wtc gone`](retention.md#when-something-is-gone)), and
after 30 days. HelmReleases, sources and image automations report only what changes, so wtc
can't tell when one of those is suspended. The same goes for a Kustomization whose Alert leaves out the messages
about runs that changed nothing (`exclusionList`).

Not listed:

- [previews](previews.md) of pull requests
- anything a newer version has overtaken
- failed builds and deploys, which did happen and show elsewhere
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
`not_finished`, `not_fetched`, `not_updated`, `blocked`, `stopped`, `waiting`, `quiet`), `env`
(the one where it's missing), `service`, `repo`, `owner`, `source` and `cluster`, with the same globs
as `notifications`.

## When to doubt it

wtc can only say what it has heard. A lost webhook looks exactly like a deploy that
never came, so check the cluster before you act. When the source that would have
reported it has gone quiet, stopped reconciling, waits for a dependency or can't be fetched,
the item says so.
