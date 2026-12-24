import { Link } from "react-router-dom";
import type { components } from "@/api/schema";
import { HeatKey } from "@/components/HeatKey";
import { Notice, PageHead } from "@/components/Page";
import { useChangesets } from "@/lib/queries";
import { isEphemeral, orderEnvs } from "@/lib/envOrder";
import { dateTime, relativeTime } from "@/lib/format";
import { useScope } from "@/lib/scope";
import { windowEnd } from "@/lib/scopeParams";
import { useHeat } from "@/lib/useHeat";
import { useScopedLink } from "@/lib/useScopedLink";
import { cn } from "@/lib/utils";

type Changeset = components["schemas"]["Changeset"];

/** The people behind a change; automation only when nobody else is listed. */
function people(actors: string[]): string {
  const humans = actors.filter((a) => !/bot(\])?$/i.test(a));
  return (humans.length > 0 ? humans : actors).join(", ");
}

/** Preview envs first, then promotion order, so the furthest stop is last. */
function reached(envs: string[]): string[] {
  return [...envs.filter(isEphemeral), ...orderEnvs(envs.filter((e) => !isEphemeral(e)))];
}

function ChangeRow({ change: cs }: { change: Changeset }) {
  const heat = useHeat();
  const link = useScopedLink();
  const envs = reached(cs.envs);
  const by = people(cs.actors);
  // The timeline narrows to exactly this change by its refs (app sha first, so
  // the filter chip shows the sha people know).
  const refs = [cs.sha, ...cs.refs.filter((r) => r !== cs.sha)].join(",");
  return (
    <li className="relative grid items-center gap-x-6 gap-y-2 rounded-xl -mx-3 px-3 py-2.5 transition-colors hover:bg-band sm:grid-cols-[minmax(0,1.1fr)_minmax(0,1.3fr)_5rem]">
      <div className="min-w-0 leading-snug">
        {/* Stretched over the row, so the whole row opens the change's events. */}
        <Link
          to={link("/timeline", { ref: refs })}
          title={cs.title}
          className="block truncate text-[15px] font-semibold after:absolute after:inset-0 after:rounded-xl focus-visible:outline-none focus-visible:after:outline-2 focus-visible:after:outline-ring"
        >
          {cs.services.join(", ") || cs.title || cs.sha.slice(0, 7)}
        </Link>
        <p className="flex gap-2 text-[13px] text-muted-foreground">
          <Link
            to={link("/where", { ref: cs.sha })}
            title="Trace this commit"
            className="relative z-1 shrink-0 text-primary underline-offset-4 hover:underline"
          >
            {cs.sha.slice(0, 7)}
          </Link>
          <span className="min-w-0 sm:truncate">
            {[cs.services.length > 0 && cs.title, by && `by ${by}`, ...cs.owners].filter(Boolean).join(", ")}
          </span>
        </p>
      </div>

      <div className="flex flex-wrap items-center gap-y-1.5" style={heat(cs.last_ts)}>
        {envs.map((env, i) => (
          <span key={env} className="flex items-center">
            {i > 0 && <span aria-hidden className="route-line h-[3px] w-6 bg-(--heat) opacity-60" />}
            <span
              className={cn(
                "rounded-full px-3 py-0.5 text-[13px] font-semibold",
                i === envs.length - 1 && !cs.failed
                  ? "bg-(--heat) text-(--heat-text)"
                  : "bg-[color-mix(in_srgb,var(--heat)_24%,var(--background))]",
              )}
            >
              {env}
            </span>
          </span>
        ))}
        {cs.failed ? (
          <span className={cn("rounded-full bg-failed-bg px-3 py-0.5 text-[13px] font-semibold text-failed", envs.length > 0 && "ml-3")}>
            Failed
          </span>
        ) : (
          !cs.deployed && <span className="text-[13px] text-muted-foreground">In progress</span>
        )}
      </div>

      <time dateTime={cs.last_ts} title={dateTime(cs.last_ts)} className="text-[13px] text-muted-foreground sm:text-right">
        {relativeTime(cs.last_ts)}
      </time>
    </li>
  );
}

export function Changes() {
  const { scope } = useScope();
  // Only a custom range carries a real end; the presets end "now", which is
  // what the server assumes when `until` is omitted.
  const until = windowEnd(scope);
  const changes = useChangesets(scope.since, until, {
    env: scope.env,
    cluster: scope.cluster,
    service: scope.service,
    owner: scope.owner,
  });
  const list = changes.data?.changesets ?? [];

  return (
    <>
      <PageHead title="Changes" note="Each row is one commit and how far it has got.">
        <HeatKey />
      </PageHead>
      {changes.isLoading && <Notice>Loading changes…</Notice>}
      {changes.error && (
        <Notice tone="failed">Changes didn’t load. Check that the wtc server is reachable, then reload the page.</Notice>
      )}
      {changes.data && list.length === 0 && (
        <Notice>No changes match. Try a longer time range or fewer filters.</Notice>
      )}
      <ul className="space-y-0.5">
        {list.map((cs) => (
          <ChangeRow key={cs.sha} change={cs} />
        ))}
      </ul>
    </>
  );
}
