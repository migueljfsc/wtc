// Envs sort in promotion order: the server's env_order when it has one, else
// well-known stage names (dev → … → prod). The rest follow alphabetically.
// Ephemeral envs are set apart by the server's own pattern.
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

/** The server's default retention.ephemeral_env_pattern. */
export const DEFAULT_EPHEMERAL = "pr-*";
let ephemeral = globToRegExp(DEFAULT_EPHEMERAL);

function globToRegExp(glob: string): RegExp {
  const literal = glob.replace(/[.+^${}()|[\]\\]/g, "\\$&");
  return new RegExp(`^${literal.replaceAll("*", ".*").replaceAll("?", ".")}$`);
}

/** Use the pattern the server is configured with. */
export function setEphemeralPattern(glob: string) {
  ephemeral = globToRegExp(glob);
}

export function isEphemeral(env: string): boolean {
  return ephemeral.test(env);
}
