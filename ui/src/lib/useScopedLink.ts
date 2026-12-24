import { useCallback } from "react";
import { useLocation } from "react-router-dom";
import { scopedPath } from "@/lib/scopeParams";
import { investigateRange, type TimelineEvent } from "@/lib/timeline";

/** Builds links that keep the current filters, plus any params of the target page. */
export function useScopedLink() {
  const { search } = useLocation();
  return useCallback(
    (path: string, own?: Record<string, string>) => scopedPath(search, path, own),
    [search],
  );
}

/** Page params that open an alert on the timeline, zoomed to when it began. */
export function investigate(alert: TimelineEvent): Record<string, string> {
  return { range: "custom", ...investigateRange(alert, Date.now()), alert: alert.id };
}
