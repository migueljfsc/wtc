import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useSearchParams } from "react-router-dom";
import { Star, X, ZoomOut } from "lucide-react";
import type { components } from "@/api/schema";
import { FilterBar } from "@/components/timeline/FilterBar";
import { EventRow } from "@/components/timeline/EventRow";
import { EventDrawer } from "@/components/timeline/EventDrawer";
import { FIRST_WINDOW, InvestigatePanel } from "@/components/timeline/InvestigatePanel";
import { ServiceLines, type SubRow } from "@/components/timeline/ServiceLines";
import { HeatKey } from "@/components/HeatKey";
import { Notice, PageHead } from "@/components/Page";
import { Button } from "@/components/ui/button";
import {
  useAlert, useCauses, useChangesets, useEventsInfinite, useFacets, useMatrix, useTimelineAlerts, useTimelineEvents,
  type EventFilters,
} from "@/lib/queries";
import { lastingEnvs, orderEnvs } from "@/lib/envOrder";
import { dateTime } from "@/lib/format";
import { eachServiceIn } from "@/lib/places";
import { useScope, type RangePreset } from "@/lib/scope";
import { windowEnd } from "@/lib/scopeParams";
import {
  deleteFilter,
  loadSavedFilters,
  saveFilter,
  type SavedFilter,
} from "@/lib/savedFilters";
import {
  alertSpan, chooseEnv, daySummary, matcher, serviceRows, timelineTitle, titleIndex, zoomOut, zoomTo,
  type Period, type ServiceRow,
} from "@/lib/timeline";
import { useAggScope } from "@/lib/useAggScope";
import { investigate } from "@/lib/useScopedLink";
import { versionLabel, type Cell } from "@/lib/versions";
import { cn } from "@/lib/utils";

type Event = components["schemas"]["Event"];
type AdvancedKey = "source" | "kind" | "status" | "actor";
const ADVANCED_KEYS: AdvancedKey[] = ["source", "kind", "status", "actor"];

/** How far before the period a change may have been built. */
const BUILT_BEFORE = 30 * 86_400_000;
/** The likely causes that get a number on the lines. */
const NUMBERED = 3;

const dayKey = (iso: string) => new Date(iso).toDateString();
const dayName = (iso: string) =>
  new Date(iso).toLocaleDateString(undefined, { weekday: "long", month: "short", day: "numeric" });

/** What was deployed when, per service, and every event behind it. */
export function Timeline() {
  const { scope, setScope } = useScope();
  const agg = useAggScope(scope);
  const [params, setParams] = useSearchParams();
  const [selected, setSelected] = useState<Event | null>(null);
  const [hovered, setHovered] = useState<string>();
  const [expanded, setExpanded] = useState<Set<string>>(new Set());
  const [saved, setSaved] = useState<SavedFilter[]>(() => loadSavedFilters());

  // ── What the URL asks for ─────────────────────────────────────────────────

  // The list's own filters + the changeset `ref` live in the URL, refining the
  // global scope (env/service/owner/repo/time/search, from the scope bar).
  const advanced = useMemo<EventFilters>(() => {
    const f: EventFilters = {};
    for (const k of ADVANCED_KEYS) {
      const v = params.get(k);
      if (v) f[k] = v;
    }
    return f;
  }, [params]);
  const ref = params.get("ref") || undefined;
  const alertId = params.get("alert");
  const until = windowEnd(scope);

  const alert = useAlert(alertId);
  const facets = useFacets();
  // One that went during the window still has something to show.
  const lasting = useMemo(() => lastingEnvs(facets.data, scope.since), [facets.data, scope.since]);
  const envs = useMemo(() => {
    const wanted = scope.env.split(",").filter(Boolean);
    return wanted.length > 0 ? orderEnvs(wanted) : lasting;
  }, [lasting, scope.env]);
  const env = chooseEnv(envs, { picked: params.get("show") ?? undefined, alert: alert.data?.env });

  // ── The lines ─────────────────────────────────────────────────────────────

  const lineScope = { service: agg.service, owner: agg.owner, cluster: agg.cluster, since: scope.since, until };
  // Waits for the alert, whose environment decides which one is shown.
  const ready = !!env && !(alertId && alert.isLoading);
  const deploys = useTimelineEvents({ ...lineScope, env }, ready);
  const others = [...new Set([...envs, ...lasting])].filter((e) => e !== env);
  const elsewhere = useTimelineEvents(
    { ...lineScope, env: others.join(","), service: [...expanded].join(",") },
    ready && expanded.size > 0 && others.length > 0,
  );
  const alerts = useTimelineAlerts(scope.since, agg);
  // What ran before the first deploy. The server can't tell per cluster.
  const start = useMatrix(env && !agg.cluster ? [env, ...others] : [], scope.since, { service: agg.service, owner: agg.owner });
  const builtSince = useMemo(() => new Date(Date.parse(scope.since) - BUILT_BEFORE).toISOString(), [scope.since]);
  const changes = useChangesets(builtSince, until);

  const commitTitle = useMemo(() => titleIndex(changes.data?.changesets ?? []), [changes.data]);
  const nameOf = useCallback((e: Cell | Event) => commitTitle(e) ?? versionLabel(e), [commitTitle]);
  /** An event in words: for a deploy the commit it brought, if known. */
  const titleOf = useCallback(
    (e: Event) => ((e.kind === "deploy" || e.kind === "rollback") && commitTitle(e)) || e.title,
    [commitTitle],
  );

  const from = Date.parse(scope.since);
  // A preset range ends when its events were last fetched, so new ones fit in.
  const now = Math.max(deploys.dataUpdatedAt, alerts.dataUpdatedAt, Date.parse(scope.until));
  const to = Math.max(until ? Date.parse(until) : now, from + 60_000);

  const everyRow = useMemo(
    () =>
      env
        ? serviceRows({
            events: deploys.data?.events ?? [],
            alerts: alerts.data ?? [],
            before: start.data?.services ?? [],
            env, from, to, now,
          })
        : [],
    [deploys.data, alerts.data, start.data, env, from, to, now],
  );
  const test = useMemo(() => matcher({ ...advanced, ref, q: scope.q }), [advanced, ref, scope.q]);
  const matches = useMemo(() => (test ? (e: Event) => test(e, commitTitle(e)) : undefined), [test, commitTitle]);
  // A filter leaves only the services it finds something in.
  const rows = useMemo(
    () =>
      matches
        ? everyRow.filter((r) =>
            [...r.deploys.flatMap((d) => d.events), ...r.others, ...r.alerts.map((a) => a.event)].some(matches),
          )
        : everyRow,
    [everyRow, matches],
  );

  const expandable = (row: ServiceRow<Event>) => !!row.service && (others.length > 0 || row.clusters.length > 1);
  const subRows = (row: ServiceRow<Event>): SubRow[] => {
    const one = (events: Event[], where: string, label: string, cluster?: string): SubRow => ({
      label,
      row: serviceRows({
        events: events.flatMap((e) => eachServiceIn(e, where, cluster)).filter((e) => e.service === row.service),
        alerts: [],
        before: label === where ? (start.data?.services ?? []).filter((s) => s.service === row.service) : [],
        env: where, from, to, now,
      })[0] ?? { ...row, deploys: [], others: [], alerts: [], before: undefined, running: undefined, removed: false },
    });
    const here = deploys.data?.events ?? [];
    return [
      ...(row.clusters.length > 1 ? row.clusters.map((c) => one(here, env!, `${env}, ${c}`, c)) : []),
      ...others.map((e) => one(elsewhere.data?.events ?? [], e, e)),
    ];
  };

  // ── Investigating an alert ────────────────────────────────────────────────

  const [lookBack, setLookBack] = useState(FIRST_WINDOW);
  const began = alert.data ? alertSpan(alert.data, now).start : 0;
  const causes = useCauses(alert.data, alert.data ? (alertSpan(alert.data, 0).open ? alert.data.ts : new Date(began).toISOString()) : "", lookBack);
  const ranks = useMemo(
    () => new Map((alertId ? (causes.data?.suspects ?? []) : []).slice(0, NUMBERED).map((s, i) => [s.event.id, i + 1])),
    [alertId, causes.data],
  );

  const openAlert = useCallback(
    (a: Event) => {
      setSelected(null);
      setParams((prev) => {
        const n = new URLSearchParams(prev);
        // Whatever narrowed the list would hide what led to the alert.
        [...ADVANCED_KEYS, "ref", "q", "show"].forEach((k) => n.delete(k));
        for (const [k, v] of Object.entries(investigate(a))) n.set(k, v);
        return n;
      });
    },
    [setParams],
  );

  // A link can name just the alert, like the board's used to. Its period follows.
  useEffect(() => {
    if (!alert.data || params.has("since")) return;
    const found = alert.data;
    setParams(
      (prev) => {
        const n = new URLSearchParams(prev);
        for (const [k, v] of Object.entries(investigate(found))) n.set(k, v);
        return n;
      },
      { replace: true },
    );
  }, [alert.data, params, setParams]);

  // ── Zoom ──────────────────────────────────────────────────────────────────

  // Back undoes a zoom too: the period is in the URL.
  const [history, setHistory] = useState<Period[]>([]);
  const period: Period = { range: scope.range, since: scope.since, until: scope.until };
  const onZoom = (a: number, b: number) => {
    setHistory((h) => [...h, period]);
    setScope({ range: "custom", ...zoomTo(a, b, now) });
  };
  const onZoomOut = () => {
    const next = zoomOut(history, period, now);
    setHistory(next.history);
    const { range, since, until: end } = next.period;
    setScope(range === "custom" ? { range, since, until: end } : { range: range as RangePreset });
  };

  // ── The list ──────────────────────────────────────────────────────────────

  const refineActive = ADVANCED_KEYS.some((k) => params.get(k)) || !!ref;
  // A filter is a search through everything, not only this environment.
  const searching = refineActive || !!scope.q;
  const everything = searching || !env || params.has("all");
  const events = useEventsInfinite({
    cluster: scope.cluster || undefined,
    owner: scope.owner || undefined,
    q: scope.q || undefined,
    since: scope.since,
    until,
    ref,
    ...advanced,
    ...(everything
      ? { env: scope.env || undefined, service: scope.service || undefined, repo: scope.repo || undefined }
      // Deploys often name no repo, so here it stands for its services.
      : { env, service: agg.service || undefined }),
  });
  const list = useMemo(
    () => events.data?.pages.flatMap((p) => p.events ?? []) ?? [],
    [events.data],
  );
  const days = useMemo(() => {
    const out: { key: string; events: Event[] }[] = [];
    for (const e of list) {
      const key = dayKey(e.ts);
      if (out[out.length - 1]?.key === key) out[out.length - 1].events.push(e);
      else out.push({ key, events: [e] });
    }
    return out;
  }, [list]);
  const deploysByDay = useMemo(() => {
    const out = new Map<string, Event[]>();
    for (const e of deploys.data?.events ?? []) out.set(dayKey(e.ts), [...(out.get(dayKey(e.ts)) ?? []), e]);
    return out;
  }, [deploys.data]);
  const { completeSince } = deploys.data ?? {};

  // Infinite scroll: load the next page when the sentinel scrolls into view.
  const sentinel = useRef<HTMLDivElement>(null);
  const { fetchNextPage, hasNextPage, isFetchingNextPage } = events;
  useEffect(() => {
    const el = sentinel.current;
    if (!el || !hasNextPage) return;
    const obs = new IntersectionObserver((entries) => {
      if (entries[0].isIntersecting && !isFetchingNextPage) fetchNextPage();
    });
    obs.observe(el);
    return () => obs.disconnect();
  }, [hasNextPage, isFetchingNextPage, fetchNextPage]);

  const patchParams = useCallback(
    (mut: (p: URLSearchParams) => void) => {
      setParams((prev) => {
        const n = new URLSearchParams(prev);
        mut(n);
        return n;
      });
    },
    [setParams],
  );

  const onAdvanced = useCallback(
    (key: AdvancedKey, value: string) =>
      patchParams((p) => {
        if (value) p.set(key, value);
        else p.delete(key);
      }),
    [patchParams],
  );

  const onClear = useCallback(
    () =>
      patchParams((p) => {
        [...ADVANCED_KEYS, "ref"].forEach((k) => p.delete(k));
      }),
    [patchParams],
  );

  const onSave = useCallback(() => {
    const name = window.prompt("Name these filters")?.trim();
    if (name) setSaved(saveFilter(name, advanced));
  }, [advanced]);

  const onApply = useCallback(
    (f: SavedFilter) =>
      patchParams((p) => {
        ADVANCED_KEYS.forEach((k) => p.delete(k));
        for (const [k, v] of Object.entries(f.filters)) if (v) p.set(k, v as string);
      }),
    [patchParams],
  );

  const onDelete = useCallback((name: string) => setSaved(deleteFilter(name)), []);
  /** A line has only what an event did to its service. */
  const openWhole = (e: Event) =>
    setSelected([...(deploys.data?.events ?? []), ...(elsewhere.data?.events ?? [])].find((o) => o.id === e.id) ?? e);
  const closeDrawer = useCallback(() => setSelected(null), []);
  const onSelect = useCallback((e: Event) => (e.kind === "alert" ? openAlert(e) : setSelected(e)), [openAlert]);

  const linesLoading = facets.isLoading || (alertId ? alert.isLoading : false) || deploys.isLoading || alerts.isLoading;
  const linesFailed = !linesLoading && !!env && !deploys.data;

  return (
    <>
      <PageHead
        title={!env || linesLoading || linesFailed ? "Timeline" : timelineTitle(everyRow, env, !!completeSince)}
        note={until ? `${dateTime(scope.since)} to ${dateTime(until)}` : undefined}
      >
        <HeatKey />
      </PageHead>

      <div className={cn("grid gap-7", alertId && "lg:grid-cols-[minmax(0,1fr)_21rem]")}>
        <div className="min-w-0">
          <div className="mb-3 flex min-h-8 flex-wrap items-center gap-2">
            {envs.length > 1 && (
              <div className="flex max-w-full gap-0.5 overflow-x-auto rounded-lg bg-band p-0.5" role="group" aria-label="Environment">
                {envs.map((e) => (
                  <button
                    key={e}
                    type="button"
                    aria-pressed={e === env}
                    onClick={() => patchParams((p) => p.set("show", e))}
                    className="rounded-md px-3 py-1 text-[13px] font-medium whitespace-nowrap text-muted-foreground transition-colors hover:text-foreground aria-pressed:bg-band-strong aria-pressed:text-foreground"
                  >
                    {e}
                  </button>
                ))}
              </div>
            )}
            {scope.range === "custom" && (
              <Button variant="outline" size="sm" onClick={onZoomOut}>
                <ZoomOut /> Zoom out
              </Button>
            )}
          </div>

          {linesLoading ? (
            <Notice>Loading deploys…</Notice>
          ) : linesFailed ? (
            <Notice tone="failed">Deploys didn’t load. Check that the wtc server is reachable, then reload the page.</Notice>
          ) : (
            env && rows.length > 0 && (
              <ServiceLines
                rows={rows}
                subRows={subRows}
                expandable={expandable}
                expanded={expanded}
                onToggle={(s) =>
                  setExpanded((prev) => {
                    const next = new Set(prev);
                    if (!next.delete(s)) next.add(s);
                    return next;
                  })
                }
                from={from}
                to={to}
                titleOf={nameOf}
                ranks={ranks}
                matches={matches}
                hovered={hovered}
                onHover={setHovered}
                onSelect={openWhole}
                onInvestigate={openAlert}
                onZoom={onZoom}
              />
            )
          )}
          {completeSince && !linesFailed && (
            <p className="mt-3 text-muted-foreground">
              Too many changes to show at once: this is complete from {dateTime(completeSince)}. Zoom in to see earlier deploys.
            </p>
          )}
          {alerts.error && !alerts.data && (
            <p role="alert" className="mt-3 text-failed">Alerts didn’t load. Reload the page to try again.</p>
          )}
          {start.error && !start.data && (
            <p role="alert" className="mt-3 text-failed">What ran before this time range didn’t load. Reload the page to try again.</p>
          )}
        </div>

        {alertId && (alert.data ? (
          <InvestigatePanel
            alert={alert.data}
            start={began}
            causes={causes}
            lookBack={lookBack}
            onLookBack={setLookBack}
            titleOf={titleOf}
            onSelect={setSelected}
            onHover={setHovered}
            onClose={() => patchParams((p) => p.delete("alert"))}
          />
        ) : alert.isLoading ? (
          <Notice>Loading the alert…</Notice>
        ) : (
          <Notice tone="failed">This alert didn’t load. It may have been deleted, or the wtc server isn’t reachable.</Notice>
        ))}
      </div>

      <section aria-label="Events" className="mt-9">
        <div className="mb-2 flex flex-wrap items-start gap-2">
          <FilterBar
            filters={advanced}
            onSelect={onAdvanced}
            facets={facets.data}
            saved={saved}
            onApply={onApply}
            onDelete={onDelete}
          />
          {refineActive && (
            <>
              <Button variant="outline" size="sm" onClick={onSave}>
                <Star /> Save these filters
              </Button>
              <Button variant="ghost" size="sm" onClick={onClear}>
                <X /> Clear
              </Button>
            </>
          )}
          {!searching && env && (
            <Button
              variant="outline"
              size="sm"
              className="ml-auto"
              onClick={() => patchParams((p) => (everything ? p.delete("all") : p.set("all", "1")))}
            >
              {everything ? `Only ${env}` : "Include builds and other environments"}
            </Button>
          )}
        </div>

        {events.isLoading ? (
          <Notice>Loading events…</Notice>
        ) : events.error && !events.data ? (
          <Notice tone="failed">Events didn’t load. Check that the wtc server is reachable, then reload the page.</Notice>
        ) : list.length === 0 ? (
          <Notice>No events match. Try a longer time range or fewer filters.</Notice>
        ) : (
          days.map((day) => (
            <section key={day.key} className="pt-5">
              <div className="mb-1 flex flex-wrap items-baseline gap-x-3">
                <h2 className="font-semibold">{dayName(day.events[0].ts)}</h2>
                {!searching && env && deploys.data && !(completeSince && Date.parse(completeSince) > new Date(day.key).getTime()) && (
                  <span className="text-muted-foreground">{daySummary(deploysByDay.get(day.key) ?? [], env)}</span>
                )}
              </div>
              <div className="-mx-3 space-y-0.5">
                {day.events.map((e) => (
                  <EventRow
                    key={e.id}
                    event={e}
                    title={titleOf(e)}
                    rank={ranks.get(e.id)}
                    active={hovered === e.id}
                    onSelect={onSelect}
                    onHover={setHovered}
                  />
                ))}
              </div>
            </section>
          ))
        )}

        {hasNextPage && (
          <div ref={sentinel} className="p-3 text-center">
            <Button variant="ghost" size="sm" onClick={() => fetchNextPage()} disabled={isFetchingNextPage}>
              {isFetchingNextPage ? "Loading…" : "Load more"}
            </Button>
          </div>
        )}
      </section>

      <EventDrawer event={selected} onClose={closeDrawer} />
    </>
  );
}
