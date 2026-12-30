// The gateway, through the dev server's /api proxy (vite.config.ts strips the prefix). The shapes are the
// gateway's own: GET /healthz and GET /readyz (src/protocol/http.go), and the base service's REST routes
// GET /v1/base/info and GET /v1/base/services (proto/ahto/base/v1/base.proto). `call` and `useLoad` have
// no live topics, only an optional poll (2026-11-23).
import { fromJson, type DescMessage, type JsonValue, type MessageShape } from "@bufbuild/protobuf";
import { useEffect, useRef, useState } from "react";
import { perFrame } from "./frame.ts";
import type { ParsedLanguage } from "./code-graph.ts";
import { abortable } from "./abortable.ts";
import { pageProtocols, withPagePart } from "./page-part.ts";
import { writeToken } from "./write-token.ts";
import { gatewayDown, gatewayUp, holdForRetry, isRead, ReadTimedOut, retryable, timedSignal, useOutageEpoch, waitOutTick } from "./outage.ts";

export const API = "/api";

export type Health = { status: string };
/** The header a write carries the gateway's write token in (src/protocol); on `/ws` it is the auth frame. The one
 *  spelling: openapi.ts's samples read it too. */
export const WRITE_HEADER = "Ahto-Write";

/** GET /v1/base/info. Snake case, every field present (protojson with UseProtoNames and EmitUnpopulated).
 *  commit and build_time are empty when the build did not stamp them (scripts/build.sh, go run). */
export type Info = {
  version: string;
  environment: string;
  go_version: string;
  os: string;
  arch: string;
  started_at: string;
  commit: string;
  build_time: string;
  listen: string;
  allow_remote: boolean;
  tls: boolean;
  surfaces: { name: string; path: string }[];
  /** Public mode (AHTO_PUBLIC): failures come back as one generic line, without where or why. */
  public?: boolean;
  /** The gateway is this machine's own: it listens on loopback, with allow_remote and public off. Only then is
   *  `listen` worth showing as "This Mac"; elsewhere it is a server. Older gateways leave it out. */
  local?: boolean;
  /** The rpcs the gateway refuses, by full proto name (RPC below), sorted. The read-only demo refuses adding,
   *  syncing and removing repositories and functions. Older gateways leave it out: they refuse none. */
  denied_rpcs?: string[];
  /** Every change needs the write token and the page is not handed it (allow_remote on, sign-in off, a token set).
   *  Ask `writesNeedToken`, not this. Older gateways leave it out. */
  writes_need_token?: boolean;
  /** The languages this build parses, each with its parser and extensions (".c", ".h"). Older gateways leave it out. */
  parsed_languages?: ParsedLanguage[];
};
export type Backend = { name: string; address: string; services: string[]; ready: boolean; error: string };
export type Services = { backends: Backend[] };

/** A JSON call's body; throws an ApiError with the server's `error` or `message` line, or the status, on a failed status. */
export async function call<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await send(path, { ...init, headers: { accept: "application/json", ...init?.headers } });
  return (await res.json()) as T;
}

/** A text body, such as a file's bytes from /raw (src/source.ts); fails the same way as `call`. */
export async function callText(path: string, init?: RequestInit): Promise<string> {
  return (await send(path, init)).text();
}

/** A whole body with the media type the server gave it, such as a picture from /raw; fails the same way as `call`. */
export async function callBlob(path: string, init?: RequestInit): Promise<Blob> {
  return (await send(path, init)).blob();
}

/** A binary body of media type `type` (an Arrow stream under /arrow/v1/), handed to `chunk` as it arrives, so
 *  the caller reads it while the rest downloads. Fails the same way as `call`; an answer of another type (a
 *  host that does not serve the route, such as a page's fallback) fails as unserved. */
export async function callBytes(path: string, type: string, chunk: (b: Uint8Array) => void, init?: RequestInit): Promise<void> {
  const res = await send(path, { ...init, headers: { accept: type, ...init?.headers } });
  const got = res.headers.get("content-type") ?? "";
  if (!got.startsWith(type)) {
    await res.body?.cancel();
    throw new ApiError(`no route matches ${path}: the answer is ${got || "untyped"}, not ${type}`, 404, "not_found");
  }
  if (!res.body) return chunk(new Uint8Array(await res.arrayBuffer()));
  const r = res.body.getReader();
  for (;;) {
    const { done, value } = await r.read();
    if (done) return;
    chunk(value);
  }
}

/** A failed call: the server's line as the message, with the HTTP status and the gateway's stable `code`
 *  (already_exists, not_found, invalid_argument, permission_denied …) when the body carried one. */
export class ApiError extends Error {
  readonly status: number;
  readonly code: string;
  /** Where and why a query failed, when the server said (proto ahto.source.v1.QueryError; never in public mode). */
  readonly query?: QueryFault;
  /** The body's `details` as sent (google.rpc.Status: objects with an `@type`), [] when none. */
  readonly details: unknown[];
  /** The page sent its write token on this call and the gateway refused it, so the page forgot it (write-token.ts). */
  tokenForgotten = false;
  constructor(message: string, status: number, code = "", query?: QueryFault, details: unknown[] = []) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.code = code;
    this.query = query;
    this.details = details;
  }
}

/** A query the lake refused: DuckDB's kind (parser, binder, catalog, conversion …), its own line, and the spot in
 *  the SQL as sent, a UTF-16 index (so a JS string index) with its length, 0 when unknown. No position when
 *  DuckDB named none. */
export type QueryFault = { kind: string; message: string; position?: number; length: number };

const QUERY_ERROR = "ahto.source.v1.QueryError";

/** The QueryError among a failure body's `details`, if one is there and well formed. */
export function queryFault(details: unknown): QueryFault | undefined {
  if (!Array.isArray(details)) return undefined;
  for (const d of details as Record<string, unknown>[]) {
    if (!d || typeof d !== "object" || typeof d["@type"] !== "string" || !d["@type"].endsWith(QUERY_ERROR)) continue;
    const kind = typeof d.kind === "string" ? d.kind : "";
    const message = typeof d.message === "string" ? d.message : "";
    if (!kind && !message) continue;
    const pos = typeof d.position === "number" && Number.isInteger(d.position) && d.position >= 0 ? d.position : undefined;
    const length = typeof d.length === "number" && Number.isInteger(d.length) && d.length > 0 ? d.length : 0;
    return { kind, message, position: pos, length };
  }
  return undefined;
}

/** The server's own line of a failure, without the gRPC wrapper ("rpc error: code = X desc = ") or the
 *  lake's "invalid: " lead the gateway passes through (both seen on 2026-11-24). */
/** A gateway answer as its message. The server may be newer than this UI: a field it adds is skipped, not an
 *  error. */
export const parse = <D extends DescMessage>(schema: D, json: JsonValue) => fromJson(schema, json, { ignoreUnknownFields: true });

const RFC3339 = /^([0-9]{4})-([0-9]{2})-([0-9]{2})T([0-9]{2}):([0-9]{2}):([0-9]{2})(?:\.([0-9]{1,9}))?(?:Z|([+-][0-9][0-9]:[0-9][0-9]))$/;

/** A protobuf JSON Timestamp (RFC 3339) as epoch ms, the number `timestampMs` gives for the message `parse` makes of
 *  it: whole seconds from the date, the fraction rounded to a millisecond. A string that is no timestamp throws, as
 *  `parse` does. For answers read with no schema copy (`plain` in source.ts). */
export function jsonTimestampMs(json: string): number {
  const m = RFC3339.exec(json);
  const ms = m && Date.parse(`${m[1]}-${m[2]}-${m[3]}T${m[4]}:${m[5]}:${m[6]}${m[8] ?? "Z"}`);
  if (ms === null || Number.isNaN(ms) || ms < -62135596800000 || ms > 253402300799000) throw new Error(`invalid RFC 3339 timestamp: ${json}`);
  const nanos = m![7] ? Number("1" + m![7].padEnd(9, "0")) - 1e9 : 0;
  return ms + Math.round(nanos / 1e6);
}

/** The gateway answers this for a route or rpc it does not serve yet (an rpc of a backend that has not rolled
 *  out): "no route matches" over HTTP (src/protocol/http.go), "no rpc has the name" over /ws
 *  (src/protocol/ws.go). Only then does the UI read it another way. */
export const unserved = (e: unknown) => /no route matches|no rpc has the name|has no format/i.test(e instanceof Error ? e.message : String(e));

export const serverText = (e: unknown) =>
  (e instanceof Error ? e.message : String(e)).replace(/^rpc error: code = \w+ desc = /, "").replace(/^invalid: /, "");

/** The `ErrorInfo` of a refused write (google.rpc.ErrorInfo, domain "ahto", src/protocol/reason.go): its `reason`, or "" when
 *  the failure has none (an older gateway, another domain, any other refusal). The page keys on this, never on the message. */
export function errorReason(e: unknown): string {
  if (!(e instanceof ApiError)) return "";
  for (const d of e.details as Record<string, unknown>[]) {
    if (d && typeof d === "object" && typeof d["@type"] === "string" && d["@type"].endsWith("google.rpc.ErrorInfo") && d.domain === "ahto" && typeof d.reason === "string") return d.reason;
  }
  return "";
}

/** The refusal reasons that mean a write needs the gateway's write token (src/protocol/reason.go). */
const TOKEN_REASONS = new Set(["remote_write", "write_token_required", "write_token_invalid"]);

/** True when `e` is a refusal for want of the write token, so the page offers to take it (views of write-token-ui.tsx). */
export const needsWriteToken = (e: unknown) => TOKEN_REASONS.has(errorReason(e));

const TOKEN_HOW = "Run `ahto write-token` on the machine that runs the gateway to print";

/** The one mapping from a refusal's reason to words (docs/gateway.md, "A refused write"): the cause and the next step. */
const REFUSALS: ReadonlyMap<string, string> = new Map(Object.entries({
  folder_on_remote:
    "A folder can be added only on the machine the gateway runs on, and only while it does not accept remote clients (protocol.allow_remote): it would be read on the server's disk. Add a Git URL instead.",
  remote_write: `This gateway accepts remote clients and sign-in is off, so it takes a change only with its write token. ${TOKEN_HOW} it, then enter it here. Or turn sign-in on.`,
  write_token_required: `This change needs the gateway's write token, and none was sent. ${TOKEN_HOW} it, then enter it here.`,
  write_token_invalid: `The gateway did not accept this write token. It has been forgotten here. ${TOKEN_HOW} the current one, then enter it again.`,
}));

/** What a write refused for its token says when the token the page sent was not accepted (an older gateway gives
 *  `remote_write` or `write_token_required` for a wrong token too). The value is never in it. */
const FORGOTTEN = `The write token was not accepted and has been forgotten. ${TOKEN_HOW} it, then enter it again.`;

/** What a refused write says in words of the page's own, from its reason; "" for no reason or one this page does not know,
 *  so the caller keeps its wording from before. */
export const refusalReason = (e: unknown): string => (e instanceof ApiError && e.tokenForgotten ? FORGOTTEN : REFUSALS.get(errorReason(e)) ?? "");

/** Fired on window when a write is refused for want of the write token; `detail` is the words to show. */
export const WRITE_TOKEN_EVENT = "ahto:write-token";

/** Whether every change needs the write token and the page is not handed it: what the gateway says (`writes_need_token`),
 *  or, for one that does not say, the guess that a gateway open to the network with no sign-in does. Public mode has
 *  nothing a token could change. The one place that guess lives. */
export const writesNeedToken = (info: Info): boolean => !info.public && (info.writes_need_token ?? (info.allow_remote && !info.local));

/** After a refused call: when the page sent its token and the gateway refused it for the token, or answered 401
 *  (a token it does not know is unauthenticated, not a write refusal), forget it; and tell the shell to offer the
 *  entry. A 401 to a call that sent no token clears nothing. Returns `e` for `throw`. */
function refusedWith(e: unknown, sent: boolean): unknown {
  if (!(e instanceof ApiError)) return e;
  const unauthenticated = sent && e.status === 401;
  if (!needsWriteToken(e) && !unauthenticated) return e;
  if (sent) {
    writeToken.clear();
    e.tokenForgotten = true;
  }
  if (typeof window !== "undefined") window.dispatchEvent(new CustomEvent(WRITE_TOKEN_EVENT, { detail: refusalReason(e) }));
  return e;
}

/** The codes (and, with none, the statuses) of a failure a person can act on: the server's own line says what
 *  to change, as a write's refusal does (#1384). Every other failure of a read is the gateway's own trouble. */
const ACTIONABLE = new Set(["permission_denied", "unauthenticated", "invalid_argument", "failed_precondition", "not_found", "already_exists"]);
const ACTIONABLE_STATUS = new Set([400, 401, 403, 404, 409, 410, 412, 422]);

/** What the page says of a failed read, and whether it is worth trying again. An error a person can act on keeps
 *  the server's line; internal, unknown, unavailable, resource_exhausted, deadline_exceeded, any 5xx and a network
 *  error say one short line (a DuckDB out-of-memory paragraph is not for a visitor). `detail` is the server's
 *  text for a developer, "" when `text` already is it. A string is a failure already put into words (a hook's
 *  `error`), so it passes through. */
export function userError(e: unknown): { text: string; retry: boolean; detail: string } {
  if (typeof e === "string") return { text: serverText(e), retry: false, detail: "" };
  const raw = serverText(e);
  if (e instanceof ApiError && (e.code ? ACTIONABLE.has(e.code) : ACTIONABLE_STATUS.has(e.status))) return { text: raw, retry: false, detail: "" };
  return { text: READ_FAILED, retry: true, detail: raw };
}

/** The one short line of a read the gateway failed on (see `userError`). */
export const READ_FAILED = "ahto could not read this right now.";

/** One sentence for a failed read inside a sentence of the page's own: "ahto could not <what>: <the server's line>."
 *  or, for the short internal line, "ahto could not <what> right now." The error's own "ahto could not" is not
 *  repeated and the sentence ends in exactly one full stop, whether or not the error's text ended in one. */
export function couldNot(what: string, error: string): string {
  if (error === READ_FAILED) return `ahto could not ${what} right now.`;
  return `ahto could not ${what}: ${error.replace(/[.\s]+$/, "")}.`;
}

/** What a down gateway means for the person, in two sentences: why the read failed, and that it is tried again. */
export const gatewayDownImpact = (error: string) => `${couldNot("reach the gateway", error)} It is tried again by itself; if it stays down, check that ahto is running.`;

/** `userError(e).text` for a read's `error` string; the server's text of a failure it hides goes to console.debug. */
export function readError(e: unknown): string {
  return readFault(e).error;
}

/** `readError` with the server's text kept for the code that picks a title from it (the Debugger's readFailure,
 *  runFailure, agentFailure), never for the page: `detail` is "" when `error` already is the server's line. */
export function readFault(e: unknown): { error: string; detail: string } {
  const u = userError(e);
  if (u.detail) console.debug("[ahto] read failed:", u.detail);
  return { error: u.text, detail: u.detail };
}

/** Fired on window when a call answers 401 outside the identity routes. */
export const SIGNIN_EVENT = "ahto:signin";

/** Hears the path of every answer that the gateway says to ask for again before it is used (Cache-Control: no-cache).
 *  An event stream is not one: the gateway sends each with that header, whatever it is about. */
let onRevalidate: ((path: string) => void) | null = null;
export const hearRevalidate = (on: (path: string) => void) => void (onRevalidate = on);
const asksAgain = (h: Headers) => /\bno-cache\b/.test(h.get("cache-control") ?? "") && !(h.get("content-type") ?? "").startsWith("text/event-stream");

/** One fetch of the gateway. A read that meets no gateway (502, 503, 504 or a network error) is tried again after
 *  the outage's one shared, capped, jittered wait (src/outage.ts) while the shell shows one "restarting" line; a write is never repeated.
 *  Only when the tries are spent does the caller see the failure, and its panel draw it. */
async function send(path: string, init?: RequestInit): Promise<Response> {
  // The write token goes in one place: the header of a call that is not a read, unless the caller set one.
  let sent = false;
  init = withPagePart(init);
  const token = isRead(init?.method) ? undefined : writeToken.get();
  if (token && !new Headers(init?.headers).has(WRITE_HEADER)) {
    const headers = new Headers(init?.headers);
    headers.set(WRITE_HEADER, token);
    init = { ...init, headers };
    sent = true;
  }
  // In an outage a new read waits for the shared tick rather than starting a schedule of its own.
  if (retryable(init?.method)) await waitOutTick(init?.signal ?? undefined);
  for (;;) {
    let res: Response;
    // A read is timed until the answer starts; a write is not (it is never repeated).
    const timed = isRead(init?.method) ? timedSignal(init?.signal) : null;
    try {
      res = await fetch(`${API}${path}`, timed ? { ...init, signal: timed.signal } : init);
      timed?.stop();
    } catch (e) {
      timed?.stop();
      if (timed?.timedOut() && !(e instanceof TypeError)) {
        // No answer in time: the same as a gateway that is not there, tried again, then said.
        gatewayDown();
        if (!(await holdForRetry(init?.signal ?? undefined))) throw new ReadTimedOut();
        continue;
      }
      // A browser fails a fetch it could not make (no connection, reset, refused) with a TypeError.
      if (!(e instanceof TypeError) || init?.signal?.aborted || !retryable(init?.method)) throw e;
      gatewayDown();
      if (!(await holdForRetry(init?.signal ?? undefined))) throw e;
      continue;
    }
    if (retryable(init?.method, res.status)) {
      gatewayDown();
      if (await holdForRetry(init?.signal ?? undefined)) {
        await res.body?.cancel();
        continue;
      }
    } else gatewayUp();
    try {
      const ok = await failOn(path, res);
      if (asksAgain(ok.headers)) onRevalidate?.(path);
      return ok;
    } catch (e) {
      throw refusedWith(e, sent);
    }
  }
}

async function failOn(path: string, res: Response): Promise<Response> {
  if (!res.ok) {
    let line = `${res.status} ${res.statusText}`.trim();
    let code = "";
    let query: QueryFault | undefined;
    let details: unknown[] = [];
    try {
      const body = (await res.json()) as { error?: unknown; message?: unknown; code?: unknown; details?: unknown };
      const said = typeof body.error === "string" ? body.error : typeof body.message === "string" ? body.message : "";
      if (said) line = said;
      if (typeof body.code === "string") code = body.code;
      query = queryFault(body.details);
      if (Array.isArray(body.details)) details = body.details;
    } catch {
      /* not JSON: the status says it */
    }
    // The session ended (signed out elsewhere, revoked, expired): the sign-in gate (views/signin.tsx) shows
    // the sign-in page again. Identity's own routes answer 401 as part of signing in, so they do not count.
    if (res.status === 401 && !path.startsWith("/v1/identity/") && typeof window !== "undefined") window.dispatchEvent(new Event(SIGNIN_EVENT));
    throw new ApiError(line, res.status, code, query, details);
  }
  return res;
}

/** When a kept answer stops being reused (`sharedRead` with `ttl`); an answer still in flight has none. */
const expires = new WeakMap<Promise<unknown>, number>();

/** One read per key in `cache`, shared by every caller. A read that fails, or whose answer `keep` refuses (one
 *  that failed in part), is dropped once it settles so the next caller reads again; it drops only its own entry,
 *  never a newer one made after the cache was cleared. With `max`, the oldest entry makes room for a new one.
 *  With `ttl` (ms), a settled answer is reused that long and then read again; with none it is kept until the
 *  cache is cleared. */
export function sharedRead<T>(
  cache: Map<string, Promise<T>>,
  key: string,
  load: () => Promise<T>,
  { keep, max, ttl }: { keep?: (v: T) => boolean; max?: number; ttl?: number } = {},
): Promise<T> {
  const had = cache.get(key);
  if (had && !((expires.get(had) ?? Infinity) <= Date.now())) return had;
  if (had) cache.delete(key);
  if (max && cache.size >= max) cache.delete(cache.keys().next().value as string);
  const p = load();
  const drop = () => {
    if (cache.get(key) === p) cache.delete(key);
  };
  p.then((v) => (keep && !keep(v) ? drop() : ttl ? expires.set(p, Date.now() + ttl) : undefined), drop);
  cache.set(key, p);
  return p;
}

// The three gateway facts are one shared read each (study 0073, fix 4): callers that ask while a read is in
// flight get that read, and an answer is reused for a short time. A read that fails is not kept. The loaders
// get no caller's signal, since one caller leaving must not cancel the read for the others; a caller's own
// signal only stops its wait (abortable).
//   health   5 s: under the 10 s poll, so every poll reads the network; only callers at the same moment share.
//   info     10 min: fixed for the life of the process (version, start, denied rpcs); a restart shows as a
//            health failure, which forgets it (getGateway).
//   services 5 min: backend readiness moves slowly; a health failure forgets it as well.
const GATEWAY = new Map<string, Promise<unknown>>();
const gatewayRead = <T,>(path: string, ttl: number, signal?: AbortSignal): Promise<T> => {
  const p = sharedRead(GATEWAY as Map<string, Promise<T>>, path, () => call<T>(path), { ttl });
  return signal ? abortable(p, signal) : p;
};
/** Forget the kept gateway answers, so the next read asks the gateway (after sign-in or sign-out, or an outage). */
export const forgetGateway = () => GATEWAY.clear();
export const getHealth = (signal?: AbortSignal) => gatewayRead<Health>("/healthz", 5_000, signal);
export const getInfo = (signal?: AbortSignal) => gatewayRead<Info>("/v1/base/info", 600_000, signal);
export const getServices = (signal?: AbortSignal) => gatewayRead<Services>("/v1/base/services", 300_000, signal);

/** GET /v1/base/update (proto ahto.base.v1.CheckUpdateResponse): the default branch's latest commit on GitHub
 *  against the running build. The gateway keeps the answer for an hour; `refresh` asks GitHub now. */
export type Update = {
  current: string;
  latest: string;
  latest_time: string;
  update_available: boolean;
  known: boolean;
  install: string;
  checked_time: string;
  error: string;
};
/** The update check's failure in one sentence, or null when it has none: "ahto could not compare versions: <why>."
 *  (the gateway's own line, or that this is a development build or the commit is not known). */
export function compareNote(u: Update): string | null {
  if (u.known || u.update_available) return null;
  if (u.error) return `${couldNot("compare versions", u.error)} Press Check for updates to try again.`;
  return couldNot("compare versions", u.current === "dev" ? "this is a development build with no commit stamped in" : "the running commit is not known");
}
export const getUpdate = (refresh = false, signal?: AbortSignal) => call<Update>(`/v1/base/update${refresh ? "?refresh=true" : ""}`, { signal });

// ── What this gateway takes ─────────────────────────────────────────────────
// The writes a page offers, by the full proto name GetInfoResponse.denied_rpcs lists. The public demo is
// read-only (scripts/demo-server.sh, protocol.rpcs.deny), so its Add repository and Add function are off;
// pages ask `useAllowed` (notifications.tsx), which reads the info the app already polls.

export const RPC = {
  addRepository: "ahto.source.v1.SourceService.AddRepository",
  syncRepository: "ahto.source.v1.SourceService.SyncRepository",
  removeRepository: "ahto.source.v1.SourceService.RemoveRepository",
  setSyncSchedule: "ahto.source.v1.SourceService.SetSyncSchedule",
  addFunction: "ahto.function.v1.FunctionService.Add",
  removeFunction: "ahto.function.v1.FunctionService.Remove",
  callFunction: "ahto.function.v1.FunctionService.Call",
  getBlame: "ahto.source.v1.SourceService.GetBlame",
  runQuery: "ahto.source.v1.SourceService.RunQuery",
  askAgent: "ahto.agent.v1.AgentService.Ask",
  updateSettings: "ahto.settings.v1.SettingsService.UpdateSettings",
  testMcpServer: "ahto.agent.v1.AgentService.TestMCPServer",
} as const;

/** The line a turned-off write shows on hover. */
export const READ_ONLY = "This ahto is read-only: it does not take changes.";

/** Whether the gateway takes `rpc`. True until it answers, and on gateways that do not list what they refuse. */
export const allowedBy = (info: Info | null | undefined, rpc: string) => !info?.denied_rpcs?.includes(rpc);

/** Everything Home shows, in one go. */
export type Gateway = { health: Health; info: Info; services: Services; at: number };
export async function getGateway(signal?: AbortSignal): Promise<Gateway> {
  // Health is the only read made on every poll; info and services come from their kept answers. When health
  // fails the gateway may be restarting, so what was kept is forgotten and the next poll reads it all again.
  const health = await getHealth(signal).catch((e: unknown) => {
    forgetGateway();
    throw e;
  });
  const [info, services] = await Promise.all([getInfo(signal), getServices(signal)]);
  return { health, info, services, at: Date.now() };
}

// ── Reads in flight ─────────────────────────────────────────────────────────
// How many `useLoad` reads are running, so the time bar's Play can hold each stop until the view there has
// drawn, at any speed (owner, 2026-11-24: "1x 2x 5x etc... to speed and fast forward"). Streams are not
// counted: a watch never ends.

let reading = 0;
const settleWaiters = new Set<() => void>();
const readsMoved = (d: number) => {
  reading += d;
  for (const w of [...settleWaiters]) w();
};

/** Counts `p` as a read in flight until it settles; gives back `p`. */
export function trackRead<T>(p: Promise<T>): Promise<T> {
  readsMoved(1);
  return p.finally(() => readsMoved(-1));
}

/** How many reads are in flight now. */
export const readsInFlight = () => reading;

/** Resolves once no read has been in flight for `quietMs` (so a read that leads to the next, as a tree then
 *  its stats, is not a pause), after `capMs` at most, or when `signal` aborts. */
export function readsSettled(quietMs = 80, capMs = 10_000, signal?: AbortSignal): Promise<void> {
  return new Promise((resolve) => {
    let quiet: ReturnType<typeof setTimeout> | undefined;
    const done = () => {
      clearTimeout(quiet);
      clearTimeout(cap);
      settleWaiters.delete(check);
      signal?.removeEventListener("abort", done);
      resolve();
    };
    const check = () => {
      clearTimeout(quiet);
      quiet = reading === 0 ? setTimeout(done, quietMs) : undefined;
    };
    const cap = setTimeout(done, capMs);
    if (signal?.aborted) return done();
    signal?.addEventListener("abort", done);
    settleWaiters.add(check);
    check();
  });
}

/** One request, re-run when `key` changes and every `everyMs` when given. The last data is kept meanwhile. */
export function useLoad<T>(load: (signal: AbortSignal) => Promise<T>, key: string, everyMs?: number) {
  const [data, setData] = useState<T | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [detail, setDetail] = useState("");
  const [loading, setLoading] = useState(true);
  const [nudge, setNudge] = useState(0);
  const loader = useRef(load);
  loader.current = load;
  // A read that gave up during an outage runs again when the gateway is back, without a reload.
  const outages = useOutageEpoch();
  const failed = useRef(false);
  failed.current = error !== null;
  useEffect(() => {
    if (outages > 0 && failed.current) setNudge((n) => n + 1);
  }, [outages]);
  useEffect(() => {
    let ctl = new AbortController();
    const run = () => {
      const c = ctl;
      trackRead(loader.current(c.signal))
        .then((d) => {
          setData(d);
          setError(null);
          setDetail("");
        })
        .catch((e: unknown) => {
          if (c.signal.aborted) return;
          const f = readFault(e);
          setError(f.error);
          setDetail(f.detail);
        })
        .finally(() => {
          if (!c.signal.aborted) setLoading(false);
        });
    };
    setLoading(true);
    run();
    const timer = everyMs
      ? setInterval(() => {
          ctl.abort();
          ctl = new AbortController();
          run();
        }, everyMs)
      : undefined;
    return () => {
      clearInterval(timer);
      ctl.abort();
    };
  }, [key, everyMs, nudge]);
  return { data, error, detail, loading, reload: () => setNudge((n) => n + 1) };
}

// ── Streams ──────────────────────────────────────────────────────────────────
// A server-streaming rpc goes over the gateway's WebSocket surface (/ws, src/protocol/ws.go): one socket per
// tab, many calls on it at once, each its own id; a "cancel" frame stops one, and the server stops the work.
// When the socket cannot open, the same call goes as server-sent events over its REST route
// (src/protocol/http.go: events "message", "error", "end"), read with fetch so a failure keeps the server's
// line. Plain `call` and `useLoad` stay for everything that is not a stream (owner, 2026-11-24).

/** One server-streaming call. `rpc` is the gateway's name for it on /ws (its tool name, as
 *  "source_watch_snapshots"); `path` is its REST route with the query, for the SSE fallback; `body` is the
 *  request as protobuf JSON (snake case), sent on the socket, and as the POST body when `method` is POST. */
export type StreamSpec = { rpc: string; path: string; body?: Record<string, unknown>; method?: "GET" | "POST"; format?: string };

/** How a stream went: over the socket, or the SSE fallback. */
export type Transport = "ws" | "sse";

/** A gateway Problem (src/protocol/problem.go) as an ApiError; status 0, since a frame carries none. */
export function problemError(p: unknown): ApiError {
  const o = (p && typeof p === "object" ? p : {}) as { code?: unknown; message?: unknown; details?: unknown };
  const code = typeof o.code === "string" ? o.code : "";
  return new ApiError(typeof o.message === "string" && o.message ? o.message : code || "the stream failed", 0, code, queryFault(o.details), Array.isArray(o.details) ? o.details : []);
}

/** A stream that ended without its last frame: the connection went away. */
export const dropped = () => new ApiError("the stream dropped", 0, "unavailable");
const isDropped = (e: unknown) => e instanceof ApiError && e.code === "unavailable" && e.message === dropped().message;

const aborted = () => new DOMException("The operation was aborted.", "AbortError");

/** The events in `buf` that are complete (ended by a blank line), and what is left over. Only `event`
 *  and `data` lines are read; several data lines join with a newline, as the SSE spec says. */
export function sseEvents(buf: string): { events: { event: string; data: string }[]; rest: string } {
  const events: { event: string; data: string }[] = [];
  const text = buf.replace(/\r\n?/g, "\n");
  let at = 0;
  for (let end = text.indexOf("\n\n"); end >= 0; end = text.indexOf("\n\n", at)) {
    let event = "message";
    const data: string[] = [];
    for (const line of text.slice(at, end).split("\n")) {
      const c = line.indexOf(":");
      const field = c < 0 ? line : line.slice(0, c);
      const value = c < 0 ? "" : line.slice(c + 1).replace(/^ /, "");
      if (field === "event") event = value;
      else if (field === "data") data.push(value);
    }
    if (data.length) events.push({ event, data: data.join("\n") });
    at = end + 2;
  }
  return { events, rest: text.slice(at) };
}

/** The stream as server-sent events over its REST route. */
export async function streamSSE(spec: StreamSpec, on: (m: unknown) => void, signal?: AbortSignal): Promise<void> {
  const post = spec.method === "POST";
  const res = await send(spec.path, {
    method: post ? "POST" : "GET",
    headers: { accept: "text/event-stream", ...(post ? { "content-type": "application/json" } : {}) },
    body: post ? JSON.stringify(spec.body ?? {}) : undefined,
    signal,
  });
  if (!res.body) throw dropped();
  const reader = res.body.pipeThrough(new TextDecoderStream()).getReader();
  let buf = "";
  try {
    for (;;) {
      const { value, done } = await reader.read();
      if (done) throw signal?.aborted ? aborted() : dropped();
      const { events, rest } = sseEvents(buf + value);
      buf = rest;
      for (const e of events) {
        if (e.event === "end") return;
        if (e.event === "error") throw problemError(JSON.parse(e.data));
        if (e.event === "message") on(JSON.parse(e.data));
      }
    }
  } finally {
    void reader.cancel().catch(() => {});
  }
}

/** What the socket needs of a WebSocket; a test hands in its own. */
export type SocketLike = {
  readonly readyState: number;
  binaryType?: string;
  onopen: ((e: unknown) => void) | null;
  onmessage: ((e: { data: unknown }) => void) | null;
  onerror: ((e: unknown) => void) | null;
  onclose: ((e: unknown) => void) | null;
  send(data: string): void;
  close(): void;
};

type Open = { on: (m: unknown) => void; bytes?: (b: Uint8Array) => void; done: () => void; fail: (e: unknown) => void };

/** A binary frame's call id and payload: [u16 big-endian id length][id, UTF-8][payload] (src/protocol/ws.go). */
export function binaryFrame(raw: ArrayBuffer | ArrayBufferView): { id: string; payload: Uint8Array } | null {
  const u = raw instanceof ArrayBuffer ? new Uint8Array(raw) : new Uint8Array(raw.buffer, raw.byteOffset, raw.byteLength);
  if (u.byteLength < 2) return null;
  const n = (u[0] << 8) | u[1];
  if (u.byteLength < 2 + n) return null;
  return { id: new TextDecoder().decode(u.subarray(2, 2 + n)), payload: u.subarray(2 + n) };
}

/** The gateway refuses more open calls than this on one socket (MaxSocketCalls in src/protocol/ws.go);
 *  a call past it waits here for a free slot instead. */
export const SOCKET_CALLS = 64;

/** The tab's one socket to /ws. Opened on the first call, closed `idleMs` after the last call ends; a socket
 *  that would not open makes calls go as SSE for `downMs`, then the socket is tried again. */
export class StreamSocket {
  private ws: SocketLike | null = null;
  private ready: Promise<SocketLike> | null = null;
  private calls = new Map<string, Open>();
  private waiting: (() => void)[] = [];
  private seq = 0;
  private idle: ReturnType<typeof setTimeout> | undefined;
  private downUntil = 0;
  private make: () => SocketLike;
  private idleMs: number;
  private downMs: number;
  private now: () => number;
  private token: () => string | undefined;
  /** `token` is the gateway's write token, sent as the first frame of every socket (src/protocol/ws.go, "auth"): a
   *  browser cannot set the Ahto-Write header on an upgrade. The gateway hands its own page the token as
   *  `window.ahtoWriteToken` (src/protocol/ui.go) when its write gate is on; the dev server adds the header itself,
   *  so there is none and no frame. */
  constructor(
    make: () => SocketLike,
    idleMs = 30_000,
    downMs = 30_000,
    now: () => number = Date.now,
    token: () => string | undefined = () => writeToken.get() ?? (globalThis as { ahtoWriteToken?: string }).ahtoWriteToken,
  ) {
    this.token = token;
    this.make = make;
    this.idleMs = idleMs;
    this.downMs = downMs;
    this.now = now;
  }

  /** Whether the socket is believed usable now (it opened, or has not failed lately). */
  get usable() {
    return this.now() >= this.downUntil;
  }

  private open(): Promise<SocketLike> {
    if (this.ready) return this.ready;
    const ws = this.make();
    this.ws = ws;
    this.ready = new Promise<SocketLike>((resolve, reject) => {
      let opened = false;
      ws.onopen = () => {
        opened = true;
        const t = this.token();
        if (t) ws.send(JSON.stringify({ type: "auth", token: t })); // before any call
        resolve(ws);
      };
      ws.onmessage = (e) => this.frame(e.data);
      ws.onerror = () => {};
      ws.onclose = () => {
        if (this.ws === ws) {
          this.ws = null;
          this.ready = null;
        }
        if (!opened) {
          this.downUntil = this.now() + this.downMs;
          reject(dropped());
        }
        const open = [...this.calls.values()];
        this.calls.clear();
        for (const c of open) c.fail(dropped());
        for (const w of this.waiting.splice(0)) w();
      };
    });
    return this.ready;
  }

  private frame(raw: unknown) {
    if (raw instanceof ArrayBuffer || ArrayBuffer.isView(raw)) {
      const b = binaryFrame(raw);
      const c = b ? this.calls.get(b.id) : undefined;
      if (!b || !c) return;
      if (c.bytes) return c.bytes(b.payload);
      // Bytes this call cannot read: end it rather than leave its answer with a hole.
      this.calls.delete(b.id);
      this.cancel(b.id);
      this.settle();
      return c.fail(new ApiError("the stream sent bytes this call does not read", 0, "internal"));
    }
    let f: { type?: string; id?: string; body?: unknown; error?: unknown };
    try {
      f = JSON.parse(String(raw));
    } catch {
      return;
    }
    const c = f.id ? this.calls.get(f.id) : undefined;
    if (!c) return; // a call we cancelled, or a refusal without an id
    if (f.type === "data") c.on(f.body);
    else if (f.type === "end" || f.type === "error") {
      this.calls.delete(f.id!);
      this.settle();
      if (f.type === "end") c.done();
      else c.fail(refusedWith(problemError(f.error), !!this.token()) as ApiError);
    }
  }

  /** Asks the server to stop call `id`. */
  private cancel(id: string) {
    try {
      this.ws?.send(JSON.stringify({ type: "cancel", id }));
    } catch {
      /* the socket is closing; the server stops the call with it */
    }
  }

  /** A call ended: wake the calls waiting for a slot, and close the socket once nothing is open on it for
   *  `idleMs`. */
  private settle() {
    clearTimeout(this.idle);
    if (this.calls.size < SOCKET_CALLS) for (const w of this.waiting.splice(0)) w();
    if (this.calls.size) return;
    this.idle = setTimeout(() => {
      if (this.calls.size || !this.ws) return;
      const ws = this.ws;
      this.ws = null;
      this.ready = null;
      ws.close();
    }, this.idleMs);
  }

  /** One call on the socket. Rejects with a "dropped" ApiError when the socket will not open or goes away,
   *  with a problem's ApiError when the server fails the call, and with an AbortError when `signal` stops it.
   *  `bytes` hears the call's binary frames (a `format` such as "arrow"); without it a binary frame fails the call. */
  async call(spec: StreamSpec, on: (m: unknown) => void, signal?: AbortSignal, bytes?: (b: Uint8Array) => void): Promise<void> {
    if (signal?.aborted) throw aborted();
    clearTimeout(this.idle);
    let ws: SocketLike;
    for (;;) {
      ws = await this.open();
      if (signal?.aborted) {
        this.settle();
        throw aborted();
      }
      if (this.calls.size < SOCKET_CALLS) break;
      await new Promise<void>((wake) => {
        this.waiting.push(wake);
        signal?.addEventListener("abort", () => wake(), { once: true });
      });
    }
    if (this.ws !== ws) throw dropped(); // it closed between opening and this call
    const id = `s${++this.seq}`;
    return new Promise<void>((resolve, reject) => {
      const stop = () => {
        if (!this.calls.delete(id)) return;
        this.cancel(id);
        this.settle();
        reject(aborted());
      };
      signal?.addEventListener("abort", stop, { once: true });
      const off = () => signal?.removeEventListener("abort", stop);
      this.calls.set(id, {
        on,
        bytes,
        done: () => (off(), resolve()),
        fail: (e) => (off(), reject(e)),
      });
      try {
        ws.send(JSON.stringify({ type: "call", id, rpc: spec.rpc, ...(spec.format ? { format: spec.format } : {}), body: spec.body ?? {} }));
      } catch {
        this.calls.delete(id);
        off();
        this.settle();
        reject(dropped());
      }
    });
  }
}

let socket: StreamSocket | null = null;
const tabSocket = () =>
  (socket ??= new StreamSocket(() => {
    const u = new URL(`${API}/ws`, location.href);
    u.protocol = u.protocol === "https:" ? "wss:" : "ws:";
    const ws = new WebSocket(u, pageProtocols("ahto"));
    ws.binaryType = "arraybuffer"; // binary frames (Arrow) read synchronously, in order with the text ones
    return ws as unknown as SocketLike;
  }));

/** One server-streaming call: `on` hears each message as it arrives; resolves when the stream ends. Over the
 *  tab's socket, or as SSE when the socket will not open (a call the socket dropped before its first message
 *  is sent again as SSE). `signal` stops it, here and on the server. `via` hears which transport carried it. */
export async function stream(spec: StreamSpec, on: (m: unknown) => void, signal?: AbortSignal, via?: (t: Transport) => void): Promise<void> {
  const s = typeof WebSocket === "undefined" ? null : tabSocket();
  if (s?.usable) {
    let heard = false;
    try {
      via?.("ws");
      return await s.call(spec, (m) => ((heard = true), on(m)), signal);
    } catch (e) {
      if (heard || !isDropped(e)) throw e;
    }
  }
  via?.("sse");
  return streamSSE(spec, on, signal);
}

/** One call over the tab's socket only, with no SSE fallback: the API explorer's WebSocket try, where the
 *  surface is the point. Rejects with "dropped" when the socket will not open. */
export function overSocket(spec: StreamSpec, on: (m: unknown) => void, signal?: AbortSignal): Promise<void> {
  if (typeof WebSocket === "undefined") return Promise.reject(dropped());
  return tabSocket().call(spec, on, signal);
}

/** One call in a binary `spec.format` (as "arrow"), which only the socket carries: `on` hears its JSON
 *  messages and `bytes` its binary frames, in the order they were sent. Resolves true when the stream ended,
 *  false when the socket could not carry it (it will not open, or dropped the call before its first frame), so
 *  the caller asks for the JSON form instead. */
export async function streamBytes(spec: StreamSpec, on: (m: unknown) => void, bytes: (b: Uint8Array) => void, signal: AbortSignal): Promise<boolean> {
  const s = typeof WebSocket === "undefined" ? null : tabSocket();
  if (!s?.usable) return false;
  let heard = false;
  try {
    await s.call(spec, (m) => ((heard = true), on(m)), signal, (b) => ((heard = true), bytes(b)));
    return true;
  } catch (e) {
    if (heard || !isDropped(e)) throw e;
    return false;
  }
}

/** `stream`, each message parsed with `schema`. A message that does not parse ends the stream with that error,
 *  since a missed message would leave every later one wrong (a time-lapse frame, a watch's change, query rows). */
export function streamOf<D extends DescMessage>(
  spec: StreamSpec,
  schema: D,
  on: (m: MessageShape<D>) => void,
  signal: AbortSignal,
): Promise<void> {
  const ctl = new AbortController();
  const stop = () => ctl.abort();
  if (signal.aborted) ctl.abort();
  else signal.addEventListener("abort", stop, { once: true });
  let bad: unknown = null;
  return stream(
    spec,
    (m) => {
      if (bad) return;
      try {
        on(parse(schema, m as JsonValue));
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

/** A load that grows as its stream arrives: `run` adds to the state with `add`; the page redraws at most once
 *  a frame. Starts again from `start` when `key` changes; the last state stays shown meanwhile only when
 *  `keep` says so. `done` is false until `run` resolves. */
export function useStream<S>(
  run: (add: (f: (s: S) => S) => void, signal: AbortSignal) => Promise<void>,
  key: string,
  start: () => S,
) {
  const [state, setState] = useState<{ key: string; data: S; done: boolean; error: string | null }>(() => ({ key, data: start(), done: false, error: null }));
  const [nudge, setNudge] = useState(0);
  const runner = useRef(run);
  runner.current = run;
  const starter = useRef(start);
  starter.current = start;
  useEffect(() => {
    const ctl = new AbortController();
    let data = starter.current();
    const frame = perFrame<void>(() => {
      if (!ctl.signal.aborted) setState((s) => ({ ...s, key, data }));
    });
    setState({ key, data, done: false, error: null });
    runner
      .current((f) => {
        data = f(data);
        frame.push();
      }, ctl.signal)
      .then(
        () => {
          frame.cancel();
          if (!ctl.signal.aborted) setState({ key, data, done: true, error: null });
        },
        (e: unknown) => {
          frame.cancel();
          if (!ctl.signal.aborted) setState({ key, data, done: true, error: readError(e) });
        },
      );
    return () => {
      ctl.abort();
      frame.cancel();
    };
  }, [key, nudge]);
  const fresh = state.key === key;
  return { data: fresh ? state.data : null, done: fresh && state.done, error: fresh ? state.error : null, reload: () => setNudge((n) => n + 1) };
}

/** One read shared by every part of the page that asks the same thing within a minute (the Overview asks
 *  for the same searches as its tiles); a failed read is forgotten so the next ask tries again. */
const CACHE = new Map<string, Promise<unknown>>();
export const cached = <T,>(key: string, load: () => Promise<T>, ttl = 60_000): Promise<T> =>
  sharedRead(CACHE as Map<string, Promise<T>>, key, load, { ttl, max: 120 });

export { abortable } from "./abortable.ts";
