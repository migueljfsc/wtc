import { test } from "node:test";
import assert from "node:assert/strict";
import { labelled, ticks } from "./bars.ts";

test("the scale goes up in round steps and covers the highest bar", () => {
  assert.deepEqual(ticks(0), [0, 1]);
  assert.deepEqual(ticks(1), [0, 1]);
  assert.deepEqual(ticks(3), [0, 1, 2, 3]);
  assert.deepEqual(ticks(7), [0, 2, 4, 6, 8]);
  assert.deepEqual(ticks(40), [0, 10, 20, 30, 40]);
  assert.deepEqual(ticks(41), [0, 20, 40, 60]);
  assert.deepEqual(ticks(1234), [0, 500, 1000, 1500]);
  for (let max = 1; max < 3000; max++) {
    const t = ticks(max);
    assert.ok(t.at(-1)! >= max && t.length >= 2 && t.length <= 6 && t.every(Number.isInteger), `${max}: ${t}`);
  }
});

test("labels are spread evenly and never too many", () => {
  assert.deepEqual(labelled(7, 8), [0, 1, 2, 3, 4, 5, 6]);
  assert.deepEqual(labelled(31, 8), [0, 4, 8, 12, 16, 20, 24, 28]);
  assert.deepEqual(labelled(0, 8), []);
  assert.equal(labelled(365, 8).length, 8);
});
