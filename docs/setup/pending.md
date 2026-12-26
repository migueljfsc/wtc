# Before you promote

`wtc pending staging prod` lists what would go out if you promoted everything
running in staging: the merged pull requests per service, who made them, and how
the new version has done so far. It only looks and never promotes anything.

```console
$ wtc pending staging prod
staging to prod: 3 changes in 2 services

api  sha-bbe143e → sha-b13318e · in staging for 3 h
  #219  fix: round tax per line item  alice
  Alert in staging since: HighErrorRate resolved on api, lasted 12 min
  https://github.com/acme/api/compare/bbe143e...b13318e

web  sha-7c11544 → sha-8aa12a4 · in staging for 3 h
  #220  perf: load product images lazily  carol
  #217  feat: dark theme                  bob
  https://github.com/acme/web/compare/7c11544...8aa12a4

The same in both: catalog, checkout
```

- **For the promotion PR:** `wtc pending staging prod --service api --markdown | pbcopy`,
  or **Copy as Markdown** on the portal's Diff page. Names can't notify anyone when
  pasted.
- **In the past:** `--at 3d`, or an RFC3339 time.
- **Other flags:** `--service`, `--owner`, `--json`.
- **Portal:** the **Diff** page lists the changes between the last two environments
  you compare.
- **API:** `GET /api/v1/pending?from=staging&to=prod`.
- **AI assistants:** the `about_to_ship` tool ([mcp.md](mcp.md)).

## How it finds the changes

1. It takes the version running in each environment and finds the commit it was
   built from, the way `wtc where` does.
2. It lists what was merged to that repo after the older commit, up to and
   including the newer one. Pull requests that only bump an image tag are left out.
3. A repo with no recorded pull requests shows its pushed commits instead, and one
   with neither shows its successful builds.

Everything comes from what wtc has recorded. It doesn't call GitHub or GitLab.

## When to doubt it

wtc orders changes by when they were merged and doesn't read the git history, so a
version built from another branch can mislead the list. The compare link shows
exactly what the code host knows. The output says so when:

| It says | Because |
|---|---|
| "at least 4 changes" | the changes of at least one service are partly or fully unknown; a line under it says why |
| "goes back" | staging runs an older version than prod, so promoting would undo the changes listed |
| "may not affect api" | the repo holds several services and the change names none ([rules](onboarding.md) can set one) |
| "other commits in between" | commits were pushed that wtc can't tie to a pull request |
| "the versions don't lead to commits" | the image tag holds no commit, or in a way that needs a [`tag_patterns`](../SPEC.md) entry |

Services that run from the same manifests commit in both, without wtc knowing their
images, are listed on their own ([why](flux.md#which-image-an-environment-runs)).

No alert in the list means that wtc recorded none, not that the version is safe.
