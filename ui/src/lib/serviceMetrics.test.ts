import { test } from "node:test";
import assert from "node:assert/strict";
import { serviceMetrics } from "./serviceMetrics.ts";

test("deploys a week count new versions where that is known", () => {
  const at = (days: number) => new Date(Date.now() - days * 86_400_000).toISOString();
  const deploys = [14, 10, 6, 1].map((d) => ({ ts: at(d), status: "succeeded" })) as Parameters<typeof serviceMetrics>[0];
  assert.equal(serviceMetrics(deploys).perWeek?.toFixed(1), "2.0");
  assert.equal(serviceMetrics(deploys, { newVersions: 2 }).perWeek?.toFixed(1), "1.0");
  assert.equal(serviceMetrics(deploys, { newVersions: 2 }).total, 4);
  assert.equal(serviceMetrics([]).perWeek, null);
});

test("what goes to the other environments says nothing about prod", () => {
  const at = (days: number) => new Date(Date.now() - days * 86_400_000).toISOString();
  const deploy = (env: string, days: number, status = "succeeded") => ({ ts: at(days), env, status });
  const deploys = [deploy("dev", 6), deploy("dev", 5, "failed"), deploy("prod", 4), deploy("prod", 3), deploy("staging", 2, "failed")] as Parameters<typeof serviceMetrics>[0];
  const prod = serviceMetrics(deploys, { env: "prod" });
  assert.deepEqual([prod.total, prod.failed, prod.perWeek?.toFixed(1)], [2, 0, "2.0"]);
  assert.equal(serviceMetrics(deploys, { env: "" }).total, 5);
});
