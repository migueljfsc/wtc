# Wiring GitHub via the API poller (primary path)

The poller pulls workflow runs, merged PRs, default-branch commits, git tags and, if you
want, [deployments](github-deployments.md) for each configured repo. It needs only **outbound** HTTPS to api.github.com — no
public endpoint, no webhooks. It is idempotent (stable dedup keys), so it also
backfills anything a webhook deployment missed.

## 1. Token

Fine-grained PAT scoped to the repos you want watched, **read-only**:

- Actions (workflow runs)
- Contents (commits, git tags, and files that an [image pattern](flux.md#one-file-for-several-environments) has a path for)
- Pull requests
- Deployments, only for [deploys by GitHub Actions](github-deployments.md)
- Metadata (implicit)

Classic PAT alternative: `repo` scope.

### How many repos one token can take

GitHub allows 5,000 requests an hour, but doesn't count those that find nothing new. A
repo that nothing happens in costs nothing, so hundreds of them work with one token. What
counts:

- one or two requests for each listing that changed (runs, pull requests, commits, git
  tags), and one for every 100 git tags of a repo the first time
- one for every merged pull request and for every commit that was pushed without one, and one
  for every file that an image pattern with a `path` needs from them
- three or four for every [deployment](github-deployments.md) that a rule names, each time
  that it begins or ends
- one per 100 repos and poll to find them, if `repos` is empty or has globs

A new installation reads the last 24 hours first and costs the most then. All tokens of one
user share the limit.

At the limit, wtc waits for as long as GitHub says and then goes on where it stopped.
Nothing is lost, it only arrives later. `wtc doctor` says so, and the metric
[`wtc_poll_requests_remaining`](metrics.md) shows it coming. A longer `poll_interval`
helps, or [webhooks](github-webhook.md) with a poller that only fills the gaps.

## 2. Config

```yaml
sources:
  github:
    api_token: ${WTC_GH_API_TOKEN}
    poll_interval: 60s        # 0 disables the poller
    repos:
      - your-org/app-api      # exact
      - your-org/svc-*        # glob: every repo matching the prefix
      - "*/deploy-*"          # glob: any org the token can see
```

`repos` entries may be **globs** (`*` = one path segment, `**` = any depth —
the same dialect as `rules:` matches). Globs are resolved against the repos
the token can access, **re-discovered every sweep**, so a new repo matching a
pattern is picked up without a restart. An empty `repos` list still means
"everything the token can see"; exact entries are polled as-is. A pattern
that doesn't compile fails startup.

Export `WTC_GH_API_TOKEN` in the serve environment (Kubernetes: a Secret →
env var). Never write the token into the file.

### GitHub Enterprise

Set the address where you open GitHub, here or as `WTC_GH_BASE_URL`:

```yaml
sources:
  github:
    base_url: https://github.example.com   # or https://your-name.ghe.com
```

wtc finds the API from it: `/api/v3` on your own server, `api.your-name.ghe.com` with data
residency. [Webhooks](github-webhook.md) need no address.

## 3. Verify

```bash
wtc serve --config wtc.yaml &
sleep 90                       # one poll interval + margin
wtc log --since 24h            # builds/merges/pushes appear
wtc doctor                     # per-source health, and how many repos are polled
```

First run backfills **24h by default** — override with `backfill` to seed a
fresh install with more history:

```yaml
sources:
  github:
    backfill: 7d          # first-poll window; default 24h
```

GitHub retains workflow runs ~90 days, so up to `90d` is meaningful. A deep
window only affects the **first** sweep of each repo (the watermark takes over
after that), but it costs proportional pagination and one request per merge or
push up front — on a large org start modest and widen if needed. Each poll then
re-reads a 1h overlap window so runs that were in progress get their terminal
status — duplicates are impossible by design (`dedup_key` upsert). Runs that
take longer, or wait for an approval, are looked up one by one until they end.

## Notes

- A repo that doesn't exist, or that the token may not read, is asked about again after
  10 minutes. A restart does it at once.

- Builds land with `env=""`, and so do the commits of a pull request: its merge has the
  files of all of them. That is normal, so `wtc doctor` doesn't count them. The env comes
  from the changed files of a merge or of a commit that was pushed without one, and from
  Flux events (cluster→env).
- A repo with zero recent activity stores nothing. `wtc doctor --json` says under `poll` how far
  each was read, which only advances when events are stored.
