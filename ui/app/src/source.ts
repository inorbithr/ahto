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
import { create, toJson, type DescMessage, type JsonValue, type MessageShape } from "@bufbuild/protobuf";
import { ListValueSchema, timestampMs } from "@bufbuild/protobuf/wkt";
import { API, call, callBytes, callText, parse, sharedRead, streamBytes, streamOf, unserved } from "./api.ts";
import { ArrowStreamReader, type ArrowBatch } from "./arrow-ipc.ts";
import { ArrowLapse, type LapseBuffer } from "./playback.ts";
import {
  GetAdvisoryResponseSchema,
  GetPostureResponseSchema,
  GetSourcesResponseSchema,
  ListDependenciesResponseSchema,
  ListFindingsResponseSchema,
  SearchAdvisoriesResponseSchema,
  type GetAdvisoryResponse,
  type GetPostureResponse,
  type GetSourcesResponse,
  type ListDependenciesResponse,
  type ListFindingsResponse,
  type SearchAdvisoriesResponse,
} from "./gen/ahto/security/v1/security_pb.ts";
import { backoffMs, connectWatch, keepOpen, type Connect as WatchConnect, type KeepOpen } from "./watch.ts";
import { isCommitId } from "./code-route.ts";
import type { Change, FileStat } from "./workbench-data.ts";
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
  GetFileSummaryResponseSchema,
  type GetFileSummaryResponse,
  type GetActivityResponse,
  StreamActivityResponseSchema,
  GetUpkeepResponseSchema,
  ListFileStatsResponseSchema,
  type ListFileStatsResponse,
  StreamFileStatsResponseSchema,
  type HistoryCommit,
  RunQueryResponseSchema,
  SearchKind,
  SearchKindSchema,
  SearchResponseSchema,
  type SearchResponse,
  type GetUpkeepResponse,
  type RunQueryResponse,
  type ActivityBucket,
  type FindFilesResponse,
  GetBlameResponseSchema,
  type GetBlameResponse,
  GetCommitResponseSchema,
  GetReviewResponseSchema,
  GetFileResponseSchema,
  GetTreeResponseSchema,
  ListHistoryResponseSchema,
  ListRepositoriesResponseSchema,
  ResolveResponseSchema,
  WatchSnapshotsResponseSchema,
  WatchSyncJobsResponseSchema,
  StreamQueryResponseSchema,
  type StreamQueryResponse,
  StreamHistoryResponseSchema,
  StreamTimeLapseResponseSchema,
  type GetCommitResponse,
  type Review,
  type GetFileResponse,
  type GetTreeResponse,
  type ListHistoryResponse,
  type ListRepositoriesResponse,
  type Repository,
  type ResolveResponse,
  type CommitSummary,
  type TreeEntry,
  type WatchSnapshotsResponse,
  type WatchSyncJobsResponse,
} from "./gen/ahto/source/v1/source_pb.ts";

export type { ActivityBucket, CommitSummary, FileChange, FileMatch, Repository, SyncJob, SyncResult, TreeEntry, WatchSyncJobsResponse } from "./gen/ahto/source/v1/source_pb.ts";
export type { FindFilesResponse, SearchResponse };
export type { SearchGroup, SearchHit, TextRange } from "./gen/ahto/source/v1/source_pb.ts";
export { SearchKind };
export type { BlameCommit, BlameHunk } from "./gen/ahto/source/v1/source_pb.ts";
export type { GetBlameResponse, GetCommitResponse, GetFileResponse, GetTreeResponse, ListHistoryResponse, ListRepositoriesResponse, ResolveResponse };
export type { GetUpkeepResponse, ListFoldersResponse, RunQueryResponse };
export type { Owner } from "./gen/ahto/source/v1/source_pb.ts";
export type { Review, ReviewComment, ReviewMessage, Reviewer } from "./gen/ahto/source/v1/source_pb.ts";


/** `/v1/source/tree?repo=...&commit=...` (or another service's, `/v1/security/advisories?...`); empty values are left out. */
export function address(rpc: string, q: Record<string, string | number | string[] | undefined>, service = "source"): string {
  const p = new URLSearchParams();
  for (const [k, v] of Object.entries(q))
    if (Array.isArray(v)) for (const x of v) p.append(k, x);
    else if (v !== undefined && v !== "") p.set(k, String(v));
  const s = p.toString();
  return `/v1/${service}/${rpc}${s ? `?${s}` : ""}`;
}

/** Immutable answers by address, and texts from /raw by blob id. A failed request is not kept. */
const kept = new Map<string, Promise<unknown>>();
/** ref → commit, per repository; see `forgetRefs`. */
const refs = new Map<string, Promise<ResolveResponse>>();
/** The repositories, shared by the sidebar, Home and the code pages; see `forgetRefs`. */
let repositories: Promise<Repository[]> | null = null;

export { sharedRead };

/** The most answers `kept` holds (study 0073, PR 6): past it the oldest makes room, and a page that asks for an
 *  evicted answer reads it again. A long session otherwise keeps every file text and tree it ever opened. */
export const KEPT_MAX = 1000;
const once = <T,>(key: string, load: () => Promise<T>): Promise<T> =>
  sharedRead(kept as Map<string, Promise<T>>, key, load, { max: KEPT_MAX });

const immutable = <D extends DescMessage>(schema: D, path: string): Promise<MessageShape<D>> =>
  once(path, async () => parse(schema, await call<JsonValue>(path)));

/** An answer kept as the gateway sent it, read from the JSON with no schema copy (study 0073, PR 7). For a long list
 *  that the page only reads to build its own rows (ListAuthors: up to 7 MB for the Linux kernel): `parse` walks the
 *  whole tree again and allocates a message per row, about four times what `JSON.parse` cost. The reader of such an
 *  answer takes the protobuf JSON as it is: int64 as a string, a timestamp as RFC 3339 (`jsonTimestampMs`), an unset
 *  field absent or at its default. */
const plain = <T,>(path: string): Promise<T> => once(path, () => call<T>(path));

/** ListAuthors' answer as the gateway sends it; see `plain`. */
export type AuthorsAnswer = { authors?: OwnerJson[]; total?: string | number };
/** An Owner (source.proto) in protobuf JSON, the fields `peopleFrom` reads. */
export type OwnerJson = {
  name?: string;
  email?: string;
  commits?: string | number;
  firstTime?: string;
  lastTime?: string;
  profile?: { forge?: string; login?: string; url?: string; bot?: boolean };
};

/** How many answers are kept; for tests and the developer's curiosity. */
export const keptCount = () => kept.size + refs.size + (repositories ? 1 : 0);

/** Forget everything, as a reload of the tab would. */
export function clearSourceCache() {
  generation = 0;
  kept.clear();
  refs.clear();
  repositories = null;
  searchUnservedAt = 0;
  activityStreamUnservedAt = 0;
  fileStatsStreamUnservedAt = 0;
  fileStatsArrowUnservedAt = 0;
  historyStreamUnservedAt = 0;
  timeLapseArrowUnservedAt = 0;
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

/** A question to ListRepositories (ADR 0004): words in the name, the order (`name` when empty), the state
 *  (`ok` or `needs_attention`, both when empty), whether each repository carries its `stats`, and the page. */
export type RepoQuery = {
  query?: string;
  orderBy?: "" | "name" | "last_change" | "changes" | "size";
  state?: "" | "ok" | "needs_attention";
  stats?: boolean;
  pageSize?: number;
  pageToken?: string;
};

export const repositoriesAddress = (q: RepoQuery) =>
  address("repositories", {
    query: q.query?.trim(),
    order_by: q.orderBy,
    state: q.state,
    stats: q.stats ? "true" : undefined,
    page_size: q.pageSize,
    page_token: q.pageToken,
  });

/** One page of repositories, with how many match (`totalSize`) and how many of the lake are in sync or need
 *  attention. Never kept: a sync changes the answer. */
export const listRepositoriesPage = async (q: RepoQuery, signal?: AbortSignal): Promise<ListRepositoriesResponse> =>
  parse(ListRepositoriesResponseSchema, await call<JsonValue>(repositoriesAddress(q), { signal }));

/** A branch, tag, HEAD ("" is HEAD) or full commit id, and a path in its tree ("" is the root),
 *  resolved once per tab until `forgetRefs`. */
export function resolve(repo: string, rev: string, path = ""): Promise<ResolveResponse> {
  return sharedRead(refs, `${repo}\u0000${rev}\u0000${path}`, () =>
    call<JsonValue>(address("resolve", { repo, rev, path })).then((j) => parse(ResolveResponseSchema, j)),
  );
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

/** Lines `start` to `end` (from 1, inclusive) of a text file, as GetFile with content answers them: whole lines,
 *  at most 2000 or 256 KiB per answer, `truncated` with `nextStartLine` where it stopped. Not kept here: the file
 *  page keeps a few windows per file itself (file-windows.ts), where `kept` would keep every window ever read. */
export const getFileLines = async (repo: string, commit: string, path: string, start: number, end: number): Promise<GetFileResponse> =>
  parse(GetFileResponseSchema, await call<JsonValue>(address("file", { repo, commit, path, content: "true", start_line: start, end_line: end })));

/** Every file under `path` at `commit` added up (files, bytes, lines, the folders that hold them) with the `top`
 *  files changed most (at most 50), in one answer of a few KB: what StreamFileStats' every row was read for on
 *  Home. Kept by its address, like the lake keeps it per commit. */
export const getFileSummary = (repo: string, commit: string, path = "", top = 10): Promise<GetFileSummaryResponse> =>
  immutable(GetFileSummaryResponseSchema, address("files/summary", { repo, commit, path, top }));

/** How wide one activity bucket is, in UTC. */
export type Bucket = "hour" | "day" | "week" | "month" | "year";

/** Commits and authors per bucket along the first-parent history from `commit`, for a path or the
 *  whole repository. GetActivity wants the root as an empty path (ListHistory wants "."). An empty
 *  answer is not kept, for the same reason as an empty history page. */
export function getActivity(repo: string, commit: string, path = "", bucket: Bucket = "month"): Promise<ActivityBucket[]> {
  const key = activityKey(repo, commit, path, bucket);
  const p = immutable(GetActivityResponseSchema, key).then((r) => r.buckets);
  p.then((b) => b.length || kept.delete(key), () => {});
  return p;
}

/** GetActivity wants the root as an empty path; "/a/" and "a" are one path. */
const activityPath = (path: string) => path.replace(/^\/+|\/+$/g, "").replace(/^\.$/, "");
const activityKey = (repo: string, commit: string, path: string, bucket: Bucket) => address("activity", { repo, commit, path: activityPath(path), bucket });

/** When the lake last said it does not serve StreamActivity: until then GetActivity answers, asked again a minute later. */
let activityStreamUnservedAt = 0;
/** StreamActivity takes at most this many paths in one call. */
const ACTIVITY_STREAM_MAX = 1000;

/** The activity of many paths of one commit (StreamActivity over the tab's stream, one call where GetActivity is one
 *  per path): resolves with each path's buckets, in the order asked. Each answer is kept as GetActivity's own, so a
 *  path opened next is not asked again, and a path already kept is not streamed. A lake without StreamActivity
 *  answers path by path through GetActivity; a path that fails there has no buckets. */
export async function streamActivity(repo: string, commit: string, paths: string[], bucket: Bucket, signal: AbortSignal): Promise<ActivityBucket[][]> {
  const got = new Map<string, ActivityBucket[]>();
  const ask: string[] = [];
  await Promise.all(
    [...new Set(paths.map(activityPath))].map(async (p) => {
      const had = kept.get(activityKey(repo, commit, p, bucket)) as Promise<GetActivityResponse> | undefined;
      const r = had && (await had.catch(() => null));
      if (r) got.set(p, r.buckets);
      else ask.push(p);
    }),
  );
  if (ask.length && Date.now() - activityStreamUnservedAt > SEARCH_RETRY_MS) {
    let heard = false;
    try {
      for (let i = 0; i < ask.length; i += ACTIVITY_STREAM_MAX) {
        // The SSE fallback carries the paths in its query, repeated, as the route takes them; the socket sends them in the body.
        const q = { repo, commit, paths: ask.slice(i, i + ACTIVITY_STREAM_MAX), bucket };
        await streamOf({ rpc: "source_stream_activity", path: address("activity/stream", q), body: q }, StreamActivityResponseSchema, (m) => {
          heard = true;
          got.set(m.path, m.buckets);
          if (m.buckets.length) kept.set(activityKey(repo, commit, m.path, bucket), Promise.resolve(create(GetActivityResponseSchema, { buckets: m.buckets })));
        }, signal);
      }
    } catch (e) {
      if (heard || !unserved(e)) throw e;
      activityStreamUnservedAt = Date.now();
    }
  }
  const left = ask.filter((p) => !got.has(p));
  if (left.length && !signal.aborted) {
    const each = await Promise.all(left.map((p) => getActivity(repo, commit, p, bucket).catch(() => [])));
    left.forEach((p, i) => got.set(p, each[i]));
  }
  return paths.map((p) => got.get(activityPath(p)) ?? []);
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

export { unserved };

/** When the lake last said it does not serve StreamFileStats: until then ListFileStats answers, asked again a minute later. */
let fileStatsStreamUnservedAt = 0;

/** Every file under `path` at `commit` with ListFileStats' fields, in one StreamFileStats over the tab's stream
 *  (ListFileStats stops at 1000 files), kept by its address like an immutable answer. One shared read, so no
 *  caller's signal stops it. A stream that ends before its last message fails and is not kept. */
const streamFileStats = (repo: string, commit: string, path: string): Promise<ListFileStatsResponse> =>
  once(address("files/stats/stream", { repo, commit, path }), async () => {
    const q = { repo, commit, path };
    const files: ListFileStatsResponse["files"] = [];
    let total = 0n;
    let done = false;
    await streamOf({ rpc: "source_stream_file_stats", path: address("files/stats/stream", q), body: q }, StreamFileStatsResponseSchema, (m) => {
      files.push(...m.files);
      total = m.total;
      done ||= m.done;
    }, new AbortController().signal);
    if (!done) throw new Error(`the file stats stream ended after ${files.length} files, before its last message`);
    return create(ListFileStatsResponseSchema, { files, total: total > BigInt(files.length) ? total : BigInt(files.length) });
  });

/** When the gateway last said it does not serve /arrow/v1/<repo>/stats: until then the stream answers. */
let fileStatsArrowUnservedAt = 0;

/** The workbench's row of one file. */
const statRow = (f: ListFileStatsResponse["files"][number]): FileStat => ({
  path: f.path,
  size: Number(f.size ?? 0n),
  lines: Number(f.lines ?? 0n),
  language: f.language,
  commits: Number(f.commits),
  authors: Number(f.authors),
  last: f.lastTime ? timestampMs(f.lastTime) : undefined,
  ...(f.role ? { role: f.role } : {}),
});

/** The rows of the stats route's Arrow batches (src/source/arrow.go: path, kind, size, lines, language, commits,
 *  authors, last_commit, last_time in Unix seconds, role), as `statRow` makes them from ListFileStats. */
export function arrowStatRows(batches: ArrowBatch[], into: FileStat[] = []): FileStat[] {
  for (const { length, columns: c } of batches) {
    const { path, size, lines, language, commits, authors, last_time: last, role } = c;
    if (!path) throw new Error("The file stats' Arrow rows have no path column.");
    for (let i = 0; i < length; i++) {
      const t = (last?.[i] as number | null) ?? 0;
      const r = role?.[i] as string | null;
      into.push({
        path: path[i] as string,
        size: (size?.[i] as number | null) ?? 0,
        lines: (lines?.[i] as number | null) ?? 0,
        language: (language?.[i] as string | null) ?? "",
        commits: (commits?.[i] as number | null) ?? 0,
        authors: (authors?.[i] as number | null) ?? 0,
        last: t ? t * 1000 : undefined,
        ...(r ? { role: r } : {}),
      });
    }
  }
  return into;
}

/** Every file under `path` at `commit` as Arrow from GET /arrow/v1/<repo>/stats: an immutable answer, so the
 *  browser and the CDN keep it (a second visit of Linux's 97,000 files reads nothing), and it is about 60%
 *  of the JSON stream's bytes and far cheaper to read. Read as it downloads; kept by its address. */
const arrowFileStats = (repo: string, commit: string, path: string): Promise<FileStat[]> => {
  const q = new URLSearchParams({ commit });
  if (path) q.set("path", path);
  const url = `/arrow/v1/${encodeURIComponent(repo)}/stats?${q}`;
  return once(url, async () => {
    const reader = new ArrowStreamReader();
    const files: FileStat[] = [];
    await callBytes(url, "application/vnd.apache.arrow.stream", (b) => arrowStatRows(reader.push(b), files));
    if (!reader.ended) throw new Error(`the file stats' Arrow stream ended after ${files.length} files, before its end-of-stream marker`);
    return files;
  });
};

/** The files under `path` at `commit` for the workbench, with language and history counts: the Arrow stats
 *  route (every file, cached by the browser), else StreamFileStats (every file, one call), else ListFileStats
 *  (one answer, at most 1000 files), else the GetTree walk, as the lake serves them. `cut` says that more files
 *  exist than the answer holds. */
export async function fileRows(repo: string, commit: string, path = ""): Promise<{ files: FileStat[]; total: number; cut: boolean; from: "stats" | "walk" }> {
  if (Date.now() - fileStatsArrowUnservedAt > SEARCH_RETRY_MS) {
    const files = await arrowFileStats(repo, commit, path).catch((e: unknown) => {
      if (!unserved(e)) throw e;
      fileStatsArrowUnservedAt = Date.now();
      return null;
    });
    if (files) return { files, total: files.length, cut: false, from: "stats" };
  }
  try {
    let r: ListFileStatsResponse | null = null;
    if (Date.now() - fileStatsStreamUnservedAt > SEARCH_RETRY_MS)
      r = await streamFileStats(repo, commit, path).catch((e: unknown) => {
        if (!unserved(e)) throw e;
        fileStatsStreamUnservedAt = Date.now();
        return null;
      });
    r ??= await immutable(ListFileStatsResponseSchema, address("files/stats", { repo, commit, path, limit: 1000 }));
    const files = r.files.map(statRow);
    return { files, total: Number(r.total), cut: Number(r.total) > files.length, from: "stats" };
  } catch (e) {
    if (!unserved(e)) throw e;
  }
  const w = await walkFiles(repo, commit, path);
  const files = w.files.map((f) => ({ path: f.path, size: Number(f.size ?? 0n), lines: Number(f.lines ?? 0n), ...(f.role ? { role: f.role } : {}) }));
  return { files, total: files.length, cut: w.cut, from: "walk" };
}

/** Everyone whose commits change `path` along the history of `commit`, the most commits first; with `since`
 *  and `until` (epoch ms, until exclusive) only the commits authored in that window. Merges are left out.
 *  With `limit` only that many come back, and `total` still counts them all (0 or none: every author). */
export const listAuthors = (repo: string, commit: string, path = "", since?: number, until?: number, limit?: number): Promise<AuthorsAnswer> =>
  plain<AuthorsAnswer>(
    address("authors", {
      repo,
      commit,
      path,
      since: since === undefined ? undefined : new Date(since).toISOString(),
      until: until === undefined ? undefined : new Date(until).toISOString(),
      limit: limit || undefined,
    }),
  );

/** Is `path` still kept up, measured from now (or `asOf`, a Play frame's end): never kept, since the answer
 *  moves with the clock. Pass the frame's own commit with `asOf`: on 2026-11-25 the server still counted
 *  changes after `asOf` when the commit was newer. */
export const getUpkeep = async (repo: string, commit: string, path = "", asOf?: number): Promise<GetUpkeepResponse> =>
  parse(
    GetUpkeepResponseSchema,
    await call<JsonValue>(address("upkeep", { repo, commit, path, as_of: asOf === undefined ? undefined : new Date(asOf).toISOString() })),
  );

/** GetSchema (GET /v1/source/schema): the tables RunQuery reads, each column with its type and what it holds, as
 *  JSON (the generated client predates the RPC; query-data.ts schemaOf reads it). */
export const getSchema = (): Promise<JsonValue> => call<JsonValue>(address("schema", {}));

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
/** How long the search field lets code search run per repository while someone types. */
const SEARCH_TIMEOUT = "0.150s";

/** Search: files, symbols, commits, people (names, never emails) and lines of code that hold `text`, in
 *  `repo` or the whole lake (""), each kind a group of its first `limit` hits, best first. `kinds` empty asks
 *  for every kind. Never kept: the answer moves with every crawl. A lake that does not serve it fails as
 *  `unserved`, and for a minute fails so without being asked. */
export async function search(text: string, repo = "", kinds: SearchKind[] = [], limit = 8, signal?: AbortSignal): Promise<SearchResponse> {
  if (Date.now() - searchUnservedAt < SEARCH_RETRY_MS) throw new Error("no route matches the path: search, asked again in a minute");
  try {
    // SEARCH_TIMEOUT: the field searches while someone types, so its code search stops early and says partial.
    const q = { text, repo, kinds: kinds.map((k) => SearchKindSchema.value[k]?.name ?? String(k)), limit, timeout: SEARCH_TIMEOUT };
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

/** When the lake last said it does not serve StreamHistory: until then ListHistory pages answer, asked again a minute later. */
let historyStreamUnservedAt = 0;

/** The commits of `path` made in [from, to) (author time, UTC ms), newest first: one StreamHistory over the tab's
 *  stream with the window as since and until (an open end is left out), kept by its address like ListHistory's
 *  pages, and like them not kept when empty (the lake may index that history later). One shared read, so no
 *  caller's signal stops it; a stream that ends before its last message fails and is not kept. A lake without
 *  the stream answers through `historyPages`. `onRead` hears how many commits were read. */
export async function historyBetween(
  repo: string,
  commit: string,
  path: string,
  from: number,
  to: number,
  onRead?: (n: number) => void,
): Promise<CommitSummary[]> {
  const got = await historyStream(repo, commit, path, from, to, false, Infinity, onRead);
  return got ? got.commits.flatMap((h) => (h.commit ? [h.commit] : [])) : historyPages(repo, commit, path, from, to, onRead);
}

/** The commits of `path` made in [from, to), newest first, at most `max`, each with the files it changed: one
 *  StreamHistory asking for paths (kept like historyBetween's), read until `max` commits are in (`cut` says older
 *  ones exist). Null when the lake cannot say the paths, because it does not serve the stream or is older than
 *  paths (every commit that changed something came without them): the caller reads the files commit by commit. */
export async function changesBetween(
  repo: string,
  commit: string,
  path: string,
  from: number,
  to: number,
  max = Infinity,
  onRead?: (n: number) => void,
): Promise<{ changes: Change[]; cut: boolean } | null> {
  const got = await historyStream(repo, commit, path, from, to, true, max, onRead);
  if (!got || (!got.commits.some((h) => h.paths.length || h.pathsCut) && got.commits.some((h) => h.changed > 0n))) return null;
  const changes = got.commits.flatMap((h) =>
    h.commit
      ? [{ commit: h.commit.commit, author: h.commit.author || "unknown", time: landedMs(h.commit), subject: h.commit.subject, paths: h.paths }]
      : [],
  );
  return { changes, cut: got.cut };
}

/** One StreamHistory read over the tab's stream, the window as since and until (an open end left out), every
 *  message's commits in order, kept by its address and not kept when empty (the lake may index that history
 *  later). One shared read, so no caller's signal stops it; it stops itself once `max` commits are in (`cut`), and
 *  a stream that ends before its last message otherwise fails and is not kept. Null on a lake without the
 *  stream, which is then not asked for a minute. */
async function historyStream(
  repo: string,
  commit: string,
  path: string,
  from: number,
  to: number,
  paths: boolean,
  max: number,
  onRead?: (n: number) => void,
): Promise<{ commits: HistoryCommit[]; cut: boolean } | null> {
  if (Date.now() - historyStreamUnservedAt <= SEARCH_RETRY_MS) return null;
  const q: Record<string, string | boolean> = { repo, commit, path: historyPath(path) };
  if (from > 0 && Number.isFinite(from)) q.since = new Date(from).toISOString();
  if (Number.isFinite(to)) q.until = new Date(to).toISOString();
  if (paths) q.paths = true;
  const url = address("history/stream", { ...q, paths: paths ? "true" : undefined });
  const key = Number.isFinite(max) ? `${url}\u0000${max}` : url;
  const p = once(key, async () => {
    const out: HistoryCommit[] = [];
    let seen = 0;
    let done = false;
    const stop = new AbortController();
    try {
      await streamOf({ rpc: "source_stream_history", path: url, body: q }, StreamHistoryResponseSchema, (m) => {
        for (const c of m.commits) if (++seen <= max) out.push(c);
        onRead?.(out.length);
        done ||= m.done;
        if (!done && seen >= max) stop.abort();
      }, stop.signal);
    } catch (e) {
      if (!stop.signal.aborted) throw e;
      return { commits: out, cut: true };
    }
    if (!done) throw new Error(`the history stream ended after ${out.length} commits, before its last message`);
    return { commits: out, cut: seen > out.length };
  });
  void p.then((h) => !h.commits.length && kept.get(key) === p && kept.delete(key), () => {});
  const got = await p.catch((e: unknown) => {
    if (!unserved(e)) throw e;
    historyStreamUnservedAt = Date.now();
    return null;
  });
  if (got) onRead?.(got.commits.length);
  return got;
}

/** A protobuf timestamp in epoch ms, undefined when unset. */
export const ms = (t: Parameters<typeof timestampMs>[0] | undefined) => (t ? timestampMs(t) : undefined);

/** When a history row landed on the line the history follows (its commit time), in ms: a history is in this order,
 *  newest first, while the author time can be months older (a reviewed change that waited). The author time on a
 *  gateway that does not send the commit time yet; 0 with neither. */
export const landedMs = (c: CommitSummary): number => {
  const t = c.commitTime ?? c.authorTime;
  return t ? timestampMs(t) : 0;
};

/** historyBetween on a lake without StreamHistory: ListHistory paged back from `commit`, 1000 at a time, until a
 *  page ends before `from`. The window is on the author time, as StreamHistory's since and until are; the scan stops
 *  on the landed time, which falls steadily, so an old author time does not end it early. */
async function historyPages(repo: string, commit: string, path: string, from: number, to: number, onRead?: (n: number) => void): Promise<CommitSummary[]> {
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
    if (!page.nextPageToken || !oldest || !landedMs(oldest) || landedMs(oldest) < from) return out;
    token = page.nextPageToken;
  }
}

export const getCommit = (repo: string, commit: string): Promise<GetCommitResponse> =>
  immutable(GetCommitResponseSchema, address("commit", { repo, commit }));

/** Who last changed each line of `path` at `commit` (GetBlame, `git blame` on the mirror), the whole file. An
 *  answer the gateway cuts short (`truncated`) is read on from `next_start_line` and joined into one, each commit
 *  named once. Kept by commit and path: a commit's blame never changes. */
export const getBlame = (repo: string, commit: string, path: string): Promise<GetBlameResponse> =>
  once(`blame ${address("blame", { repo, commit, path })}`, async () => {
    const page = async (start: number) =>
      parse(GetBlameResponseSchema, await call<JsonValue>(address("blame", { repo, commit, path, start_line: start || undefined })));
    const all = await page(0);
    const named = new Set(all.commits.map((c) => c.commit));
    for (let b = all, guard = 0; b.truncated && b.nextStartLine > 0 && guard < 100; guard++) {
      b = await page(b.nextStartLine);
      all.hunks.push(...b.hunks);
      for (const c of b.commits) if (!named.has(c.commit)) named.add(c.commit), all.commits.push(c);
      all.totalLines = Math.max(all.totalLines, b.totalLines);
      all.truncated = b.truncated;
      all.nextStartLine = b.nextStartLine;
    }
    return all;
  });

/** The pull request or Gerrit change that landed `commit`, with its reviewers, conversation and inline comments
 *  (GetReview, 2026-11-27); null when the forge has none. Kept like an immutable answer for the tab; a failure
 *  (503: the forge failed or limited the rate) is not kept, so the next visit asks again. */
export const getReview = (repo: string, commit: string): Promise<Review | null> =>
  immutable(GetReviewResponseSchema, address("review", { repo, commit })).then((r) => r.review ?? null);

/** The commits from `commit` back along first parents, newest first, at most `max`: GetCommit one by one
 *  (each kept, so a second walk is free). A stopgap for the Overview's changes, people and hot spots while
 *  ListHistory answers empty and ListAuthors and ListFileStats are not served (asked 2026-11-23). `cut`
 *  says older commits exist. */
export function walkCommits(repo: string, commit: string, max = 400): Promise<{ commits: GetCommitResponse[]; cut: boolean }> {
  return sharedRead(walks, `${repo}\u0000${commit}\u0000${max}`, async () => {
    const commits: GetCommitResponse[] = [];
    let at = commit;
    while (at && commits.length < max) {
      const c = await getCommit(repo, at);
      commits.push(c);
      at = c.parents[0] ?? "";
    }
    return { commits, cut: !!at };
  });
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

/** Opens one WatchSnapshots: `on` gets each manifest, `fail` is called once when it drops; returns its close. */
export type Connect = WatchConnect<WatchSnapshotsResponse>;

/** WatchSnapshots over the tab's stream (the /ws socket, or server-sent events when it will not open). */
export const connectSnapshots: Connect = connectWatch({ rpc: "source_watch_snapshots", path: address("snapshots/watch", {}) }, WatchSnapshotsResponseSchema);

let timeLapseArrowUnservedAt = 0;

/** StreamTimeLapse for the whole repository at `commit` into `lapse`, calling `tell` when frames are whole: per
 *  `bucket` with changes, the paths it changed with their size, lines, language and role after it. Asked in the
 *  Arrow form on the tab's socket (a third of the JSON's bytes); as JSON, on the socket or as SSE, when the
 *  socket cannot carry it or the gateway has no Arrow form (then not asked for a minute). Resolves when the
 *  stream ends; a message or batch that does not read ends it with an error, since a missed frame would leave
 *  every later one wrong. */
export async function streamTimeLapse(repo: string, commit: string, bucket: string, lapse: LapseBuffer, tell: () => void, signal: AbortSignal): Promise<void> {
  // The same request every way: the SSE fallback reads the query, the tab's socket the body.
  const q = { repo, commit, bucket };
  const spec = { rpc: "source_stream_time_lapse", path: address("timelapse/stream", q), body: q };
  if (Date.now() - timeLapseArrowUnservedAt > SEARCH_RETRY_MS) {
    const arrow = new ArrowLapse(lapse);
    const ctl = new AbortController();
    const stop = () => ctl.abort();
    if (signal.aborted) ctl.abort();
    else signal.addEventListener("abort", stop, { once: true });
    let bad: unknown = null;
    const read = (step: () => boolean) => {
      if (bad) return;
      try {
        if (step()) tell();
      } catch (e) {
        bad = e;
        ctl.abort();
      }
    };
    try {
      const carried = await streamBytes(
        { ...spec, format: "arrow" },
        (m) => read(() => arrow.bucket(parse(StreamTimeLapseResponseSchema, m as JsonValue))),
        (b) => read(() => arrow.bytes(b)),
        ctl.signal,
      );
      if (carried) {
        if (arrow.end()) tell();
        return;
      }
    } catch (e) {
      if (bad) throw bad;
      if (!unserved(e)) throw e;
      timeLapseArrowUnservedAt = Date.now();
    } finally {
      signal.removeEventListener("abort", stop);
    }
  }
  return streamOf(spec, StreamTimeLapseResponseSchema, (m) => lapse.add(m) && tell(), signal);
}

/** A query's answer as it grows: the columns, the rows so far, and on the last message whether the limit cut
 *  it (`truncated`) and that it is whole (`done`). */
export type QueryAnswer = { columns: string[]; rows: JsonValue[][]; truncated: boolean; done: boolean };

/** One StreamQuery message added to the answer so far (null before the first). Pure; a new answer each time. */
export function foldQuery(a: QueryAnswer | null, m: StreamQueryResponse): QueryAnswer {
  const rows = m.rows.map((l) => toJson(ListValueSchema, l) as JsonValue[]);
  return {
    columns: m.columns.length ? m.columns : (a?.columns ?? []),
    rows: a ? a.rows.concat(rows) : rows,
    truncated: m.truncated,
    done: m.done,
  };
}

/** When the lake last said it does not serve StreamQuery: until then RunQuery answers, asked again a minute later. */
let queryStreamUnservedAt = 0;

/** One read-only SELECT or WITH, its rows as DuckDB reads them (StreamQuery over the tab's stream): `on` hears the
 *  answer so far after each message; resolves with the whole one. A lake without StreamQuery answers through
 *  RunQuery, all at once. Fails as RunQuery does (an ApiError with the QueryFault when the lake says where). */
export async function askQuery(sql: string, limit: number, on: (a: QueryAnswer) => void, signal: AbortSignal): Promise<QueryAnswer> {
  if (Date.now() - queryStreamUnservedAt > SEARCH_RETRY_MS) {
    let a: QueryAnswer | null = null;
    // The SSE fallback carries the SQL in its query, as the route takes it; the socket sends it in the body.
    const q = { sql, limit };
    try {
      await streamOf({ rpc: "source_stream_query", path: address("query/stream", q), body: q }, StreamQueryResponseSchema, (m) => on((a = foldQuery(a, m))), signal);
      if (!a) throw new Error("the query stream ended before its first message");
      return a;
    } catch (e) {
      if (a || !unserved(e)) throw e;
      queryStreamUnservedAt = Date.now();
    }
  }
  const whole = { ...(await runQuery(sql, limit, signal)), done: true };
  on(whole);
  return whole;
}

export { backoffMs };

export type WatchOptions = KeepOpen & { connect?: Connect };

/** WatchSnapshots, kept open (`keepOpen`): `on` gets each manifest. Returns the stop function. */
export const watchSnapshots = (on: (w: WatchSnapshotsResponse) => void, opts: WatchOptions = {}): (() => void) =>
  keepOpen(opts.connect ?? connectSnapshots, on, opts);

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

/** WatchSyncJobs over the tab's stream, of `repo` or all: the whole list first (`reset`), then the new and
 *  changed jobs and the removed ids as they happen. It never ends by itself (`keepOpen` it). */
export const connectSyncJobs = (repo: string): WatchConnect<WatchSyncJobsResponse> =>
  connectWatch({ rpc: "source_watch_sync_jobs", path: address("sync-jobs/watch", { repo }), body: { repo } }, WatchSyncJobsResponseSchema);

// ahto's SecurityService (proto/ahto/security/v1, RFC 0009): the advisory feeds kept in the lake (OSV, CISA KEV,
// EPSS) and the search over them. Never kept: every sync moves them. Read-only; the page never syncs.
export type { Advisory, Facet, GetAdvisoryResponse, GetSourcesResponse, SearchAdvisoriesResponse, Source as AdvisorySource } from "./gen/ahto/security/v1/security_pb.ts";

/** A SearchAdvisories question; empty fields are left out. `severityMin` and `order` are the enum names'
 *  tails ("high", "epss"). */
export type AdvisoryQuery = {
  query?: string;
  ecosystem?: string;
  package?: string;
  severityMin?: string;
  kevOnly?: boolean;
  epssMin?: number;
  order?: string;
  pageSize?: number;
  pageToken?: string;
};

export const getSources = async (signal?: AbortSignal): Promise<GetSourcesResponse> =>
  parse(GetSourcesResponseSchema, await call<JsonValue>(address("sources", {}, "security"), { signal }));

export const advisoriesAddress = (q: AdvisoryQuery) =>
  address(
    "advisories",
    {
      query: q.query?.trim(),
      ecosystem: q.ecosystem,
      package: q.package,
      severity_min: q.severityMin ? `SEVERITY_${q.severityMin.toUpperCase()}` : undefined,
      kev_only: q.kevOnly ? "true" : undefined,
      epss_min: q.epssMin ? q.epssMin : undefined,
      order: q.order ? `ORDER_${q.order.toUpperCase()}` : undefined,
      page_size: q.pageSize,
      page_token: q.pageToken,
    },
    "security",
  );

export const searchAdvisories = async (q: AdvisoryQuery, signal?: AbortSignal): Promise<SearchAdvisoriesResponse> =>
  parse(SearchAdvisoriesResponseSchema, await call<JsonValue>(advisoriesAddress(q), { signal }));

export const getAdvisory = async (id: string, signal?: AbortSignal): Promise<GetAdvisoryResponse> =>
  parse(GetAdvisoryResponseSchema, await call<JsonValue>(`/v1/security/advisories/${encodeURIComponent(id)}`, { signal }));

// A repository's own security (chunk 50): its grade, the findings (a flaw in a package version its manifests
// pin) and the dependencies, all read by ahto at one commit; an empty commit is the default branch head.
export type { Dependency, Exposure, Finding, GetPostureResponse, ListDependenciesResponse, ListFindingsResponse, Manifest } from "./gen/ahto/security/v1/security_pb.ts";

/** The repository and commit a posture question is about. */
export type RepoAt = { repo: string; commit?: string };

export const postureAddress = (q: RepoAt) => address("posture", { repo: q.repo, commit: q.commit }, "security");

export const getPosture = async (q: RepoAt, signal?: AbortSignal): Promise<GetPostureResponse> =>
  parse(GetPostureResponseSchema, await call<JsonValue>(postureAddress(q), { signal }));

/** A ListFindings question; empty fields are left out; `severityMin` and `order` are the enum names' tails. */
export type FindingQuery = RepoAt & {
  severityMin?: string;
  kevOnly?: boolean;
  fixableOnly?: boolean;
  directOnly?: boolean;
  /** List the findings the server set aside (in tests, examples, generator folders) instead of the product's. */
  aside?: boolean;
  /** With aside: only the findings set aside for this reason (Finding.aside); none is every reason. */
  asideReason?: string;
  ecosystem?: string;
  query?: string;
  /** Finding kinds to keep (vulnerable_dependency, secret, …); none keeps every kind. */
  kinds?: readonly string[];
  order?: string;
  pageSize?: number;
  pageToken?: string;
};

export const findingsAddress = (q: FindingQuery) =>
  address(
    "findings",
    {
      repo: q.repo,
      commit: q.commit,
      severity_min: q.severityMin ? `SEVERITY_${q.severityMin.toUpperCase()}` : undefined,
      kev_only: q.kevOnly ? "true" : undefined,
      fixable_only: q.fixableOnly ? "true" : undefined,
      direct_only: q.directOnly ? "true" : undefined,
      aside: q.aside ? "true" : undefined,
      aside_reason: q.aside && q.asideReason ? q.asideReason : undefined,
      ecosystem: q.ecosystem,
      query: q.query?.trim(),
      kinds: q.kinds?.length ? [...q.kinds] : undefined,
      order: q.order ? `FINDING_ORDER_${q.order.toUpperCase()}` : undefined,
      page_size: q.pageSize,
      page_token: q.pageToken,
    },
    "security",
  );

export const listFindings = async (q: FindingQuery, signal?: AbortSignal): Promise<ListFindingsResponse> =>
  parse(ListFindingsResponseSchema, await call<JsonValue>(findingsAddress(q), { signal }));

/** A ListDependencies question; empty fields are left out. */
export type DependencyQuery = RepoAt & {
  ecosystem?: string;
  query?: string;
  directOnly?: boolean;
  vulnerableOnly?: boolean;
  pageSize?: number;
  pageToken?: string;
};

export const dependenciesAddress = (q: DependencyQuery) =>
  address(
    "dependencies",
    {
      repo: q.repo,
      commit: q.commit,
      ecosystem: q.ecosystem,
      query: q.query?.trim(),
      direct_only: q.directOnly ? "true" : undefined,
      vulnerable_only: q.vulnerableOnly ? "true" : undefined,
      page_size: q.pageSize,
      page_token: q.pageToken,
    },
    "security",
  );

export const listDependencies = async (q: DependencyQuery, signal?: AbortSignal): Promise<ListDependenciesResponse> =>
  parse(ListDependenciesResponseSchema, await call<JsonValue>(dependenciesAddress(q), { signal }));
