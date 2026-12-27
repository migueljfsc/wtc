import { useState } from "react";
import { Link } from "react-router-dom";
import type { components } from "@/api/schema";
import { Migrations } from "@/components/Migrations";
import { Notice, SectionTitle } from "@/components/Page";
import { Button } from "@/components/ui/button";
import { copyText } from "@/lib/clipboard";
import { duration, relativeTime } from "@/lib/format";
import { usePending, type AggScope } from "@/lib/queries";
import { investigate, useScopedLink } from "@/lib/useScopedLink";
import { nameLabel, pendingTitle, unchecked } from "@/lib/versions";

type Service = components["schemas"]["PendingService"];

const SHOWN = 10;

/** What promoting one environment to the next would ship, service by service. */
export function PendingChanges({ from, to, at, scope }: { from: string; to: string; at?: string; scope: AggScope }) {
  const pending = usePending(from, to, at, scope);
  const [copied, setCopied] = useState<string>();
  const [all, setAll] = useState(false);
  const report = pending.data;
  if (pending.isLoading) return null; // the bars above are there already
  if (pending.error) return <div className="mt-10"><Notice tone="failed">The changes between {from} and {to} didn’t load. Reload the page to try again.</Notice></div>;
  const sameChart = report?.same_chart ?? []; // older servers don't send it
  if (!report || (report.services.length === 0 && report.same.length === 0 && report.same_commit.length === 0 && sameChart.length === 0)) return null;
  const now = Date.parse(report.as_of);

  return (
    <section className="mt-10" aria-label={`Changes from ${from} to ${to}`}>
      <div className="mb-3 flex flex-wrap items-center justify-between gap-x-6 gap-y-2 [&>h2]:mb-0">
        <SectionTitle>{pendingTitle(report)}</SectionTitle>
        {report.services.length > 0 && (
          <Button
            variant="secondary"
            size="sm"
            onClick={() => copyText(report.markdown).then((ok) => setCopied(ok ? "Copied" : "Copying didn’t work"))}
          >
            <span aria-live="polite">{copied ?? "Copy as Markdown"}</span>
          </Button>
        )}
      </div>
      {(all ? report.services : report.services.slice(0, SHOWN)).map((s) => <Step key={s.service} step={s} from={from} to={to} now={now} />)}
      {report.services.length > SHOWN && (
        <button
          type="button"
          aria-expanded={all}
          onClick={() => setAll((v) => !v)}
          className="text-[13px] font-medium text-primary underline-offset-4 hover:underline"
        >
          {all ? "Show fewer" : `Show all ${report.services.length} services`}
        </button>
      )}
      {report.same_commit.length > 0 && (
        <p className="mt-3 text-[13px] text-muted-foreground">
          On the same commit in both, with images wtc doesn’t know: {report.same_commit.join(", ")}
        </p>
      )}
      {sameChart.length > 0 && (
        <p className="mt-3 text-[13px] text-muted-foreground">
          On the same chart version in both, with images wtc doesn’t know: {sameChart.join(", ")}
        </p>
      )}
      {unchecked(report.services) && <p className="mt-3 text-[13px] text-muted-foreground">{unchecked(report.services)}</p>}
    </section>
  );
}

function Step({ step: s, from, to, now }: { step: Service; from: string; to: string; now: number }) {
  const link = useScopedLink();
  const more = s.total - s.changes.length;
  return (
    <div className="border-t border-border py-4 first-of-type:border-t-0">
      <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1">
        <h3 className="font-semibold">{s.service}</h3>
        <span className="break-all">{s.current ? `${nameLabel(s.current)} → ${nameLabel(s.next)}` : nameLabel(s.next)}</span>
        <span className="text-[13px] text-muted-foreground">
          {s.since && `In ${from} for ${duration(now - Date.parse(s.since))}`}
        </span>
        {s.compare_url && (
          <a href={s.compare_url} target="_blank" rel="noreferrer" className="text-[13px] font-medium text-primary underline-offset-4 hover:underline">
            Compare the code
          </a>
        )}
      </div>

      {s.back && (
        <p className="mt-1.5 font-medium">{from} runs an older version than {to}, so this would undo these changes{s.with_migrations > 0 && ", but not the migrations that have run"}.</p>
      )}
      <ul className="mt-2">
        {s.changes.map((c) => (
          <li key={c.ref} className="grid grid-cols-[4.5rem_minmax(0,1fr)] gap-x-3 py-1 sm:grid-cols-[4.5rem_minmax(0,1fr)_auto]">
            {c.url ? (
              <a href={c.url} target="_blank" rel="noreferrer" className="text-muted-foreground underline-offset-4 hover:underline">{c.number}</a>
            ) : (
              <span className="text-muted-foreground">{c.number}</span>
            )}
            <span className="min-w-0 break-words">
              <Link to={link("/", { change: c.ref })} className="underline-offset-4 hover:underline">{c.title}</Link>
              {c.unsure && <span className="text-muted-foreground"> (may not affect {s.service})</span>}
              <Migrations names={c.migrations} />
            </span>
            <span className="col-start-2 text-[13px] text-muted-foreground sm:col-start-3">{c.actor}</span>
          </li>
        ))}
      </ul>

      <ul className="mt-1 text-[13px]">
        {s.alerts.map((a) => (
          <li key={a.id} className={`mt-1 ${a.status === "succeeded" ? "text-muted-foreground" : "text-failed"}`}>
            Alert in {from} since:{" "}
            <Link to={link("/timeline", investigate(a))} className="font-medium underline-offset-4 hover:underline">{a.title}</Link>
            {a.status !== "succeeded" ? ", still firing" : a.duration_ms ? `, lasted ${duration(a.duration_ms)}` : ", over now"}
          </li>
        ))}
        {s.failed_builds.map((b) => <li key={b.id} className="mt-1 text-failed">Failed build: {b.title}</li>)}
        {s.failed_deploy && (
          <li className="mt-1 text-failed">The last try to bring it to {to} failed {relativeTime(s.failed_deploy.ts, now)}.</li>
        )}
        {more > 0 && <li className="mt-1 text-muted-foreground">{more} more changes.</li>}
        {s.other_commits > 0 && (
          <li className="mt-1 text-muted-foreground">
            {s.other_commits} other {s.other_commits === 1 ? "commit" : "commits"} in between, which may belong to these.
          </li>
        )}
        {(s.notes ?? []).map((n) => <li key={n} className="mt-1 text-muted-foreground first-letter:uppercase">{n}.</li>)}
      </ul>
    </div>
  );
}
