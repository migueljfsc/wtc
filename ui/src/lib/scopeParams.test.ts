import { test } from "node:test";
import assert from "node:assert/strict";
import { scopeSearch, windowEnd } from "./scopeParams.ts";

test("keeps filters and range, drops params owned by one page", () => {
  assert.equal(scopeSearch("?env=prod&range=30d&ref=abc&svc=api&kind=deploy"), "?env=prod&range=30d");
  assert.equal(
    scopeSearch("?range=custom&since=2026-12-01T00:00:00Z&until=2026-12-02T00:00:00Z"),
    "?range=custom&since=2026-12-01T00%3A00%3A00Z&until=2026-12-02T00%3A00%3A00Z",
  );
  assert.equal(scopeSearch(""), "");
});

test("a preset range has no end, so events that arrive later still match", () => {
  assert.equal(windowEnd({ range: "7d", until: "2026-12-02T00:00:00Z" }), undefined);
});

test("a custom range keeps its end", () => {
  assert.equal(windowEnd({ range: "custom", until: "2026-12-02T00:00:00Z" }), "2026-12-02T00:00:00Z");
});
