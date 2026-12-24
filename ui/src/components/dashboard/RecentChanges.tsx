import { useCallback, useState } from "react";
import type { components } from "@/api/schema";
import { Notice } from "@/components/Page";
import { EventDrawer } from "@/components/timeline/EventDrawer";
import { EventRow } from "@/components/timeline/EventRow";

type Event = components["schemas"]["Event"];

/** The latest events, same rows and details panel as the timeline. */
export function RecentChanges({ events }: { events: Event[] }) {
  const [selected, setSelected] = useState<Event | null>(null);
  const close = useCallback(() => setSelected(null), []);
  if (events.length === 0) {
    return <Notice>Nothing has happened yet. Events appear here as soon as a source sends one.</Notice>;
  }
  return (
    <div className="-mx-3 space-y-0.5">
      {events.map((e) => (
        <EventRow key={e.id} event={e} onSelect={setSelected} />
      ))}
      <EventDrawer event={selected} onClose={close} />
    </div>
  );
}
