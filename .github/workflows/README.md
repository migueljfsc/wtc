# Workflows

| File | What it does |
|---|---|
| `ci.yml` | Checks only, on every push/PR: `test` (go build + vet + test), `lint` (golangci-lint), `ui` (npm ci + client-drift check + lint + typecheck + build), `live-demo` (the server built for browsers, tested under Node), `commits` (commitizen conventional-commit check over the PR range, PR-only). No image builds or version bumps here. |
| `build-publish.yml` | The image, with the portal in it, and the Helm chart. On main push (independent of `ci`) + `workflow_dispatch`: commitizen-bumps the version when wtc's own code changed, the portal's included (tag `vX.Y.Z`, updates root `.cz.yaml` + the chart's `version` and `appVersion`), then pushes `ghcr.io/migueljfsc/wtc:{sha-<sha7>,X.Y.Z,vX.Y.Z,latest}` (semver tags only when the commit is a version), and for a version the chart `oci://ghcr.io/migueljfsc/charts/wtc`. |
| `live-demo.yml` | The browser-only demo at <https://wtc.migueljfsc.dev>. Push touching the server, `ui/**` or `deploy/demo/**`: builds it and deploys the files to Cloudflare. Needs `CLOUDFLARE_ACCOUNT_ID` and `CLOUDFLARE_API_TOKEN` ([deploy/demo](../../deploy/demo/README.md)). |

## What a version bump needs

- **Repo secret `CZ_TOKEN`** — a fine-grained PAT (this repo only,
  Contents: read/write). The bump commit must push to `main`, which the
  ruleset restricts to PRs; `github-actions[bot]` can't bypass it and the
  Actions app can't be added to the bypass list on user-owned repos, so the
  push must authenticate as the repo owner.
- **The PAT must be the `checkout` token**, not just commitizen's
  `github_token`: actions/checkout persists its credential as an
  `http.extraheader` in `.git/config`, which silently overrides any token in
  a push URL. Three GH013 rejections were diagnosed before this stuck.

## When the image or chart of a version is missing

The version goes out before they do. If the push of one fails, run the job again.
If `main` has moved on since, name the version: `gh workflow run build-publish.yml -f ref=vX.Y.Z`.

## When the version goes up

Commitizen can't scope commits by path, so `build-publish.yml` looks at the changed files
first and skips docs- and live-demo-only pushes. The increment is computed from all commits
since the last tag. The tags `wtc-ui-v*` and `demo-*-v*` are from when the portal and some
demo services had versions of their own.
