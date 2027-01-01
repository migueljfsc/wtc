import { useMemo } from "react";
import { Link } from "react-router-dom";
import { AgePill } from "@/components/AgePill";
import { Lanes } from "@/components/Lanes";
import { Figures, Notice, SectionTitle } from "@/components/Page";
import { DeliveryChart } from "@/components/services/DeliveryChart";
import { VersionBars } from "@/components/VersionBars";
import { changeRef, classify } from "@/lib/board";
import { lastingEnvs, targetEnv } from "@/lib/envOrder";
import { duration, relativeTime, shortSha } from "@/lib/format";
import { useChangesets, useDORA, useFacets, useMatrix, useServiceAlerts, useServiceDeploys } from "@/lib/queries";
import { serviceMetrics } from "@/lib/serviceMetrics";
import { deliveries, median, topPeople } from "@/lib/serviceStats";
import { statusLabel, TONE_TEXT } from "@/lib/status";
import { eventTone } from "@/lib/tone";
import { investigate, useScopedLink } from "@/lib/useScopedLink";
import { versionLabel } from "@/lib/versions";
import { cn } from "@/lib/utils";

export interface ServiceScope {
  env: string;
  owner: string;
  since: string;
  until?: string;
  at?: string;
}

const HISTORY = 12;
const unique = (list: string[]) => [...new Set(list.filter(Boolean))].sort();

function Aside({ title, children }: { title: string; children: React.ReactNode }) {
  return (
    <section>
      <h3 className="mb-2 font-semibold">{title}</h3>
      {children}
    </section>
  );
}

export function ServiceDetail({ service, scope }: { service: string; scope: ServiceScope }) {
  const link = useScopedLink();
  const facets = useFacets();
  // Envs shown = those that last, narrowed to the scope-bar env facet when set.
  const lasting = useMemo(() => lastingEnvs(facets.data, scope.at), [facets.data, scope.at]);
  const envs = useMemo(() => {
    const pick = new Set(scope.env ? scope.env.split(",").filter(Boolean) : []);
    return lasting.filter((e) => pick.size === 0 || pick.has(e));
  }, [lasting, scope.env]);
  const target = targetEnv(lasting);

  const matrix = useMatrix(envs, scope.at, { owner: scope.owner });
  const deploys = useServiceDeploys(service, { env: scope.env, since: scope.since, until: scope.until });
  const alerts = useServiceAlerts(service, { env: scope.env, since: scope.since, until: scope.until });
  const changes = useChangesets(scope.since, scope.until, true);

  const row = matrix.data?.services.find((s) => s.service === service);
  const events = useMemo(() => deploys.data ?? [], [deploys.data]);
  const dora = useDORA(scope.since, scope.until, { service, env: scope.env });
  const counted = dora.data?.env; // the environment that the numbers are about
  const m = useMemo(
    () => serviceMetrics(events.filter((e) => e.kind === "deploy"), { env: counted, newVersions: dora.data?.overall.deploys }),
    [events, counted, dora.data],
  );

  // Sorted into groups before picking this service's, like on the board.
  const rows = useMemo(
    () => classify(changes.data?.changesets ?? [], lasting, target, changes.data?.absent).filter((r) => r.change.services.includes(service)),
    [changes.data, lasting, target, service],
  );
  const mine = rows.map((r) => r.change);
  const waiting = rows.filter((r) => r.group === "waiting").map((r) => r.change);
  const delivered = deliveries(mine, target);
  const typical = median(delivered.map((d) => d.ms));
  const people = topPeople(mine, 5);

  const links = (facets.data?.links ?? []).filter((l) => l.service === service);
  const owners = unique(links.map((l) => l.owner));
  const repos = unique(links.map((l) => l.repo));

  const now = scope.at ? new Date(scope.at).getTime() : undefined;
  const from = Date.parse(scope.since);
  const to = scope.until ? Date.parse(scope.until) : Math.max(deploys.dataUpdatedAt, from + 1);

  return (
    <div className="space-y-9">
      <section>
        <div className="mb-4 flex flex-wrap items-baseline gap-x-4">
          <h2 className="text-lg font-semibold tracking-tight">{service}</h2>
          <p className="text-muted-foreground">
            {[repos.length > 0 && `From ${repos.join(", ")}`, owners.length > 0 && `owned by ${owners.join(", ")}`]
              .filter(Boolean)
              .join(", ")}
          </p>
        </div>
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

      <div className="grid gap-x-10 gap-y-9 xl:grid-cols-[minmax(0,1fr)_21rem]">
        <div className="min-w-0 space-y-9">
          <section>
            <SectionTitle>Deploys and alerts</SectionTitle>
            <div className="mb-6">
              <Figures
                items={[
                  { label: counted ? `Deploys to ${counted} a week` : "Deploys a week", value: m.perWeek != null && !dora.isLoading ? m.perWeek.toFixed(1) : "—" },
                  {
                    label: counted ? `Failed in ${counted}` : "Failed",
                    value: m.failureRate != null ? `${m.failed} (${Math.round(m.failureRate * 100)}%)` : "—",
                    failed: m.failed > 0,
                  },
                  { label: `Build to ${target ?? "prod"}`, value: typical != null ? duration(typical) : "—" },
                  ...(m.mtbfMs != null ? [{ label: "Between failures", value: duration(m.mtbfMs) }] : []),
                ]}
              />
            </div>
            {events.length > 0 && <Lanes deploys={events} alerts={alerts.data ?? []} from={from} to={to} now={now} />}
          </section>

          <section>
            <SectionTitle>History</SectionTitle>
            {deploys.isLoading ? (
              <Notice>Loading deploys…</Notice>
            ) : deploys.error ? (
              <Notice tone="failed">Deploys didn’t load. Reload the page to try again.</Notice>
            ) : events.length === 0 ? (
              <Notice>No deploys in this time range.</Notice>
            ) : (
              <ul className="-mx-3">
                {events.slice(0, HISTORY).map((e) => {
                  const ref = changeRef(e);
                  const title = e.deployed?.title || mine.find((c) => c.refs.includes(e.ref ?? ""))?.title;
                  const tone = eventTone(e.kind, e.status);
                  return (
                    <li
                      key={e.id}
                      className={cn(
                        "relative flex items-center gap-4 rounded-lg px-3 py-1.5",
                        tone === "failed" ? "bg-failed-bg" : ref && "hover:bg-band",
                      )}
                    >
                      <AgePill ts={e.ts} now={now} tone={tone === "failed" ? "failed" : undefined} />
                      <span className="w-20 shrink-0 truncate font-medium" title={e.env}>{e.env || "No env"}</span>
                      <span className="w-24 shrink-0 truncate" title={e.deployed?.version || e.artifact || e.ref || e.title}>
                        {ref ? (
                          <Link to={link("/", { change: ref })} className="after:absolute after:inset-0 after:rounded-lg">
                            {versionLabel(e)}
                          </Link>
                        ) : (
                          versionLabel(e) || e.title
                        )}
                      </span>
                      <span className="min-w-0 flex-1 truncate text-muted-foreground max-sm:hidden" title={title}>{title}</span>
                      {(e.status !== "succeeded" || e.kind === "rollback") && (
                        <span className={TONE_TEXT[tone]}>{statusLabel(e.kind, e.status)}</span>
                      )}
                      <span className="w-24 shrink-0 truncate text-right text-muted-foreground max-md:hidden" title={e.actor}>{e.actor}</span>
                    </li>
                  );
                })}
              </ul>
            )}
            {events.length > HISTORY && (
              <Link
                to={link("/timeline", { service, kind: "deploy,rollback" })}
                className="mt-3 inline-block font-medium text-primary underline-offset-4 hover:underline"
              >
                Show all its deploys in the timeline
              </Link>
            )}
          </section>
        </div>

        <aside className="h-fit space-y-7 rounded-2xl bg-band p-5 max-xl:order-first max-xl:grid max-xl:gap-7 max-xl:space-y-0 max-xl:sm:grid-cols-2">
          {target && (
            <Aside title={`Waiting for ${target}`}>
              {changes.error ? (
                <p className="text-failed">Changes didn’t load. Reload the page to try again.</p>
              ) : waiting.length === 0 ? (
                <p className="text-muted-foreground">
                  {changes.isLoading ? "Loading changes…" : changes.data?.absent?.includes(service) ? `${target} doesn’t have it.` : "Nothing."}
                </p>
              ) : (
                <ul className="space-y-2.5">
                  {waiting.slice(0, 5).map((c) => (
                    <li key={c.sha} className="flex items-start gap-3">
                      <AgePill ts={c.first_ts} now={now} />
                      <Link to={link("/", { change: c.sha })} className="min-w-0 leading-snug underline-offset-4 hover:underline">
                        <span className="line-clamp-2">{c.title || shortSha(c.sha)}</span>
                      </Link>
                    </li>
                  ))}
                  {waiting.length > 5 && <li className="text-muted-foreground">And {waiting.length - 5} more</li>}
                </ul>
              )}
            </Aside>
          )}
          <Aside title="Alerts">
            {alerts.error ? (
              <p className="text-failed">Alerts didn’t load. Reload the page to try again.</p>
            ) : !alerts.data?.length ? (
              <p className="text-muted-foreground">{alerts.isLoading ? "Loading alerts…" : "None in this time range."}</p>
            ) : (
              <ul className="space-y-2.5">
                {alerts.data.slice(0, 5).map((a) => {
                  const open = eventTone(a.kind, a.status) === "alert";
                  return (
                    <li key={a.id} className="flex items-start gap-2.5">
                      <span aria-hidden className={cn("mt-1.5 size-2.5 shrink-0 rotate-45 rounded-[2px]", open ? "bg-alert" : "bg-wait")} />
                      <Link to={link("/timeline", investigate(a))} className="min-w-0 leading-snug underline-offset-4 hover:underline">
                        {a.title}
                        <span className={cn("block text-[13px]", open ? "font-medium text-failed" : "text-muted-foreground")}>
                          {open
                            ? `Firing, started ${relativeTime(a.ts, now)}`
                            : `Resolved ${relativeTime(a.ts, now)}${a.duration_ms ? `, lasted ${duration(a.duration_ms)}` : ""}`}
                        </span>
                      </Link>
                    </li>
                  );
                })}
              </ul>
            )}
          </Aside>
          {target && delivered.length > 1 && (
            <Aside title={`From build to ${target}, per change`}>
              <DeliveryChart deliveries={delivered} target={target} />
            </Aside>
          )}
          {people.length > 0 && (
            <Aside title="People behind its changes">
              <ul className="space-y-2">
                {people.map((p) => (
                  <li key={p.name} className="grid grid-cols-[5rem_minmax(0,1fr)_1.5rem] items-center gap-2">
                    <span className="truncate" title={p.name}>{p.name}</span>
                    <span aria-hidden className="h-2 rounded-full bg-band-strong">
                      <span style={{ width: `${(p.changes / people[0].changes) * 100}%` }} className="block h-full rounded-full bg-primary opacity-70" />
                    </span>
                    <span className="text-right text-muted-foreground">{p.changes}</span>
                  </li>
                ))}
              </ul>
            </Aside>
          )}
        </aside>
      </div>
    </div>
  );
}
