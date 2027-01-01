// The board's rules: which changes wait, which are live, which don't matter any
// more. No "@/" imports: Node's test runner loads this file directly.
import { isPreview } from "./envOrder.ts";
import { envsOf } from "./places.ts";
import { step, type StepState } from "./steps.ts";

export interface Stage {
  env?: string;
  status: string;
  ts?: string; // of the latest deploy
  arrived?: string; // when it first got there, if that is known
  rolled_back?: string; // when an earlier version took its place
  url?: string;
  clusters?: string[]; // every cluster tried, failed ones included
}

/** The parts of an API changeset the board reads. */
export interface Change {
  sha: string;
  title: string;
  author: string;
  services: string[];
  owners: string[];
  repos: string[];
  refs?: string[]; // its sha and the manifest commits that shipped it
  actors: string[];
  clusters: string[];
  envs: string[]; // envs with a succeeded deploy that wasn't rolled back
  first_ts: string;
  last_ts: string;
  build?: Stage;
  stages: Stage[];
  unchanged?: string[]; // envs that have it, where it changed nothing
  only_for?: string[]; // the envs that all of its files belong to
  replaced?: string[]; // envs that run a newer version, which may have it
}

export type Group = "waiting" | "absent" | "reached" | "stopped" | "elsewhere" | "undeployed" | "replaced" | "all";

export interface Row<C extends Change = Change> {
  change: C;
  group: Group;
  /** Is this what runs in the target env now? */
  running: boolean;
}

const notFor = (c: Change, env: string) => !!c.only_for?.length && !c.only_for.includes(env);

const broken = (stage?: Stage) => stage?.status === "failed" || stage?.status === "degraded";

/**
 * Was `a` made after `b`? A change without a build was built before the time
 * range began, however recent its deploys are, so it is the older one.
 */
function isNewer(a: Change, b: Change): boolean {
  if (!!a.build !== !!b.build) return !!a.build;
  return Date.parse(a.first_ts) > Date.parse(b.first_ts);
}

/**
 * Sorts every change into its group. `columns` are lasting envs in promotion order, `absent`
 * the services that the target doesn’t have.
 */
export function classify<C extends Change>(changes: C[], columns: string[], target?: string, absent: string[] = []): Row<C>[] {
  if (!target) return changes.map((change) => ({ change, group: "all", running: false }));

  const byService = new Map<string, C[]>();
  for (const c of changes) for (const s of c.services) byService.set(s, [...(byService.get(s) ?? []), c]);

  /** For each of its services, was something newer built or deployed? */
  const rebuilt = (c: C) =>
    c.services.length > 0 &&
    c.services.every((s) => byService.get(s)!.some((o) => o !== c && isNewer(o, c) && (o.envs.length > 0 || o.build?.status === "succeeded")));

  const reached = (c: C) => c.envs.includes(target);
  const replacedIn = (c: C, env: string) => !!c.replaced?.includes(env);
  const targetTime = (c: C) => Date.parse(c.stages.find((s) => s.env === target)?.ts ?? c.last_ts);
  const runs = (c: C) =>
    reached(c) &&
    (c.services.length === 0 ||
      c.services.some((s) => byService.get(s)!.every((o) => o === c || !reached(o) || targetTime(o) <= targetTime(c))));
  const earlier = columns.slice(0, columns.indexOf(target));
  /** Position on the way to the target; envs beside the way come first. */
  const place = (s: Stage) => [...earlier, target].indexOf(s.env!);

  /** The envs a change is stuck in. Previews don't count, nor failures it got past. */
  const stuckIn = (c: C): string[] => {
    const stages = c.stages.filter((s) => !isPreview(s.env!));
    const got = Math.max(-1, ...stages.filter((s) => s.status === "succeeded" && !s.rolled_back).map(place));
    return stages.filter((s) => broken(s) && place(s) >= got).map((s) => s.env!);
  };

  const groupOf = (c: C): Group => {
    const stuck = stuckIn(c);
    // A failed workflow run can't be what holds back a change that got deployed.
    if (stuck.length > 0 || (broken(c.build) && c.envs.length === 0)) {
      const passed = replacedIn(c, target) || (stuck.length > 0 ? stuck.every((env) => replacedIn(c, env)) : rebuilt(c));
      if (!passed) return "stopped";
      return reached(c) ? "reached" : "replaced";
    }
    if (reached(c)) return "reached";
    if (c.envs.length > 0 && notFor(c, target)) return "elsewhere";
    // It ships no image, or its image is there: there is nothing left to do.
    if (c.envs.length > 0 && c.unchanged?.includes(target)) return "reached";
    if (replacedIn(c, target)) return "replaced";
    const undone = c.stages.some((s) => s.env === target && s.rolled_back);
    if (!undone && !earlier.some((env) => c.envs.includes(env))) return c.envs.some((env) => !isPreview(env)) ? "elsewhere" : "undeployed";
    return c.services.length > 0 && c.services.every((s) => absent.includes(s)) ? "absent" : "waiting";
  };

  return changes.map((change) => ({ change, group: groupOf(change), running: runs(change) }));
}

/** Puts changes to the same services together, where the first of them is. */
export function byServices<R extends Row>(rows: R[]): R[][] {
  const entries = new Map<string, R[]>();
  for (const row of rows) {
    const { services, sha } = row.change;
    const key = services.length > 0 ? [...services].sort().join("\n") : sha;
    entries.set(key, [...(entries.get(key) ?? []), row]);
  }
  return [...entries.values()];
}

export interface Cell {
  /** "" is an empty slot: not there, and nothing to say about it. */
  state: StepState | "waiting" | "unseen" | "unchanged" | "undone" | "";
  label: string;
  ts?: string;
}

/** The row's stops: the build, then one per column. */
export function cells(row: Row, columns: string[]): Cell[] {
  const stages = row.change.stages;
  const stops = [
    { kind: "build" as const, stage: row.change.build, unchanged: false },
    ...columns.map((env) => ({
      kind: "deploy" as const,
      stage: stages.find((s) => s.env === env),
      unchanged: row.change.unchanged?.includes(env) || notFor(row.change, env),
    })),
  ];
  const furthest = stops.map((s) => !!s.stage).lastIndexOf(true);
  const last = stops[furthest]?.stage;
  const inOrder = last?.status === "succeeded" && !last.rolled_back;
  return stops.map(({ kind, stage, unchanged }, i) => {
    if (stage?.rolled_back) return { state: "undone", label: "Rolled back" };
    if (stage) return { ...step(kind, stage.status), ts: (stage.status === "succeeded" && stage.arrived) || stage.ts };
    if (unchanged) return { state: "unchanged", label: "No change" };
    if (i < furthest) return { state: "unseen", label: "Not seen" };
    if (i === furthest + 1 && row.group === "waiting" && inOrder) return { state: "waiting", label: "Waiting" };
    return { state: "", label: "" };
  });
}

/**
 * States the finding, or falls back to the page name when there is none.
 * `hidden` is how many waiting changes the filters leave out.
 */
export function boardTitle(rows: Pick<Row, "group">[], target?: string, hidden = 0): string {
  if (!target || rows.length === 0) return "Changes";
  const count = (group: Group) => rows.filter((r) => r.group === group).length;
  const [n, fresh] = [count("waiting"), count("absent")];
  if (n === 0 && fresh > 0) return `${fresh} ${fresh === 1 ? "change" : "changes"} to services that ${target} doesn’t have`;
  if (n === 0) return `${hidden > 0 ? "No matching change" : "Nothing"} is waiting for ${target}`;
  return `${n} ${n === 1 ? "change is" : "changes are"} waiting for ${target}`;
}

/** Why there is nothing on the board. A GitOps tool alone names no commit of an app. */
export function emptyBoard(deploys = 0): string {
  if (deploys === 0) return "No changes in this time range. They appear here once a build or a push arrives.";
  const [arrived, behind] = deploys === 1 ? ["1 deploy", "the change behind it"] : [`${deploys} deploys`, "the changes behind them"];
  return `${arrived} arrived, but wtc doesn’t know ${behind}. Connect GitHub or GitLab for the repos that they come from.`;
}

export interface Filters {
  env: string;
  cluster: string;
  service: string;
  owner: string;
  repo: string;
  q: string;
}

/**
 * Does a change match the filter bar? Facets are comma-joined "any of" lists.
 * A change also matches the env it is waiting for.
 */
export function matchesScope(c: Change, f: Filters, waitingFor?: string): boolean {
  const any = (want: string, have: string[]) => !want || want.split(",").some((w) => have.includes(w));
  const q = f.q.trim().toLowerCase();
  return (
    any(f.env, [...c.envs, ...c.stages.map((s) => s.env!), ...(waitingFor ? [waitingFor] : [])]) &&
    any(f.cluster, [...c.clusters, ...c.stages.flatMap((s) => s.clusters ?? [])]) &&
    any(f.service, c.services) &&
    any(f.owner, c.owners) &&
    any(f.repo, c.repos) &&
    [c.sha, c.title, ...c.services, ...c.actors, ...c.repos].some((text) => text.toLowerCase().includes(q))
  );
}

export const isBot = (actor: string) => /bot(\])?$/i.test(actor);

interface Actor {
  kind?: string;
  ref?: string;
  env?: string;
  places?: { env?: string }[];
  actor?: string;
}

/** Who wrote a change that isn't on the board, from the events that are about its commit. */
export function authorOf(sha: string, events: Actor[]): string | undefined {
  const about = events.filter((e) => e.actor && e.ref && isSameSha(e.ref, sha));
  return ["merge", "push", "build"].map((kind) => about.find((e) => e.kind === kind)?.actor).find(Boolean);
}

/**
 * Who brought a change to an environment: whoever ran the deploy or, when automation did,
 * whoever asked for it there. Undefined when nobody did.
 */
export function broughtBy(env: string, deploy?: Actor | null, intent?: Actor | null): string | undefined {
  const asked = intent && envsOf(intent).includes(env) ? intent.actor : undefined;
  return [deploy?.actor, asked].find((actor) => actor && !isBot(actor));
}

/** Links may carry a shorter or longer form of the same sha. */
export function isSameSha(a: string, b: string): boolean {
  const [x, y] = [a.toLowerCase(), b.toLowerCase()];
  return Math.min(x.length, y.length) >= 7 && (x.startsWith(y) || y.startsWith(x));
}

/** The commit an image tag ends in. All digits is a date or a version instead. */
function shaIn(artifact: string): string | undefined {
  const sha = /(?:^|[^0-9a-f])([0-9a-f]{7,40})$/i.exec(artifact)?.[1];
  return sha && /[a-f]/i.test(sha) ? sha : undefined;
}

/**
 * What to open for an event. A deploy's ref can be the manifest commit that
 * bumped the image, so the commit in the image tag is the better answer, and what the
 * server found out about it is the best.
 */
export function changeRef(e: { ref?: string; artifact?: string; deployed?: { version: string; ref?: string } }): string | undefined {
  return e.deployed?.ref ?? shaIn(e.artifact ?? "") ?? shaIn(e.deployed?.version ?? "") ?? (e.ref || undefined);
}

/** The change a sha, image tag or manifest commit belongs to. */
export function findChange<C extends Change>(changes: C[], ref: string): C | undefined {
  const sha = shaIn(ref) ?? ref;
  return changes.find((c) => isSameSha(c.sha, sha)) ?? changes.find((c) => c.refs?.some((r) => isSameSha(r, sha)));
}
