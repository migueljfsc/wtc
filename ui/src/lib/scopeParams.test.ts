import { test } from "node:test";
import assert from "node:assert/strict";
import { oldAlertLink, oldLink, scopedPath, scopeSearch, windowEnd } from "./scopeParams.ts";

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

test("opening one change's events drops the search and repo that would hide them", () => {
  const search = "?env=prod&range=30d&q=checkout&repo=acme%2Fweb";
  assert.equal(scopedPath(search, "/timeline", { ref: "abc" }), "/timeline?env=prod&range=30d&ref=abc");
  assert.equal(scopedPath(search, "/diff"), "/diff?env=prod&range=30d&q=checkout&repo=acme%2Fweb");
});

test("old Changes and Where links land on the board with their filters", () => {
  assert.equal(oldLink("?env=prod&range=30d"), "/?env=prod&range=30d");
  assert.equal(oldLink("?ref=6dc6819&env=prod"), "/?env=prod&change=6dc6819");
  assert.equal(oldLink("?ref=ghcr.io%2Facme%2Fapi%3A1.2"), "/?change=ghcr.io%2Facme%2Fapi%3A1.2");
  assert.equal(oldLink(""), "/");
});

test("a link to a service drops a service filter that would hide it", () => {
  assert.equal(scopedPath("?service=web&env=prod", "/services", { svc: "catalog" }), "/services?env=prod&svc=catalog");
  assert.equal(scopedPath("?service=web,api", "/services", { svc: "api" }), "/services?service=web%2Capi&svc=api");
});

test("opening an alert drops the search that would hide its causes", () => {
  assert.equal(scopedPath("?q=web&env=prod&range=30d", "/timeline", { alert: "A1" }), "/timeline?env=prod&range=30d&alert=A1");
});

test("old alert links lead to the timeline", () => {
  assert.equal(oldAlertLink("?alert=A1&env=prod&range=30d"), "/timeline?env=prod&alert=A1");
});
