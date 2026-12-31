import { test } from "node:test";
import assert from "node:assert/strict";
import {
  alertSpan, chooseEnv, daySummary, deployCount, investigateRange, joinMerges, matcher, serviceRows, spread,
  timelineTitle, titleIndex, titleOf, whatHappened, whatItBrought, zoomOut, zoomTo, type TimelineEvent,
} from "./timeline.ts";

const H = 3_600_000;
const T0 = Date.parse("2026-12-20T00:00:00Z");
const at = (h: number) => new Date(T0 + h * H).toISOString();
let n = 0;
const ev = (o: Partial<TimelineEvent> & { h: number }): TimelineEvent => {
  const { h, ...rest } = o;
  return { id: `e${++n}`, ts: at(h), kind: "deploy", status: "succeeded", title: "deploy", service: "api", env: "prod", ...rest };
};
const sha = (c: string) => c.repeat(7);
const img = (c: string) => `ghcr.io/acme/api:sha-${sha(c)}`;
const rowsOf = (events: TimelineEvent[], more: Partial<Parameters<typeof serviceRows>[0]> = {}) =>
  serviceRows({ events, alerts: [], before: [], env: "prod", from: T0, to: T0 + 100 * H, now: T0 + 100 * H, ...more });

test("commit titles are found by the sha in the image, or by a manifest commit", () => {
  const title = titleIndex([
    { sha: "a".repeat(40), refs: ["a".repeat(40), "f".repeat(40)], title: "feat: rate limit", kinds: ["build", "deploy"] },
  ]);
  assert.equal(title({ artifact: img("a") }), "feat: rate limit");
  assert.equal(title({ ref: "f".repeat(40) }), "feat: rate limit");
  assert.equal(title({ artifact: img("b") }), undefined);
});

test("a merge and its deploys are one row, which names who asked for it", () => {
  const merge = (id: string, actor: string, ...deploys: string[]) => ev({ id, h: 1, kind: "merge", actor, deploys });
  const list = [
    ev({ id: "d2", h: 3 }), merge("done", "bob", "d2"), merge("partly", "zoe", "d2", "d9"), merge("open", "zoe"),
    ev({ id: "d1", h: 1, actor: "carol" }), merge("older", "bob", "d1"),
  ];
  // Another deploy can be in an environment that nobody asked for.
  assert.deepEqual(joinMerges(list).map((e) => [e.id, e.actor]), [["d2", "bob"], ["open", "zoe"], ["d1", "carol"]]);
  assert.equal(list[0].actor, undefined);
});

test("a deploy is called what it brought", () => {
  const flux = ev({ h: 1, source: "flux", title: "Kustomization prod/api: Deployment api configured", ref: "f".repeat(40) });
  const named = { ...flux, deployed: { version: "103-d129238", title: "Fix the price cache", number: "#6", author: "bob" } };
  const none = () => undefined;
  assert.equal(whatItBrought(named, none), "Fix the price cache");
  assert.equal(whatItBrought(named, () => "Release api to prod"), "Fix the price cache");
  assert.equal(whatItBrought({ ...flux, deployed: { version: "103-d129238" } }, () => "Found by its commit"), "Found by its commit");
  assert.equal(whatItBrought(flux, none), undefined);
  assert.equal(whatItBrought({ ...named, kind: "manual" }, () => "Something"), undefined);
  assert.equal(titleOf(named, none), "Fix the price cache");
  assert.equal(titleOf(flux, () => "Found by its commit"), "Found by its commit");
  const back = { ...flux, title: "Kustomization prod/api: put its own version back", deployed: { version: "103-d129238" } };
  assert.equal(titleOf(back, () => "Found by its commit"), back.title);
  assert.equal(matcher({ q: "103-d1" })!(named), true);
  assert.equal(matcher({ q: "#6" })!(named), true);
});

test("titles that don't say what changed are not used", () => {
  const title = titleIndex([
    { sha: "a".repeat(40), title: "Build #7 success (main)", kinds: ["build"] },
    { sha: "b".repeat(40), title: "deploy api to prod (sha-bbbbbbb)", kinds: ["deploy"] },
    { sha: "c".repeat(40), title: "feat: dark theme", kinds: ["merge"] },
  ]);
  assert.equal(title({ artifact: img("a") }), undefined);
  assert.equal(title({ artifact: img("b") }), undefined);
  assert.equal(title({ artifact: img("c") }), "feat: dark theme");
});

test("a rollout to several clusters is one dot, a second deploy of it is another", () => {
  const [row] = rowsOf([
    ev({ h: 1, artifact: img("a"), cluster: "eu" }),
    ev({ h: 1.1, artifact: img("a"), cluster: "us" }),
    ev({ h: 5, artifact: img("a"), cluster: "eu" }),
  ]);
  assert.deepEqual(row.deploys.map((d) => d.events.length), [2, 1]);
});

test("what ran before wtc heard of it is no deploy", () => {
  const found = ev({ h: 1, source: "flux", title: "Kustomization apps/api: already running", ref: "a".repeat(40) });
  const [row] = rowsOf([found]);
  assert.deepEqual([row.deploys.length, row.before?.ref, row.running?.ref], [0, found.ref, found.ref]);
  assert.equal(timelineTitle([row], "prod"), "Nothing deployed to prod");
  assert.equal(daySummary([found], "prod"), "Nothing new in prod");
  assert.equal(whatHappened(found), "Already running in prod");

  const [next] = rowsOf([found, ev({ h: 2, source: "flux", title: "Kustomization apps/api: Deployment api configured", ref: "b".repeat(40) })]);
  assert.deepEqual([next.deploys.length, next.before?.ref, next.running?.ref], [1, found.ref, "b".repeat(40)]);
  const known = { service: "api", cells: { prod: { ts: at(-9), ref: "c".repeat(40) } } };
  assert.equal(rowsOf([found], { before: [known] })[0].before?.ref, "c".repeat(40));
});

test("what was removed no longer runs", () => {
  const removal = (h: number, o: Partial<TimelineEvent> = {}) => ev({ h, kind: "removal", title: "HelmRelease apps/api: UninstallSucceeded", ...o });
  const chart = { title: "HelmRelease apps/api: UpgradeSucceeded", artifact: "api@2.0.0" };
  const cache = { title: "HelmRelease apps/api-cache: UninstallSucceeded" };
  const running = (events: TimelineEvent[], more = {}) => rowsOf(events, more)[0].running?.artifact;

  assert.equal(running([ev({ h: 1, ...chart }), removal(2)]), undefined);
  assert.equal(running([ev({ h: 1, ...chart }), removal(2), ev({ h: 3, ...chart, artifact: "api@2.1.0" })]), "api@2.1.0");
  assert.equal(running([ev({ h: 1, ...chart }), removal(2, { status: "failed" })]), "api@2.0.0");
  // Another release of the same service.
  assert.equal(running([ev({ h: 1, ...chart }), removal(2, cache)]), "api@2.0.0");
  // In one of two clusters.
  assert.equal(running([ev({ h: 1, ...chart, cluster: "eu" }), ev({ h: 1, ...chart, artifact: "api@2.1.0", cluster: "us" }), removal(2, { cluster: "us" })]), "api@2.0.0");
  // By hand, whatever it was.
  assert.equal(running([ev({ h: 1, artifact: img("a") }), removal(2, { title: "helm uninstall api" })]), undefined);

  assert.equal(running([ev({ h: 1, artifact: img("a") }), removal(2)]), undefined);
  // The Kustomization of the service is still there.
  assert.equal(rowsOf([ev({ h: 1, title: "Kustomization apps/api: ReconciliationSucceeded", ref: "a".repeat(40) }), removal(2)])[0].running?.ref, "a".repeat(40));

  const before = [{ service: "api", cells: { prod: { ...chart, ts: at(-9) } } }];
  assert.equal(running([removal(2)], { before }), undefined);
  assert.equal(running([removal(2, cache)], { before }), "api@2.0.0");

  // One of two apps of the same service. Its title names it.
  const app = (name: string, what: string) => ({ title: `Application ${name}: ${what}` });
  const synced = ev({ h: 1, ...app("api", "sync Succeeded"), ref: "a".repeat(40) });
  assert.equal(rowsOf([synced, removal(2, app("api", "deleted"))])[0].running, undefined);
  assert.equal(rowsOf([synced, removal(2, app("api-worker", "deleted"))])[0].running?.ref, "a".repeat(40));
  const ran = [{ service: "api", cells: { prod: { ref: "b".repeat(40), ts: at(-9), title: "Application api: sync Succeeded" } } }];
  assert.equal(rowsOf([removal(2, app("api", "deleted"))], { before: ran })[0].running, undefined);
  assert.equal(rowsOf([removal(2, app("api-worker", "deleted"))], { before: ran })[0].running?.ref, "b".repeat(40));

  const [row] = rowsOf([ev({ h: 1, ...chart }), removal(2)]);
  assert.deepEqual([row.deploys.length, row.others.length, row.removed], [1, 1, true]);
  assert.equal(rowsOf([ev({ h: 1, ...chart })])[0].removed, false);
});

test("a day can be about removals", () => {
  const gone = ev({ h: 2, kind: "removal", service: "web" });
  assert.equal(daySummary([gone], "prod"), "web removed from prod");
  assert.equal(daySummary([ev({ h: 1 }), gone], "prod"), "api deployed to prod; web removed");
  assert.equal(whatHappened(gone), "Removed from prod");
  assert.equal(whatHappened({ ...gone, status: "failed" }), "Removal from prod failed");
});

test("a failed deploy never counts as running", () => {
  const [row] = rowsOf([
    ev({ h: 1, artifact: img("a") }),
    ev({ h: 2, artifact: img("b"), status: "failed" }),
    ev({ h: 3, artifact: img("c"), status: "started" }),
  ]);
  assert.equal(row.running?.artifact, img("a"));
  assert.deepEqual(row.deploys.map((d) => d.failed), [false, true, false]);
});

test("without a deploy in the period, what ran before it is still running", () => {
  const before = [{ service: "web", cells: { prod: { id: "x", artifact: img("d"), ts: at(-50) } } }];
  const rows = rowsOf([ev({ h: 1, artifact: img("a") })], { before });
  assert.deepEqual(rows.map((r) => r.service), ["api", "web"]);
  assert.equal(rows[1].running?.artifact, img("d"));
  assert.equal(rows[1].before?.artifact, img("d"));
});

test("a rollback is a deploy, other changes are marks, builds are neither", () => {
  const [row] = rowsOf([
    ev({ h: 1, kind: "rollback", artifact: img("a") }),
    ev({ h: 2, kind: "config_change" }),
    ev({ h: 3, kind: "build", env: "" }),
  ]);
  assert.equal(row.deploys.length, 1);
  assert.equal(row.others.length, 1);
  assert.equal(row.running?.artifact, img("a"));
});

test("firing services come first, then the latest change", () => {
  const events = [
    ev({ h: 1, service: "worker" }),
    ev({ h: 9, service: "web" }),
    ev({ h: 5, service: "api" }),
  ];
  const alerts = [ev({ h: 2, kind: "alert", status: "started", service: "worker" })];
  assert.deepEqual(rowsOf(events, { alerts }).map((r) => r.service), ["worker", "web", "api"]);
});

test("a resolved alert spans the time before its end, an open one lasts until now", () => {
  const now = T0 + 50 * H;
  assert.deepEqual(alertSpan(ev({ h: 10, kind: "alert", duration_ms: 2 * H }), now), { start: T0 + 8 * H, end: T0 + 10 * H, open: false });
  assert.deepEqual(alertSpan(ev({ h: 10, kind: "alert", status: "started" }), now), { start: T0 + 10 * H, end: now, open: true });
});

test("alerts outside the period are left out, one that began earlier stays", () => {
  const alerts = [
    ev({ h: -30, kind: "alert", status: "started" }),
    ev({ h: -5, kind: "alert", duration_ms: H }),
    ev({ h: 150, kind: "alert", status: "started" }),
  ];
  const [row] = rowsOf([], { alerts, now: T0 + 200 * H });
  assert.deepEqual(row.alerts.map((a) => a.event.id), [alerts[0].id]);
});

test("alerts from another environment don't show; one without a service gets its own row", () => {
  const alerts = [
    ev({ h: 1, kind: "alert", status: "started", env: "dev" }),
    ev({ h: 2, kind: "alert", status: "started", service: "" }),
  ];
  assert.deepEqual(rowsOf([], { alerts }).map((r) => r.service), [""]);
});

test("clusters running different versions are told apart", () => {
  const same = rowsOf([ev({ h: 1, artifact: img("a"), cluster: "eu" }), ev({ h: 1, artifact: img("a"), cluster: "us" })]);
  assert.equal(same[0].differs, false);
  const split = rowsOf([ev({ h: 1, artifact: img("a"), cluster: "eu" }), ev({ h: 2, artifact: img("b"), cluster: "us" })]);
  assert.equal(split[0].differs, true);
  assert.deepEqual(split[0].clusters, ["eu", "us"]);
  const byHand = ev({ h: 3, artifact: img("c") });
  const flux = [ev({ h: 1, artifact: img("a"), cluster: "eu" }), ev({ h: 4, artifact: img("a"), cluster: "eu" })];
  assert.equal(rowsOf([flux[0], byHand])[0].differs, false, "a hotfix that doesn't name the cluster");
  assert.equal(rowsOf([...flux, byHand])[0].differs, false, "Flux put it back");
  const charts = (eu?: string, us?: string) =>
    rowsOf([ev({ h: 1, artifact: "api@2.0.0", ref: eu, cluster: "eu" }), ev({ h: 1.1, artifact: "api@2.0.0", ref: us, cluster: "us" })])[0];
  assert.equal(charts("aaa1111", "bbb2222").differs, true, "one chart with the values of two commits");
  assert.equal(charts("aaa1111", "bbb2222").deploys.length, 2);
  assert.equal(charts("aaa1111", "aaa1111").differs, false);
  assert.equal(charts("aaa1111").differs, false, "nothing says that they differ");
  assert.equal(charts("aaa1111").deploys.length, 1);
});

test("dots that would overlap merge, except numbered causes", () => {
  const marks = [10, 14, 50, 53, 56].map((x) => ({ x, keep: x === 53 }));
  assert.deepEqual(spread(marks, 10).map((g) => g.map((m) => m.x)), [[10, 14], [50], [53], [56]]);
});

test("investigating looks from 8 hours before the alert to 2 after, never past now", () => {
  const open = ev({ h: 40, kind: "alert", status: "started" });
  assert.deepEqual(investigateRange(open, T0 + 41 * H), { since: at(32), until: at(41) });
  assert.deepEqual(investigateRange(open, T0 + 90 * H), { since: at(32), until: at(42) });
  const resolved = ev({ h: 40, kind: "alert", duration_ms: 10 * H });
  assert.deepEqual(investigateRange(resolved, T0 + 90 * H), { since: at(22), until: at(32) });
});

test("zooming keeps at least ten minutes and never passes now", () => {
  const now = T0 + 100 * H;
  assert.deepEqual(zoomTo(T0, T0 + H, now), { since: at(0), until: at(1) });
  const tight = zoomTo(T0 + H, T0 + H, now);
  assert.equal(Date.parse(tight.until) - Date.parse(tight.since), 10 * 60_000);
  assert.equal(zoomTo(now - H, now + H, now).until, new Date(now).toISOString());
});

test("zooming out returns to the last wider period, or triples this one", () => {
  const p = (range: string, from: number, to: number) => ({ range, since: at(from), until: at(to) });
  const history = [p("7d", 0, 100), p("custom", 40, 60), p("custom", 45, 50)];
  assert.deepEqual(zoomOut(history, p("custom", 45, 50), T0 + 100 * H), { period: history[1], history: [history[0]] });
  assert.deepEqual(zoomOut([], p("custom", 40, 50), T0 + 100 * H).period, p("custom", 30, 60));
  assert.deepEqual(zoomOut([], p("custom", 90, 100), T0 + 100 * H).period, p("custom", 80, 100));
});

test("the environment shown: picked, then the alert's, then where changes are heading", () => {
  const envs = ["dev", "staging", "prod"];
  assert.equal(chooseEnv(envs, {}), "prod");
  assert.equal(chooseEnv(envs, { alert: "dev" }), "dev");
  assert.equal(chooseEnv(envs, { alert: "dev", picked: "staging" }), "staging");
  assert.equal(chooseEnv(["dev"], { picked: "prod" }), "dev");
  assert.equal(chooseEnv([], {}), undefined);
});

test("the title says how much was deployed", () => {
  const rows = rowsOf([ev({ h: 1 }), ev({ h: 2, service: "web" }), ev({ h: 3, service: "web", artifact: img("a"), status: "failed" })]);
  assert.equal(timelineTitle(rows, "prod"), "3 deploys to prod, 2 services, 1 failed");
  assert.equal(timelineTitle(rowsOf([ev({ h: 1 })]), "prod"), "1 deploy to prod, 1 service");
  assert.equal(timelineTitle([], "prod"), "Nothing deployed to prod");
});

test("a day is summed up by the services that got something new", () => {
  const deploy = (service: string, status = "succeeded") => ev({ h: 1, service, status });
  assert.equal(daySummary([deploy("api"), deploy("web"), deploy("api")], "prod"), "api and web deployed to prod");
  assert.equal(daySummary([deploy("api", "failed")], "prod"), "Nothing new in prod");
  assert.equal(daySummary(["a", "b", "c", "d", "e", "f"].map((s) => deploy(s)), "prod"), "a, b, c and 3 more deployed to prod");
});

test("one removal can end several services", () => {
  const place = (env: string, service: string, cluster = "eu") => ({ env, service, cluster });
  const gone = ev({ h: 5, kind: "removal", service: "", cluster: "eu", title: "cluster eu is gone", places: [
    place("prod", "api"), place("prod", "web"), place("prod", "web", "us"), place("dev", "jobs"),
  ] });
  const deploy = (service: string, cluster: string) => ev({ h: 1, service, cluster, artifact: img("a") });
  const rows = rowsOf([deploy("api", "eu"), deploy("api", "asia"), deploy("web", "eu"), deploy("web", "us"), deploy("jobs", "eu"), gone]);
  const row = (service: string) => rows.find((r) => r.service === service);
  assert.deepEqual(rows.map((r) => r.service).sort(), ["api", "jobs", "web"]);
  assert.equal((row("api")!.running as TimelineEvent).cluster, "asia");
  assert.equal(row("api")!.removed, false);
  assert.equal(row("web")!.removed, true);
  assert.equal(row("web")!.others.length, 1);
  assert.equal(row("jobs")!.removed, false);
  assert.equal(daySummary([gone], "prod"), "api and web removed from prod");
  assert.equal(daySummary([gone], "dev"), "jobs removed from dev");

  // Nobody knows what ran there.
  const empty = rowsOf([ev({ h: 5, kind: "removal", service: "", title: "environment prod is gone" })]);
  assert.deepEqual([empty.length, empty[0].service], [1, ""]);
});

test("each event says what happened and where", () => {
  const say = (o: Partial<TimelineEvent>) => whatHappened(ev({ h: 1, ...o }));
  assert.equal(say({}), "Deployed to prod");
  assert.equal(say({ status: "failed" }), "Deploy to prod failed");
  assert.equal(say({ status: "started" }), "Deploying to prod");
  assert.equal(say({ status: "degraded" }), "Degraded in prod");
  assert.equal(say({ env: "" }), "Deployed");
  assert.equal(say({ kind: "build", env: "" }), "Built");
  assert.equal(say({ kind: "build", env: "", status: "failed" }), "Build failed");
  assert.equal(say({ kind: "merge", env: "" }), "Merged");
  assert.equal(say({ kind: "rollback" }), "Rolled back in prod");
  assert.equal(say({ kind: "config_change" }), "Config changed in prod");
  assert.equal(say({ kind: "infra_change", status: "failed" }), "Infra change in prod failed");
  assert.equal(say({ kind: "schema_change" }), "Database schema changed in prod");
  assert.equal(say({ kind: "schema_change", status: "started" }), "Changing database schema in prod");
  assert.equal(say({ kind: "alert", status: "started" }), "Firing in prod");
  assert.equal(say({ kind: "alert" }), "Resolved in prod");
  const places = [{ env: "staging", service: "api" }, { env: "prod", service: "web" }];
  assert.equal(say({ kind: "merge", env: "staging", places }), "Merged in staging and prod");
});

test("filters pick events; an empty one picks everything", () => {
  const e = ev({ h: 1, title: "Deploy API", actor: "bob", ref: "a".repeat(40), source: "flux" });
  assert.equal(matcher({}), undefined);
  assert.equal(matcher({ q: "api" })!(e), true);
  assert.equal(matcher({ q: "rate" })!(e, "feat: rate limit"), true);
  assert.equal(matcher({ q: "nope" })!(e), false);
  assert.equal(matcher({ actor: "alice,bob", kind: "deploy" })!(e), true);
  assert.equal(matcher({ actor: "bob", status: "failed" })!(e), false);
  assert.equal(matcher({ ref: "a".repeat(40) })!(e), true);
  assert.equal(matcher({ ref: "b".repeat(40) })!(e), false);
});

test("constant deploys become several merged dots along the line, not one", () => {
  const marks = Array.from({ length: 100 }, (_, i) => ({ x: i * 5 }));
  const groups = spread(marks, 15);
  assert.ok(groups.length >= 10, `${groups.length} groups`);
  assert.ok(groups.every((g) => g[g.length - 1].x - g[0].x <= 45));
  // The merged dots themselves keep their distance.
  const middle = groups.map((g) => (g[0].x + g[g.length - 1].x) / 2);
  assert.ok(middle.slice(1, -1).every((x, i) => x - middle[i] >= 30));
});

test("the title doesn't claim an exact count when more were left out", () => {
  assert.equal(timelineTitle(rowsOf([ev({ h: 1 }), ev({ h: 2, artifact: img("b"), status: "failed" })]), "prod", true), "Over 2 deploys to prod");
});

test("a rollback is called that, not a deploy", () => {
  const back = ev({ h: 3, kind: "rollback", artifact: img("a") });
  const list = [ev({ h: 1, artifact: img("a") }), ev({ h: 2, artifact: img("b") }), back];
  assert.equal(timelineTitle(rowsOf(list), "prod"), "2 deploys to prod, 1 rollback, 1 service");
  assert.equal(timelineTitle(rowsOf([back]), "prod"), "1 rollback in prod, 1 service");
  assert.equal(timelineTitle(rowsOf([ev({ h: 3, kind: "rollback", status: "failed" })]), "prod"), "1 rollback in prod, 1 service, 1 failed");

  const dots = rowsOf(list)[0].deploys;
  assert.equal(deployCount(dots), "2 deploys, 1 rollback");
  assert.equal(deployCount([...dots, { ...dots[1], failed: true }]), "3 deploys, 1 rollback, 1 failed");

  // How the day ended for a service, whatever the order of the list.
  assert.equal(daySummary(list, "prod"), "api rolled back in prod");
  assert.equal(daySummary(list.toReversed(), "prod"), "api rolled back in prod");
  assert.equal(daySummary([...list, ev({ h: 4, artifact: img("c") })], "prod"), "api deployed to prod");
  assert.equal(daySummary([...list, ev({ h: 1, service: "web" })], "prod"), "web deployed to prod; api rolled back");
  const gone = ev({ h: 5, kind: "removal", service: "jobs" });
  assert.equal(daySummary([...list, gone], "prod"), "api rolled back in prod; jobs removed");
  assert.equal(daySummary([...list, ev({ h: 1, service: "web" }), gone], "prod"), "web deployed to prod; api rolled back; jobs removed");
});
