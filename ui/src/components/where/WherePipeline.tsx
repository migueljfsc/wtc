import type { components } from "@/api/schema";
import { Notice } from "@/components/Page";
import { RouteStops, type Stop } from "@/components/RouteStops";
import { orderEnvs } from "@/lib/envOrder";
import { duration } from "@/lib/format";

type WhereReport = components["schemas"]["WhereReport"];
type Event = components["schemas"]["Event"];

function toStop(label: string, event: Event | null | undefined, note?: string): Stop {
  if (!event) return { label, state: "missing" };
  return {
    label: event.status === "failed" ? `${label} failed` : label,
    ts: event.ts,
    state: event.status === "failed" ? "failed" : "done",
    note,
    href: event.url || undefined,
    title: event.title,
  };
}

export function WherePipeline({ report }: { report: WhereReport }) {
  const build = report.builds?.[0];
  const byEnv = new Map((report.envs ?? []).map((e) => [e.env, e]));
  const envs = orderEnvs([...byEnv.keys()]).map((name) => byEnv.get(name)!);
  // Already said by the notice above the list.
  const notes = (report.notes ?? []).filter((n) => n !== "not applied to any environment yet");
  const builds = report.builds?.length ?? 0;

  return (
    <div className="space-y-6">
      {report.sha && (
        <p className="text-muted-foreground">
          Commit <span className="font-semibold text-foreground">{report.sha.slice(0, 12)}</span>
          {builds > 1 && `, built ${builds} times (latest shown)`}
        </p>
      )}

      {envs.length === 0 && report.sha && (
        <Notice>
          {build?.status === "failed"
            ? "The build failed, so this commit hasn’t been deployed anywhere."
            : "This commit hasn’t been deployed to any environment yet."}
        </Notice>
      )}

      {envs.length > 0 && (
        <ul className="space-y-1.5">
          {envs.map((e) => (
            <li
              key={e.env}
              className="grid items-center gap-x-4 gap-y-4 rounded-2xl bg-band px-4 py-5 sm:grid-cols-[8rem_minmax(0,1fr)]"
            >
              <h2 className="truncate text-[15px] font-semibold" title={e.env}>{e.env}</h2>
              <RouteStops
                stops={[
                  toStop("Built", build),
                  toStop("Merged", e.intent),
                  toStop(
                    "Deployed",
                    e.applied,
                    typeof e.lag_ms === "number" ? `${duration(e.lag_ms)} after merge` : undefined,
                  ),
                ]}
              />
              {e.unknown && e.unknown.length > 0 && (
                <p className="text-[13px] text-muted-foreground sm:col-start-2">
                  What’s missing: {e.unknown.join(", ")}
                </p>
              )}
            </li>
          ))}
        </ul>
      )}

      {notes.length > 0 && (
        <ul className="space-y-1 text-muted-foreground">
          {notes.map((n) => (
            <li key={n}>{n}</li>
          ))}
        </ul>
      )}
    </div>
  );
}
