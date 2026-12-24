// The query params every page shares. Everything else (ref, svc, kind, …)
// belongs to one page and must not leak into another.
export const SCOPE_KEYS = [
  "env", "cluster", "service", "owner", "repo", "q", "range", "since", "until",
];

/** The shared filters and time range of a query string, ready to append to a link. */
export function scopeSearch(search: string): string {
  const kept = [...new URLSearchParams(search)].filter(([k]) => SCOPE_KEYS.includes(k));
  return kept.length > 0 ? `?${new URLSearchParams(kept)}` : "";
}

/** A link to `path` that keeps the shared filters and adds the page's own params. */
export function scopedPath(search: string, path: string, own: Record<string, string> = {}): string {
  const params = new URLSearchParams(scopeSearch(search));
  if (path === "/timeline" && own.ref) {
    // The timeline would search inside this one change and could show nothing.
    params.delete("q");
    params.delete("repo");
  }
  // The causes of an alert rarely match what was searched for.
  if (path === "/timeline" && own.alert) params.delete("q");
  // Services only offers what the filter allows, so it would open another one.
  if (own.svc && !params.get("service")?.split(",").includes(own.svc)) params.delete("service");
  for (const [k, v] of Object.entries(own)) params.set(k, v);
  const query = params.toString();
  return query ? `${path}?${query}` : path;
}

/**
 * The end to send with a query. Preset ranges end "now", which the server
 * assumes when it's left out; sending the page-load time would hide every
 * event that arrives afterwards.
 */
export function windowEnd(scope: { range: string; until: string }): string | undefined {
  return scope.range === "custom" ? scope.until : undefined;
}

/** Where the former Changes and Where pages went: the board, with `ref` open. */
export function oldLink(search: string): string {
  const ref = new URLSearchParams(search).get("ref");
  return scopedPath(search, "/", ref ? { change: ref } : {});
}

/**
 * Alerts used to open on the board; their links lead to the timeline now. It
 * picks the period around the alert itself, so the old one is dropped.
 */
export function oldAlertLink(search: string): string {
  const params = new URLSearchParams(search);
  for (const k of ["range", "since", "until"]) params.delete(k);
  return scopedPath(params.toString(), "/timeline", { alert: params.get("alert") ?? "" });
}
