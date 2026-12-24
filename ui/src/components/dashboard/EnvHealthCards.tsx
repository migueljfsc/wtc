import type { components } from "@/api/schema";
import { AgePill } from "@/components/AgePill";
import { Notice } from "@/components/Page";
import { isEphemeral, orderEnvs, targetEnv } from "@/lib/envOrder";
import { pct, relativeTime } from "@/lib/format";
import { statusLabel } from "@/lib/status";
import { cn } from "@/lib/utils";

type DeployStats = components["schemas"]["DeployStats"];
type EnvDeployStats = components["schemas"]["EnvDeployStats"];

const count = (n: number, one: string) => `${n} ${one}${n === 1 ? "" : "s"}`;

function EnvBand({ env, target }: { env: EnvDeployStats; target: boolean }) {
  const failedLast = env.last_status === "failed" || env.last_status === "degraded";
  return (
    <li className={cn("rounded-2xl p-5", target ? "bg-band-strong" : "bg-band")}>
      <div className="flex items-center justify-between gap-3">
        <h3 className="truncate text-lg font-semibold tracking-tight" title={env.env}>{env.env}</h3>
        {env.last_ts && <AgePill ts={env.last_ts} current={!failedLast} tone={failedLast ? "failed" : undefined} />}
      </div>
      <p className="mt-3 text-muted-foreground">
        <span className="text-2xl font-semibold tracking-tight text-foreground">{env.total}</span>{" "}
        {env.total === 1 ? "deploy" : "deploys"} across {count(env.services, "service")}
      </p>
      <p className={cn("mt-0.5", env.failed > 0 || failedLast ? "font-medium text-failed" : "text-muted-foreground")}>
        {env.failed > 0 ? `${env.failed} failed (${pct(env.failed, env.total)})` : "None failed"}
        {failedLast && `, last one ${statusLabel("deploy", env.last_status ?? "").toLowerCase()}`}
      </p>
    </li>
  );
}

/** Lasting envs in promotion order, prod emphasised; previews in one line. */
export function EnvHealthCards({ data }: { data: DeployStats }) {
  const byEnv = new Map(data.envs.map((e) => [e.env, e]));
  const lasting = orderEnvs(data.envs.map((e) => e.env).filter((e) => !isEphemeral(e)));
  const previews = data.envs.filter((e) => isEphemeral(e.env));
  if (data.envs.length === 0) {
    return <Notice>No deploys match. Try a longer time range or fewer filters.</Notice>;
  }
  const previewDeploys = previews.reduce((n, e) => n + e.total, 0);
  const previewFailed = previews.reduce((n, e) => n + e.failed, 0);
  const lastPreview = previews
    .map((e) => e.last_ts ?? "")
    .reduce((a, b) => (b > a ? b : a), "");
  return (
    <div className="space-y-3">
      {lasting.length > 0 && (
        <ul className="grid grid-cols-[repeat(auto-fit,minmax(15rem,1fr))] gap-1.5">
          {lasting.map((name) => (
            <EnvBand key={name} env={byEnv.get(name)!} target={lasting.length > 1 && name === targetEnv(lasting)} />
          ))}
        </ul>
      )}
      {previews.length > 0 && (
        <p className="text-muted-foreground">
          {count(previews.length, "preview env")}, {count(previewDeploys, "deploy")}
          {previewFailed > 0 && <span className="text-failed">, {previewFailed} failed</span>}
          {lastPreview && `, last ${relativeTime(lastPreview)}`}
        </p>
      )}
    </div>
  );
}
