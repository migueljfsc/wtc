import { useMemo } from "react";
import { narrow } from "@/lib/narrow";
import { useFacets, type AggScope } from "@/lib/queries";
import type { Scope } from "@/lib/scope";

/**
 * The filters for the statistics endpoints. Those can't filter by repo, because
 * deploys often don't name one, so a repo stands for the services in it.
 */
export function useAggScope(scope: Scope): AggScope {
  const { data } = useFacets();
  return useMemo(() => {
    const base = { env: scope.env, cluster: scope.cluster, owner: scope.owner, service: scope.service };
    if (!scope.repo || scope.service || !data?.links) return base;
    const services = narrow(data, { owner: "", repo: scope.repo }).services;
    // Nothing is called this, so a repo without services shows nothing.
    return { ...base, service: services.join(",") || `none in ${scope.repo}` };
  }, [data, scope]);
}
