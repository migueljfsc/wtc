// How loudly an event should speak. Red is reserved for
// trouble, loudest for open alerts; everything routine stays quiet.
export type EventTone = "alert" | "failed" | "progress" | "normal";

export function eventTone(kind: string, status: string): EventTone {
  // Alertmanager's "resolved" arrives as succeeded; anything else is still open.
  if (kind === "alert") return status === "succeeded" ? "normal" : "alert";
  if (status === "failed" || status === "degraded") return "failed";
  return status === "started" ? "progress" : "normal";
}
