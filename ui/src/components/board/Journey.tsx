import type { components } from "@/api/schema";
import { useHeat } from "@/lib/useHeat";
import { broughtBy, type Change } from "@/lib/board";
import { isPreview, orderEnvs } from "@/lib/envOrder";
import { dateTime, duration, relativeTime } from "@/lib/format";
import { step } from "@/lib/steps";
import { versionLabel } from "@/lib/versions";
import { cn } from "@/lib/utils";

type WhereReport = components["schemas"]["WhereReport"];

interface Leg {
  key: string;
  label: string;
  state: ReturnType<typeof step>["state"] | "missing";
  ts?: string;
  url?: string;
  notes: string[];
  /** What became of it there. */
  since?: string;
  /** The merge that asked for this deploy. */
  merge?: { text: string; url: string };
}

/**
 * A change's route from build to each env, with the time every leg took.
 * `change` is the board's view, preferred because it knows when one of an env's
 * clusters is still failing.
 */
function legs(report: WhereReport, change?: Pick<Change, "build" | "stages">, waitingFor?: string): Leg[] {
  const out: Leg[] = [];
  // The board's own build, so the panel agrees with the row; else the latest.
  const build = change?.build ?? report.builds?.at(-1);
  if (build) {
    const n = report.builds?.length ?? 0;
    out.push({
      key: "build",
      ...step("build", build.status),
      ts: build.ts,
      url: build.url,
      notes: n > 1 ? [`One of ${n} build runs`] : [],
    });
  }
  const byEnv = new Map((report.envs ?? []).map((e) => [e.env, e]));
  const names = [...byEnv.keys()];
  for (const env of [...orderEnvs(names.filter((e) => !isPreview(e))), ...names.filter(isPreview).sort()]) {
    const { applied, intent, removed, rolled_back: back, replaced, again, lag_ms: lag } = byEnv.get(env)!;
    const now = change?.stages?.find((s) => s.env === env) ?? applied;
    if (!now) {
      out.push({
        key: env, label: `Merged for ${env}, not deployed`, state: "missing",
        ts: intent?.ts, url: intent?.url, notes: [],
      });
      continue;
    }
    const ended = removed ?? back;
    if (ended) {
      const after = applied ? Date.parse(ended.ts) - Date.parse(applied.ts) : -1;
      out.push({
        key: env, label: removed ? `Removed from ${env}` : `Rolled back in ${env}`, state: "missing",
        ts: ended.ts, notes: after >= 0 ? [`Deployed ${duration(after)} earlier`] : [],
      });
      continue;
    }
    const { label, state } = step("deploy", now.status);
    const previous = out.filter((l) => l.state !== "missing" && l.ts).pop();
    // The board's time is that of the latest deploy, and the route is about the first.
    const ts = (state === "done" && applied?.ts) || now.ts;
    const gap = previous?.ts && ts ? Date.parse(ts) - Date.parse(previous.ts) : -1;
    const by = broughtBy(env, applied, intent);
    const merged = typeof lag === "number" && lag >= 0 && `${duration(lag)} after its merge`;
    out.push({
      key: env,
      label: label === "Degraded" || label === "Deploy failed" ? `${label} in ${env}` : `${label} to ${env}`,
      state,
      ts,
      url: now.url || applied?.url,
      notes: [
        by && `By ${by}`,
        gap >= 0 && `${duration(gap)} after ${previous!.key === "build" ? "the build" : previous!.key}`,
        merged && !intent?.url && merged,
      ].filter((n): n is string => !!n),
      since: [
        again && `Brought back ${relativeTime(again.ts)}`,
        replaced && `${again ? "replaced" : "Replaced"} ${relativeTime(replaced.ts)}${replaced.deployed ? ` by ${versionLabel(replaced)}` : ""}`,
      ].filter(Boolean).join(", "),
      merge: intent?.url ? { text: merged || "Its merge", url: intent.url } : undefined,
    });
  }
  if (waitingFor && !byEnv.has(waitingFor)) {
    out.push({ key: waitingFor, label: `Waiting for ${waitingFor}`, state: "missing", notes: [] });
  }
  return out;
}

export function Journey({ report, change, waitingFor }: {
  report: WhereReport;
  change?: Change;
  waitingFor?: string;
}) {
  const heat = useHeat();
  const list = legs(report, change, waitingFor);
  return (
    <ol>
      {list.map((leg, i) => (
        <li
          key={leg.key}
          style={leg.ts ? heat(leg.ts) : undefined}
          className="relative flex gap-4 pb-5 last:pb-0"
        >
          {i < list.length - 1 && (
            <span
              aria-hidden
              className={cn(
                "absolute top-4 bottom-[-0.25rem] left-[5px]",
                leg.state === "missing" || list[i + 1].state === "missing"
                  ? "border-l-2 border-dotted border-wait"
                  : "w-0.5 bg-(--heat)",
              )}
            />
          )}
          <span
            aria-hidden
            className={cn(
              "relative mt-1 size-3 shrink-0 rounded-full",
              leg.state === "failed" ? "bg-failed" : leg.state === "missing" ? "border-2 border-wait bg-raised" : "bg-(--heat)",
            )}
          />
          <div className="min-w-0 flex-1">
            <p className={cn("font-semibold", leg.state === "failed" && "text-failed")}>
              {leg.url ? (
                <a href={leg.url} target="_blank" rel="noreferrer" className="underline decoration-1 underline-offset-4 hover:decoration-2">
                  {leg.label}
                </a>
              ) : (
                leg.label
              )}
            </p>
            {(leg.notes.length > 0 || leg.merge) && (
              <p className="text-[13px] text-muted-foreground">
                {leg.notes.join(", ")}
                {leg.merge && (
                  <>
                    {leg.notes.length > 0 && ", "}
                    <a href={leg.merge.url} target="_blank" rel="noreferrer" className="underline underline-offset-3 hover:text-foreground">
                      {leg.merge.text}
                    </a>
                  </>
                )}
              </p>
            )}
            {leg.since && <p className="text-[13px] text-muted-foreground">{leg.since}</p>}
          </div>
          {leg.ts && (
            <time dateTime={leg.ts} title={dateTime(leg.ts)} className="shrink-0 text-[13px] text-muted-foreground">
              {relativeTime(leg.ts)}
            </time>
          )}
        </li>
      ))}
    </ol>
  );
}
