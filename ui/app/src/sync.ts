// Keeping repositories in the lake, in words: the sync intervals the server takes, a job's state and stage,
// what a crawl wrote, and a repository's sync times (proto/ahto/source/v1/source.proto, commit e5fb68b).
// The calls themselves are in source.ts. Written for ahto on 2026-11-24 (atlas/prd/0002, chunk 20).
import { timestampMs } from "@bufbuild/protobuf/wkt";
import { ApiError, errorReason, refusalReason, serverText } from "./api.ts";
import type { AddRequest, Repository, SyncJob, SyncResult, WatchSyncJobsResponse } from "./source.ts";

/** SetSyncSchedule's bounds: 0 is off, else one minute to 30 days. */
export const MIN_INTERVAL = 60;
export const MAX_INTERVAL = 30 * 86_400;

/** The intervals offered; a repository set to another one (by the CLI) shows its own as well. */
export const INTERVALS: number[] = [60, 300, 900, 3600, 6 * 3600, 86_400, 7 * 86_400, MAX_INTERVAL];

/** "1 min", "2 h 30 min", "1 day", "30 days", "45 s": a whole span of seconds in at most two units. */
export function spanText(seconds: number): string {
  const s = Math.max(0, Math.round(seconds));
  const units: [number, string, string][] = [
    [86_400, "day", "days"],
    [3600, "h", "h"],
    [60, "min", "min"],
    [1, "s", "s"],
  ];
  const i = units.findIndex(([n]) => s >= n);
  if (i < 0) return "0 s";
  const word = (k: number, [, one, many]: [number, string, string]) => `${k} ${k === 1 ? one : many}`;
  const head = word(Math.floor(s / units[i][0]), units[i]);
  const next = units[i + 1];
  const rest = next ? Math.floor((s % units[i][0]) / next[0]) : 0;
  return rest ? `${head} ${word(rest, next)}` : head;
}

/** "Off", "Every minute", "Every 6 h", "Every day", "Every 2 h 30 min". */
export function intervalText(seconds: number): string {
  if (seconds <= 0) return "Off";
  const named: Record<number, string> = { 60: "Every minute", 3600: "Every hour", 86_400: "Every day", 604_800: "Every week" };
  return named[seconds] ?? `Every ${spanText(seconds)}`;
}

/** The intervals to offer in a picker: Off, the presets, and `current` when it is none of them. */
export const intervalChoices = (current = 0): number[] =>
  [0, ...new Set([...INTERVALS, ...(current > 0 ? [current] : [])])].sort((a, b) => a - b);

/** "in 4 min", "in 2 h", "due now" for a time ahead; the schedule starts a due sync within 30 s. */
export function untilText(at: number, now = Date.now()): string {
  const s = Math.round((at - now) / 1000);
  return s <= 0 ? "due now" : `in ${spanText(s < 60 ? s : Math.round(s / 60) * 60)}`;
}

/** A job that has not ended. */
export const jobActive = (j: SyncJob | undefined | null): boolean => !!j && (j.state === "queued" || j.state === "running");

/** Where a job is, as a short line: queued, each stage while it runs, and how it ended. */
export function stageText(j: SyncJob): string {
  if (j.state === "queued") return "Queued";
  if (j.state === "failed") return "Failed";
  if (j.state === "done") return j.result?.status === "unchanged" ? "Nothing new" : "Done";
  switch (j.stage) {
    case "waiting":
      return "Waiting for the lake";
    case "crawling":
      return j.kind === "add" ? "Reading its history" : "Fetching new commits";
    case "deriving":
      return "Building the read models";
    case "parsing":
      return "Parsing the source files";
    default:
      return "Running";
  }
}

/** The steps a running job goes through, for a progress line; the index of `j`'s, or -1 when it ended. */
export const STAGES = ["queued", "waiting", "crawling", "deriving", "parsing"] as const;
export const stageIndex = (j: SyncJob): number => (j.state === "queued" ? 0 : j.state === "running" ? Math.max(1, STAGES.indexOf(j.stage as (typeof STAGES)[number])) : -1);

const count = (n: bigint, one: string, many = `${one}s`) => `${n.toLocaleString("en")} ${n === 1n ? one : many}`;

/** What a done crawl wrote: "12 new commits, 40 new file versions and 1 new tag", or that nothing was new. */
export function resultText(r: SyncResult | undefined): string {
  if (!r) return "";
  if (r.status === "unchanged") return "Nothing new since the last sync.";
  const parts = [
    r.newCommits ? count(r.newCommits, "new commit") : "",
    r.newFileVersions ? count(r.newFileVersions, "new file version") : "",
    r.newTags ? count(r.newTags, "new tag") : "",
  ].filter(Boolean);
  if (!parts.length) return "Read; no new commits.";
  return `${parts.length > 1 ? `${parts.slice(0, -1).join(", ")} and ${parts.at(-1)}` : parts[0]}.`;
}

/** A job's time: when it finished, else started, else was queued (epoch ms), or 0. */
export const jobTime = (j: SyncJob): number => {
  const t = j.finishTime ?? j.startTime ?? j.queueTime;
  return t ? timestampMs(t) : 0;
};

/** How long a job ran, when it has both ends. */
export const jobSeconds = (j: SyncJob): number | null =>
  j.startTime && j.finishTime ? Math.max(0, (timestampMs(j.finishTime) - timestampMs(j.startTime)) / 1000) : null;

/** A repository's sync, as the lake lists it. */
export type RepoSync = { id: string; interval: number; last?: number; lastStatus: string; next?: number; job?: SyncJob };

export const syncOf = (r: Repository): RepoSync => ({
  id: r.id,
  interval: Number(r.syncIntervalSeconds),
  last: r.lastSyncTime ? timestampMs(r.lastSyncTime) : undefined,
  lastStatus: r.lastSyncStatus,
  next: r.nextSyncTime ? timestampMs(r.nextSyncTime) : undefined,
  job: r.syncJob,
});

/** The refs typed in a box: split on commas and spaces. */
export const refsFrom = (text: string): string[] =>
  text
    .split(/[\s,]+/)
    .map((s) => s.trim())
    .filter(Boolean);

/** An add or sync the server refused, in words, with its own line after. `folder` says the input was a folder:
 *  only then is a permission refusal the folder rule; for a Git URL it is another refusal (sign-in, the write
 *  token), and the server's own line names it. */
export function syncRefusal(e: unknown, folder: boolean): string {
  const own = serverText(e);
  const said = refusalReason(e);
  if (said) return said;
  if (e instanceof ApiError) {
    if ((e.code === "permission_denied" || e.status === 403) && folder)
      return "This server accepts other machines, so it adds from Git URLs only: a folder would be read on the server's disk.";
    if (e.code === "not_found" || e.status === 404) return `The lake has no such repository any more. ${own}`;
    if (e.code === "resource_exhausted" || e.status === 429) return `The server is busy with other syncs. ${own}`;
  }
  return own;
}

/** A Git URL or a folder, as the server tells them apart: a folder is absolute or starts with "~/". */
export const isFolder = (input: string) => /^(\/|~\/|~$)/.test(input.trim());
export const kindOf = (input: string): "url" | "folder" => (isFolder(input) ? "folder" : "url");

/** A path as the add form writes it: "~" and "~/…" under `home`, else as it is. */
export function shortPath(path: string, home: string): string {
  if (!home || home === "/") return path;
  if (path === home) return "~";
  return path.startsWith(`${home}/`) ? `~${path.slice(home.length)}` : path;
}

/** A folder's crumbs, from home ("~") when it is under home, else from the root ("/"): each with the path
 *  it opens. */
export function folderCrumbs(path: string, home: string): { name: string; path: string }[] {
  const short = shortPath(path, home);
  const fromHome = short === "~" || short.startsWith("~/");
  const first = fromHome ? { name: "~", path: home } : { name: "/", path: "/" };
  const rest = (fromHome ? short.slice(1) : path).split("/").filter(Boolean);
  let at = first.path;
  return [first, ...rest.map((name) => ({ name, path: (at = at === "/" ? `/${name}` : `${at}/${name}`) }))];
}

/** Whether a failed folder listing means "this server accepts other machines, so it lists no folders" (the picker hides).
 *  A 403 with no reason is that (the gateway's ListFolders sends none yet, an older gateway never does); a 403 whose
 *  reason is `folder_on_remote` is that; a 403 with any other reason (remote_write, write_token_required) is a different
 *  refusal and shows its own words, never this one. */
export function foldersHidden(e: unknown): boolean {
  if (!(e instanceof ApiError) || e.status !== 403) return false;
  const reason = errorReason(e);
  return reason === "" || reason === "folder_on_remote";
}

/** The folder above a path as written ("~/a/b" gives "~/a", "/a" gives "/"); "" when there is none. */
export function parentPath(path: string): string {
  const p = path.trim().replace(/\/+$/, "");
  if (!p || p === "~" || p === "/") return "";
  const i = p.lastIndexOf("/");
  return i < 0 ? "" : i === 0 ? "/" : p.slice(0, i);
}

/** A word for the shell, quoted when it holds anything a shell would read. */
const shellWord = (s: string) => (/^[\w@%+=:,./~-]+$/.test(s) ? s : `'${s.replace(/'/g, `'\\''`)}'`);

/** An interval as `--sync-every` takes it (a Go duration, cli/crawl.go): "off", "5m", "24h", "720h", "90s".
 *  Go has no day unit, so a day is 24h and 30 days 720h. */
export function goDuration(seconds: number): string {
  const s = Math.round(seconds);
  if (s <= 0) return "off";
  if (s % 3600 === 0) return `${s / 3600}h`;
  if (s % 60 === 0) return `${s / 60}m`;
  return `${s}s`;
}

/** The `ahto crawl` that adds a repository as AddRepository would, for a terminal (cli/crawl.go at b00abe2:
 *  --all-branches, --branch and --tag repeated, --depth N, --sync-every <duration|off>). It follows the form:
 *  the same history, branches, tags and schedule. */
export function crawlCommand(o: Pick<AddRequest, "url" | "depth" | "branches" | "tags" | "allBranches" | "intervalSeconds">): string {
  const words = ["ahto", "crawl"];
  if (o.allBranches) words.push("--all-branches");
  else o.branches.forEach((b) => words.push("--branch", shellWord(b)));
  o.tags.forEach((t) => words.push("--tag", shellWord(t)));
  if (o.depth > 0) words.push("--depth", String(o.depth));
  words.push("--sync-every", goDuration(o.intervalSeconds));
  words.push(o.url.trim() ? shellWord(o.url.trim()) : "<url or folder>");
  return words.join(" ");
}

/** The job list after one WatchSyncJobs message: the whole list on `reset`, else the new and changed jobs put
 *  in (a new one first, as the list is newest first) and the removed ones taken out. */
export function foldJobs(list: SyncJob[] | null, m: WatchSyncJobsResponse): SyncJob[] {
  if (m.reset) return m.jobs;
  const changed = new Map(m.jobs.map((j) => [j.id, j]));
  const gone = new Set(m.removed);
  const kept = (list ?? []).filter((j) => !gone.has(j.id)).map((j) => changed.get(j.id) ?? j);
  const have = new Set(kept.map((j) => j.id));
  return [...m.jobs.filter((j) => !have.has(j.id)), ...kept];
}
