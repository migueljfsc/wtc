// The timeline's rules: what ran where and when, and how to say it. No "@/"
// imports: Node's test runner loads this file directly.
import { changeRef, isSameSha } from "./board.ts";
import { targetEnv } from "./envOrder.ts";
import { eachServiceIn, envsOf, listed } from "./places.ts";
import { eventTone } from "./tone.ts";
import { sameDeploy, versionId, type Cell } from "./versions.ts";

const MINUTE = 60_000;
const HOUR = 60 * MINUTE;

/** The parts of an API event the timeline reads. */
export interface TimelineEvent {
  id: string;
  ts: string;
  kind: string;
  status: string;
  title: string;
  service?: string;
  env?: string;
  places?: { env?: string; cluster?: string; service?: string }[];
  cluster?: string;
  ref?: string;
  artifact?: string;
  actor?: string;
  /** The deploys that a merge or push led to, once it is everywhere it should be. */
  deploys?: string[];
  source?: string;
  duration_ms?: number | null;
  deployed?: { version: string; number?: string; title?: string };
}

const DEPLOYS = ["deploy", "rollback"];
/** What the lines are drawn from; builds and merges have no environment. */
export const LINE_KINDS = [...DEPLOYS, "removal", "config_change", "infra_change", "schema_change", "manual"];

/** What ran when wtc first heard of a Flux object: that is no deploy, and nobody knows since when. */
const wasThere = (e: TimelineEvent) => e.source === "flux" && e.title.endsWith(": already running");

const time = (e: { ts: string }) => Date.parse(e.ts);

// ── Titles ──────────────────────────────────────────────────────────────────

interface TitledChange {
  sha: string;
  refs?: string[];
  title: string;
  kinds?: string[];
}

/** "Build #7 success (main)" is what CI calls a run, not what changed. */
const RUN_TITLE = / #\d+ \w+( \(.*\))?$/;

/** Finds the commit title behind a deploy, if any event of the change had one. */
export function titleIndex(changes: TitledChange[]): (e: { ref?: string; artifact?: string }) => string | undefined {
  const bySha = new Map<string, { sha: string; title: string }[]>();
  for (const c of changes) {
    // Seen only as deploys, a change borrows the title of one of them.
    const named = c.kinds?.some((k) => k === "build" || k === "merge" || k === "push");
    if (!named || !c.title || RUN_TITLE.test(c.title)) continue;
    for (const sha of new Set([c.sha, ...(c.refs ?? [])])) {
      const key = sha.slice(0, 7).toLowerCase();
      bySha.set(key, [...(bySha.get(key) ?? []), { sha, title: c.title }]);
    }
  }
  return (e) => {
    const ref = changeRef(e);
    return ref && bySha.get(ref.slice(0, 7).toLowerCase())?.find((c) => isSameSha(c.sha, ref))?.title;
  };
}

/** The change behind a deploy: as the server names it, or by the title of its commit. */
export function whatItBrought(e: TimelineEvent, commitTitle: ReturnType<typeof titleIndex>): string | undefined {
  return DEPLOYS.includes(e.kind) ? e.deployed?.title || commitTitle(e) : undefined;
}

/** An event in words: for a deploy its change, unless Flux says how it came to it. */
export function titleOf(e: TimelineEvent, commitTitle: ReturnType<typeof titleIndex>): string {
  const says = e.source === "flux" && e.deployed && !e.deployed.title;
  return (!says && whatItBrought(e, commitTitle)) || e.title;
}

// ── Rows ────────────────────────────────────────────────────────────────────

/** One dot: a version reaching the environment, on one or several clusters. */
export interface Deploy<E extends TimelineEvent = TimelineEvent> {
  events: E[];
  at: number;
  failed: boolean;
  progress: boolean;
}

export interface AlertSpan<E extends TimelineEvent = TimelineEvent> {
  event: E;
  start: number;
  end: number;
  open: boolean;
}

export interface ServiceRow<E extends TimelineEvent = TimelineEvent> {
  /** Empty for alerts and changes that name no service. */
  service: string;
  deploys: Deploy<E>[];
  /** Config, infrastructure and manual changes, and removals. */
  others: E[];
  alerts: AlertSpan<E>[];
  /** What already ran when the period began. */
  before?: Cell;
  /** What runs at the end of it. */
  running?: Cell;
  /** Nothing does, because it was removed. */
  removed: boolean;
  clusters: string[];
  /** Did its clusters end up on different versions? */
  differs: boolean;
}

/** An alert is stored at its latest state, so a resolved one started earlier. */
export function alertSpan(alert: TimelineEvent, now: number): { start: number; end: number; open: boolean } {
  const open = eventTone("alert", alert.status) === "alert";
  const end = open ? Math.max(now, time(alert)) : time(alert);
  return { start: open ? time(alert) : end - (alert.duration_ms ?? 0), end, open };
}

function deploysOf<E extends TimelineEvent>(events: E[]): Deploy<E>[] {
  const out: Deploy<E>[] = [];
  for (const e of events) {
    const failed = eventTone(e.kind, e.status) === "failed";
    const progress = e.status === "started";
    const last = out[out.length - 1];
    const sameRollout =
      last &&
      last.failed === failed &&
      last.progress === progress &&
      !!versionId(e) &&
      last.events.every((o) => sameDeploy(o, e)) &&
      !!e.cluster &&
      last.events.every((o) => o.cluster && o.cluster !== e.cluster);
    if (sameRollout) last.events.push(e);
    else out.push({ events: [e], at: time(e), failed, progress });
  }
  return out;
}

/** What Flux or Argo CD deployed, by the title of the event: "HelmRelease apps/web". */
const objectOf = (title = "") => /^(?:HelmRelease|Kustomization|Application) \S+(?=: )/.exec(title)?.[0];

/**
 * Whether a removal ended what a deploy brought. A service can consist of several
 * objects. If one of the two names none, it means all of the service.
 */
function removes(removal: TimelineEvent, deploy: Cell & { cluster?: string }): boolean {
  if (removal.status !== "succeeded" || time(removal) < time(deploy)) return false;
  const clusters = (removal.places ?? [removal]).map((p) => p.cluster);
  if (deploy.cluster && !clusters.some((c) => !c || c === deploy.cluster)) return false;
  const [object, other] = [objectOf(removal.title), objectOf(deploy.title)];
  return !object || !other || object === other;
}

export function serviceRows<E extends TimelineEvent>({ events, alerts, before, env, from, to, now }: {
  events: E[];
  alerts: E[];
  before: { service: string; cells: Record<string, Cell> }[];
  env: string;
  from: number;
  to: number;
  now: number;
}): ServiceRow<E>[] {
  const groups = new Map<string, { events: E[]; alerts: AlertSpan<E>[]; before?: Cell }>();
  const group = (service = "") => {
    const g = groups.get(service) ?? { events: [], alerts: [] };
    groups.set(service, g);
    return g;
  };
  // Without the tag: the events on the line are named by their commit.
  for (const row of before) if (row.cells[env]) group(row.service).before = { ...row.cells[env], tag: undefined };
  for (const e of events) {
    if (!LINE_KINDS.includes(e.kind) || time(e) < from || time(e) > to) continue;
    for (const part of eachServiceIn(e, env)) group(part.service).events.push(part);
  }
  for (const event of alerts) {
    const span = alertSpan(event, now);
    // Some alerts name no environment: better shown than lost.
    if ((!event.env || event.env === env) && span.start <= to && span.end >= from) group(event.service).alerts.push({ event, ...span });
  }

  const rows = [...groups].map(([service, g]): ServiceRow<E> => {
    const inOrder = [...g.events].sort((a, b) => time(a) - time(b));
    const versions = inOrder.filter((e) => DEPLOYS.includes(e.kind));
    const deploys = versions.filter((e) => !wasThere(e));
    const removals = inOrder.filter((e) => e.kind === "removal");
    const stays = (d: Cell & { cluster?: string }) => !removals.some((r) => removes(r, d));
    const landed = versions.filter((e) => e.status === "succeeded" && stays(e));
    const running = landed[landed.length - 1] ?? (g.before && stays(g.before) ? g.before : undefined);
    // Who names no cluster, as with kubectl, can have changed any that is named.
    const perCluster = new Map<string, E>();
    for (const e of landed) {
      if (e.cluster) perCluster.delete("");
      else perCluster.clear();
      perCluster.set(e.cluster ?? "", e);
    }
    return {
      service,
      deploys: deploysOf(deploys),
      others: inOrder.filter((e) => !DEPLOYS.includes(e.kind)),
      alerts: g.alerts.sort((a, b) => a.start - b.start),
      before: g.before ?? versions.find(wasThere),
      running,
      removed: !running && removals.some((r) => r.status === "succeeded"),
      clusters: [...new Set(deploys.map((e) => e.cluster).filter((c): c is string => !!c))].sort(),
      differs: [...perCluster.values()].some((a, i, all) => all.slice(i + 1).some((b) => !sameDeploy(a, b))),
    };
  });

  const firing = (r: ServiceRow) => (r.alerts.some((a) => a.open) ? 1 : 0);
  const latest = (r: ServiceRow) =>
    Math.max(r.before ? time(r.before) : 0, ...r.deploys.map((d) => d.at), ...r.others.map(time));
  return rows.sort((a, b) => firing(b) - firing(a) || latest(b) - latest(a) || a.service.localeCompare(b.service));
}

/**
 * Groups marks (left to right) that would overlap. `keep` ones stay on their own.
 * A group spans three gaps at most, so a busy service still shows its rhythm.
 */
export function spread<M extends { x: number; keep?: boolean }>(marks: M[], gap: number): M[][] {
  const out: M[][] = [];
  for (const m of marks) {
    const last = out[out.length - 1];
    if (last && !m.keep && !last[0].keep && m.x - last[last.length - 1].x < gap && m.x - last[0].x <= 3 * gap) last.push(m);
    else out.push([m]);
  }
  return out;
}

// ── Periods ─────────────────────────────────────────────────────────────────

export interface Period {
  range: string;
  since: string;
  until: string;
}

const iso = (ms: number) => new Date(ms).toISOString();

/** From 8 hours before an alert to 2 after it, as far as time has got. */
export function investigateRange(alert: TimelineEvent, now: number): { since: string; until: string } {
  const { start } = alertSpan(alert, now);
  return { since: iso(start - 8 * HOUR), until: iso(Math.min(start + 2 * HOUR, now)) };
}

/** A chosen stretch, at least ten minutes long. */
export function zoomTo(from: number, to: number, now: number): { since: string; until: string } {
  const least = 10 * MINUTE;
  if (to - from < least) to = (from + to + least) / 2;
  const until = Math.min(to, now);
  return { since: iso(Math.min(from, until - least)), until: iso(until) };
}

const length = (p: Period) => Date.parse(p.until) - Date.parse(p.since);

/** The last period that was wider than this one; without any, three times this one. */
export function zoomOut(history: Period[], current: Period, now: number): { period: Period; history: Period[] } {
  for (let i = history.length - 1; i >= 0; i--) {
    if (length(history[i]) > length(current)) return { period: history[i], history: history.slice(0, i) };
  }
  const span = length(current);
  return {
    period: {
      range: "custom",
      since: iso(Date.parse(current.since) - span),
      until: iso(Math.min(Date.parse(current.until) + span, now)),
    },
    history: [],
  };
}

// ── Choosing and wording ────────────────────────────────────────────────────

/** `envs` in promotion order; a pick that isn't among them doesn't count. */
export function chooseEnv(envs: string[], { picked, alert }: { picked?: string; alert?: string }): string | undefined {
  return [picked, alert].find((e) => e && envs.includes(e)) ?? targetEnv(envs);
}

const count = (n: number, word: string) => `${n.toLocaleString()} ${word}${n === 1 ? "" : "s"}`;

function versions(deploys: Deploy[], env?: string): string {
  const back = deploys.filter((d) => d.events[0].kind === "rollback").length;
  const forward = deploys.length - back;
  return [
    forward > 0 && count(forward, "deploy") + (env ? ` to ${env}` : ""),
    back > 0 && count(back, "rollback") + (env && forward === 0 ? ` in ${env}` : ""),
  ].filter(Boolean).join(", ");
}

const failures = (deploys: Deploy[]) => {
  const failed = deploys.filter((d) => d.failed).length;
  return failed > 0 && `${failed} failed`;
};

/** "3 deploys, 1 rollback, 1 failed" */
export const deployCount = (deploys: Deploy[]) => [versions(deploys), failures(deploys)].filter(Boolean).join(", ");

/** `more`: there were too many to load, so the numbers are only a lower bound. */
export function timelineTitle(rows: ServiceRow[], env: string, more = false): string {
  const deploys = rows.flatMap((r) => r.deploys);
  if (deploys.length === 0) return `Nothing deployed to ${env}`;
  if (more) return `Over ${versions(deploys, env)}`;
  const services = rows.filter((r) => r.deploys.length > 0).length;
  return [versions(deploys, env), count(services, "service"), failures(deploys)].filter(Boolean).join(", ");
}

/** "api and web deployed to prod", for the events of one day: how it ended for each service. */
export function daySummary(events: TimelineEvent[], env: string): string {
  const landed = events.filter((e) => DEPLOYS.includes(e.kind) && !wasThere(e) && e.env === env && e.status === "succeeded" && e.service);
  const last = new Map<string, TimelineEvent>();
  for (const e of landed) if (!last.has(e.service!) || time(e) > time(last.get(e.service!)!)) last.set(e.service!, e);
  const ended = (kind: string) => listed([...last].filter(([, e]) => e.kind === kind).map(([service]) => service));
  const gone = events.filter((e) => e.kind === "removal" && e.status === "succeeded").flatMap((e) => eachServiceIn(e, env));
  const removed = listed([...new Set(gone.map((e) => e.service).filter((s): s is string => !!s))]);
  // The first part names the environment for all of them.
  const parts = [
    { who: ended("deploy"), did: "deployed", place: `to ${env}` },
    { who: ended("rollback"), did: "rolled back", place: `in ${env}` },
    { who: removed, did: "removed", place: `from ${env}` },
  ].filter((p) => p.who);
  return parts.map((p, i) => `${p.who} ${p.did}${i === 0 ? ` ${p.place}` : ""}`).join("; ") || `Nothing new in ${env}`;
}

/** [done, failed, under way], with the place added where "@", ">" or "<" is. */
const PHRASES: Record<string, [string, string, string]> = {
  build: ["Built@", "Build@ failed", "Building@"],
  merge: ["Merged@", "Merge@ failed", "Merging@"],
  push: ["Pushed@", "Push@ failed", "Pushing@"],
  deploy: ["Deployed>", "Deploy> failed", "Deploying>"],
  rollback: ["Rolled back@", "Rollback@ failed", "Rolling back@"],
  removal: ["Removed<", "Removal< failed", "Removing<"],
  config_change: ["Config changed@", "Config change@ failed", "Changing config@"],
  infra_change: ["Infra changed@", "Infra change@ failed", "Changing infra@"],
  schema_change: ["Database schema changed@", "Database schema change@ failed", "Changing database schema@"],
  manual: ["Changed by hand@", "Manual change@ failed", "Manual change@ under way"],
  alert: ["Resolved@", "Firing@", "Firing@"],
};

export function whatHappened(e: TimelineEvent): string {
  const [done, failed, underway] = PHRASES[e.kind] ?? ["Done@", "Failed@", "In progress@"];
  const text =
    wasThere(e) ? "Already running@"
    : e.kind === "alert" ? (e.status === "succeeded" ? done : failed)
    : e.status === "degraded" ? "Degraded@"
    : e.status === "failed" ? failed
    : e.status === "started" ? underway
    : done;
  const envs = listed(envsOf(e));
  return text.replace("@", envs && ` in ${envs}`).replace(">", envs && ` to ${envs}`).replace("<", envs && ` from ${envs}`);
}

interface EventFilter {
  q?: string;
  ref?: string;
  source?: string;
  kind?: string;
  status?: string;
  actor?: string;
}

/**
 * Leaves out the merges and pushes whose deploys are in the list as well: they are one
 * change. A deploy that names nobody gets who asked for it.
 */
export function joinMerges<E extends TimelineEvent>(events: E[]): E[] {
  const listed = new Set(events.map((e) => e.id));
  const joined = events.filter((e) => e.deploys?.length && e.deploys.every((id) => listed.has(id)));
  const askedBy = new Map(joined.flatMap((e) => e.deploys!.map((id) => [id, e.actor])));
  const gone = new Set(joined.map((e) => e.id));
  return events.filter((e) => !gone.has(e.id)).map((e) => (!e.actor && askedBy.get(e.id) ? { ...e, actor: askedBy.get(e.id) } : e));
}

/** Tests events against the list's own filters; undefined when none is set. */
export function matcher(f: EventFilter): ((e: TimelineEvent, title?: string) => boolean) | undefined {
  const keys = (["source", "kind", "status", "actor"] as const).filter((k) => f[k]);
  const q = f.q?.trim().toLowerCase();
  const refs = f.ref?.split(",").filter(Boolean);
  if (keys.length === 0 && !q && !refs?.length) return undefined;
  return (e, title) =>
    keys.every((k) => f[k]!.split(",").includes(e[k] ?? "")) &&
    (!q || [e.title, title, e.service, e.actor, e.artifact, e.ref, e.deployed?.version, e.deployed?.number].some((t) => t?.toLowerCase().includes(q))) &&
    (!refs?.length || refs.some((r) => [e.ref, changeRef(e)].some((s) => !!s && isSameSha(s, r))));
}
