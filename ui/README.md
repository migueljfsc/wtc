# wtc portal (`ui/`)

The rich SPA client of the wtc query API. Built and
deployed independently of the Go binary — its own toolchain, never touches
`go build`. The Go server stays the single backend; this is a client of
`/api/v1/*`.

## Stack

React 19 · TypeScript · Vite · Tailwind + shadcn-style components · TanStack
Query · React Router · Recharts (dashboard charts) · a typed client generated
from the server's OpenAPI spec.

## Views

- **Dashboard**: health per environment in promotion order, activity, delivery
  metrics (DORA) and the latest events.
- **Changes**: one row per commit, showing how far it has got.
- **Timeline**: every event, with filters, search and saved filters. Open alerts
  and failures stand out; opening an alert ranks its likely causes.
- **Where**: trace a commit from build to merge to deploy in each environment.
- **Diff**: which environments run the same version, and which are behind.
- **Services**: current versions, deploy metrics and history per service.
- **Configuration**: the server's setup and source health, plus editing for the
  inference rules and tag patterns (applied without a restart).
- **Settings**: theme, connection and saved data in this browser.

Pages update live over SSE (`/api/v1/stream`); the header shows whether the
connection is up.

## Design rules

- Color shows age: pink is fresh, then violet, then blue, then grey at four days.
  The scale is fixed, so a color means the same thing on every page.
- Yellow is only for open alerts and red only for failures. Success has no color.
- Color never carries meaning alone; there is always a word or an age beside it.
- Tokens live in `src/index.css`, the age scale in `src/lib/heat.ts`.
- The typeface, Instrument Sans, is served from `public/fonts` (OFL license
  included), so the portal makes no outside requests.

Routes are code-split, so Recharts loads only with the dashboard.

## Develop

```sh
npm install
npm run gen:api        # regenerate src/api/schema.ts from ../internal/server/openapi.json
npm run dev            # http://localhost:5173
```

The dev server reads its API base URL from `public/config.js`
(`window.__WTC_CONFIG__.apiBaseUrl`, default `http://localhost:8484`). Point a
local `wtc serve` at that address and add the dev origin to the server's CORS
allow-list:

```yaml
server:
  cors:
    allowed_origins:
      - "http://localhost:5173"
```

Sign in with any value from the server's `auth.api_tokens`.

## Scripts

| Script | Does |
|---|---|
| `npm run dev` | Vite dev server |
| `npm run build` | typecheck (`tsc -b`) + production build to `dist/` |
| `npm run typecheck` | types only, no emit |
| `npm run lint` | ESLint |
| `npm test` | unit tests with Node's built-in runner (Node 22.18 or newer) |
| `npm run gen:api` | regenerate the typed client from the OpenAPI spec |

`src/api/schema.ts` is generated and committed so `build` is hermetic (no
running server needed). Rerun `gen:api` whenever the API contract changes.

## Deploy

`ui/Dockerfile` builds static assets served by nginx. The API base URL is
injected at container start from `WTC_API_BASE_URL` (runtime, not build time —
one image works anywhere). See `docs/setup/portal.md`.
