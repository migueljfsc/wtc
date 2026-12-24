import { test } from "node:test";
import assert from "node:assert/strict";
import { relativeTime, shortAge } from "./format.ts";

const NOW = Date.parse("2026-12-24T01:00:00Z");

test("ages are measured from the given moment", () => {
  assert.equal(relativeTime("2026-12-23T19:00:00Z", NOW), "6h ago");
  assert.equal(shortAge("2026-12-23T19:00:00Z", NOW), "6h");
  assert.equal(shortAge("2026-12-24T00:55:00Z", NOW), "5m");
  assert.equal(shortAge("2026-12-21T19:00:00Z", NOW), "2d");
});

test("a timestamp from a fast clock reads as now", () => {
  assert.equal(relativeTime("2026-12-24T03:00:00Z", NOW), "just now");
  assert.equal(shortAge("2026-12-24T03:00:00Z", NOW), "now");
});
