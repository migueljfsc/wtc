// There is no server-side env ordering, so the portal applies a promotion-order
// heuristic for matrix columns: known stage names first (dev → … → prod), the
// rest alphabetical. Ephemeral pr-* envs are excluded from the matrix by default.
const PREF = [
  "dev", "development", "test", "qa", "int", "integration",
  "stage", "staging", "preprod", "pre-prod", "uat", "canary",
  "prod", "production",
];

export function orderEnvs(envs: string[]): string[] {
  return [...envs].sort((a, b) => {
    const ia = PREF.indexOf(a.toLowerCase());
    const ib = PREF.indexOf(b.toLowerCase());
    if (ia !== -1 && ib !== -1) return ia - ib;
    if (ia !== -1) return -1;
    if (ib !== -1) return 1;
    return a.localeCompare(b);
  });
}

/** Does this env have a known place in the promotion order? */
export function isStage(env: string): boolean {
  return PREF.includes(env.toLowerCase());
}

/**
 * The env changes are heading for, given envs in promotion order: prod by name,
 * else the last known stage. Unknown envs sort last, so "the last one" is wrong.
 */
export function targetEnv(envs: string[]): string | undefined {
  const last = (test: (env: string) => boolean) => envs.filter(test).pop();
  return last((e) => /^prod(uction)?$/i.test(e)) ?? last((e) => /^prod/i.test(e)) ?? last(isStage) ?? last(() => true);
}

export function isEphemeral(env: string): boolean {
  return /^pr-/.test(env);
}
