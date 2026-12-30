// What the handoff says, in words. No "@/" imports: Node's test runner loads this file
// directly.
import { duration } from "./format.ts";
import { listed } from "./places.ts";

interface Alert {
  firing: boolean;
  times: number;
  lasted_ms: number;
  /** Nobody knows when one of the times ended. */
  unsure?: boolean;
  event: { ts: string };
}

interface Outcome {
  kind: string;
  deployed?: { version: string };
}

interface Failure {
  times: number;
  event: { status: string; deployed?: { version: string } };
  fixed?: Outcome;
  rolled_back?: Outcome;
}

interface Count {
  total: number;
  failed: number;
}

interface Named {
  title: string;
  deployed?: { title?: string; number?: string; author?: string };
}

/** What an event is about: for a deploy, the newest change that it brought. */
export function headline(e: Named): string {
  const { title, number, author } = e.deployed ?? {};
  if (!title) return e.title;
  const by = [number, author && `by ${author}`].filter(Boolean).join(" ");
  return by ? `${title} (${by})` : title;
}

const others: Record<string, string> = {
  manual: "Done by hand",
  config_change: "Config changed",
  infra_change: "Infrastructure changed",
  schema_change: "Database changed",
  removal: "Removed",
};

/** What was done, and by whom, if that isn't just the tool that said so. */
export function otherChange(e: { kind: string; actor?: string; source: string }): string {
  return `${others[e.kind] ?? "Changed"}${e.actor && e.actor !== e.source ? ` by ${e.actor}` : ""}`;
}

/** When an alert began. One that is over has the time of its end. */
export function began(e: { ts: string; duration_ms?: number | null }): string {
  return new Date(Date.parse(e.ts) - (e.duration_ms ?? 0)).toISOString();
}

/** Comes apart into what is still the case and what is over. Whatever is overdue is open. */
export function splitOpen<A extends { firing: boolean }, F extends { fixed?: unknown }, D extends { until?: unknown }, O>(
  r: { alerts: A[]; failures: F[]; rollbacks: D[]; hotfixes: D[]; overdue: O[] },
) {
  const part = (open: boolean) => {
    const alerts = r.alerts.filter((a) => a.firing === open);
    const failures = r.failures.filter((f) => !f.fixed === open);
    const rollbacks = r.rollbacks.filter((d) => !d.until === open);
    const hotfixes = r.hotfixes.filter((d) => !d.until === open);
    const overdue = open ? r.overdue : [];
    const count = [alerts, failures, rollbacks, hotfixes, overdue].reduce((n, list) => n + list.length, 0);
    return { alerts, failures, rollbacks, hotfixes, overdue, count };
  };
  return { open: part(true), settled: part(false) };
}

/** What becomes of a deploy by hand past Flux. */
export function hotfixNote(d: { stopped?: { what: string; detail: string } }): string {
  return d.stopped
    ? `Flux may be suspended there: ${d.stopped.what}, ${d.stopped.detail}.`
    : "Flux puts its own version back unless git has this one.";
}

export function handoffTitle(open: number): string {
  if (open === 0) return "Nothing needs a look";
  return open === 1 ? "1 thing needs a look" : `${open} things need a look`;
}

export function alertState(a: Alert, now: number): string {
  if (a.firing) {
    const state = `Firing for ${duration(now - Date.parse(a.event.ts))}`;
    return a.times > 1 ? `${state}, ${a.times} times by now` : state;
  }
  if (a.unsure && a.lasted_ms === 0) return "Over, nobody knows since when";
  const lasted = duration(a.lasted_ms);
  return a.times > 1 ? `${a.times} times, ${lasted}${a.unsure ? " or more" : ""} in all` : `Lasted ${lasted}`;
}

export function failureState(f: Failure): string {
  const failed = f.event.status === "degraded" ? "Degraded" : "Failed";
  const state = f.times > 1 ? `${failed} ${f.times} times` : failed;
  if (f.rolled_back) return `${state}, rolled back${f.rolled_back.deployed ? ` to ${f.rolled_back.deployed.version}` : ""}`;
  if (!f.fixed) return state;
  if (f.fixed.kind === "removal") return `${state}, then removed`;
  const version = f.fixed.deployed?.version;
  return `${state}, then ${version && version !== f.event.deployed?.version ? `${version} ` : ""}worked`;
}

const some = (n: number, what: string) => `${n} ${what}${n === 1 ? "" : "s"}`;

export function deployCount(env: Count & { rollbacks: number }): string {
  return [
    some(env.total, "deploy"),
    env.failed > 0 && `${env.failed} failed`,
    env.rollbacks > 0 && some(env.rollbacks, "rollback"),
  ].filter(Boolean).join(", ");
}

/** The deploys that changes only pass through, and those to previews; "" without any. */
export function elsewhere(r: { envs: (Count & { env: string; changed?: unknown[] })[]; previews: Count }): string {
  const to = (c: Count, env: string) => `${c.total} to ${env}${c.failed > 0 ? ` (${c.failed} failed)` : ""}`;
  const parts = r.envs.filter((e) => !e.changed).map((e) => to(e, e.env || "an unknown environment"));
  if (r.previews.total > 0) parts.push(to(r.previews, "previews"));
  return listed(parts);
}
