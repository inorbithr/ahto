// The Security posture lens's data (views/security.tsx; atlas/prd/0002-ahto-ui-code-browser.md, chunk 49):
// which files name dependencies and for which ecosystem, the people still changing a path (names only, never
// emails), and the folders' upkeep said in one line. Pure, so node --test proves it.
import { add, stepsBetween, UPKEEP_TEXT, type Bucket, type UpkeepState } from "./workbench-data.ts";

/** Files that name a project's dependencies, by file name, with the package ecosystem they belong to. Seen in
 *  the tree only; the versions come from ahto's dependency reader (SecurityService.ListDependencies). */
export const MANIFEST_ECOSYSTEM: Record<string, string> = {
  "go.mod": "Go modules",
  "go.sum": "Go modules",
  "package.json": "npm",
  "package-lock.json": "npm",
  "yarn.lock": "npm",
  "pnpm-lock.yaml": "npm",
  "Cargo.toml": "crates.io",
  "Cargo.lock": "crates.io",
  "requirements.txt": "PyPI",
  "pyproject.toml": "PyPI",
  "poetry.lock": "PyPI",
  Pipfile: "PyPI",
  "Pipfile.lock": "PyPI",
  Gemfile: "RubyGems",
  "Gemfile.lock": "RubyGems",
  "pom.xml": "Maven",
  "build.gradle": "Maven",
  "build.gradle.kts": "Maven",
  "composer.json": "Packagist",
  "composer.lock": "Packagist",
  "pubspec.yaml": "pub",
  "Package.swift": "SwiftPM",
  "mix.exs": "Hex",
};

const baseName = (path: string) => path.slice(path.lastIndexOf("/") + 1);
/** Fixtures and vendored copies: manifests there are not what the project itself depends on. */
const ASIDE = /(^|\/)(testdata|test\/fixtures|fixtures|__fixtures__|vendor|third_party|node_modules)\//;

export type Manifest = { path: string; lines: number };
export type Ecosystem = { name: string; files: Manifest[]; aside: number };

/** The manifests among `files`, by ecosystem: the most files first, and in each the shallowest paths first
 *  (the root's go.mod before a tool's). Fixtures and vendored copies come last and are counted in `aside`. */
export function ecosystems(files: readonly Manifest[]): Ecosystem[] {
  const by = new Map<string, Manifest[]>();
  for (const f of files) {
    const name = MANIFEST_ECOSYSTEM[baseName(f.path)];
    if (!name) continue;
    const list = by.get(name) ?? [];
    list.push(f);
    by.set(name, list);
  }
  const depth = (p: string) => p.split("/").length;
  return [...by].map(([name, list]) => {
    const sorted = [...list].sort(
      (a, b) => Number(ASIDE.test(a.path)) - Number(ASIDE.test(b.path)) || depth(a.path) - depth(b.path) || a.path.localeCompare(b.path),
    );
    return { name, files: sorted, aside: sorted.filter((f) => ASIDE.test(f.path)).length };
  }).sort((a, b) => b.files.length - b.aside - (a.files.length - a.aside) || a.name.localeCompare(b.name));
}

export type Person = { name: string; commits: number; last?: number };

/** The people who changed a path, merged by name: GetUpkeep counts one person once per email, and the page
 *  never shows emails, so two rows with the same name would read as a mistake. The most commits first, then
 *  the latest change. Blank names are left out. */
export function people(owners: readonly Person[]): Person[] {
  const by = new Map<string, Person>();
  for (const o of owners) {
    const name = o.name.trim();
    if (!name) continue;
    const key = name.toLowerCase();
    const was = by.get(key);
    if (!was) {
      by.set(key, { name, commits: o.commits, last: o.last });
      continue;
    }
    was.commits += o.commits;
    if (o.last !== undefined && (was.last === undefined || o.last > was.last)) was.last = o.last;
  }
  return [...by.values()].sort((a, b) => b.commits - a.commits || (b.last ?? 0) - (a.last ?? 0) || a.name.localeCompare(b.name));
}

/** How concentrated the changes are: the fewest people who made at least half of the commits (the bus
 *  factor; 0 with no commits), the commits in all, and the top person's share (0 to 1). `people` is already
 *  merged by name and sorted most commits first, as `people()` returns it. */
export function busFactor(list: readonly Person[]): { n: number; total: number; top: number } {
  const total = list.reduce((s, p) => s + p.commits, 0);
  if (!total) return { n: 0, total: 0, top: 0 };
  let n = 0;
  let sum = 0;
  while (sum * 2 < total) sum += list[n++].commits;
  return { n, total, top: list[0].commits / total };
}

/** The folders' change map: each folder's commits in each of the `span` months up to and including `now`'s
 *  month (oldest first), and the most commits in one cell. `folders` holds each folder's monthly buckets as
 *  StreamActivity gives them; months it has no bucket for count 0. */
export function changeMap(folders: readonly (readonly Bucket[])[], now: number, span = 24): { starts: number[]; rows: number[][]; max: number } {
  const first = add(now, "month", 1 - span);
  const starts = Array.from({ length: span }, (_, i) => add(first, "month", i));
  let max = 0;
  const rows = folders.map((buckets) => {
    const row = new Array<number>(span).fill(0);
    for (const b of buckets) {
      const i = stepsBetween(first, b.start, "month");
      if (i < 0 || i >= span || !(b.commits > 0)) continue;
      row[i] += b.commits;
      if (row[i] > max) max = row[i];
    }
    return row;
  });
  return { starts, rows, max };
}

/** A cell's shade, 0 (no commits) to 4, on a square-root scale so one busy month does not wash the rest out
 *  to the lowest step. */
export const heatLevel = (n: number, max: number): number => (n > 0 && max > 0 ? Math.max(1, Math.min(4, Math.ceil(4 * Math.sqrt(n / max)))) : 0);

const ORDER: UpkeepState[] =["unmaintained", "slowing", "active", "unknown"];

/** The folders' upkeep in one line: "All 11 folders are not maintained" when they agree, else the count of
 *  each, the worst first. Folders with no history are "no history yet". */
export function foldersLine(states: readonly UpkeepState[]): string {
  if (!states.length) return "";
  const n = new Map<UpkeepState, number>();
  for (const s of states) n.set(s, (n.get(s) ?? 0) + 1);
  if (n.size === 1) {
    const s = states[0];
    const what = s === "unknown" ? "have no history yet" : `are ${UPKEEP_TEXT[s].toLowerCase()}`;
    return states.length === 1 ? `The one folder ${what.replace(/^are/, "is").replace(/^have/, "has")}` : `All ${states.length} folders ${what}`;
  }
  return ORDER.filter((s) => n.has(s))
    .map((s) => `${n.get(s)} ${UPKEEP_TEXT[s].toLowerCase()}`)
    .join(" · ");
}
