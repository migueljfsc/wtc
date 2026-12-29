import { test } from "node:test";
import assert from "node:assert/strict";
import { momentRange, pageFilters } from "./pageFilters.ts";

test("a page offers only the filters it uses", () => {
  assert.deepEqual(pageFilters("/")?.filters, ["q", "env", "cluster", "owner", "repo", "service"]);
  assert.deepEqual(pageFilters("/timeline"), pageFilters("/"));
  assert.deepEqual(pageFilters("/diff"), { filters: ["owner", "repo", "service"], time: "moment" });
  assert.deepEqual(pageFilters("/handoff"), { filters: ["env", "cluster", "owner", "repo", "service"], time: "since" });
  assert.deepEqual(pageFilters("/services/")?.filters, ["env", "owner", "repo", "service"]);
  assert.deepEqual(pageFilters("/insights")?.filters, ["env", "cluster", "owner", "repo", "service"]);
  assert.equal(pageFilters("/configuration"), undefined);
  assert.equal(pageFilters("/settings"), undefined);
});

test("a past moment ends the period and keeps its start when that is earlier", () => {
  const at = "2026-07-14T12:00:00.000Z";
  assert.deepEqual(momentRange(at, "2026-07-01T00:00:00.000Z"), { range: "custom", since: "2026-07-01T00:00:00.000Z", until: at });
  assert.deepEqual(momentRange(at, "2026-07-14T12:00:00.000Z"), { range: "custom", since: "2026-07-07T12:00:00.000Z", until: at });
});
