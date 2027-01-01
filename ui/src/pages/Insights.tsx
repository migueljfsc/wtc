import { useMemo } from "react";
import { ActivityChart } from "@/components/dashboard/ActivityChart";
import { EnvHealthCards } from "@/components/dashboard/EnvHealthCards";
import { HeatKey } from "@/components/HeatKey";
import { Figures, Notice, PageHead, SectionTitle } from "@/components/Page";
import { useActivity, useDeployStats, useDORA } from "@/lib/queries";
import { useAggScope } from "@/lib/useAggScope";
import { useScope } from "@/lib/scope";
import { windowEnd } from "@/lib/scopeParams";
import { isPreview, orderEnvs } from "@/lib/envOrder";
import { duration, pct } from "@/lib/format";

const asPct = (f: number) => `${(f * 100).toFixed(1)}%`;
const asMTTR = (s?: number) =>
  s == null ? "—" : s < 3600 ? `${Math.round(s / 60)}m` : `${(s / 3600).toFixed(1)}h`;
const asLead = (s?: number) => (s == null ? "—" : duration(s * 1000));

const RETRY = "Check that the wtc server is reachable, then reload the page.";

export function Insights() {
  const { scope } = useScope();
  const since = scope.since;
  // Only a custom range carries a real end; the presets end "now", which is
  // what the server assumes when `until` is omitted.
  const until = windowEnd(scope);
  const facets = useAggScope(scope);

  const activity = useActivity(since, until, "day", facets);
  const deploys = useDeployStats(since, until, facets);
  const dora = useDORA(since, until, facets);

  const totals = useMemo(() => {
    const buckets = activity.data?.buckets ?? [];
    const events = buckets.reduce((n, b) => n + b.total, 0);
    const envs = (deploys.data?.envs ?? []).filter((e) => !isPreview(e.env)); // which have a line of their own
    const deployTotal = envs.reduce((n, e) => n + e.total, 0);
    const deployFailed = envs.reduce((n, e) => n + e.failed, 0);
    return { events, deployTotal, deployFailed };
  }, [activity.data, deploys.data]);

  const lead = useMemo(() => new Map((dora.data?.lead_time ?? []).map((g) => [g.env, g.median_seconds])), [dora.data]);

  const applied = dora.data?.lead_time.find((g) => g.env === dora.data.env)?.applied ?? 0;

  // Promotion order, previews last: the same order as everywhere else.
  const doraEnvs = useMemo(() => {
    const byKey = new Map((dora.data?.by_env ?? []).map((g) => [g.key, g]));
    const keys = [...byKey.keys()];
    return [...orderEnvs(keys.filter((k) => !isPreview(k))), ...keys.filter(isPreview).sort()].map(
      (k) => byKey.get(k)!,
    );
  }, [dora.data]);

  return (
    <div className="space-y-10">
      <section>
        <PageHead title="Insights">
          <HeatKey />
        </PageHead>
        {deploys.isLoading && <Notice>Loading environments…</Notice>}
        {deploys.error && <Notice tone="failed">Environments didn’t load. {RETRY}</Notice>}
        {deploys.data && <EnvHealthCards data={deploys.data} />}
      </section>

      <section>
        <SectionTitle>Activity</SectionTitle>
        <div className="mb-5">
          <Figures
            items={[
              { label: "Events", value: activity.data ? totals.events.toLocaleString() : "—" },
              { label: "Deploys", value: deploys.data ? totals.deployTotal.toLocaleString() : "—" },
              {
                label: "Failed deploys",
                value: deploys.data ? `${totals.deployFailed.toLocaleString()} (${pct(totals.deployFailed, totals.deployTotal)})` : "—",
                failed: totals.deployFailed > 0,
              },
            ]}
          />
        </div>
        {activity.isLoading && <Notice>Loading activity…</Notice>}
        {activity.error && <Notice tone="failed">Activity didn’t load. {RETRY}</Notice>}
        {activity.data && <ActivityChart data={activity.data} />}
      </section>

      <section>
        <SectionTitle>{dora.data?.env ? `Delivery to ${dora.data.env}` : "Delivery"}</SectionTitle>
        {dora.isLoading && <Notice>Loading delivery metrics…</Notice>}
        {dora.error && <Notice tone="failed">Delivery metrics didn’t load. {RETRY}</Notice>}
        {dora.data && (
          <>
            <Figures
              items={[
                {
                  label: "Change failure rate",
                  value: asPct(dora.data.overall.change_failure_rate),
                  failed: dora.data.overall.failures > 0,
                },
                { label: "Lead time", value: asLead(lead.get(dora.data.env)) },
                { label: "Time to recover", value: asMTTR(dora.data.overall.mttr_seconds) },
                { label: "Incidents", value: dora.data.overall.incidents.toLocaleString() },
              ]}
            />
            <p className="mt-3 max-w-[70ch] text-[13px] text-muted-foreground">
              The change failure rate also counts deploys that went through but were rolled back, or are the likeliest cause
              of an alert, within {duration(dora.data.window_seconds * 1000)}.
              {dora.data.overall.unchanged > 0 &&
                ` Not counted here: ${dora.data.overall.unchanged.toLocaleString()} reports from Flux or Argo CD that brought no new version.`}
              {applied > 0 &&
                ` The lead time leaves out ${applied.toLocaleString()} ${applied === 1 ? "change" : "changes"} to manifests, which are there as soon as they are merged.`}
            </p>
            {doraEnvs.length > 0 && (
              <div className="mt-5 overflow-x-auto">
                <table className="w-full max-w-3xl min-w-md text-right">
                  <thead className="text-[13px] text-muted-foreground">
                    <tr>
                      <th scope="col" className="py-1.5 text-left font-medium">Env</th>
                      <th scope="col" className="py-1.5 font-medium">Deploys</th>
                      <th scope="col" className="py-1.5 font-medium">Change failure rate</th>
                      <th scope="col" className="py-1.5 font-medium">Time to recover</th>
                      <th scope="col" className="py-1.5 font-medium">Lead time</th>
                    </tr>
                  </thead>
                  <tbody>
                    {doraEnvs.map((g) => (
                      <tr key={g.key}>
                        <th scope="row" className="py-1.5 text-left font-semibold">{g.key}</th>
                        <td>{g.deploys}</td>
                        <td className={g.failures > 0 ? "font-semibold text-failed" : undefined}>
                          {asPct(g.change_failure_rate)}
                        </td>
                        <td>{asMTTR(g.mttr_seconds)}</td>
                        <td>{asLead(lead.get(g.key))}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
          </>
        )}
      </section>
    </div>
  );
}
