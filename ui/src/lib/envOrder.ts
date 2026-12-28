// Envs sort in promotion order: the server's env_order when it has one, else
// well-known stage names (dev → … → prod). The rest follow alphabetically.
// Previews are set apart by the server's own preview_envs.
const WELL_KNOWN = [
  "dev", "development", "test", "tst", "testing", "qa", "int", "integration",
  "stage", "staging", "stg", "preprod", "pre-prod", "uat", "acc", "acceptance", "canary",
  "prod", "production", "prd", "live",
];
let stages = WELL_KNOWN;
let configured = false;

/** Use the order the server is configured with; empty means it has none. */
export function setEnvOrder(order: string[]) {
  configured = order.length > 0;
  stages = configured ? order.map((env) => env.toLowerCase()) : WELL_KNOWN;
}

export function orderEnvs(envs: string[]): string[] {
  return [...envs].sort((a, b) => {
    const ia = stages.indexOf(a.toLowerCase());
    const ib = stages.indexOf(b.toLowerCase());
    if (ia !== -1 && ib !== -1) return ia - ib;
    if (ia !== -1) return -1;
    if (ib !== -1) return 1;
    return a.localeCompare(b);
  });
}

/** Does this env have a known place in the promotion order? */
export function isStage(env: string): boolean {
  return stages.includes(env.toLowerCase());
}

/**
 * The env changes are heading for, given envs in promotion order: the last one of
 * the configured order, else prod by name, else the last known stage. Unknown envs
 * sort last, so "the last one" is wrong.
 */
export function targetEnv(envs: string[]): string | undefined {
  const last = (test: (env: string) => boolean) => envs.filter(test).pop();
  const listed = configured ? last(isStage) : undefined;
  return listed ?? last((e) => /^prod(uction)?$/i.test(e)) ?? last((e) => /^(prod|prd$|live$)/i.test(e)) ?? last(isStage) ?? last(() => true);
}

/** The server's default preview_envs: environments made for a pull request. */
export const DEFAULT_PREVIEWS = ["pr-*", "mr-*", "preview-*", "review-*", "review/*"];
let previews = DEFAULT_PREVIEWS.map(globToRegExp);

function globToRegExp(glob: string): RegExp {
  const literal = glob.replace(/[.+^${}()|[\]\\]/g, "\\$&");
  return new RegExp(`^${literal.replaceAll("*", ".*").replaceAll("?", ".")}$`);
}

/** Use the globs the server is configured with. */
export function setPreviewEnvs(globs: string[]) {
  previews = globs.map(globToRegExp);
}

export function isPreview(env: string): boolean {
  return previews.some((p) => p.test(env));
}

/**
 * The environments that last, in promotion order, without those that were gone at a
 * moment (default: now).
 */
export function lastingEnvs(known?: { envs: string[]; gone?: Record<string, string> }, at?: string): string[] {
  const moment = at ? Date.parse(at) : Infinity;
  const gone = (env: string) => Date.parse(known?.gone?.[env] ?? "") <= moment;
  return orderEnvs((known?.envs ?? []).filter((env) => !isPreview(env) && !gone(env)));
}
