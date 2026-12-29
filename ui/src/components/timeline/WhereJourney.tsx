import type { components } from "@/api/schema";
import { AgePill } from "@/components/AgePill";
import { orderEnvs } from "@/lib/envOrder";
import { duration, relativeTime } from "@/lib/format";
import { step } from "@/lib/steps";
import { versionLabel } from "@/lib/versions";

type WhereReport = components["schemas"]["WhereReport"];

/** Where this change has got to, one line per env. The change panel has the full route. */
export function WhereJourney({ report }: { report: WhereReport }) {
  // Servers ≤ v0.20.0 marshalled empty lists as null (fixed since); guard so
  // one skewed API version can't take down the whole timeline page.
  const byEnv = new Map((report.envs ?? []).map((e) => [e.env, e]));
  const envs = orderEnvs([...byEnv.keys()]).map((name) => byEnv.get(name)!);
  return (
    <div className="space-y-3">
      {envs.length === 0 ? (
        <p className="text-muted-foreground">Not deployed to any environment yet.</p>
      ) : (
        <ul className="space-y-2">
          {envs.map((e) => (
            <li key={e.env} className="flex items-center gap-3">
              {e.applied ? (
                <AgePill ts={e.applied.ts} tone={step("deploy", e.applied.status).state === "failed" ? "failed" : undefined} />
              ) : (
                <span className="min-w-11 rounded-full bg-band px-2.5 py-0.5 text-center text-[13px] text-muted-foreground">
                  Waiting
                </span>
              )}
              <span className="font-medium">
                {e.applied?.url ? (
                  <a
                    href={e.applied.url}
                    target="_blank"
                    rel="noreferrer"
                    className="text-primary underline-offset-4 hover:underline"
                  >
                    {e.env}
                  </a>
                ) : (
                  e.env
                )}
              </span>
              <span className="text-muted-foreground">
                {!e.applied
                  ? "Merged, not deployed"
                  : e.removed
                  ? `Removed ${relativeTime(e.removed.ts)}`
                  : e.rolled_back
                  ? `Rolled back ${relativeTime(e.rolled_back.ts)}`
                  : e.replaced
                  ? `Replaced ${relativeTime(e.replaced.ts)}${e.replaced.deployed ? ` by ${versionLabel(e.replaced)}` : ""}`
                  : e.again
                  ? `Brought back ${relativeTime(e.again.ts)}`
                  : step("deploy", e.applied.status).state !== "done"
                    ? step("deploy", e.applied.status).label
                    : typeof e.lag_ms === "number" && `${duration(e.lag_ms)} after merge`}
              </span>
            </li>
          ))}
        </ul>
      )}
      {report.notes?.map((n) => (
        <p key={n} className="text-[13px] text-muted-foreground">{n}</p>
      ))}
    </div>
  );
}
