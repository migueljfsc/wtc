// What to say about an event that failed. No "@/" imports: Node's test runner
// loads this file directly.
import { dateTime, duration } from "./format.ts";
import { versionLabel } from "./versions.ts";

interface Event {
  ts: string;
  status: string;
  artifact?: string;
  ref?: string;
}

interface Report {
  event: Event;
  previous?: Event;
  later?: Event;
  brought?: { next: string };
}

export const isBroken = (status: string) => status === "failed" || status === "degraded";

/** `named` says which env it was, for places that cover several. */
export function whyTitle(e: { status: string; env: string; kind: string }, named = false): string {
  return `Why ${named ? `the ${e.env} ${e.kind}` : "it"} ${e.status === "degraded" ? "is degraded" : "failed"}`;
}

/** How often Flux tried it; undefined when once. Ends in a colon if the last reason is to follow. */
export function attempts(report: {
  event: { status: string };
  attempts?: number;
  last_attempt?: string;
  last_reason?: string;
}): string | undefined {
  if (!report.attempts || !report.last_attempt) return undefined;
  const did = isBroken(report.event.status) ? "Tried" : "Done";
  const tried = `${did} ${report.attempts} times, the last on ${dateTime(report.last_attempt)}`;
  return tried + (report.last_reason ? " for another reason:" : ".");
}

/** What worked in the same place before, and since. */
export function sinceThen({ event, previous, later, brought }: Report): string[] {
  if (!brought) return [];
  const at = Date.parse(event.ts);
  const out: string[] = [];
  if (!isBroken(event.status)) return previous ? [`${versionLabel(previous)} was there before.`] : [];
  if (previous) out.push(`${versionLabel(previous)} was the last one that worked, ${duration(at - Date.parse(previous.ts))} before.`);
  out.push(
    later
      ? `${versionLabel(later)} was the first to work again, ${duration(Date.parse(later.ts) - at)} after.`
      : "No deploy has worked there since.",
  );
  return out;
}
