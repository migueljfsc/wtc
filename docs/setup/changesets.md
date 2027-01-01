# Changesets — one commit, one change

A single code change fans out into many ledger rows: a build, a merge, and a
deploy per environment — and each env's deploy carries a *different* manifests
revision. `wtc changes` collapses all of them back into one **changeset**,
keyed by the app commit sha, so you see the change once with every env it
reached.

```bash
wtc changes --since 7d
wtc changes --since 24h --json
```

```
CHANGE   SERVICES  ENVS              STATUS    LATEST            TITLE                             AUTHOR
8f82946  api       dev,staging,prod  deployed  2026-07-21 11:51  feat(api): faster catalog lookup  alice
5ab1276  web       dev,staging       deployed  2026-07-21 10:14  fix(web): retry flaky upload      bob
```

## How grouping works

wtc resolves each event's app commit sha the same way [`wtc where`](../SPEC.md)
does — a build's git ref, a merge's image-bump tag, or a deploy's artifact tag — and folds
events sharing that sha into one changeset. A
deploy also joins by matching an intent's manifests revision, so per-env
overlay bumps still land on the right change. Events with no resolvable app sha
(flux reconciles with no image artifact, alerts) aren't part of a changeset.

A deploy brings everything that was merged since the version before it, and not only the
commit that its image was built from. If staging goes from 0.5.0 to 0.6.0 and twelve pull
requests lie between them, all twelve are in staging from then on. Three things tell wtc
what a version holds:

- **The commit of the version.** Either the image tag has it, as in `sha-abc1234` or
  `main-abc1234-1700000000`, or a git tag does: `v0.6.0` in the repo gives a commit to the
  image `api:0.6.0`. The [GitHub](github-poller.md) and [GitLab](gitlab.md) pollers read the
  git tags, and webhooks bring new ones. The image or the service has to have the name of
  the repo, or [a rule](onboarding.md) files the repo under the service. In a repo with
  several services, the git tag names the one it is for (`auth-v1.4.2`, `@acme/cron@1.4.2`).
- **The commits before that one**, by the parents that the code host names. What was merged
  to another branch isn't in it. Where nobody knows the parents, the time of the merge
  decides.
- **The changed files.** Manifests that are in the repo of the service reach an
  environment when Flux or Argo CD applies them, and not with an image.

Commits that aren't changes have no row: those that only set an image tag, those that a git
tag names and that only raise the version, those with `[skip ci]`, and the single commits
of a merged pull request.

The `author` opened the change's pull request, or else pushed the commit or started its
build. If only its deploys are known, there is none: whoever promoted it didn't write it.
The panel of a change names who deployed it to each environment or asked for that in a pull
request, and `actors` has everybody.

Each changeset reports the services touched, the envs a succeeded deploy
reached, the owning team(s), whether anything failed, and the event count. `unchanged`
lists the other envs where Flux applied the commit and nothing changed. The board shows
"No change" there and doesn't count the change as waiting for them. `only_for` lists the envs
that all of its files belong to, by your [rules for paths](onboarding.md): a change to
`clusters/staging/` waits for no other env, and once it is deployed, the board has it under
"Only in other environments". So are changes that only an env beside the promotion order got.
A stage with `rolled_back` is one where an earlier version took its place, and `envs` leaves
that one out. `replaced` lists the envs that run something newer when nobody can tell whether that
has the change, for example because wtc only knows the builds of the repo.
Expand the full journey for one change with `wtc where <sha>`.

## Surfaces

- **CLI:** `wtc changes [--since 7d] [--until …] [--env …] [--cluster …]
  [--service …] [--owner …] [--json]`.
- **API:** `GET /api/v1/changesets?since=…&until=…`. With `waiting=true`, it adds what
  hasn't got to the last environment yet, however long before `since` it was merged, and
  `absent` lists the services that don't run there.
- **Portal:** the **Board** (home), one row per change against every
  environment. What waits for the last environment is there in every time range, and it is
  the same that `wtc pending` lists: one row for each service with its newest change, and the
  others on demand. Changes to services that don't run there have a group
  of their own; selecting a row opens its full journey.
