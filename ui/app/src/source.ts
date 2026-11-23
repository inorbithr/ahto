// The lake's SourceService over REST (proto/ahto/source/v1/source.proto, atlas/rfc/0005-code-browser-api.md),
// through `call` in api.ts. Written for ahto on 2026-11-23 (atlas/prd/0002-ahto-ui-code-browser.md).
//
// Every answer is parsed with the generated schema (src/gen, `mise run ui:proto`), so int64 fields
// arrive as bigint and a field the UI does not know yet is ignored. Every rpc but ListRepositories,
// Resolve and WatchSnapshots takes a full commit id, so its answer never changes: it is kept in memory
// for the tab's life by its address, and a second visit, or a second caller while the first is in
// flight, costs no request. A ref is resolved once, and the repositories are listed once, until
// `forgetRefs` (Reload, or a new snapshot from WatchSnapshots).
import { fromJson, type DescMessage, type JsonValue, type MessageShape } from "@bufbuild/protobuf";
import { API, call, callText } from "./api.ts";
import { isCommitId } from "./code-route.ts";
import {
  GetCommitResponseSchema,
  GetFileResponseSchema,
  GetTreeResponseSchema,
  ListHistoryResponseSchema,
  ListRepositoriesResponseSchema,
  ResolveResponseSchema,
  WatchSnapshotsResponseSchema,
  type GetCommitResponse,
  type GetFileResponse,
  type GetTreeResponse,
  type ListHistoryResponse,
  type Repository,
  type ResolveResponse,
  type TreeEntry,
  type WatchSnapshotsResponse,
} from "./gen/ahto/source/v1/source_pb.ts";

export type { CommitSummary, FileChange, Repository, TreeEntry } from "./gen/ahto/source/v1/source_pb.ts";
export type { GetCommitResponse, GetFileResponse, GetTreeResponse, ListHistoryResponse, ResolveResponse };

/** The server may be newer than this UI: a field it adds is skipped, not an error. */
const parse = <D extends DescMessage>(schema: D, json: JsonValue) => fromJson(schema, json, { ignoreUnknownFields: true });

/** `/v1/source/tree?repo=...&commit=...`; empty values are left out. */
export function address(rpc: string, q: Record<string, string | number | undefined>): string {
  const p = new URLSearchParams();
  for (const [k, v] of Object.entries(q)) if (v !== undefined && v !== "") p.set(k, String(v));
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
  kept.clear();
  refs.clear();
  repositories = null;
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

/** A branch, tag, HEAD ("" is HEAD) or full commit id, resolved once per tab. */
export function resolve(repo: string, rev: string): Promise<ResolveResponse> {
  const key = `${repo}\u0000${rev}`;
  const had = refs.get(key);
  if (had) return had;
  const p = call<JsonValue>(address("resolve", { repo, rev })).then((j) => parse(ResolveResponseSchema, j));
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

export const listHistory = (repo: string, commit: string, path: string, pageToken = "", limit = 50): Promise<ListHistoryResponse> =>
  immutable(ListHistoryResponseSchema, address("history", { repo, commit, path, page_token: pageToken, limit }));

export const getCommit = (repo: string, commit: string): Promise<GetCommitResponse> =>
  immutable(GetCommitResponseSchema, address("commit", { repo, commit }));

/** `raw_url` from GetFile is relative to the gateway; the browser reaches it through /api. */
export const rawHref = (rawUrl: string) => `${API}${rawUrl}`;

/** A file's text from /raw, kept by its address (which holds the blob id, so it never changes). */
export const getText = (rawUrl: string): Promise<string> => once(`raw ${rawUrl}`, () => callText(rawUrl));

/** WatchSnapshots as server-sent events: `on` gets each manifest; returns the stop function. */
export function watchSnapshots(on: (w: WatchSnapshotsResponse) => void, onError?: () => void): () => void {
  const es = new EventSource(`${API}${address("snapshots/watch", {})}`);
  es.onmessage = (e) => {
    try {
      on(parse(WatchSnapshotsResponseSchema, JSON.parse(e.data) as JsonValue));
    } catch {
      /* one bad event is skipped */
    }
  };
  if (onError) es.onerror = onError;
  return () => es.close();
}

/** A folder's entries as a forge lists them: folders first, then by name, ignoring case. */
export const sortEntries = (entries: TreeEntry[]) =>
  entries.slice().sort((a, b) => (a.kind === "tree" ? 0 : 1) - (b.kind === "tree" ? 0 : 1) || a.name.localeCompare(b.name, "en", { sensitivity: "base" }));

/** The README shown under a folder: a Markdown one before a plain one. */
export function readmeOf(entries: TreeEntry[]): TreeEntry | undefined {
  const all = entries.filter((e) => e.kind === "file" && /^readme(\.(md|markdown|mdown|txt|rst))?$/i.test(e.name));
  return all.find((e) => /\.(md|markdown|mdown)$/i.test(e.name)) ?? all[0];
}
