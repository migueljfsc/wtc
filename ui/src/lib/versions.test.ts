import { test } from "node:test";
import assert from "node:assert/strict";
import { diffTitle, versionLabel, versionSegments } from "./versions.ts";

const c = (artifact: string, ts: string) => ({ artifact, ts });
const A = "ghcr.io/acme/api:sha-6dc6819";
const B = "ghcr.io/acme/api:sha-667ed69";
const envs = ["dev", "staging", "prod"];

test("labels show the short sha only when the tag has one", () => {
  assert.equal(versionLabel(c(A, "")), "6dc6819");
  assert.equal(versionLabel(c("ghcr.io/acme/api:1.4.0-6dc681905d6e", "")), "6dc6819");
  assert.equal(versionLabel(c("ghcr.io/acme/api:pr-501", "")), "pr-501");
  assert.equal(versionLabel(c("localhost:5000/api:v1.4.0", "")), "v1.4.0");
  assert.equal(versionLabel(c("podinfo@6.5.0", "")), "podinfo@6.5.0");
  assert.equal(versionLabel({ ref: "6dc681905d6e18ca", ts: "" }), "6dc6819");
});

test("joins neighbours on the same version and marks the older one behind", () => {
  const s = versionSegments(envs, {
    dev: c(A, "2026-12-23T19:18:00Z"),
    staging: c(A, "2026-12-23T23:10:00Z"),
    prod: c(B, "2026-12-23T15:10:00Z"),
  });
  assert.deepEqual(s.map((x) => [x.envs, x.behind]), [
    [["dev", "staging"], false],
    [["prod"], true],
  ]);
});

test("a missing env breaks the bar", () => {
  const s = versionSegments(envs, {
    dev: c(A, "2026-12-23T19:18:00Z"),
    prod: c(A, "2026-12-23T23:10:00Z"),
  });
  assert.deepEqual(s.map((x) => [x.envs, x.cells.length]), [
    [["dev"], 1],
    [["staging"], 0],
    [["prod"], 1],
  ]);
});

test("the title reports only what is behind in the last env", () => {
  const behind = {
    cells: { dev: c(A, "2026-12-23T19:18:00Z"), prod: c(B, "2026-12-23T15:10:00Z") },
  };
  const same = {
    cells: { dev: c(A, "2026-12-23T19:18:00Z"), prod: c(A, "2026-12-23T23:10:00Z") },
  };
  const two = ["dev", "prod"];
  assert.equal(diffTitle(two, [behind, same]), "1 service is behind in prod");
  assert.equal(diffTitle(two, [behind, behind]), "2 services are behind in prod");
  assert.equal(diffTitle(two, [same]), "Every service matches");
  assert.equal(diffTitle(["prod"], [same]), "Diff");
  assert.equal(diffTitle([], []), "Diff");
});
