// Sources that are set up but don't get through. No "@/" imports: Node's test
// runner loads this file directly.
import { relativeTime } from "./format.ts";

interface SourceError {
  source: string;
  count: number;
  last_error: string;
  last_at: string;
}

interface Doctor {
  poll_failures?: { source: string; since: string; repos: string[]; last_error: string }[];
  refused?: SourceError[];
  incomplete?: SourceError[];
  webhook_mapping_errors?: SourceError[];
}

export interface Trouble {
  source: string;
  what: string; // reads on after the source's name
  why: string; // in the words of whoever said no
}

export function sourceTrouble(d: Doctor | undefined, now = Date.now()): Trouble[] {
  const sent = (list: SourceError[] | undefined, one: string, many: string) =>
    (list ?? []).map((e) => ({
      source: e.source,
      what: `sent ${e.count === 1 ? `1 delivery that ${one}` : `${e.count} deliveries that ${many}`}, the latest ${relativeTime(e.last_at, now)}.`,
      why: e.last_error,
    }));
  return [
    ...(d?.poll_failures ?? []).map((p) => ({
      source: p.source,
      what: `can’t read ${p.repos[0]}${p.repos.length > 1 ? ` and ${p.repos.length - 1} more` : ""}. The first failure was ${relativeTime(p.since, now)}.`,
      why: p.last_error,
    })),
    ...sent(d?.refused, "was refused", "were refused"),
    ...sent(d?.incomplete, "misses something", "miss something"),
    ...sent(d?.webhook_mapping_errors, "doesn’t fit its mapping", "don’t fit its mapping"),
  ];
}
