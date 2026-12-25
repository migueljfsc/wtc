import { test } from "node:test";
import assert from "node:assert/strict";
import { serviceMetrics } from "./serviceMetrics.ts";

test("deploys a week count new versions where that is known", () => {
  const at = (days: number) => new Date(Date.now() - days * 86_400_000).toISOString();
  const deploys = [14, 10, 6, 1].map((d) => ({ ts: at(d), status: "succeeded" })) as Parameters<typeof serviceMetrics>[0];
  assert.equal(serviceMetrics(deploys).perWeek?.toFixed(1), "2.0");
  assert.equal(serviceMetrics(deploys, 2).perWeek?.toFixed(1), "1.0");
  assert.equal(serviceMetrics(deploys, 2).total, 4);
  assert.equal(serviceMetrics([]).perWeek, null);
});
