import { useEffect, useMemo, useState } from "react";
import { useSearchParams } from "react-router-dom";
import { Search } from "lucide-react";
import { useFacets, useMatrix } from "@/lib/queries";
import { ServiceDetail } from "@/components/services/ServiceDetail";
import { narrow } from "@/lib/narrow";
import { useScope } from "@/lib/scope";
import { lastingEnvs } from "@/lib/envOrder";
import { useHeat } from "@/lib/useHeat";
import { dateTime, shortAge } from "@/lib/format";
import { windowEnd } from "@/lib/scopeParams";
import { Input } from "@/components/ui/input";
import { HeatKey } from "@/components/HeatKey";
import { Notice, PageHead } from "@/components/Page";

function Freshness({ ts, now }: { ts: string; now?: number }) {
  const heat = useHeat(now);
  return (
    <span style={heat(ts)} title={`Last deploy ${dateTime(ts)}`} className="flex items-center gap-1.5 text-[13px] font-normal">
      <span aria-hidden className="size-2 rounded-full bg-(--heat)" />
      {shortAge(ts, now)}
    </span>
  );
}

export function Services() {
  const facets = useFacets();
  const { scope } = useScope();
  // A custom range ending in the past shows the state as of then, like Diff.
  const at = windowEnd(scope);
  // The bar's `service` facet narrows which services are pickable here; `?svc=`
  // (this page's own param) picks the one whose detail is open — the two don't
  // collide. env/owner/time from the bar flow into the detail below.
  const services = useMemo(() => {
    const all = facets.data ? narrow(facets.data, { owner: scope.owner, repo: scope.repo }).services : [];
    const pick = new Set(scope.service ? scope.service.split(",").filter(Boolean) : []);
    return pick.size === 0 ? all : all.filter((s) => pick.has(s));
  }, [facets.data, scope.service, scope.owner, scope.repo]);

  // When each service last changed anywhere, to spot the busy ones.
  const envs = useMemo(() => lastingEnvs(facets.data, at), [facets.data, at]);
  const matrix = useMatrix(envs, at, { owner: scope.owner });
  const newest = useMemo(
    () =>
      new Map(
        (matrix.data?.services ?? []).map((s) => [
          s.service,
          Object.values(s.cells).reduce((a, c) => (Date.parse(c.ts) > Date.parse(a) ? c.ts : a), new Date(0).toISOString()),
        ]),
      ),
    [matrix.data],
  );

  const [params, setParams] = useSearchParams();
  const selected = params.get("svc");
  const [query, setQuery] = useState("");

  // Merge-write: preserve the rest of the scope (env/owner/time/…) in the URL.
  const selectService = (svc: string, replace = false) =>
    setParams(
      (prev) => {
        const next = new URLSearchParams(prev);
        next.set("svc", svc);
        return next;
      },
      { replace },
    );

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    return q ? services.filter((s) => s.toLowerCase().includes(q)) : services;
  }, [services, query]);

  // Default to the first service once facets load (or when the scope narrowing
  // drops the currently-selected one out of the list).
  useEffect(() => {
    if (services.length > 0 && (!selected || !services.includes(selected))) {
      selectService(services[0], true);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selected, services]);

  return (
    <>
      <PageHead title="Services" note={at ? `As it was on ${dateTime(at)}` : undefined}>
        <HeatKey />
      </PageHead>

      {facets.isLoading && <Notice>Loading services…</Notice>}
      {facets.error && (
        <Notice tone="failed">Services didn’t load. Check that the wtc server is reachable, then reload the page.</Notice>
      )}
      {facets.data && services.length === 0 && (
        <Notice>
          {facets.data.services.length > 0
            ? "No services match these filters."
            : "No services yet. They appear here once their first event arrives."}
        </Notice>
      )}

      {services.length > 0 && (
        <div className="grid gap-x-8 gap-y-6 md:grid-cols-[13rem_minmax(0,1fr)] xl:grid-cols-[19rem_minmax(0,1fr)]">
          {/* Searchable, scrollable list: scales past a wrapping pill wall. */}
          <aside className="space-y-2">
            <div className="relative">
              <Search className="pointer-events-none absolute left-2.5 top-1/2 size-4 -translate-y-1/2 text-muted-foreground" />
              <Input
                className="h-8 pl-8"
                aria-label="Find a service"
                placeholder={`Find in ${services.length} services`}
                value={query}
                onChange={(e) => setQuery(e.target.value)}
              />
            </div>
            <div className="max-h-48 overflow-auto md:max-h-[70vh]">
              {filtered.length === 0 ? (
                <p className="px-3 py-2 text-muted-foreground">No service matches “{query}”.</p>
              ) : (
                <ul>
                  {filtered.map((s) => (
                    <li key={s}>
                      <button
                        type="button"
                        onClick={() => selectService(s)}
                        title={s}
                        aria-current={s === selected}
                        className="flex w-full items-center gap-2.5 rounded-lg px-3 py-1.5 text-left font-medium text-muted-foreground transition-colors hover:text-foreground aria-[current=true]:bg-band-strong aria-[current=true]:text-foreground"
                      >
                        <span className="min-w-0 flex-1 truncate">{s}</span>
                        {newest.has(s) && <Freshness ts={newest.get(s)!} now={at ? Date.parse(at) : undefined} />}
                      </button>
                    </li>
                  ))}
                </ul>
              )}
            </div>
          </aside>

          <div className="min-w-0">
            {selected && (
              <ServiceDetail
                key={selected}
                service={selected}
                scope={{
                  env: scope.env,
                  owner: scope.owner,
                  since: scope.since,
                  until: at,
                  at,
                }}
              />
            )}
          </div>
        </div>
      )}
    </>
  );
}
