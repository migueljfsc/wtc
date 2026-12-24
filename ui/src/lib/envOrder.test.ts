import { test } from "node:test";
import assert from "node:assert/strict";
import { DEFAULT_EPHEMERAL, isEphemeral, setEphemeralPattern, targetEnv } from "./envOrder.ts";

test("the target is prod wherever it sorts, else the last known stage", () => {
  assert.equal(targetEnv(["dev", "staging", "prod", "sandbox"]), "prod");
  assert.equal(targetEnv(["dev", "Production", "tools"]), "Production");
  assert.equal(targetEnv(["dev", "staging", "prod-eu", "tools"]), "prod-eu");
  assert.equal(targetEnv(["dev", "staging", "tools"]), "staging");
  assert.equal(targetEnv(["blue", "green"]), "green");
  assert.equal(targetEnv([]), undefined);
});

test("short-lived envs follow the server's pattern", () => {
  assert.deepEqual(["pr-7", "prod", "preview-7"].filter(isEphemeral), ["pr-7"]);
  setEphemeralPattern("preview-*");
  assert.deepEqual(["pr-7", "prod", "preview-7"].filter(isEphemeral), ["preview-7"]);
  setEphemeralPattern("?.tmp");
  assert.deepEqual(["a.tmp", "ab.tmp", "axtmp"].filter(isEphemeral), ["a.tmp"]);
  setEphemeralPattern(DEFAULT_EPHEMERAL);
  assert.equal(isEphemeral("pr-7"), true);
});
