import { Link } from "react-router-dom";
import { Hint } from "@/components/Hint";
import { dateTime, duration, shortSha } from "@/lib/format";
import type { Delivery } from "@/lib/serviceStats";
import { median } from "@/lib/serviceStats";
import { useScopedLink } from "@/lib/useScopedLink";

const SHOWN = 16;

/** Build-to-prod time, one column per change, with the median as a reference. */
export function DeliveryChart({ deliveries, target }: { deliveries: Delivery[]; target: string }) {
  const link = useScopedLink();
  const shown = deliveries.slice(-SHOWN);
  const top = Math.max(...shown.map((d) => d.ms), 1);
  const slowest = shown.findIndex((d) => d.ms === top);
  const typical = median(shown.map((d) => d.ms)) ?? 0;
  return (
    <figure>
      <div className="relative mt-6 h-32">
        <ul className="flex h-full items-end gap-0.5 border-b border-border">
          {shown.map(({ change, ms }, i) => {
            const at = change.stages?.find((s) => s.env === target)?.ts;
            return (
              <li key={change.sha} className="group relative flex h-full flex-1 items-end justify-center">
                <Hint text={`${shortSha(change.sha)} took ${duration(ms)}${at ? `, in ${target} ${dateTime(at)}` : ""}`}>
                  <Link
                    to={link("/", { change: change.sha })}
                    aria-label={`${shortSha(change.sha)}, ${duration(ms)}`}
                    className="flex h-32 w-full min-w-2 items-end justify-center"
                  >
                    <span
                      style={{ height: `${Math.max(2, (ms / top) * 100)}%` }}
                      className="block w-full max-w-6 min-w-2 rounded-t-[4px] bg-primary opacity-70 transition-opacity group-hover:opacity-100"
                    />
                  </Link>
                </Hint>
                {/* The slowest and the newest carry their number; the rest have it on hover. */}
                {(i === slowest || i === shown.length - 1) && (
                  <span
                    aria-hidden
                    style={{ bottom: `calc(${Math.max(2, (ms / top) * 100)}% + 2px)` }}
                    className="pointer-events-none absolute text-[13px] whitespace-nowrap"
                  >
                    {duration(ms)}
                  </span>
                )}
              </li>
            );
          })}
        </ul>
        <div
          aria-hidden
          style={{ bottom: `${(typical / top) * 100}%` }}
          className="pointer-events-none absolute inset-x-0 border-t-[1.5px] border-dashed border-muted-foreground"
        />
      </div>
      <figcaption className="mt-1.5 flex justify-between text-[13px] text-muted-foreground">
        <span>Older</span>
        <span>Dashed: median, {duration(typical)}</span>
        <span>Newest</span>
      </figcaption>
    </figure>
  );
}
