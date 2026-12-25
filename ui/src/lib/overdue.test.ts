import { test } from "node:test";
import assert from "node:assert/strict";
import { inEnvs, overdueTitle } from "./overdue.ts";

test("counts what is overdue", () => {
  assert.equal(overdueTitle(1), "1 thing is overdue");
  assert.equal(overdueTitle(3), "3 things are overdue");
});

test("an env filter keeps what is missing there or waiting to leave it", () => {
  const items = [{ env: "prod" }, { env: "prod", from_env: "staging" }, { env: "dev" }, {}];
  assert.equal(inEnvs(items, "").length, 4);
  assert.deepEqual(inEnvs(items, "staging,dev"), [items[1], items[2]]);
});
