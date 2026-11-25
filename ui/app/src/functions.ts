// The lake's FunctionService over REST (proto/ahto/function/v1/service.proto,
// atlas/rfc/0007-functions-over-the-lake.md), through `call` in api.ts. Written for ahto on 2026-11-24
// (atlas/prd/0002-ahto-ui-code-browser.md, chunk 19).
//
// A function is a function.yaml and its WebAssembly module, kept by the server under the lake folder.
// Nothing here is cached: functions are added, replaced and removed while the page is open, and runs are
// the server's last 50 per function, in memory. Answers are parsed with the generated schemas, so int64
// fields arrive as bigint and a field this UI does not know yet is skipped.
//
// The pure helpers below (rows in and out, labels, error words, the blob match) are tested in
// test/functions.test.ts.
import type { JsonValue } from "@bufbuild/protobuf";
import { timestampMs } from "@bufbuild/protobuf/wkt";
import { ApiError, call, parse } from "./api.ts";
import { connectWatch, type Connect } from "./watch.ts";
import {
  ColumnType,
  ColumnTypeSchema,
  Trigger,
  type Batch,
  type Column,
  type Error as FnError,
} from "./gen/ahto/function/v1/function_pb.ts";
import {
  AddResponseSchema,
  CallResponseSchema,
  GetResponseSchema,
  GetRunResponseSchema,
  ListResponseSchema,
  ListRunsResponseSchema,
  WatchRunsResponseSchema,
  type AddResponse,
  type CallResponse,
  type FunctionInfo,
  type FunctionRun,
  type WatchRunsResponse,
} from "./gen/ahto/function/v1/service_pb.ts";

export { ColumnType, Trigger };
export type { AddResponse, Batch, CallResponse, Column, FnError, FunctionInfo, FunctionRun };

const at = (name: string) => `/v1/functions/${encodeURIComponent(name)}`;

/** The server keeps the last runs of each function in memory: this many, lost when it restarts. */
export const RUNS_KEPT = 50;
/** An upload's limits: a multipart form carries a module up to 64 MiB (service.proto, the gateway). */
export const UPLOAD_MAX_BYTES = 64 << 20;

export const listFunctions = async (signal?: AbortSignal): Promise<FunctionInfo[]> =>
  parse(ListResponseSchema, await call<JsonValue>("/v1/functions", { signal })).functions;

export async function getFunction(name: string, signal?: AbortSignal): Promise<FunctionInfo> {
  const f = parse(GetResponseSchema, await call<JsonValue>(at(name), { signal })).function;
  if (!f) throw new ApiError(`no function "${name}"`, 404, "not_found");
  return f;
}

/** Adds a function by upload: function.yaml and its module as a multipart form (the gateway's
 *  `manifest`, `module` and `replace` fields). A taken name is refused with already_exists unless `replace`. */
export async function addFunction(manifest: Blob, module: Blob, replace: boolean): Promise<AddResponse> {
  const form = new FormData();
  form.append("manifest", manifest, "function.yaml");
  form.append("module", module, module instanceof File ? module.name : "module.wasm");
  if (replace) form.append("replace", "true");
  return parse(AddResponseSchema, await call<JsonValue>("/v1/functions", { method: "POST", body: form }));
}

/** Adds a function from a folder on the server's own machine; refused (permission_denied) unless the
 *  server allows local folders, which it does only while it serves this machine alone. */
export async function addFunctionFolder(folder: string, replace: boolean): Promise<AddResponse> {
  return parse(
    AddResponseSchema,
    await call<JsonValue>("/v1/functions", {
      method: "POST",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({ folder, replace }),
    }),
  );
}

export const removeFunction = (name: string) => call<JsonValue>(at(name), { method: "DELETE" }).then(() => undefined);

export type CallInput = { repository: string; commit?: string; args?: Record<string, string>; rows?: Batch | null };

/** Calls a function over rows. A function that fails still answers 200, with `error` set and a failed run. */
export async function callFunction(name: string, input: CallInput, signal?: AbortSignal): Promise<CallResponse> {
  const body: Record<string, JsonValue> = { repository: input.repository };
  if (input.commit) body.commit_oid = input.commit;
  if (input.args && Object.keys(input.args).length) body.args = input.args;
  if (input.rows) body.rows = batchJson(input.rows);
  return parse(
    CallResponseSchema,
    await call<JsonValue>(`${at(name)}/call`, {
      method: "POST",
      headers: { "content-type": "application/json" },
      body: JSON.stringify(body),
      signal,
    }),
  );
}

export const listRuns = async (name: string, signal?: AbortSignal): Promise<FunctionRun[]> =>
  parse(ListRunsResponseSchema, await call<JsonValue>(`${at(name)}/runs`, { signal })).runs;

/** WatchRuns over the tab's stream: the runs kept, newest first (`reset`), then each new run as it ends. It
 *  starts over after a replace and drops with not_found when the function is removed. */
export const connectRuns = (name: string): Connect<WatchRunsResponse> =>
  connectWatch({ rpc: "function_watch_runs", path: `${at(name)}/runs/watch`, body: { name } }, WatchRunsResponseSchema);

/** The runs after one WatchRuns message: all of them on `reset`, else the new ones first, at most `RUNS_KEPT`. */
export function foldRuns(runs: FunctionRun[] | null, m: WatchRunsResponse): FunctionRun[] {
  if (m.reset) return m.runs;
  const fresh = new Set(m.runs.map((r) => r.id));
  return [...m.runs, ...(runs ?? []).filter((r) => !fresh.has(r.id))].slice(0, RUNS_KEPT);
}

export async function getRun(name: string, id: string, signal?: AbortSignal): Promise<FunctionRun> {
  const r = parse(GetRunResponseSchema, await call<JsonValue>(`${at(name)}/runs/${encodeURIComponent(id)}`, { signal })).run;
  if (!r) throw new ApiError(`no run "${id}" of ${name}`, 404, "not_found");
  return r;
}

// ——— Rows in and out ———

/** The wire name of a column type, as the server's JSON writes it. */
const typeName = (t: ColumnType) => ColumnTypeSchema.value[t]?.name ?? "COLUMN_TYPE_UNSPECIFIED";

/** A Batch as the gateway's JSON wants it: snake case, int64 as strings, only the value list a type uses. */
export function batchJson(b: Batch): JsonValue {
  return {
    rows: String(b.rows),
    columns: b.columns.map((c) => {
      const col: Record<string, JsonValue> = { name: c.name, type: typeName(c.type) };
      if (c.strings.length) col.strings = c.strings;
      if (c.ints.length) col.ints = c.ints.map(String);
      if (c.floats.length) col.floats = c.floats;
      if (c.bools.length) col.bools = c.bools;
      if (c.nulls.length) col.nulls = c.nulls;
      return col;
    }),
  };
}

/** Input rows as text, one array per column the manifest names, made a Batch of varchar columns.
 *  FunctionInfo names the input columns but not their types; every input column the lake fills today
 *  (blob_oid, commit_oid, path) is text, so the UI sends varchar. Short columns are padded as nulls. */
export function inputBatch(columns: string[], values: string[][]): Batch {
  const rows = Math.max(0, ...values.map((v) => v.length));
  return {
    rows: BigInt(rows),
    columns: columns.map((name, i) => {
      const v = values[i] ?? [];
      const strings = Array.from({ length: rows }, (_, r) => v[r] ?? "");
      const nulls = Array.from({ length: rows }, (_, r) => r >= v.length);
      return {
        name,
        type: ColumnType.VARCHAR,
        strings,
        ints: [],
        floats: [],
        bools: [],
        blobs: [],
        nulls: nulls.some(Boolean) ? nulls : [],
      } as unknown as Column;
    }),
  } as unknown as Batch;
}

export type Cell = string | null;
/** A Batch as a table: column names, and rows of display text (null where the row is null). Numbers are
 *  written whole (int64 as its decimal digits), blobs by their size. */
export function batchTable(b: Batch | undefined | null): { columns: string[]; types: ColumnType[]; rows: Cell[][] } {
  if (!b) return { columns: [], types: [], rows: [] };
  const n = Number(b.rows);
  const rows: Cell[][] = Array.from({ length: n }, () => []);
  for (const c of b.columns) {
    for (let r = 0; r < n; r++) rows[r].push(c.nulls[r] ? null : cellText(c, r));
  }
  return { columns: b.columns.map((c) => c.name), types: b.columns.map((c) => c.type), rows };
}

function cellText(c: Column, r: number): string {
  switch (c.type) {
    case ColumnType.VARCHAR:
      return c.strings[r] ?? "";
    case ColumnType.INT32:
    case ColumnType.INT64:
      return c.ints[r] === undefined ? "" : String(c.ints[r]);
    case ColumnType.FLOAT64:
      return c.floats[r] === undefined ? "" : String(c.floats[r]);
    case ColumnType.BOOLEAN:
      return c.bools[r] === undefined ? "" : c.bools[r] ? "true" : "false";
    case ColumnType.BLOB:
      return c.blobs[r] === undefined ? "" : `${c.blobs[r].length} bytes`;
    default:
      return c.strings[r] ?? (c.ints[r] !== undefined ? String(c.ints[r]) : "");
  }
}

// ——— Words ———

/** What makes a function run, in a person's words. */
export function triggerText(t: Trigger): string {
  switch (t) {
    case Trigger.COMMIT:
      return "Every new commit";
    case Trigger.BLOB:
      return "Every new file version";
    case Trigger.SNAPSHOT:
      return "Every snapshot";
    case Trigger.VIEW:
      return "When a view opens";
    case Trigger.CALL:
      return "When called";
    default:
      return "Not set";
  }
}

/** The manifest's own word for a trigger (on_blob …), for the mono fact line. */
export function triggerWord(t: Trigger): string {
  return (
    { [Trigger.COMMIT]: "on_commit", [Trigger.BLOB]: "on_blob", [Trigger.SNAPSHOT]: "on_snapshot", [Trigger.VIEW]: "on_view", [Trigger.CALL]: "on_call" } as Record<number, string>
  )[t] ?? "unset";
}

/** A column type as SQL writes it: varchar, int32 … */
export function typeText(t: ColumnType): string {
  const n = ColumnTypeSchema.value[t]?.name ?? "";
  return n.replace(/^COLUMN_TYPE_/, "").toLowerCase() || "?";
}

/** A version ("sha256:<hex>") cut to its first 12 hex digits. */
export const shortVersion = (v: string) => v.replace(/^sha256:/, "").slice(0, 12);

/** When it was added, in milliseconds, or 0. */
export const addedMs = (f: FunctionInfo) => (f.addedAt ? timestampMs(f.addedAt) : 0);
export const startedMs = (r: FunctionRun) => (r.startedAt ? timestampMs(r.startedAt) : 0);

const FAILED: Record<string, string> = {
  permission_denied: "It called something its manifest does not grant.",
  deadline_exceeded: "It ran past its deadline and was stopped.",
  out_of_memory: "It used more memory than its limit.",
  trap: "The module crashed (a WebAssembly trap).",
  bad_output: "Its output did not match the columns its manifest names.",
  bad_input: "The input rows do not have the columns it reads.",
  not_found: "Something it asked for is not in the lake.",
  unavailable: "The lake could not serve what it asked for just then; try again.",
};

/** One plain line on why a function's run failed; the function's own message is shown beside it. */
export const failureText = (e: Pick<FnError, "code"> | null | undefined) =>
  e ? (FAILED[e.code] ?? `It reported “${e.code || "an error"}”.`) : "";

/** One plain line on a refused request (Add, Remove, Call), keyed by the gateway's code and status. The
 *  server's own message is shown under it, so this says what it means and what to do. */
export function refusalText(e: unknown): string {
  if (!(e instanceof ApiError)) return e instanceof Error ? e.message : String(e);
  switch (e.code) {
    case "already_exists":
      return "A function of that name is already here. Replace it, or rename it in function.yaml.";
    case "permission_denied":
      return "This server does not add functions from a folder on its disk. Upload the files instead.";
    case "not_found":
      return "It is not on the server any more.";
    case "invalid_argument":
      return "The server could not use what was sent.";
    case "resource_exhausted":
      return "That is more than the server takes in one request.";
    case "unavailable":
      return "The server is not answering; try again.";
  }
  if (e.status === 413) return "That is more than the server takes in one request (a module up to 64 MiB).";
  if (e.status === 403) return "The server refused it.";
  if (e.status >= 500) return "The server failed while doing it.";
  return e.message;
}

/** The server's message without gRPC's "rpc error: code = X desc = " wrapper, which some answers carry. */
export { serverText } from "./api.ts";

// ——— Which files a blob function takes ———

export type Candidate = { path: string; oid: string; size: number; language: string };

/** Whether a manifest path pattern matches a file's path, as Go's path.Match does (the server checks the
 *  patterns with it, src/function/manifest.go): `*` is any run within one folder, `?` one character,
 *  `[a-z]` and `[^a-z]` a class, `\\` escapes. The whole path must match. */
export function pathMatches(pattern: string, path: string): boolean {
  let re = "";
  for (let i = 0; i < pattern.length; i++) {
    const ch = pattern[i];
    if (ch === "*") re += "[^/]*";
    else if (ch === "?") re += "[^/]";
    else if (ch === "\\" && i + 1 < pattern.length) re += escapeRe(pattern[++i]);
    else if (ch === "[") {
      const close = pattern.indexOf("]", i + 2);
      if (close < 0) return false; // the server refuses such a pattern
      const body = pattern.slice(i + 1, close);
      re += body.startsWith("^") ? `[^/${body.slice(1).replace(/\\/g, "\\\\")}]` : `[${body.replace(/\\/g, "\\\\")}]`;
      i = close;
    } else re += escapeRe(ch);
  }
  try {
    return new RegExp(`^${re}$`).test(path);
  } catch {
    return false;
  }
}
const escapeRe = (c: string) => c.replace(/[.*+?^${}()|[\]\\/]/g, "\\$&");

/** The files a blob function would take, from a tree walk: its languages (any case), paths and size. */
export function matchFiles(f: Pick<FunctionInfo, "matchLanguages" | "matchPaths" | "matchMaxBytes">, files: Candidate[]): Candidate[] {
  const langs = new Set(f.matchLanguages.map((l) => l.toLowerCase()));
  const max = Number(f.matchMaxBytes ?? 0n);
  return files.filter(
    (e) =>
      (!langs.size || langs.has(e.language.toLowerCase())) &&
      (!max || e.size <= max) &&
      (!f.matchPaths.length || f.matchPaths.some((p) => pathMatches(p, e.path))),
  );
}
