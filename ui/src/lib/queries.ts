import { queryOptions, useInfiniteQuery, useQueries, useQuery } from "@tanstack/react-query";
import type { components } from "@/api/schema";
import { api } from "@/lib/api";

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

export function useDoctor() {
  return useQuery({
    queryKey: ["doctor"],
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
  });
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

export async function putTagPatterns(tagPatterns: string[]): Promise<void> {
  const { error } = await api.PUT("/api/v1/config/tag_patterns", {
    body: { tag_patterns: tagPatterns },
  });
  if (error) throw new Error(error.error ?? "tag patterns rejected");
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

/** Recent deploys for one service, for the service-detail page + its metrics. */
export function useServiceDeploys(service: string | null, opts?: ServiceEventOpts) {
  return useServiceEvents("deploy", service, 500, opts);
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

/** Ranked suspect changes for an alert (or alerts following a change). */
export function useBlast(id: string | null, window: string) {
  return useQuery({ ...blastQuery(id ?? "", window), enabled: !!id });
}

type Event = components["schemas"]["Event"];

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
        for (const { event: alert, reasons } of r.data?.suspects ?? []) {
          if (!reasons.some((reason) => reason.startsWith("same"))) continue;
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
