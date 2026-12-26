import type { components } from "../api/schema";

type LabelChange = components["schemas"]["LabelChange"];

const fields: Record<string, string> = {
  env: "Environment",
  cluster: "Cluster",
  namespace: "Namespace",
  service: "Service",
  kind: "Kind",
  actor: "Person",
  owner: "Owner",
  images: "Image versions",
};

/** What a rule set changes about stored events, in words. */
export function labelChange(c: LabelChange): { field: string; from: string; to: string } {
  const field = fields[c.field] ?? c.field;
  // Which versions count, and where, has no two names to compare.
  if (c.field === "images") return { field, from: "", to: "read differently" };
  return { field, from: c.from || "none", to: c.to || "none" };
}
