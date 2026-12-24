import type { components } from "@/api/schema";
import { AgePill } from "@/components/AgePill";
import { SourceIcon } from "@/components/SourceIcon";
import { StatusBadge } from "@/components/StatusBadge";
import { kindLabel } from "@/lib/status";
import { eventTone } from "@/lib/tone";
import { cn } from "@/lib/utils";

type Event = components["schemas"]["Event"];

/** One event. Routine ones stay quiet; open alerts and failures are tinted and named. */
export function EventRow({ event, onSelect }: { event: Event; onSelect: (e: Event) => void }) {
  const tone = eventTone(event.kind, event.status);
  const loud = tone === "alert" || tone === "failed";
  return (
    <button
      type="button"
      onClick={() => onSelect(event)}
      className={cn(
        "flex w-full items-center gap-x-4 gap-y-1 rounded-xl px-3 py-2 text-left transition-colors max-sm:flex-wrap",
        tone === "alert" && "bg-alert-bg",
        tone === "failed" && "bg-failed-bg",
        !loud && "hover:bg-band",
      )}
    >
      <AgePill ts={event.ts} tone={loud ? tone : undefined} className="shrink-0" />
      <span className="flex w-20 shrink-0 items-center gap-2 text-muted-foreground">
        {kindLabel(event.kind)}
        <SourceIcon source={event.source} />
      </span>
      <span className="min-w-0 flex-1 truncate font-medium max-sm:order-last max-sm:basis-full" title={event.title}>
        {event.title}
      </span>
      {tone !== "normal" && <StatusBadge kind={event.kind} status={event.status} />}
      <span className="hidden w-28 shrink-0 truncate text-right text-muted-foreground md:inline" title={event.service}>
        {event.service}
      </span>
      <span
        className={cn(
          "w-20 shrink-0 truncate text-right max-sm:ml-auto",
          event.env ? "font-medium" : "text-muted-foreground",
        )}
        title={event.env}
      >
        {event.env}
      </span>
    </button>
  );
}
