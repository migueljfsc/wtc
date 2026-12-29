import { X } from "lucide-react";
import type { components } from "@/api/schema";
import { EndAlert } from "@/components/EndAlert";
import { StatusBadge } from "@/components/StatusBadge";
import { Button } from "@/components/ui/button";
import { dateTime, duration } from "@/lib/format";
import { envsOf, listed, servicesOf } from "@/lib/places";
import type { useCauses } from "@/lib/queries";
import { cn } from "@/lib/utils";

type Event = components["schemas"]["Event"];

const WINDOWS = ["30m", "2h", "6h", "24h"];
export const FIRST_WINDOW = "6h";

/**
 * An alert and the changes before it, most likely cause first. The score is the
 * server's (recency, same env or service, kind, failed state), as in `wtc blast`.
 */
export function InvestigatePanel({ alert, start, causes, lookBack, onLookBack, titleOf, onSelect, onHover, onClose }: {
  alert: Event;
  /** When it began. */
  start: number;
  causes: ReturnType<typeof useCauses>;
  lookBack: string;
  onLookBack: (window: string) => void;
  titleOf: (e: Event) => string;
  onSelect: (e: Event) => void;
  onHover: (id?: string) => void;
  onClose: () => void;
}) {
  const suspects = causes.data?.suspects ?? [];
  const quiet = causes.data?.last_quiet_version;
  const place = [alert.service, alert.env].filter(Boolean).join(" in ");
  return (
    <aside aria-label="Investigate alert" className="h-fit rounded-[18px] bg-raised p-5 shadow-float lg:sticky lg:top-4 lg:max-h-[calc(100dvh-2rem)] lg:overflow-auto">
      <div className="flex items-start justify-between gap-3">
        <h2 className="min-w-0 text-lg leading-tight font-semibold tracking-tight break-words">{alert.title}</h2>
        <Button variant="ghost" size="icon" aria-label="Close" className="-mt-2 -mr-2 shrink-0" onClick={onClose}>
          <X />
        </Button>
      </div>
      <div className="mt-2 flex flex-wrap items-center gap-x-3 gap-y-1">
        <StatusBadge kind={alert.kind} status={alert.status} />
        <span className="text-muted-foreground">{alert.status === "succeeded" ? "Began" : "Since"} {dateTime(new Date(start).toISOString())}</span>
      </div>
      <p className="mt-1 text-muted-foreground">{place}</p>
      <div className="mt-1 flex flex-wrap gap-x-4 font-medium text-primary">
        <button type="button" onClick={() => onSelect(alert)} className="underline-offset-4 hover:underline">Show details</button>
        {alert.url && (
          <a href={alert.url} target="_blank" rel="noreferrer" className="underline-offset-4 hover:underline">Open the alert</a>
        )}
        <EndAlert key={alert.id} alert={alert} />
      </div>

      <div className="mt-6 mb-1 flex flex-wrap items-center justify-between gap-2">
        <h3 className="font-semibold">Likely causes</h3>
        <div className="flex gap-0.5 rounded-lg bg-band p-0.5" role="group" aria-label="How far back to look">
          {WINDOWS.map((w) => (
            <button
              key={w}
              type="button"
              aria-pressed={w === lookBack}
              onClick={() => onLookBack(w)}
              className="rounded-md px-2 py-0.5 text-[13px] font-medium text-muted-foreground transition-colors hover:text-foreground aria-pressed:bg-band-strong aria-pressed:text-foreground"
            >
              {w}
            </button>
          ))}
        </div>
      </div>

      {causes.isLoading && <p className="text-muted-foreground">Ranking changes…</p>}
      {causes.error && <p role="alert" className="text-failed">wtc couldn’t rank the changes. Reload the page to try again.</p>}
      {causes.data && suspects.length === 0 && (
        <p className="text-muted-foreground">Nothing changed in the {lookBack} before this alert. Try looking further back.</p>
      )}
      <ol>
        {suspects.map(({ event: e, score, reasons }, i) => (
          <li key={e.id} onMouseEnter={() => onHover(e.id)} onMouseLeave={() => onHover()} className="py-2.5">
            <button type="button" onClick={() => onSelect(e)} className="flex w-full gap-1.5 text-left font-medium underline-offset-4 hover:underline">
              <span>{i + 1}.</span>
              <span className="min-w-0 flex-1 break-words">{[[listed(servicesOf(e)), e.deployed?.version].filter(Boolean).join(" "), titleOf(e)].filter(Boolean).join(": ")}</span>
              <span title="How strongly this change is linked to the alert">{score}</span>
            </button>
            <div aria-hidden className="my-1.5 h-1 overflow-hidden rounded-full bg-border">
              <div
                className={cn("h-full rounded-full", i === 0 ? "bg-alert" : "bg-wait")}
                style={{ width: `${Math.min(100, Math.max(2, score))}%` }}
              />
            </div>
            <p className="text-[13px] text-muted-foreground">
              {[`${duration(start - Date.parse(e.ts))} before`, envsOf(e).length > 0 && `in ${listed(envsOf(e))}`, ...reasons.filter((r) => r.startsWith("same"))]
                .filter(Boolean)
                .join(", ")}
              {e.status === "failed" && <span className="font-semibold text-failed">, failed</span>}
            </p>
            {i === 0 && quiet && (
              <p className="mt-1 text-[13px]">
                Last version without alerts:{" "}
                <button type="button" onClick={() => onSelect(quiet.event)} className="font-medium underline-offset-4 hover:underline">
                  {quiet.version}
                </button>
                , ran {duration(quiet.ran_ms)}
              </p>
            )}
          </li>
        ))}
      </ol>
      {(causes.data?.notes ?? []).map((n) => (
        <p key={n} className="mt-1 text-[13px] text-muted-foreground">{n}</p>
      ))}
    </aside>
  );
}
