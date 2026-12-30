import { useCallback, useMemo } from "react";
import { Link, Navigate, useLocation, useNavigate, useSearchParams } from "react-router-dom";
import { BoardGrid } from "@/components/board/BoardGrid";
import { ChangePanel } from "@/components/board/ChangePanel";
import { OpenAlerts } from "@/components/board/OpenAlerts";
import { Overdue } from "@/components/board/Overdue";
import { HeatKey } from "@/components/HeatKey";
import { Notice, PageHead } from "@/components/Page";
import { boardTitle, classify, emptyBoard, findChange, matchesScope } from "@/lib/board";
import { lastingEnvs, targetEnv } from "@/lib/envOrder";
import { dateTime } from "@/lib/format";
import { useChangesets, useDeployStats, useFacets } from "@/lib/queries";
import { useScope } from "@/lib/scope";
import { oldAlertLink, windowEnd } from "@/lib/scopeParams";
import { useScopedLink } from "@/lib/useScopedLink";

function Empty({ since, until }: { since: string; until?: string }) {
  const link = useScopedLink();
  const stats = useDeployStats(since, until);
  if (stats.isLoading) return "Loading changes…";
  const deploys = (stats.data?.envs ?? []).reduce((n, e) => n + e.total, 0);
  return (
    <>
      {emptyBoard(deploys)}{" "}
      {deploys > 0 && (
        <Link to={link("/timeline")} className="font-medium text-primary underline-offset-4 hover:underline">
          Show them on the timeline
        </Link>
      )}
    </>
  );
}

/** Home: how far each change has got, and what is wrong right now. */
export function Board() {
  const { scope } = useScope();
  const [params] = useSearchParams();
  const navigate = useNavigate();
  const { search } = useLocation();
  const link = useScopedLink();
  const end = windowEnd(scope);
  const facets = useFacets();
  // Unfiltered on purpose: whether a change was replaced depends on changes the
  // filters may hide. They apply after sorting into groups.
  const changes = useChangesets(scope.since, end);

  const all = changes.data?.changesets;
  const columns = useMemo(() => lastingEnvs(facets.data, end), [facets.data, end]);
  const target = targetEnv(columns);
  const sorted = useMemo(() => classify(all ?? [], columns, target), [all, columns, target]);
  const rows = useMemo(
    () => sorted.filter((r) => matchesScope(r.change, scope, r.group === "waiting" ? target : undefined)),
    [sorted, scope, target],
  );

  // The open panel lives in the URL, so it can be shared and Back closes it.
  const change = params.get("change");
  // From the unfiltered list: a shared link must open whatever the filters are.
  const found = change ? findChange(all ?? [], change) : undefined;
  const open = found && sorted.find((r) => r.change === found);
  const close = useCallback(() => navigate(link("/"), { replace: true }), [navigate, link]);

  const loading = changes.isLoading || facets.isLoading;
  if (params.get("alert") && !change) return <Navigate to={oldAlertLink(search)} replace />;

  // A failed refresh keeps what is already on screen.
  const failed = !loading && !(all && facets.data);
  return (
    <>
      <PageHead
        title={loading || failed ? "Changes" : boardTitle(rows, target, sorted.filter((r) => r.group === "waiting").length)}
        note={end ? `As it was on ${dateTime(end)}` : undefined}
      >
        <HeatKey />
      </PageHead>

      <OpenAlerts env={scope.env} service={scope.service} />
      {!end && <Overdue env={scope.env} service={scope.service} owner={scope.owner} />}

      {loading ? (
        <Notice>Loading changes…</Notice>
      ) : failed ? (
        <Notice tone="failed">Changes didn’t load. Check that the wtc server is reachable, then reload the page.</Notice>
      ) : rows.length === 0 ? (
        <Notice>
          {all?.length ? "No changes match. Try a longer time range or fewer filters." : <Empty since={scope.since} until={end} />}
        </Notice>
      ) : (
        <BoardGrid
          rows={rows}
          columns={columns}
          target={target}
          now={end ? Date.parse(end) : undefined}
          selected={found?.sha}
        />
      )}

      {change && (
        <ChangePanel
          reference={found?.sha ?? change}
          asOf={end}
          change={open?.change}
          waitingFor={open?.group === "waiting" ? target : undefined}
          onClose={close}
        />
      )}
    </>
  );
}
