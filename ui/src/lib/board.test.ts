import { test } from "node:test";
import assert from "node:assert/strict";
import { authorOf, boardTitle, broughtBy, byServices, cells, changeRef, classify, emptyBoard, findChange, matchesScope, type Change, type Stage } from "./board.ts";

const COLS = ["dev", "staging", "prod"];
const at = (h: number) => new Date(Date.UTC(2026, 11, 20, h)).toISOString();

/** A change to `service` built at hour `h`; stages are env → status, an hour apart. */
function change(sha: string, h: number, stages: Record<string, string>, over: Partial<Change> = {}): Change {
  const list = Object.entries(stages).map(([env, status], i) => ({ env, status, ts: at(h + 1 + i) }));
  return {
    sha, title: `change ${sha}`, services: ["api"], owners: [], repos: ["acme/api"], author: "alice", actors: ["alice"], clusters: [],
    envs: list.filter((s) => s.status === "succeeded").map((s) => s.env),
    first_ts: at(h), last_ts: list.at(-1)?.ts ?? at(h),
    build: { status: "succeeded", ts: at(h) }, stages: list, ...over,
  };
}
const groups = (list: Change[], cols = COLS, target: string | undefined = "prod") =>
  Object.fromEntries(classify(list, cols, target).map((r) => [r.change.sha, r.group]));

test("a change in an earlier stage waits for prod, one in prod has reached it", () => {
  assert.deepEqual(groups([
    change("new", 10, { dev: "succeeded", staging: "succeeded" }),
    change("old", 1, { dev: "succeeded", staging: "succeeded", prod: "succeeded" }),
  ]), { new: "waiting", old: "reached" });
});

test("a change that does nothing in prod isn't waiting for it", () => {
  const list = [
    change("devonly", 10, { dev: "succeeded" }, { unchanged: ["prod", "staging"] }),
    change("code", 11, {}, { unchanged: ["dev", "staging", "prod"], services: ["web"] }),
    change("halfway", 12, { dev: "succeeded" }, { unchanged: ["staging"], services: ["worker"] }),
  ];
  assert.deepEqual(groups(list), { devonly: "reached", code: "undeployed", halfway: "waiting" });
  const rows = classify(list, COLS, "prod");
  assert.equal(rows[0].running, false);
  assert.deepEqual(cells(rows[0], COLS).map((c) => c.label), ["Built", "Deployed", "No change", "No change"]);
  assert.deepEqual(cells(rows[1], COLS).map((c) => c.label), ["Built", "No change", "No change", "No change"]);
});

test("a change for other environments waits for nothing, and isn't said to have reached prod", () => {
  const list = [
    change("dev", 10, { dev: "succeeded" }, { only_for: ["dev"] }),
    change("both", 11, { dev: "succeeded" }, { only_for: ["dev", "prod"], services: ["web"] }),
    change("nowhere", 12, {}, { only_for: ["staging"], services: ["worker"] }),
    change("broken", 13, { dev: "failed" }, { only_for: ["dev"], services: ["cart"] }),
  ];
  assert.deepEqual(groups(list), { dev: "elsewhere", both: "waiting", nowhere: "undeployed", broken: "stopped" });
  assert.deepEqual(cells(classify(list, COLS, "prod")[0], COLS).map((c) => c.label), ["Built", "Deployed", "No change", "No change"]);
});

test("a change that isn't in the newer version in prod still waits, unless nobody can tell", () => {
  const newer = change("newer", 10, { dev: "succeeded", prod: "succeeded" });
  const older = (replaced?: string[]) => change("older", 1, { dev: "succeeded", staging: "succeeded" }, { replaced });
  assert.deepEqual(groups([newer, older()]), { newer: "reached", older: "waiting" });
  assert.equal(groups([newer, older(["prod"])]).older, "replaced");
  assert.equal(groups([newer, older(["dev"])]).older, "waiting");
});

test("a change to a service that prod never had waits by itself", () => {
  const list = [change("first", 10, { dev: "succeeded" }, { services: ["web"] }), change("next", 11, { dev: "succeeded" })];
  const rows = classify(list, COLS, "prod", ["web"]);
  assert.deepEqual(rows.map((r) => r.group), ["absent", "waiting"]);
  assert.equal(boardTitle(rows, "prod"), "1 change is waiting for prod");
  assert.equal(boardTitle(rows.slice(0, 1), "prod"), "1 change to services that prod doesn’t have");
  const both = change("both", 12, { dev: "succeeded" }, { services: ["api", "web"] });
  assert.equal(classify([both], COLS, "prod", ["web"])[0].group, "waiting");
});

test("a failed build or deploy is stopped until a newer change gets past it", () => {
  const failed = change("bad", 1, { dev: "succeeded", staging: "failed" });
  const build = change("nobuild", 2, {}, { build: { status: "failed", ts: at(2) } });
  assert.deepEqual(groups([failed, build]), { bad: "stopped", nobuild: "stopped" });
  const next = change("next", 10, { dev: "succeeded" });
  assert.deepEqual(groups([next, failed, build]), { next: "waiting", bad: "stopped", nobuild: "replaced" });
  assert.equal(groups([next, { ...failed, replaced: ["staging"] }]).bad, "replaced");
});

test("degraded in prod is stopped even though it got there", () => {
  assert.equal(groups([change("sick", 1, { dev: "succeeded", prod: "degraded" })]).sick, "stopped");
});

test("only built, or only in a preview env, isn't waiting for prod", () => {
  assert.deepEqual(groups([
    change("built", 1, {}), change("preview", 2, { "pr-7": "succeeded" }, { services: ["web"] }),
  ]), { built: "undeployed", preview: "undeployed" });
});

test("an env that sorts after prod doesn't make a change wait", () => {
  assert.equal(groups([change("s", 1, { sandbox: "succeeded" })], [...COLS, "sandbox"]).s, "undeployed");
});

test("the change deployed to prod last is the one running, even after a rollback", () => {
  const newer = change("newer", 10, { prod: "succeeded" });
  const back = change("back", 1, {}, { envs: ["prod"], stages: [{ env: "prod", status: "succeeded", ts: at(20) }] });
  const live = classify([newer, back], COLS, "prod").filter((r) => r.running).map((r) => r.change.sha);
  assert.deepEqual(live, ["back"]);
});

test("a change that was rolled back waits again", () => {
  const undone = (over: Partial<Stage>) => ({ status: "succeeded", ts: at(10), rolled_back: at(15), ...over });
  const back = change("back", 1, { staging: "succeeded", prod: "succeeded" });
  const bad = change("bad", 5, {}, {
    envs: ["staging"], stages: [{ env: "staging", status: "succeeded", ts: at(6) }, undone({ env: "prod" })],
  });
  const row = (c: Change, ...others: Change[]) => classify([c, ...others], COLS, "prod")[0];
  assert.equal(row(bad, back).group, "waiting");
  assert.equal(row(back, bad).running, true);
  assert.deepEqual(cells(row(bad, back), COLS).map((c) => c.label), ["Built", "Not seen", "Deployed", "Rolled back"]);
  // A hotfix has nowhere else to wait.
  const hotfix = change("hotfix", 5, {}, { envs: [], stages: [undone({ env: "prod" })] });
  assert.equal(row(hotfix, back).group, "waiting");
  assert.equal(row({ ...bad, replaced: ["prod"] }).group, "replaced");
  // On the way there, it isn't about to go on.
  const early = change("early", 5, {}, {
    envs: ["dev"], stages: [{ env: "dev", status: "succeeded", ts: at(6) }, undone({ env: "staging" })],
  });
  assert.deepEqual(cells(row(early), COLS).map((c) => c.label), ["Built", "Deployed", "Rolled back", ""]);
});

test("without a target every change is in one list", () => {
  assert.deepEqual(classify([change("a", 1, {})], [], undefined).map((r) => r.group), ["all"]);
});

test("cells name trouble, gaps and the next stop", () => {
  const states = (c: Change) => cells(classify([c], COLS, "prod")[0], COLS).map((x) => x.label);
  assert.deepEqual(states(change("a", 1, { dev: "succeeded" })), ["Built", "Deployed", "Waiting", ""]);
  assert.deepEqual(states(change("a", 1, { dev: "succeeded", staging: "started" })), ["Built", "Deployed", "Deploying", ""]);
  assert.deepEqual(states(change("a", 1, { dev: "succeeded", staging: "failed" })), ["Built", "Deployed", "Deploy failed", ""]);
  assert.deepEqual(states(change("a", 1, { dev: "succeeded", prod: "succeeded" })), ["Built", "Deployed", "Not seen", "Deployed"]);
  assert.deepEqual(states(change("a", 1, {}, { build: { status: "failed", ts: at(1) } })), ["Build failed", "", "", ""]);
});

test("a stop is as old as the change is there, however often it was deployed since", () => {
  const stage = { env: "dev", ts: at(9), arrived: at(2) };
  const ts = (status: string) => cells(classify([change("a", 1, {}, { stages: [{ ...stage, status }] })], COLS, "prod")[0], COLS)[1].ts;
  assert.equal(ts("succeeded"), at(2));
  assert.equal(ts("failed"), at(9));
});

test("changes to the same services are one entry, where the first of them was", () => {
  const list = [
    change("a3", 9, { dev: "succeeded" }), change("w1", 8, { dev: "succeeded" }, { services: ["web"] }),
    change("a2", 7, { dev: "succeeded" }), change("both", 6, { dev: "succeeded" }, { services: ["web", "api"] }),
    change("n1", 5, {}, { services: [] }), change("n2", 4, {}, { services: [] }), change("same", 3, {}, { services: ["api", "web"] }),
  ];
  assert.deepEqual(
    byServices(classify(list, COLS)).map((e) => e.map((r) => r.change.sha)),
    [["a3", "a2"], ["w1"], ["both", "same"], ["n1"], ["n2"]],
  );
});

test("the title counts only what is waiting", () => {
  const row = (group: string) => ({ group }) as ReturnType<typeof classify>[number];
  assert.equal(boardTitle([row("waiting"), row("waiting"), row("replaced")], "prod"), "2 changes are waiting for prod");
  assert.equal(boardTitle([row("waiting")], "prod"), "1 change is waiting for prod");
  assert.equal(boardTitle([row("reached")], "prod"), "Nothing is waiting for prod");
  assert.equal(boardTitle([], "prod"), "Changes");
  assert.equal(boardTitle([row("all")], undefined), "Changes");
});

test("an empty board says what is missing", () => {
  assert.match(emptyBoard(0), /^No changes in this time range\. They appear here once a build or a push arrives\.$/);
  assert.match(emptyBoard(undefined), /^No changes in this time range/);
  assert.match(emptyBoard(1), /^1 deploy arrived, but wtc doesn’t know the change behind it\./);
  assert.match(emptyBoard(12), /^12 deploys arrived, but wtc doesn’t know the changes behind them\./);
});

test("every filter applies, and a failed deploy counts as having touched its env", () => {
  const c = change("abcdef1", 1, { dev: "succeeded", prod: "failed" }, { owners: ["core"], clusters: ["eu"], title: "Fix checkout" });
  const f = { env: "", cluster: "", service: "", owner: "", repo: "", q: "" };
  assert.equal(matchesScope(c, f), true);
  for (const ok of [{ env: "prod" }, { env: "qa,dev" }, { cluster: "eu" }, { service: "api" }, { owner: "core" }, { repo: "acme/api" }, { q: "CHECKOUT" }, { q: "abcd" }, { q: "alice" }])
    assert.equal(matchesScope(c, { ...f, ...ok }), true, JSON.stringify(ok));
  for (const no of [{ env: "staging" }, { cluster: "us" }, { service: "web" }, { owner: "x" }, { repo: "acme/web" }, { q: "zzz" }])
    assert.equal(matchesScope(c, { ...f, ...no }), false, JSON.stringify(no));
});

test("an old change deployed recently doesn't count as newer when its build is out of range", () => {
  // Built before the window, so all the board sees is a late prod deploy.
  const old = change("old", 9, { prod: "succeeded" }, { build: undefined });
  assert.equal(groups([old, change("fresh", 5, { dev: "succeeded" })]).fresh, "waiting");
});

test("a failure the change got past no longer stops it", () => {
  assert.equal(groups([change("a", 1, { dev: "failed", staging: "succeeded", prod: "succeeded" })]).a, "reached");
  assert.equal(groups([change("a", 1, { dev: "failed", staging: "succeeded" })]).a, "waiting");
  assert.equal(groups([change("a", 1, { prod: "succeeded", tools: "failed" })], [...COLS, "tools"]).a, "reached");
  assert.equal(groups([change("a", 1, { tools: "failed" })], [...COLS, "tools"]).a, "stopped");
});

test("a failed preview says nothing about the way to prod", () => {
  assert.equal(groups([change("a", 1, { "pr-7": "failed", dev: "succeeded", prod: "succeeded" })]).a, "reached");
  assert.equal(groups([change("a", 1, { "pr-7": "failed" })]).a, "undeployed");
});

test("a change that failed on the way is replaced in prod", () => {
  assert.equal(groups([change("bad", 1, { dev: "succeeded", staging: "failed" }, { replaced: ["prod"] })]).bad, "replaced");
});

test("all changes that came to prod last are running there", () => {
  const came = (h: number) => ({ stages: [{ env: "prod", status: "succeeded", ts: at(h) }], envs: ["prod"] });
  const rows = classify([change("a", 3, {}, came(9)), change("b", 2, {}, came(9)), change("c", 1, {}, came(8))], COLS, "prod");
  assert.deepEqual(rows.filter((r) => r.running).map((r) => r.change.sha), ["a", "b"]);
});

test("a failed workflow doesn't stop a change that was deployed anyway", () => {
  const build = { status: "failed", ts: at(30) };
  assert.equal(groups([change("live", 1, { dev: "succeeded", prod: "succeeded" }, { build })]).live, "reached");
  assert.equal(groups([change("next", 1, { dev: "succeeded" }, { build })]).next, "waiting");
});

test("filtering on the target keeps what waits for it", () => {
  const f = { env: "prod", cluster: "", service: "", owner: "", repo: "", q: "" };
  const c = change("a", 1, { dev: "succeeded" });
  assert.equal(matchesScope(c, f), false);
  assert.equal(matchesScope(c, f, "prod"), true);
});

test("filtering on a cluster keeps a deploy that failed there", () => {
  const f = { env: "", cluster: "us", service: "", owner: "", repo: "", q: "" };
  const c = change("a", 1, {}, { clusters: ["eu"], stages: [{ env: "prod", status: "failed", clusters: ["eu", "us"] }] });
  assert.equal(matchesScope(c, f), true);
});

test("the title doesn't deny what the filters hide", () => {
  const row = (group: string) => ({ group }) as ReturnType<typeof classify>[number];
  assert.equal(boardTitle([row("reached")], "prod", 3), "No matching change is waiting for prod");
  assert.equal(boardTitle([row("reached")], "prod", 0), "Nothing is waiting for prod");
});

test("a change is found by its sha, an image tag or the manifest commit that shipped it", () => {
  const a = change("abcdef1234567890", 1, {}, { refs: ["abcdef1234567890", "feed00112233"] });
  const b = change("bbbbbbb234567890", 1, {}, { refs: ["bbbbbbb234567890"] });
  for (const ref of ["abcdef1", "ABCDEF1234567890aa", "feed0011", "ghcr.io/acme/api:1.2.3-abcdef1"])
    assert.equal(findChange([b, a], ref)?.sha, a.sha, ref);
  for (const ref of ["abc", "1234567", "ghcr.io/acme/api:latest", "sha256:" + "abcdef12".repeat(8)])
    assert.equal(findChange([b, a], ref), undefined, ref);
});

test("an event links to the commit in its image tag, else to its ref", () => {
  assert.equal(changeRef({ ref: "feed0011", artifact: "ghcr.io/acme/api:sha-abcdef1" }), "abcdef1");
  assert.equal(changeRef({ ref: "feed0011", artifact: "chart-20261224" }), "feed0011");
  assert.equal(changeRef({ ref: "feed0011" }), "feed0011");
  assert.equal(changeRef({ ref: "feed0011", deployed: { version: "103-abcdef1" } }), "abcdef1");
  assert.equal(changeRef({ ref: "feed0011", deployed: { version: "1.4.0" } }), "feed0011");
  assert.equal(changeRef({ ref: "feed0011", artifact: "acme/api:1.4.0", deployed: { version: "1.4.0", ref: "abcdef1" } }), "abcdef1");
  assert.equal(changeRef({}), undefined);
});

test("the author opened the pull request, else pushed the commit, else started the build", () => {
  const sha = "a1b2c3d4".padEnd(40, "0");
  const build = { kind: "build", ref: sha, actor: "dave" };
  const push = { kind: "push", ref: sha, actor: "erin" };
  const merge = { kind: "merge", ref: sha, actor: "bob" };
  const promotion = { kind: "merge", ref: "f".repeat(40), actor: "carol" };
  assert.equal(authorOf(sha, [build, promotion, push, merge]), "bob");
  assert.equal(authorOf(sha, [build, promotion, push]), "erin");
  assert.equal(authorOf("a1b2c3d", [promotion, build]), "dave");
  assert.equal(authorOf(sha, [promotion]), undefined);
});

test("a deploy is by who ran it, else by who asked for it in that env", () => {
  const change = { env: "", actor: "alice" };
  const promotion = { env: "prod", actor: "bob" };
  assert.equal(broughtBy("prod", { actor: "carol" }, promotion), "carol");
  assert.equal(broughtBy("prod", { actor: "" }, promotion), "bob");
  assert.equal(broughtBy("prod", { actor: "flux-bot" }, { env: "staging", places: [{ env: "staging" }, { env: "prod" }], actor: "bob" }), "bob");
  // Whoever wrote the change didn't ask for what automation does with it.
  assert.equal(broughtBy("dev", { actor: "" }, change), undefined);
  assert.equal(broughtBy("dev", { actor: "" }, { env: "dev", actor: "fluxcdbot" }), undefined);
  assert.equal(broughtBy("dev", undefined, undefined), undefined);
});
