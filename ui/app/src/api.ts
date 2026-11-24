// The gateway, through the dev server's /api proxy (vite.config.ts strips the prefix). The shapes are the
// gateway's own: GET /healthz and GET /readyz (src/protocol/http.go), and the base service's REST routes
// GET /v1/base/info and GET /v1/base/services (proto/ahto/base/v1/base.proto). `call` and `useLoad` follow
// eye's (ui/app/src/api.ts, 2026-11-23), cut down: no live topics, only an optional poll.
import { useEffect, useRef, useState } from "react";

export const API = "/api";

export type Health = { status: string };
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

/** A failed call: the server's line as the message, with the HTTP status and the gateway's stable `code`
 *  (already_exists, not_found, invalid_argument, permission_denied …) when the body carried one. */
export class ApiError extends Error {
  readonly status: number;
  readonly code: string;
  /** Where and why a query failed, when the server said (proto ahto.source.v1.QueryError; never in public mode). */
  readonly query?: QueryFault;
  constructor(message: string, status: number, code = "", query?: QueryFault) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.code = code;
    this.query = query;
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
export const serverText = (e: unknown) =>
  (e instanceof Error ? e.message : String(e)).replace(/^rpc error: code = \w+ desc = /, "").replace(/^invalid: /, "");

async function send(path: string, init?: RequestInit): Promise<Response> {
  const res = await fetch(`${API}${path}`, init);
  if (!res.ok) {
    let line = `${res.status} ${res.statusText}`.trim();
    let code = "";
    let query: QueryFault | undefined;
    try {
      const body = (await res.json()) as { error?: unknown; message?: unknown; code?: unknown; details?: unknown };
      const said = typeof body.error === "string" ? body.error : typeof body.message === "string" ? body.message : "";
      if (said) line = said;
      if (typeof body.code === "string") code = body.code;
      query = queryFault(body.details);
    } catch {
      /* not JSON: the status says it */
    }
    throw new ApiError(line, res.status, code, query);
  }
  return res;
}

export const getHealth = (signal?: AbortSignal) => call<Health>("/healthz", { signal });
export const getInfo = (signal?: AbortSignal) => call<Info>("/v1/base/info", { signal });
export const getServices = (signal?: AbortSignal) => call<Services>("/v1/base/services", { signal });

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
export const getUpdate = (refresh = false, signal?: AbortSignal) => call<Update>(`/v1/base/update${refresh ? "?refresh=true" : ""}`, { signal });

/** Everything Home shows, in one go. */
export type Gateway = { health: Health; info: Info; services: Services; at: number };
export async function getGateway(signal?: AbortSignal): Promise<Gateway> {
  const [health, info, services] = await Promise.all([getHealth(signal), getInfo(signal), getServices(signal)]);
  return { health, info, services, at: Date.now() };
}

/** One request, re-run when `key` changes and every `everyMs` when given. The last data is kept meanwhile. */
export function useLoad<T>(load: (signal: AbortSignal) => Promise<T>, key: string, everyMs?: number) {
  const [data, setData] = useState<T | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);
  const [nudge, setNudge] = useState(0);
  const loader = useRef(load);
  loader.current = load;
  useEffect(() => {
    let ctl = new AbortController();
    const run = () => {
      const c = ctl;
      loader
        .current(c.signal)
        .then((d) => {
          setData(d);
          setError(null);
        })
        .catch((e: unknown) => {
          if (!c.signal.aborted) setError(e instanceof Error ? e.message : "failed");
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
  return { data, error, loading, reload: () => setNudge((n) => n + 1) };
}
