import type { components } from "@/api/schema";
import { Hint } from "@/components/Hint";
import { labelled, ticks } from "@/lib/bars";
import { shortDate } from "@/lib/format";

type ActivityStats = components["schemas"]["ActivityStats"];

const LABELS = 8;

/** Events per day, one column each, with the failed ones on top. */
export function ActivityChart({ data: { buckets } }: { data: ActivityStats }) {
  const scale = ticks(Math.max(0, ...buckets.map((b) => b.total)));
  const top = scale[scale.length - 1];
  const share = (n: number) => `${(n / top) * 100}%`;
  return (
    <figure className="text-[13px] text-muted-foreground">
      <div className="relative ml-10 h-44">
        {scale.map((n) => (
          <div key={n} aria-hidden style={{ bottom: share(n) }} className="absolute inset-x-0 border-t border-border">
            <span className="absolute right-full -translate-y-1/2 pr-2 tabular-nums">{n.toLocaleString()}</span>
          </div>
        ))}
        <ul className="absolute inset-0 flex">
          {buckets.map((b) => (
            <li key={b.ts} className="h-full min-w-0 flex-1">
              <Hint text={`${shortDate(b.ts)}: ${b.total.toLocaleString()} event${b.total === 1 ? "" : "s"}${b.failed > 0 ? `, ${b.failed.toLocaleString()} failed` : ""}`}>
                <span className="flex h-full flex-col items-center justify-end gap-0.5 transition-colors hover:bg-band">
                  {b.failed > 0 && <span style={{ height: share(b.failed) }} className="min-h-0.5 w-[65%] rounded-t-[4px] bg-failed" />}
                  {b.total > b.failed && (
                    <span style={{ height: share(b.total - b.failed) }} className={`w-[65%] bg-[color-mix(in_srgb,var(--primary)_70%,var(--background))] ${b.failed > 0 ? "" : "rounded-t-[4px]"}`} />
                  )}
                </span>
              </Hint>
            </li>
          ))}
        </ul>
      </div>
      <div aria-hidden className="relative mt-1.5 ml-10 h-5">
        {labelled(buckets.length, LABELS).map((i, nth) => (
          <span
            key={i}
            style={{ left: `${((i + 0.5) / buckets.length) * 100}%` }}
            className={`absolute -translate-x-1/2 whitespace-nowrap ${nth % 2 ? "max-sm:hidden" : ""}`}
          >
            {shortDate(buckets[i].ts)}
          </span>
        ))}
      </div>
      <figcaption className="mt-2 flex justify-center gap-5">
        <span className="flex items-center gap-1.5"><span className="size-2.5 rounded-full bg-[color-mix(in_srgb,var(--primary)_70%,var(--background))]" />Other events</span>
        <span className="flex items-center gap-1.5"><span className="size-2.5 rounded-full bg-failed" />Failed</span>
      </figcaption>
    </figure>
  );
}
