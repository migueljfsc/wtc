import { useHeat } from "@/lib/useHeat";
import { dateTime, shortAge } from "@/lib/format";
import { cn } from "@/lib/utils";

/**
 * How long ago something happened, tinted by recency. Solid with a soft ring
 * marks where a change is now; the quiet tint marks somewhere it has been.
 */
export function AgePill({
  ts,
  current = false,
  tone,
  now,
  className,
}: {
  ts: string;
  current?: boolean;
  tone?: "alert" | "failed";
  now?: number;
  className?: string;
}) {
  const heat = useHeat(now);
  return (
    <time
      dateTime={ts}
      title={dateTime(ts)}
      style={heat(ts)}
      className={cn(
        "inline-block min-w-11 rounded-full px-2.5 py-0.5 text-center text-[13px] font-semibold whitespace-nowrap",
        tone === "alert"
          ? "bg-alert text-alert-foreground"
          : tone === "failed"
            ? "bg-failed-bg text-failed"
            : current
              ? "bg-(--heat) text-(--heat-text) shadow-[0_0_0_4px_color-mix(in_srgb,var(--heat)_26%,transparent)]"
              : "bg-[color-mix(in_srgb,var(--heat)_24%,var(--background))] text-foreground",
        className,
      )}
    >
      {shortAge(ts, now)}
    </time>
  );
}
