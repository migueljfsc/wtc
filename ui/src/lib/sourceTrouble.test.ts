import { test } from "node:test";
import assert from "node:assert/strict";
import { sourceTrouble } from "./sourceTrouble.ts";

const now = Date.parse("2026-07-20T12:00:00Z");

test("says which sources don't get through, and why", () => {
  assert.deepEqual(sourceTrouble(undefined, now), []);
  assert.deepEqual(sourceTrouble({}, now), []);
  assert.deepEqual(
    sourceTrouble(
      {
        poll_failures: [
          { source: "github", since: "2026-07-20T11:57:00Z", repos: ["acme/api", "acme/web", "acme/x"], last_error: "HTTP 401: Bad credentials" },
          { source: "gitlab", since: "2026-07-20T09:00:00Z", repos: ["acme/y"], last_error: "timeout" },
        ],
        refused: [{ source: "flux", count: 4, last_error: "invalid flux signature", last_at: "2026-07-20T11:58:00Z" }],
        incomplete: [{ source: "argocd", count: 2, last_error: "old template", last_at: "2026-07-20T11:00:00Z" }],
        webhook_mapping_errors: [{ source: "spinnaker", count: 1, last_error: "title is empty", last_at: "2026-07-20T11:59:50Z" }],
      },
      now,
    ),
    [
      { source: "github", what: "can’t read acme/api and 2 more. The first failure was 3m ago.", why: "HTTP 401: Bad credentials" },
      { source: "gitlab", what: "can’t read acme/y. The first failure was 3h ago.", why: "timeout" },
      { source: "flux", what: "sent 4 deliveries that were refused, the latest 2m ago.", why: "invalid flux signature" },
      { source: "argocd", what: "sent 2 deliveries that miss something, the latest 1h ago.", why: "old template" },
      { source: "spinnaker", what: "sent 1 delivery that doesn’t fit its mapping, the latest just now.", why: "title is empty" },
    ],
  );
});
