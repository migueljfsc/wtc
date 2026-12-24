import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useSearchParams } from "react-router-dom";
import { Star, X } from "lucide-react";
import type { components } from "@/api/schema";
import { FilterBar } from "@/components/timeline/FilterBar";
import { EventRow } from "@/components/timeline/EventRow";
import { EventDrawer } from "@/components/timeline/EventDrawer";
import { HeatKey } from "@/components/HeatKey";
import { Notice, PageHead } from "@/components/Page";
import { Button } from "@/components/ui/button";
import { useEventsInfinite, useFacets, type EventFilters } from "@/lib/queries";
import { useScope } from "@/lib/scope";
import { windowEnd } from "@/lib/scopeParams";
import {
  deleteFilter,
  loadSavedFilters,
  saveFilter,
  type SavedFilter,
} from "@/lib/savedFilters";

type Event = components["schemas"]["Event"];
type AdvancedKey = "source" | "kind" | "status" | "actor";
const ADVANCED_KEYS: AdvancedKey[] = ["source", "kind", "status", "actor"];

export function Timeline() {
  const { scope } = useScope();
  const [params, setParams] = useSearchParams();
  const [selected, setSelected] = useState<Event | null>(null);
  const [saved, setSaved] = useState<SavedFilter[]>(() => loadSavedFilters());

  // Advanced facets + the changeset `ref` live in the URL, refining the global
  // scope (env/service/owner/repo/time/search, which come from the scope bar).
  const advanced = useMemo<EventFilters>(() => {
    const f: EventFilters = {};
    for (const k of ADVANCED_KEYS) {
      const v = params.get(k);
      if (v) f[k] = v;
    }
    return f;
  }, [params]);
  const ref = params.get("ref") || undefined;

  const effective = useMemo<EventFilters>(
    () => ({
      env: scope.env || undefined,
      cluster: scope.cluster || undefined,
      service: scope.service || undefined,
      owner: scope.owner || undefined,
      repo: scope.repo || undefined,
      q: scope.q || undefined,
      since: scope.since,
      until: windowEnd(scope),
      ref,
      ...advanced,
    }),
    [scope, advanced, ref],
  );

  const facets = useFacets();
  const events = useEventsInfinite(effective);
  const rows = useMemo(
    () => events.data?.pages.flatMap((p) => p.events ?? []) ?? [],
    [events.data],
  );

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

  const onSelect = useCallback(
    (key: AdvancedKey, value: string) =>
      patchParams((p) => {
        if (value) p.set(key, value);
        else p.delete(key);
      }),
    [patchParams],
  );

  const refineActive = ADVANCED_KEYS.some((k) => params.get(k)) || !!ref;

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

  const closeDrawer = useCallback(() => setSelected(null), []);

  const onDelete = useCallback((name: string) => setSaved(deleteFilter(name)), []);

  return (
    <>
      <PageHead title="Timeline">
        <HeatKey />
      </PageHead>

      <div className="mb-4 flex flex-wrap items-start gap-2">
      <FilterBar
        filters={advanced}
        onSelect={onSelect}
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
      </div>

      {events.isLoading ? (
        <Notice>Loading events…</Notice>
      ) : events.error ? (
        <Notice tone="failed">Events didn’t load. Check that the wtc server is reachable, then reload the page.</Notice>
      ) : rows.length === 0 ? (
        <Notice>No events match. Try a longer time range or fewer filters.</Notice>
      ) : (
        <div className="-mx-3 space-y-0.5">
          {rows.map((e) => (
            <EventRow key={e.id} event={e} onSelect={setSelected} />
          ))}
        </div>
      )}

      {hasNextPage && (
        <div ref={sentinel} className="p-3 text-center">
          <Button variant="ghost" size="sm" onClick={() => fetchNextPage()} disabled={isFetchingNextPage}>
            {isFetchingNextPage ? "Loading…" : "Load more"}
          </Button>
        </div>
      )}

      <EventDrawer event={selected} onClose={closeDrawer} />
    </>
  );
}
