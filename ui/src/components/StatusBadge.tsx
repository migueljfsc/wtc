import { cn } from "@/lib/utils";
import { statusLabel, TONE_TEXT } from "@/lib/status";
import { eventTone } from "@/lib/tone";

/**
 * An event's state in words, with a shape for the two that need attention or
 * are still moving: a diamond for an open alert, a pulse for work in progress.
 */
export function StatusBadge({ kind, status, className }: { kind: string; status: string; className?: string }) {
  const tone = eventTone(kind, status);
  return (
    <span className={cn("inline-flex items-center gap-2 font-semibold whitespace-nowrap", TONE_TEXT[tone], className)}>
      {tone === "alert" && <span aria-hidden className="size-2.5 rotate-45 rounded-[2px] bg-alert" />}
      {tone === "progress" && (
        <span aria-hidden className="size-2 rounded-full bg-primary motion-safe:animate-pulse" />
      )}
      {statusLabel(kind, status)}
    </span>
  );
}
