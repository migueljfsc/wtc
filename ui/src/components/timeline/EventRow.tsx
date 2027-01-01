import type { components } from "@/api/schema";
import { AgePill } from "@/components/AgePill";
import { servicesOf } from "@/lib/places";
import { whatHappened } from "@/lib/timeline";
import { eventTone } from "@/lib/tone";
import { cn } from "@/lib/utils";

type Event = components["schemas"]["Event"];

/** One event: which service, what changed, what happened, who did it. */
export function EventRow({ event, title, rank, active, onSelect, onHover }: {
  event: Event;
  title: string;
  /** Position among the likely causes of the alert being looked at. */
  rank?: number;
  active: boolean;
  onSelect: (e: Event) => void;
  onHover: (id?: string) => void;
}) {
  const tone = eventTone(event.kind, event.status);
  const services = servicesOf(event).join(", ");
  const trouble = tone === "alert" || tone === "failed";
  return (
    <button
      type="button"
      onClick={() => onSelect(event)}
      onMouseEnter={() => onHover(event.id)}
      onMouseLeave={() => onHover()}
      className={cn(
        "flex w-full items-center gap-x-4 gap-y-1 rounded-xl px-3 py-2 text-left transition-colors hover:bg-band max-sm:flex-wrap",
        active && "bg-band",
      )}
    >
      <AgePill ts={event.ts} tone={trouble ? tone : undefined} className="shrink-0" />
      <span className="w-28 shrink-0 truncate font-semibold max-sm:w-auto max-sm:max-w-36 lg:w-56" title={services}>
        {services}
      </span>
      <span
        className={cn("min-w-0 flex-1 truncate max-sm:order-last max-sm:basis-full", tone === "alert" && "font-semibold text-failed")}
        title={title}
      >
        {title}
      </span>
      {rank && (
        <span className="shrink-0 rounded-full bg-foreground px-2 text-xs leading-5 font-bold text-background">Likely cause {rank}</span>
      )}
      <span className={cn("shrink-0 truncate max-sm:ml-auto", trouble ? "font-semibold text-failed" : "text-muted-foreground")}>
        {whatHappened(event)}
      </span>
      <span className="hidden w-24 shrink-0 truncate text-right text-muted-foreground md:inline" title={event.actor}>
        {event.actor}
      </span>
    </button>
  );
}
