import { test } from "node:test";
import assert from "node:assert/strict";
import { find } from "./find.ts";

const data = {
  services: ["api", "catalog", "web"],
  changes: [
    { sha: "6dc681905d6e", title: "Fix checkout timeout", services: ["api"], actors: ["alice"] },
    { sha: "2bd043036fa4", title: "New cart", services: ["web"], actors: ["bob"] },
  ],
  pages: ["Board", "Timeline", "Insights"],
};
const show = (q: string) => find(q, data).map((r) => `${r.kind}:${r.key}`);

test("finds services, changes by title, sha or author, and pages", () => {
  assert.deepEqual(show("catalog"), ["service:catalog"]);
  assert.deepEqual(show("checkout"), ["change:6dc681905d6e"]);
  assert.deepEqual(show("bob").slice(0, 1), ["change:2bd043036fa4"]);
  assert.deepEqual(show("time").includes("page:Timeline"), true);
});

test("a sha that isn't on the board can still be traced, first", () => {
  assert.deepEqual(show("ffffff1"), ["trace:ffffff1"]);
  assert.deepEqual(show("ghcr.io/acme/api:1.2.3-ffffff1"), ["trace:ghcr.io/acme/api:1.2.3-ffffff1"]);
});

test("a sha on the board opens the change, however much of it was pasted", () => {
  assert.deepEqual(show("6dc6819"), ["change:6dc681905d6e"]);
  assert.deepEqual(show("6DC681905D6E18CA6DC682905D6E1A7D6DC67F90"), ["change:6dc681905d6e"]);
});

test("nothing typed lists the newest changes and the pages", () => {
  assert.deepEqual(show("  "), ["change:6dc681905d6e", "change:2bd043036fa4", "page:Board", "page:Timeline", "page:Insights"]);
});

test("words with spaces aren't traceable", () => {
  assert.deepEqual(show("no such thing"), []);
});
