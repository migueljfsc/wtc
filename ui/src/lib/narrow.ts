// Which repos and services fit the chosen owner and repo, so the filters never
// offer a combination that can't match. No "@/" imports: Node's test runner
// loads this file directly.
interface Facets {
  repos: string[];
  services: string[];
  /** Owner, repo and service seen together. Absent on servers before v0.36.0. */
  links?: { service: string; repo: string; owner: string }[];
}

interface Chosen {
  owner: string;
  repo: string;
}

const list = (value: string) => value.split(",").filter(Boolean);

export function narrow(facets: Facets, { owner, repo }: Chosen): { repos: string[]; services: string[] } {
  const { links, repos, services } = facets;
  if (!links || (!owner && !repo)) return { repos, services };
  // One event can name the service's repo and another its owner, so each is
  // looked up on its own.
  const having = (field: "owner" | "repo", wanted: string, name: "service" | "repo") =>
    wanted ? new Set(links.filter((l) => list(wanted).includes(l[field])).map((l) => l[name])) : undefined;
  const owned = having("owner", owner, "service");
  const inRepo = having("repo", repo, "service");
  const theirRepos = having("owner", owner, "repo");
  return {
    repos: theirRepos ? repos.filter((r) => theirRepos.has(r)) : repos,
    services: services.filter((s) => (!owned || owned.has(s)) && (!inRepo || inRepo.has(s))),
  };
}

/** Adds to a filter change whatever it makes impossible: choices no longer on offer. */
export function prune<P extends Partial<Chosen & { service: string }>>(
  facets: Facets | undefined,
  scope: Chosen & { service: string },
  patch: P,
): P & { repo?: string; service?: string } {
  if (!facets?.links || (!patch.owner && !patch.repo)) return patch;
  const next = { ...scope, ...patch };
  const out: P & { repo?: string; service?: string } = { ...patch };
  const keep = (value: string, offered: string[]) => list(value).filter((v) => offered.includes(v)).join(",");
  const repo = keep(next.repo, narrow(facets, { owner: next.owner, repo: "" }).repos);
  if (repo !== next.repo) out.repo = repo;
  const service = keep(next.service, narrow(facets, { owner: next.owner, repo }).services);
  if (service !== next.service) out.service = service;
  return out;
}
