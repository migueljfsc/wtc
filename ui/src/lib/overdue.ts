export type Check = "not_deployed" | "not_finished" | "waiting" | "quiet";

const TITLES: Record<Check, string> = {
  not_deployed: "Merged, never deployed",
  not_finished: "Started, never finished",
  waiting: "Waiting longer than usual",
  quiet: "Gone quiet",
};

export const checkTitle = (check: Check) => TITLES[check];

export function overdueTitle(n: number): string {
  return n === 1 ? "1 thing is overdue" : `${n} things are overdue`;
}

/** Only what is missing in the chosen envs; the server has no env filter here. */
export function inEnvs<T extends { env?: string; from_env?: string }>(items: T[], envs: string): T[] {
  if (!envs) return items;
  const want = envs.split(",");
  return items.filter((i) => want.includes(i.env ?? "") || want.includes(i.from_env ?? ""));
}
