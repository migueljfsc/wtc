// What runs where: turning matrix cells into labels and joined bars. No "@/"
// imports: Node's test runner loads this file directly.
import { changeRef } from "./board.ts";
import { isStage, targetEnv } from "./envOrder.ts";

export interface Cell {
  id?: string;
  ref?: string;
  artifact?: string;
  ts: string;
}

/** Neighbouring envs on one version. Empty `cells` means not deployed there. */
export interface Segment {
  envs: string[];
  cells: Cell[];
  behind: boolean;
}

type Cells = Record<string, Cell>;

/** Identity for comparing envs: the full artifact, else the ref. */
export function versionId(cell: Cell): string {
  return cell.artifact || cell.ref || "";
}

const GIT_SHA = /^[0-9a-f]{7,40}$/;
// A sha in a tag, perhaps with a build number after it. Digits alone are a date
// or a build number unless the tag says "sha-".
const TAG_SHA = /^(?:sha-([0-9a-f]{7,40})|(?:.+-)?(?=\d*[a-f])([0-9a-f]{7,40})(?:-\d+)?)$/;

/** Short form for display: the sha when the tag carries one, else the tag. */
export function versionLabel(cell: Cell): string {
  const { artifact, ref } = cell;
  if (!artifact) {
    if (!ref) return "Unknown";
    return GIT_SHA.test(ref) ? ref.slice(0, 7) : ref;
  }
  const name = artifact.slice(artifact.lastIndexOf("/") + 1);
  if (name.includes("@")) {
    // An OCI digest is unreadable in full; a chart version is kept as is.
    return name.replace(/(@sha256:[0-9a-f]{7})[0-9a-f]+$/, "$1");
  }
  const tag = name.includes(":") ? name.slice(name.indexOf(":") + 1) : name;
  const match = TAG_SHA.exec(tag);
  return (match?.[1] ?? match?.[2])?.slice(0, 7) ?? tag;
}

/** The ref Where should trace for this cell (ref wins over artifact). */
export function whereRef(cell: Cell): string {
  return changeRef(cell) || cell.artifact || "";
}

/**
 * Can Where resolve this cell? It follows git lineage only, so OCI digests and
 * chart versions (`name@revision`) must not link: Where never finds them.
 */
export function traceable(cell: Cell): boolean {
  if (cell.ref) return GIT_SHA.test(cell.ref);
  return !!cell.artifact && !cell.artifact.includes("@");
}

/**
 * The env the others are compared with: the first stage that has the service,
 * since changes start there. Deploy time alone can't tell, because promoting an
 * older version to prod is the newest deploy. Without stages, the newest deploy.
 */
function leaderEnv(envs: string[], cells: Cells): string | undefined {
  const deployed = envs.filter((e) => cells[e]);
  return (
    deployed.find(isStage) ??
    deployed.sort((a, b) => Date.parse(cells[b].ts) - Date.parse(cells[a].ts))[0]
  );
}

function isBehind(env: string, leader: string, cells: Cells): boolean {
  if (versionId(cells[env]) === versionId(cells[leader])) return false;
  return isStage(env) || Date.parse(cells[env].ts) < Date.parse(cells[leader].ts);
}

export function versionSegments(envs: string[], cells: Cells): Segment[] {
  const leader = leaderEnv(envs, cells);
  const segments: Segment[] = [];
  for (const env of envs) {
    const cell = cells[env];
    const last = segments[segments.length - 1];
    if (cell && last?.cells.length && versionId(last.cells[0]) === versionId(cell)) {
      last.envs.push(env);
      last.cells.push(cell);
    } else {
      segments.push({
        envs: [env],
        cells: cell ? [cell] : [],
        behind: !!cell && !!leader && isBehind(env, leader, cells),
      });
    }
  }
  return segments;
}

/** The services that differ, those behind in prod (or the last stage) first, and the rest. */
export function splitRows<R extends { cells: Cells }>(envs: string[], rows: R[]): { different: R[]; same: R[] } {
  const target = targetEnv(envs);
  const behind: R[] = [];
  const other: R[] = [];
  const same: R[] = [];
  for (const row of rows) {
    const segments = versionSegments(envs, row.cells);
    if (segments.length <= 1) same.push(row);
    else if (segments.some((s) => s.behind && s.envs.includes(target!))) behind.push(row);
    else other.push(row);
  }
  return { different: [...behind, ...other], same };
}

/** States the finding for prod (or the last stage), or falls back to the page name. */
export function diffTitle(envs: string[], rows: { cells: Cells }[]): string {
  if (envs.length < 2 || rows.length === 0) return "Diff";
  const target = targetEnv(envs)!;
  const all = rows.map((r) => versionSegments(envs, r.cells));
  const behind = all.filter((s) => s.some((x) => x.behind && x.envs.includes(target))).length;
  if (behind > 0) {
    return `${behind} ${behind === 1 ? "service is" : "services are"} behind in ${target}`;
  }
  return all.every((s) => s.length === 1) ? "Every service matches" : "Diff";
}

/** "Promoting staging to prod ships 4 changes". */
export function pendingTitle(r: { from: string; to: string; services: { total: number; complete: boolean; back: boolean }[] }): string {
  const step = `Promoting ${r.from} to ${r.to}`;
  if (r.services.length === 0) return `${step} ships nothing new`;
  const n = r.services.reduce((sum, s) => sum + s.total, 0);
  const least = r.services.some((s) => !s.complete) ? "at least " : "";
  return `${step} ${r.services.every((s) => s.back) ? "undoes" : "ships"} ${least}${n} ${n === 1 ? "change" : "changes"}`;
}
