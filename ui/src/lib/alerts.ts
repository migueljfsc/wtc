// Which alerts a deploy may have set off. No "@/" imports: Node's test runner loads
// this file directly.

import { dateTime } from "./format.ts";

interface Place {
  service: string;
  env: string;
}

/** What to say about the end of an alert; undefined while it fires. */
export function endOf(alert: { status: string; ts: string; duration_ms?: number | null; payload?: string }): string | undefined {
  if (alert.status !== "succeeded") return undefined;
  const when = alert.duration_ms == null ? "Nobody knows when" : dateTime(alert.ts);
  let by: unknown;
  try {
    by = JSON.parse(alert.payload ?? "{}")?.ended_by_hand;
  } catch {
    // not a payload of ours
  }
  return typeof by === "string" ? `${when}. Marked as over${by ? ` by ${by}` : ""}` : when;
}

/** Same service, or the same env when either of them names no service. */
export function mayComeFrom(alert: Place, deploy: Place): boolean {
  if (alert.service && deploy.service) return alert.service === deploy.service;
  return !!alert.env && alert.env === deploy.env;
}
