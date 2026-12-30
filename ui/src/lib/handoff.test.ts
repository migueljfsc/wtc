import { test } from "node:test";
import assert from "node:assert/strict";
import { alertState, began, deployCount, elsewhere, failureState, handoffTitle, headline, hotfixNote, otherChange, splitOpen } from "./handoff.ts";

const T = "2026-07-20T12:00:00Z";
const at = (hours: number) => new Date(Date.parse(T) - hours * 3_600_000).toISOString();
const alert = (hours: number, more = {}) => ({ firing: false, times: 1, lasted_ms: 30 * 60_000, event: { ts: at(hours) }, ...more });

test("what is still the case comes apart from what is over", () => {
  const r = {
    alerts: [{ firing: true }, { firing: false }],
    failures: [{ last: at(1) }, { last: at(9), fixed: {} }],
    rollbacks: [{ until: {} }],
    hotfixes: [{}],
    overdue: [{}, {}],
  };
  const { open, settled } = splitOpen(r);
  assert.deepEqual([open.alerts.length, open.failures.length, open.rollbacks.length, open.hotfixes.length, open.overdue.length, open.count], [1, 1, 0, 1, 2, 5]);
  assert.deepEqual([settled.alerts.length, settled.failures.length, settled.rollbacks.length, settled.hotfixes.length, settled.overdue.length, settled.count], [1, 1, 1, 0, 0, 3]);
});

test("a hotfix stays for as long as Flux is suspended", () => {
  assert.equal(hotfixNote({}), "Flux puts its own version back unless git has this one.");
  assert.equal(
    hotfixNote({ stopped: { what: "Kustomization shop/api", detail: "last heard of 3 h ago, runs every 10 min" } }),
    "Flux may be suspended there: Kustomization shop/api, last heard of 3 h ago, runs every 10 min.",
  );
});

test("the title counts what is open", () => {
  assert.equal(handoffTitle(0), "Nothing needs a look");
  assert.equal(handoffTitle(1), "1 thing needs a look");
  assert.equal(handoffTitle(4), "4 things need a look");
});

test("says how an alert is doing", () => {
  const now = Date.parse(T);
  assert.equal(alertState(alert(11, { firing: true }), now), "Firing for 11h");
  assert.equal(alertState(alert(3, { firing: true, times: 2 }), now), "Firing for 3h, 2 times by now");
  assert.equal(alertState(alert(3), now), "Lasted 30m");
  assert.equal(alertState(alert(3, { times: 3 }), now), "3 times, 30m in all");
  assert.equal(alertState(alert(3, { times: 3, unsure: true }), now), "3 times, 30m or more in all");
  assert.equal(alertState(alert(3, { lasted_ms: 0, unsure: true }), now), "Over, nobody knows since when");
});

test("says how often a deploy failed, and what came of it", () => {
  const f = { times: 1, since: at(3), last: at(3), event: { status: "failed" } };
  const works = { kind: "deploy", ts: at(1), deployed: { version: "1.2" } };
  assert.equal(failureState(f), "Failed");
  assert.equal(failureState({ ...f, event: { status: "degraded" } }), "Degraded");
  assert.equal(failureState({ ...f, times: 9 }), "Failed 9 times");
  assert.equal(failureState({ ...f, rolled_back: { ...works, kind: "rollback" } }), "Failed, rolled back to 1.2");
  assert.equal(failureState({ ...f, rolled_back: { kind: "rollback", ts: at(1) } }), "Failed, rolled back");
  assert.equal(failureState({ ...f, fixed: works }), "Failed, then 1.2 worked");
  assert.equal(failureState({ ...f, event: { status: "failed", deployed: { version: "1.2" } }, fixed: works }), "Failed, then worked");
  assert.equal(failureState({ ...f, fixed: { kind: "deploy", ts: at(1) } }), "Failed, then worked");
  assert.equal(failureState({ ...f, times: 2, fixed: { ...works, kind: "removal" } }), "Failed 2 times, then removed");
});

test("names a deploy by the change that it brought", () => {
  const title = "Kustomization prod/api: Deployment api configured";
  assert.equal(headline({ title }), title);
  assert.equal(headline({ title, deployed: {} }), title);
  assert.equal(headline({ title, deployed: { title: "Sort orders", number: "#2", author: "ana" } }), "Sort orders (#2 by ana)");
  assert.equal(headline({ title, deployed: { title: "Sort orders", number: "aaa1111" } }), "Sort orders (aaa1111)");
  assert.equal(headline({ title, deployed: { title: "Sort orders" } }), "Sort orders");
});

test("says who changed something", () => {
  assert.equal(otherChange({ kind: "manual", actor: "carol", source: "manual" }), "Done by hand by carol");
  assert.equal(otherChange({ kind: "schema_change", source: "cli" }), "Database changed");
  assert.equal(otherChange({ kind: "removal", actor: "flux", source: "flux" }), "Removed");
});

test("an alert that is over began earlier than its time", () => {
  assert.equal(began({ ts: "2026-07-20T12:00:00Z", duration_ms: 60_000 }), "2026-07-20T11:59:00.000Z");
  assert.equal(began({ ts: "2026-07-20T12:00:00Z" }), "2026-07-20T12:00:00.000Z");
});

test("counts deploys", () => {
  assert.equal(deployCount({ total: 1, failed: 0, rollbacks: 0 }), "1 deploy");
  assert.equal(deployCount({ total: 3, failed: 1, rollbacks: 1 }), "3 deploys, 1 failed, 1 rollback");
  assert.equal(deployCount({ total: 0, failed: 0, rollbacks: 2 }), "0 deploys, 2 rollbacks");
  const envs = [
    { env: "prod", total: 3, failed: 0, rollbacks: 0, changed: [] },
    { env: "staging", total: 4, failed: 1, rollbacks: 0 },
    { env: "dev", total: 1, failed: 0, rollbacks: 0 },
  ];
  assert.equal(elsewhere({ envs, previews: { total: 0, failed: 0 } }), "4 to staging (1 failed) and 1 to dev");
  assert.equal(elsewhere({ envs, previews: { total: 2, failed: 0 } }), "4 to staging (1 failed), 1 to dev and 2 to previews");
  assert.equal(elsewhere({ envs: envs.slice(0, 1), previews: { total: 0, failed: 0 } }), "");
});
