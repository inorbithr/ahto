// The lake's SourceService over REST (proto/ahto/source/v1/source.proto, atlas/rfc/0005-code-browser-api.md),
// through `call` in api.ts. Written for ahto on 2026-11-23 (atlas/prd/0002-ahto-ui-code-browser.md).
//
// Every answer is parsed with the generated schema (src/gen, `mise run ui:proto`), so int64 fields
// arrive as bigint and a field the UI does not know yet is ignored. Every rpc but ListRepositories,
// Resolve and WatchSnapshots takes a full commit id, so its answer never changes: it is kept in memory
// for the tab's life by its address, and a second visit, or a second caller while the first is in
// flight, costs no request. A ref is resolved once, and the repositories are listed once, until
// `refreshSource` (Reload, or a new snapshot from WatchSnapshots) forgets them and bumps the generation
// the pages key their loads on. The immutable answers are never dropped (2026-11-23, chunk 4); an empty
// history page is the one exception that is not kept, since the lake indexes history after the commit.
import { fromJson, toJson, type DescMessage, type JsonValue, type MessageShape } from "@bufbuild/protobuf";
import { ListValueSchema, timestampMs } from "@bufbuild/protobuf/wkt";
import { API, call, callText, stream } from "./api.ts";
import { isCommitId } from "./code-route.ts";
import type { FileStat } from "./workbench-data.ts";
import {
  AddRepositoryResponseSchema,
  ListFoldersResponseSchema,
  type ListFoldersResponse,
  GetSyncJobResponseSchema,
  ListSyncJobsResponseSchema,
  RemoveRepositoryResponseSchema,
  SetSyncScheduleResponseSchema,
  SyncRepositoryResponseSchema,
  type SyncJob,
  FindFilesResponseSchema,
  GetActivityResponseSchema,
  GetUpkeepResponseSchema,
  ListAuthorsResponseSchema,
  ListFileStatsResponseSchema,
  RunQueryResponseSchema,
  SearchKind,
  SearchKindSchema,
  SearchResponseSchema,
  type SearchResponse,
  type GetUpkeepResponse,
  type ListAuthorsResponse,
  type RunQueryResponse,
  type ActivityBucket,
  type FindFilesResponse,
  GetCommitResponseSchema,
  GetFileResponseSchema,
  GetTreeResponseSchema,
  ListHistoryResponseSchema,
  ListRepositoriesResponseSchema,
  ResolveResponseSchema,
  WatchSnapshotsResponseSchema,
  StreamTimeLapseResponseSchema,
  type StreamTimeLapseResponse,
  type GetCommitResponse,
  type GetFileResponse,
  type GetTreeResponse,
  type ListHistoryResponse,
  type Repository,
  type ResolveResponse,
  type CommitSummary,
  type TreeEntry,
  type WatchSnapshotsResponse,
} from "./gen/ahto/source/v1/source_pb.ts";

export type { ActivityBucket, CommitSummary, FileChange, FileMatch, Repository, SyncJob, SyncResult, TreeEntry } from "./gen/ahto/source/v1/source_pb.ts";
export type { FindFilesResponse, SearchResponse };
export type { SearchGroup, SearchHit, TextRange } from "./gen/ahto/source/v1/source_pb.ts";
export { SearchKind };
export type { GetCommitResponse, GetFileResponse, GetTreeResponse, ListHistoryResponse, ResolveResponse };
export type { GetUpkeepResponse, ListAuthorsResponse, ListFoldersResponse, RunQueryResponse };
export type { Owner } from "./gen/ahto/source/v1/source_pb.ts";

/** The server may be newer than this UI: a field it adds is skipped, not an error. */
const parse = <D extends DescMessage>(schema: D, json: JsonValue) => fromJson(schema, json, { ignoreUnknownFields: true });

/** `/v1/source/tree?repo=...&commit=...`; empty values are left out. */
export function address(rpc: string, q: Record<string, string | number | string[] | undefined>): string {
  const p = new URLSearchParams();
  for (const [k, v] of Object.entries(q))
    if (Array.isArray(v)) for (const x of v) p.append(k, x);
    else if (v !== undefined && v !== "") p.set(k, String(v));
  const s = p.toString();
  return `/v1/source/${rpc}${s ? `?${s}` : ""}`;
}

/** Immutable answers by address, and texts from /raw by blob id. A failed request is not kept. */
const kept = new Map<string, Promise<unknown>>();
/** ref → commit, per repository; see `forgetRefs`. */
const refs = new Map<string, Promise<ResolveResponse>>();
/** The repositories, shared by the sidebar, Home and the code pages; see `forgetRefs`. */
let repositories: Promise<Repository[]> | null = null;

function once<T>(key: string, load: () => Promise<T>): Promise<T> {
  const had = kept.get(key);
  if (had) return had as Promise<T>;
  const p = load();
  kept.set(key, p);
  p.catch(() => kept.delete(key));
  return p;
}

const immutable = <D extends DescMessage>(schema: D, path: string): Promise<MessageShape<D>> =>
  once(path, async () => parse(schema, await call<JsonValue>(path)));

/** How many answers are kept; for tests and the developer's curiosity. */
export const keptCount = () => kept.size + refs.size + (repositories ? 1 : 0);

/** Forget everything, as a reload of the tab would. */
export function clearSourceCache() {
  generation = 0;
  kept.clear();
  refs.clear();
  repositories = null;
  searchUnservedAt = 0;
}

/** Every repository in the lake, asked once and shared until `forgetRefs`. */
export function listRepositories(): Promise<Repository[]> {
  if (repositories) return repositories;
  const p = call<JsonValue>(address("repositories", {})).then((j) => parse(ListRepositoriesResponseSchema, j).repositories);
  repositories = p;
  p.catch(() => {
    if (repositories === p) repositories = null;
  });
  return p;
}

/** A branch, tag, HEAD ("" is HEAD) or full commit id, and a path in its tree ("" is the root),
 *  resolved once per tab until `forgetRefs`. */
export function resolve(repo: string, rev: string, path = ""): Promise<ResolveResponse> {
  const key = `${repo}\u0000${rev}\u0000${path}`;
  const had = refs.get(key);
  if (had) return had;
  const p = call<JsonValue>(address("resolve", { repo, rev, path })).then((j) => parse(ResolveResponseSchema, j));
  refs.set(key, p);
  p.catch(() => refs.delete(key));
  return p;
}

/** The commit id a ref names. A full commit id is already one and costs no request. */
export async function commitOf(repo: string, rev: string): Promise<string> {
  return isCommitId(rev) ? rev : (await resolve(repo, rev)).commit;
}

/** Drop the resolved refs, of one repository or of all, and the list of repositories (its last
 *  snapshots move with the refs), so the next visit asks again. */
export function forgetRefs(repo?: string) {
  repositories = null;
  for (const key of [...refs.keys()]) if (repo === undefined || key.startsWith(`${repo}\u0000`)) refs.delete(key);
}

export const getTree = (repo: string, commit: string, path: string): Promise<GetTreeResponse> =>
  immutable(GetTreeResponseSchema, address("tree", { repo, commit, path }));

export const getFile = (repo: string, commit: string, path: string): Promise<GetFileResponse> =>
  immutable(GetFileResponseSchema, address("file", { repo, commit, path }));

/** How wide one activity bucket is, in UTC. */
export type Bucket = "hour" | "day" | "week" | "month" | "year";

/** Commits and authors per bucket along the first-parent history from `commit`, for a path or the
 *  whole repository. GetActivity wants the root as an empty path (ListHistory wants "."). An empty
 *  answer is not kept, for the same reason as an empty history page. */
export function getActivity(repo: string, commit: string, path = "", bucket: Bucket = "month"): Promise<ActivityBucket[]> {
  const key = address("activity", { repo, commit, path: path.replace(/^\/+|\/+$/g, "").replace(/^\.$/, ""), bucket });
  const p = immutable(GetActivityResponseSchema, key).then((r) => r.buckets);
  p.then((b) => b.length || kept.delete(key), () => {});
  return p;
}

/** Every file under `path` at `commit`, with its size and lines, read folder by folder through GetTree
 *  (kept, so a second walk is free), at most `maxFolders` folders. A stopgap for the City and the folder
 *  sizes until the lake serves per-file stats in one answer (ListFileStats, asked of the backend 2026-11-23). */
export async function walkFiles(repo: string, commit: string, path = "", maxFolders = 400): Promise<{ files: TreeEntry[]; folders: number; cut: boolean }> {
  const files: TreeEntry[] = [];
  let queue = [path];
  let folders = 0;
  while (queue.length && folders < maxFolders) {
    const batch = queue.slice(0, Math.min(8, maxFolders - folders));
    queue = queue.slice(batch.length);
    folders += batch.length;
    for (const t of await Promise.all(batch.map((p) => getTree(repo, commit, p))))
      for (const e of t.entries) {
        if (e.kind === "tree") queue.push(e.path);
        else if (e.kind !== "gitlink") files.push(e);
      }
  }
  return { files, folders, cut: queue.length > 0 };
}

/** The server answers this for a route it does not serve yet: an RPC asked of the backend that has not
 *  rolled out. Only then does the UI fall back to what it derives itself. */
export const unserved = (e: unknown) => /no route matches|no rpc has the name/i.test(e instanceof Error ? e.message : String(e));

/** The files under `path` at `commit` for the workbench: ListFileStats (one answer, at most 1000 files,
 *  with language and history counts), or the GetTree walk while that route is not served. `cut` says
 *  that more files exist than the answer holds. */
export async function fileRows(repo: string, commit: string, path = ""): Promise<{ files: FileStat[]; total: number; cut: boolean; from: "stats" | "walk" }> {
  try {
    const r = await immutable(ListFileStatsResponseSchema, address("files/stats", { repo, commit, path, limit: 1000 }));
    const files = r.files.map((f) => ({
      path: f.path,
      size: Number(f.size ?? 0n),
      lines: Number(f.lines ?? 0n),
      language: f.language,
      commits: Number(f.commits),
      authors: Number(f.authors),
      last: f.lastTime ? timestampMs(f.lastTime) : undefined,
      ...(f.role ? { role: f.role } : {}),
    }));
    return { files, total: Number(r.total), cut: Number(r.total) > files.length, from: "stats" };
  } catch (e) {
    if (!unserved(e)) throw e;
  }
  const w = await walkFiles(repo, commit, path);
  const files = w.files.map((f) => ({ path: f.path, size: Number(f.size ?? 0n), lines: Number(f.lines ?? 0n), ...(f.role ? { role: f.role } : {}) }));
  return { files, total: files.length, cut: w.cut, from: "walk" };
}

/** Everyone whose commits change `path` along the history of `commit`, the most commits first. */
export const listAuthors = (repo: string, commit: string, path = ""): Promise<ListAuthorsResponse> =>
  immutable(ListAuthorsResponseSchema, address("authors", { repo, commit, path }));

/** Is `path` still kept up, measured from now: never kept, since the answer moves with the clock. */
export const getUpkeep = async (repo: string, commit: string, path = ""): Promise<GetUpkeepResponse> =>
  parse(GetUpkeepResponseSchema, await call<JsonValue>(address("upkeep", { repo, commit, path })));

/** One read-only SELECT or WITH over the lake's tables; the first `limit` rows as JSON values. Never kept:
 *  the tables move with every snapshot. */
export async function runQuery(sql: string, limit = 1000, signal?: AbortSignal): Promise<{ columns: string[]; rows: JsonValue[][]; truncated: boolean }> {
  const r: RunQueryResponse = parse(
    RunQueryResponseSchema,
    await call<JsonValue>("/v1/source/query", { method: "POST", headers: { "content-type": "application/json" }, body: JSON.stringify({ sql, limit }), signal }),
  );
  return { columns: r.columns, rows: r.rows.map((l) => toJson(ListValueSchema, l) as JsonValue[]), truncated: r.truncated };
}

/** Files at `commit` whose path holds `text` ("" is every file), up to `limit`, and how many match. */
export const findFiles = (repo: string, commit: string, text = "", limit = 1000): Promise<FindFilesResponse> =>
  immutable(FindFilesResponseSchema, address("files/find", { repo, commit, text, limit }));

/** When the lake last said it does not serve Search; it is asked again a minute later, not on every key. */
let searchUnservedAt = 0;
const SEARCH_RETRY_MS = 60_000;

/** Search: files, symbols, commits, people (names, never emails) and lines of code that hold `text`, in
 *  `repo` or the whole lake (""), each kind a group of its first `limit` hits, best first. `kinds` empty asks
 *  for every kind. Never kept: the answer moves with every crawl. A lake that does not serve it fails as
 *  `unserved`, and for a minute fails so without being asked. */
export async function search(text: string, repo = "", kinds: SearchKind[] = [], limit = 8, signal?: AbortSignal): Promise<SearchResponse> {
  if (Date.now() - searchUnservedAt < SEARCH_RETRY_MS) throw new Error("no route matches the path: search, asked again in a minute");
  try {
    const q = { text, repo, kinds: kinds.map((k) => SearchKindSchema.value[k]?.name ?? String(k)), limit };
    return parse(SearchResponseSchema, await call<JsonValue>(address("search", q), { signal }));
  } catch (e) {
    if (unserved(e)) searchUnservedAt = Date.now();
    throw e;
  }
}

/** How many commits a history page asks for. */
export const HISTORY_PAGE = 50;

/** ListHistory takes one path; the repository's root is ".". */
export const historyPath = (path: string) => path.replace(/^\/+|\/+$/g, "") || ".";

/** One page of a path's history from `commit`, newest first. A page with commits is kept like any
 *  immutable answer; an empty one is not, because the lake may index that history later (the
 *  `changes` table arrives after the commit), and a new snapshot should be able to fill it. */
export function listHistory(repo: string, commit: string, path: string, pageToken = "", limit = HISTORY_PAGE): Promise<ListHistoryResponse> {
  const key = address("history", { repo, commit, path: historyPath(path), page_token: pageToken, limit });
  const p = immutable(ListHistoryResponseSchema, key);
  void p.then((h) => !h.commits.length && kept.get(key) === p && kept.delete(key), () => {});
  return p;
}


/** The history shown so far: every page's commits in order, and the token for the next page ("" when
 *  the last page is in). */
export type HistoryPages = { commits: CommitSummary[]; next: string };

/** `prev` with one more page after it; a commit already shown is not shown twice (a page boundary that
 *  moved under a newer snapshot). `null` starts afresh. */
export function addHistoryPage(prev: HistoryPages | null, page: ListHistoryResponse): HistoryPages {
  const seen = new Set(prev?.commits.map((c) => c.commit));
  return { commits: [...(prev?.commits ?? []), ...page.commits.filter((c) => !seen.has(c.commit))], next: page.nextPageToken };
}

/** The commits of `path` made in [from, to) (author time, UTC ms), newest first: ListHistory paged back
 *  from `commit`, 1000 at a time, until a page ends before `from`. `onRead` hears how many were read. */
export async function historyBetween(
  repo: string,
  commit: string,
  path: string,
  from: number,
  to: number,
  onRead?: (n: number) => void,
): Promise<CommitSummary[]> {
  const out: CommitSummary[] = [];
  let token = "";
  let read = 0;
  for (;;) {
    const page = await listHistory(repo, commit, path, token, 1000);
    read += page.commits.length;
    onRead?.(read);
    for (const c of page.commits) {
      const t = c.authorTime ? timestampMs(c.authorTime) : 0;
      if (t >= from && t < to) out.push(c);
    }
    const oldest = page.commits[page.commits.length - 1];
    if (!page.nextPageToken || !oldest?.authorTime || timestampMs(oldest.authorTime) < from) return out;
    token = page.nextPageToken;
  }
}

export const getCommit = (repo: string, commit: string): Promise<GetCommitResponse> =>
  immutable(GetCommitResponseSchema, address("commit", { repo, commit }));

/** The commits from `commit` back along first parents, newest first, at most `max`: GetCommit one by one
 *  (each kept, so a second walk is free). A stopgap for the Overview's changes, people and hot spots while
 *  ListHistory answers empty and ListAuthors and ListFileStats are not served (asked 2026-11-23). `cut`
 *  says older commits exist. */
export function walkCommits(repo: string, commit: string, max = 400): Promise<{ commits: GetCommitResponse[]; cut: boolean }> {
  const key = `${repo}\u0000${commit}\u0000${max}`;
  const kept = walks.get(key);
  if (kept) return kept;
  const p = (async () => {
    const commits: GetCommitResponse[] = [];
    let at = commit;
    while (at && commits.length < max) {
      const c = await getCommit(repo, at);
      commits.push(c);
      at = c.parents[0] ?? "";
    }
    return { commits, cut: !!at };
  })();
  walks.set(key, p);
  p.catch(() => walks.delete(key));
  return p;
}
const walks = new Map<string, Promise<{ commits: GetCommitResponse[]; cut: boolean }>>();

/** `raw_url` from GetFile is relative to the gateway; the browser reaches it through /api. */
export const rawHref = (rawUrl: string) => `${API}${rawUrl}`;

/** A file's text from /raw, kept by its address (which holds the blob id, so it never changes). */
export const getText = (rawUrl: string): Promise<string> => once(`raw ${rawUrl}`, () => callText(rawUrl));

// ── Live: Reload and WatchSnapshots ─────────────────────────────────────────

let generation = 0;
const listeners = new Set<() => void>();

/** Bumped by every `refreshSource`; pages that resolve a ref or list the repositories key their loads
 *  on it, so they read again, and a page at a full commit id reads its kept answers again for free. */
export const sourceGeneration = () => generation;
export function subscribeSource(on: () => void): () => void {
  listeners.add(on);
  return () => listeners.delete(on);
}

/** Forget the mutable lookups (of `repo`, or all) and tell every page to read again. The immutable
 *  answers stay. */
export function refreshSource(repo?: string) {
  forgetRefs(repo);
  generation++;
  for (const on of [...listeners]) on();
}

/** Whether `next` shows the lake moved since `prev`: a newer manifest, or a repository whose last
 *  snapshot differs. The first manifest seen (`prev` undefined) is where the tab starts, not a move. */
export function lakeMoved(prev: WatchSnapshotsResponse | undefined, next: WatchSnapshotsResponse): boolean {
  if (!prev) return false;
  if (prev.manifestSeq !== next.manifestSeq) return true;
  const before = new Map(prev.repositories.map((r) => [r.repo, r.snapshot]));
  return next.repositories.length !== before.size || next.repositories.some((r) => before.get(r.repo) !== r.snapshot);
}

/** Opens one stream: `on` gets each manifest, `fail` is called once when it drops; returns its close. */
export type Connect = (on: (w: WatchSnapshotsResponse) => void, fail: () => void) => () => void;

/** WatchSnapshots over the tab's stream (the /ws socket, or server-sent events when it will not open).
 *  The stream never ends by itself, so an end or a failure is a drop and `watchSnapshots` decides when to
 *  try again. */
export const connectSnapshots: Connect = (on, fail) => {
  const ctl = new AbortController();
  stream(
    { rpc: "source_watch_snapshots", path: address("snapshots/watch", {}) },
    (m) => {
      try {
        on(parse(WatchSnapshotsResponseSchema, m as JsonValue));
      } catch {
        /* one bad message is skipped */
      }
    },
    ctl.signal,
  ).then(
    () => !ctl.signal.aborted && fail(),
    () => !ctl.signal.aborted && fail(),
  );
  return () => ctl.abort();
};

/** StreamTimeLapse for the whole repository at `commit` over the tab's stream: per `bucket` with changes, the
 *  paths it changed with their size, lines, language and role after it. Resolves when the stream ends; a
 *  message that does not parse ends it with an error, since a missed frame would leave every later one wrong. */
export function streamTimeLapse(
  repo: string,
  commit: string,
  bucket: string,
  on: (m: StreamTimeLapseResponse) => void,
  signal: AbortSignal,
): Promise<void> {
  const ctl = new AbortController();
  const stop = () => ctl.abort();
  signal.addEventListener("abort", stop, { once: true });
  let bad: unknown = null;
  // The same request both ways: the SSE fallback reads the query, the tab's socket the body.
  const q = { repo, commit, bucket };
  return stream(
    { rpc: "source_stream_time_lapse", path: address("timelapse/stream", q), body: q },
    (m) => {
      if (bad) return;
      try {
        on(parse(StreamTimeLapseResponseSchema, m as JsonValue));
      } catch (e) {
        bad = e;
        ctl.abort();
      }
    },
    ctl.signal,
  )
    .catch((e: unknown) => {
      if (!bad) throw e;
    })
    .then(() => {
      if (bad) throw bad instanceof Error ? bad : new Error(String(bad));
    })
    .finally(() => signal.removeEventListener("abort", stop));
}

/** The wait before reconnect number `attempt` (0 first): 1 s, 2 s, 4 s … up to 30 s. */
export const backoffMs = (attempt: number) => Math.min(30_000, 1000 * 2 ** Math.min(attempt, 15));

export type WatchOptions = {
  connect?: Connect;
  /** "live" once a manifest arrives, "retrying" while it waits to reconnect. */
  onState?: (s: "live" | "retrying") => void;
  wait?: (ms: number, then: () => void) => () => void;
};

/** WatchSnapshots, kept open: `on` gets each manifest. A dropped stream is opened again after
 *  `backoffMs`, which starts over once a manifest arrives. Returns the stop function. */
export function watchSnapshots(on: (w: WatchSnapshotsResponse) => void, opts: WatchOptions = {}): () => void {
  const connect = opts.connect ?? connectSnapshots;
  const wait =
    opts.wait ??
    ((ms, then) => {
      const t = setTimeout(then, ms);
      return () => clearTimeout(t);
    });
  let attempt = 0;
  let stopped = false;
  let close: () => void = () => {};
  const open = () => {
    if (stopped) return;
    close = connect(
      (w) => {
        attempt = 0;
        opts.onState?.("live");
        on(w);
      },
      () => {
        if (stopped) return;
        opts.onState?.("retrying");
        close = wait(backoffMs(attempt++), open);
      },
    );
  };
  open();
  return () => {
    stopped = true;
    close();
  };
}

/** Watch the lake and `refreshSource` when it moves; `moved` hears each move. Returns the stop function. */
export function followLake(moved?: (w: WatchSnapshotsResponse) => void, opts: WatchOptions = {}): () => void {
  let last: WatchSnapshotsResponse | undefined;
  return watchSnapshots((w) => {
    const did = lakeMoved(last, w);
    last = w;
    if (!did) return;
    refreshSource();
    moved?.(w);
  }, opts);
}

/** A folder's entries as a forge lists them: folders first, then by name, ignoring case. */
export const sortEntries = (entries: TreeEntry[]) =>
  entries.slice().sort((a, b) => (a.kind === "tree" ? 0 : 1) - (b.kind === "tree" ? 0 : 1) || a.name.localeCompare(b.name, "en", { sensitivity: "base" }));

/** The README shown under a folder: a Markdown one before a plain one. */
export function readmeOf(entries: TreeEntry[]): TreeEntry | undefined {
  const all = entries.filter((e) => e.kind === "file" && /^readme(\.(md|markdown|mdown|txt|rst))?$/i.test(e.name));
  return all.find((e) => /\.(md|markdown|mdown)$/i.test(e.name)) ?? all[0];
}

// ── Managing repositories: add, sync, schedule, remove (commit e5fb68b) ─────

/** A repository in a path, by its name (github.com/owner/name) or id: the slashes are escaped, which the
 *  gateway reads back (tried on 2026-11-24). */
const repoPath = (repo: string, rest = "") => `/v1/source/repositories/${encodeURIComponent(repo)}${rest}`;
const jsonBody = (method: string, body: JsonValue): RequestInit => ({ method, headers: { "content-type": "application/json" }, body: JSON.stringify(body) });

/** What AddRepository takes. `url` is a Git URL, or a folder on the server's machine (absolute or "~/"). */
export type AddRequest = { url: string; depth: number; branches: string[]; tags: string[]; allBranches: boolean; intervalSeconds: number };

/** Queues the crawl that adds a repository and answers with its job at once; a URL the lake has syncs it. */
export async function addRepository(o: AddRequest): Promise<SyncJob> {
  const body = {
    url: o.url.trim(),
    depth: o.depth,
    branches: o.branches,
    tags: o.tags,
    all_branches: o.allBranches,
    sync_interval_seconds: String(o.intervalSeconds),
  };
  const r = parse(AddRepositoryResponseSchema, await call<JsonValue>("/v1/source/repositories", jsonBody("POST", body)));
  if (!r.job) throw new Error("The server queued nothing.");
  return r.job;
}

/** The folders in a folder on the server's machine, for the folder picker (ListFolders, b00abe2): `path` is
 *  absolute or "~/…", empty for home. The server refuses it (403) while it accepts other machines, and answers
 *  400 for a file, a missing folder or a relative path. */
export async function listFolders(path: string, hidden: boolean, signal?: AbortSignal): Promise<ListFoldersResponse> {
  const q = new URLSearchParams({ path: path.trim() });
  if (hidden) q.set("hidden", "true");
  return parse(ListFoldersResponseSchema, await call<JsonValue>(`/v1/source/folders?${q}`, { signal }));
}

/** Crawls a repository again now; a repository with a job waiting or running gets that job. */
export async function syncRepository(repo: string): Promise<SyncJob> {
  const r = parse(SyncRepositoryResponseSchema, await call<JsonValue>(repoPath(repo, "/sync"), jsonBody("POST", {})));
  if (!r.job) throw new Error("The server queued nothing.");
  return r.job;
}

/** Removes a repository from the lake; its rows stay in the files until `ahto storage gc`. */
export async function removeRepository(repo: string): Promise<{ id: string; name: string }> {
  const r = parse(RemoveRepositoryResponseSchema, await call<JsonValue>(repoPath(repo), { method: "DELETE" }));
  return { id: r.id, name: r.name };
}

/** Sets how often the server syncs a repository: 0 is off, else 60 s to 30 days. Answers the repository. */
export async function setSyncSchedule(repo: string, seconds: number): Promise<Repository> {
  const r = parse(SetSyncScheduleResponseSchema, await call<JsonValue>(repoPath(repo, "/schedule"), jsonBody("PUT", { interval_seconds: String(seconds) })));
  if (!r.repository) throw new Error("The server answered no repository.");
  return r.repository;
}

/** One add or sync job. The server keeps the last 200 since it started. */
export async function getSyncJob(id: string, signal?: AbortSignal): Promise<SyncJob> {
  const r = parse(GetSyncJobResponseSchema, await call<JsonValue>(`/v1/source/sync-jobs/${encodeURIComponent(id)}`, { signal }));
  if (!r.job) throw new Error(`The server answered no job ${id}.`);
  return r.job;
}

/** The add and sync jobs the server remembers, of `repo` or all, newest first. */
export async function listSyncJobs(repo = "", signal?: AbortSignal): Promise<SyncJob[]> {
  return parse(ListSyncJobsResponseSchema, await call<JsonValue>(address("sync-jobs", { repo }), { signal })).jobs;
}
