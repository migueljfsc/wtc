import { keepPreviousData, queryOptions, useInfiniteQuery, useQueries, useQuery } from "@tanstack/react-query";
import type { components } from "@/api/schema";
import { api } from "@/lib/api";
import { mayComeFrom } from "@/lib/alerts";
import { LINE_KINDS } from "@/lib/timeline";

/** The timeline's faceted filter state. Empty fields mean "no constraint". */
export interface EventFilters {
  source?: string;
  env?: string;
  cluster?: string;
  service?: string;
  repo?: string;
  owner?: string;
  kind?: string;
  status?: string;
  actor?: string;
  ref?: string; // exact sha/revision OR-set — scopes the timeline to one changeset
  q?: string;
  since?: string; // RFC3339 window bounds (from the global scope's time range)
  until?: string;
}

// Drop empty values so the client omits them rather than sending `env=`.
function clean(f: EventFilters): EventFilters {
  return Object.fromEntries(
    Object.entries(f).filter(([, v]) => v !== undefined && v !== ""),
  );
}

/** The global scope's facet filters, shared by Insights and Diff. */
export interface AggScope {
  env?: string;
  cluster?: string;
  service?: string;
  owner?: string;
}

// Non-empty facet values as query params.
function scopeQuery(s?: AggScope): Record<string, string> {
  const q: Record<string, string> = {};
  if (s?.env) q.env = s.env;
  if (s?.cluster) q.cluster = s.cluster;
  if (s?.service) q.service = s.service;
  if (s?.owner) q.owner = s.owner;
  return q;
}

// Thin typed wrappers around the generated client. Each throws on transport or
// API error so TanStack Query surfaces it via `error`.

// The window params every aggregation endpoint takes. untilISO is undefined for
// the preset ranges (which end "now" — the server's own default) and set for a
// custom range, whose end may sit in the past.
function windowQuery(sinceISO: string, untilISO?: string): Record<string, string> {
  return untilISO ? { since: sinceISO, until: untilISO } : { since: sinceISO };
}

export function useActivity(
  sinceISO: string,
  untilISO: string | undefined,
  bucket: "day" | "hour",
  scope?: AggScope,
) {
  return useQuery({
    queryKey: ["stats", "activity", sinceISO, untilISO, bucket, scope],
    queryFn: async () => {
      const { data, error } = await api.GET("/api/v1/stats/activity", {
        params: { query: { ...windowQuery(sinceISO, untilISO), bucket, ...scopeQuery(scope) } },
      });
      if (error) throw new Error("activity stats request failed");
      return data;
    },
  });
}

export function useDeployStats(sinceISO: string, untilISO?: string, scope?: AggScope) {
  return useQuery({
    queryKey: ["stats", "deploys", sinceISO, untilISO, scope],
    queryFn: async () => {
      const { data, error } = await api.GET("/api/v1/stats/deploys", {
        params: { query: { ...windowQuery(sinceISO, untilISO), ...scopeQuery(scope) } },
      });
      if (error) throw new Error("deploy stats request failed");
      return data;
    },
  });
}

/** Change-failure rate + MTTR over a window (DORA), overall and by env/owner. */
export function useDORA(sinceISO: string, untilISO?: string, scope?: AggScope) {
  return useQuery({
    queryKey: ["dora", sinceISO, untilISO, scope],
    queryFn: async () => {
      const { data, error } = await api.GET("/api/v1/dora", {
        params: { query: { ...windowQuery(sinceISO, untilISO), ...scopeQuery(scope) } },
      });
      if (error) throw new Error("dora request failed");
      return data;
    },
  });
}

/** Logical changes (build → merge → per-env deploys, grouped by app sha). */
export function useChangesets(sinceISO: string, untilISO?: string) {
  return useQuery({
    queryKey: ["changesets", sinceISO, untilISO],
    queryFn: async () => {
      const { data, error } = await api.GET("/api/v1/changesets", {
        params: { query: windowQuery(sinceISO, untilISO) },
      });
      if (error) throw new Error("changesets request failed");
      return data;
    },
  });
}

/** Alerts firing now, newest first, whatever the time range is. */
export function useOpenAlerts(env: string, service: string) {
  return useQuery({
    queryKey: ["events", "open-alerts", env, service],
    queryFn: async () => {
      const { data, error } = await api.GET("/api/v1/events", {
        params: {
          query: { kind: "alert", status: "started", limit: 20, env: env || undefined, service: service || undefined },
        },
      });
      if (error) throw new Error("alerts request failed");
      return data;
    },
  });
}

const PAGE = 50;

/** Says that an alert is over, and when that was if somebody knows. */
export async function resolveAlert(id: string, at?: string): Promise<void> {
  const { error } = await api.POST("/api/v1/events/{id}/resolve", { params: { path: { id } }, body: { at } });
  if (error) throw new Error(error.error ?? "the alert stays open");
}

/** What whoever takes over should know: what is still wrong, and what happened since. Time
 *  alone makes things overdue. */
export function useHandoff(sinceISO: string, scope?: AggScope) {
  return useQuery({
    queryKey: ["handoff", sinceISO, scope],
    refetchInterval: 5 * 60_000,
    queryFn: async () => {
      const { data, error } = await api.GET("/api/v1/handoff", {
        params: { query: { since: sinceISO, ...scopeQuery(scope) } },
      });
      if (error) throw new Error("handoff request failed");
      return data;
    },
  });
}

/** Cursor-paginated events for the timeline (infinite scroll). */
export function useEventsInfinite(filters: EventFilters) {
  const query = clean(filters);
  return useInfiniteQuery({
    queryKey: ["events", "list", query],
    initialPageParam: undefined as string | undefined,
    queryFn: async ({ pageParam }) => {
      const { data, error } = await api.GET("/api/v1/events", {
        params: { query: { ...query, cursor: pageParam, limit: PAGE } },
      });
      if (error) throw new Error("events request failed");
      return data;
    },
    getNextPageParam: (last) => last.next_cursor || undefined,
  });
}

/** `every` asks again after that many milliseconds. */
export function useDoctor(every?: number) {
  return useQuery({
    queryKey: ["doctor"],
    refetchInterval: every,
    queryFn: async () => {
      const { data, error } = await api.GET("/api/v1/doctor", {});
      if (error) throw new Error("doctor request failed");
      return data;
    },
  });
}

export function useConfig() {
  return useQuery({
    queryKey: ["config"],
    queryFn: async () => {
      const { data, error } = await api.GET("/api/v1/config", {});
      if (error) throw new Error("config request failed");
      return data;
    },
    staleTime: 60_000,
    refetchInterval: (query) => (query.state.data?.relabelling ? 1_000 : false),
  });
}

/** May this browser's token change things? False until the server has said so. */
export function useCanEdit(): boolean {
  const { data } = useQuery({
    queryKey: ["access"],
    queryFn: async () => {
      const { data, error } = await api.GET("/api/v1/auth/verify", {});
      if (error) throw new Error("access request failed");
      return data;
    },
    staleTime: Infinity,
  });
  return data !== undefined && !data.read_only; // servers up to v0.40.0 don't say, and have no read-only tokens
}

/** Server build version — static per process, cache aggressively. */
export function useVersion() {
  return useQuery({
    queryKey: ["version"],
    queryFn: async () => {
      const { data, error } = await api.GET("/api/v1/version", {});
      if (error) throw new Error("version request failed");
      return data;
    },
    staleTime: Infinity,
  });
}

/** Save edited rules (validated + hot-reloaded server-side). Throws the
 *  server's message on 400 so the editor can surface it. */
export async function putRules(rules: unknown[]): Promise<void> {
  // The server re-validates by compiling; cast the parsed JSON to the wire type.
  const { error } = await api.PUT("/api/v1/config/rules", {
    body: { rules: rules as components["schemas"]["Rule"][] },
  });
  if (error) throw new Error(error.error ?? "rules rejected");
}

/** What a rule set would change about the stored events. */
export async function previewRules(rules: unknown[]) {
  const { data, error } = await api.POST("/api/v1/config/rules/preview", {
    body: { rules: rules as components["schemas"]["Rule"][] },
  });
  if (error) throw new Error(error.error ?? "rules rejected");
  return data;
}

export async function putTagPatterns(tagPatterns: string[]): Promise<void> {
  const { error } = await api.PUT("/api/v1/config/tag_patterns", {
    body: { tag_patterns: tagPatterns },
  });
  if (error) throw new Error(error.error ?? "tag patterns rejected");
}

export async function putImagePatterns(patterns: unknown[]): Promise<void> {
  const { error } = await api.PUT("/api/v1/config/image_patterns", {
    body: { image_patterns: patterns as components["schemas"]["ImagePattern"][] },
  });
  if (error) throw new Error(error.error ?? "image patterns rejected");
}

export async function resetImagePatterns(): Promise<void> {
  const { error } = await api.DELETE("/api/v1/config/image_patterns", {});
  if (error) throw new Error(error.error ?? "reset failed");
}

export async function resetRules(): Promise<void> {
  const { error } = await api.DELETE("/api/v1/config/rules", {});
  if (error) throw new Error(error.error ?? "reset failed");
}

export async function resetTagPatterns(): Promise<void> {
  const { error } = await api.DELETE("/api/v1/config/tag_patterns", {});
  if (error) throw new Error(error.error ?? "reset failed");
}

export function useFacets() {
  return useQuery({
    queryKey: ["facets"],
    queryFn: async () => {
      const { data, error } = await api.GET("/api/v1/facets", {});
      if (error) throw new Error("facets request failed");
      return data;
    },
    staleTime: 60_000, // facets change slowly; don't refetch on every open
  });
}

/**
 * Services × environments deploy grid (Diff view). `at` (RFC3339) reconstructs
 * the grid as of a past instant; omitted/undefined shows current state.
 */
export function useMatrix(envs: string[], at?: string, scope?: AggScope) {
  return useQuery({
    queryKey: ["matrix", envs, at ?? "", scope],
    // Without envs the server picks its own; the page has chosen none.
    enabled: envs.length > 0,
    queryFn: async () => {
      // env is the column axis here; service/owner narrow the rows.
      const query: { envs?: string; at?: string; service?: string; owner?: string } = {
        ...scopeQuery(scope),
      };
      query.envs = envs.join(",");
      if (at) query.at = at;
      const { data, error } = await api.GET("/api/v1/matrix", {
        params: { query },
      });
      if (error) throw new Error("matrix request failed");
      return data;
    },
  });
}

/** What should have happened by now and didn't. Time alone makes things overdue. */
export function useOverdue(service: string, owner: string) {
  return useQuery({
    queryKey: ["overdue", service, owner],
    refetchInterval: 5 * 60_000,
    queryFn: async () => {
      const { data, error, response } = await api.GET("/api/v1/overdue", {
        params: { query: scopeQuery({ service, owner }) },
      });
      if (response.status === 404) return null; // a server up to v0.43.0
      if (error) throw new Error("overdue request failed");
      return data;
    },
  });
}

/** What promoting `from` to `to` would ship. */
export function usePending(from: string, to: string, at?: string, scope?: AggScope) {
  return useQuery({
    queryKey: ["matrix", "pending", from, to, at ?? "", scope],
    queryFn: async () => {
      const query = { ...scopeQuery(scope), from, to, ...(at ? { at } : {}) };
      const { data, error, response } = await api.GET("/api/v1/pending", { params: { query } });
      if (response.status === 404) return null; // a server up to v0.42.0
      if (error) throw new Error("pending request failed");
      return data;
    },
  });
}

/** Recent deploys and rollbacks of one service, for the service-detail page + its metrics. */
export function useServiceDeploys(service: string | null, opts?: ServiceEventOpts) {
  return useServiceEvents("deploy,rollback", service, 500, opts);
}

export function useServiceAlerts(service: string | null, opts?: ServiceEventOpts) {
  return useServiceEvents("alert", service, 100, opts);
}

interface ServiceEventOpts {
  env?: string;
  since?: string;
  until?: string;
}

function useServiceEvents(kind: string, service: string | null, limit: number, opts?: ServiceEventOpts) {
  return useQuery({
    queryKey: ["events", "service", kind, service, opts],
    enabled: !!service,
    queryFn: async () => {
      const query: Record<string, string | number> = { service: service!, kind, limit };
      if (opts?.env) query.env = opts.env;
      if (opts?.since) query.since = opts.since;
      if (opts?.until) query.until = opts.until;
      const { data, error } = await api.GET("/api/v1/events", { params: { query } });
      if (error) throw new Error(`service ${kind} request failed`);
      return data.events ?? [];
    },
  });
}

function blastQuery(id: string, window: string) {
  return queryOptions({
    queryKey: ["blast", id, window],
    queryFn: async () => {
      const { data, error } = await api.GET("/api/v1/blast", {
        params: { query: { id, window } },
      });
      if (error) throw new Error("blast request failed");
      return data;
    },
  });
}

type Event = components["schemas"]["Event"];

/** One alert. The ranking's answer carries the event it was asked about. */
export function useAlert(id: string | null) {
  return useQuery({ ...blastQuery(id ?? "", "2h"), enabled: !!id, select: (d) => d.anchor ?? null });
}

/**
 * The changes most likely behind an alert. `start` is when it began: a resolved
 * alert's own time is when it ended, and nothing deployed later can be a cause.
 */
export function useCauses(alert: Event | null | undefined, start: string, window: string) {
  return useQuery({
    queryKey: ["blast", "causes", alert?.id, start, window],
    enabled: !!alert,
    // Looking further back keeps the list in place; another alert has other causes.
    placeholderData: (previous, last) => (last?.queryKey[2] === alert?.id ? previous : undefined),
    queryFn: async () => {
      const { id, ts, env, service } = alert!;
      const query = ts === start ? { id, window } : { ts: start, env, service, window };
      const { data, error } = await api.GET("/api/v1/blast", { params: { query } });
      if (error) throw new Error("blast request failed");
      return data;
    },
  });
}

const LINE_PAGE = 1000;
const LINE_PAGES = 5;

/**
 * Everything the timeline's lines are drawn from. Stops after 5,000 events;
 * `completeSince` then says how far back they go.
 */
export function useTimelineEvents(filters: EventFilters, enabled = true) {
  const query = clean({ ...filters, kind: LINE_KINDS.join(",") });
  return useQuery({
    queryKey: ["events", "lines", query],
    enabled,
    // Zooming redraws what is already here while the rest loads; another
    // environment has nothing in common with the last one.
    placeholderData: (previous, last) =>
      (last?.queryKey[2] as EventFilters | undefined)?.env === query.env ? previous : undefined,
    queryFn: async () => {
      const events: Event[] = [];
      let cursor: string | undefined;
      for (let page = 0; page < LINE_PAGES; page++) {
        const { data, error } = await api.GET("/api/v1/events", {
          params: { query: { ...query, cursor, limit: LINE_PAGE } },
        });
        if (error) throw new Error("timeline request failed");
        events.push(...(data.events ?? []));
        cursor = data.next_cursor || undefined;
        if (!cursor) break;
      }
      return { events, completeSince: cursor ? events[events.length - 1]?.ts : undefined };
    },
  });
}

/**
 * Alerts for the timeline: all that ended or began since `since`, and those still
 * firing from before. No end: one that resolved later was firing in the period.
 */
export function useTimelineAlerts(since: string, scope: AggScope) {
  const facets = { cluster: scope.cluster, service: scope.service, owner: scope.owner };
  return useQuery({
    queryKey: ["events", "timeline-alerts", since, facets],
    placeholderData: keepPreviousData,
    queryFn: async () => {
      const query = clean({ ...facets, kind: "alert" });
      const [recent, open] = await Promise.all([
        api.GET("/api/v1/events", { params: { query: { ...query, since, limit: LINE_PAGE } } }),
        api.GET("/api/v1/events", { params: { query: { ...query, status: "started", limit: 100 } } }),
      ]);
      if (recent.error || open.error) throw new Error("alerts request failed");
      return [...new Map([...(recent.data.events ?? []), ...(open.data.events ?? [])].map((e) => [e.id, e])).values()];
    },
  });
}

/**
 * Alerts in the 24 hours after any of these deploys, in the same env or
 * service, newest first. Each is listed once, with the last deploy before it.
 */
export function useAlertsAfter(deploys: Event[]) {
  return useQueries({
    queries: deploys.map((d) => blastQuery(d.id, "24h")),
    combine: (results) => {
      const byAlert = new Map<string, { alert: Event; deploy: Event }>();
      results.forEach((r, i) => {
        for (const { event: alert } of r.data?.suspects ?? []) {
          if (!mayComeFrom(alert, deploys[i])) continue;
          const other = byAlert.get(alert.id)?.deploy;
          if (!other || Date.parse(other.ts) < Date.parse(deploys[i].ts)) byAlert.set(alert.id, { alert, deploy: deploys[i] });
        }
      });
      return {
        data: [...byAlert.values()].sort((a, b) => Date.parse(b.alert.ts) - Date.parse(a.alert.ts)),
        isLoading: results.some((r) => r.isLoading),
        failed: results.some((r) => r.error && !r.data),
      };
    },
  });
}

/** One event with why it failed and what it brought; null from a server that can't say. */
export function useEvent(id: string) {
  return useQuery({
    queryKey: ["event", id],
    queryFn: async () => {
      const { data, response } = await api.GET("/api/v1/events/{id}", { params: { path: { id } } });
      if (response.status === 404) return null;
      if (!data) throw new Error("event request failed");
      return data;
    },
  });
}

/** The where-journey for a ref (git sha / tag / artifact), for the drawer. */
export function useWhere(ref: string | null) {
  return useQuery({
    queryKey: ["where", ref],
    enabled: !!ref,
    queryFn: async () => {
      const { data, error } = await api.GET("/api/v1/where/{ref}", {
        params: { path: { ref: ref! } },
      });
      if (error) throw new Error("where request failed");
      return data;
    },
  });
}
