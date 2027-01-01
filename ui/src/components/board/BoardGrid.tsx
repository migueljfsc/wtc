import { useState } from "react";
import { Link } from "react-router-dom";
import { AgePill } from "@/components/AgePill";
import { byServices, cells, type Cell, type Group, type Row } from "@/lib/board";
import { isPreview } from "@/lib/envOrder";
import { shortSha } from "@/lib/format";
import { useHeat } from "@/lib/useHeat";
import { useScopedLink } from "@/lib/useScopedLink";
import { cn } from "@/lib/utils";

// One template for the header, the rows and the bands behind them. On phones
// the change's name takes its own line above the stops.
const GRID =
  "grid gap-x-1.5 grid-cols-[repeat(var(--stops),minmax(4.75rem,1fr))] sm:grid-cols-[minmax(13rem,2.4fr)_repeat(var(--stops),minmax(5.5rem,1fr))]";

function Stop({ cell, previous, env, current, now }: {
  cell: Cell;
  previous?: Cell;
  /** Left out for the build. */
  env?: string;
  current: boolean;
  now?: number;
}) {
  const heat = useHeat(now);
  const joined = !!previous?.state && !!cell.state;
  const known = joined && !!cell.ts && !!previous.ts && cell.state !== "waiting";
  const troubled = cell.state === "failed" || cell.state === "progress";
  const caption = !cell.state
    ? `Not in ${env ?? "a build"}`
    : troubled || !env
      ? cell.label
      : cell.state === "waiting"
        ? `Waiting for ${env}`
        : `${cell.label} in ${env}`;
  return (
    <div className="relative flex flex-col items-center py-2.5 text-center">
      {joined && (
        <span
          aria-hidden
          style={known ? heat(cell.ts!) : undefined}
          className={cn(
            "absolute top-5.5 right-1/2 w-[calc(100%+0.375rem)]",
            known ? "route-line h-[3px] -translate-y-1/2 bg-(--heat) opacity-60" : "border-t-2 border-dotted border-wait",
          )}
        />
      )}
      {cell.state && (
        <span className="relative z-1 rounded-full bg-background">
          {cell.ts ? (
            <AgePill ts={cell.ts} now={now} current={current} tone={cell.state === "failed" ? "failed" : undefined} />
          ) : cell.state === "unseen" ? (
            <span className="my-1.5 block size-3 rounded-full border-2 border-wait" />
          ) : (
            <span className="inline-block rounded-full bg-raised px-2.5 py-0.5 text-[13px] whitespace-nowrap text-muted-foreground">
              {cell.label}
            </span>
          )}
        </span>
      )}
      {/* An ordinary stop needs no caption: its column already says it all. */}
      <span className={troubled ? cn("mt-1 text-[13px] font-medium", cell.state === "failed" && "text-failed") : "sr-only"}>
        {caption}
      </span>
    </div>
  );
}

function BoardRow({ row, columns, now, selected, more = 0, open, onMore }: {
  row: Row;
  columns: string[];
  now?: number;
  selected: boolean;
  /** How many other changes to the same services there are, which onMore shows. */
  more?: number;
  open?: boolean;
  onMore?: () => void;
}) {
  const link = useScopedLink();
  const { change } = row;
  const stops = cells(row, columns);
  const furthest = stops.map((c) => c.state).lastIndexOf("done");
  // What prod ran before is history, so it stays quiet.
  const quiet = row.group === "replaced" || row.group === "elsewhere" || (row.group === "reached" && !row.running);
  const previews = change.stages
    .filter((s) => isPreview(s.env!))
    .map((s) => (s.status === "failed" || s.status === "degraded" ? `failed in ${s.env}` : s.env));
  const name = change.services.join(", ") || change.title || shortSha(change.sha);
  return (
    <li className={cn(GRID, "relative rounded-xl transition-colors hover:bg-foreground/5", selected && "bg-foreground/5")}>
      <div className="col-span-full min-w-0 px-3 pt-2.5 leading-snug sm:col-span-1 sm:py-2">
        {/* Stretched over the row, so the whole row opens the change. */}
        <div className="flex items-baseline gap-2">
          <Link
            to={link("/", { change: change.sha })}
            aria-current={selected || undefined}
            className="min-w-0 truncate text-[15px] font-semibold after:absolute after:inset-0 after:z-2 after:rounded-xl focus-visible:outline-none focus-visible:after:outline-2 focus-visible:after:-outline-offset-2 focus-visible:after:outline-ring"
          >
            {name}
            {/* Tells rows of the same service apart in a list of links. */}
            <span className="sr-only">, {shortSha(change.sha)}</span>
          </Link>
          {more > 0 && (
            <button
              type="button"
              aria-expanded={open}
              aria-label={open ? `Show fewer changes to ${name}` : `Show ${more} more ${more === 1 ? "change" : "changes"} to ${name}`}
              onClick={onMore}
              className="relative z-3 shrink-0 text-[13px] font-medium text-primary underline-offset-4 hover:underline"
            >
              {open ? "Show fewer" : `${more} more`}
            </button>
          )}
        </div>
        <p className="truncate text-[13px] text-muted-foreground" title={change.title}>
          {[change.title !== name && change.title, change.author && `by ${change.author}`, previews.join(", "), shortSha(change.sha)]
            .filter(Boolean)
            .join(", ")}
        </p>
      </div>
      {stops.map((cell, i) => (
        <Stop
          key={i}
          cell={cell}
          previous={stops[i - 1]}
          env={i === 0 ? undefined : columns[i - 1]}
          current={i === furthest && !quiet}
          now={now}
        />
      ))}
    </li>
  );
}

// Trouble comes before history. Long groups open on demand.
const GROUPS: { group: Group; title: (target?: string) => string; first: number; fold?: boolean }[] = [
  { group: "waiting", title: (t) => `Waiting for ${t}`, first: 20, fold: true },
  { group: "absent", title: (t) => `In services that ${t} doesn’t have`, first: 4, fold: true },
  { group: "stopped", title: () => "Stopped", first: 20 },
  { group: "reached", title: (t) => `Reached ${t}`, first: 12 },
  { group: "elsewhere", title: () => "Only for other environments", first: 4 },
  { group: "undeployed", title: () => "Not deployed yet", first: 4, fold: true },
  { group: "replaced", title: () => "Replaced by a newer change", first: 0 },
  { group: "all", title: () => "Newest first", first: 20 },
];

function BoardGroup({ title, rows, first, fold, selected, ...rest }: {
  title: string;
  rows: Row[];
  first: number;
  /** One entry for all changes to the same services. */
  fold: boolean;
  columns: string[];
  now?: number;
  selected?: string;
}) {
  const [open, setOpen] = useState(false);
  const entries = fold ? byServices(rows) : rows.map((r) => [r]);
  const shown = open ? entries : entries.slice(0, first);
  return (
    <section className="relative">
      <div className="flex flex-wrap items-baseline gap-x-3 px-3 pt-5 pb-1">
        <h2 className="font-semibold">{title}</h2>
        {entries.length > first && (
          <button
            type="button"
            aria-expanded={open}
            onClick={() => setOpen((v) => !v)}
            className="text-[13px] font-medium text-primary underline-offset-4 hover:underline"
          >
            {open ? "Show fewer" : `Show all ${entries.length}${fold ? " services" : ""}`}
          </button>
        )}
      </div>
      <ul>
        {shown.map((entry) => (
          <BoardEntry key={entry[0].change.sha} rows={entry} selected={selected} {...rest} />
        ))}
      </ul>
    </section>
  );
}

/** The newest of some changes, and the others on demand or when one of them is selected. */
function BoardEntry({ rows, selected, ...rest }: {
  rows: Row[];
  columns: string[];
  now?: number;
  selected?: string;
}) {
  const [asked, setAsked] = useState<boolean>();
  const open = asked ?? rows.slice(1).some((r) => r.change.sha === selected);
  return (open ? rows : rows.slice(0, 1)).map((row, i) => (
    <BoardRow
      key={row.change.sha}
      row={row}
      selected={row.change.sha === selected}
      more={i === 0 ? rows.length - 1 : 0}
      open={open}
      onMore={() => setAsked(!open)}
      {...rest}
    />
  ));
}

/** Changes against stages. Scrolls inside itself when there are many envs. */
export function BoardGrid({ rows, columns, target, now, selected }: {
  rows: Row[];
  columns: string[];
  target?: string;
  now?: number;
  selected?: string;
}) {
  const heads = ["Build", ...columns];
  const gaps = rows.some((r) => r.group !== "replaced" && cells(r, columns).some((c) => c.state === "unseen"));
  return (
    <>
      <div className="relative -mx-3 overflow-x-auto px-3" style={{ "--stops": heads.length } as React.CSSProperties}>
        <div className="relative min-w-[calc(var(--stops)*5.125rem)] pb-3 sm:min-w-[calc(13rem+var(--stops)*5.875rem)]">
          <div aria-hidden className={cn(GRID, "absolute inset-0")}>
            <span className="rounded-2xl bg-band max-sm:hidden" />
            {heads.map((h) => (
              <span key={h} className={cn("rounded-2xl", h === target ? "bg-band-strong" : "bg-band")} />
            ))}
          </div>
          <div aria-hidden className={cn(GRID, "relative pt-3")}>
            <span className="max-sm:hidden" />
            {heads.map((h) => (
              <span key={h} className={cn("truncate px-2 text-center font-semibold", h !== target && "text-muted-foreground")}>
                {h}
              </span>
            ))}
          </div>
          {GROUPS.map(({ group, title, first, fold = false }) => {
            const members = rows.filter((r) => r.group === group);
            return (
              members.length > 0 && (
                <BoardGroup
                  key={group}
                  title={title(target)}
                  rows={members}
                  first={first}
                  fold={fold}
                  columns={columns}
                  now={now}
                  selected={selected}
                />
              )
            );
          })}
        </div>
      </div>
      {gaps && (
        <p className="mt-4 text-[13px] text-muted-foreground">
          An empty circle on a dotted line means wtc saw nothing there in this time range.
        </p>
      )}
    </>
  );
}
