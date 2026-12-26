import assert from "node:assert/strict";
import { test } from "node:test";
import { labelChange } from "./relabel.ts";

const change = (field: string, from: string, to: string) => ({ field, from, to, events: 1, example: { id: "1", title: "CI" } });

test("a change of labels in words", () => {
  assert.deepEqual(labelChange(change("service", "shop-frontend", "shop")), { field: "Service", from: "shop-frontend", to: "shop" });
  assert.deepEqual(labelChange(change("env", "", "staging, prod")), { field: "Environment", from: "none", to: "staging, prod" });
  assert.deepEqual(labelChange(change("actor", "ann", "")), { field: "Person", from: "ann", to: "none" });
  assert.deepEqual(labelChange(change("images", "", "")), { field: "Image versions", from: "", to: "read differently" });
});
