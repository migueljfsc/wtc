import { useCallback, useMemo } from "react";
import { useNavigate, useSearchParams } from "react-router-dom";
import { AlertPanel } from "@/components/board/AlertPanel";
import { BoardGrid } from "@/components/board/BoardGrid";
import { ChangePanel } from "@/components/board/ChangePanel";
import { OpenAlerts } from "@/components/board/OpenAlerts";
import { HeatKey } from "@/components/HeatKey";
import { Notice, PageHead } from "@/components/Page";
import { boardTitle, classify, isSameSha, matchesScope } from "@/lib/board";
import { isEphemeral, orderEnvs, targetEnv } from "@/lib/envOrder";
import { dateTime } from "@/lib/format";
import { useChangesets, useFacets } from "@/lib/queries";
import { useScope } from "@/lib/scope";
import { windowEnd } from "@/lib/scopeParams";
import { useScopedLink } from "@/lib/useScopedLink";

/** Home: how far each change has got, and what is wrong right now. */
export function Board() {
  const { scope } = useScope();
  const [params] = useSearchParams();
  const navigate = useNavigate();
  const link = useScopedLink();
  const end = windowEnd(scope);
  const facets = useFacets();
  // Unfiltered on purpose: whether a change was replaced depends on changes the
  // filters may hide. They apply after sorting into groups.
  const changes = useChangesets(scope.since, end);

  const all = changes.data?.changesets;
  const columns = useMemo(
    () => orderEnvs((facets.data?.envs ?? []).filter((e) => !isEphemeral(e))),
    [facets.data],
  );
  const target = targetEnv(columns);
  const sorted = useMemo(() => classify(all ?? [], columns, target), [all, columns, target]);
  const rows = useMemo(
    () => sorted.filter((r) => matchesScope(r.change, scope)),
    [sorted, scope],
  );

  // The open panel lives in the URL, so it can be shared and Back closes it.
  const change = params.get("change");
  const alert = params.get("alert");
  // From the unfiltered list: a shared link must open whatever the filters are.
  const open = change ? sorted.find((r) => isSameSha(r.change.sha, change)) : undefined;
  const close = useCallback(() => navigate(link("/")), [navigate, link]);

  const loading = changes.isLoading || facets.isLoading;
  const failed = changes.error || facets.error;
  return (
    <>
      <PageHead
        title={loading || failed ? "Changes" : boardTitle(rows, target)}
        note={end ? `As it was on ${dateTime(end)}` : undefined}
      >
        <HeatKey />
      </PageHead>

      {!end && <OpenAlerts env={scope.env} service={scope.service} />}

      {loading ? (
        <Notice>Loading changes…</Notice>
      ) : failed ? (
        <Notice tone="failed">Changes didn’t load. Check that the wtc server is reachable, then reload the page.</Notice>
      ) : rows.length === 0 ? (
        <Notice>
          {all?.length
            ? "No changes match. Try a longer time range or fewer filters."
            : "No changes in this time range. They appear here once a build or deploy with a commit arrives."}
        </Notice>
      ) : (
        <BoardGrid
          rows={rows}
          columns={columns}
          target={target}
          now={end ? Date.parse(end) : undefined}
          selected={change ?? undefined}
        />
      )}

      {change ? (
        <ChangePanel
          reference={change}
          change={open?.change}
          waitingFor={open?.group === "waiting" ? target : undefined}
          onClose={close}
        />
      ) : (
        alert && <AlertPanel id={alert} onClose={close} />
      )}
    </>
  );
}
