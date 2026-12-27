import type { components } from "@/api/schema";
import { Migrations } from "@/components/Migrations";
import { attempts, isBroken, sinceThen, whyTitle } from "@/lib/failure";
import { useEvent } from "@/lib/queries";

type Event = components["schemas"]["Event"];

const SHOWN = 5;

function Reason({ children }: { children: string }) {
  return (
    <p
      tabIndex={0}
      className="max-h-60 overflow-auto rounded-xl bg-failed-bg px-3.5 py-2.5 break-words whitespace-pre-wrap text-failed"
    >
      {children}
    </p>
  );
}

/** Why an event failed, and what a deploy brought. `named` puts its env in the title. */
export function WhatHappened({ event, named }: { event: Event; named?: boolean }) {
  const { data: report, error, isLoading } = useEvent(event.id);
  const failed = isBroken(event.status);
  if (!report) {
    if (!failed || !(isLoading || error)) return null;
    return (
      <section>
        <h3 className="mb-2 font-semibold">{whyTitle(event, named)}</h3>
        <p className="text-muted-foreground">
          {isLoading ? "Looking up the reason…" : "The reason didn’t load. Close this panel and open it again to retry."}
        </p>
      </section>
    );
  }
  const step = report.brought;
  const changes = step?.changes ?? [];
  const more = (step?.total ?? 0) - Math.min(changes.length, SHOWN);
  const lines = sinceThen(report);
  const objects = report.changed ?? [];
  const tried = attempts(report);
  if (!failed && changes.length + objects.length === 0) return null;

  return (
    <section>
      {failed && (
        <>
          <h3 className="mb-2 font-semibold">{whyTitle(event, named)}</h3>
          {report.reason ? (
            <Reason>{report.reason}</Reason>
          ) : (
            <p className="text-muted-foreground">
              {event.source} gave no reason.{" "}
              {event.url && (
                <a href={event.url} target="_blank" rel="noreferrer" className="font-medium text-primary underline-offset-4 hover:underline">
                  Look at the source
                </a>
              )}
            </p>
          )}
          {tried && <p className="mt-2 text-[13px] text-muted-foreground">{tried}</p>}
          {report.last_reason && (
            <div className="mt-2">
              <Reason>{report.last_reason}</Reason>
            </div>
          )}
        </>
      )}
      {changes.length > 0 && (
        <>
          <h3 className={failed ? "mt-4 mb-1 font-medium" : "mb-2 font-semibold"}>
            {step!.back ? "Taken out, because it went back to an older version" : "New in it"}
          </h3>
          <ul>
            {changes.slice(0, SHOWN).map((c) => (
              <li key={c.ref} className="grid grid-cols-[4rem_minmax(0,1fr)] gap-x-3 py-0.5">
                {c.url ? (
                  <a href={c.url} target="_blank" rel="noreferrer" className="text-muted-foreground underline underline-offset-3 hover:text-foreground">
                    {c.number}
                  </a>
                ) : (
                  <span className="text-muted-foreground">{c.number}</span>
                )}
                <span className="min-w-0 break-words">
                  {c.title}
                  {c.actor && <span className="text-muted-foreground"> by {c.actor}</span>}
                  {c.unsure && <span className="text-muted-foreground"> (may not affect {step!.service})</span>}
                  <Migrations names={c.migrations} />
                </span>
              </li>
            ))}
          </ul>
          {more > 0 && <p className="text-[13px] text-muted-foreground">And {more} more.</p>}
        </>
      )}
      {objects.length > 0 && (
        <>
          <h3 className={failed || changes.length > 0 ? "mt-4 mb-1 font-medium" : "mb-2 font-semibold"}>Changed there</h3>
          <ul className="max-h-60 overflow-auto">
            {objects.map((o) => (
              <li key={o} className="py-0.5 break-words">{o}</li>
            ))}
          </ul>
        </>
      )}
      {lines.length > 0 && <p className="mt-3 text-[13px] text-muted-foreground">{lines.join(" ")}</p>}
      {failed && (step?.notes ?? []).map((n) => (
        <p key={n} className="mt-1 text-[13px] text-muted-foreground first-letter:uppercase">{n}.</p>
      ))}
    </section>
  );
}
