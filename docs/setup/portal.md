# The portal

The portal is the web interface of wtc: the board, the timeline, the handoff, delivery
metrics and the configuration. It is part of the wtc binary and the container image, on the
same port as the API, so there is nothing else to deploy or configure.

- **Kubernetes:** turn on the chart's ingress ([deploy.md](deploy.md)), or run
  `kubectl -n wtc port-forward svc/wtc 8484` and open <http://localhost:8484>.
- **Docker Compose or a VM:** open port 8484 of the machine.

Set `server.portal_url` (or `WTC_PORTAL_URL`) to the address that people use. Notifications
about alerts link to it.

## Sign in

wtc has no user accounts: the API token *is* the credential. The browser keeps it
(`localStorage`) and sends it with every call; logging out deletes it. Use a value from
`auth.api_tokens`, or from `auth.read_tokens` for people who should look but not change
anything:

```yaml
auth:
  api_tokens:  ["${WTC_API_TOKEN}"]    # everything
  read_tokens: ["${WTC_READ_TOKEN}"]   # every page, query, feed and export
```

A read-only token can't change rules or tag patterns, post events or download a
backup; the server answers 403. Setting only the `WTC_READ_TOKEN` environment
variable works too.

Use TLS as soon as the portal is more than a port-forward away, since the token crosses the
connection.

## Promotion order

The portal sorts environments from first to last and treats the last one as where
changes are heading. It recognises names like `dev`, `test`, `stg`, `staging`, `prd` and `prod`. If yours
are called something else, set the order in `wtc.yaml`:

```yaml
env_order: [lab, preview, live]
```

Case doesn't matter. Environments that aren't listed follow in alphabetical order.

## Work on the portal

```sh
make run                       # wtc with dev/wtc.yaml, on port 8484
cd ui && npm run dev           # the portal from source, http://localhost:5173
```

The dev server passes `/api` on to `http://localhost:8484`, or to `WTC_SERVER`. Sign in with
`dev-token`. See [ui/README.md](../../ui/README.md).

## Troubleshooting

- **"wtc is running, but without its portal":** the binary was built with Go alone, for
  example with `go install`. Use a release or the image, or run `make build`.
- **"The server didn't accept this token":** it is in neither `auth.api_tokens` nor
  `auth.read_tokens`.
- **Blank page after an upgrade:** wtc serves the page as `no-store`, so look for a cache or
  CDN in front of it that keeps it anyway.
