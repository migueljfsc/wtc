# wtc portal (`ui/`)

The web interface of wtc, a client of `/api/v1/*`. `npm run build` puts it into
`web/static/portal`, from where `go build` takes it into the binary. Without that, Go builds
a wtc that works but has no portal, so nobody needs Node to work on the server.

## Stack

React 19 · TypeScript · Vite · Tailwind + shadcn-style components · TanStack
Query · React Router · a typed client generated from the server's OpenAPI spec.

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
- **Settings**: version, theme and saved data in this browser.

⌘K (Ctrl+K) finds services, changes and pages, and traces any commit or image
tag.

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

Each page is a chunk of its own, so the first load only brings the one that opens.

## Develop

```sh
npm install
npm run gen:api        # regenerate src/api/schema.ts from ../internal/server/openapi.json
npm run dev            # http://localhost:5173
```

It passes `/api` on to a wtc server at `http://localhost:8484` (`make run`), or at
`WTC_SERVER`.

Sign in with any value from the server's `auth.api_tokens` or `auth.read_tokens`;
with a read-only one the Edit buttons are left out.

## Scripts

| Script | Does |
|---|---|
| `npm run dev` | Vite dev server |
| `npm run build` | typecheck (`tsc -b`) + production build to `web/static/portal/` |
| `npm run typecheck` | types only, no emit |
| `npm run lint` | ESLint |
| `npm test` | unit tests with Node's built-in runner (Node 22.18 or newer) |
| `npm run gen:api` | regenerate the typed client from the OpenAPI spec |

`src/api/schema.ts` is generated and committed so `build` is hermetic (no
running server needed). Rerun `gen:api` whenever the API contract changes.
