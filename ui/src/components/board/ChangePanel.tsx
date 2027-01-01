import { Link } from "react-router-dom";
import type { components } from "@/api/schema";
import { Drawer } from "@/components/Drawer";
import { Notice } from "@/components/Page";
import { WhatHappened } from "@/components/WhatHappened";
import { Journey } from "@/components/board/Journey";
import { authorOf } from "@/lib/board";
import { isBroken } from "@/lib/failure";
import { dateTime, duration, shortSha } from "@/lib/format";
import { listed } from "@/lib/places";
import { useAlertsAfter, useWhere } from "@/lib/queries";
import { alertSpan } from "@/lib/timeline";
import { investigate, useScopedLink } from "@/lib/useScopedLink";

type Changeset = components["schemas"]["Changeset"];
type Event = components["schemas"]["Event"];

const unique = (list: (string | undefined)[]) => [...new Set(list.filter((x): x is string => !!x))];

/** Alerts in the day after any of its deploys that may come from it. */
function AlertsAfter({ deploys }: { deploys: Event[] }) {
  const link = useScopedLink();
  const { data: alerts, isLoading, failed } = useAlertsAfter(deploys);
  return (
    <section>
      <h3 className="mb-2 font-semibold">Alerts after it was deployed</h3>
      {isLoading && <p className="text-muted-foreground">Looking for alerts…</p>}
      {failed && <p className="text-failed">Alerts didn’t load. Close this panel and open it again to retry.</p>}
      {!isLoading && !failed && alerts.length === 0 && (
        <p className="text-muted-foreground">None in the 24 hours after each deploy. Alerts on other services aren’t listed.</p>
      )}
      <ul className="space-y-1.5">
        {alerts.map(({ alert: a, deploy }) => (
          <li key={a.id}>
            <Link
              to={link("/timeline", investigate(a))}
              className="block rounded-xl bg-alert-bg px-3.5 py-2.5 hover:shadow-[inset_0_0_0_1.5px_var(--alert)]"
            >
              <span className="block font-medium">{a.title}</span>
              <span className="text-[13px] text-alert-text">
                {a.status === "succeeded" ? "Resolved" : "Still firing"}, fired{" "}
                {duration(alertSpan(a, 0).start - Date.parse(deploy.ts))} after the {deploy.status === "failed" ? "failed " : ""}{deploy.env} deploy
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
export function ChangePanel({ reference, change, waitingFor, asOf, onClose }: {
  reference: string;
  change?: Changeset;
  /** The env it is waiting for, if any. */
  waitingFor?: string;
  /** Set when the board shows the past. */
  asOf?: string;
  onClose: () => void;
}) {
  const where = useWhere(reference);
  const link = useScopedLink();
  const report = where.data;

  const events = [...(report?.builds ?? []), ...(report?.intents ?? []), ...(report?.envs ?? []).flatMap((e) => e.applied ?? [])];
  const unchanged = report?.unchanged ?? [];
  const failing = report?.still_failing ?? [];
  const onlyFor = report?.only_for ?? [];
  const known = events.length + unchanged.length + failing.length > 0;
  const sha = change?.sha ?? report?.sha ?? "";
  const services = change?.services ?? unique(events.map((e) => e.service));
  const title = change?.title || report?.intents?.[0]?.title || report?.builds?.[0]?.title;
  const author = change?.author ?? authorOf(sha, events);

  const deploys = (report?.envs ?? []).flatMap((e) => e.applied ?? []);
  const merge = report?.intents?.find((e) => e.url && e.title === title);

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
            {/* A version that several repos have, for one. */}
            {(!report.sha && report.notes?.join(" ")) ||
              `wtc has no events for “${reference}”. Check it for typos, or use the commit sha: chart versions and image digests can’t be traced.`}
          </Notice>
        )}
        {report && known && (
          <>
            <section>
              {title && title !== heading && (
                <p className="mb-1 font-medium">
                  {merge ? (
                    <a href={merge.url} target="_blank" rel="noreferrer" className="underline decoration-1 underline-offset-4 hover:decoration-2">
                      {title}
                    </a>
                  ) : (
                    title
                  )}
                </p>
              )}
              <p className="text-muted-foreground">
                <span className="font-medium text-foreground" title={sha}>{shortSha(sha)}</span>
                {author && ` by ${author}`}
                {change && change.owners.length > 0 && `, owned by ${change.owners.join(", ")}`}
              </p>
            </section>

            {deploys.filter((d) => isBroken(d.status)).map((d) => <WhatHappened key={d.id} event={d} named />)}

            <section>
              <h3 className="mb-3 font-semibold">Journey</h3>
              {asOf && (
                <p className="mb-3 text-[13px] text-muted-foreground">
                  Up to today. The board shows {dateTime(asOf)}.
                </p>
              )}
              <Journey report={report} change={asOf ? undefined : change} waitingFor={asOf ? undefined : waitingFor} />
              {failing.map((f) => (
                <p key={f.env + f.object} className="mt-4 text-failed">
                  {f.object} still fails in {f.env} with this commit, for the same reason as before.
                </p>
              ))}
              {unchanged.length > 0 ? (
                <p className="mt-4 text-muted-foreground">It’s applied in {listed(unchanged)}{deploys.length > 0 && " as well"}, where it changed nothing.</p>
              ) : deploys.length + failing.length === 0 && (
                <p className="mt-4 text-muted-foreground">No deploy of it is known.</p>
              )}
              {onlyFor.length > 0 && <p className="mt-4 text-muted-foreground">All of its files are for {listed(onlyFor)}.</p>}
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

            {deploys.length > 0 && <AlertsAfter deploys={deploys} />}
          </>
        )}
      </div>
    </Drawer>
  );
}
