# wtc portal (`ui/`)

The rich SPA client of the wtc query API. Built and
deployed independently of the Go binary — its own toolchain, never touches
`go build`. The Go server stays the single backend; this is a client of
`/api/v1/*`.

## Stack

React 19 · TypeScript · Vite · Tailwind + shadcn-style components · TanStack
Query · React Router · Recharts (Insights charts) · a typed client generated
from the server's OpenAPI spec.

## Views

- **Board** (home): one row per commit against build and every environment, so
  you see what waits for prod, what is live and what failed. Open alerts sit on
  top. A change opens its full journey, which has its own URL.
- **Timeline**: a line per service with a dot per deploy, its commit title and the
  alerts that fired, for one environment at a time. Below it, every event, with
  filters, search and saved filters. An alert opens here, with its likely causes
  numbered; it has its own URL too.
- **Diff**: which environments run the same version, and which are behind.
- **Handoff**: what needs a look now, what is new in prod and what else happened, for
  whoever takes over.
- **Services**: one service's versions, deploys and alerts on a time axis, delivery
  time, what is waiting, and history.
- **Insights**: health per environment, activity and delivery metrics (DORA).
- **Configuration**: the server's setup and source health, plus editing for the
  inference rules and tag patterns (applied without a restart).
- **Settings**: theme, connection and saved data in this browser.

⌘K (Ctrl+K) finds services, changes and pages, and traces any commit or image
tag. Links to the former `/changes` and `/where` pages open the board, and old
links to an alert on the board open the timeline.

Pages update live over SSE (`/api/v1/stream`); the header shows whether the
connection is up.

## Design rules

- Color shows age, hot to cold: yellow is fresh, then orange, pink, violet, blue
  and grey at four days. The scale is fixed, so a color means the same thing on every page.
- Red means trouble: solid with a diamond for an open alert, tinted for a failure.
  Success has no color.
- Prefer thin lines, dots and space to filled boxes.
- Color never carries meaning alone; there is always a word or an age beside it.
- Tokens live in `src/index.css`, the age scale in `src/lib/heat.ts`.
- The typeface, Instrument Sans, is served from `public/fonts` (OFL license
  included), so the portal makes no outside requests.

Routes are code-split, so Recharts loads only with Insights.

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

Sign in with any value from the server's `auth.api_tokens` or `auth.read_tokens`;
with a read-only one the Edit buttons are left out.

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
