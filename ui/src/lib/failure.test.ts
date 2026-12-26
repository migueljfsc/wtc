import { test } from "node:test";
import assert from "node:assert/strict";
import { attempts, sinceThen, whyTitle } from "./failure.ts";
import { dateTime } from "./format.ts";

const event = (status: string, env = "prod") => ({ status, env, kind: "deploy" });

test("the title names the env when several could be meant", () => {
  assert.equal(whyTitle(event("failed")), "Why it failed");
  assert.equal(whyTitle(event("degraded")), "Why it is degraded");
  assert.equal(whyTitle(event("failed"), true), "Why the prod deploy failed");
  assert.equal(whyTitle(event("degraded"), true), "Why the prod deploy is degraded");
});

test("says what worked before and since", () => {
  const at = (hour: number, tag: string) => ({ ts: `2026-07-01T${hour}:00:00Z`, artifact: `acme/api:${tag}`, ref: "", status: "succeeded" });
  const failed = { ...at(12, "v2"), status: "failed" };
  assert.deepEqual(sinceThen({ event: failed, previous: at(10, "v1"), brought: { next: "v2" } }), [
    "v1 was the last one that worked, 2h before.",
    "No deploy has worked there since.",
  ]);
  assert.deepEqual(sinceThen({ event: failed, later: at(13, "v3"), brought: { next: "v2" } }), ["v3 was the first to work again, 1h after."]);
  // Without an env or a service nobody knows what else ran there.
  assert.deepEqual(sinceThen({ event: failed }), []);
  assert.deepEqual(sinceThen({ event: at(12, "v2"), previous: at(10, "v1"), brought: { next: "v2" } }), ["v1 was there before."]);
});

test("says how often it was tried", () => {
  const last = "2026-07-01T12:00:00Z";
  assert.equal(attempts({ event: event("failed") }), undefined);
  assert.equal(attempts({ event: event("failed"), attempts: 7, last_attempt: last }), `Tried 7 times, the last on ${dateTime(last)}.`);
  assert.equal(attempts({ event: event("succeeded"), attempts: 2, last_attempt: last }), `Done 2 times, the last on ${dateTime(last)}.`);
  assert.equal(
    attempts({ event: event("failed"), attempts: 7, last_attempt: last, last_reason: "no such secret" }),
    `Tried 7 times, the last on ${dateTime(last)} for another reason:`,
  );
});
