import { test } from "node:test";
import assert from "node:assert/strict";
import { deliveries, median, topPeople } from "./serviceStats.ts";
import type { Change } from "./board.ts";

const HOUR = 3_600_000;
const at = (h: number) => new Date(Date.UTC(2026, 11, 20) + h * HOUR).toISOString();
const change = (sha: string, built: number | null, prod: number | null, over: Partial<Change> = {}): Change => ({
  sha, title: sha, services: ["api"], owners: [], repos: [], author: "alice", actors: ["alice"], clusters: [],
  envs: prod == null ? [] : ["prod"], first_ts: at(built ?? 0), last_ts: at(prod ?? built ?? 0),
  build: built == null ? undefined : { status: "succeeded", ts: at(built) },
  stages: prod == null ? [] : [{ env: "prod", status: "succeeded", ts: at(prod), arrived: at(prod) }], ...over,
});

test("a delivery is the time from build to the target env, oldest first", () => {
  const list = deliveries([change("b", 20, 50), change("a", 0, 5)], "prod");
  assert.deepEqual(list.map((d) => [d.change.sha, d.ms / HOUR]), [["a", 5], ["b", 30]]);
});

test("changes with no build, no target deploy or a failed one don't count", () => {
  const failed = change("f", 1, 2, { stages: [{ env: "prod", status: "failed", ts: at(2) }] });
  // Rebuilt after it was deployed, so the time between says nothing.
  const rebuilt = change("r", 9, 2);
  assert.deepEqual(deliveries([change("x", null, 5), change("y", 1, null), failed, rebuilt], "prod"), []);
  assert.deepEqual(deliveries([change("a", 0, 5)], undefined), []);
});

test("going back to a change doesn't deliver it again", () => {
  const stage = { env: "prod", status: "succeeded", ts: at(99) };
  const again = change("a", 0, 99, { stages: [{ ...stage, arrived: at(5) }] });
  const only = change("b", 0, 99, { stages: [stage] });
  assert.deepEqual(deliveries([again, only], "prod").map((d) => [d.change.sha, d.ms / HOUR]), [["a", 5]]);
});

test("median", () => {
  assert.equal(median([]), undefined);
  assert.equal(median([3, 1, 2]), 2);
  assert.equal(median([4, 1, 2, 3]), 2.5);
});

test("people are ranked by changes, without bots", () => {
  const list = [
    change("a", 1, 2, { actors: ["alice", "ci-bot"] }), change("b", 1, 2, { actors: ["bob", "alice"] }),
    change("c", 1, 2, { actors: ["renovate[bot]"] }),
  ];
  assert.deepEqual(topPeople(list, 5), [{ name: "alice", changes: 2 }, { name: "bob", changes: 1 }]);
  assert.deepEqual(topPeople(list, 1).length, 1);
});
