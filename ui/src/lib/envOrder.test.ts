import { test } from "node:test";
import assert from "node:assert/strict";
import { DEFAULT_EPHEMERAL, isEphemeral, orderEnvs, setEnvOrder, setEphemeralPattern, targetEnv } from "./envOrder.ts";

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

test("without a configured order, well-known names come first", () => {
  assert.deepEqual(orderEnvs(["tools", "prod", "Dev", "staging", "apps"]), ["Dev", "staging", "prod", "apps", "tools"]);
});

test("short names are known, too", () => {
  assert.deepEqual(orderEnvs(["dev", "prd", "stg", "tst"]), ["dev", "tst", "stg", "prd"]);
  assert.equal(targetEnv(["dev", "stg", "prd", "sandbox"]), "prd");
  assert.equal(targetEnv(["dev", "stg", "live", "tools"]), "live");
});

test("a configured order replaces the well-known names", (t) => {
  t.after(() => setEnvOrder([]));
  setEnvOrder(["lab", "Preview", "live"]);
  assert.deepEqual(orderEnvs(["prod", "live", "preview", "apps", "Lab"]), ["Lab", "preview", "live", "apps", "prod"]);
});

test("changes head for the last configured env that exists", (t) => {
  t.after(() => setEnvOrder([]));
  setEnvOrder(["lab", "live", "archive"]);
  assert.equal(targetEnv(orderEnvs(["prod", "live", "lab"])), "live");
  assert.equal(targetEnv(orderEnvs(["dev", "prod"])), "prod");
  setEnvOrder([]);
  assert.equal(targetEnv(orderEnvs(["prod", "live", "lab"])), "prod");
});
