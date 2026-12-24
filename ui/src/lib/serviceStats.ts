// Numbers for one service's page, out of its changes. No "@/" imports: Node's
// test runner loads this file directly.
import { isBot, stagesOf, type Change } from "./board.ts";

export interface Delivery<C extends Change = Change> {
  change: C;
  /** From build to the target env. */
  ms: number;
}

/** How long each change took to get from build to `target`, oldest first. */
export function deliveries<C extends Change>(changes: C[], target?: string): Delivery<C>[] {
  const arrived = (c: C) => {
    const stage = stagesOf(c).find((s) => s.env === target && s.status === "succeeded");
    return stage?.ts ? Date.parse(stage.ts) : NaN;
  };
  return changes
    .map((change) => ({ change, ms: arrived(change) - Date.parse(change.build?.ts ?? "") }))
    .filter((d) => d.ms >= 0) // also drops NaN: no build, or never arrived
    .sort((a, b) => arrived(a.change) - arrived(b.change));
}

export function median(values: number[]): number | undefined {
  if (values.length === 0) return undefined;
  const sorted = [...values].sort((a, b) => a - b);
  const mid = Math.floor(sorted.length / 2);
  return sorted.length % 2 ? sorted[mid] : (sorted[mid - 1] + sorted[mid]) / 2;
}

/** Who took part in the most changes. Bots take part in all of them, so they're left out. */
export function topPeople(changes: Change[], max: number): { name: string; changes: number }[] {
  const count = new Map<string, number>();
  for (const c of changes) for (const a of c.actors) if (!isBot(a)) count.set(a, (count.get(a) ?? 0) + 1);
  return [...count]
    .map(([name, n]) => ({ name, changes: n }))
    .sort((a, b) => b.changes - a.changes || a.name.localeCompare(b.name))
    .slice(0, max);
}
