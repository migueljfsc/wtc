// A time axis with round local times. No "@/" imports: Node's test runner loads
// this file directly.
const HOUR = 3_600_000;
const DAY = 24 * HOUR;
const HOURS = [1, 2, 3, 6, 12];
const DAYS = [1, 2, 3, 7, 14, 30];

export interface Tick {
  at: number;
  label: string;
}

const dayLabel = (d: Date) => d.toLocaleDateString(undefined, { month: "short", day: "numeric" });
const hourLabel = (d: Date) => d.toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit" });

/** At most `max` ticks on round hours, or on midnights once a day is too short. */
export function ticks(from: number, to: number, max: number): Tick[] {
  if (!(to > from)) return [];
  const span = to - from;
  const hours = HOURS.find((h) => span / (h * HOUR) <= max);
  const days = DAYS.find((d) => span / (d * DAY) <= max) ?? Math.ceil(span / DAY / max);
  const start = new Date(from);
  start.setHours(0, 0, 0, 0);
  const out: Tick[] = [];
  for (let i = 0; ; i++) {
    // Calendar arithmetic, so midnight stays midnight when the clocks change.
    const d = new Date(start);
    if (hours) d.setHours(i * hours);
    else d.setDate(start.getDate() + i * days);
    if (d.getTime() > to) return out;
    if (d.getTime() < from) continue;
    out.push({ at: d.getTime(), label: d.getHours() === 0 && d.getMinutes() === 0 ? dayLabel(d) : hourLabel(d) });
  }
}

/** Where `at` falls between the two ends, in percent; undefined when outside. */
export function position(at: number, from: number, to: number): number | undefined {
  return at < from || at > to ? undefined : ((at - from) / (to - from)) * 100;
}
