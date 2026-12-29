import { useEffect, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { openEventStream } from "@/lib/liveStream";

const REFRESH_MS = 1500; // bursts of events become one refetch
const RECONNECT_MS = 3000;

/**
 * Subscribes to the SSE feed and refreshes everything built from events as
 * new ones land, so pages update without polling. Invalidations are
 * coalesced (bursts of events → one refetch) and the stream auto-reconnects.
 * Returns the live-connection state for a header indicator.
 */
export function useLiveUpdates(): boolean {
  const qc = useQueryClient();
  const [connected, setConnected] = useState(false);

  useEffect(() => {
    const ctrl = new AbortController();
    let stopped = false;
    let missed = false; // events may have passed while disconnected
    let coalesce: ReturnType<typeof setTimeout> | undefined;

    const refresh = () => {
      if (coalesce) return; // already scheduled
      coalesce = setTimeout(() => {
        coalesce = undefined;
        for (const key of ["events", "stats", "matrix", "changesets", "dora", "where", "blast", "facets", "overdue", "handoff"]) {
          qc.invalidateQueries({ queryKey: [key] });
        }
      }, REFRESH_MS);
    };

    const onOpen = () => {
      setConnected(true);
      if (missed) refresh();
      missed = false;
    };

    async function run() {
      while (!stopped) {
        try {
          await openEventStream({ onOpen, onEvent: refresh }, ctrl.signal);
        } catch {
          /* fall through to reconnect */
        }
        setConnected(false);
        missed = true;
        if (stopped) break;
        await new Promise((r) => setTimeout(r, RECONNECT_MS));
      }
    }
    run();

    return () => {
      stopped = true;
      ctrl.abort();
      if (coalesce) clearTimeout(coalesce);
    };
  }, [qc]);

  return connected;
}
