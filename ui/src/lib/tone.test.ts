import { test } from "node:test";
import assert from "node:assert/strict";
import { eventTone } from "./tone.ts";

test("only open alerts are yellow, and only trouble is red", () => {
  assert.equal(eventTone("alert", "started"), "alert");
  assert.equal(eventTone("alert", "succeeded"), "normal");
  assert.equal(eventTone("deploy", "failed"), "failed");
  assert.equal(eventTone("deploy", "degraded"), "failed");
  assert.equal(eventTone("deploy", "started"), "progress");
  assert.equal(eventTone("deploy", "succeeded"), "normal");
  assert.equal(eventTone("deploy", "something-new"), "normal");
});
