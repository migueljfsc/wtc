import { useState } from "react";
import { Link } from "react-router-dom";
import type { components } from "@/api/schema";
import { AgePill } from "@/components/AgePill";
import { ChangeList } from "@/components/ChangeList";
import { NeedsALook } from "@/components/handoff/NeedsALook";
import { Record } from "@/components/handoff/Record";
import { Notice, PageHead, SectionTitle } from "@/components/Page";
import { EventDrawer } from "@/components/timeline/EventDrawer";
import { dateTime } from "@/lib/format";
import { deployCount, elsewhere, handoffTitle, headline, splitOpen } from "@/lib/handoff";
import { listed } from "@/lib/places";
import { useHandoff } from "@/lib/queries";
import { useScope } from "@/lib/scope";
import { useAggScope } from "@/lib/useAggScope";
import { useScopedLink } from "@/lib/useScopedLink";
import { nameLabel } from "@/lib/versions";

type Event = components["schemas"]["Event"];
type Env = components["schemas"]["HandoffEnv"];

/** For whoever takes over: what is still wrong, what is new, and what else happened. */
export function Handoff() {
  const { scope } = useScope();
  const handoff = useHandoff(scope.since, useAggScope(scope));
  const [selected, setSelected] = useState<Event | null>(null);
  const link = useScopedLink();
  const r = handoff.data;
  if (!r) {
    return (
      <>
        <PageHead title="Handoff" />
        {handoff.error ? (
          <Notice tone="failed">The handoff didn’t load. Check that the wtc server is reachable, then reload the page.</Notice>
        ) : (
          <Notice>Looking through what happened…</Notice>
        )}
      </>
    );
  }
  const { open, settled } = splitOpen(r);
  const passing = elsewhere(r);
  const detailed = r.envs.filter((e) => e.changed);
  return (
    <>
      <PageHead title={handoffTitle(open.count)} note={`What happened since ${dateTime(r.since)}, and what is still wrong however long ago it began.`} />
      <div className="grid gap-x-12 gap-y-10 lg:grid-cols-[minmax(0,1fr)_23rem]">
        <div className="min-w-0 space-y-10">
          {open.count > 0 && <NeedsALook open={open} now={Date.parse(r.until)} onSelect={setSelected} />}
          {detailed.map((e) => <NewIn key={e.env} env={e} onSelect={setSelected} />)}
          {r.envs.length === 0 && r.previews.total === 0 && <p className="text-muted-foreground">Nothing was deployed.</p>}
          {passing && (
            <p className="text-muted-foreground">
              {detailed.length > 0 ? "Other deploys" : "Deploys"}: {passing}.
            </p>
          )}
        </div>
        <div className="min-w-0 space-y-10">
          <Record settled={settled} others={r.others} more={r.more_others} onSelect={setSelected} />
          {r.new_services.length > 0 && (
            <section>
              <SectionTitle>Seen for the first time</SectionTitle>
              <ul className="flex flex-wrap gap-x-4 gap-y-1">
                {r.new_services.map((s) => (
                  <li key={s}>
                    <Link to={link("/services", { svc: s })} className="font-medium underline-offset-4 hover:underline">{s}</Link>
                  </li>
                ))}
              </ul>
            </section>
          )}
          {r.unmapped > 0 && (
            <p className="text-[13px] text-muted-foreground">
              {r.unmapped} {r.unmapped === 1 ? "event has" : "events have"} no environment.{" "}
              <Link to={link("/configuration")} className="font-medium text-primary underline-offset-4 hover:underline">See which</Link>
            </p>
          )}
        </div>
      </div>
      <EventDrawer event={selected} onClose={() => setSelected(null)} />
    </>
  );
}

function NewIn({ env, onSelect }: { env: Env; onSelect: (e: Event) => void }) {
  const services = env.changed ?? [];
  const again = env.same_version ?? [];
  return (
    <section aria-label={`New in ${env.env}`}>
      <div className="mb-2 flex flex-wrap items-baseline justify-between gap-x-6 [&>h2]:mb-0">
        <SectionTitle>New in {env.env || "an unknown environment"}</SectionTitle>
        <span className="text-[13px] text-muted-foreground">{deployCount(env)}</span>
      </div>
      {services.length === 0 && <p className="mt-2 text-muted-foreground">The same versions run as before.</p>}
      {services.map((s) => {
        const more = s.total - s.changes.length;
        return (
          <div key={s.service} className="border-t border-border py-4">
            <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
              <h3 className="font-semibold">{s.service}</h3>
              <button type="button" onClick={() => onSelect(s.deploy)} className="text-left break-all underline-offset-4 hover:underline">
                {s.current ? `${nameLabel(s.current)} → ${nameLabel(s.next)}` : nameLabel(s.next)}
              </button>
              <AgePill ts={s.deploy.ts} className="ml-auto" />
            </div>
            {s.back && <p className="mt-1.5 font-medium">This is an older version than before{s.changes.length > 0 && ", so these changes are out again"}.</p>}
            {s.changes.length > 0 ? (
              <ChangeList changes={s.changes} service={s.service} />
            ) : (
              s.deploy.deployed?.title && <p className="mt-2">{headline(s.deploy)}</p>
            )}
            {more > 0 && <p className="mt-1 text-[13px] text-muted-foreground">{more} more {more === 1 ? "change" : "changes"}.</p>}
            {(s.notes ?? []).map((n) => <p key={n} className="mt-1 text-[13px] text-muted-foreground first-letter:uppercase">{n}.</p>)}
          </div>
        );
      })}
      {again.length > 0 && (
        <div className="border-t border-border py-4">
          <h3 className="text-muted-foreground">Deployed without a new version</h3>
          <ul className="mt-1">
            {again.map((c) => (
              <li key={c.deploy.id} className="flex items-baseline gap-x-3 py-1">
                <button type="button" onClick={() => onSelect(c.deploy)} className="min-w-0 text-left wrap-anywhere underline-offset-4 hover:underline">
                  <span className="font-semibold">{listed(c.services)}:</span> {headline(c.deploy)}
                </button>
                <AgePill ts={c.deploy.ts} className="ml-auto shrink-0" />
              </li>
            ))}
          </ul>
        </div>
      )}
    </section>
  );
}
