import { Link } from "react-router-dom";
import { Hint } from "@/components/Hint";
import { useHeat } from "@/lib/useHeat";
import { useScopedLink } from "@/lib/useScopedLink";
import { targetEnv } from "@/lib/envOrder";
import { relativeTime } from "@/lib/format";
import {
  fullVersion,
  nameLabel,
  traceable,
  versionLabel,
  versionSegments,
  whereRef,
  type Cell,
  type Segment,
} from "@/lib/versions";
import { cn } from "@/lib/utils";

export interface VersionRow {
  name?: string;
  cells: Record<string, Cell>;
}

const MAX_CLUSTERS = 4;

function Bar({ segment, now }: { segment: Segment; now?: number }) {
  const heat = useHeat(now);
  const link = useScopedLink();
  const span = { gridColumn: `span ${segment.envs.length}` };

  if (segment.cells.length === 0) {
    return (
      <div style={span} className="flex items-center rounded-xl px-2.5 py-2.5 text-[13px] sm:px-3.5 text-muted-foreground">
        Not deployed
      </div>
    );
  }

  const first = segment.cells[0];
  const newest = segment.cells.reduce((a, b) => (Date.parse(b.ts) > Date.parse(a.ts) ? b : a));
  const label = versionLabel(first);
  return (
    <div
      style={{
        ...heat(newest.ts),
        ...span,
        gridTemplateColumns: `repeat(${segment.envs.length}, minmax(0, 1fr))`,
      }}
      className={cn(
        "grid gap-1.5 rounded-xl py-2",
        segment.behind
          ? "shadow-[inset_0_0_0_1.5px_var(--wait)]"
          : "bg-[color-mix(in_srgb,var(--heat)_20%,var(--background))]",
      )}
    >
      {segment.cells.map((cell, i) => (
        <div key={segment.envs[i]} className="min-w-0 px-2.5 leading-snug sm:px-3.5">
          {/* The version is written once per bar; the bar itself says "same". */}
          <div className="font-semibold">
            {cell.clusters ? (
              cell.clusters.slice(0, MAX_CLUSTERS).map((c) => (
                <Hint key={c.cluster} text={`${c.version} on ${c.cluster}, ${relativeTime(c.ts, now)}`}>
                  <span tabIndex={0} className="block break-words">
                    {nameLabel(c.version)} <span className="font-normal text-muted-foreground">{c.cluster}</span>
                  </span>
                </Hint>
              )).concat(
                cell.clusters.length > MAX_CLUSTERS
                  ? [<span key="more" className="font-normal text-muted-foreground">and {cell.clusters.length - MAX_CLUSTERS} more clusters</span>]
                  : [],
              )
            ) : i === 0 ? (
              <Hint text={fullVersion(segment.cells)}>
                {traceable(cell) ? (
                  <Link to={link("/", { change: whereRef(cell) })} className="block truncate underline-offset-4 hover:underline">
                    {label}
                  </Link>
                ) : (
                  <span tabIndex={0} className="block truncate">{label}</span>
                )}
              </Hint>
            ) : (
              <span className="sr-only">{label}</span>
            )}
            {i === 0 && !cell.clusters && segment.chart && (
              <span className="block truncate text-[13px] font-normal text-muted-foreground">chart {segment.chart}</span>
            )}
            {i > 0 && <>&nbsp;</>}
          </div>
          <div className={cn("text-[13px]", segment.behind && "text-muted-foreground")}>
            {segment.behind && "Behind, "}
            {relativeTime(cell.ts, now)}
          </div>
        </div>
      ))}
    </div>
  );
}

/**
 * One bar per version across envs. Neighbours on the same version join up, so a
 * broken bar is a difference. Scrolls inside itself when there are many envs.
 */
export function VersionBars({ envs, rows, now }: { envs: string[]; rows: VersionRow[]; now?: number }) {
  const link = useScopedLink();
  const target = targetEnv(envs);
  const named = rows.some((r) => r.name);
  return (
    <div className="relative overflow-x-auto pb-2 [--env:8.25rem] [--name:7rem] [--name-max:18rem] max-[620px]:[--env:5.25rem] max-[620px]:[--name:5.5rem] max-[620px]:[--name-max:7rem]">
      <div
        className="grid min-w-full gap-1.5"
        style={{
          gridTemplateColumns: `${named ? "fit-content(var(--name-max)) " : ""}repeat(${envs.length}, minmax(var(--env), 1fr))`,
        }}
      >
        {named && <span className="sticky left-0 z-10 bg-background" />}
        {envs.map((env) => (
          <span
            key={env}
            className={cn("truncate px-2.5 pb-1 sm:px-3.5 font-semibold", env !== target && "text-muted-foreground")}
          >
            {env}
          </span>
        ))}
        {rows.map((row) => (
          <div key={row.name ?? "row"} className="contents">
            {named && (
              <Link
                to={link("/services", { svc: row.name ?? "" })}
                title={row.name}
                className="sticky left-0 z-10 flex min-w-(--name) items-center self-stretch bg-background pr-3 text-[15px] leading-snug font-semibold max-[620px]:text-[13px] underline-offset-4 hover:underline"
              >
                <span className="line-clamp-3 min-w-0 wrap-break-word">{row.name}</span>
              </Link>
            )}
            {versionSegments(envs, row.cells).map((segment) => (
              <Bar key={segment.envs[0]} segment={segment} now={now} />
            ))}
          </div>
        ))}
      </div>
    </div>
  );
}
