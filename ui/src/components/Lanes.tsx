import { Link } from "react-router-dom";
import { X } from "lucide-react";
import type { components } from "@/api/schema";
import { Hint } from "@/components/Hint";
import { changeRef } from "@/lib/board";
import { isEphemeral, orderEnvs, targetEnv } from "@/lib/envOrder";
import { dateTime, duration } from "@/lib/format";
import { position, ticks } from "@/lib/timeAxis";
import { useHeat } from "@/lib/useHeat";
import { investigate, useScopedLink } from "@/lib/useScopedLink";
import { versionLabel } from "@/lib/versions";
import { cn } from "@/lib/utils";

type Event = components["schemas"]["Event"];

const broken = (status: string) => status === "failed" || status === "degraded";

/**
 * Deploys on a time axis, one lane per env in promotion order, with alerts drawn
 * across all of them. Hidden from assistive tech: the page lists the same events.
 */
export function Lanes({ deploys, alerts, from, to, now }: {
  deploys: Event[];
  alerts: Event[];
  from: number;
  to: number;
  now?: number;
}) {
  const heat = useHeat(now);
  const link = useScopedLink();
  const seen = [...new Set(deploys.map((e) => e.env))].filter((e): e is string => !!e);
  const lasting = orderEnvs(seen.filter((e) => !isEphemeral(e)));
  const target = targetEnv(lasting);
  const lanes = [
    ...lasting.map((env) => ({ name: env, events: deploys.filter((e) => e.env === env) })),
    ...(seen.some(isEphemeral) ? [{ name: "Previews", events: deploys.filter((e) => e.env && isEphemeral(e.env)) }] : []),
  ];

  return (
    <div aria-hidden className="grid grid-cols-[5.5rem_minmax(0,1fr)] text-[13px]">
      <div className="grid auto-rows-[2.75rem] gap-1.5">
        {lanes.map((l) => (
          <span key={l.name} className={cn("flex items-center truncate pr-3 font-semibold", l.name !== target && "text-muted-foreground")}>
            {l.name}
          </span>
        ))}
      </div>
      <div>
        <div className="relative">
          <div className="grid auto-rows-[2.75rem] gap-1.5">
            {lanes.map((l) => (
              <div key={l.name} className={cn("rounded-xl", l.name === target ? "bg-band-strong" : "bg-band")} />
            ))}
          </div>

          {alerts.map((a) => {
            const open = a.status !== "succeeded";
            const end = open ? to : Date.parse(a.ts);
            const start = open ? Date.parse(a.ts) : end - (a.duration_ms ?? 0);
            const left = position(Math.max(start, from), from, to);
            const right = position(Math.min(end, to), from, to);
            if (left === undefined || right === undefined || end < from) return null;
            return (
              <div
                key={a.id}
                style={{ left: `${left}%`, width: `max(2px, ${right - left}%)` }}
                className={cn(
                  "absolute inset-y-0 border-l-2",
                  open ? "border-alert bg-[color-mix(in_srgb,var(--alert)_12%,transparent)]" : "border-wait bg-[color-mix(in_srgb,var(--wait)_14%,transparent)]",
                )}
              >
                <Hint text={`${a.title}, ${open ? "still firing" : `resolved after ${duration(end - start)}`}`}>
                  <Link
                    to={link("/timeline", investigate(a))}
                    tabIndex={-1}
                    className="absolute -top-3 -left-[13px] grid size-6 place-items-center"
                  >
                    <span className={cn("size-3 rotate-45 rounded-[2px]", open ? "bg-alert" : "bg-wait")} />
                  </Link>
                </Hint>
              </div>
            );
          })}

          <div className="pointer-events-none absolute inset-0 grid auto-rows-[2.75rem] gap-1.5">
            {lanes.map((l) => (
              <div key={l.name} className="relative">
                {l.events.map((e) => {
                  const left = position(Date.parse(e.ts), from, to);
                  if (left === undefined) return null;
                  const failed = broken(e.status);
                  const ref = changeRef(e);
                  const dot = (
                    <span
                      className={cn(
                        "grid size-3.5 place-items-center rounded-full shadow-[0_0_0_2px_var(--background)] transition-transform group-hover:scale-135",
                        failed ? "size-4 bg-failed text-background" : "bg-(--heat)",
                      )}
                    >
                      {failed && <X className="size-3" strokeWidth={3.5} />}
                    </span>
                  );
                  const spot = "group pointer-events-auto absolute top-1/2 grid size-6 -translate-1/2 place-items-center";
                  const at = { ...heat(e.ts), left: `${left}%` };
                  return (
                    <Hint
                      key={e.id}
                      text={`${versionLabel(e)} ${failed ? "failed in" : "to"} ${e.env}, ${dateTime(e.ts)}`}
                    >
                      {ref ? (
                        <Link to={link("/", { change: ref })} tabIndex={-1} style={at} className={spot}>{dot}</Link>
                      ) : (
                        <span style={at} className={spot}>{dot}</span>
                      )}
                    </Hint>
                  );
                })}
              </div>
            ))}
          </div>

        </div>

        <div className="relative mt-2 h-5 text-muted-foreground">
          {ticks(from, to, 8).map((t) => {
            const left = position(t.at, from, to)!;
            // The ends would stick out of the plot.
            return left < 3 || left > 97 ? null : (
              <span key={t.at} style={{ left: `${left}%` }} className="absolute -translate-x-1/2 whitespace-nowrap max-sm:even:hidden">
                {t.label}
              </span>
            );
          })}
        </div>
      </div>
    </div>
  );
}
