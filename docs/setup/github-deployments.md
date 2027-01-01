# Deploys by GitHub Actions

If a workflow deploys by itself, for example to Cloudflare, Vercel, Lambda or a server, no
GitOps tool tells wtc about it. GitHub knows, though, if the job has an
[environment](https://docs.github.com/actions/deployment/targeting-different-environments/using-environments-for-deployment):

```yaml
jobs:
  deploy:
    environment: production
```

GitHub then keeps a deployment with the commit, the person, the outcome and how long it
took. wtc reads those as deploys, so this needs no change to the workflow and no
connection from the runner to wtc.

It doesn't tell which image was deployed. [`wtc wrap`](wrap.md) does, and it counts the
changes of Terraform, so use that if the runner can reach wtc. Don't use both for the same
job, or each deploy is there twice. The same goes for a job that only waits for what Flux or
Argo CD deploys.

## 1. Say which environments count

Jobs also use environments for other things, such as the token to publish a package. So
wtc leaves out all deployments but those that a rule names with `environment`:

```yaml
rules:
  - match: { environment: production }
    set: { env: prod, service: '{{ trimPrefix .Repo "your-org/" }}' }
  - match: { environment: "staging-*" }
    set: { env: staging, service: '{{ trimPrefix .Repo "your-org/" }}' }
```

The name is the one in the repo's Settings → Environments, in any case. The other conditions
work, too:

| | |
|---|---|
| `repo` | if `production` is something else in another repo |
| `branch: main` | leaves out what a pull request does to this environment, such as a plan |
| `workflow: "Deploy admin"` | tells the services of a repo apart |

`set: { env: "{{ .Environment }}" }` takes the name over as it is. With that, one rule for
`prod-*` does for `prod-eu` and `prod-us`.

A job that needs the secrets of an environment but deploys nothing, such as `terraform plan`,
shouldn't create a deployment. Then it isn't on GitHub's own page either:

```yaml
    environment:
      name: production
      deployment: false
```

## 2. Let wtc read them

- **[Poller](github-poller.md):** the token needs the permission **Deployments**, read-only.
  A classic token with `repo` has it. Without the permission, `wtc doctor` says so, and
  everything else still works.
- **[Webhook](github-webhook.md):** send the event **Deployment statuses**, too.

## 3. Verify

```bash
wtc log --kind deploy --since 24h
wtc explain <id>          # which rule named the environment
```

The poller first reads as far back as `backfill` says, 24 hours by default. It does so again
when you name other environments.

## What lands

| The deployment | The deploy |
|---|---|
| is waiting for an approval, or queued | none yet |
| is in progress | `started` |
| worked, also if another one has replaced it since | `succeeded` |
| failed, or was cancelled after it had begun | `failed` |
| was refused, or cancelled before it began | none |

The time and the duration are those of the job, without the wait for an approval. The dedup
key is `gh:deployment:<repo>:<id>`.

With the poller, each of these deployments costs three or four requests when it begins and
when it ends. Repos without such a rule cost nothing.
