// The lake as Home and Repositories show it (atlas/prd/0002-ahto-ui-code-browser.md, the lake pages build):
// each repository read once at its default branch (its commits per month, the people in its history, its
// files and its latest commits), and the lake's totals, hot spots, people and latest changes added up from
// those. Written for ahto on 2026-11-24. Every number is the lake's own; nothing is estimated.
import { timestampMs } from "@bufbuild/protobuf/wkt";
import { commitOf, fileRows, getActivity, listAuthors, listHistory, unserved, type Repository } from "./source.ts";
import { fillMonths, type FileStat, type Month } from "./workbench-data.ts";

export type Person = { name: string; email: string; commits: number; first?: number; last?: number };
export type Latest = { repo: string; commit: string; author: string; time: number; subject: string };

/** One repository of the lake, at its default branch. `error` when it could not be read; `people` is null
 *  while the lake does not serve ListAuthors. */
export type RepoLake = {
  repo: string;
  branch: string;
  format: string;
  commit: string;
  months: Month[];
  people: Person[] | null;
  files: FileStat[];
  filesTotal: number;
  /** More files exist than `files` holds (ListFileStats answers at most 1000), so sizes are a floor. */
  cut?: boolean;
  latest: Latest[];
  error?: string;
};

const LATEST = 8;

/** Reads one repository: HEAD, then its months, people, files and latest commits together. */
export async function loadRepoLake(r: Repository, now = Date.now()): Promise<RepoLake> {
  const base = { repo: r.name, branch: r.defaultBranch, format: r.objectFormat };
  try {
    const commit = await commitOf(r.name, "HEAD");
    const [activity, authors, files, history] = await Promise.all([
      getActivity(r.name, commit, "", "month"),
      listAuthors(r.name, commit).catch((e: unknown) => (unserved(e) ? null : Promise.reject(e))),
      fileRows(r.name, commit),
      listHistory(r.name, commit, "", "", LATEST),
    ]);
    return {
      ...base,
      commit,
      months: fillMonths(
        activity.map((b) => ({ start: b.start ? timestampMs(b.start) : 0, commits: Number(b.commits), authors: Number(b.authors) })),
        now,
      ),
      people: authors
        ? authors.authors.map((o) => ({
            name: o.name,
            email: o.email,
            commits: Number(o.commits),
            first: o.firstTime ? timestampMs(o.firstTime) : undefined,
            last: o.lastTime ? timestampMs(o.lastTime) : undefined,
          }))
        : null,
      files: files.files,
      filesTotal: files.total,
      cut: files.cut,
      latest: history.commits.map((c) => ({
        repo: r.name,
        commit: c.commit,
        author: c.author,
        time: c.authorTime ? timestampMs(c.authorTime) : 0,
        subject: c.subject,
      })),
    };
  } catch (e) {
    return { ...base, commit: "", months: [], people: null, files: [], filesTotal: 0, latest: [], error: e instanceof Error ? e.message : String(e) };
  }
}

export const commitsIn = (months: { commits: number }[]) => months.reduce((n, m) => n + m.commits, 0);
export const sizeOf = (files: FileStat[]) => files.reduce((n, f) => n + f.size, 0);

/** The folders that hold `files`, every level counted once. */
export function foldersOf(files: { path: string }[]): number {
  const seen = new Set<string>();
  for (const f of files) {
    const parts = f.path.split("/");
    for (let i = 1; i < parts.length; i++) seen.add(parts.slice(0, i).join("/"));
  }
  return seen.size;
}

/** The month with the most commits, the earliest of equals. */
export function busiest(months: Month[]): Month | undefined {
  return months.reduce<Month | undefined>((b, m) => (m.commits > (b?.commits ?? 0) ? m : b), undefined);
}

/** Everyone across the repositories, one person per email (or name when there is none), most commits first.
 *  Null when no repository has its people. */
export function peopleOf(repos: RepoLake[]): Person[] | null {
  if (!repos.some((r) => r.people)) return null;
  const by = new Map<string, Person>();
  for (const p of repos.flatMap((r) => r.people ?? [])) {
    const key = (p.email || p.name).toLowerCase();
    const had = by.get(key);
    if (!had) {
      by.set(key, { ...p });
      continue;
    }
    had.commits += p.commits;
    had.first = Math.min(had.first ?? Infinity, p.first ?? Infinity);
    had.last = Math.max(had.last ?? -Infinity, p.last ?? -Infinity);
    if (!Number.isFinite(had.first)) had.first = undefined;
    if (!Number.isFinite(had.last)) had.last = undefined;
  }
  return [...by.values()].sort((a, b) => b.commits - a.commits || a.name.localeCompare(b.name));
}

/** The latest commits across the repositories, newest first. */
export const latestOf = (repos: RepoLake[], n = LATEST): Latest[] =>
  repos
    .flatMap((r) => r.latest)
    .sort((a, b) => b.time - a.time)
    .slice(0, n);

export type HotSpot = { repo: string; path: string; commits: number; authors: number; last?: number };

/** The files changed most often across the repositories (ListFileStats' counts), most first. */
export const hotSpotsOf = (repos: RepoLake[], n = 6): HotSpot[] =>
  repos
    .flatMap((r) => r.files.filter((f) => (f.commits ?? 0) > 0).map((f) => ({ repo: r.repo, path: f.path, commits: f.commits!, authors: f.authors ?? 0, last: f.last })))
    .sort((a, b) => b.commits - a.commits || (b.last ?? 0) - (a.last ?? 0) || a.path.localeCompare(b.path))
    .slice(0, n);

/** When a repository (or the lake) began and last changed, from its people, else from its months. */
export function spanOf(repos: RepoLake[]): { first?: number; last?: number; lastBy?: string } {
  const people = repos.flatMap((r) => r.people ?? []);
  const firsts = people.map((p) => p.first).filter((t): t is number => t !== undefined);
  const months = repos.flatMap((r) => r.months.filter((m) => m.commits > 0));
  const newest = latestOf(repos, 1)[0];
  const first = firsts.length ? Math.min(...firsts) : months.length ? Math.min(...months.map((m) => m.start)) : undefined;
  return { first, last: newest?.time || undefined, lastBy: newest?.author };
}

export type LakeTotals = {
  repos: number;
  changes: number;
  people: number | null;
  files: number;
  size: number;
  first?: number;
  last?: number;
  lastBy?: string;
};

/** The lake's totals. `people` counts each person once across the repositories. */
export function totalsOf(repos: RepoLake[]): LakeTotals {
  return {
    repos: repos.length,
    changes: repos.reduce((n, r) => n + commitsIn(r.months), 0),
    people: peopleOf(repos)?.length ?? null,
    files: repos.reduce((n, r) => n + r.filesTotal, 0),
    size: repos.reduce((n, r) => n + sizeOf(r.files), 0),
    ...spanOf(repos),
  };
}

/** Where a repository comes from, as the design writes it: its host, or "this Mac" for a folder. */
export const hostOf = (repo: string) => (/^[\w.-]+\.[a-z]{2,}\//i.test(repo) ? repo.split("/")[0] : "this Mac");
