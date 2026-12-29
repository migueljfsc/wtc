import { Link } from "react-router-dom";
import type { components } from "@/api/schema";
import type { Entries } from "@/components/handoff/NeedsALook";
import { SectionTitle } from "@/components/Page";
import { dateTime } from "@/lib/format";
import { alertState, began, failureState, headline, otherChange } from "@/lib/handoff";
import { envsOf, listed, servicesOf } from "@/lib/places";
import { investigate, useScopedLink } from "@/lib/useScopedLink";

type Event = components["schemas"]["Event"];

/** What is over, and what else was changed: for the record, so it stays quiet. */
export function Record({ settled, others, more, onSelect }: {
  settled: Entries;
  others: Event[];
  more: number;
  onSelect: (e: Event) => void;
}) {
  const link = useScopedLink();
  const named = (e: Event) => [listed(servicesOf(e)), e.deployed?.version].filter(Boolean).join(" ") || headline(e);
  const replaced = (what: string, until?: Event) =>
    until?.kind === "removal" ? `${what}, then removed` : `${what}, then replaced${until?.deployed ? ` by ${until.deployed.version}` : ""}`;
  return (
    <>
      {settled.count > 0 && (
        <section>
          <SectionTitle>Resolved</SectionTitle>
          <ul>
            {settled.alerts.map((a) => (
              <Entry key={a.event.id} event={a.event} title={a.event.title} what={alertState(a, 0)} at={began(a.event)} to={link("/timeline", investigate(a.event))} />
            ))}
            {settled.failures.map((f) => (
              <Entry key={f.event.id} event={f.event} title={named(f.event)} what={failureState(f)} at={f.last} onSelect={onSelect} />
            ))}
            {settled.rollbacks.map((d) => (
              <Entry key={d.event.id} event={d.event} title={named(d.event)} what={replaced("Rolled back", d.until)} at={d.event.ts} onSelect={onSelect} />
            ))}
            {settled.hotfixes.map((d) => (
              <Entry key={d.event.id} event={d.event} title={named(d.event)} what={replaced("Deployed by hand", d.until)} at={d.event.ts} onSelect={onSelect} />
            ))}
          </ul>
        </section>
      )}
      {others.length > 0 && (
        <section>
          <SectionTitle>Other changes</SectionTitle>
          <ul>
            {others.map((e) => (
              <Entry key={e.id} event={e} title={headline(e)} what={otherChange(e)} at={e.ts} onSelect={onSelect} />
            ))}
          </ul>
          {more > 0 && <p className="mt-2 text-[13px] text-muted-foreground">And {more} more.</p>}
        </section>
      )}
    </>
  );
}

/** One line for the record. It leads to `to`, or else opens its details. */
function Entry({ event, title, what, at, to, onSelect }: {
  event: Event;
  title: string;
  what: string;
  at: string;
  to?: string;
  onSelect?: (e: Event) => void;
}) {
  const look = "text-left font-medium break-words underline-offset-4 hover:underline";
  return (
    <li className="border-t border-border py-2.5 first:border-t-0 first:pt-0">
      {to ? (
        <Link to={to} className={look}>{title}</Link>
      ) : (
        <button type="button" onClick={() => onSelect?.(event)} className={look}>{title}</button>
      )}
      <p className="text-[13px] text-muted-foreground">
        {[what, listed(envsOf(event)) && `in ${listed(envsOf(event))}`].filter(Boolean).join(" ")}, {dateTime(at)}
      </p>
    </li>
  );
}
