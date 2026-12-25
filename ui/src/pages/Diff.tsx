import { useMemo, useState } from "react";
import { useFacets, useMatrix } from "@/lib/queries";
import { useAggScope } from "@/lib/useAggScope";
import { useScope } from "@/lib/scope";
import { windowEnd } from "@/lib/scopeParams";
import { isEphemeral, orderEnvs } from "@/lib/envOrder";
import { diffTitle, isUnsure, splitRows } from "@/lib/versions";
import { dateTime } from "@/lib/format";
import { HeatKey } from "@/components/HeatKey";
import { Notice, PageHead } from "@/components/Page";
import { PendingChanges } from "@/components/PendingChanges";
import { VersionBars, type VersionRow } from "@/components/VersionBars";

export function Diff() {
  const { scope } = useScope();
  const agg = useAggScope(scope);
  const facets = useFacets();
  const allEnvs = useMemo(
    () => orderEnvs((facets.data?.envs ?? []).filter((e) => !isEphemeral(e))),
    [facets.data],
  );

  // Default selection = every non-ephemeral env, in promotion order. Once the
  // user deselects, keep their choice (don't clobber on refetch).
  const [chosen, setChosen] = useState<string[] | null>(null);
  const selected = chosen ?? allEnvs;

  // Point-in-time comes from the global time range: a custom range ending in the
  // past reconstructs the state as of then; the presets end "now" (current).
  const at = windowEnd(scope);

  const matrix = useMatrix(selected, at, { service: agg.service, owner: agg.owner });

  function toggle(env: string) {
    const set = new Set(selected);
    if (set.has(env)) set.delete(env);
    else set.add(env);
    setChosen(orderEnvs([...set]));
  }

  const rows = matrix.data?.services ?? [];
  const now = at ? new Date(at).getTime() : undefined;

  return (
    <>
      <PageHead
        title={matrix.data ? diffTitle(matrix.data.envs, rows) : "Diff"}
        note={at ? `As it was on ${dateTime(at)}` : undefined}
      >
        <HeatKey />
      </PageHead>

      {allEnvs.length > 0 && (
        <div className="mb-5 flex flex-wrap items-center gap-1.5" role="group" aria-label="Environments to compare">
          <span className="mr-1 text-[13px] text-muted-foreground">Compare</span>
          {allEnvs.map((e) => (
            <button
              key={e}
              type="button"
              aria-pressed={selected.includes(e)}
              onClick={() => toggle(e)}
              className="rounded-full bg-band px-3 py-1 text-[13px] font-medium text-muted-foreground transition-colors hover:text-foreground aria-pressed:bg-band-strong aria-pressed:text-foreground aria-pressed:shadow-[inset_0_0_0_1.5px_var(--ring)]"
            >
              {e}
            </button>
          ))}
        </div>
      )}

      {matrix.isLoading || facets.isLoading ? (
        <Notice>Loading versions…</Notice>
      ) : matrix.error || facets.error ? (
        <Notice tone="failed">Versions didn’t load. Check that the wtc server is reachable, then reload the page.</Notice>
      ) : selected.length === 0 ? (
        <Notice>
          {allEnvs.length === 0
            ? "No environments yet. They appear here after their first deploy."
            : "Choose at least one environment to compare."}
        </Notice>
      ) : rows.length === 0 ? (
        <Notice>No deploys match these filters.</Notice>
      ) : (
        <>
          <Rows key={selected.join()} envs={matrix.data?.envs ?? []} services={rows} now={now} />
          <p className="mt-4 text-[13px] text-muted-foreground">
            A joined bar means those environments run the same version. An outlined one hasn’t caught up with the first environment.
            {rows.some((r) => isUnsure(matrix.data?.envs ?? [], r)) &&
              " Where wtc only knows the commit or the chart’s version, the images can still differ."}
          </p>
          {selected.length > 1 && (
            <PendingChanges
              key={`changes ${selected.join()}`}
              from={selected[selected.length - 2]}
              to={selected[selected.length - 1]}
              at={at}
              scope={{ service: agg.service, owner: agg.owner }}
            />
          )}
        </>
      )}
    </>
  );
}

const SHOWN = 20;

/** The services that differ first. A long list keeps the rest behind a button. */
function Rows({ envs, services, now }: {
  envs: string[];
  services: { service: string; cells: VersionRow["cells"] }[];
  now?: number;
}) {
  const [all, setAll] = useState(false);
  const { different, same } = useMemo(() => {
    const rows = services.map((s) => ({ name: s.service, cells: s.cells }));
    return splitRows(envs, rows);
  }, [envs, services]);
  const sorted = [...different, ...same];
  // In a long list only what differs matters, unless nothing does.
  const long = sorted.length > SHOWN;
  const first = long ? (different.length > 0 ? different : same).slice(0, SHOWN) : sorted;
  const hidden = services.length - first.length;
  return (
    <>
      <VersionBars envs={envs} rows={all ? sorted : first} now={now} />
      {hidden > 0 && (
        <div className="mt-3 flex flex-wrap items-baseline gap-x-3 text-[13px]">
          <button
            type="button"
            aria-expanded={all}
            onClick={() => setAll((v) => !v)}
            className="font-medium text-primary underline-offset-4 hover:underline"
          >
            {all ? "Show fewer" : `Show all ${services.length} services`}
          </button>
          {!all && different.length > 0 && same.length > 0 && (
            <span className="text-muted-foreground">
              {same.length} {same.length === 1 ? "service shows" : "services show"} no difference
            </span>
          )}
        </div>
      )}
    </>
  );
}
