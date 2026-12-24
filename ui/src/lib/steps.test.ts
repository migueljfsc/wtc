import { test } from "node:test";
import assert from "node:assert/strict";
import { step } from "./steps.ts";

test("a step says when it failed, degraded or is still running", () => {
  assert.deepEqual(step("deploy", "succeeded"), { label: "Deployed", state: "done" });
  assert.deepEqual(step("deploy", "failed"), { label: "Deploy failed", state: "failed" });
  assert.deepEqual(step("deploy", "degraded"), { label: "Degraded", state: "failed" });
  assert.deepEqual(step("deploy", "started"), { label: "Deploying", state: "progress" });
  assert.deepEqual(step("build", "failed"), { label: "Build failed", state: "failed" });
  assert.deepEqual(step("merge", "succeeded"), { label: "Merged", state: "done" });
});
