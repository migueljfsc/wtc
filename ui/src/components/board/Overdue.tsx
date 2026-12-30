import { Link } from "react-router-dom";
import { ErrorText } from "@/components/ErrorText";
import { checkTitle, explain, inEnvs, overdueTitle } from "@/lib/overdue";
import { useOverdue } from "@/lib/queries";
import { useScopedLink } from "@/lib/useScopedLink";

/** What didn't happen: one line that opens into the list. Red is for alerts. */
export function Overdue({ env, service, owner }: { env: string; service: string; owner: string }) {
  const overdue = useOverdue(service, owner);
  const link = useScopedLink();
  const items = inEnvs(overdue.data?.items ?? [], env);
  // It adds to the board, so when it doesn't load the board stays as it is.
  if (items.length === 0) return null;
  const [first] = items;
  return (
    <details className="group mb-5 rounded-2xl bg-band px-4 py-3">
      <summary className="flex cursor-pointer list-none flex-wrap items-center gap-x-3 gap-y-0.5 [&::-webkit-details-marker]:hidden">
        <span aria-hidden className="size-2.5 shrink-0 rounded-full border-2 border-muted-foreground" />
        <span className="font-semibold">{overdueTitle(items.length)}</span>
        <span className="min-w-0 text-muted-foreground group-open:hidden">
          {checkTitle(first.check)}: {first.subject}, {first.what}
        </span>
        <span className="ml-auto font-semibold group-open:hidden">Show</span>
        <span className="ml-auto hidden font-semibold group-open:inline">Hide</span>
      </summary>
      <ul className="mt-2">
        {items.map((i) => (
          <li key={i.key} className="border-t border-border py-2.5">
            <div className="flex flex-wrap items-baseline gap-x-3">
              <span className="font-semibold">{i.subject}</span>
              <span className="min-w-0 break-words">
                {i.ref ? (
                  <Link to={link("/", { change: i.ref })} className="underline-offset-4 hover:underline">{i.what}</Link>
                ) : (
                  i.what
                )}
              </span>
              <span className="text-[13px] text-muted-foreground">{checkTitle(i.check)}</span>
            </div>
            <div className="text-[13px] text-muted-foreground">
              {explain(i)}
              {i.url && (
                <>
                  {" "}
                  <a href={i.url} target="_blank" rel="noreferrer" className="underline underline-offset-4 hover:text-foreground">Open the source</a>
                </>
              )}
            </div>
            <ErrorText>{i.reason}</ErrorText>
          </li>
        ))}
      </ul>
    </details>
  );
}
