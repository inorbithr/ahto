// The Debugger's reads (atlas/prd/0005, chunk 1): GET /v1/debug/* on the gateway's DebugService. Written for
// ahto on 2026-11-30. The types are the REST JSON as the gateway writes it (src/protocol/transcode/bind.go:
// proto field names, every field present, int64 as a string, a Timestamp as RFC 3339), the way api.ts types
// `Update`. Lists page by `page_size` and `page_token` (ADR 0004). The helpers below are pure, so
// test/debug.test.ts checks them on their own.
import { call, serverText, unserved } from "./api.ts";
import { formatCode } from "./code-route.ts";

/** Where a frame or a span is in the lake. An empty `repository`: the build is not in the lake. */
export type CodeRef = { repository: string; commit: string; path: string; line: number; function: string; modified: boolean };
export type Build = { version: string; commit: string; repository: string; modified: boolean; first_seen: string | null; last_seen: string | null };
export type Target = {
  service: string;
  builds: Build[];
  traces: string;
  errors: string;
  logs: string;
  crashes: string;
  last_seen: string | null;
};
export type Targets = { targets: Target[]; ingest_on: boolean; ingest_address: string; retention_days: number };
export type Attribute = { key: string; value: string };
export type SpanEvent = { name: string; time: string | null; attributes: Attribute[] };
export type Span = {
  span_id: string;
  parent_span_id: string;
  name: string;
  service: string;
  kind: string;
  start: string | null;
  duration_us: string;
  error: boolean;
  status_message: string;
  attributes: Attribute[];
  events: SpanEvent[];
  code: CodeRef | null;
};
export type TraceSummary = {
  trace_id: string;
  service: string;
  root: string;
  start: string | null;
  duration_us: string;
  spans: number;
  error: boolean;
  error_message: string;
  version: string;
};
export type LogRecord = {
  time: string | null;
  service: string;
  severity: string;
  body: string;
  trace_id: string;
  span_id: string;
  attributes: Attribute[];
  code: CodeRef | null;
};
export type Frame = { function: string; file: string; line: number; code: CodeRef | null };
export type Goroutine = { id: string; state: string; wait_minutes: number; frames: Frame[]; created_by: string };
export type GoroutineGroup = { state: string; count: number; ids: string[]; frames: Frame[] };
export type CrashSummary = {
  id: string;
  service: string;
  version: string;
  panic: string;
  top: Frame | null;
  count: number;
  first_seen: string | null;
  last_seen: string | null;
  source: string;
};
export type Trace = { summary: TraceSummary | null; spans: Span[]; logs: LogRecord[] };
export type Crash = { summary: CrashSummary | null; crashing: Goroutine | null; groups: GoroutineGroup[]; trace_id: string; raw: string };

export type TraceFilter = { service?: string; errors_only?: boolean; min_duration_us?: number; query?: string; page_size?: number; page_token?: string };
export type LogFilter = { service?: string; min_severity?: string; trace_id?: string; query?: string; page_size?: number; page_token?: string };

/** A query string from the set values only: an empty string, false, 0 and undefined are left out. */
export function queryOf(q: Record<string, string | number | boolean | undefined>): string {
  const p = new URLSearchParams();
  for (const [k, v] of Object.entries(q)) if (v !== undefined && v !== "" && v !== false && v !== 0) p.set(k, String(v));
  const s = p.toString();
  return s ? `?${s}` : "";
}

const opt = (signal?: AbortSignal) => (signal ? { signal } : undefined);

export const listTargets = (signal?: AbortSignal) => call<Targets>("/v1/debug/targets", opt(signal));
export const findTraces = (f: TraceFilter, signal?: AbortSignal) =>
  call<{ traces: TraceSummary[]; next_page_token: string }>(`/v1/debug/traces${queryOf(f)}`, opt(signal));
export const getTrace = (id: string, signal?: AbortSignal) => call<Trace>(`/v1/debug/traces/${encodeURIComponent(id)}`, opt(signal));
export const listLogs = (f: LogFilter, signal?: AbortSignal) =>
  call<{ logs: LogRecord[]; next_page_token: string }>(`/v1/debug/logs${queryOf(f)}`, opt(signal));
export const listCrashes = (f: { service?: string; page_size?: number; page_token?: string }, signal?: AbortSignal) =>
  call<{ crashes: CrashSummary[]; next_page_token: string }>(`/v1/debug/crashes${queryOf(f)}`, opt(signal));
export const getCrash = (id: string, signal?: AbortSignal) => call<Crash>(`/v1/debug/crashes/${encodeURIComponent(id)}`, opt(signal));

/** int64 fields come as strings; a missing one is 0. */
export const int = (s: string | number | null | undefined) => {
  const n = typeof s === "number" ? s : Number(s ?? 0);
  return Number.isFinite(n) ? n : 0;
};

/** An RFC 3339 time in microseconds since the epoch, keeping the fraction Date.parse drops past the
 *  millisecond. NaN when it does not parse. */
export function usOf(ts: string | null | undefined): number {
  if (!ts) return NaN;
  const m = /^(.*T\d{2}:\d{2}:\d{2})(?:\.(\d+))?(Z|[+-]\d{2}:\d{2})$/.exec(ts);
  if (!m) return NaN;
  const ms = Date.parse(m[1] + m[3]);
  if (Number.isNaN(ms)) return NaN;
  const frac = (m[2] ?? "").slice(0, 6).padEnd(6, "0");
  return ms * 1000 + Number(frac);
}

/** A span's duration as people read it: "850 µs", "12.3 ms", "1.24 s", "2 min 5 s". */
export function usText(us: number): string {
  if (us < 1000) return `${Math.round(us)} µs`;
  const ms = us / 1000;
  if (ms < 10) return `${ms.toFixed(2)} ms`;
  if (ms < 1000) return `${ms < 100 ? ms.toFixed(1) : Math.round(ms)} ms`;
  const s = ms / 1000;
  if (s < 60) return `${s.toFixed(s < 10 ? 2 : 1)} s`;
  const m = Math.floor(s / 60);
  const r = Math.round(s % 60);
  return r ? `${m} min ${r} s` : `${m} min`;
}

/** One row of a trace's waterfall: the span, how deep it sits under the root, and where its bar starts and
 *  how wide it is, as a share (0 to 1) of the whole trace. */
export type Bar = { span: Span; depth: number; left: number; width: number };

/** The spans in tree order (each parent before its children, siblings by start), with their bars. A span whose
 *  parent is not in the trace is a root. A trace with no length gives every bar the whole width. */
export function waterfall(spans: Span[]): Bar[] {
  if (!spans.length) return [];
  const ids = new Set(spans.map((s) => s.span_id));
  const kids = new Map<string, Span[]>();
  const roots: Span[] = [];
  for (const s of spans) {
    if (s.parent_span_id && ids.has(s.parent_span_id) && s.parent_span_id !== s.span_id) {
      const k = kids.get(s.parent_span_id) ?? [];
      k.push(s);
      kids.set(s.parent_span_id, k);
    } else roots.push(s);
  }
  const startOf = (s: Span) => usOf(s.start);
  const byStart = (a: Span, b: Span) => (startOf(a) || 0) - (startOf(b) || 0);
  let t0 = Infinity;
  let t1 = -Infinity;
  for (const s of spans) {
    const a = startOf(s);
    if (Number.isNaN(a)) continue;
    t0 = Math.min(t0, a);
    t1 = Math.max(t1, a + int(s.duration_us));
  }
  const total = t1 > t0 ? t1 - t0 : 0;
  const out: Bar[] = [];
  const seen = new Set<string>();
  const walk = (s: Span, depth: number) => {
    if (seen.has(s.span_id)) return;
    seen.add(s.span_id);
    const a = startOf(s);
    const left = total && !Number.isNaN(a) ? (a - t0) / total : 0;
    const width = total ? Math.min(1 - left, int(s.duration_us) / total) : 1;
    out.push({ span: s, depth, left, width: Math.max(0, width) });
    for (const k of (kids.get(s.span_id) ?? []).sort(byStart)) walk(k, depth + 1);
  };
  for (const r of roots.sort(byStart)) walk(r, 0);
  // A cycle in parent ids leaves spans unreached: they still show, as roots.
  for (const s of spans) if (!seen.has(s.span_id)) walk(s, 0);
  return out;
}

/** The code browser's address for a code reference at its build's commit, at its line; null when the build is
 *  not in the lake or the reference has no file. */
export function codeHref(c: CodeRef | null | undefined): string | null {
  if (!c || !c.repository || !c.path) return null;
  const line = c.line > 0 ? { lines: { from: c.line, to: c.line } } : {};
  return formatCode({ view: "blob", repo: c.repository, ref: c.commit || "HEAD", path: c.path, ...line });
}

/** "main.go:42" from a code reference or a frame's printed file, the last two path segments at most. */
export function placeText(file: string, line: number): string {
  const segs = file.split("/").filter(Boolean);
  const short = segs.slice(-2).join("/") || file;
  return line > 0 ? `${short}:${line}` : short;
}

/** A Go function name without its module path: "github.com/a/b/src/source.(*Server).file" reads
 *  "source.(*Server).file". A slash inside a receiver or type parameters is kept. */
export function funcText(fn: string): string {
  const stop = fn.search(/[([]/);
  const head = stop < 0 ? fn : fn.slice(0, stop);
  return fn.slice(head.lastIndexOf("/") + 1);
}

export const SEVERITIES =["TRACE", "DEBUG", "INFO", "WARN", "ERROR", "FATAL"] as const;

/** The tone a log severity shows in. */
export function severityTone(s: string): "muted" | "info" | "warn" | "bad" {
  const v = s.toUpperCase();
  if (v.startsWith("FATAL") || v.startsWith("ERROR")) return "bad";
  if (v.startsWith("WARN")) return "warn";
  if (v.startsWith("INFO")) return "info";
  return "muted";
}

/** A failed read as people read it: a title, what to do, and the gateway's own text kept for Details.
 *  The store cases follow src/debug/service.go, which answers UNAVAILABLE with "the debug store is not open"
 *  and, when opening failed, the reason ("the next call tries again: …"); the gateway opens the store again on
 *  the next call, so Try again is the way back. DuckDB names the process that holds its lock. */
export function readFailure(error: string): { title: string; text: string; detail: string } {
  const detail = serverText(error);
  if (unserved(error))
    return { title: "This gateway has no Debugger", text: "Start it from a build of ahto that has the Debugger.", detail };
  if (/conflicting lock|another process holds it/i.test(error)) {
    const pid = /\(PID (\d+)\)/.exec(error)?.[1];
    return {
      title: "Another ahto has the Debugger's store open",
      text: `Only one ahto on this machine can hold the store at a time. Stop the other one${pid ? ` (process ${pid})` : ""}, or give this gateway its own data folder, then try again.`,
      detail,
    };
  }
  if (/debug store is not open/i.test(error))
    return /next call tries again: |opens it: /.test(error)
      ? { title: "The Debugger's store could not open", text: "Details has the reason. Fix it, then try again.", detail }
      : { title: "The Debugger's store is not open", text: "Only ahto serve opens it. Start this gateway with ahto serve.", detail };
  return { title: "Could not read from the Debugger", text: "The gateway answered with an error. Try again; Details has its text.", detail };
}
