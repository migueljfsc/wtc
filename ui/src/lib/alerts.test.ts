import { test } from "node:test";
import assert from "node:assert/strict";
import { endOf, mayComeFrom } from "./alerts.ts";
import { dateTime } from "./format.ts";

test("an alert that names another service isn't blamed on a deploy", () => {
  const deploy = { service: "worker", env: "prod" };
  assert.equal(mayComeFrom({ service: "worker", env: "staging" }, deploy), true);
  assert.equal(mayComeFrom({ service: "api", env: "prod" }, deploy), false);
  assert.equal(mayComeFrom({ service: "", env: "prod" }, deploy), true);
  assert.equal(mayComeFrom({ service: "", env: "staging" }, deploy), false);
  assert.equal(mayComeFrom({ service: "", env: "" }, { service: "worker", env: "" }), false);
  assert.equal(mayComeFrom({ service: "api", env: "prod" }, { service: "", env: "prod" }), true);
});

test("says when an alert ended, and who said so if its source didn't", () => {
  const ts = "2026-07-20T12:00:00Z";
  const over = { status: "succeeded", ts, duration_ms: 60_000 };
  assert.equal(endOf({ status: "started", ts }), undefined);
  assert.equal(endOf(over), dateTime(ts));
  assert.equal(endOf({ ...over, payload: `{"ended_by_hand":"ana"}` }), `${dateTime(ts)}. Marked as over by ana`);
  assert.equal(endOf({ ...over, duration_ms: null, payload: `{"ended_by_hand":""}` }), "Nobody knows when. Marked as over");
  assert.equal(endOf({ ...over, duration_ms: undefined, payload: "null" }), "Nobody knows when");
  assert.equal(endOf({ ...over, payload: "{cut" }), dateTime(ts));
});
