import { test } from "node:test";
import assert from "node:assert/strict";
import { DEFAULT_PREVIEWS, isPreview, lastingEnvs, orderEnvs, setEnvOrder, setPreviewEnvs, targetEnv } from "./envOrder.ts";

test("the target is prod wherever it sorts, else the last known stage", () => {
  assert.equal(targetEnv(["dev", "staging", "prod", "sandbox"]), "prod");
  assert.equal(targetEnv(["dev", "Production", "tools"]), "Production");
  assert.equal(targetEnv(["dev", "staging", "prod-eu", "tools"]), "prod-eu");
  assert.equal(targetEnv(["dev", "staging", "tools"]), "staging");
  assert.equal(targetEnv(["blue", "green"]), "green");
  assert.equal(targetEnv([]), undefined);
});

test("previews follow the server's pattern", () => {
  assert.deepEqual(["pr-7", "prod", "review/cart", "preview"].filter(isPreview), ["pr-7", "review/cart"]);
  setPreviewEnvs(["preview-*", "feat-*"]);
  assert.deepEqual(["pr-7", "prod", "preview-7", "feat-1-cart"].filter(isPreview), ["preview-7", "feat-1-cart"]);
  setPreviewEnvs(["?.tmp"]);
  assert.deepEqual(["a.tmp", "ab.tmp", "axtmp"].filter(isPreview), ["a.tmp"]);
  setPreviewEnvs(DEFAULT_PREVIEWS);
  assert.equal(isPreview("pr-7"), true);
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

test("environments that are gone are left out, but not of the time before", () => {
  const known = { envs: ["prod", "old", "pr-7", "dev"], gone: { old: "2026-07-20T10:00:00.000Z" } };
  assert.deepEqual(lastingEnvs(known), ["dev", "prod"]);
  assert.deepEqual(lastingEnvs(known, "2026-07-20T12:00:00+02:00"), ["dev", "prod"]);
  assert.deepEqual(lastingEnvs(known, "2026-07-20T11:59:00+02:00"), ["dev", "prod", "old"]);
  assert.deepEqual(lastingEnvs({ envs: ["prod", "dev"] }), ["dev", "prod"]);
  assert.deepEqual(lastingEnvs(undefined), []);
});
