import { test } from "node:test";
import assert from "node:assert/strict";
import {
  type Cell,
  diffTitle,
  fullVersion,
  sameDeploy,
  isUnsure,
  nameLabel,
  migrationLabel,
  pendingTitle,
  splitRows,
  traceable,
  unchecked,
  versionLabel,
  versionSegments,
  whereRef,
} from "./versions.ts";

const c = (artifact: string, ts: string) => ({ artifact, ts });
const A = "ghcr.io/acme/api:sha-6dc6819";
const B = "ghcr.io/acme/api:sha-667ed69";
const envs = ["dev", "staging", "prod"];

test("labels show the short sha only when the tag has one", () => {
  assert.equal(versionLabel(c(A, "")), "6dc6819");
  assert.equal(versionLabel(c("ghcr.io/acme/api:1.4.0-6dc681905d6e", "")), "6dc6819");
  assert.equal(versionLabel(c("ghcr.io/acme/api:pr-501", "")), "pr-501");
  assert.equal(versionLabel(c("localhost:5000/api:v1.4.0", "")), "v1.4.0");
  assert.equal(versionLabel(c("podinfo@6.5.0", "")), "podinfo@6.5.0");
  assert.equal(versionLabel({ ref: "6dc681905d6e18ca", ts: "" }), "6dc6819");
});

test("joins neighbours on the same version and marks the older one behind", () => {
  const s = versionSegments(envs, {
    dev: c(A, "2026-12-23T19:18:00Z"),
    staging: c(A, "2026-12-23T23:10:00Z"),
    prod: c(B, "2026-12-23T15:10:00Z"),
  });
  assert.deepEqual(s.map((x) => [x.envs, x.behind]), [
    [["dev", "staging"], false],
    [["prod"], true],
  ]);
});

test("a missing env breaks the bar", () => {
  const s = versionSegments(envs, {
    dev: c(A, "2026-12-23T19:18:00Z"),
    prod: c(A, "2026-12-23T23:10:00Z"),
  });
  assert.deepEqual(s.map((x) => [x.envs, x.cells.length]), [
    [["dev"], 1],
    [["staging"], 0],
    [["prod"], 1],
  ]);
});

test("the title reports only what is behind in the last env", () => {
  const behind = {
    cells: { dev: c(A, "2026-12-23T19:18:00Z"), prod: c(B, "2026-12-23T15:10:00Z") },
  };
  const same = {
    cells: { dev: c(A, "2026-12-23T19:18:00Z"), prod: c(A, "2026-12-23T23:10:00Z") },
  };
  const two = ["dev", "prod"];
  assert.equal(diffTitle(two, [behind, same]), "1 service is behind in prod");
  assert.equal(diffTitle(two, [behind, behind]), "2 services are behind in prod");
  assert.equal(diffTitle(two, [same]), "Every service matches");
  assert.equal(diffTitle(["prod"], [same]), "Diff");
  assert.equal(diffTitle([], []), "Diff");
});

test("services that differ come first, those behind in the last env before the others", () => {
  const old = "2026-12-23T15:10:00Z";
  const recent = "2026-12-23T19:18:00Z";
  const row = (name: string, dev: string, staging: string, prod?: string) => ({
    name,
    cells: { dev: c(dev, recent), staging: c(staging, old), ...(prod ? { prod: c(prod, old) } : {}) },
  });
  const rows = [row("a", A, A, A), row("b", A, B, A), row("c", A, A, B), row("d", A, A), row("e", A, B, B)];
  const { different, same } = splitRows(envs, rows);
  assert.deepEqual(different.map((r) => r.name), ["c", "e", "b", "d"]);
  assert.deepEqual(same.map((r) => r.name), ["a"]);
});

test("a run of digits is a date or build number, not a sha", () => {
  assert.equal(versionLabel(c("ghcr.io/acme/api:main-a1b2c3d-1700000000", "")), "a1b2c3d");
  assert.equal(versionLabel(c("ghcr.io/acme/api:v1.4.0-20241105", "")), "v1.4.0-20241105");
  assert.equal(versionLabel(c("ghcr.io/acme/api:20241105", "")), "20241105");
  assert.equal(versionLabel(c("ghcr.io/acme/api:sha-1234567", "")), "1234567");
});

test("promoting an older version to prod leaves prod behind, not dev", () => {
  const cells = { dev: c(A, "2026-12-23T10:00:00Z"), prod: c(B, "2026-12-23T11:00:00Z") };
  const two = ["dev", "prod"];
  assert.deepEqual(versionSegments(two, cells).map((x) => x.behind), [false, true]);
  assert.equal(diffTitle(two, [{ cells }]), "1 service is behind in prod");
});

test("an env outside the promotion order is behind only when its deploy is older", () => {
  const at = (ts: string) =>
    versionSegments(["dev", "sandbox"], { dev: c(A, "2026-12-23T10:00:00Z"), sandbox: c(B, ts) })[1].behind;
  assert.equal(at("2026-12-23T09:00:00Z"), true);
  assert.equal(at("2026-12-23T11:00:00Z"), false);
});

test("the title is about prod even when other envs sort after it", () => {
  const cells = {
    dev: c(A, "2026-12-23T10:00:00Z"),
    prod: c(B, "2026-12-23T09:00:00Z"),
    tools: c(A, "2026-12-23T10:00:00Z"),
  };
  assert.equal(diffTitle(["dev", "prod", "tools"], [{ cells }]), "1 service is behind in prod");
});

test("says what a promotion ships", () => {
  const title = (...services: [total: number, complete: boolean, back: boolean][]) =>
    pendingTitle({ from: "staging", to: "prod", services: services.map(([total, complete, back]) => ({ total, complete, back })) });
  assert.equal(title(), "Promoting staging to prod ships nothing new");
  assert.equal(
    pendingTitle({ from: "staging", to: "prod", services: [], same_manifests: ["api"] }),
    "Promoting staging to prod ships nothing that wtc knows of",
  );
  assert.equal(
    pendingTitle({ from: "staging", to: "prod", services: [], same_manifests: [], same_chart: ["api"] }),
    "Promoting staging to prod ships nothing that wtc knows of",
  );
  assert.equal(title([1, true, false]), "Promoting staging to prod ships 1 change");
  assert.equal(title([2, true, false], [3, false, true]), "Promoting staging to prod ships at least 5 changes");
  assert.equal(title([0, false, false]), "Promoting staging to prod ships changes that aren’t known");
  assert.equal(title([2, true, true]), "Promoting staging to prod undoes 2 changes");
  const having = (...n: (number | undefined)[]) =>
    pendingTitle({ from: "staging", to: "prod", services: n.map((with_migrations) => ({ total: 2, complete: true, back: false, with_migrations })) });
  assert.equal(having(undefined), "Promoting staging to prod ships 2 changes");
  assert.equal(having(1, 0), "Promoting staging to prod ships 4 changes, 1 with a migration");
  assert.equal(having(1, 2), "Promoting staging to prod ships 4 changes, 3 with migrations");
});

test("migrations are named, or the first and last of several", () => {
  assert.equal(migrationLabel(["0042_orders"]), "Migration 0042_orders");
  assert.equal(migrationLabel(["0042_orders", "0043_users", "0044_index"]), "3 migrations, 0042_orders to 0044_index");
});

test("says when migrations can't be told", () => {
  assert.equal(unchecked([{ files_unknown: 0 }, {}]), "");
  assert.equal(unchecked([{ files_unknown: 1 }]), "The files of 1 change aren’t known, so migrations in them aren’t marked.");
  assert.equal(unchecked([{ files_unknown: 1 }, { files_unknown: 2 }]), "The files of 3 changes aren’t known, so migrations in them aren’t marked.");
});

const at = "2026-12-23T10:00:00Z";
const applied = (ref: string, tag?: string) => ({ ref, tag, basis: tag ? "image" : "manifests", ts: at });
const joined = (dev: object, prod: object) =>
  versionSegments(["dev", "prod"], { dev: { ts: at, ...dev }, prod: { ts: at, ...prod } }).length === 1;

test("compares images when the deploys only name a commit", () => {
  const [x, y] = ["6dc681905d6e18ca", "667ed6905d6e18ca"];
  assert.equal(joined(applied(x, "1.2"), applied(x, "1.1")), false);
  assert.equal(joined(applied(x, "1.2"), applied(y, "1.2")), true);
  assert.equal(joined(applied(x, "sha-6dc6819"), { artifact: A, basis: "image" }), true);
  assert.equal(joined(applied(x), applied(x)), true);
  assert.equal(joined(applied(x), applied(x, "1.2")), true);
  assert.equal(joined(applied(x), applied(y)), false);
  assert.equal(versionLabel(applied(x, "1.2")), "1.2");
  assert.equal(versionLabel(applied(x, "sha-667ed69")), "667ed69");
  assert.equal(versionLabel({ ...applied(x), deployed: { version: "103-d129238" } }), "d129238");
  assert.equal(versionLabel({ ...applied(x), deployed: { version: "1.4.0" } }), "1.4.0");
  assert.equal(versionLabel({ ...applied(x), artifact: "api@2.0.0", deployed: { version: "api@2.0.0, commit 3333333" } }), "api@2.0.0, commit 3333333");
  assert.equal(whereRef(applied(x, "sha-667ed69")), "667ed69");
  assert.equal(whereRef(applied(x, "1.2")), x);
});

test("labels a version that the server names", () => {
  assert.equal(nameLabel("ghcr.io/acme/api:sha-6dc6819"), "6dc6819");
  assert.equal(nameLabel("sha-6dc6819"), "6dc6819");
  assert.equal(nameLabel("cart@6.7.0"), "cart@6.7.0");
  assert.equal(nameLabel("6dc6819"), "6dc6819");
  assert.equal(nameLabel("6.7.0"), "6.7.0");
});

test("one commit or chart isn't proof of the same images", () => {
  const row = (basis: string) => ({ cells: { dev: { ref: "6dc6819", basis, ts: at }, prod: { ref: "6dc6819", basis, ts: at } } });
  const two = ["dev", "prod"];
  assert.equal(isUnsure(two, row("manifests")), true);
  assert.equal(isUnsure(two, row("chart")), true);
  assert.equal(isUnsure(two, row("image")), false);
  assert.equal(isUnsure(["dev"], row("manifests")), false);
  assert.equal(diffTitle(two, [row("image"), row("manifests")]), "No service is known to differ");
});

test("clusters of one environment that differ are a difference", () => {
  const clusters = [
    { cluster: "us", id: "2", version: B, ts: at },
    { cluster: "eu", id: "1", version: A, ts: at },
  ];
  const cells = { dev: c(B, at), prod: { ...c(B, at), clusters } };
  assert.deepEqual(versionSegments(["dev", "prod"], cells).map((s) => s.behind), [false, true]);
  assert.equal(splitRows(["dev", "prod"], [{ cells }]).different.length, 1);
  assert.equal(splitRows(["prod"], [{ cells }]).different.length, 1);
  assert.deepEqual(versionSegments(["prod", "tools"], { prod: cells.prod, tools: c(B, at) }).map((s) => s.behind), [false, false]);
});

test("a tag with a digest", () => {
  const cell = (tag: string) => ({ ref: "bbb2222", tag, basis: "image", ts: "2026-07-01T10:00:00Z" });
  assert.equal(versionLabel(cell("1.4.0@sha256:0a1b2c3d4e5f")), "1.4.0@sha256:0a1b2c3");
  assert.equal(versionLabel(cell("sha-abc1234@sha256:0a1b2c3d4e5f")), "abc1234");
  assert.equal(versionLabel(cell("sha256:0a1b2c3d4e5f")), "sha256:0a1b2c3");
  assert.equal(nameLabel("sha256:0a1b2c3d4e5f"), "sha256:0a1b2c3");
  assert.equal(nameLabel("sha-abc1234@sha256:0a1b2c3d4e5f"), "abc1234");
  const envs = (a: Cell, b: Cell) => versionSegments(["staging", "prod"], { staging: a, prod: b }).length;
  const full = (artifact: string) => ({ artifact, ts: "2026-07-01T10:00:00Z" });
  assert.equal(envs(cell("main@sha256:0a1b2c3d4e5f"), cell("main@sha256:ffffffffffff")), 2);
  assert.equal(envs(cell("1.4.0@sha256:0a1b2c3d4e5f"), full("ghcr.io/acme/api:1.4.0")), 1);
  assert.equal(envs(cell("main@sha256:0a1b2c3d4e5f"), full(`ghcr.io/acme/api:main@sha256:0a1b2c3d4e5f${"0".repeat(52)}`)), 1);
  assert.equal(envs(cell("sha256:0a1b2c3d4e5f"), cell("1.4.0")), 2);
});

test("manifests from an OCI registry whose commit isn't known", () => {
  const [x, y] = ["a".repeat(64), "b".repeat(64)];
  const cell = (artifact: string): Cell => ({ artifact, basis: "manifests", ts: at });
  const envs = (a: string, b: string) => versionSegments(["staging", "prod"], { staging: cell(a), prod: cell(b) }).length;
  assert.equal(envs(`api@latest@sha256:${x}`, `api@latest@sha256:${y}`), 2);
  assert.equal(envs(`api@staging@sha256:${x}`, `api@production@sha256:${x}`), 1);
  assert.equal(envs(`api-staging@sha256:${x}`, `api@production@sha256:${x}`), 1);
  assert.equal(sameDeploy(cell(`api@latest@sha256:${x}`), cell(`api@latest@sha256:${y}`)), false);
  assert.equal(versionLabel(cell(`api@latest@sha256:${x}`)), "api@latest@sha256:aaaaaaa");
  assert.equal(fullVersion([cell(`api@latest@sha256:${x}`)]), `Manifests api@latest@sha256:${x}. Its images aren’t known.`);
});

test("a Helm chart with its image tag", () => {
  const [x, y] = ["6dc681905d6e18ca", "667ed6905d6e18ca"];
  const release = (chart: string, ref?: string, tag?: string): Cell => ({ artifact: chart, ref, tag, basis: tag ? "image" : "chart", ts: at });
  assert.equal(versionLabel(release("api@2.0.0", x, "1.5.0")), "1.5.0");
  assert.equal(versionLabel(release("api@2.0.0", x, "sha-667ed69")), "667ed69");
  assert.equal(versionLabel(release("api@2.0.0", x)), "api@2.0.0");
  assert.equal(whereRef(release("api@2.0.0", x, "sha-667ed69")), "667ed69");
  assert.equal(whereRef(release("api@2.0.0", x)), x);
  assert.equal(traceable(release("api@2.0.0", x)), true);
  assert.equal(traceable(release("api@2.0.0")), false);

  assert.equal(joined(release("api@2.0.0", x, "1.5.0"), release("api@2.0.0", y, "1.4.0")), false);
  assert.equal(joined(release("api@2.0.0", x, "1.5.0"), release("api@2.0.0", y, "1.5.0")), true);
  assert.equal(joined(release("api@2.1.0", x, "1.5.0"), release("api@2.0.0", y, "1.5.0")), false);
  assert.equal(joined(release("api@2.0.0", x), release("api-prod@2.0.0", y)), true, "named after the release");
  assert.equal(joined(release("api@2.0.0", x), release("api@2.1.0", x)), false);
  assert.equal(joined(release("api@2.0.0", x, "1.5.0"), release("api@2.0.0")), false, "only one image is known");
  assert.equal(joined(release("api@2.0.0", x, "sha-6dc6819"), { artifact: A, basis: "image" }), true);

  // A chart from git has a commit behind its version, which changes with every push.
  const fromGit = (commit: string, tag?: string) => ({ ...release(`api@2.0.0+${commit}`, commit, tag), chart: "2.0.0" });
  assert.equal(joined(fromGit("448665d2d977", "1.5.0"), fromGit("79291ed929cb", "1.5.0")), true);
  assert.equal(joined(fromGit("448665d2d977"), fromGit("79291ed929cb")), false, "nothing else is known");
  assert.equal(joined(fromGit("448665d2d977"), fromGit("448665d2d977")), true);
  assert.equal(fullVersion([fromGit("448665d2d977")]), "api@2.0.0+448665d2d977. Its images aren’t known.");
  assert.equal(fullVersion([fromGit("448665d2d977", "1.5.0")]), "1.5.0 with chart api@2.0.0+448665d2d977");

  assert.equal(fullVersion([release("api@2.0.0", x, "1.5.0")]), `1.5.0 with chart api@2.0.0, applied from commit ${x}`);
  assert.equal(fullVersion([applied(x, "1.5.0")]), `1.5.0, applied from commit ${x}`);
  assert.equal(fullVersion([release("api@2.0.0", x)]), `api@2.0.0, applied from commit ${x}. Its images aren’t known.`);
  assert.equal(fullVersion([release("api@2.0.0")]), "api@2.0.0. Its images aren’t known.");
  assert.equal(fullVersion([release("api@2.0.0", x), release("api@2.0.0", y)]), "api@2.0.0. Its images aren’t known, so they can differ.");
  assert.equal(fullVersion([applied(x), applied(x)]), `Commit ${x}. Its images aren’t known, so they can differ.`);
  assert.equal(fullVersion([c(A, at)]), A);
  assert.equal(fullVersion([{ ts: at }]), "No version reported");
});

test("the chart is named when it is all that differs", () => {
  const release = (chart: string, tag: string): Cell => ({ artifact: chart, ref: "6dc6819", tag, basis: "image", ts: at });
  const charts = (...cells: Cell[]) =>
    versionSegments(envs, Object.fromEntries(cells.map((cell, i) => [envs[i], cell]))).filter((s) => s.cells.length > 0).map((s) => s.chart);
  assert.deepEqual(charts(release("api@2.1.0", "1.5.0"), release("api@2.0.0", "1.5.0")), ["2.1.0", "2.0.0"]);
  assert.deepEqual(charts(release("api@2.1.0", "1.5.0"), release("api@2.1.0", "1.4.0")), [undefined, undefined]);
  assert.deepEqual(charts(release("api@2.1.0", "1.6.0"), release("api@2.1.0", "1.5.0"), release("api@2.0.0", "1.5.0")), [undefined, "2.1.0", "2.0.0"]);
});

test("other commits with nothing in between for either environment are the same manifests", () => {
  const m = (ref: string, manifests: string) => ({ ref, manifests, basis: "manifests", ts: "2026-12-23T19:18:00Z" });
  const [a, b] = ["a".repeat(40), "b".repeat(40)];
  const s = versionSegments(envs, { dev: m(b, b), staging: m(b, a), prod: m(a, a) });
  assert.deepEqual(s.map((x) => x.envs), [["dev"], ["staging", "prod"]]);
  assert.equal(
    fullVersion(s[1].cells),
    `Commits ${b} and ${a}. Nothing in the manifests is known to differ. The images aren’t known, so they can.`,
  );
});
