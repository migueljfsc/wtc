import { Link } from "react-router-dom";
import type { components } from "@/api/schema";
import { Drawer } from "@/components/Drawer";
import { StatusBadge } from "@/components/StatusBadge";
import { WhatHappened } from "@/components/WhatHappened";
import { endOf } from "@/lib/alerts";
import { changeRef } from "@/lib/board";
import { WhereJourney } from "@/components/timeline/WhereJourney";
import { isBroken } from "@/lib/failure";
import { began } from "@/lib/handoff";
import { envsOf, servicesOf } from "@/lib/places";
import { useEvent, useWhere } from "@/lib/queries";
import { useScopedLink } from "@/lib/useScopedLink";
import { kindLabel } from "@/lib/status";
import { dateTime } from "@/lib/format";

type Event = components["schemas"]["Event"];

function Field({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div className="grid grid-cols-[6rem_1fr] gap-3 py-1">
      <dt className="text-muted-foreground">{label}</dt>
      <dd className="min-w-0 break-words">{children}</dd>
    </div>
  );
}

/** An alert that is over has the time of its end, and only the whole event says who ended it. */
function AlertTimes({ alert }: { alert: Event }) {
  const end = endOf(useEvent(alert.id).data?.event ?? alert);
  return (
    <>
      <Field label="Began">{dateTime(began(alert))}</Field>
      {end && <Field label="Ended">{end}</Field>}
    </>
  );
}

function prettyPayload(raw: string): string {
  try {
    return JSON.stringify(JSON.parse(raw), null, 2);
  } catch {
    return raw;
  }
}

export function EventDrawer({ event, onClose }: { event: Event | null; onClose: () => void }) {
  // Resolve the where-journey by the event's git ref (fallback: artifact).
  const ref = event ? changeRef(event) || event.artifact || null : null;
  const where = useWhere(event ? ref : null);
  const link = useScopedLink();
  const envs = event ? envsOf(event) : [];
  const services = event ? servicesOf(event) : [];
  const broken = !!event && event.kind !== "alert" && isBroken(event.status);

  return (
    <Drawer open={!!event} onClose={onClose} title={event?.deployed?.title || (event?.title ?? "")}>
      {event && (
        <div className="space-y-6">
          <div className="space-y-6">
            <div className="flex flex-wrap items-center gap-x-4 gap-y-1">
              <StatusBadge kind={event.kind} status={event.status} />
              {event.kind !== "alert" && <span className="text-muted-foreground">{dateTime(event.ts)}</span>}
            </div>
            {broken && <WhatHappened key={event.id} event={event} />}
            <dl>
              <Field label="Kind">{kindLabel(event.kind)}</Field>
              {event.kind === "alert" && <AlertTimes alert={event} />}
              {envs.length > 0 && <Field label="Env">{envs.join(", ")}</Field>}
              {services.length > 0 && <Field label="Service">{services.join(", ")}</Field>}
              {event.deployed && (
                <Field label="Version"><span className="break-all">{event.deployed.version}</span></Field>
              )}
              {event.deployed?.title && (
                <>
                  <Field label="Change">
                    {event.deployed.url ? (
                      <a href={event.deployed.url} target="_blank" rel="noreferrer" className="text-primary underline-offset-4 hover:underline">
                        {event.deployed.number || "Open"}
                      </a>
                    ) : (
                      event.deployed.number
                    )}
                    {event.deployed.author && ` by ${event.deployed.author}`}
                  </Field>
                  <Field label="Reported as">{event.title}</Field>
                </>
              )}
              {event.owner && <Field label="Owner">{event.owner}</Field>}
              {event.repo && <Field label="Repo">{event.repo}</Field>}
              {event.cluster && <Field label="Cluster">{event.cluster}</Field>}
              {event.namespace && <Field label="Namespace">{event.namespace}</Field>}
              {event.actor && <Field label="By">{event.actor}</Field>}
              {event.ref && (
                <Field label="Commit">
                  <Link
                    to={link("/", { change: changeRef(event)! })}
                    onClick={onClose}
                    title="Trace this commit"
                    className="text-primary underline-offset-4 hover:underline"
                  >
                    <span className="break-all">{event.ref}</span>
                  </Link>
                </Field>
              )}
              {event.artifact && <Field label="Artifact"><span className="break-all">{event.artifact}</span></Field>}
              <Field label="Source">{event.source}</Field>
              {event.url && (
                <Field label="Link">
                  <a href={event.url} target="_blank" rel="noreferrer" className="text-primary underline-offset-4 hover:underline">
                    Open in {event.source === "generic" ? "its source" : event.source}
                  </a>
                </Field>
              )}
            </dl>
          </div>

          {event.kind !== "alert" && !broken && <WhatHappened key={event.id} event={event} />}

          {ref && event.kind !== "alert" && (
            <section>
              <h3 className="mb-3 font-semibold">Where it has got to</h3>
              {where.isLoading && <p className="text-muted-foreground">Tracing…</p>}
              {where.error && <p className="text-muted-foreground">wtc couldn’t trace this change.</p>}
              {where.data && <WhereJourney report={where.data} />}
            </section>
          )}

          {event.payload && (
            <section>
              <h3 className="mb-3 font-semibold">Payload, with secrets removed</h3>
              <pre
                tabIndex={0}
                role="region"
                aria-label="Payload"
                className="max-h-80 overflow-auto rounded-xl bg-band p-3 font-mono text-xs"
              >
                {prettyPayload(event.payload)}
              </pre>
            </section>
          )}
        </div>
      )}
    </Drawer>
  );
}
