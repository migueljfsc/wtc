import { eventTone, type EventTone } from "@/lib/tone";

const LABELS: Record<string, string> = {
  succeeded: "Succeeded",
  failed: "Failed",
  started: "In progress",
  degraded: "Degraded",
};

/** What to call an event's state. An alert fires and resolves, it doesn't succeed. */
export function statusLabel(kind: string, status: string): string {
  if (kind === "alert") return eventTone(kind, status) === "alert" ? "Firing" : "Resolved";
  if (kind === "rollback" && status === "succeeded") return "Rolled back";
  return LABELS[status] ?? "Unknown status";
}

export const TONE_TEXT: Record<EventTone, string> = {
  alert: "text-alert-text",
  failed: "text-failed",
  progress: "text-primary",
  normal: "text-muted-foreground",
};

const KIND_LABELS: Record<string, string> = {
  config_change: "Config",
  infra_change: "Infra",
  schema_change: "Schema",
};

export function kindLabel(kind: string): string {
  return KIND_LABELS[kind] ?? kind.charAt(0).toUpperCase() + kind.slice(1).replace("_", " ");
}
