# Live demo

<https://wtc.migueljfsc.dev> is the portal and a wtc server that both run in the
visitor's browser. Cloudflare only hosts the files, so there is no server to run,
pay for or protect, and every visitor has a ledger of their own. It isn't a
supported way to run wtc.

```
portal ── fetch("/api/…") ──▶ web worker: wtc server ──▶ SQLite, in memory
```

| Part | Where |
|---|---|
| The server, compiled to WebAssembly | `cmd/wtc-demo` |
| The made-up history, shared with `wtc demo` | `internal/demo` |
| The database driver, over SQLite's own browser build | `internal/store/driver_js.go` |
| Loading screen, demo bar, worker | `ui/demo` |
| Hosting | `wrangler.jsonc`, `_headers` |

Two things can't work in a browser: downloading a backup, and collecting events
from outside.

## Build and try it

```sh
(cd ui && npm ci)
make live-demo                                               # into ui/dist-demo
(cd ui && npx vite preview -c vite.demo.config.ts)           # serve it
```

Test the server the way a browser runs it, under Node:

```sh
GOOS=js GOARCH=wasm go test -exec "$PWD/deploy/demo/go-js-exec.sh" ./cmd/wtc-demo ./internal/store
```

## Deploy

`.github/workflows/live-demo.yml` deploys every push to main that changes the
server, the portal or the demo. It needs two repo secrets:

- `CLOUDFLARE_ACCOUNT_ID`
- `CLOUDFLARE_API_TOKEN`, with Workers Scripts (edit) on the account, and Workers
  Routes (edit) and Zone (read) on the domain's zone.

To host your own copy, change `name` and `routes` in `wrangler.jsonc`.
