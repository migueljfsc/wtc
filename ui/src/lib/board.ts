// The board's rules: which changes wait, which are live, which don't matter any
// more. No "@/" imports: Node's test runner loads this file directly.
import { step, type StepState } from "./steps.ts";

export interface Stage {
  env?: string;
  status: string;
  ts?: string;
  url?: string;
}

/** The parts of an API changeset the board reads. */
export interface Change {
  sha: string;
  title: string;
  services: string[];
  owners: string[];
  repos: string[];
  actors: string[];
  clusters: string[];
  envs: string[]; // envs with a succeeded deploy
  first_ts: string;
  last_ts: string;
  build?: Stage;
  stages?: Stage[]; // absent on servers up to v0.34.0
}

export type Group = "waiting" | "reached" | "stopped" | "undeployed" | "replaced" | "all";

export interface Row<C extends Change = Change> {
  change: C;
  group: Group;
  /** Is this what runs in the target env now? */
  running: boolean;
}

const broken = (stage?: Stage) => stage?.status === "failed" || stage?.status === "degraded";

export function stagesOf(change: Change): Stage[] {
  return change.stages ?? change.envs.map((env) => ({ env, status: "succeeded" }));
}

/**
 * Was `a` made after `b`? A change without a build was built before the time
 * range began, however recent its deploys are, so it is the older one.
 */
function isNewer(a: Change, b: Change): boolean {
  if (!!a.build !== !!b.build) return !!a.build;
  return Date.parse(a.first_ts) > Date.parse(b.first_ts);
}

/** Sorts every change into its group. `columns` are lasting envs in promotion order. */
export function classify<C extends Change>(changes: C[], columns: string[], target?: string): Row<C>[] {
  if (!target) return changes.map((change) => ({ change, group: "all", running: false }));

  const byService = new Map<string, C[]>();
  for (const c of changes) for (const s of c.services) byService.set(s, [...(byService.get(s) ?? []), c]);

  /** For each of its services, has a newer change got past the same point? */
  const overtaken = (c: C, passed: (other: C) => boolean) =>
    c.services.length > 0 &&
    c.services.every((s) => byService.get(s)!.some((o) => o !== c && isNewer(o, c) && passed(o)));

  const reached = (c: C) => c.envs.includes(target);
  const targetTime = (c: C) => Date.parse(stagesOf(c).find((s) => s.env === target)?.ts ?? c.last_ts);
  const runs = (c: C) =>
    reached(c) &&
    (c.services.length === 0 ||
      c.services.some((s) => byService.get(s)!.every((o) => o === c || !reached(o) || targetTime(o) < targetTime(c))));
  const earlier = columns.slice(0, columns.indexOf(target));

  const groupOf = (c: C): Group => {
    const stuckIn = stagesOf(c).filter(broken).map((s) => s.env!);
    if (stuckIn.length > 0 || broken(c.build)) {
      const passed = (o: C) =>
        stuckIn.length > 0
          ? stuckIn.every((env) => o.envs.includes(env))
          : o.envs.length > 0 || o.build?.status === "succeeded";
      if (!overtaken(c, passed)) return "stopped";
      return reached(c) ? "reached" : "replaced";
    }
    if (reached(c)) return "reached";
    if (overtaken(c, reached)) return "replaced";
    return earlier.some((env) => c.envs.includes(env)) ? "waiting" : "undeployed";
  };

  return changes.map((change) => ({ change, group: groupOf(change), running: runs(change) }));
}

export interface Cell {
  /** "" is an empty slot: not there, and nothing to say about it. */
  state: StepState | "waiting" | "unseen" | "";
  label: string;
  ts?: string;
}

/** The row's stops: the build, then one per column. */
export function cells(row: Row, columns: string[]): Cell[] {
  const stages = stagesOf(row.change);
  const stops = [
    { kind: "build" as const, stage: row.change.build },
    ...columns.map((env) => ({ kind: "deploy" as const, stage: stages.find((s) => s.env === env) })),
  ];
  const furthest = stops.map((s) => !!s.stage).lastIndexOf(true);
  const inOrder = stops[furthest]?.stage?.status === "succeeded";
  return stops.map(({ kind, stage }, i) => {
    if (stage) return { ...step(kind, stage.status), ts: stage.ts };
    if (i < furthest) return { state: "unseen", label: "Not seen" };
    if (i === furthest + 1 && row.group === "waiting" && inOrder) return { state: "waiting", label: "Waiting" };
    return { state: "", label: "" };
  });
}

/** States the finding, or falls back to the page name when there is none. */
export function boardTitle(rows: Pick<Row, "group">[], target?: string): string {
  if (!target || rows.length === 0) return "Changes";
  const n = rows.filter((r) => r.group === "waiting").length;
  if (n === 0) return `Nothing is waiting for ${target}`;
  return `${n} ${n === 1 ? "change is" : "changes are"} waiting for ${target}`;
}

export interface Filters {
  env: string;
  cluster: string;
  service: string;
  owner: string;
  repo: string;
  q: string;
}

/** Does a change match the filter bar? Facets are comma-joined "any of" lists. */
export function matchesScope(c: Change, f: Filters): boolean {
  const any = (want: string, have: string[]) => !want || want.split(",").some((w) => have.includes(w));
  const q = f.q.trim().toLowerCase();
  return (
    any(f.env, [...c.envs, ...stagesOf(c).map((s) => s.env!)]) &&
    any(f.cluster, c.clusters) &&
    any(f.service, c.services) &&
    any(f.owner, c.owners) &&
    any(f.repo, c.repos) &&
    [c.sha, c.title, ...c.services, ...c.actors, ...c.repos].some((text) => text.toLowerCase().includes(q))
  );
}

/** The people behind a change; automation only when nobody else is listed. */
export function people(actors: string[]): string {
  const humans = actors.filter((a) => !/bot(\])?$/i.test(a));
  return (humans.length > 0 ? humans : actors).join(", ");
}

/** Links may carry a shorter or longer form of the same sha. */
export function isSameSha(a: string, b: string): boolean {
  const [x, y] = [a.toLowerCase(), b.toLowerCase()];
  return Math.min(x.length, y.length) >= 7 && (x.startsWith(y) || y.startsWith(x));
}
