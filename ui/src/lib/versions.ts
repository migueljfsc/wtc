// What runs where: turning matrix cells into labels and joined bars. No "@/"
// imports: Node's test runner loads this file directly.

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
const TAG_SHA = /^(?:sha-|.+-)([0-9a-f]{7,40})$/;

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
  const sha = TAG_SHA.exec(tag)?.[1] ?? (GIT_SHA.test(tag) ? tag : undefined);
  return sha ? sha.slice(0, 7) : tag;
}

/** The ref Where should trace for this cell (ref wins over artifact). */
export function whereRef(cell: Cell): string {
  return cell.ref || cell.artifact || "";
}

/**
 * Can Where resolve this cell? It follows git lineage only, so OCI digests and
 * chart versions (`name@revision`) must not link: they dead-end on a 400.
 */
export function traceable(cell: Cell): boolean {
  if (cell.ref) return GIT_SHA.test(cell.ref);
  return !!cell.artifact && !cell.artifact.includes("@");
}

/** The version deployed most recently across the row; others are behind it. */
function newestVersion(envs: string[], cells: Cells): string | undefined {
  let newest: Cell | undefined;
  for (const env of envs) {
    const cell = cells[env];
    if (cell && (!newest || Date.parse(cell.ts) > Date.parse(newest.ts))) newest = cell;
  }
  return newest && versionId(newest);
}

export function versionSegments(envs: string[], cells: Cells): Segment[] {
  const newest = newestVersion(envs, cells);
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
        behind: !!cell && versionId(cell) !== newest,
      });
    }
  }
  return segments;
}

/** States the finding for the last env, or falls back to the page name. */
export function diffTitle(envs: string[], rows: { cells: Cells }[]): string {
  if (envs.length < 2 || rows.length === 0) return "Diff";
  const target = envs[envs.length - 1];
  const all = rows.map((r) => versionSegments(envs, r.cells));
  const behind = all.filter((s) => s[s.length - 1].behind).length;
  if (behind > 0) {
    return `${behind} ${behind === 1 ? "service is" : "services are"} behind in ${target}`;
  }
  return all.every((s) => s.length === 1) ? "Every service matches" : "Diff";
}
