import { useCallback } from "react";
import { useLocation } from "react-router-dom";
import { scopeSearch } from "@/lib/scopeParams";

/** Builds links that keep the current filters, plus any params of the target page. */
export function useScopedLink() {
  const { search } = useLocation();
  return useCallback(
    (path: string, own: Record<string, string> = {}) => {
      const params = new URLSearchParams(scopeSearch(search));
      for (const [k, v] of Object.entries(own)) params.set(k, v);
      const query = params.toString();
      return query ? `${path}?${query}` : path;
    },
    [search],
  );
}
