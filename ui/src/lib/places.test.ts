import assert from "node:assert/strict";
import { test } from "node:test";
import { envsOf, listed, servicesOf } from "./places.ts";

test("a pull request can change several environments and services", () => {
  const e = { env: "staging", service: "api", places: [{ env: "staging", service: "api" }, { env: "prod", service: "web" }, { service: "web" }] };
  assert.deepEqual(envsOf(e), ["staging", "prod"]);
  assert.deepEqual(servicesOf(e), ["api", "web"]);
  assert.deepEqual(envsOf({ env: "", service: "api" }), []);
});

test("names read as a sentence, and a long list is cut", () => {
  assert.equal(listed([]), "");
  assert.equal(listed(["api"]), "api");
  assert.equal(listed(["api", "web"]), "api and web");
  assert.equal(listed(["a", "b", "c", "d"]), "a, b, c and d");
  assert.equal(listed(["a", "b", "c", "d", "e"]), "a, b, c and 2 more");
});
