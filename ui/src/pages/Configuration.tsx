import { useEffect, useRef, useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import type { components } from "@/api/schema";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Figures, Notice, PageHead, SectionTitle } from "@/components/Page";
import { SourceTrouble } from "@/components/SourceTrouble";
import { Button } from "@/components/ui/button";
import { Textarea } from "@/components/ui/textarea";
import {
  putRules,
  putImagePatterns,
  putTagPatterns,
  previewRules,
  resetRules,
  resetImagePatterns,
  resetTagPatterns,
  useCanEdit,
  useConfig,
  useDoctor,
} from "@/lib/queries";
import { bytes, dateTime, relativeTime } from "@/lib/format";
import { listed } from "@/lib/places";
import { aliasRuleText, withAliasRules } from "@/lib/aliases";
import { labelChange } from "@/lib/relabel";

type Rule = components["schemas"]["Rule"];
type Alias = components["schemas"]["Alias"];
type ImagePattern = components["schemas"]["ImagePattern"];
type ConfigResponse = components["schemas"]["ConfigResponse"];
type Relabelling = components["schemas"]["Relabelling"];
type SourceHealthRow = components["schemas"]["SourceHealth"];

// ---------- shared bits ----------

/** "api token" → "API token": config keys read as labels. */
function label(k: string): string {
  const text = k.replace(/\b(api|hmac|dsn|cors|url|db)\b/g, (w) => w.toUpperCase());
  return text.charAt(0).toUpperCase() + text.slice(1);
}

/** How a source reaches wtc, or that it is off. */
function ModeBadge({ modes }: { modes: string[] }) {
  if (modes.length === 0)
    return (
      <span className="text-[13px] text-muted-foreground">Off</span>
    );
  return (
    <span className="rounded-full bg-background px-2.5 py-0.5 text-[13px] font-medium capitalize">
      {modes.join(" and ")}
    </span>
  );
}

/** Last-event chip client-joined from doctor — config says wired, this says alive. */
function HealthChip({ health }: { health?: SourceHealthRow }) {
  if (!health) return null;
  return (
    <span className="ml-auto text-right text-[13px] text-muted-foreground">
      Last event {relativeTime(health.last_ts)}, {health.count_24h} in 24h
    </span>
  );
}

/** One label/value line inside a source card; values are pre-masked by the server. */
function KV({ k, v, mono = true }: { k: string; v: string; mono?: boolean }) {
  if (!v) return null;
  return (
    <div className="flex items-baseline gap-3 text-[13px]">
      <span className="w-32 shrink-0 text-muted-foreground">{label(k)}</span>
      <span className={mono ? "font-mono break-all" : ""}>{v}</span>
    </div>
  );
}

/** Compact one-line rendering of a scope match, e.g. "ns=prod-* kind=HelmRelease". */
function scopeMatch(m: components["schemas"]["ConfigScopeMatch"]): string {
  const parts: string[] = [];
  if (m.namespace) parts.push(`ns=${m.namespace}`);
  if (m.object_name) parts.push(`name=${m.object_name}`);
  if (m.object_kind) parts.push(`kind=${m.object_kind}`);
  if (m.cluster) parts.push(`cluster=${m.cluster}`);
  if (m.project) parts.push(`project=${m.project}`);
  return parts.join(" ");
}

/** Ingest allow/deny lists; renders nothing when scope is unset (ingest all). */
function ScopeKV({ scope }: { scope: components["schemas"]["ConfigScope"] }) {
  const { allow, deny } = scope;
  if (allow.length === 0 && deny.length === 0) return null;
  return (
    <>
      {allow.length > 0 && <KV k="scope allow" v={allow.map(scopeMatch).join(", ")} />}
      {deny.length > 0 && <KV k="scope deny" v={deny.map(scopeMatch).join(", ")} />}
    </>
  );
}

function SourceCard({
  name,
  modes,
  health,
  children,
}: {
  name: string;
  modes: string[];
  health?: SourceHealthRow;
  children: React.ReactNode;
}) {
  return (
    <Card>
      <CardHeader className="pb-3">
        <div className="flex items-center gap-2">
          <CardTitle className="text-base">{name}</CardTitle>
          <ModeBadge modes={modes} />
          <HealthChip health={health} />
        </div>
      </CardHeader>
      <CardContent className="space-y-1.5">{children}</CardContent>
    </Card>
  );
}

// ---------- sources ----------

function Sources({ cfg }: { cfg: ConfigResponse }) {
  const doctor = useDoctor();
  const healthBy = new Map((doctor.data?.sources ?? []).map((s) => [s.source, s]));
  const gh = cfg.sources.github;
  const gl = cfg.sources.gitlab;
  const flux = cfg.sources.flux;
  const argo = cfg.sources.argocd;

  return (
    <div className="grid gap-1.5 lg:grid-cols-2">
      <SourceCard
        name="github"
        modes={[gh.poller_enabled && "poller", gh.webhook_secret && "webhook"].filter(Boolean) as string[]}
        health={healthBy.get("github")}
      >
        {gh.base_url && <KV k="base url" v={gh.base_url} />}
        <KV k="api token" v={gh.api_token} />
        <KV k="webhook secret" v={gh.webhook_secret} />
        {gh.poller_enabled && <KV k="poll interval" v={gh.poll_interval} />}
        {gh.poller_enabled && (
          <KV k="repos" v={gh.repos.length > 0 ? gh.repos.join(", ") : "auto-discover (all accessible)"} />
        )}
        {gh.poller_enabled && <KV k="backfill" v={gh.backfill} />}
      </SourceCard>

      <SourceCard
        name="gitlab"
        modes={[gl.poller_enabled && "poller", gl.webhook_secret && "webhook"].filter(Boolean) as string[]}
        health={healthBy.get("gitlab")}
      >
        <KV k="base url" v={gl.base_url} />
        <KV k="api token" v={gl.api_token} />
        <KV k="webhook secret" v={gl.webhook_secret} />
        {gl.poller_enabled && <KV k="poll interval" v={gl.poll_interval} />}
        {gl.projects.length > 0 && <KV k="projects" v={gl.projects.join(", ")} />}
        {gl.poller_enabled && <KV k="backfill" v={gl.backfill} />}
      </SourceCard>

      <SourceCard name="flux" modes={flux.hmac_key ? ["webhook"] : []} health={healthBy.get("flux")}>
        <KV k="hmac key" v={flux.hmac_key} />
        <KV k="suppression" v={flux.suppression_window} />
        <ScopeKV scope={flux.scope} />
      </SourceCard>

      <SourceCard name="argocd" modes={argo.webhook_secret ? ["webhook"] : []} health={healthBy.get("argocd")}>
        <KV k="webhook secret" v={argo.webhook_secret} />
        <KV k="suppression" v={argo.suppression_window} />
        <ScopeKV scope={argo.scope} />
      </SourceCard>

      {cfg.sources.webhooks.map((wh) => (
        <SourceCard key={wh.name} name={wh.name} modes={["webhook"]} health={healthBy.get(wh.name)}>
          {wh.preset && <KV k="preset" v={wh.preset} />}
          <KV k="auth" v={wh.auth.mode + (wh.auth.header ? ` (${wh.auth.header})` : "")} />
          {wh.auth.algo && <KV k="hmac algo" v={wh.auth.algo} />}
          <KV k="secret" v={wh.auth.secret} />
          <KV k="dedup key" v={wh.dedup_key} />
          {Object.entries(wh.mapping).map(([field, tpl]) => (
            <KV key={field} k={`map ${field}`} v={tpl} />
          ))}
          {Object.entries(wh.facts ?? {}).map(([fact, tpl]) => (
            <KV key={fact} k={`fact ${fact}`} v={tpl} />
          ))}
        </SourceCard>
      ))}
    </div>
  );
}

// ---------- storage & server / jobs ----------

function StorageServer({ cfg }: { cfg: ConfigResponse }) {
  const s = cfg.storage;
  // a socket has no port
  const location = s.host ? `${s.host}${s.port ? `:${s.port}` : ""}/${s.database}` : "";
  return (
    <div className="grid gap-1.5 lg:grid-cols-2">
      <Card>
        <CardHeader className="pb-3">
          <CardTitle className="text-base">Storage</CardTitle>
        </CardHeader>
        <CardContent className="space-y-1.5">
          <KV k="backend" v={s.backend} />
          <KV k="database" v={location} />
          <KV k="dsn" v={s.dsn} />
        </CardContent>
      </Card>
      <Card>
        <CardHeader className="pb-3">
          <CardTitle className="text-base">Server</CardTitle>
        </CardHeader>
        <CardContent className="space-y-1.5">
          <KV k="listen" v={cfg.server.listen} />
          <KV k="cors origins" v={cfg.server.cors_origins.join(", ")} />
          {cfg.server.portal_url && <KV k="portal url" v={cfg.server.portal_url} />}
          <KV k="previews" v={cfg.preview_envs?.join(", ") || "None"} mono={!!cfg.preview_envs?.length} />
          {cfg.migration_files?.length > 0 && <KV k="migration files" v={cfg.migration_files.join(", ")} />}
          <KV k="promotion order" v={cfg.env_order?.join(", ") || "By name: dev, staging, prod and similar"} mono={false} />
          <KV k="api tokens" v={`${cfg.auth.api_tokens.length} configured`} mono={false} />
          {/* servers up to v0.40.0 send none */}
          {cfg.auth.read_tokens?.length > 0 && (
            <KV k="read-only tokens" v={`${cfg.auth.read_tokens.length} configured`} mono={false} />
          )}
          {cfg.metrics.listen && <KV k="metrics listener" v={`${cfg.metrics.listen} (unauthenticated)`} />}
          {cfg.server.capture_enabled && (
            <p className="rounded-lg bg-background px-3 py-2 text-[13px] font-medium">
              Capture mode is on: raw incoming events are written to disk. Use it for development only.
            </p>
          )}
        </CardContent>
      </Card>
    </div>
  );
}

function Jobs({ cfg }: { cfg: ConfigResponse }) {
  return (
    <div className="grid gap-1.5 lg:grid-cols-2">
      <Card>
        <CardHeader className="pb-3">
          <div className="flex items-center gap-2">
            <CardTitle className="text-base">Retention</CardTitle>
            <ModeBadge modes={cfg.retention.enabled ? ["on"] : []} />
          </div>
        </CardHeader>
        <CardContent className="space-y-1.5">
          {cfg.retention.enabled ? (
            <>
              <KV k="keep" v={cfg.retention.keep} />
              <KV k="keep previews" v={cfg.retention.preview_keep ?? cfg.retention.keep} />
              <KV k="prune every" v={cfg.retention.interval ?? ""} />
            </>
          ) : (
            <p className="text-[13px] text-muted-foreground">Events are kept forever.</p>
          )}
        </CardContent>
      </Card>
      <Card>
        <CardHeader className="pb-3">
          <div className="flex items-center gap-2">
            <CardTitle className="text-base">Slack digest</CardTitle>
            <ModeBadge modes={cfg.digest.enabled ? ["on"] : []} />
          </div>
        </CardHeader>
        <CardContent className="space-y-1.5">
          {cfg.digest.enabled ? (
            <>
              <KV k="every" v={cfg.digest.interval} />
              <KV k="window" v={cfg.digest.window} />
              <KV k="slack webhook" v={cfg.digest.slack_webhook} />
            </>
          ) : (
            <p className="text-[13px] text-muted-foreground">No digest is sent.</p>
          )}
        </CardContent>
      </Card>
    </div>
  );
}

// ---------- source health (doctor) ----------

function SourceHealth({ onAddRules }: { onAddRules: (aliases: Alias[]) => void }) {
  const doctor = useDoctor();
  const canEdit = useCanEdit();
  if (doctor.isLoading) return <Notice>Loading…</Notice>;
  if (doctor.error || !doctor.data)
    return <Notice tone="failed">Source health didn’t load. Reload the page to try again.</Notice>;
  const d = doctor.data;

  return (
    <div className="space-y-3">
      <Figures
        items={[
          { label: "Events stored", value: d.total_events.toLocaleString() },
          { label: "Database size", value: bytes(d.db_size_bytes) },
          { label: "Missing an env, 24h", value: d.unmapped_24h.toLocaleString() },
          { label: "Dated in the future", value: d.clock_skew_24h.toLocaleString() },
        ]}
      />

      <div className="mt-5 overflow-x-auto">
        <table className="w-full max-w-3xl">
          <thead>
            <tr className="text-left text-[13px] text-muted-foreground">
              <th className="py-1.5 pr-4 font-medium">Source</th>
              <th className="py-1.5 pr-4 font-medium">Events (24h)</th>
              <th className="py-1.5 pr-4 font-medium">Last event</th>
            </tr>
          </thead>
          <tbody>
            {d.sources.length === 0 && !d.waiting?.length ? (
              <tr>
                <td colSpan={3} className="py-1.5 pr-4 text-muted-foreground">
                  No sources have reported yet.
                </td>
              </tr>
            ) : (
              d.sources.map((s) => (
                <tr key={s.source} >
                  <td className="py-1.5 pr-4 font-semibold">{s.source}</td>
                  <td className="py-1.5 pr-4">{s.count_24h}</td>
                  <td className="py-1.5 pr-4 text-muted-foreground">{relativeTime(s.last_ts)}</td>
                </tr>
              ))
            )}
            {d.waiting?.map((name) => (
              <tr key={name}>
                <td className="py-1.5 pr-4 font-semibold">{name}</td>
                <td className="py-1.5 pr-4">0</td>
                <td className="py-1.5 pr-4 text-muted-foreground">Set up, nothing received yet</td>
              </tr>
            ))}
            {d.waiting_clusters?.map((name) => (
              <tr key={`cluster ${name}`}>
                <td className="py-1.5 pr-4 font-semibold">Cluster {name}</td>
                <td className="py-1.5 pr-4">0</td>
                <td className="py-1.5 pr-4 text-muted-foreground">Named in a rule, nothing received yet</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>

      {d.unheard && d.unheard.length > 0 && (
        <div className="max-w-3xl space-y-1.5">
          <p>
            Flux changed these objects, but they never reported. Add their namespaces to{" "}
            <code className="font-mono text-xs">eventSources</code> of the Alert.
          </p>
          <ul className="space-y-1 text-muted-foreground">
            {d.unheard.map((u) => (
              <li key={`${u.cluster}/${u.kind}/${u.namespace}`}>
                {u.kind} in <span className="font-medium text-foreground">{u.namespace}</span>
                {u.cluster && `, cluster ${u.cluster}`}: {listed(u.objects)}, changed {relativeTime(u.since)}
              </li>
            ))}
          </ul>
        </div>
      )}
      {d.conflicts && d.conflicts.length > 0 && (
        <div className="max-w-3xl space-y-1.5">
          <p>
            These services run in several namespaces, and wtc can’t tell them apart. Add a rule that matches the
            namespace.
          </p>
          <ul className="space-y-1 text-muted-foreground">
            {d.conflicts.map((c) => (
              <li key={`${c.env}/${c.cluster}/${c.service}/${c.objects[0]}`}>
                <span className="font-medium text-foreground">{c.service}</span> in {c.env}: {listed(c.objects)}
              </li>
            ))}
          </ul>
        </div>
      )}
      {d.aliases && d.aliases.length > 0 && (
        <div className="max-w-3xl space-y-1.5">
          <p>
            These services have another name in their repo, so wtc takes the builds and pull requests there for
            another service’s. If they are the same, put these rules before the others.
          </p>
          <ul className="space-y-2 text-muted-foreground">
            {d.aliases.map((a) => (
              <li key={`${a.repo}/${a.service}`}>
                <span className="font-medium text-foreground">{a.service}</span> is{" "}
                <span className="font-medium text-foreground">{a.called}</span> in {a.repo}
                <code className="mt-1 block rounded-md bg-background px-2.5 py-1.5 font-mono text-xs break-all">
                  {aliasRuleText(a)}
                </code>
              </li>
            ))}
          </ul>
          {canEdit && (
            <Button size="sm" variant="secondary" onClick={() => onAddRules(d.aliases ?? [])}>
              {d.aliases.length === 1 ? "Add this rule" : "Add these rules"}
            </Button>
          )}
        </div>
      )}
      {d.unmapped_samples && d.unmapped_samples.length > 0 && (
        <p className="text-[13px] text-muted-foreground">
          The latest events without an environment, per sender: {d.unmapped_samples.join(", ")}
        </p>
      )}
      {d.clock_skew_sources && d.clock_skew_sources.length > 0 && (
        <p className="text-[13px] text-muted-foreground">
          Check the clock and time zone of these senders:{" "}
          {d.clock_skew_sources.map((c) => `${c.source} (“${c.latest_title}”, dated ${dateTime(c.latest_ts)})`).join(", ")}
        </p>
      )}
    </div>
  );
}

// ---------- normalization (live-editable) ----------

function RuleView({ rule }: { rule: Rule }) {
  const match = Object.entries(rule.match).filter(([, v]) => v != null && String(v).length > 0);
  const set = Object.entries(rule.set).filter(([, v]) => v != null && String(v).length > 0);
  return (
    <div className="flex flex-wrap items-center gap-2 py-1 text-[13px]">
      <span className="text-muted-foreground">When</span>
      {match.length === 0 ? (
        <span>anything matches</span>
      ) : (
        match.map(([k, v]) => (
          <span key={k} className="rounded-md bg-background px-2 py-0.5 font-mono text-xs break-all">
            {k}={Array.isArray(v) ? v.join("|") : String(v)}
          </span>
        ))
      )}
      <span className="text-muted-foreground">set</span>
      {set.map(([k, v]) => (
        <span key={k} className="rounded-md bg-band-strong px-2 py-0.5 font-mono text-xs break-all">
          {k}={String(v)}
        </span>
      ))}
    </div>
  );
}

function OverrideBadge({ on }: { on: boolean }) {
  return on ? (
    <span className="rounded-full bg-background px-2.5 py-0.5 text-[13px] font-medium">Edited here</span>
  ) : (
    <span className="text-[13px] text-muted-foreground">From the config file</span>
  );
}

const pretty = (v: unknown) => JSON.stringify(v, null, 2);

/** A JSON list out of one of the editors. */
function parseList(text: string, what: string): unknown[] {
  let list: unknown;
  try {
    list = JSON.parse(text);
  } catch {
    throw new Error(`The ${what} aren’t valid JSON. Check for a missing comma or quote.`);
  }
  if (!Array.isArray(list)) throw new Error(`The ${what} must be a JSON list, starting with [ and ending with ].`);
  return list;
}

const shownChanges = 12;

/** What the rules in the editor would change. */
function Preview({ run }: { run: Relabelling }) {
  if (run.changed === 0)
    return <p role="status">These rules change none of the {run.checked.toLocaleString()} stored events that rules can say something about.</p>;
  const more = run.changes.length - shownChanges;
  return (
    <div role="status" className="space-y-3 rounded-xl bg-background p-4">
      <p className="font-medium">
        These rules change {run.changed.toLocaleString()} of {run.checked.toLocaleString()} stored events
      </p>
      <ul className="space-y-2 text-[13px]">
        {run.changes.slice(0, shownChanges).map((c) => {
          const { field, from, to } = labelChange(c);
          return (
            <li key={`${c.field} ${c.from} ${c.to}`} className="grid gap-x-4 sm:grid-cols-[9rem_1fr_auto]">
              <span className="text-muted-foreground">{field}</span>
              <span className="min-w-0 break-words">
                {from && <>{from} → </>}
                <span className="font-medium">{to}</span>
              </span>
              <span className="text-muted-foreground">
                {c.events.toLocaleString()} {c.events === 1 ? "event" : "events"}
              </span>
            </li>
          );
        })}
      </ul>
      {more > 0 && <p className="text-[13px] text-muted-foreground">And {more} more kinds of changes.</p>}
    </div>
  );
}

/** Starts as the editor if there are aliases to add rules for. */
function Normalization({ aliases }: { aliases: Alias[] }) {
  const qc = useQueryClient();
  const cfg = useConfig();
  const canEdit = useCanEdit();
  const [editing, setEditing] = useState(aliases.length > 0);
  const [rulesText, setRulesText] = useState(() => pretty(withAliasRules(cfg.data?.rules ?? [], aliases)));
  const [tagsText, setTagsText] = useState(() => pretty(cfg.data?.tag_patterns ?? []));
  const [imagesText, setImagesText] = useState(() => pretty(cfg.data?.image_patterns ?? []));
  // Servers up to v0.55 don't have them.
  const imagePatterns = cfg.data?.image_patterns as ImagePattern[] | undefined;

  function startEdit() {
    if (!cfg.data) return;
    setRulesText(pretty(cfg.data.rules));
    setTagsText(pretty(cfg.data.tag_patterns));
    setImagesText(pretty(imagePatterns ?? []));
    preview.reset();
    save.reset();
    reset.reset();
    setEditing(true);
  }

  // Rules go for all events, so every page can look different now, and again once the
  // server is through with a long list.
  const relabelled = () => qc.invalidateQueries();
  const relabelling = cfg.data?.relabelling ?? false;
  const wasRelabelling = useRef(false);
  useEffect(() => {
    if (wasRelabelling.current && !relabelling) void qc.invalidateQueries();
    wasRelabelling.current = relabelling;
  }, [relabelling, qc]);

  const preview = useMutation({ mutationFn: async () => previewRules(parseList(rulesText, "rules")) });

  const save = useMutation({
    mutationFn: async () => {
      const rules = parseList(rulesText, "rules");
      const tags = parseList(tagsText, "tag patterns");
      const images = parseList(imagesText, "image patterns");
      // What is saved here no longer follows the config file, so only what was edited is.
      const edited = (now: unknown, before: unknown) => JSON.stringify(now) !== JSON.stringify(before);
      if (edited(rules, cfg.data?.rules)) await putRules(rules);
      if (edited(tags, cfg.data?.tag_patterns)) await putTagPatterns(tags as string[]);
      if (imagePatterns && edited(images, imagePatterns)) await putImagePatterns(images);
    },
    // Rules are saved first, so they may be in place even when this fails.
    onSettled: relabelled,
    onSuccess: () => setEditing(false),
  });

  const reset = useMutation({
    mutationFn: async () => {
      await resetRules();
      await resetTagPatterns();
      if (imagePatterns) await resetImagePatterns();
    },
    onSettled: relabelled,
    onSuccess: () => setEditing(false),
  });

  if (cfg.isLoading) return <Notice>Loading…</Notice>;
  if (cfg.error || !cfg.data)
    return <Notice tone="failed">The rules didn’t load. Reload the page to try again.</Notice>;

  if (editing) {
    return (
      <div className="space-y-4">
        <div>
          <h3 className="mb-2 font-semibold">Inference rules</h3>
          <Textarea autoFocus={aliases.length > 0} aria-label="Inference rules" className="bg-background" rows={12} value={rulesText} onChange={(e) => { setRulesText(e.target.value); preview.reset(); }} />
        </div>
        <div>
          <h3 className="mb-2 font-semibold">Tag patterns</h3>
          <Textarea aria-label="Tag patterns" className="bg-background" rows={4} value={tagsText} onChange={(e) => setTagsText(e.target.value)} />
        </div>
        {imagePatterns && (
          <div>
            <h3 className="font-semibold">Image patterns</h3>
            <p className="mb-2 text-[13px] text-muted-foreground">
              Other ways your pull requests write an image version, such as{" "}
              <code className="font-mono text-xs">{`{"key": "imageTag"}`}</code> or{" "}
              <code className="font-mono text-xs break-all">{`{"regex": "release = (?P<tag>\\\\S+)", "files": ["**/*.hcl"]}`}</code>.
              For a YAML or JSON file with several environments in it, a path says which is which:{" "}
              <code className="font-mono text-xs break-all">{`{"path": "{env}.image.tag", "files": ["apps/*/values.yaml"], "names": {"production": "prod"}}`}</code>.
              The version found is stored, so don’t name a key that holds a secret.
            </p>
            <Textarea aria-label="Image patterns" className="bg-background" rows={4} value={imagesText} onChange={(e) => setImagesText(e.target.value)} />
          </div>
        )}
        {preview.data && <Preview run={preview.data} />}
        {preview.error && <p role="alert" className="text-failed">{(preview.error as Error).message}</p>}
        {save.error && <p role="alert" className="text-failed">{(save.error as Error).message}</p>}
        {reset.error && <p role="alert" className="text-failed">The rules weren’t reset: {(reset.error as Error).message}</p>}
        <div className="flex flex-wrap gap-2">
          <Button size="sm" onClick={() => save.mutate()} disabled={save.isPending}>
            {save.isPending ? "Saving…" : "Save rules"}
          </Button>
          <Button size="sm" variant="secondary" onClick={() => preview.mutate()} disabled={preview.isPending}>
            {preview.isPending ? "Checking…" : "See what changes"}
          </Button>
          <Button size="sm" variant="ghost" onClick={() => setEditing(false)}>
            Cancel
          </Button>
          <Button
            size="sm"
            variant="outline"
            className="ml-auto"
            onClick={() => reset.mutate()}
            disabled={reset.isPending}
          >
            Reset to file
          </Button>
        </div>
        <p className="text-[13px] text-muted-foreground">
          Saved rules replace those of the config file. They apply to stored events as well as to new ones,
          without a restart. Image patterns apply to pull requests that are read from now on.
        </p>
      </div>
    );
  }

  return (
    <div className="space-y-4">
      {relabelling && (
        <p role="status" className="text-muted-foreground">
          The rules are being applied to the stored events. Until that’s done, some still have their old labels.
        </p>
      )}
      <div className="flex items-center justify-between">
        <div className="flex items-center gap-2">
          <h3 className="font-semibold">Inference rules ({cfg.data.rules.length})</h3>
          <OverrideBadge on={cfg.data.rules_overridden} />
        </div>
        {canEdit && (
          <Button size="sm" variant="secondary" onClick={startEdit}>
            Edit
          </Button>
        )}
      </div>
      {cfg.data.rules.length === 0 ? (
        <p className="text-muted-foreground">
          No rules yet, so events that don’t name an environment arrive without one.
        </p>
      ) : (
        <div className="space-y-1.5">
          {cfg.data.rules.map((r, i) => (
            <RuleView key={i} rule={r} />
          ))}
        </div>
      )}

      <div className="flex items-center gap-2">
        <h3 className="font-semibold">Tag patterns ({cfg.data.tag_patterns.length})</h3>
        <OverrideBadge on={cfg.data.tag_patterns_overridden} />
      </div>
      {cfg.data.tag_patterns.length === 0 ? (
        <p className="text-muted-foreground">
          None of your own. wtc finds a commit that is a part of the image tag, as in{" "}
          <code className="font-mono text-xs">sha-abc1234</code>, <code className="font-mono text-xs">1.4.2-abc1234</code> or{" "}
          <code className="font-mono text-xs">main-abc1234-1700000000</code>.
        </p>
      ) : (
        <ul className="space-y-1">
          {cfg.data.tag_patterns.map((p, i) => (
            <li key={i} className="rounded-md bg-background px-2.5 py-1.5 font-mono text-xs break-all">
              {p}
            </li>
          ))}
        </ul>
      )}

      {imagePatterns && (
        <>
          <div className="flex items-center gap-2">
            <h3 className="font-semibold">Image patterns ({imagePatterns.length})</h3>
            <OverrideBadge on={cfg.data.image_patterns_overridden} />
          </div>
          {imagePatterns.length === 0 ? (
            <p className="text-muted-foreground">
              None of your own. wtc looks for <code className="font-mono text-xs">newTag</code>,{" "}
              <code className="font-mono text-xs">tag</code>, <code className="font-mono text-xs">digest</code> and{" "}
              <code className="font-mono text-xs">image</code> in the YAML files of merged pull requests.
            </p>
          ) : (
            <ul className="space-y-1">
              {imagePatterns.map((p, i) => (
                <li key={i} className="rounded-md bg-background px-2.5 py-1.5 font-mono text-xs break-all">
                  {p.path ?? p.key ?? p.regex}
                  <span className="text-muted-foreground"> in {p.files?.length ? p.files.join(", ") : "all YAML files"}</span>
                  {p.names &&
                    Object.entries(p.names).map(([from, to]) => (
                      <span key={from} className="block text-muted-foreground">
                        {from} is {to || "no environment or service"}
                      </span>
                    ))}
                </li>
              ))}
            </ul>
          )}
        </>
      )}
    </div>
  );
}

// ---------- page ----------

export function Configuration() {
  const cfg = useConfig();
  const [adding, setAdding] = useState<{ aliases: Alias[]; asked: number }>({ aliases: [], asked: 0 });

  return (
    <div className="max-w-6xl space-y-10">
      <PageHead title="Configuration" note="How this wtc server is set up. Secrets are masked before they leave it." />

      {cfg.isLoading && <Notice>Loading configuration…</Notice>}
      {(cfg.error || (!cfg.isLoading && !cfg.data)) && (
        <Notice tone="failed">
          Configuration didn’t load. Check that the wtc server is reachable, then reload the page.
        </Notice>
      )}

      {cfg.data && (
        <>
          <section>
            <SectionTitle>Sources</SectionTitle>
            <SourceTrouble className="mb-4" />
            <Sources cfg={cfg.data} />
          </section>

          <section>
            <SectionTitle>Storage and server</SectionTitle>
            <StorageServer cfg={cfg.data} />
          </section>

          <section>
            <SectionTitle>Retention and digest</SectionTitle>
            <Jobs cfg={cfg.data} />
          </section>

          <section>
            <SectionTitle>How events are labelled</SectionTitle>
            <Card>
              <CardContent className="pt-5">
                <Normalization key={adding.asked} aliases={adding.aliases} />
              </CardContent>
            </Card>
          </section>

          <section>
            <SectionTitle>Source health</SectionTitle>
            <SourceHealth onAddRules={(aliases) => setAdding((a) => ({ aliases, asked: a.asked + 1 }))} />
          </section>
        </>
      )}
    </div>
  );
}
