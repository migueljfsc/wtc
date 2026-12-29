// Which of the shared filters each page uses. The bar leaves out the others: a
// filter that changes nothing looks broken. No "@/" imports: Node's test runner
// loads this file directly.

export type FilterKey = "q" | "env" | "cluster" | "owner" | "repo" | "service";

export interface PageFilters {
  filters: FilterKey[];
  /** A page that shows one state asks for a moment instead of a period, and one that ends now only for its beginning. */
  time: "range" | "moment" | "since";
}

const EVERYTHING: PageFilters = { filters: ["q", "env", "cluster", "owner", "repo", "service"], time: "range" };

const PAGES: Record<string, PageFilters> = {
  "/": EVERYTHING,
  "/timeline": EVERYTHING,
  "/diff": { filters: ["owner", "repo", "service"], time: "moment" }, // picks its envs itself
  "/handoff": { filters: ["env", "cluster", "owner", "repo", "service"], time: "since" },
  "/services": { filters: ["env", "owner", "repo", "service"], time: "range" },
  "/insights": { filters: ["env", "cluster", "owner", "repo", "service"], time: "range" },
};

/** Undefined for pages the shared filters don't apply to. */
export function pageFilters(pathname: string): PageFilters | undefined {
  return PAGES[pathname.replace(/(.)\/+$/, "$1")];
}

const WEEK = 7 * 24 * 3600 * 1000;

/** The shared time range that shows a page as it was at a moment. */
export function momentRange(at: string, since: string): { range: "custom"; since: string; until: string } {
  const early = Date.parse(since) < Date.parse(at);
  return { range: "custom", since: early ? since : new Date(Date.parse(at) - WEEK).toISOString(), until: at };
}
