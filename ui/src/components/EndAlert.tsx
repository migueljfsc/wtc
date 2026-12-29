import { useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import type { components } from "@/api/schema";
import { Button } from "@/components/ui/button";
import { fromLocalInput, toLocalInput } from "@/lib/format";
import { resolveAlert, useCanEdit } from "@/lib/queries";
import { cn } from "@/lib/utils";

/** Ends an alert that nobody reported the end of. Not there for one that is over, or with a read-only token. */
export function EndAlert({ alert, className }: { alert: components["schemas"]["Event"]; className?: string }) {
  const canEdit = useCanEdit();
  const queries = useQueryClient();
  const [asking, setAsking] = useState(false);
  const [ended, setEnded] = useState("");
  const [state, setState] = useState<{ busy?: boolean; error?: string }>({});
  if (!canEdit || alert.status !== "started") return null;
  if (!asking) {
    return (
      <button type="button" onClick={() => setAsking(true)} className={cn("font-medium text-primary underline-offset-4 hover:underline", className)}>
        Mark as over
      </button>
    );
  }
  const send = async (e: React.FormEvent) => {
    e.preventDefault();
    setState({ busy: true });
    try {
      const at = ended && fromLocalInput(ended);
      // The input has no seconds, so the minute in which the alert began can lie before it.
      await resolveAlert(alert.id, at && at < alert.ts ? alert.ts : at || undefined);
      for (const key of ["event", "events", "blast", "handoff", "dora", "matrix"]) queries.invalidateQueries({ queryKey: [key] });
      setAsking(false);
      setState({});
    } catch (err) {
      setState({ error: err instanceof Error ? err.message : String(err) });
    }
  };
  return (
    <form onSubmit={send} className="mt-2 basis-full rounded-xl bg-background p-3.5 text-foreground">
      <label className="flex flex-wrap items-center gap-x-3 gap-y-1.5">
        <span className="font-medium">When did it end?</span>
        <input
          type="datetime-local"
          autoFocus
          value={ended}
          min={toLocalInput(alert.ts)}
          max={toLocalInput(new Date().toISOString())}
          onChange={(e) => setEnded(e.target.value)}
          className="h-8 min-w-0 rounded-lg bg-band-strong px-2 text-[13px] [&::-webkit-calendar-picker-indicator]:cursor-pointer"
        />
      </label>
      <p className="mt-2 max-w-[60ch] text-[13px] text-muted-foreground">
        Leave it empty if nobody knows. Then it doesn’t count for the time to recover. If its source reports that it still
        fires, it comes back.
      </p>
      {state.error && <p role="alert" className="mt-2 text-failed">{state.error}</p>}
      <div className="mt-3 flex gap-2">
        <Button type="submit" size="sm" disabled={state.busy}>Mark as over</Button>
        <Button type="button" size="sm" variant="ghost" onClick={() => { setAsking(false); setState({}); }}>Cancel</Button>
      </div>
    </form>
  );
}
