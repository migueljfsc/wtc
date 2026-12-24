import { Link } from "react-router-dom";
import { Notice } from "@/components/Page";
import { useOpenAlerts } from "@/lib/queries";
import { relativeTime } from "@/lib/format";
import { investigate, useScopedLink } from "@/lib/useScopedLink";

const SHOWN = 3;

/**
 * Alerts that are firing now, whatever the time range is: an old alert that is
 * still open is still a problem.
 */
export function OpenAlerts({ env, service }: { env: string; service: string }) {
  const alerts = useOpenAlerts(env, service);
  const link = useScopedLink();
  if (alerts.error) {
    return <Notice tone="failed">Open alerts didn’t load. Check that the wtc server is reachable, then reload the page.</Notice>;
  }
  const { events = [], next_cursor: more } = alerts.data ?? {};
  if (events.length === 0) return null;
  const rest = events.length - SHOWN;
  // Only the filters this list uses, so the timeline shows the same alerts.
  const all = new URLSearchParams({ kind: "alert", status: "started", range: "90d" });
  if (env) all.set("env", env);
  if (service) all.set("service", service);
  return (
    <section aria-label="Open alerts" className="mb-5 space-y-1.5">
      {events.slice(0, SHOWN).map((a) => (
        <Link
          key={a.id}
          to={link("/timeline", investigate(a))}
          className="flex flex-wrap items-center gap-x-3 gap-y-0.5 rounded-2xl bg-alert-bg px-4 py-3 transition-shadow hover:shadow-[inset_0_0_0_1.5px_var(--alert)]"
        >
          <span aria-hidden className="size-2.5 shrink-0 rotate-45 rounded-[2px] bg-alert" />
          <span className="min-w-0 font-semibold break-words">{a.title}</span>
          <span className="text-alert-text">Firing now, started {relativeTime(a.ts)}</span>
          <span className="ml-auto font-semibold">Investigate</span>
        </Link>
      ))}
      {rest > 0 && (
        <Link
          to={`/timeline?${all}`}
          className="inline-block px-4 py-1 font-medium text-primary underline-offset-4 hover:underline"
        >
          {rest}{more ? "+" : ""} more open {rest === 1 ? "alert" : "alerts"} in the timeline
        </Link>
      )}
    </section>
  );
}
