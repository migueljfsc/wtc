import { useCallback } from "react";
import { useLocation } from "react-router-dom";
import { scopedPath } from "@/lib/scopeParams";

/** Builds links that keep the current filters, plus any params of the target page. */
export function useScopedLink() {
  const { search } = useLocation();
  return useCallback(
    (path: string, own?: Record<string, string>) => scopedPath(search, path, own),
    [search],
  );
}
