import { Link } from "react-router-dom";
import type { components } from "@/api/schema";
import { Migrations } from "@/components/Migrations";
import { useScopedLink } from "@/lib/useScopedLink";

/** The pull requests or commits that a service gets, each leading to its change on the board. */
export function ChangeList({ changes, service }: { changes: components["schemas"]["PendingChange"][]; service: string }) {
  const link = useScopedLink();
  return (
    <ul className="mt-2">
      {changes.map((c) => (
        <li key={c.ref} className="grid grid-cols-[4.5rem_minmax(0,1fr)] gap-x-3 py-1 sm:grid-cols-[4.5rem_minmax(0,1fr)_auto]">
          {c.url ? (
            <a href={c.url} target="_blank" rel="noreferrer" className="text-muted-foreground underline-offset-4 hover:underline">{c.number}</a>
          ) : (
            <span className="text-muted-foreground">{c.number}</span>
          )}
          <span className="min-w-0 break-words">
            <Link to={link("/", { change: c.ref })} className="underline-offset-4 hover:underline">{c.title}</Link>
            {c.unsure && <span className="text-muted-foreground"> (may not affect {service})</span>}
            <Migrations names={c.migrations} />
          </span>
          <span className="col-start-2 text-[13px] text-muted-foreground sm:col-start-3">{c.actor}</span>
        </li>
      ))}
    </ul>
  );
}
