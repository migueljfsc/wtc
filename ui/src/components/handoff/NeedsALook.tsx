import { Link } from "react-router-dom";
import type { components } from "@/api/schema";
import { EndAlert } from "@/components/EndAlert";
import { alertState, began, failureState, headline, hotfixNote } from "@/lib/handoff";
import { duration, relativeTime } from "@/lib/format";
import { checkTitle, explain, whereMissing } from "@/lib/overdue";
import { envsOf, listed, servicesOf } from "@/lib/places";
import { investigate, useScopedLink } from "@/lib/useScopedLink";
import { cn } from "@/lib/utils";

type Event = components["schemas"]["Event"];
type Alert = components["schemas"]["HandoffAlert"];
type Failure = components["schemas"]["HandoffFailure"];
type Detour = components["schemas"]["HandoffDetour"];
type Late = components["schemas"]["OverdueItem"];

export interface Entries {
  alerts: Alert[];
  failures: Failure[];
  rollbacks: Detour[];
  hotfixes: Detour[];
  overdue: Late[];
  count: number;
}

const action = "font-medium text-primary underline-offset-4 hover:underline";

/** What is still the case, loudest first. */
export function NeedsALook({ open, now, onSelect }: { open: Entries; now: number; onSelect: (e: Event) => void }) {
  const link = useScopedLink();
  return (
    <section aria-label="Needs a look">
      <ul className="space-y-1.5">
        {open.alerts.map((a) => (
          <Strip key={a.event.id} tone="alert" event={a.event} title={a.event.title} state={alertState(a, now)} onSelect={onSelect}>
            <LikelyCause alert={a} onSelect={onSelect} />
            <div className="mt-2 flex flex-wrap items-baseline gap-x-4">
              <Link to={link("/timeline", investigate(a.event))} className={action}>Investigate</Link>
              <EndAlert alert={a.event} />
            </div>
          </Strip>
        ))}
        {open.failures.map((f) => (
          <Strip
            key={f.event.id}
            tone="failed"
            event={f.event}
            title={named(f.event)}
            state={`${failureState(f)}, ${f.times > 1 ? "last " : ""}${relativeTime(f.last, now)}`}
            onSelect={onSelect}
          >
            <p className="mt-1 break-words">{headline(f.event)}</p>
            {f.reason && (
              <p tabIndex={0} className="mt-1.5 max-h-40 overflow-auto text-[13px] break-words whitespace-pre-wrap text-failed">{f.reason}</p>
            )}
          </Strip>
        ))}
        {open.rollbacks.map((d) => (
          <Strip key={d.event.id} event={d.event} title={named(d.event)} state={`Rolled back ${relativeTime(d.event.ts, now)}`} onSelect={onSelect}>
            <Came from={d.from} by={d.event.actor} />
          </Strip>
        ))}
        {open.hotfixes.map((d) => (
          <Strip key={d.event.id} event={d.event} title={named(d.event)} state={`Deployed by hand ${relativeTime(d.event.ts, now)}`} onSelect={onSelect}>
            <Came from={d.from} by={d.event.actor} />
            <p className="mt-1 text-[13px] text-muted-foreground">{hotfixNote(d)}</p>
          </Strip>
        ))}
        {open.overdue.map((i) => (
          <Bar key={i.key} state={checkTitle(i.check)} where={whereMissing(i)} title={<Missing item={i} to={i.ref ? link("/", { change: i.ref }) : undefined} />}>
            <p className="mt-1 break-words text-muted-foreground">
              {explain(i)}
              {i.url && (
                <>
                  {" "}
                  <a href={i.url} target="_blank" rel="noreferrer" className="underline underline-offset-4 hover:text-foreground">Open the source</a>
                </>
              )}
            </p>
          </Bar>
        ))}
      </ul>
    </section>
  );
}

const named = (e: Event) => [listed(servicesOf(e)), e.deployed?.version].filter(Boolean).join(" ") || e.title;

function Strip({ event, title, onSelect, ...rest }: {
  tone?: Tone;
  event: Event;
  title: string;
  state: string;
  onSelect: (e: Event) => void;
  children?: React.ReactNode;
}) {
  return (
    <Bar
      {...rest}
      where={listed(envsOf(event)) || "no environment"}
      title={
        <button type="button" onClick={() => onSelect(event)} className="min-w-0 text-left font-semibold break-words underline-offset-4 hover:underline">
          {title}
        </button>
      }
    />
  );
}

/** What didn't happen has no event to open, only the change that it is about. */
function Missing({ item, to }: { item: Late; to?: string }) {
  const text = `${item.subject}, ${item.what}`;
  const style = "min-w-0 font-semibold break-words";
  return to ? <Link to={to} className={cn(style, "underline-offset-4 hover:underline")}>{text}</Link> : <span className={style}>{text}</span>;
}

type Tone = "alert" | "failed";

function Bar({ tone, title, where, state, children }: {
  tone?: Tone;
  title: React.ReactNode;
  where: string;
  state: string;
  children?: React.ReactNode;
}) {
  return (
    <li className={cn("flex gap-x-3 rounded-2xl px-4 py-3.5", tone === "alert" ? "bg-alert-bg" : tone === "failed" ? "bg-failed-bg" : "bg-band")}>
      <span
        aria-hidden
        className={cn(
          "mt-1.5 size-2.5 shrink-0",
          tone === "alert" ? "rotate-45 rounded-[2px] bg-alert" : tone === "failed" ? "rounded-full bg-failed" : "rounded-full border-2 border-muted-foreground",
        )}
      />
      <div className="min-w-0 flex-1">
        <div className="flex flex-wrap items-baseline gap-x-3 gap-y-0.5">
          {title}
          {where && <span className="text-muted-foreground">{where}</span>}
          <span className={cn("ml-auto font-medium", tone === "alert" && "text-alert-text", tone === "failed" && "text-failed")}>{state}</span>
        </div>
        {children}
      </div>
    </li>
  );
}

function Came({ from, by }: { from?: string; by?: string }) {
  if (!from && !by) return null;
  return <p className="mt-1 break-words text-muted-foreground">{[from && `${from} ran before`, by && `by ${by}`].filter(Boolean).join(", ")}</p>;
}

function LikelyCause({ alert, onSelect }: { alert: Alert; onSelect: (e: Event) => void }) {
  const { cause } = alert;
  if (!cause) return null;
  const e = cause.event;
  if (!e) return <p className="mt-1">Nothing changed there in the {duration(cause.window_ms)} before.</p>;
  const ms = Date.parse(began(alert.event)) - Date.parse(e.ts);
  return (
    <p className="mt-1 break-words">
      Likely cause:{" "}
      <button type="button" onClick={() => onSelect(e)} className="text-left font-medium underline underline-offset-4">
        {named(e)}
      </button>
      , {ms < 60_000 ? "less than a minute" : duration(ms)} before{named(e) !== headline(e) && `: ${headline(e)}`}
    </p>
  );
}
