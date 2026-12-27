import { useRef, useState } from "react";
import { ChevronRight, X } from "lucide-react";
import type { components } from "@/api/schema";
import { Hint } from "@/components/Hint";
import { dateTime, duration } from "@/lib/format";
import { position, ticks } from "@/lib/timeAxis";
import { spread, whatHappened, type AlertSpan, type Deploy, type ServiceRow } from "@/lib/timeline";
import { useHeat } from "@/lib/useHeat";
import { useWidth } from "@/lib/useWidth";
import { versionLabel, type Cell } from "@/lib/versions";
import { isBroken } from "@/lib/failure";
import { cn } from "@/lib/utils";

type Event = components["schemas"]["Event"];

/** Dots closer than this merge into one with a count. */
const DOT_GAP = 15;
/** Less room than this shows too little of a title to be worth reading. */
const TITLE_ROOM = 112;
const COLUMNS = "sm:grid-cols-[14rem_minmax(0,1fr)]";
const FIRST = 12;

export interface SubRow {
  label: string;
  row: ServiceRow<Event>;
}

/** What the marks on every line share. */
interface Shared {
  from: number;
  to: number;
  titleOf: (e: Cell | Event) => string;
  /** Position among the likely causes, by event id. */
  ranks: Map<string, number>;
  /** Fades what the list's filters leave out. */
  matches?: (e: Event) => boolean;
  hovered?: string;
  onHover: (id?: string) => void;
  onSelect: (e: Event) => void;
  onInvestigate: (alert: Event) => void;
  onZoom: (from: number, to: number) => void;
}

/**
 * What was deployed when: a thin line per service with a dot per deploy, its
 * commit title below, and red where an alert fired. The lines are hidden from
 * assistive tech, because the list below says the same; the names are not.
 */
export function ServiceLines({ rows, subRows, expandable, expanded, onToggle, ...shared }: Shared & {
  rows: ServiceRow<Event>[];
  subRows: (row: ServiceRow<Event>) => SubRow[];
  expandable: (row: ServiceRow<Event>) => boolean;
  expanded: Set<string>;
  onToggle: (service: string) => void;
}) {
  const { from, to, titleOf, onZoom } = shared;
  const [all, setAll] = useState(false);
  const [measure, width] = useWidth();
  const plot = useRef<HTMLDivElement>(null);
  const start = useRef<number | null>(null);
  const [drag, setDrag] = useState<{ a: number; b: number } | null>(null);
  const shown = all ? rows : rows.slice(0, FIRST);

  /** Where the pointer is along the lines, from 0 to 1. */
  const along = (x: number) => {
    const box = plot.current!.getBoundingClientRect();
    return Math.min(1, Math.max(0, (x - box.left) / box.width));
  };
  const at = (part: number) => from + part * (to - from);

  return (
    <section>
      <div
        className="relative cursor-crosshair select-none"
        onPointerDown={(e) => {
          // A finger scrolls the page; it zooms by tapping merged dots.
          if (e.pointerType === "touch" || e.button !== 0) return;
          if (e.clientX >= plot.current!.getBoundingClientRect().left) start.current = e.clientX;
        }}
        onPointerMove={(e) => {
          if (start.current === null) return;
          if (!drag && Math.abs(e.clientX - start.current) < 5) return;
          // From here on it's a drag: the dot it began on must not get the click.
          e.currentTarget.setPointerCapture(e.pointerId);
          const [a, b] = [along(start.current), along(e.clientX)];
          setDrag({ a: Math.min(a, b), b: Math.max(a, b) });
        }}
        onPointerUp={() => {
          start.current = null;
          if (drag && drag.b > drag.a) onZoom(at(drag.a), at(drag.b));
          setDrag(null);
        }}
        onPointerCancel={() => {
          start.current = null;
          setDrag(null);
        }}
      >
        <div className={cn("pointer-events-none absolute inset-0 grid", COLUMNS)}>
          <span className="max-sm:hidden" />
          <div ref={plot} className="relative">
            <div ref={measure} className="absolute inset-0" />
            {drag && (
              <div
                style={{ left: `${drag.a * 100}%`, width: `${(drag.b - drag.a) * 100}%` }}
                className="absolute inset-y-0 z-10 rounded-md bg-primary/20 shadow-[inset_0_0_0_1px_var(--primary)]"
              />
            )}
          </div>
        </div>

        <ul>
          {shown.map((row) => {
            const open = expanded.has(row.service);
            const firing = row.alerts.filter((a) => a.open);
            const name = (
              <>
                <span className="font-semibold">{row.service || "No service"}</span>
                <span className="min-w-0 truncate text-[13px] text-muted-foreground sm:block">
                  {row.differs ? "Differs between clusters" : row.running ? titleOf(row.running) : row.removed ? "Removed" : row.service ? "Not deployed yet" : ""}
                </span>
              </>
            );
            const nameClass = "flex min-w-0 items-baseline gap-x-2 pr-5 text-left sm:block sm:pt-[11px]";
            return (
              <li key={row.service} className={cn("max-sm:pt-1.5", firing.length > 0 && "sm:pt-6")}>
                <div className={cn("grid", COLUMNS)}>
                  <div className="flex min-w-0 items-baseline gap-1.5 sm:items-start">
                    {expandable(row) ? (
                      <button
                        type="button"
                        aria-expanded={open}
                        onClick={() => onToggle(row.service)}
                        className="group/name flex min-w-0 cursor-pointer items-baseline gap-1.5 sm:items-start"
                      >
                        <ChevronRight
                          aria-hidden
                          className={cn(
                            "size-3.5 shrink-0 self-center text-muted-foreground transition-transform group-hover/name:text-foreground sm:mt-3.5 sm:self-start",
                            open && "rotate-90",
                          )}
                        />
                        <span className={nameClass}>{name}</span>
                      </button>
                    ) : (
                      <div className={cn(nameClass, "cursor-default pl-5")}>{name}</div>
                    )}
                  </div>
                  {firing.length > 0 && (
                    <span className="truncate pl-5 text-[13px] font-semibold text-failed sm:hidden">{firing[0].event.title}</span>
                  )}
                  <Line row={row} width={width} {...shared} />
                </div>
                {open &&
                  subRows(row).map((sub) => (
                    <div key={sub.label} className={cn("grid", COLUMNS)}>
                      <div className="flex min-w-0 cursor-default items-baseline gap-x-2 pr-5 pl-5 text-[13px] text-muted-foreground sm:block sm:pt-3">
                        <span className="font-medium text-foreground">{sub.label}</span>{" "}
                        <span className="min-w-0 truncate sm:block">
                          {sub.row.running ? titleOf(sub.row.running) : sub.row.removed ? "Removed" : "No deploy in this time range"}
                        </span>
                      </div>
                      <Line row={sub.row} width={width} plain {...shared} />
                    </div>
                  ))}
              </li>
            );
          })}
        </ul>

        <div aria-hidden className={cn("grid", COLUMNS)}>
          <span className="max-sm:hidden" />
          <div className="relative h-5 text-[13px] text-muted-foreground">
            {ticks(from, to, width < 500 ? 4 : 8).map((t) => {
              const left = position(t.at, from, to)!;
              return left < 3 || left > 97 ? null : (
                <span key={t.at} style={{ left: `${left}%` }} className="absolute -translate-x-1/2 whitespace-nowrap">
                  {t.label}
                </span>
              );
            })}
          </div>
        </div>
      </div>

      <div className={cn("mt-3 grid", COLUMNS)}>
        <div>
          {rows.length > FIRST && (
            <button
              type="button"
              onClick={() => setAll((v) => !v)}
              className="pl-5 text-[13px] font-medium text-primary underline-offset-4 hover:underline"
            >
              {all ? `Show only ${FIRST}` : `Show all ${rows.length} services`}
            </button>
          )}
        </div>
        <Key />
      </div>
    </section>
  );
}

function Key() {
  const item = "flex items-center gap-2";
  return (
    <div aria-hidden className="flex flex-wrap gap-x-5 gap-y-1 text-[13px] text-muted-foreground">
      <span className={item}><span className="size-2.5 rounded-full bg-wait" />Deploy</span>
      <span className={item}><FailedDot />Failed</span>
      <span className={item}><span className="size-2.5 rounded-[3px] bg-muted-foreground" />Other change</span>
      <span className={item}><span className="size-2 rotate-45 rounded-[1px] bg-alert" />Alert</span>
    </div>
  );
}

function FailedDot({ square = false }: { square?: boolean }) {
  return (
    <span className={cn("grid size-4 place-items-center bg-failed text-background", square ? "rounded-[5px]" : "rounded-full")}>
      <X className="size-3" strokeWidth={3.5} />
    </span>
  );
}

/** Room for a click around a small mark, on the line. */
const SPOT = "group/dot absolute top-[21px] grid size-6 -translate-1/2 cursor-pointer place-items-center";
const RING = "shadow-[0_0_0_3px_var(--background)]";

function Line({ row, width, plain = false, from, to, titleOf, ranks, matches, hovered, onHover, onSelect, onInvestigate, onZoom }: Shared & {
  row: ServiceRow<Event>;
  width: number;
  /** A line below its service: dots only. */
  plain?: boolean;
}) {
  const heat = useHeat();
  const left = (ms: number) => ((Math.min(to, Math.max(from, ms)) - from) / (to - from)) * 100;
  const px = (ms: number) => (left(ms) / 100) * width;
  const rankOf = (d: Deploy<Event>) => d.events.map((e) => ranks.get(e.id)).find(Boolean);
  const faded = (events: Event[]) => !!matches && !events.some(matches);

  const groups = spread(row.deploys.map((d) => ({ x: px(d.at), keep: !!rankOf(d), d })), DOT_GAP);
  const others = spread(row.others.map((e) => ({ x: px(Date.parse(e.ts)), keep: ranks.has(e.id), e })), 12);
  const firing = row.alerts.filter((a) => a.open);

  // A title runs until the next version, or a removal. A failed deploy didn't bring one.
  const landed = groups.map((g) => g.some((m) => !m.d.failed));
  const gone = row.others.filter((e) => e.kind === "removal" && e.status === "succeeded").map((e) => px(Date.parse(e.ts)));
  const roomAfter = (i: number) => {
    const start = i < 0 ? 0 : groups[i][0].x;
    return Math.min(groups.find((_, j) => j > i && landed[j])?.[0].x ?? width, gone.find((x) => x > start) ?? width) - start;
  };
  const title = (key: string, x: number, room: number, cell: Cell | Event, text = titleOf(cell)) =>
    room < TITLE_ROOM ? null : (
      <span
        key={key}
        style={{ left: x, maxWidth: room - 18 }}
        className={cn(
          "pointer-events-none absolute top-8 truncate text-[13px] text-muted-foreground max-sm:hidden",
          "id" in cell && cell.id === hovered && "text-foreground",
          "kind" in cell && faded([cell]) && "opacity-25",
        )}
      >
        {text}
      </span>
    );

  return (
    <div aria-hidden className={cn("relative", plain ? "h-11 max-sm:h-9" : "h-[3.75rem] max-sm:h-9")}>
      <div className="absolute inset-x-0 top-5 h-0.5 rounded-full bg-border" />

      {row.alerts.map((a) => (
        <div
          key={a.event.id}
          style={{ left: `${left(a.start)}%`, width: `max(3px, ${left(a.end) - left(a.start)}%)` }}
          className={cn("absolute top-[19px] h-1 rounded-full", a.open ? "bg-alert" : "bg-wait", faded([a.event]) && "opacity-25")}
        />
      ))}
      {firing.length > 0 && !plain && <AlertName alerts={firing} left={left(firing[0].start)} onInvestigate={onInvestigate} />}
      {row.alerts.map((a) => (
        <Hint
          key={a.event.id}
          text={`${a.event.title}, ${a.open ? `firing since ${dateTime(new Date(a.start).toISOString())}` : `resolved after ${duration(a.end - a.start)}`}`}
        >
          <button
            type="button"
            tabIndex={-1}
            onClick={() => onInvestigate(a.event)}
            onMouseEnter={() => onHover(a.event.id)}
            onMouseLeave={() => onHover()}
            style={{ left: `${left(a.start)}%` }}
            className={cn("absolute top-0 z-20 grid h-3 w-5 -translate-x-1/2 cursor-pointer place-items-center", faded([a.event]) && "opacity-25")}
          >
            <span className={cn("size-2 rotate-45 rounded-[1px] transition-transform", a.open ? "bg-alert" : "bg-wait", a.event.id === hovered && "scale-135")} />
          </button>
        </Hint>
      ))}

      {!plain && row.before && title("before", 0, roomAfter(-1), row.before)}
      {!plain &&
        groups.map((g, i) => {
          const last = g[g.length - 1].d;
          return g.length > 1 || last.failed ? null : title(last.events[0].id, Math.max(0, g[0].x - 6), roomAfter(i), last.events[0]);
        })}

      {/* Without a service there are no versions to name, only the changes themselves. */}
      {!row.service &&
        others.map((g, i) => g.length === 1 && title(g[0].e.id, Math.max(0, g[0].x - 5), (others[i + 1]?.[0].x ?? width) - g[0].x, g[0].e, g[0].e.title))}

      {others.map((g) => {
        const { e } = g[0];
        const rank = ranks.get(e.id);
        const failed = g.filter((m) => isBroken(m.e.status)).length;
        const grow = g.some((m) => m.e.id === hovered) && "scale-135";
        return (
          <Mark
            key={e.id}
            x={g[0].x}
            text={g.length > 1
              ? `${g.length} other changes${failed ? `, ${failed} failed` : ""}`
              : `${e.title}${failed ? ", failed" : ""}, ${dateTime(e.ts)}`}
            events={g.map((m) => m.e)}
            faded={faded(g.map((m) => m.e))}
            onHover={onHover}
            onClick={() => (g.length > 1 ? onZoom(...around(g.map((m) => Date.parse(m.e.ts)))) : onSelect(e))}
          >
            {rank ? <Rank n={rank} failed={failed > 0} /> : failed ? (
              <span className={cn("rounded-[5px] transition-transform group-hover/dot:scale-135", RING, grow)}><FailedDot square /></span>
            ) : (
              <span className={cn("size-2.5 rounded-[3px] bg-muted-foreground transition-transform group-hover/dot:scale-135", RING, grow)} />
            )}
          </Mark>
        );
      })}

      {groups.map((g) => {
        const events = g.flatMap((m) => m.d.events);
        const { d } = g[g.length - 1];
        const e = d.events[0];
        const rank = rankOf(d);
        const grow = events.some((o) => o.id === hovered) && "scale-135";
        const clusters = d.events.length > 1 ? `, on ${d.events.length} clusters` : "";
        return (
          <Mark
            key={e.id}
            x={(g[0].x + g[g.length - 1].x) / 2}
            text={
              g.length > 1
                ? `${g.length} deploys${g.some((m) => m.d.failed) ? `, ${g.filter((m) => m.d.failed).length} failed` : ""}. Select to zoom in.`
                : `${titleOf(e)} (${versionLabel(e)}). ${whatHappened(e)}${clusters} ${dateTime(e.ts)}${e.actor ? ` by ${e.actor}` : ""}`
            }
            events={events}
            faded={faded(events)}
            onHover={onHover}
            onClick={() => (g.length > 1 ? onZoom(...around(g.map((m) => m.d.at))) : onSelect(e))}
          >
            {g.length > 1 ? (
              <span
                style={heat(e.ts)}
                className={cn(
                  "h-5 min-w-5 rounded-full bg-(--heat) px-1.5 text-center text-xs leading-5 font-bold text-(--heat-text) transition-transform group-hover/dot:scale-115",
                  g.some((m) => m.d.failed) ? "shadow-[0_0_0_2px_var(--background),0_0_0_4px_var(--failed)]" : RING,
                )}
              >
                {g.length}
              </span>
            ) : rank ? (
              <Rank n={rank} failed={d.failed} />
            ) : d.failed ? (
              <span className={cn("rounded-full transition-transform group-hover/dot:scale-115", RING, grow)}><FailedDot /></span>
            ) : (
              <span
                style={heat(e.ts)}
                className={cn(
                  "size-3 rounded-full transition-transform group-hover/dot:scale-135",
                  d.progress ? "bg-background shadow-[0_0_0_3px_var(--background),inset_0_0_0_2.5px_var(--heat)]" : `bg-(--heat) ${RING}`,
                  grow,
                )}
              />
            )}
          </Mark>
        );
      })}
    </div>
  );
}

/** A stretch of time that spreads these moments out. */
function around(moments: number[]): [number, number] {
  const [a, b] = [Math.min(...moments), Math.max(...moments)];
  const pad = Math.max((b - a) * 0.3, 60_000);
  return [a - pad, b + pad];
}

/** A likely cause, numbered like in the panel beside the lines. */
function Rank({ n, failed }: { n: number; failed?: boolean }) {
  return (
    <span className={cn("h-5 min-w-5 rounded-full bg-foreground px-1.5 text-center text-xs leading-5 font-bold text-background", failed ? "shadow-[0_0_0_2px_var(--background),0_0_0_4px_var(--failed)]" : RING)}>
      {n}
    </span>
  );
}

function Mark({ x, text, events, faded, onHover, onClick, children }: {
  x: number;
  text: string;
  events: Event[];
  faded: boolean;
  onHover: (id?: string) => void;
  onClick: () => void;
  children: React.ReactNode;
}) {
  return (
    <Hint text={text}>
      <button
        type="button"
        tabIndex={-1}
        style={{ left: x }}
        onMouseEnter={() => onHover(events[0].id)}
        onMouseLeave={() => onHover()}
        onClick={onClick}
        className={cn(SPOT, faded && "opacity-25")}
      >
        {children}
      </button>
    </Hint>
  );
}

/** Names the open alert above its line, on whichever side has room. */
function AlertName({ alerts, left, onInvestigate }: {
  alerts: AlertSpan<Event>[];
  left: number;
  onInvestigate: (alert: Event) => void;
}) {
  const more = alerts.length - 1;
  return (
    <button
      type="button"
      tabIndex={-1}
      onClick={() => onInvestigate(alerts[0].event)}
      style={left > 50 ? { right: `${100 - left}%` } : { left: `${left}%` }}
      className={cn(
        "absolute -top-5 z-20 max-w-full max-sm:hidden cursor-pointer truncate text-[13px] font-semibold text-failed underline-offset-4 hover:underline",
        left > 50 ? "-mr-1.5" : "-ml-1.5",
      )}
    >
      {alerts[0].event.title}
      {more > 0 && ` and ${more} more`}
    </button>
  );
}
