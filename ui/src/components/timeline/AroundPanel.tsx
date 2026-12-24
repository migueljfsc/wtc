import { useState } from "react";
import { Link } from "react-router-dom";
import type { components } from "@/api/schema";
import { useBlast } from "@/lib/queries";
import { useScopedLink } from "@/lib/useScopedLink";
import { duration } from "@/lib/format";
import { changeRef } from "@/lib/board";
import { cn } from "@/lib/utils";

type Event = components["schemas"]["Event"];

const WINDOWS = ["30m", "2h", "6h", "24h"];
export const FIRST_WINDOW = "6h";

/**
 * Likely causes: the changes in the window before an alert, ranked by
 * the deterministic blast score (recency, same env/service, kind, failed
 * state) — best suspect first. Rows with a ref open that change. The window
 * mirrors `wtc blast --window`.
 */
export function AroundPanel({ alert, onNavigate }: { alert: Event; onNavigate?: () => void }) {
  const [window, setWindow] = useState(FIRST_WINDOW);
  const blast = useBlast(alert.id, window);
  const link = useScopedLink();
  const suspects = blast.data?.suspects ?? [];

  return (
    <section>
      <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
        <h3 className="font-semibold">Likely causes</h3>
        <div className="flex gap-0.5 rounded-lg bg-band p-0.5" role="group" aria-label="How far back to look">
          {WINDOWS.map((w) => (
            <button
              key={w}
              type="button"
              aria-pressed={w === window}
              onClick={() => setWindow(w)}
              className="rounded-md px-2 py-0.5 text-[13px] font-medium text-muted-foreground transition-colors hover:text-foreground aria-pressed:bg-band-strong aria-pressed:text-foreground"
            >
              {w}
            </button>
          ))}
        </div>
      </div>

      {blast.isLoading && <p className="text-muted-foreground">Ranking changes…</p>}
      {blast.error && (
        <p className="text-failed">wtc couldn’t rank the changes. Close this panel and open it again to retry.</p>
      )}
      {blast.data && suspects.length === 0 && (
        <p className="text-muted-foreground">
          Nothing changed in the {window} before this alert. Try looking further back.
        </p>
      )}
      <ol>
        {suspects.map((s, i) => {
          const e = s.event;
          const before = new Date(alert.ts).getTime() - new Date(e.ts).getTime();
          return (
            <li key={e.id} className="py-2.5">
              <div className="flex justify-between gap-4 font-medium">
                {e.ref ? (
                  <Link
                    to={link("/", { change: changeRef(e)! })}
                    onClick={onNavigate}
                    title="Open this change"
                    className="min-w-0 truncate underline-offset-4 hover:underline"
                  >
                    {e.title}
                  </Link>
                ) : (
                  <span className="min-w-0 truncate" title={e.title}>{e.title}</span>
                )}
                <span title="How strongly this change is linked to the alert">{s.score}</span>
              </div>
              <div aria-hidden className="my-1.5 h-1 overflow-hidden rounded-full bg-border">
                <div
                  className={cn("h-full rounded-full", i === 0 ? "bg-alert" : "bg-wait")}
                  style={{ width: `${Math.min(100, Math.max(2, s.score))}%` }}
                />
              </div>
              <p className="text-[13px] text-muted-foreground">
                {[`${duration(before)} before`, e.env && `in ${e.env}`, ...s.reasons.filter((r) => r.startsWith("same"))]
                  .filter(Boolean)
                  .join(", ")}
                {e.status === "failed" && <span className="font-semibold text-failed">, failed</span>}
              </p>
            </li>
          );
        })}
      </ol>
      {(blast.data?.notes ?? []).map((n) => (
        <p key={n} className="mt-1 text-[13px] text-muted-foreground">{n}</p>
      ))}
    </section>
  );
}
