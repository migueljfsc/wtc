// What the search dialog offers for some text. No "@/" imports: Node's test
// runner loads this file directly.
export interface Findable {
  sha: string;
  title: string;
  services: string[];
  actors: string[];
}

export type Result<C extends Findable = Findable> =
  | { kind: "service" | "page" | "trace"; key: string }
  | { kind: "change"; key: string; change: C };

const LIMIT = 6;
const SHA = /^[0-9a-f]{7,40}$/;
/** A sha, or something with the shape of a tag or an image name. */
const isRef = (q: string) => !/\s/.test(q) && (SHA.test(q.toLowerCase()) || /[:/@]/.test(q) || /\d/.test(q));

export function find<C extends Findable>(
  query: string,
  data: { services: string[]; changes: C[]; pages: string[] },
): Result<C>[] {
  const typed = query.trim();
  const q = typed.toLowerCase();
  const change = (c: C): Result<C> => ({ kind: "change", key: c.sha, change: c });
  const page = (key: string): Result<C> => ({ kind: "page", key });
  if (!q) return [...data.changes.slice(0, LIMIT).map(change), ...data.pages.map(page)];

  const sameSha = (c: C) => c.sha.startsWith(q) || (SHA.test(q) && q.startsWith(c.sha));
  const exact = SHA.test(q) ? data.changes.filter(sameSha) : [];
  if (exact.length > 0) return exact.slice(0, LIMIT).map(change);

  const has = (text: string) => text.toLowerCase().includes(q);
  return [
    ...data.services.filter(has).slice(0, LIMIT).map((key): Result<C> => ({ kind: "service", key })),
    ...data.changes
      .filter((c) => sameSha(c) || [c.title, ...c.services, ...c.actors].some(has))
      .slice(0, LIMIT)
      .map(change),
    ...data.pages.filter(has).map(page),
    ...(isRef(typed) ? [{ kind: "trace" as const, key: typed }] : []),
  ];
}
