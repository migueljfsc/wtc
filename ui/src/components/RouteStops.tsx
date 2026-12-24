import { AgePill } from "@/components/AgePill";
import { useHeat } from "@/lib/useHeat";
import type { StepState } from "@/lib/steps";
import { cn } from "@/lib/utils";

export interface Stop {
  label: string;
  ts?: string;
  state: StepState | "missing";
  note?: string;
  href?: string;
  title?: string;
}

/**
 * A change's route, one column per stop. The furthest stop it reached is solid;
 * a stretch next to a missing stop is dotted because nothing proves it.
 */
export function RouteStops({ stops }: { stops: Stop[] }) {
  const heat = useHeat();
  const current = stops.map((s) => s.state).lastIndexOf("done");
  return (
    <ol className="grid" style={{ gridTemplateColumns: `repeat(${stops.length}, minmax(0, 1fr))` }}>
      {stops.map((stop, i) => {
        const previous = stops[i - 1];
        const known = previous?.ts && stop.ts && previous.state !== "missing" && stop.state !== "missing";
        return (
          <li key={stop.label} className="relative px-1 text-center">
            {previous && (
              <span
                aria-hidden
                style={
                  known
                    ? {
                        ...heat(stop.ts!),
                        background: `linear-gradient(90deg, ${(heat(previous.ts!) as Record<string, string>)["--heat"]}, var(--heat))`,
                        animationDelay: `${(i - 1) * 140}ms`,
                      }
                    : undefined
                }
                className={cn(
                  "absolute top-3 right-1/2 w-full",
                  known ? "route-line h-[3px] -translate-y-1/2" : "border-t-2 border-dotted border-wait",
                )}
              />
            )}
            <span className="relative z-1 inline-block rounded-full bg-background">
              {stop.ts && stop.state !== "missing" ? (
                <AgePill
                  ts={stop.ts}
                  current={i === current}
                  tone={stop.state === "failed" ? "failed" : undefined}
                />
              ) : (
                <span className="inline-block rounded-full bg-raised px-2.5 py-0.5 text-[13px] text-muted-foreground">
                  Missing
                </span>
              )}
            </span>
            <span
              className={cn("mt-1.5 block font-medium", stop.state === "failed" && "text-failed")}
            >
              {stop.href ? (
                <a
                  href={stop.href}
                  target="_blank"
                  rel="noreferrer"
                  title={stop.title}
                  className={cn("underline-offset-4 hover:underline", stop.state !== "failed" && "text-primary")}
                >
                  {stop.label}
                </a>
              ) : (
                <span title={stop.title}>{stop.label}</span>
              )}
            </span>
            {stop.note && <span className="block text-[13px] text-muted-foreground">{stop.note}</span>}
          </li>
        );
      })}
    </ol>
  );
}
