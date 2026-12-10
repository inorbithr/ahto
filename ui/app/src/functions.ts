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
import { ApiError, call, parse, refusalReason } from "./api.ts";
import { connectWatch, type Connect } from "./watch.ts";
import { escapeRe } from "./format.ts";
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
  type Param,
  type WatchRunsResponse,
} from "./gen/ahto/function/v1/service_pb.ts";
import type { Operation } from "./openapi.ts";

export { ColumnType, Trigger };
export type { AddResponse, Batch, CallResponse, Column, FnError, FunctionInfo, FunctionRun, Param };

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

/** A Call's JSON body, as callFunction sends it and the request samples show it. */
export function callBody(input: CallInput): Record<string, JsonValue> {
  const body: Record<string, JsonValue> = { repository: input.repository };
  if (input.commit) body.commit_oid = input.commit;
  if (input.args && Object.keys(input.args).length) body.args = input.args;
  if (input.rows) body.rows = batchJson(input.rows);
  return body;
}

/** FunctionService.Call as the API explorer describes a route, so a function's Try it shows the same request
 *  as code (RequestCode in views/docs-api.tsx). Written out here because a gateway that refuses Call, like
 *  the public demo, leaves it out of its OpenAPI document. */
export const CALL_OP: Operation = {
  method: "POST",
  path: "/v1/functions/{name}/call",
  tag: "function",
  name: "Call",
  canonical: "function.FunctionService.Call",
  short: "function.Call",
  tool: "function_call",
  full: "ahto.function.v1.FunctionService.Call",
  description: "Runs a function once and answers with its rows.",
  params: [{ in: "path", name: "name", required: true, schema: { type: "string" } }],
  stream: false,
  served: true,
  reason: "",
};

/** Calls a function over rows. A function that fails still answers 200, with `error` set and a failed run. */
export async function callFunction(name: string, input: CallInput, signal?: AbortSignal): Promise<CallResponse> {
  const body = callBody(input);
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

/** A Batch as the gateway's JSON wants it: snake case, int64 and uint64 as strings, only the value list a type uses. */
export function batchJson(b: Batch): JsonValue {
  return {
    rows: String(b.rows),
    columns: b.columns.map((c) => {
      const col: Record<string, JsonValue> = { name: c.name, type: typeName(c.type) };
      if (c.strings.length) col.strings = c.strings;
      if (c.ints.length) col.ints = c.ints.map(String);
      if (c.uints.length) col.uints = c.uints.map(String);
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
        uints: [],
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
 *  written whole (int64 and uint64 as their decimal digits), blobs by their size. */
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
    case ColumnType.UINT64:
      return c.uints[r] === undefined ? "" : String(c.uints[r]);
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
  const said = refusalReason(e);
  if (said) return said;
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

// ——— Built-ins and their params ———

/** A built-in is SQL the server ships, not a module: it takes a repository, a commit and args, never rows,
 *  and cannot be replaced or removed. */
export const isBuiltin = (f: Pick<FunctionInfo, "kind">) => f.kind === "builtin";

/** The args a params form sends: each value trimmed, an empty optional one left out so the server's default
 *  applies, and what is wrong with the rest (a missing required value, an int that is not one, a choice
 *  that is not offered). */
export function argsFrom(params: Param[], values: Record<string, string>): { args: Record<string, string>; problems: string[] } {
  const args: Record<string, string> = {};
  const problems: string[] = [];
  for (const p of params) {
    const v = (values[p.name] ?? "").trim();
    if (!v) {
      if (p.required) problems.push(`${p.name} is needed`);
      continue;
    }
    if (p.type === "int" && !/^-?\d+$/.test(v)) problems.push(`${p.name} wants a whole number`);
    else if (p.type === "choice" && p.choices.length && !p.choices.includes(v)) problems.push(`${p.name} wants one of ${p.choices.join(", ")}`);
    args[p.name] = v;
  }
  return { args, problems };
}

// ——— The manifest designer ———
// A function.yaml built from a form, checked the way the server checks it on Add (src/function/manifest.go,
// check), so a mistake shows while it is typed. The server checks it again when the function is added.

export const TRIGGER_WORDS = ["on_blob", "on_commit", "on_snapshot", "on_view", "on_call"] as const;
export type TriggerWord = (typeof TRIGGER_WORDS)[number];
export const COLUMN_TYPES = ["varchar", "int32", "int64", "uint64", "float64", "boolean", "blob"] as const;
export type ColumnWord = (typeof COLUMN_TYPES)[number];
export const GRANT_WORDS = ["blobs", "sql"] as const;
export type GrantWord = (typeof GRANT_WORDS)[number];
/** The limits a form offers: the server's defaults first (64MiB, 5s), all inside what it allows. */
export const MEMORY_CHOICES = ["64MiB", "16MiB", "128MiB", "256MiB", "512MiB", "1GiB"];
export const DEADLINE_CHOICES = ["5s", "1s", "30s", "1m", "5m", "10m"];

export type ManifestColumn = { name: string; type: ColumnWord };
export type ManifestSpec = {
  name: string;
  trigger: TriggerWord;
  /** on_blob only: languages and path globs, comma separated, and a size such as 1MiB. */
  languages: string;
  paths: string;
  maxBytes: string;
  /** Input column names; the lake fills them as text. */
  input: string[];
  output: ManifestColumn[];
  grants: GrantWord[];
  memory: string;
  deadline: string;
  batchRows: string;
};

/** The column that keys each row: blob_oid for on_blob, commit_oid for on_commit (manifest.go, IDColumn). */
export const idColumn = (t: TriggerWord) => (t === "on_blob" ? "blob_oid" : t === "on_commit" ? "commit_oid" : "");

/** A first manifest for a trigger: the key column in and out, and one count, as todo_count does. */
export function starterSpec(trigger: TriggerWord = "on_blob", name = "my_function"): ManifestSpec {
  const id = idColumn(trigger);
  return {
    name,
    trigger,
    languages: trigger === "on_blob" ? "go" : "",
    paths: "",
    maxBytes: trigger === "on_blob" ? "1MiB" : "",
    input: id ? [id] : [],
    output: [...(id ? [{ name: id, type: "varchar" as const }] : []), { name: "count", type: "int64" }],
    grants: trigger === "on_blob" ? ["blobs"] : trigger === "on_call" ? ["sql"] : [],
    memory: MEMORY_CHOICES[0]!,
    deadline: DEADLINE_CHOICES[0]!,
    batchRows: "4096",
  };
}

const NAME = /^[a-z][a-z0-9_]{0,62}$/;
const list = (s: string) =>
  s
    .split(",")
    .map((x) => x.trim())
    .filter(Boolean);
const twice = (xs: string[]) => xs.find((x, i) => xs.indexOf(x) !== i);

/** A size as the manifest writes it: bytes, or a number with KiB, MiB or GiB (manifest.go, ParseBytes). */
export function parseBytes(s: string): number | null {
  const m = /^(\d+)\s*(KiB|MiB|GiB)?$/.exec(s.trim());
  if (!m) return null;
  return Number(m[1]) * ({ KiB: 1 << 10, MiB: 1 << 20, GiB: 1 << 30 }[m[2] ?? ""] ?? 1);
}

/** What the server would refuse in this manifest, in its own words where it has them. */
export function manifestProblems(m: ManifestSpec): string[] {
  const bad: string[] = [];
  if (!NAME.test(m.name)) bad.push("The name wants lower case letters, digits and _, starting with a letter.");
  if (m.trigger === "on_blob") {
    if (m.maxBytes.trim() && parseBytes(m.maxBytes) === null) bad.push("The size limit wants bytes, or a number with KiB, MiB or GiB.");
    for (const p of list(m.paths)) if ((p.match(/\[/g)?.length ?? 0) !== (p.match(/\]/g)?.length ?? 0)) bad.push(`The path pattern “${p}” has an unclosed [.`);
  }
  const inputs = m.input.map((c) => c.trim()).filter(Boolean);
  for (const c of inputs) if (!NAME.test(c)) bad.push(`The input column “${c}” wants lower case letters, digits and _.`);
  const dupIn = twice(inputs);
  if (dupIn) bad.push(`The input column ${dupIn} is named twice.`);
  const outs = m.output.map((c) => c.name.trim());
  if (!outs.some(Boolean)) bad.push("It needs at least one output column.");
  for (const c of outs) if (c && !NAME.test(c)) bad.push(`The output column “${c}” wants lower case letters, digits and _.`);
  if (outs.some((c) => !c)) bad.push("An output column has no name.");
  const dupOut = twice(outs.filter(Boolean));
  if (dupOut) bad.push(`The output column ${dupOut} is named twice.`);
  const id = idColumn(m.trigger);
  if (id) {
    if (!inputs.includes(id)) bad.push(`An ${m.trigger} function reads ${id}: add it to the input columns.`);
    if (!m.output.some((c) => c.name.trim() === id && c.type === "varchar")) bad.push(`An ${m.trigger} function writes ${id} as varchar, so each row maps to its input.`);
  }
  const rows = Number(m.batchRows);
  if (!/^\d+$/.test(m.batchRows.trim()) || rows < 1 || rows > 1 << 20) bad.push("Rows per batch wants a whole number from 1 to 1048576.");
  return bad;
}

/** The manifest as function.yaml. The output table is left to its default, fn_<name>. */
export function manifestYaml(m: ManifestSpec): string {
  const flow = (xs: string[]) => `[${xs.join(", ")}]`;
  const lines = [`name: ${m.name}`, `module: ${m.name}.wasm`, `trigger: ${m.trigger}`];
  const match: string[] = [];
  if (m.trigger === "on_blob") {
    if (list(m.languages).length) match.push(`language: ${flow(list(m.languages))}`);
    if (list(m.paths).length) match.push(`paths: ${flow(list(m.paths).map((p) => JSON.stringify(p)))}`);
    if (m.maxBytes.trim()) match.push(`max_bytes: ${m.maxBytes.trim()}`);
  }
  const inputs = m.input.map((c) => c.trim()).filter(Boolean);
  if (match.length || inputs.length) {
    lines.push("input:");
    if (match.length) lines.push(`  match: { ${match.join(", ")} }`);
    if (inputs.length) lines.push(`  columns: ${flow(inputs)}`);
  }
  lines.push("output:", `  columns: { ${m.output.map((c) => `${c.name.trim()}: ${c.type}`).join(", ")} }`);
  if (m.grants.length) lines.push(`grants: ${flow(m.grants)}`);
  lines.push(`limits: { memory: ${m.memory}, deadline_per_batch: ${m.deadline}, batch_rows: ${m.batchRows.trim()} }`);
  return lines.join("\n") + "\n";
}

const GO_ADD: Record<ColumnWord, [string, string]> = {
  varchar: ["AddStrings", "[]string"],
  int32: ["AddInt32", "[]int64"],
  int64: ["AddInt64", "[]int64"],
  uint64: ["AddUint64", "[]uint64"],
  float64: ["AddFloat64", "[]float64"],
  boolean: ["AddBool", "[]bool"],
  blob: ["AddBlob", "[][]byte"],
};

/** A main.go to start from: it reads the input rows, fills one slice per output column and returns them. The
 *  guest package lives in ahto's source (src/function/guest); its import path is the reader's own. */
export function goStarter(m: ManifestSpec): string {
  const id = idColumn(m.trigger);
  const outs = m.output.filter((c) => c.name.trim());
  const goName = (s: string) => s.replace(/_([a-z0-9])/g, (_, c: string) => c.toUpperCase());
  const body: string[] = [];
  for (const c of outs) body.push(`\tvar ${goName(c.name)} ${GO_ADD[c.type][1]}`);
  if (id) {
    body.push(`\tfor _, ${goName(id)}In := range req.Rows.Strings(${JSON.stringify(id)}) {`);
    if (m.grants.includes("blobs") && id === "blob_oid") {
      body.push("\t\tdata, err := host.ReadBlob(blobOidIn)", "\t\tif err != nil {", "\t\t\treturn nil, err", "\t\t}", "\t\t_ = data // look at the file's bytes here");
    }
    for (const c of outs) {
      const v = c.name === id ? `${goName(id)}In` : { varchar: `""`, int32: "0", int64: "0", uint64: "0", float64: "0", boolean: "false", blob: "nil" }[c.type];
      body.push(`\t\t${goName(c.name)} = append(${goName(c.name)}, ${v})`);
    }
    body.push("\t}");
  } else {
    if (m.grants.includes("sql")) {
      body.push('\trows, err := host.Query("SELECT count(*) AS n FROM commits", 1)', "\tif err != nil {", "\t\treturn nil, err", "\t}", '\thost.Log("%d rows", rows.Ints("n"))');
    }
    body.push(`\thost.Log("called on %s at %s with %v", req.Repository, req.CommitOID, req.Args)`);
  }
  const ret = outs.map((c) => `\t\t${GO_ADD[c.type][0]}(${JSON.stringify(c.name)}, ${goName(c.name)})`);
  return [
    `// Command ${m.name} is a function over the lake. Build it with`,
    "//",
    `//\tGOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared -o ${m.name}.wasm .`,
    "package main",
    "",
    "import (",
    "\t// The guest package in ahto's source (src/function/guest), under your checkout's module path.",
    '\t"<ahto module>/src/function/guest"',
    ")",
    "",
    "func init() { guest.Handle(run) }",
    "",
    "func run(req *guest.Request, host guest.Host) (*guest.Batch, error) {",
    ...body,
    `\treturn new(guest.Batch).${ret.length ? "\n" + ret.join(".\n") : ""}, nil`,
    "}",
    "",
    "func main() {}",
    "",
  ].join("\n");
}
