# Before you promote

`wtc pending` lists what would go out to prod if you promoted everything running in
staging: the merged pull requests per service, who made them, which of them
bring a database migration, and how the new version has done so far. It only looks and
never promotes anything.

```console
$ wtc pending
staging to prod: 3 changes in 2 services, 1 with a migration

api  sha-bbe143e → sha-b13318e · in staging for 3 h
  #219  fix: round tax per line item (migration 00043_add_line_item_tax)  alice
  Alert in staging since: HighErrorRate resolved on api, lasted 12 min
  https://github.com/acme/api/compare/bbe143e...b13318e

web  sha-7c11544 → sha-8aa12a4 · in staging for 3 h
  #220  perf: load product images lazily  carol
  #217  feat: dark theme                  bob
  https://github.com/acme/web/compare/7c11544...8aa12a4

The same in both: catalog, checkout
```

- **Other environments:** `wtc pending dev staging`. Without any, it is the last step of
  `env_order` or, without that setting, of the usual names, such as staging to prod.
- **For the promotion PR:** `wtc pending --service api --markdown | pbcopy`,
  or **Copy as Markdown** on the portal's Diff page. Names can't notify anyone when
  pasted.
- **In the past:** `--at 3d`, or an RFC3339 time.
- **Other flags:** `--service`, `--owner`, `--json`.
- **Portal:** the **Diff** page lists the changes between the last two environments
  you compare.
- **API:** `GET /api/v1/pending`, with `?from=staging&to=prod` for others.
- **AI assistants:** the `about_to_ship` tool ([mcp.md](mcp.md)).

## How it finds the changes

1. It takes the version running in each environment and finds the commit it was
   built from, the way `wtc where` does.
2. It lists what was merged to that repo after the older commit, up to and
   including the newer one, by [the parents of the commits](changesets.md#how-grouping-works).
   What only bumps an image tag or the version is left out, and so are manifests that are
   in the repo of the service: Flux or Argo CD applies those by themselves.
3. A repo with no recorded pull requests shows its pushed commits instead, and one
   with neither shows its successful builds.

A version such as `0.6.0` holds no commit, but a git tag of the same name does. The pollers
and webhooks for GitHub and GitLab bring those.

Everything comes from what wtc has recorded. It doesn't call GitHub or GitLab.

## Database migrations

A change that brings a migration is marked with its name, because it can lock a table, and
because going back to the old version doesn't undo it. `wtc show` and the portal mark them
in what a deploy brought, too. A migration that somebody pushed without a pull request is
listed as a change of its own.

wtc goes by the names of the changed files, which it records with every pull request, so
this works for older ones as well. It knows where these tools keep migrations: Flyway,
Liquibase, golang-migrate, goose, dbmate, Atlas, Alembic, Django, Rails, Prisma, Drizzle,
Knex, Sequelize, TypeORM, MikroORM, Laravel, Doctrine, Entity Framework, Ecto, Diesel, sqlx
and SeaORM. In general, that is a file or folder that begins with a number, somewhere below
`migrations/`, `migration/` or `migrate/`. Those of tests don't count.

Other places go into `migration_files`, as globs. One with a `!` in front takes files out:

```yaml
migration_files:
  - "schema/**/*.sql"
  - "!legacy/**"        # the quotes are needed
```

Marked means that the change contains a migration, not that it hasn't run yet. What has run
is in the log if you [wrap the command](schema-changes.md).

A merge from another code host, sent to `/ingest/generic`, can say in `files` which ones it
changed: `"files": ["migrations/0042_orders.sql"]`.

## When to doubt it

wtc goes by the parents of the commits that it has recorded. Where it knows none, because
the events come from another source than GitHub or GitLab, it goes by when they were merged,
and a version built from another branch can mislead the list. The compare link shows
exactly what the code host knows. The output says so when:

| It says | Because |
|---|---|
| "at least 4 changes" | the changes of at least one service are partly or fully unknown; a line under it says why |
| "goes back" | staging runs an older version than prod, so promoting would undo the changes listed |
| "may not affect api" | the repo holds several services and the change names none ([rules](onboarding.md) can set one) |
| "other commits in between" | commits were pushed that wtc can't tie to a pull request |
| "the files of 2 changes aren't known" | the source named none or not all of them, as with commits pushed without a pull request that the poller reads, or with very large pull requests |
| "the versions don't lead to commits" | the image tag holds no commit and there is no git tag for it, or it holds one in a way that needs a [`tag_patterns`](../SPEC.md) entry |
| "the commit running in prod isn't in the ledger" | that version was built before wtc was connected, so the list can have changes that are in prod already |

Services whose images wtc doesn't know are listed on their own if nothing waits in their
manifests ([why](flux.md#which-image-an-environment-runs)).

## Infrastructure and other manifests

A Kustomization without an image of your own, such as one for cert-manager, runs the commit
that Flux or Argo CD last applied there. Most commits in between are about something else, so
wtc leaves out:

- those whose files all belong to other environments, by your
  [rules for paths](onboarding.md). A commit that also touches a file that no rule gives to
  an environment, such as one in `base/`, stays. Markdown files don't count
- those that the Kustomization applied without changing anything, in either environment. If
  Flux gets the manifests as an [OCI artifact](flux.md), a Kustomization says nothing as long
  as its own files stay the same. Then it is enough that another one in the cluster applied
  the commit 10 minutes ago, unless the first one is failing

The same goes for `wtc diff`, which says `same manifests` if nothing is left, for what
`wtc show` lists as new in a deploy, and for the handoff.

No alert in the list means that wtc recorded none, not that the version is safe.
