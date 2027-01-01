// What runs where: turning matrix cells into labels and joined bars. No "@/"
// imports: Node's test runner loads this file directly.
import { changeRef } from "./board.ts";
import { isStage, targetEnv } from "./envOrder.ts";
import { listed } from "./places.ts";

export interface Cell {
  id?: string;
  ref?: string;
  artifact?: string;
  ts: string;
  title?: string;
  /** The image tag, when the deploy itself names only a commit. */
  tag?: string;
  /** The Helm chart's version, without the commit that one from git has behind it. */
  chart?: string;
  /** What identifies the version. Absent on events. */
  basis?: string;
  /** The commit that stands for all cells with the same manifests. */
  manifests?: string;
  /** What an event says about the version, which can be more than its commit or image do. */
  deployed?: { version: string; title?: string };
  /** What each cluster runs, when they don't all run the same. */
  clusters?: { cluster: string; id: string; version: string; ts: string }[];
}

/** Neighbouring envs on one version. Empty `cells` means not deployed there. */
export interface Segment {
  envs: string[];
  cells: Cell[];
  behind: boolean;
  /** The Helm chart's version, where the image is the same as next to it and the chart isn't. */
  chart?: string;
}

type Cells = Record<string, Cell>;

/** Identity for comparing envs: the full artifact, else the ref. */
export function versionId(cell: Cell): string {
  return cell.artifact || cell.ref || "";
}

/** Whether two deploys brought the same: a chart can come with the values of another commit. */
export function sameDeploy(a: Cell, b: Cell): boolean {
  return sameVersion(a, b) && !(chart(a) && a.ref && b.ref && a.ref !== b.ref);
}

/**
 * The digest in "api@latest@sha256:…", which is how Flux reports manifests from an OCI
 * registry. Environments can follow different tags of one artifact.
 */
const manifestsDigest = (cell: Cell) => /^[^/:@]+(?:@[^/:@]+)?@(sha\d+:[0-9a-f]+)$/.exec(cell.artifact ?? "")?.[1];

function sameVersion(a: Cell, b: Cell): boolean {
  const [x, y] = [manifestsDigest(a), manifestsDigest(b)];
  return x && y ? x === y : versionId(a) === versionId(b);
}

/** The chart's version in "api@2.0.0+448665d2d977", which is how a HelmRelease is reported. */
const chartBuild = (cell: Cell) => (manifestsDigest(cell) ? "" : (/@(?!sha256:)([^@]*)/.exec(cell.artifact ?? "")?.[1] ?? ""));

const chart = (cell: Cell) => cell.chart ?? chartBuild(cell);

/** What names the version best, written like an artifact. */
const artifactOf = (cell: Cell) => (cell.tag ? `:${cell.tag}` : (cell.artifact ?? ""));

/** The image as far as it is known, which a chart alone doesn't tell. */
const image = (cell: Cell) => (!cell.tag && chart(cell) ? "" : artifactOf(cell));

/** The tag and the digest of an image, "" for what it doesn't name. */
function pinned(name: string): { tag: string; digest: string } {
  const [image, digest = ""] = name.slice(name.lastIndexOf("/") + 1).split("@sha256:");
  const tag = image.replace(/^[^:]*:/, "");
  return tag.startsWith("sha256:") ? { tag: "", digest: tag.slice(7) } : { tag, digest };
}

/** A digest decides if both have one, since a tag like "main" can move. */
function sameImage(a: string, b: string): boolean {
  const x = pinned(a), y = pinned(b);
  if (x.digest && y.digest) return x.digest.startsWith(y.digest) || y.digest.startsWith(x.digest);
  return !!x.tag && x.tag === y.tag;
}

/** Whether two envs run the same, by the best that is known of both. */
function same(a: Cell, b: Cell): boolean {
  if (a.manifests && b.manifests) return a.manifests === b.manifests;
  const charts = !!chart(a) && !!chart(b);
  if (charts && chart(a) !== chart(b)) return false;
  if (!a.tag && !b.tag) return charts ? chartBuild(a) === chartBuild(b) : sameVersion(a, b);
  if (image(a) && image(b)) return sameImage(image(a), image(b));
  return !!a.ref && a.ref === b.ref;
}

/** Only a commit or a chart version is known, so the images can still differ. */
const vague = (cell: Cell) => cell.basis === "manifests" || cell.basis === "chart";

const GIT_SHA = /^[0-9a-f]{7,40}$/;
// A sha in a tag, perhaps with a build number after it. Digits alone are a date
// or a build number unless the tag says "sha-".
const TAG_SHA = /^(?:sha-([0-9a-f]{7,40})|(?:.+-)?(?=\d*[a-f])([0-9a-f]{7,40})(?:-\d+)?)$/;

/** Short form for display: the sha when the tag carries one, else the tag. */
export function versionLabel(cell: Cell): string {
  const { ref } = cell;
  if (cell.deployed) return nameLabel(cell.deployed.version);
  const artifact = artifactOf(cell);
  if (!artifact) {
    if (!ref) return "Unknown";
    return GIT_SHA.test(ref) ? ref.slice(0, 7) : ref;
  }
  if (cell.tag) {
    const { tag, digest } = pinned(artifact);
    const sha = shaIn(tag);
    if (sha || !digest) return sha ?? tag;
    return `${tag && `${tag}@`}sha256:${digest.slice(0, 7)}`;
  }
  const name = artifact.slice(artifact.lastIndexOf("/") + 1);
  if (name.includes("@")) {
    // An OCI digest is unreadable in full; a chart version is kept as is.
    return name.replace(/(@sha256:[0-9a-f]{7})[0-9a-f]+$/, "$1");
  }
  const tag = name.includes(":") ? name.slice(name.indexOf(":") + 1) : name;
  return shaIn(tag) ?? tag;
}

function shaIn(tag: string): string | undefined {
  const match = TAG_SHA.exec(tag);
  return (match?.[1] ?? match?.[2])?.slice(0, 7);
}

/** All that is known about what neighbouring envs on one version run. */
export function fullVersion(cells: Cell[]): string {
  const [first] = cells;
  const id = versionId(first);
  if (!id) return "No version reported";
  const commit = first.ref && cells.every((c) => c.ref === first.ref) && !first.artifact?.endsWith(`+${first.ref}`) ? first.ref : undefined;
  if (first.tag) {
    const parts = [first.tag, chart(first) && ` with chart ${first.artifact}`, commit && `, applied from commit ${commit}`];
    return parts.filter(Boolean).join("");
  }
  if (!vague(first)) return id;
  const commits = [...new Set(cells.map((c) => c.ref ?? ""))];
  if (first.basis === "manifests" && commits.length > 1) {
    return `Commits ${listed(commits)}. Nothing in the manifests is known to differ. The images aren’t known, so they can.`;
  }
  const name = first.basis === "manifests" ? `${first.artifact ? "Manifests" : "Commit"} ${id}` : `${id}${commit ? `, applied from commit ${commit}` : ""}`;
  return `${name}. Its images aren’t known${cells.length > 1 ? ", so they can differ" : ""}.`;
}

/** versionLabel for a version as the server names it: an image, a chart, a tag or a commit. */
export const nameLabel = (version: string) =>
  versionLabel(/[:/@]/.test(version) && !/^([^:/@]+@)?sha256:/.test(version) ? { artifact: version, ts: "" } : { tag: version, ts: "" });

/** The ref Where should trace for this cell (ref wins over artifact). */
export function whereRef(cell: Cell): string {
  return changeRef({ ref: cell.ref, artifact: artifactOf(cell) }) || cell.artifact || "";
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
  if (env === leader || (same(cells[env], cells[leader]) && !cells[env].clusters)) return false;
  return isStage(env) || Date.parse(cells[env].ts) < Date.parse(cells[leader].ts);
}

export function versionSegments(envs: string[], cells: Cells): Segment[] {
  const leader = leaderEnv(envs, cells);
  const segments: Segment[] = [];
  for (const env of envs) {
    const cell = cells[env];
    const last = segments[segments.length - 1];
    if (cell && last?.cells.length && !cell.clusters && !last.cells[0].clusters && last.cells.every((c) => same(c, cell))) {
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
  segments.forEach((s, i) => {
    const [cell] = s.cells;
    const onlyChart = [segments[i - 1], segments[i + 1]].some((next) => {
      const other = next?.cells[0];
      return cell?.tag && other?.tag && chart(cell) !== chart(other) && sameImage(image(cell), image(other));
    });
    if (onlyChart) s.chart = chart(cell);
  });
  return segments;
}

const matches = (segments: Segment[]) => segments.length <= 1 && !segments[0]?.cells.some((c) => c.clusters);

/** Whether a service looks the same everywhere without its images being known. */
export function isUnsure(envs: string[], row: { cells: Cells }): boolean {
  const segments = versionSegments(envs, row.cells);
  return envs.length > 1 && matches(segments) && segments.some((s) => s.cells.some(vague));
}

/** The services that differ, those behind in prod (or the last stage) first, and the rest. */
export function splitRows<R extends { cells: Cells }>(envs: string[], rows: R[]): { different: R[]; same: R[] } {
  const target = targetEnv(envs);
  const behind: R[] = [];
  const other: R[] = [];
  const same: R[] = [];
  for (const row of rows) {
    const segments = versionSegments(envs, row.cells);
    if (matches(segments)) same.push(row);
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
  if (!all.every(matches)) return "Diff";
  return rows.some((r) => isUnsure(envs, r)) ? "No service is known to differ" : "Every service matches";
}

/** "Promoting staging to prod ships 4 changes". */
export function pendingTitle(r: { from: string; to: string; services: { total: number; complete: boolean; back: boolean; with_migrations?: number }[]; same_manifests?: string[]; same_chart?: string[] }): string {
  const step = `Promoting ${r.from} to ${r.to}`;
  if (r.services.length === 0) return `${step} ships nothing ${r.same_manifests?.length || r.same_chart?.length ? "that wtc knows of" : "new"}`;
  const n = r.services.reduce((sum, s) => sum + s.total, 0);
  if (n === 0 && r.services.some((s) => !s.complete)) return `${step} ships changes that aren’t known`;
  const least = r.services.some((s) => !s.complete) ? "at least " : "";
  const having = r.services.reduce((sum, s) => sum + (s.with_migrations ?? 0), 0);
  const migrations = having === 0 ? "" : `, ${having} with ${having === 1 ? "a migration" : "migrations"}`;
  return `${step} ${r.services.every((s) => s.back) ? "undoes" : "ships"} ${least}${n} ${n === 1 ? "change" : "changes"}${migrations}`;
}

/** The database migrations of a change: "Migration 0042_orders". */
export function migrationLabel(names: string[]): string {
  return names.length === 1 ? `Migration ${names[0]}` : `${names.length} migrations, ${names[0]} to ${names[names.length - 1]}`;
}

/** Says that some changes may bring migrations without being marked, or "". */
export function unchecked(services: { files_unknown?: number }[]): string {
  const n = services.reduce((sum, s) => sum + (s.files_unknown ?? 0), 0);
  return n === 0 ? "" : `The files of ${n} ${n === 1 ? "change" : "changes"} aren’t known, so migrations in them aren’t marked.`;
}
