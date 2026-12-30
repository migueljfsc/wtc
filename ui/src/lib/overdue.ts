import type { components } from "../api/schema";

export type Check = components["schemas"]["OverdueItem"]["check"];

const TITLES: Record<Check, string> = {
  not_deployed: "Merged, never deployed",
  not_finished: "Started, never finished",
  not_fetched: "Can’t be fetched",
  not_updated: "Can’t update image tags",
  blocked: "Held up by a dependency",
  stopped: "Stopped reconciling",
  waiting: "Waiting longer than usual",
  quiet: "Gone quiet",
};

export const checkTitle = (check: Check) => TITLES[check];

export function overdueTitle(n: number): string {
  return n === 1 ? "1 thing is overdue" : `${n} things are overdue`;
}

/** Only what is missing in the chosen envs; the server has no env filter here. */
export function inEnvs<T extends { env?: string; from_env?: string }>(items: T[], envs: string): T[] {
  if (!envs) return items;
  const want = envs.split(",");
  return items.filter((i) => want.includes(i.env ?? "") || want.includes(i.from_env ?? ""));
}

const sentence = (s: string) => `${s[0].toUpperCase()}${s.slice(1)}.`;

/** How many objects the server names before it only counts them. */
const NAMED = 3;

/** Since when, what is usual, and what may be behind it. */
export function explain(i: { detail: string; note?: string; objects?: string[] }): string {
  const all = i.objects && i.objects.length > NAMED && `all of them: ${i.objects.map((o) => o.slice(o.indexOf("/") + 1)).join(", ")}`;
  return [i.detail, i.note, all].filter((s) => !!s).map((s) => sentence(s as string)).join(" ");
}

/** The environment, unless what is missing names it already. */
export function whereMissing(i: { what: string; env?: string }): string {
  return i.env && !i.what.split(/[ ,]+/).includes(i.env) ? i.env : "";
}
