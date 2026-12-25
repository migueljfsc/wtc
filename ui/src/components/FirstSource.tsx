import { PageHead } from "@/components/Page";
import { SourceTrouble } from "@/components/SourceTrouble";
import { firstSources } from "@/lib/firstSource";
import { useConfig } from "@/lib/queries";

/** What a new installation shows instead of empty pages. */
export function FirstSource() {
  const sources = firstSources(useConfig().data?.sources);
  const waiting = sources.filter((s) => s.ready).map((s) => s.name);
  return (
    <>
      <PageHead
        title={waiting.length > 0 ? "Waiting for the first event" : "Connect your first source"}
        note={
          waiting.length > 0
            ? `${waiting.join(" and ")} ${waiting.length === 1 ? "is" : "are"} set up. This page changes by itself as soon as something arrives.`
            : "wtc shows builds, merges and deploys once a tool reports them. Start with the one that deploys your services, or the one that builds them."
        }
      />
      <SourceTrouble className="mb-6" />
      <ul className="grid gap-1.5 sm:grid-cols-2 lg:grid-cols-3">
        {sources.map((s) => (
          <li key={s.name}>
            <a
              href={s.guide}
              target="_blank"
              rel="noreferrer"
              className="block h-full rounded-2xl bg-band px-5 py-4 transition-colors hover:bg-band-strong"
            >
              <span className="flex flex-wrap items-baseline gap-x-3">
                <span className="text-base font-semibold">{s.name}</span>
                {s.ready && <span className="text-[13px] text-muted-foreground">Set up, nothing received yet</span>}
              </span>
              <span className="mt-1 block text-muted-foreground">{s.brings}</span>
              <span className="mt-3 block text-[13px] font-medium text-primary">{s.ready ? "Check the guide" : "Open the guide"}</span>
            </a>
          </li>
        ))}
      </ul>
      <p className="mt-6 max-w-[70ch] text-muted-foreground">
        To look around first, run <code className="rounded-md bg-band px-1.5 py-0.5 text-foreground">wtc demo</code> with
        this server’s address and token. It adds a week of made-up changes, which stay in this server’s ledger, so use one
        you can throw away.
      </p>
    </>
  );
}
