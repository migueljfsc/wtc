import { test } from "node:test";
import assert from "node:assert/strict";
import { mayComeFrom } from "./alerts.ts";

test("an alert that names another service isn't blamed on a deploy", () => {
  const deploy = { service: "worker", env: "prod" };
  assert.equal(mayComeFrom({ service: "worker", env: "staging" }, deploy), true);
  assert.equal(mayComeFrom({ service: "api", env: "prod" }, deploy), false);
  assert.equal(mayComeFrom({ service: "", env: "prod" }, deploy), true);
  assert.equal(mayComeFrom({ service: "", env: "staging" }, deploy), false);
  assert.equal(mayComeFrom({ service: "", env: "" }, { service: "worker", env: "" }), false);
  assert.equal(mayComeFrom({ service: "api", env: "prod" }, { service: "", env: "prod" }), true);
});
