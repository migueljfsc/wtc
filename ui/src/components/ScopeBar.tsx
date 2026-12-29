import { useEffect, useState } from "react";
import { useSearchParams } from "react-router-dom";
import { Clock, Search, X } from "lucide-react";
import { useScope, RANGE_PRESETS } from "@/lib/scope";
import { narrow, prune } from "@/lib/narrow";
import { useFacets } from "@/lib/queries";
import { useDebouncedValue } from "@/lib/useDebouncedValue";
import { daysAgoISO, toLocalInput, fromLocalInput } from "@/lib/format";
import { momentRange, type FilterKey, type PageFilters } from "@/lib/pageFilters";
import { MultiSelect } from "@/components/timeline/MultiSelect";
import { Input } from "@/components/ui/input";
import { cn } from "@/lib/utils";

/**
 * The global scope bar: one shared filter (time range + facets + search) that
 * every analytical page reads from the URL. Rendered once in the app shell, with
 * the filters the current page uses. The others stay in the URL for the next page.
 */
export function ScopeBar({ page }: { page: PageFilters }) {
  const { scope, setScope } = useScope();
  const has = (key: FilterKey) => page.filters.includes(key);
  const active = page.filters.filter((k) => scope[k] !== "");
  const facets = useFacets();

  const offered = facets.data ? narrow(facets.data, scope) : { repos: [], services: [] };

  const [showFacets, setShowFacets] = useState(false);
  const activeFacets = active.filter((k) => k !== "q").length;

  // The changeset drill-in (?ref=…, exact match) surfaces here as a clearable
  // chip so it reads as one of the top-bar filters, not a hidden one.
  const [params, setParams] = useSearchParams();
  const ref = params.get("ref");
  const clearRef = () =>
    setParams((p) => {
      const n = new URLSearchParams(p);
      n.delete("ref");
      return n;
    });

  // Debounce the search box so typing doesn't churn the URL/refetch per key.
  const [search, setSearch] = useState(scope.q);
  // Reflect an externally-set q (e.g. clicking a change) back into the box —
  // the "adjust state when a value changes" pattern, no effect needed. The
  // debounce always pushes the current search, so this never clobbers typing.
  const [prevQ, setPrevQ] = useState(scope.q);
  if (scope.q !== prevQ) {
    setPrevQ(scope.q);
    setSearch(scope.q);
  }
  const debounced = useDebouncedValue(search, 350);
  useEffect(() => {
    if (debounced !== scope.q) setScope({ q: debounced });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [debounced]);

  return (
    <div className="flex flex-wrap items-center gap-2 px-4 py-2 sm:px-6">
      {has("q") && (
        <div className="relative w-56 max-[620px]:w-auto max-[620px]:flex-1">
          <Search className="pointer-events-none absolute left-2.5 top-1/2 size-4 -translate-y-1/2 text-muted-foreground" />
          <Input
            className="h-8 pl-8"
            aria-label="Search changes"
            placeholder="Search changes"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
          />
        </div>
      )}

      {/* On phones the facets fold behind one button so the page starts higher. */}
      <button
        type="button"
        aria-expanded={showFacets}
        onClick={() => setShowFacets((v) => !v)}
        className="h-8 rounded-lg bg-band px-3 font-medium text-muted-foreground aria-expanded:bg-band-strong aria-expanded:text-foreground min-[621px]:hidden"
      >
        Filters{activeFacets > 0 && ` (${activeFacets})`}
      </button>

      <div className={cn("flex-wrap items-center gap-2 min-[621px]:flex", showFacets ? "flex max-[620px]:order-1 max-[620px]:w-full" : "hidden")}>
      {has("env") && <MultiSelect label="env" value={scope.env} options={facets.data?.envs ?? []} onChange={(v) => setScope({ env: v })} />}
      {has("cluster") && <MultiSelect label="cluster" value={scope.cluster} options={facets.data?.clusters ?? []} onChange={(v) => setScope({ cluster: v })} searchable />}
      {/* Widest first: an owner has repos, a repo has services. Each narrows the next. */}
      {has("owner") && <MultiSelect label="owner" value={scope.owner} options={facets.data?.owners ?? []} onChange={(v) => setScope(prune(facets.data, scope, { owner: v }))} searchable />}
      {has("repo") && <MultiSelect label="repo" value={scope.repo} options={offered.repos} onChange={(v) => setScope(prune(facets.data, scope, { repo: v }))} searchable />}
      {has("service") && <MultiSelect label="service" value={scope.service} options={offered.services} onChange={(v) => setScope({ service: v })} searchable />}
      </div>

      {ref && (
        <span className="inline-flex items-center gap-1 rounded-full bg-band-strong py-1 pl-3 pr-1.5 text-[13px]">
          Change <span className="font-semibold">{ref.split(",")[0].slice(0, 7)}</span>
          <button
            aria-label="Clear change filter"
            onClick={clearRef}
            className="rounded-full p-0.5 text-muted-foreground hover:text-foreground"
          >
            <X className="size-3" />
          </button>
        </span>
      )}

      {active.length > 0 && (
        <button
          onClick={() => setScope(Object.fromEntries(active.map((k) => [k, ""])))}
          className="text-[13px] text-muted-foreground underline-offset-2 hover:text-foreground hover:underline"
        >
          Clear filters
        </button>
      )}

      {page.time === "moment" ? <Moment /> : <Period endsNow={page.time === "since"} />}
    </div>
  );
}

/** A stretch of time. Custom takes both ends, unless it ends now, and one that ends in the past shows pages as of then. */
function Period({ endsNow }: { endsNow: boolean }) {
  const { scope, setScope } = useScope();
  return (
    <div className="flex flex-wrap items-center gap-1.5 min-[621px]:ml-auto min-[621px]:justify-end">
      <div className="flex items-center gap-0.5 rounded-lg bg-band p-0.5">
        <Clock className="mx-1 size-3.5 text-muted-foreground" />
        {RANGE_PRESETS.map((p) => (
          <button
            key={p.key}
            onClick={() => setScope({ range: p.key })}
            className={cn(
              "rounded-md px-2 py-1 text-[13px] font-medium transition-colors",
              scope.range === p.key
                ? "bg-raised text-foreground"
                : "text-muted-foreground hover:text-foreground",
            )}
          >
            {p.label}
          </button>
        ))}
        <button
          onClick={() => setScope({ range: "custom", since: scope.since, until: scope.until })}
          className={cn(
            "rounded-md px-2 py-1 text-[13px] font-medium transition-colors",
            scope.range === "custom"
              ? "bg-raised text-foreground"
              : "text-muted-foreground hover:text-foreground",
          )}
        >
          Custom
        </button>
      </div>

      {scope.range === "custom" && (
        <div className="flex flex-wrap items-center gap-1.5 text-[13px] text-muted-foreground">
          <input
            type="datetime-local"
            aria-label={endsNow ? "Since" : "From"}
            value={toLocalInput(scope.since)}
            onChange={(e) => e.target.value && setScope({ range: "custom", since: fromLocalInput(e.target.value) })}
            className="h-8 min-w-0 rounded-lg bg-band px-2 text-foreground [&::-webkit-calendar-picker-indicator]:cursor-pointer"
          />
          {!endsNow && (
            <>
              <span>to</span>
              <input
                type="datetime-local"
                aria-label="To"
                value={toLocalInput(scope.until)}
                onChange={(e) => e.target.value && setScope({ range: "custom", until: fromLocalInput(e.target.value) })}
                className="h-8 min-w-0 rounded-lg bg-band px-2 text-foreground [&::-webkit-calendar-picker-indicator]:cursor-pointer"
              />
            </>
          )}
        </div>
      )}
    </div>
  );
}

/** Now, or how it was: for pages that show one state and not a period. */
function Moment() {
  const { scope, setScope } = useScope();
  const past = scope.range === "custom";
  const choice = (chosen: boolean) =>
    cn(
      "rounded-md px-2 py-1 text-[13px] font-medium transition-colors",
      chosen ? "bg-raised text-foreground" : "text-muted-foreground hover:text-foreground",
    );
  return (
    <div className="flex flex-wrap items-center gap-1.5 min-[621px]:ml-auto min-[621px]:justify-end">
      <div className="flex items-center gap-0.5 rounded-lg bg-band p-0.5">
        <Clock className="mx-1 size-3.5 text-muted-foreground" />
        <button type="button" aria-pressed={!past} onClick={() => setScope({ range: "7d" })} className={choice(!past)}>
          Now
        </button>
        <button
          type="button"
          aria-pressed={past}
          onClick={() => !past && setScope(momentRange(daysAgoISO(1), scope.since))}
          className={choice(past)}
        >
          In the past
        </button>
      </div>
      {past && (
        <input
          type="datetime-local"
          aria-label="As it was on"
          value={toLocalInput(scope.until)}
          onChange={(e) => e.target.value && setScope(momentRange(fromLocalInput(e.target.value), scope.since))}
          className="h-8 min-w-0 rounded-lg bg-band px-2 text-[13px] text-foreground [&::-webkit-calendar-picker-indicator]:cursor-pointer"
        />
      )}
    </div>
  );
}
