import { test } from "node:test";
import assert from "node:assert/strict";
import { targetEnv } from "./envOrder.ts";

test("the target is prod wherever it sorts, else the last known stage", () => {
  assert.equal(targetEnv(["dev", "staging", "prod", "sandbox"]), "prod");
  assert.equal(targetEnv(["dev", "Production", "tools"]), "Production");
  assert.equal(targetEnv(["dev", "staging", "prod-eu", "tools"]), "prod-eu");
  assert.equal(targetEnv(["dev", "staging", "tools"]), "staging");
  assert.equal(targetEnv(["blue", "green"]), "green");
  assert.equal(targetEnv([]), undefined);
});
