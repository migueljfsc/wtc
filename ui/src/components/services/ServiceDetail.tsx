import { useMemo } from "react";
import { AgePill } from "@/components/AgePill";
import { Figures, Notice, SectionTitle } from "@/components/Page";
import { VersionBars } from "@/components/VersionBars";
import { statusLabel, TONE_TEXT } from "@/lib/status";
import { eventTone } from "@/lib/tone";
import { versionLabel } from "@/lib/versions";
import { useMatrix, useServiceDeploys, useFacets } from "@/lib/queries";
import { serviceMetrics } from "@/lib/serviceMetrics";
import { isEphemeral, orderEnvs } from "@/lib/envOrder";
import { duration, relativeTime } from "@/lib/format";

export interface ServiceScope {
  env: string;
  owner: string;
  since: string;
  until?: string;
  at?: string;
}

export function ServiceDetail({ service, scope }: { service: string; scope: ServiceScope }) {
  const facets = useFacets();
  // Envs shown = non-ephemeral, narrowed to the scope-bar env facet when set.
  const envs = useMemo(() => {
    const pick = new Set(scope.env ? scope.env.split(",").filter(Boolean) : []);
    const base = (facets.data?.envs ?? []).filter(
      (e) => !isEphemeral(e) && (pick.size === 0 || pick.has(e)),
    );
    return orderEnvs(base);
  }, [facets.data, scope.env]);
  const matrix = useMatrix(envs, scope.at, { owner: scope.owner });
  const deploys = useServiceDeploys(service, {
    env: scope.env,
    since: scope.since,
    until: scope.until,
  });

  const row = matrix.data?.services.find((s) => s.service === service);
  const events = useMemo(() => deploys.data ?? [], [deploys.data]);
  const m = useMemo(() => serviceMetrics(events), [events]);
  const failures = events.filter((e) => e.status === "failed").slice(0, 5);

  const now = scope.at ? new Date(scope.at).getTime() : undefined;
  const versions = events.slice(0, 20);

  return (
    <div className="space-y-10">
      <section>
        <h2 className="mb-4 text-lg font-semibold tracking-tight">{service}</h2>
        {matrix.error ? (
          <Notice tone="failed">Versions didn’t load. Reload the page to try again.</Notice>
        ) : matrix.isLoading ? (
          <Notice>Loading versions…</Notice>
        ) : envs.length === 0 ? (
          <Notice>No environments match these filters.</Notice>
        ) : (
          <VersionBars envs={envs} rows={[{ cells: row?.cells ?? {} }]} now={now} />
        )}
      </section>

      <section>
        <SectionTitle>
          {!deploys.data ? "Deploys" : events.length === 1 ? "Last deploy" : `Last ${events.length} deploys`}
        </SectionTitle>
        <Figures
          items={[
            { label: "Deploys a week", value: m.perWeek != null ? m.perWeek.toFixed(1) : "—" },
            { label: "Failed", value: deploys.data ? String(m.failed) : "—", failed: m.failed > 0 },
            { label: "Failure rate", value: m.failureRate != null ? `${Math.round(m.failureRate * 100)}%` : "—" },
            { label: "Time between failures", value: m.mtbfMs != null ? duration(m.mtbfMs) : "—" },
          ]}
        />
      </section>

      {failures.length > 0 && (
        <section>
          <SectionTitle>Recent failures</SectionTitle>
          <ul className="space-y-1">
            {failures.map((e) => (
              <li key={e.id} className="flex items-center gap-4 rounded-xl bg-failed-bg px-3.5 py-2">
                <span className="font-semibold text-failed">Failed</span>
                <span className="min-w-0 flex-1 truncate">{e.title}</span>
                <span className="text-muted-foreground">{e.env}</span>
                <span className="w-16 text-right text-muted-foreground">{relativeTime(e.ts, now)}</span>
              </li>
            ))}
          </ul>
        </section>
      )}

      <section>
        <SectionTitle>History</SectionTitle>
        {deploys.isLoading ? (
          <Notice>Loading deploys…</Notice>
        ) : deploys.error ? (
          <Notice tone="failed">Deploys didn’t load. Reload the page to try again.</Notice>
        ) : versions.length === 0 ? (
          <Notice>No deploys in this time range.</Notice>
        ) : (
          <ul>
            {versions.map((e) => (
              <li key={e.id} className="flex items-center gap-4 rounded-lg py-1.5">
                <AgePill ts={e.ts} now={now} tone={e.status === "failed" ? "failed" : undefined} />
                <span className="w-24 shrink-0 truncate font-medium" title={e.env}>{e.env || "No env"}</span>
                <span className="min-w-0 flex-1 truncate text-muted-foreground" title={e.artifact || e.ref || e.title}>
                  {e.artifact || e.ref ? versionLabel(e) : e.title}
                </span>
                {e.status !== "succeeded" && (
                  <span className={TONE_TEXT[eventTone(e.kind, e.status)]}>
                    {statusLabel(e.kind, e.status)}
                  </span>
                )}
              </li>
            ))}
          </ul>
        )}
      </section>
    </div>
  );
}
