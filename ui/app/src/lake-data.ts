// The lake as Home and Repositories show it (atlas/prd/0002-ahto-ui-code-browser.md, the lake pages build):
// each repository read once at its default branch (its commits per month, the people in its history, its
// files and its latest commits), and the lake's totals, hot spots, people and latest changes added up from
// those. Written for ahto on 2026-11-24. Every number is the lake's own; nothing is estimated.
import { timestampMs } from "@bufbuild/protobuf/wkt";
import {
  commitOf,
  getActivity,
  getFileSummary,
  landedMs,
  listAuthors,
  listHistory,
  unserved,
  type AuthorsAnswer,
  type Repository,
} from "./source.ts";
import { perFrame } from "./frame.ts";
import { dayText, plausibleMs, plural } from "./format.ts";
import { syncOf, type RepoSync } from "./sync.ts";
import type { QuestionContext } from "./search.ts";
import { fillMonths, wholeMonths, type FileStat, type Month } from "./workbench-data.ts";
import { jsonTimestampMs, readError } from "./api.ts";

/** A forge account the engine matched to an author (GitHub or GitLab), when it found one. */
export type Profile = { forge: string; login: string; url: string; bot?: boolean };
export type Person = {
  name: string;
  email: string;
  commits: number;
  first?: number;
  last?: number;
  profile?: Profile;
  /** Every name git recorded for this person, the shown one first, when `mergePeople` joined more than one. */
  names?: string[];
  /** The repository this person commits to most, when they come from several (`peopleOf`). */
  repo?: string;
};
export type Latest = {
  repo: string;
  commit: string;
  author: string;
  time: number;
  subject: string;
};

/** One repository of the lake, at its default branch. `error` when it could not be read; `people` is null
 *  while the lake does not serve ListAuthors, else the PEOPLE_SHOWN with the most commits (a page, not all of
 *  them): `peopleTotal` counts every author entry (one per email) and `peopleActive` those with a commit in
 *  the last ACTIVE_DAYS, both as the gateway counted them. */
export type RepoLake = {
  repo: string;
  branch: string;
  format: string;
  commit: string;
  months: Month[];
  people: Person[] | null;
  peopleTotal?: number;
  peopleActive?: number;
  /** Its files, their bytes and lines, and the folders that hold them, as GetFileSummary added them up. */
  filesTotal: number;
  bytes: number;
  lines: number;
  folders: number;
  /** The files changed most, most first (GetFileSummary's `top`). */
  top: FileStat[];
  latest: Latest[];
  error?: string;
  /** The gateway does not serve a read the page needs (it is older than the page): nothing is wrong with the
   *  repository, ahto needs its latest build. */
  outdated?: boolean;
  /** Its sync schedule, last and next sync and running job, as ListRepositories gave them. */
  sync?: RepoSync;
};

const LATEST = 8;
/** The files changed most kept per repository: Home shows the lake's top five, so ten each is enough. */
const TOP = 10;
/** The people read for each repository: the top of the list. The rest are only counted (`peopleTotal`). */
export const PEOPLE_SHOWN = 8;
/** "Active" is a commit in this many days. */
export const ACTIVE_DAYS = 90;

/** How many repositories the lake reads at once. Home starts its reads together; a big lake meant dozens of cold
 *  reads at the gateway side by side (issue #1260: 44 requests, each about 10 s on a cold server), and the search
 *  card, which needs none of them, shared the gateway with them. Three at a time keeps the gateway's cold reads
 *  few and still fills the page as fast as the gateway can read. */
export const REPOS_AT_ONCE = 3;

/** `f` over `items`, at most `limit` running at once, results in the order of `items`. The one concurrency cap of
 *  the app (a failure of `f` rejects the whole, as Promise.all does). */
export async function mapLimit<T, R>(items: readonly T[], limit: number, f: (item: T, i: number) => Promise<R>): Promise<R[]> {
  const out = new Array<R>(items.length);
  let next = 0;
  const worker = async () => {
    while (next < items.length) {
      const i = next++;
      out[i] = await f(items[i], i);
    }
  };
  await Promise.all(Array.from({ length: Math.max(1, Math.min(limit, items.length)) }, worker));
  return out;
}

/** What Home shows: "failed" when the lake could not be listed; "loading" until ListRepositories answers;
 *  "early" once it has answered with repositories and their reads are still running (the search card, which
 *  needs only the list, shows now); "board" when every read is done; "welcome" for an empty lake. `listed` is
 *  the number of repositories ListRepositories gave, null before it answered; `read` is how many the whole
 *  lake load gave, null while it runs. */
export type HomeGate = "failed" | "loading" | "early" | "board" | "welcome";
export function homeGate(s: { failed: boolean; listed: number | null; read: number | null }): HomeGate {
  if (s.failed) return "failed";
  if (s.read !== null) return s.read ? "board" : "welcome";
  return s.listed ? "early" : "loading";
}

/** The repositories as ListRepositories named them, before any of their reads: what the search card needs
 *  (the names to point a question at). Every number is empty; `repos` of `homeGate` "early" only. */
export function listedLake(rs: readonly { repo: string; branch: string }[]): RepoLake[] {
  return rs.map((r) => ({ repo: r.repo, branch: r.branch, format: "", commit: "", months: [], people: null, filesTotal: 0, bytes: 0, lines: 0, folders: 0, top: [], latest: [] }));
}

/** ListAuthors' answer as people, read from the JSON as it came (`AuthorsAnswer`). */
export const peopleFrom = (r: AuthorsAnswer): Person[] =>
  (r.authors ?? []).map((o) => {
    const t = o.firstTime ? jsonTimestampMs(o.firstTime) : undefined;
    const u = o.lastTime ? jsonTimestampMs(o.lastTime) : undefined;
    const p = o.profile;
    return {
      name: o.name ?? "",
      email: o.email ?? "",
      commits: Number(o.commits ?? 0),
      first: plausibleMs(t),
      last: plausibleMs(u),
      profile: p?.login ? { forge: p.forge ?? "", login: p.login, url: p.url ?? "", bot: p.bot ?? false } : undefined,
    };
  });

/** ListAuthors' answer as merged people, worked out once per answer. The answer itself is kept by its address
 *  (source.ts `plain`), so the Overview's three windows, its inspector and the search each ask for the same object
 *  and share the merge: with thousands of authors it is the costly part of reading them (study 0073, PR 12). The
 *  result is shared: read it, do not change it. */
const merged = new WeakMap<AuthorsAnswer, Person[]>();
export function mergedAuthors(a: AuthorsAnswer): Person[] {
  let p = merged.get(a);
  if (!p) merged.set(a, (p = mergePeople(peopleFrom(a))));
  return p;
}

/** A repository's people as two small calls: the top PEOPLE_SHOWN with the total, and the total of those active
 *  (one author asked for, only `total` read). Null when the lake does not serve ListAuthors. The window starts
 *  at a day's start so a second visit the same day is the same address, and kept. */
async function readPeople(repo: string, commit: string, now: number) {
  const day = 86_400_000;
  const since = Math.floor((now - ACTIVE_DAYS * day) / day) * day;
  try {
    const [page, active] = await Promise.all([
      listAuthors(repo, commit, "", undefined, undefined, PEOPLE_SHOWN),
      listAuthors(repo, commit, "", since, undefined, 1),
    ]);
    return { page, active };
  } catch (e) {
    return unserved(e) ? null : Promise.reject(e);
  }
}

/** Reads one repository: HEAD, then its months, people, files summary and latest commits together. `load` follows each read. */
export async function loadRepoLake(
  r: Repository,
  now = Date.now(),
  load?: LakeLoad,
): Promise<RepoLake> {
  const base = {
    repo: r.name,
    branch: r.defaultBranch,
    format: r.objectFormat,
    sync: syncOf(r),
  };
  const step = <T>(s: Step, p: () => Promise<T>) =>
    load ? load.step(r.name, s, p) : p();
  try {
    const commit = await step("head", () => commitOf(r.name, "HEAD"));
    const [activity, authors, files, history] = await Promise.all([
      step("months", () => getActivity(r.name, commit, "", "month")),
      step("people", () => readPeople(r.name, commit, now)),
      step("files", () => getFileSummary(r.name, commit, "", TOP)),
      step("latest", () => listHistory(r.name, commit, "", "", LATEST)),
    ]);
    return {
      ...base,
      commit,
      months: fillMonths(
        activity.map((b) => ({
          start: b.start ? timestampMs(b.start) : 0,
          commits: Number(b.commits),
          authors: Number(b.authors),
        })),
        now,
      ),
      people: authors ? peopleFrom(authors.page) : null,
      ...(authors ? { peopleTotal: Number(authors.page.total ?? 0), peopleActive: Number(authors.active.total ?? 0) } : {}),
      filesTotal: Number(files.files),
      bytes: Number(files.bytes),
      lines: Number(files.lines),
      folders: Number(files.folders),
      top: files.top.map((f) => ({
        path: f.path,
        size: Number(f.size ?? 0n),
        lines: Number(f.lines ?? 0n),
        language: f.language,
        commits: Number(f.commits),
        authors: Number(f.authors),
        last: f.lastTime ? timestampMs(f.lastTime) : undefined,
        ...(f.role ? { role: f.role } : {}),
      })),
      latest: history.commits.map((c) => ({
        repo: r.name,
        commit: c.commit,
        author: c.author,
        time: landedMs(c), // when it landed: the lake's latest changes are sorted by it across repositories
        subject: c.subject,
      })),
    };
  } catch (e) {
    return {
      ...base,
      commit: "",
      months: [],
      people: null,
      filesTotal: 0,
      bytes: 0,
      lines: 0,
      folders: 0,
      top: [],
      latest: [],
      error: readError(e),
      ...(unserved(e) ? { outdated: true } : {}),
    };
  }
}

// ── The lake as it loads ────────────────────────────────────────────────────

/** The reads of one repository, in the order the preloader shows them. */
export const STEPS = ["head", "months", "people", "files", "latest"] as const;
export type Step = (typeof STEPS)[number];
/** One read: when it started and ended (ms), and whether it failed. */
export type StepLoad = { start?: number; end?: number; failed?: boolean };
/** One repository as it loads; `took` is how long it took the last time it loaded whole. `done` is what it holds. */
export type RepoLoad = {
  repo: string;
  branch: string;
  start: number;
  end?: number;
  took?: number;
  steps: Record<Step, StepLoad>;
  done?: {
    changes: number;
    people: number | null;
    files: number;
    error?: string;
  };
};
/** The whole load: started, the repositories listed (at `listed`), and each repository's reads. */
export type LakeLoadView = {
  start: number;
  listed?: number;
  end?: number;
  error?: string;
  took?: number;
  repos: RepoLoad[];
};

/** Follows a lake load read by read, for the preloader: an external store (subscribe and a snapshot that
 *  changes only when something happened). `took` is what each repository took the last time, keyed by name, and
 *  "*" for the whole lake; `clock` is for tests. */
export class LakeLoad {
  private view: LakeLoadView;
  private subs = new Set<() => void>();
  private took: Record<string, number>;
  private clock: () => number;
  constructor(
    took: Record<string, number> = {},
    clock: () => number = Date.now,
  ) {
    this.took = took;
    this.clock = clock;
    this.view = { start: clock(), took: took["*"], repos: [] };
  }
  subscribe = (f: () => void) => (
    this.subs.add(f),
    () => void this.subs.delete(f)
  );
  snapshot = () => this.view;
  private tell = perFrame<void>(() => {
    for (const f of this.subs) f();
  });
  /** The snapshot changes at once; subscribers hear of it at most once per animation frame (a timer where there
   *  is none), so a burst of reads is one render and the last change is always the one delivered. */
  private set(change: (v: LakeLoadView) => LakeLoadView) {
    this.view = change(this.view);
    this.tell.push();
  }
  private repo(name: string, change: (r: RepoLoad) => RepoLoad) {
    this.set((v) => ({
      ...v,
      repos: v.repos.map((r) => (r.repo === name ? change(r) : r)),
    }));
  }
  /** ListRepositories answered. */
  listed(rs: { name: string; defaultBranch: string }[]) {
    const now = this.clock();
    const steps = Object.fromEntries(STEPS.map((s) => [s, {}])) as Record<
      Step,
      StepLoad
    >;
    this.set((v) => ({
      ...v,
      listed: now,
      repos: rs.map((r) => ({
        repo: r.name,
        branch: r.defaultBranch,
        start: now,
        took: this.took[r.name],
        steps,
      })),
    }));
  }
  /** Runs one read of a repository, noting when it starts and ends. */
  step<T>(repo: string, s: Step, read: () => Promise<T>): Promise<T> {
    const at = (p: Partial<StepLoad>) =>
      this.repo(repo, (r) => ({
        ...r,
        steps: { ...r.steps, [s]: { ...r.steps[s], ...p } },
      }));
    at({ start: this.clock() });
    return read().then(
      (x) => (at({ end: this.clock() }), x),
      (e: unknown) => (
        at({ end: this.clock(), failed: true }),
        Promise.reject(e)
      ),
    );
  }
  /** One repository is read whole (or failed). Gives how long it took, to remember. */
  finish(x: RepoLake): number {
    const end = this.clock();
    let took = 0;
    this.repo(x.repo, (r) => {
      took = end - r.start;
      return {
        ...r,
        end,
        done: {
          changes: commitsIn(x.months),
          people: peopleTotalOf(x),
          files: x.filesTotal,
          error: x.error,
        },
      };
    });
    return took;
  }
  /** The whole lake is read (or ListRepositories failed). Gives how long it took. */
  end(error?: string): number {
    const end = this.clock();
    this.set((v) => ({ ...v, end, error }));
    return end - this.view.start;
  }
}

/** How far a repository's load is: its reads done, 0 to 1. */
export function repoDone(r: RepoLoad): number {
  if (r.end !== undefined) return 1;
  return (
    STEPS.filter((s) => r.steps[s].end !== undefined).length / STEPS.length
  );
}

/** The ms left before the lake is read, from what was measured: what each repository took the last time it loaded
 *  in this browser. Null when some repository has no last time, or has already taken longer: the preloader says it
 *  is measuring rather than guess. */
export function timeLeft(v: LakeLoadView, now: number): number | null {
  if (v.end !== undefined) return 0;
  if (v.listed === undefined)
    return v.took !== undefined && now - v.start < v.took
      ? v.took - (now - v.start)
      : null;
  let most = 0;
  for (const r of v.repos) {
    if (r.end !== undefined) continue;
    if (r.took === undefined || now - r.start >= r.took) return null;
    most = Math.max(most, r.took - (now - r.start));
  }
  return most;
}

/** What went wrong reading a repository, in words for its card: an older gateway is a warning with what to do,
 *  anything else is the server's own line. Null when it was read. */
export type RepoTrouble = { tone: "warn" | "bad"; title: string; text: string };
export function troubleOf(
  r: Pick<RepoLake, "error" | "outdated"> & { unread?: boolean },
): RepoTrouble | null {
  if (!r.error) return null;
  if (r.unread) return { tone: "warn", title: "Not read yet", text: r.error };
  if (r.outdated)
    return {
      tone: "warn",
      title: "Needs a newer ahto",
      text: "This ahto is older than the page and does not serve every read it needs yet. Restart ahto on its latest build and the numbers come back; the repository itself is fine.",
    };
  return { tone: "bad", title: "Could not be read", text: r.error };
}

export const commitsIn = (months: { commits: number }[]) =>
  months.reduce((n, m) => n + m.commits, 0);

/** The month with the most commits, the earliest of equals. */
export function busiest(months: Month[]): Month | undefined {
  return months.reduce<Month | undefined>(
    (b, m) => (m.commits > (b?.commits ?? 0) ? m : b),
    undefined,
  );
}

/** How many author entries a repository has: the gateway's total, else the list it read. Null without people. */
export const peopleTotalOf = (r: RepoLake): number | null => (r.people ? (r.peopleTotal ?? r.people.length) : null);

/** A count of people over the lake and whether it is exact. Exact when every repository's list is whole (then
 *  each person is counted once, merged by `peopleOf`) or one repository holds them all. Else it adds the
 *  repositories' totals, so someone in two repositories is counted in both: say "author entries". */
export type PeopleCount = { n: number; exact: boolean };

function countPeople(repos: RepoLake[], per: (r: RepoLake) => number, merged: (all: Person[]) => number): PeopleCount | null {
  const read = repos.filter((r) => r.people);
  if (!read.length) return null;
  if (read.every((r) => peopleTotalOf(r) === r.people!.length)) return { n: merged(peopleOf(repos) ?? []), exact: true };
  return { n: read.reduce((sum, r) => sum + per(r), 0), exact: read.length === 1 };
}

/** Everyone in the lake: see `PeopleCount`. */
export const peopleCount = (repos: RepoLake[]): PeopleCount | null =>
  countPeople(repos, (r) => peopleTotalOf(r) ?? 0, (all) => all.length);

/** Everyone with a commit in the last ACTIVE_DAYS: see `PeopleCount`. */
export function activeCount(repos: RepoLake[], now = Date.now()): PeopleCount | null {
  const since = now - ACTIVE_DAYS * 86_400_000;
  return countPeople(
    repos,
    (r) => r.peopleActive ?? (r.people ?? []).filter((p) => (p.last ?? 0) > since).length,
    (all) => all.filter((p) => (p.last ?? 0) > since).length,
  );
}

/** A people count in words: "12 people", or "40 author entries" when it adds repositories up. */
export const peopleText = (c: PeopleCount): string => (c.exact ? plural(c.n, "person", "people") : plural(c.n, "author entry", "author entries"));

/** Everyone across the repositories, most commits first. Null when no repository has its people. */
export function peopleOf(repos: RepoLake[]): Person[] | null {
  if (!repos.some((r) => r.people)) return null;
  // Biggest rows first, so each merged person keeps the repository (and the name) they commit to most.
  return mergePeople(
    repos.flatMap((r) => (r.people ?? []).map((p) => ({ ...p, repo: r.repo }))).sort((a, b) => b.commits - a.commits),
  );
}

/** A name as `mergePeople` compares it: without accents, case or repeated spaces, so "Ann Lée" is "ann lee". */
export const nameKey = (name: string) =>
  name.normalize("NFKD").replace(/\p{M}/gu, "").replace(/\s+/g, " ").trim().toLowerCase();

/** One person per email and per name, most commits first. One email is one person; and since the UI shows people
 *  by name only (never an email) and the lake's questions ask by author_name, one name with two emails is one
 *  row too, not two that look the same. Names are compared by `nameKey`, so a name typed once with an accent and
 *  once without is one person. The first name seen is the one shown, every name joined is kept in `names` (the
 *  lake's questions about the person ask for all of them), and the first forge profile seen is kept. A blank name
 *  joins nobody: authors git recorded with no name stay apart (on the public demo they have no email either, so
 *  nothing says they are one person). */
export function mergePeople(people: Person[]): Person[] {
  const groups: Person[] = [];
  const byEmail = new Map<string, Person>();
  const byName = new Map<string, Person>();
  const add = (into: Person, p: Person) => {
    into.commits += p.commits;
    into.first = Math.min(into.first ?? Infinity, p.first ?? Infinity);
    into.last = Math.max(into.last ?? -Infinity, p.last ?? -Infinity);
    if (!Number.isFinite(into.first)) into.first = undefined;
    if (!Number.isFinite(into.last)) into.last = undefined;
    into.profile ??= p.profile;
    const names = [...(into.names ?? [into.name]), ...(p.names ?? [p.name])].filter((n) => n.trim());
    if (new Set(names).size > 1) into.names = [...new Set(names)];
  };
  for (const p of people) {
    const email = p.email.trim().toLowerCase();
    const name = nameKey(p.name);
    const one = (email && byEmail.get(email)) || (name ? byName.get(name) : undefined);
    let into: Person;
    if (!one) {
      into = { ...p };
      groups.push(into);
    } else {
      into = one;
      add(into, p);
      // This row joins two people seen apart (one by its email, one by its name): fold the second into the first.
      const two = [
        email ? byEmail.get(email) : undefined,
        name ? byName.get(name) : undefined,
      ].find((x) => x && x !== one);
      if (two) {
        add(into, two);
        groups.splice(groups.indexOf(two), 1);
        for (const m of [byEmail, byName])
          for (const [k, v] of m) if (v === two) m.set(k, into);
      }
    }
    if (email) byEmail.set(email, into);
    if (name) byName.set(name, into);
  }
  return groups.sort(
    (a, b) => b.commits - a.commits || a.name.localeCompare(b.name),
  );
}

/** The latest commits across the repositories, newest first. */
export const latestOf = (repos: RepoLake[], n = LATEST): Latest[] =>
  repos
    .flatMap((r) => r.latest)
    .sort((a, b) => b.time - a.time)
    .slice(0, n);

export type HotSpot = {
  repo: string;
  path: string;
  commits: number;
  authors: number;
  last?: number;
};

/** The files changed most often across the repositories (each one's GetFileSummary top), most first. */
export const hotSpotsOf = (repos: RepoLake[], n = 6): HotSpot[] =>
  repos
    .flatMap((r) =>
      r.top
        .filter((f) => (f.commits ?? 0) > 0)
        .map((f) => ({
          repo: r.repo,
          path: f.path,
          commits: f.commits!,
          authors: f.authors ?? 0,
          last: f.last,
        })),
    )
    .sort(
      (a, b) =>
        b.commits - a.commits ||
        (b.last ?? 0) - (a.last ?? 0) ||
        a.path.localeCompare(b.path),
    )
    .slice(0, n);

/** When a repository (or the lake) began and last changed, from its people, else from its months. */
export function spanOf(repos: RepoLake[]): {
  first?: number;
  last?: number;
  lastBy?: string;
} {
  const people = repos.flatMap((r) => r.people ?? []);
  const firsts = people
    .map((p) => plausibleMs(p.first))
    .filter((t): t is number => t !== undefined);
  const months = repos.flatMap((r) => r.months.filter((m) => m.commits > 0 && plausibleMs(m.start) !== undefined));
  const newest = latestOf(repos, 1)[0];
  const first = firsts.length
    ? Math.min(...firsts)
    : months.length
      ? Math.min(...months.map((m) => m.start))
      : undefined;
  return { first, last: plausibleMs(newest?.time), lastBy: newest?.author };
}

export type LakeTotals = {
  repos: number;
  changes: number;
  people: PeopleCount | null;
  files: number;
  size: number;
  first?: number;
  last?: number;
  lastBy?: string;
};

/** The lake's totals. `people` counts each person once across the repositories when it can (`PeopleCount`). */
export function totalsOf(repos: RepoLake[]): LakeTotals {
  return {
    repos: repos.length,
    changes: repos.reduce((n, r) => n + commitsIn(r.months), 0),
    people: peopleCount(repos),
    files: repos.reduce((n, r) => n + r.filesTotal, 0),
    size: repos.reduce((n, r) => n + r.bytes, 0),
    ...spanOf(repos),
  };
}

/** Home's one line over the lake: its repositories, changes, people, the day it began and its last change. The
 *  "since" and "last change" parts are left out when the lake does not know the day. */
export function lakeLine(t: LakeTotals): string {
  return [
    plural(t.repos, "repository", "repositories"),
    `${plural(t.changes, "change")}${t.people ? ` by ${peopleText(t.people)}` : ""}${t.first ? ` since ${dayText(t.first)}` : ""}`,
    t.last ? `last change ${dayText(t.last)}${t.lastBy ? ` by ${t.lastBy}` : ""}` : "",
  ]
    .filter(Boolean)
    .join(" · ");
}

/** Commits per month across the lake: every month from the first with a commit to `until`'s month, 0 where
 *  none landed, so a chart's last point is this month (Home's commit tile and panel). */
export function lakeMonths(repos: RepoLake[], until = Date.now()): { start: number; value: number }[] {
  const key = (ms: number) => {
    const d = new Date(ms);
    return Date.UTC(d.getUTCFullYear(), d.getUTCMonth(), 1);
  };
  const by = new Map<number, number>();
  for (const r of repos) for (const m of r.months) if (m.start > 0 && m.commits > 0) by.set(key(m.start), (by.get(key(m.start)) ?? 0) + m.commits);
  if (!by.size) return [];
  const first = new Date(Math.min(...by.keys()));
  const end = key(Math.max(until, ...by.keys()));
  const out: { start: number; value: number }[] = [];
  for (let i = 0; ; i++) {
    const start = Date.UTC(first.getUTCFullYear(), first.getUTCMonth() + i, 1);
    if (start > end) break;
    out.push({ start, value: by.get(start) ?? 0 });
  }
  return out;
}

/** Where a repository comes from, as the design writes it: its host, or "this Mac" for a folder. */
export const hostOf = (repo: string) =>
  /^[\w.-]+\.[a-z]{2,}\//i.test(repo) ? repo.split("/")[0] : "this Mac";


/** A RepoLine's `monthly` counts as points for Trend: each month's UTC start from `firstMonth` ("2023-12")
 *  on. An unreadable first month gives no points. */
export function monthPoints(firstMonth: string, monthly: readonly number[]): { start: number; value: number }[] {
  const m = /^(\d{4})-(\d{2})$/.exec(firstMonth);
  if (!m) return [];
  const y = Number(m[1]);
  const mo = Number(m[2]) - 1;
  return monthly.map((value, i) => ({ start: Date.UTC(y, mo + i, 1), value }));
}
/** One row of the Repositories board, from ListRepositories with `stats` (ADR 0004): one paged call for a
 *  page of rows instead of five reads per repository. `error` and `outdated` mean what they mean on
 *  RepoLake; a lake older than the board sends no stats, which reads as "Needs a newer ahto". */
export type RepoLine = {
  repo: string;
  branch: string;
  /** The head of the default branch; "" before the first crawl. */
  commit: string;
  /** First-parent commits per month, the last 36, oldest first, ending this month (drawn by monthlyLine). */
  monthly: number[];
  /** The month of `monthly[0]`, "2023-12". */
  firstMonth: string;
  changes: number;
  people: number;
  /** The three people with the most commits, by name (never an email). */
  topPeople: string[];
  files: number;
  bytes: number;
  last?: { time: number; author: string };
  /** Why the last sync failed; "" when it did not. */
  syncError: string;
  sync: RepoSync;
  error?: string;
  outdated?: boolean;
  /** No snapshot yet: its first sync has not finished, or failed (`error` says which). */
  unread?: boolean;
};

/** A row's sparkline as Trend points (monthPoints) without the month still running at `now` (wholeMonths), so
 *  the line does not dive on the first days of a month. A repository younger than two whole months keeps it,
 *  `partial` (Trend draws that last step dashed). Without `firstMonth` the months cannot be placed: no points. */
export function monthlyLine(monthly: readonly number[], firstMonth: string, now: number): { points: { start: number; value: number }[]; partial: boolean } {
  const line = wholeMonths(monthPoints(firstMonth, monthly), now);
  return { points: line.months, partial: line.partial };
}

/** A repository card's months: the last 36 whole ones, or the running one `partial` as in monthlyLine. */
export function cardMonths(r: RepoLake, now: number) {
  const line = wholeMonths(r.months, now);
  return { months: line.months.slice(-36), partial: line.partial };
}

export function repoLineOf(r: Repository): RepoLine {
  const base = { repo: r.name, branch: r.defaultBranch, sync: syncOf(r) };
  const s = r.stats;
  if (!s)
    return {
      ...base,
      commit: "",
      monthly: [],
      firstMonth: "",
      changes: 0,
      people: 0,
      topPeople: [],
      files: 0,
      bytes: 0,
      syncError: "",
      error: "ListRepositories sent no stats",
      outdated: true,
    };
  return {
    ...base,
    commit: s.headCommit,
    monthly: s.monthlyCommits.map(Number),
    firstMonth: s.firstMonth,
    changes: Number(s.changes),
    people: Number(s.people),
    topPeople: s.topPeople,
    files: Number(s.files),
    bytes: Number(s.bytes),
    ...(s.lastChangeTime ? { last: { time: timestampMs(s.lastChangeTime), author: s.lastChangeAuthor } } : {}),
    syncError: s.lastError,
    ...(s.headCommit
      ? {}
      : {
          error: s.lastError
            ? `Its first sync failed: ${s.lastError}`
            : "The lake holds no snapshot of it yet: its first sync has not finished.",
          unread: true,
        }),
  };
}

/** The questions' context and the repository Query opens at, from the lake: the repository changed last, the
 *  year of its last change and its busiest file. */
export function lakeContext(lake: RepoLake[]): { at: string; ctx: QuestionContext } {
  const last = latestOf(lake, 1)[0];
  const hot = hotSpotsOf(lake, 1)[0];
  return {
    at: last?.repo ?? lake[0]?.repo ?? "",
    ctx: { year: new Date(last?.time || Date.now()).getUTCFullYear(), hot: hot ? { repo: hot.repo, path: hot.path } : undefined },
  };
}
