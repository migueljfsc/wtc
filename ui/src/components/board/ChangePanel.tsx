import { Link } from "react-router-dom";
import type { components } from "@/api/schema";
import { Drawer } from "@/components/Drawer";
import { Notice } from "@/components/Page";
import { Journey } from "@/components/board/Journey";
import { people } from "@/lib/board";
import { orderEnvs, targetEnv } from "@/lib/envOrder";
import { duration, shortSha } from "@/lib/format";
import { useBlast, useWhere } from "@/lib/queries";
import { useScopedLink } from "@/lib/useScopedLink";

type Changeset = components["schemas"]["Changeset"];
type Event = components["schemas"]["Event"];

const unique = (list: (string | undefined)[]) => [...new Set(list.filter((x): x is string => !!x))];

/** Alerts that fired in the day after a deploy, in the same env or service. */
function AlertsAfter({ deploy }: { deploy: Event }) {
  const after = useBlast(deploy.id, "24h");
  const link = useScopedLink();
  const alerts = (after.data?.suspects ?? []).filter((s) => s.reasons.some((r) => r.startsWith("same")));
  return (
    <section>
      <h3 className="mb-2 font-semibold">Alerts after it reached {deploy.env}</h3>
      {after.isLoading && <p className="text-muted-foreground">Looking for alerts…</p>}
      {after.error && <p className="text-failed">Alerts didn’t load. Close this panel and open it again to retry.</p>}
      {after.data && alerts.length === 0 && (
        <p className="text-muted-foreground">None in the 24 hours after, in the same env or service.</p>
      )}
      <ul className="space-y-1.5">
        {alerts.map(({ event: a }) => (
          <li key={a.id}>
            <Link
              to={link("/", { alert: a.id })}
              className="block rounded-xl bg-alert-bg px-3.5 py-2.5 hover:shadow-[inset_0_0_0_1.5px_var(--alert)]"
            >
              <span className="block font-medium">{a.title}</span>
              <span className="text-[13px] text-alert-text">
                {a.status === "succeeded" ? "Resolved" : "Still firing"}, fired{" "}
                {duration(Date.parse(a.ts) - Date.parse(deploy.ts))} after
              </span>
            </Link>
          </li>
        ))}
      </ul>
    </section>
  );
}

/**
 * Everything about one change. `reference` can be any sha, tag or image, in or
 * outside the time range; `change` is its board row when there is one.
 */
export function ChangePanel({ reference, change, waitingFor, onClose }: {
  reference: string;
  change?: Changeset;
  /** The env it is waiting for, if any. */
  waitingFor?: string;
  onClose: () => void;
}) {
  const where = useWhere(reference);
  const link = useScopedLink();
  const report = where.data;

  const events = [...(report?.builds ?? []), ...(report?.intents ?? []), ...(report?.envs ?? []).flatMap((e) => e.applied ?? [])];
  const known = events.length > 0;
  const sha = change?.sha ?? report?.sha ?? "";
  const services = change?.services ?? unique(events.map((e) => e.service));
  const title = change?.title || report?.intents?.[0]?.title || report?.builds?.[0]?.title;
  const actors = change?.actors ?? unique(events.map((e) => e.actor));

  const applied = new Map((report?.envs ?? []).flatMap((e) => (e.applied ? [[e.env, e.applied] as const] : [])));
  const furthest = targetEnv(orderEnvs([...applied.keys()]));
  const deploy = furthest ? applied.get(furthest) : undefined;

  const gaps = unique((report?.envs ?? []).flatMap((e) => e.unknown ?? []));
  const heading = services.join(", ") || (sha ? shortSha(sha) : reference);

  return (
    <Drawer open onClose={onClose} title={heading}>
      <div className="space-y-7">
        {where.isLoading && <Notice>Tracing {reference}…</Notice>}
        {where.error && (
          <Notice tone="failed">
            “{reference}” couldn’t be traced. Check that the wtc server is reachable, then reload the page.
          </Notice>
        )}
        {report && !known && (
          <Notice>
            wtc has no events for “{reference}”. Check it for typos, or use the commit sha: chart versions and image digests
            can’t be traced.
          </Notice>
        )}
        {report && known && (
          <>
            <section>
              {title && title !== heading && <p className="mb-1 font-medium">{title}</p>}
              <p className="text-muted-foreground">
                <span className="font-medium text-foreground" title={sha}>{shortSha(sha)}</span>
                {actors.length > 0 && ` by ${people(actors)}`}
                {change && change.owners.length > 0 && `, owned by ${change.owners.join(", ")}`}
              </p>
            </section>

            <section>
              <h3 className="mb-3 font-semibold">Journey</h3>
              <Journey report={report} stages={change?.stages ?? []} waitingFor={waitingFor} />
              {applied.size === 0 && (
                <p className="mt-4 text-muted-foreground">It hasn’t been deployed to any environment yet.</p>
              )}
              {gaps.length > 0 && (
                <p className="mt-4 text-[13px] text-muted-foreground">Not on record: {gaps.join(", ")}</p>
              )}
              <Link
                to={link("/timeline", { ref: change ? unique([sha, ...change.refs]).join(",") : sha })}
                className="mt-4 inline-block font-medium text-primary underline-offset-4 hover:underline"
              >
                Show its events in the timeline
              </Link>
            </section>

            {deploy && <AlertsAfter key={deploy.id} deploy={deploy} />}
          </>
        )}
      </div>
    </Drawer>
  );
}
