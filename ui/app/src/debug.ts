// The Debugger's reads (atlas/prd/0005, chunk 1): GET /v1/debug/* on the gateway's DebugService. Written for
// ahto on 2026-11-30. The types are the REST JSON as the gateway writes it (src/protocol/transcode/bind.go:
// proto field names, every field present, int64 as a string, a Timestamp as RFC 3339), the way api.ts types
// `Update`. Lists page by `page_size` and `page_token` (ADR 0004). The helpers below are pure, so
// test/debug.test.ts checks them on their own.
import { ApiError, call, serverText, unserved, type Info } from "./api.ts";
import { formatCode } from "./code-route.ts";
import { EMAIL_HIDDEN, hideEmails } from "./commit-message.ts";
import catalog from "./api-catalog.json" with { type: "json" };
import { escapeRe, oneLine } from "./format.ts";
import { nameKey } from "./lake-data.ts";
import { snake } from "./openapi.ts";

/** The Debugger's tabs, and the address of one with its filters. */
export type DebugTab = "overview" | "traces" | "logs" | "crashes" | "probes" | "runs" | "agents" | "tap";
export const debuggerAt = (tab: DebugTab = "overview", q: Record<string, string> = {}) => {
  const p = new URLSearchParams(tab === "overview" ? q : { tab, ...q }).toString();
  return `#/debugger${p ? `?${p}` : ""}`;
};

/** The address of a trace (and a span in it), of a crash group, or of one agent run. Home links to crashes
 *  and runs too, so they live here beside debuggerAt rather than in the Debugger page. */
export const traceAt = (id: string, span?: string) => `#/debugger/trace/${encodeURIComponent(id)}${span ? `?span=${encodeURIComponent(span)}` : ""}`;
export const turnAt = (id: string, view?: string) => `#/debugger/turn/${encodeURIComponent(id)}${view ? `?view=${view}` : ""}`;
export const crashAt = (id: string) => `#/debugger/crash/${encodeURIComponent(id)}`;
export const runPageAt = (id: string) => `#/debugger/run/${encodeURIComponent(id)}`;
export const agentSessionAt = (id: string, call?: number) => `#/debugger/agent/${encodeURIComponent(id)}${call ? `?call=${call}` : ""}`;

/** Whether the Debugger is off on this gateway: on a public server, one open to other machines, or one that
 *  refuses its reads. Every page that offers a Debugger action asks this, so none offers what the gateway hides. */
export const debugOff = (info: Pick<Info, "public" | "allow_remote" | "denied_rpcs">) =>
  info.public || info.allow_remote || !!info.denied_rpcs?.includes("ahto.debug.v1.DebugService.ListTargets");

/** Where a frame or a span is in the lake. An empty `repository`: the build is not in the lake. */
export type CodeRef = { repository: string; commit: string; path: string; line: number; function: string; modified: boolean };
/** A build of a service. The counts (int64, so strings, left out when 0) are what it sent: one with no error
 *  and no crash ran clean. */
export type Build = {
  version: string;
  commit: string;
  repository: string;
  modified: boolean;
  first_seen: string | null;
  last_seen: string | null;
  traces?: string;
  errors?: string;
  logs?: string;
  crashes?: string;
};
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

/** A build as the Builds table shows it: one row per service and commit (a build with no commit, per version).
 *  Two versions of one commit, such as a hash and a Go pseudo-version, are one row, seen from the first's
 *  first_seen to the last's last_seen; `versions` says how many were folded. Newest last_seen first per service. */
export type BuildRow = { service: string; build: Build; versions: number };
export function buildsOf(targets: Target[]): BuildRow[] {
  const out: BuildRow[] = [];
  for (const t of targets) {
    const rows = new Map<string, BuildRow>();
    for (const b of t.builds) {
      const key = b.commit ? `c:${b.commit}` : `v:${b.version}`;
      const r = rows.get(key);
      if (!r) {
        rows.set(key, { service: t.service, build: { ...b }, versions: 1 });
        continue;
      }
      r.versions++;
      const first = usOf(b.first_seen), last = usOf(b.last_seen);
      if (first < usOf(r.build.first_seen) || Number.isNaN(usOf(r.build.first_seen))) r.build.first_seen = b.first_seen;
      if (last > usOf(r.build.last_seen) || Number.isNaN(usOf(r.build.last_seen))) r.build.last_seen = b.last_seen;
      r.build.modified ||= b.modified;
      r.build.repository ||= b.repository;
      for (const k of ["traces", "errors", "logs", "crashes"] as const) r.build[k] = String(int(r.build[k]) + int(b[k]));
    }
    out.push(...[...rows.values()].sort((a, b) => (usOf(b.build.last_seen) || 0) - (usOf(a.build.last_seen) || 0)));
  }
  return out;
}

/** Whether a build ran clean: it sent something, and no error and no crash. */
export const ranClean = (b: Build) => int(b.traces) + int(b.logs) > 0 && int(b.errors) === 0 && int(b.crashes) === 0;

/** The last good build before the build that sent `version` of `target`: the newest build first seen before
 *  it, with a commit in the same repository, that ran clean. Both as rows of buildsOf, so a commit seen under
 *  two versions counts once; null when the failing build has no commit or no earlier build ran clean. */
export function lastGoodBuild(target: Target, version: string): { bad: BuildRow; good: BuildRow } | null {
  const b = target.builds.find((x) => x.version === version);
  if (!b?.commit) return null;
  const rows = buildsOf([target]);
  const bad = rows.find((r) => r.build.commit === b.commit);
  if (!bad) return null;
  const since = usOf(bad.build.first_seen);
  let good: BuildRow | null = null;
  for (const r of rows) {
    if (r === bad || !r.build.commit || r.build.repository !== bad.build.repository || !ranClean(r.build)) continue;
    const at = usOf(r.build.first_seen);
    if (!(at < since)) continue;
    if (!good || at > usOf(good.build.first_seen)) good = r;
  }
  return good ? { bad, good } : null;
}
/** The commits after the last good build up to a failing one, newest first, from the repository's history read
 *  back from the failing build: `found` is false when `good` is not in that history (it is older than the page,
 *  or not an ancestor), and then every commit read is given. Ids match on a shared prefix, as a short stamp may. */
export function commitsSince<C extends { commit: string }>(history: C[], good: string): { commits: C[]; found: boolean } {
  const i = good ? history.findIndex((c) => !!c.commit && (c.commit.startsWith(good) || good.startsWith(c.commit))) : -1;
  return i < 0 ? { commits: history, found: false } : { commits: history.slice(0, i), found: true };
}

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
  /** The probe that wrote it; empty for a service's own log line. */
  probe_id?: string;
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

/** `since` is an RFC 3339 time: only what started (a trace), was written (a log) or was last seen (a crash)
 *  at or after it. */
export type TraceFilter = { service?: string; errors_only?: boolean; min_duration_us?: number; query?: string; since?: string; page_size?: number; page_token?: string };
export type LogFilter = {
  service?: string;
  min_severity?: string;
  trace_id?: string;
  probe_id?: string;
  query?: string;
  since?: string;
  page_size?: number;
  page_token?: string;
};
export type CrashFilter = { service?: string; since?: string; page_size?: number; page_token?: string };

/** The time ranges the lists offer, as [address value, label, milliseconds]; "" is all of what is kept. */
export const RANGES = [
  ["15m", "15 min", 15 * 60_000],
  ["1h", "1 hour", 3_600_000],
  ["6h", "6 hours", 6 * 3_600_000],
  ["1d", "1 day", 86_400_000],
  ["", "All", 0],
] as const;
export type Range = (typeof RANGES)[number][0];

/** The address value as a range; anything else is all. */
export const rangeOf = (s: string | null | undefined): Range => RANGES.find((r) => r[0] === s)?.[0] ?? "";

/** The `since` a range asks for at `now`, or undefined for all. */
export function sinceOf(range: Range, now: number): string | undefined {
  const ms = RANGES.find((r) => r[0] === range)?.[2] ?? 0;
  return ms ? new Date(now - ms).toISOString() : undefined;
}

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
export const listCrashes = (f: CrashFilter, signal?: AbortSignal) =>
  call<{ crashes: CrashSummary[]; next_page_token: string }>(`/v1/debug/crashes${queryOf(f)}`, opt(signal));
export const getCrash = (id: string, signal?: AbortSignal) => call<Crash>(`/v1/debug/crashes/${encodeURIComponent(id)}`, opt(signal));

// Probes (chunk 3): a line of a running build captured the first few times it runs, without a pause. A probe
// starts pending and does nothing until a person approves it here; the service's SDK picks it up on its next
// poll, and its hits are log records with its probe_id.

/** One probe as GET /v1/debug/probes writes it. */
export type Probe = {
  id: string;
  service: string;
  version: string;
  file: string;
  line: number;
  kind: string;
  message: string;
  state: string;
  requested_by: string;
  approved_by: string;
  create_time: string | null;
  approve_time: string | null;
  end_time: string | null;
  expire_time: string | null;
  hits: number;
  max_hits: number;
  code: CodeRef | null;
};
/** A snapshot copies the values on a line, a logpoint writes a line of text, and a record follows the call that ran the
 *  line, one step per probe site it runs. */
export type ProbeKind = "snapshot" | "logpoint" | "record";
/** A probe's kind as the page names it; an unknown one reads as a snapshot, the kind every agent knows. */
export const probeKind = (k: string): ProbeKind => (k === "logpoint" || k === "record" ? k : "snapshot");
export type NewProbe = { service: string; version: string; file: string; line: number; kind: ProbeKind; message?: string };
export type ProbeFilter = { service?: string; state?: string; page_size?: number; page_token?: string };

/** The states, in the order the list groups them: what needs a person first. */
export const PROBE_STATES = ["pending", "live", "done", "expired", "removed"] as const;
/** The gateway's limits (src/debug/probes.go), shown before a person asks. */
export const PROBE_LIMITS = { perBuild: 2, hits: 5, minutes: 30, message: 256 } as const;
/** A record probe's limits: steps over all its recordings (src/debug/probes.go RecordHits), and the steps and
 *  seconds of one recording (sdk/go/probe/record.go RecordSteps, RecordFor). */
export const RECORD_LIMITS = { hits: 64, steps: 32, seconds: 2 } as const;
/** What the Go probe SDK copies of one hit (sdk/go/probe/capture.go: MaxDepth, MaxBytes, MaxString). */
export const PROBE_CAPTURE = { depth: 3, bytes: 16 << 10, string: 256 } as const;
/** The parts of a name that make a value "[redacted]" in the Go probe SDK (capture.go `secrets`, matched
 *  without case). A service names more with `Config.Redact`. */
export const PROBE_SECRETS = ["password", "passwd", "pwd", "secret", "token", "apikey", "api_key", "authorization",
  "bearer", "cookie", "session", "private", "credential"] as const;

const json = (method: string, body?: unknown): RequestInit => ({
  method,
  headers: { "content-type": "application/json" },
  credentials: "same-origin",
  ...(body === undefined ? {} : { body: JSON.stringify(body) }),
});
const probeAt = (id: string) => `/v1/debug/probes/${encodeURIComponent(id)}`;

export const listProbes = (f: ProbeFilter, signal?: AbortSignal) =>
  call<{ probes: Probe[]; next_page_token: string }>(`/v1/debug/probes${queryOf(f)}`, opt(signal));
export const createProbe = (p: NewProbe) => call<{ probe: Probe }>("/v1/debug/probes", json("POST", p)).then((r) => r.probe);
/** GET /v1/debug/probes/sites as the gateway writes it: the lines of one file with a probe site in one build. */
export type ProbeSites = { known: boolean; file: string; sites: { line: number; function: string; variables: string[] }[] };
/**
 * The lines of `file` a running build can probe, or null when the build sent no site table (the gateway then
 * accepts any line, `known` false). A build with a table and no site in the file answers NOT_FOUND: no line.
 * Any other failure throws, so the caller keeps the plain behaviour and says so.
 */
export async function probeSiteLines(b: { service: string; version: string }, file: string, signal?: AbortSignal): Promise<Set<number> | null> {
  try {
    const r = await call<ProbeSites>(`/v1/debug/probes/sites${queryOf({ service: b.service, version: b.version, file })}`, opt(signal));
    return r.known ? new Set((r.sites ?? []).map((s) => s.line)) : null;
  } catch (e) {
    if (e instanceof ApiError && e.code === "not_found" && !unserved(e)) return new Set();
    throw e;
  }
}
/** Why `line` cannot be probed in a build whose site lines are `sites` (null: not known, any line), or "". */
export const siteProblem = (sites: Set<number> | null | undefined, line: number): string =>
  !sites || sites.has(line) ? "" : sites.size ? `The running build has no probe site on line ${line}. Pick a marked line.` : "The running build has no probe site in this file.";

export const approveProbe = (id: string) => call<{ probe: Probe }>(`${probeAt(id)}:approve`, json("POST", {})).then((r) => r.probe);
export const removeProbe = (id: string) => call<{ probe: Probe }>(probeAt(id), json("DELETE")).then((r) => r.probe);

/** A person as the Debugger shows them: the part before an "@", so an address never reaches the page; "local"
 *  (a caller on this machine with no sign-in) as "this machine". */
export function personText(s: string | null | undefined): string {
  const v = (s ?? "").trim();
  if (!v) return "";
  if (v === "local") return "this machine";
  const at = v.indexOf("@");
  return at > 0 ? v.slice(0, at) : at === 0 ? "someone" : v;
}

/** Whether a probe can still change: pending or live. */
export const probeOpen = (p: Pick<Probe, "state">) => p.state === "pending" || p.state === "live";

/** What a probe's state means to a person, as [label, tone]. */
export function probeStateText(state: string): [string, "muted" | "info" | "warn" | "live"] {
  switch (state) {
    case "pending":
      return ["Waiting for approval", "warn"];
    case "live":
      return ["Live", "live"];
    case "done":
      return ["Done", "info"];
    case "expired":
      return ["Expired", "muted"];
    case "removed":
      return ["Removed", "muted"];
    default:
      return [state || "unknown", "muted"];
  }
}

/** Minutes left before an open probe lapses, at `now`; null when it has ended or has no expiry. */
export function minutesLeft(p: Pick<Probe, "state" | "expire_time">, now: number): number | null {
  if (!probeOpen(p) || !p.expire_time) return null;
  const ms = Date.parse(p.expire_time) - now;
  return Number.isNaN(ms) ? null : Math.max(0, Math.ceil(ms / 60_000));
}

/** Probes in list order: pending first, then live, then the ended ones; newest first within a state. */
export function probeOrder(ps: Probe[]): Probe[] {
  const rank = (s: string) => {
    const i = (PROBE_STATES as readonly string[]).indexOf(s);
    return i < 0 ? PROBE_STATES.length : i;
  };
  return [...ps].sort((a, b) => rank(a.state) - rank(b.state) || (Date.parse(b.create_time ?? "") || 0) - (Date.parse(a.create_time ?? "") || 0));
}

/** The text a probe's row shows, one field a line: its state (as shown and as sent), file:line, service, build,
 *  message and the people on it. What a person would press Ctrl-F for. */
export function probeText(p: Probe): string {
  return [
    probeStateText(p.state)[0],
    p.state,
    placeText(p.code?.path || p.file, p.code?.line || p.line),
    p.service,
    p.version,
    p.message,
    personText(p.requested_by),
    personText(p.approved_by),
  ].join("\n");
}

/** The rows whose text (`text` of the row and its place in the list) has `typed` in it, any case and without accents
 *  (the key the people merge compares names by, `nameKey`: "jose" finds "José"); all of them when
 *  nothing is typed. Run on the whole list, before it is drawn as a window, so every match can be reached. The one
 *  matcher of the probe list and the hit list. */
export function rowsMatching<T>(rows: T[], typed: string, text: (r: T, i: number) => string): T[] {
  const t = nameKey(typed);
  return t ? rows.filter((r, i) => nameKey(text(r, i)).includes(t)) : rows;
}

/** The probes whose row text has `typed` in it (`rowsMatching`). */
export const probesMatching = (ps: Probe[], typed: string): Probe[] => rowsMatching(ps, typed, probeText);

/** The text a hit's row shows, one field a line: its number (`i` is 0 for the first hit), time, trace, then the
 *  values of the columns shown (`cols`, name and value) or the log line, then the watches shown (`watches`, the
 *  expression and its answer). */
export function hitText(h: LogRecord, i: number, snapshot: boolean, cols: string[], watches: [string, string][]): string {
  const vars = new Map(probeVars(h));
  return [
    String(i + 1),
    h.time,
    h.trace_id,
    ...(snapshot ? cols.filter((k) => vars.has(k)).map((k) => `${k} ${vars.get(k)}`) : [h.body]),
    ...watches.map(([e, a]) => `${e} ${a}`),
  ].join("\n");
}

/** The hits (each with its place, 0 for the first) whose row text has `typed` in it. */
export function hitsMatching(hits: LogRecord[], typed: string, text: (h: LogRecord, i: number) => string): { h: LogRecord; i: number }[] {
  return rowsMatching(
    hits.map((h, i) => ({ h, i })),
    typed,
    (r) => text(r.h, r.i),
  );
}

/** The captured values of a probe hit: its `var.` attributes as [name, value], in the order sent. */
export const probeVars = (r: Pick<LogRecord, "attributes">): [string, string][] =>
  r.attributes.filter((a) => a.key.startsWith("var.")).map((a) => [a.key.slice(4), a.value]);

/** Probes and runs change by the second while open: their lists read again this often. */
export const LIVE_EVERY = 5_000;

/** The address of one probe's page, on one of its hits (1 is the first hit). */
export const probePageAt = (id: string, hit?: number) => `#/debugger/probe/${encodeURIComponent(id)}${hit ? `?hit=${hit}` : ""}`;

/** One row of "Probes in this repository" under the code page's tree: where the probe is and what it has caught. */
export type RepoProbe = { id: string; kind: ProbeKind; where: string; meta: string; href: string; title: string };

/** The open probes (pending or live) whose line maps to the page's repository, in list order, as rows. `repo` is
 *  every key the page's repository goes by: a probe carries the lake's repository id, while the code browser's
 *  address usually holds its name (the Debugger's links hold the id). A probe whose build maps to no repository is
 *  left out: nothing says which repository it is in. */
export function repoProbes(ps: Probe[], repo: readonly (string | undefined)[]): RepoProbe[] {
  const keys = new Set(repo.filter((k): k is string => !!k));
  return probeOrder(ps.filter((p) => probeOpen(p) && !!p.code?.repository && keys.has(p.code.repository))).map((p) => {
    const kind = probeKind(p.kind);
    const path = p.code?.path || p.file;
    const line = p.code?.line || p.line;
    const n = p.hits || 0;
    const caught =
      p.state === "pending"
        ? "waiting for approval"
        : kind === "logpoint"
          ? `${n} ${n === 1 ? "line" : "lines"}`
          : kind === "record"
            ? `${n} of ${p.max_hits || RECORD_LIMITS.hits} steps`
            : p.max_hits > 0
            ? `${n} of ${p.max_hits} hits`
            : `${n} ${n === 1 ? "hit" : "hits"}`;
    return { id: p.id, kind, where: `${path.split("/").at(-1)}:${line}`, meta: `${kind} · ${caught}`, href: probePageAt(p.id), title: `${path}:${line} in ${p.service}` };
  });
}

// Recordings (PRD 0005): a record probe's hits are steps. Each carries ahto.record.id (one recording), ahto.record.step
// (from 1), ahto.record.depth (0 is the recorded function, 1 a function it called), code.function.name and
// ahto.probe.goroutine; the first step also names the callers in ahto.probe.frames (sdk/go/probe/record.go).

/** One step of a recording. `path` and `line` are the repository's when the build is in the lake, else what the
 *  agent sent. */
export type RecordStep = { log: LogRecord; record: string; step: number; depth: number; fn: string; path: string; line: number };
/** One recording, its steps in order. `frames` are the callers of the recorded function when it started,
 *  innermost first, as "function file:line". */
export type Recording = { id: string; steps: RecordStep[]; frames: { fn: string; place: string }[] };

const logAttr = (r: Pick<LogRecord, "attributes">, ...keys: string[]) => {
  for (const k of keys) {
    const a = r.attributes.find((x) => x.key === k);
    if (a && a.value !== "") return a.value;
  }
  return "";
};

/** A step's place in its recording, from the log record a record probe sent; null for a record of another kind. */
export function recordStep(log: LogRecord): RecordStep | null {
  const record = logAttr(log, "ahto.record.id");
  const step = Number.parseInt(logAttr(log, "ahto.record.step"), 10);
  if (!record || !(step >= 1)) return null;
  const depth = Math.max(0, Number.parseInt(logAttr(log, "ahto.record.depth"), 10) || 0);
  const c = log.code;
  const path = c?.repository && c.path ? c.path : logAttr(log, "code.file.path", "code.filepath");
  const line = c?.repository && c.line > 0 ? c.line : Number.parseInt(logAttr(log, "code.line.number", "code.lineno"), 10) || 0;
  return { log, record, step, depth, fn: logAttr(log, "code.function.name") || c?.function || "", path, line };
}

/** "fn file:line" as the SDK names a caller, split at the last space. */
export function frameOf(s: string): { fn: string; place: string } {
  const i = s.lastIndexOf(" ");
  return i < 0 ? { fn: s, place: "" } : { fn: s.slice(0, i), place: s.slice(i + 1) };
}

/** The stack a hit ran on, innermost first, as "function file:line" split by `frameOf`: what the Go probe SDK
 *  sends in ahto.probe.frames on a snapshot's or logpoint's hit and on a recording's first step (at most 16, file
 *  base names only). The gateway keeps the list as JSON text; anything else is no frames. */
export function hitFrames(log: Pick<LogRecord, "attributes">): { fn: string; place: string }[] {
  const raw = logAttr(log, "ahto.probe.frames");
  try {
    const x: unknown = raw ? JSON.parse(raw) : [];
    return Array.isArray(x) ? x.filter((f): f is string => typeof f === "string").map(frameOf) : [];
  } catch {
    return [];
  }
}

/** The goroutine a hit ran on (ahto.probe.goroutine), or 0 when the SDK did not say. */
export function hitGoroutine(log: Pick<LogRecord, "attributes">): number {
  const g = Number.parseInt(logAttr(log, "ahto.probe.goroutine"), 10);
  return g > 0 ? g : 0;
}

/** A probe's hits as recordings, newest first, each with its steps in step order. A step sent twice (a retried
 *  export) is kept once. */
export function recordings(logs: LogRecord[]): Recording[] {
  const by = new Map<string, Map<number, RecordStep>>();
  for (const l of logs) {
    const s = recordStep(l);
    if (!s) continue;
    const m = by.get(s.record) ?? new Map<number, RecordStep>();
    if (!m.has(s.step)) m.set(s.step, s);
    by.set(s.record, m);
  }
  const out: Recording[] = [];
  for (const [id, m] of by) {
    const steps = [...m.values()].sort((a, b) => a.step - b.step);
    out.push({ id, steps, frames: hitFrames(steps[0].log) });
  }
  const start = (r: Recording) => usOf(r.steps[0].log.time) || 0;
  return out.sort((a, b) => start(b) - start(a));
}

/** Where each stepping control goes from step index `i` (0-based) of `steps`; null when it cannot move.
 *  Over runs to the next step no deeper than this one (a call this step makes is run through), Out to the next
 *  step above it (the caller, once this function returns), Into to the next step, whatever its depth. Run to line
 *  goes to the next step on the same line. */
export function stepMoves(steps: Pick<RecordStep, "depth" | "path" | "line">[], i: number) {
  const cur = steps[i];
  const next = (ok: (s: Pick<RecordStep, "depth" | "path" | "line">) => boolean) => {
    for (let j = i + 1; j < steps.length; j++) if (ok(steps[j])) return j;
    return null;
  };
  if (!cur) return { restart: null, back: null, into: null, over: null, out: null, again: null };
  return {
    restart: i > 0 ? 0 : null,
    back: i > 0 ? i - 1 : null,
    into: i + 1 < steps.length ? i + 1 : null,
    over: next((s) => s.depth <= cur.depth),
    out: cur.depth > 0 ? next((s) => s.depth < cur.depth) : null,
    again: cur.line > 0 ? next((s) => s.path === cur.path && s.line === cur.line) : null,
  };
}

/** The step before step index `i` in the same function at the same depth, the one its values are compared with;
 *  null when the function was entered at `i` (a shallower step, or none at its depth, comes first). */
export function stepBefore(steps: Pick<RecordStep, "depth" | "fn">[], i: number): number | null {
  const cur = steps[i];
  if (!cur) return null;
  for (let j = i - 1; j >= 0; j--) {
    if (steps[j].depth < cur.depth) return null;
    if (steps[j].depth === cur.depth) return steps[j].fn === cur.fn ? j : null;
  }
  return null;
}

/** The names whose value is new or changed since the step before, in the step's order. The first step of a
 *  recording, or a step in another function than the one before, marks nothing: its values are not changes. */
export function varChanges(prev: { fn: string; vars: [string, string][] } | null, cur: { fn: string; vars: [string, string][] }): Set<string> {
  const out = new Set<string>();
  if (!prev || prev.fn !== cur.fn) return out;
  const before = new Map(prev.vars);
  for (const [k, v] of cur.vars) if (before.get(k) !== v) out.add(k);
  return out;
}

/** What the Go probe SDK writes in place of a value (capture.go `redacted` and `cutMark`). */
export const PROBE_MASKED = "[redacted]";
export const PROBE_CUT = "[cut]";

/** A captured value as a tree: the gateway writes a list or a map as JSON (src/debug/otlp.go `jsonValue`) and
 *  a scalar as text, so a value that parses as a JSON array or object is a tree and anything else is a leaf. */
export function valueTree(v: string): unknown {
  const t = v.trimStart();
  if (t[0] !== "[" && t[0] !== "{") return v;
  if (t === PROBE_MASKED || t === PROBE_CUT) return v;
  try {
    return JSON.parse(t);
  } catch {
    return v;
  }
}

/** How many of a hit's values, at any depth, the SDK masked as secret or cut for the byte budget. */
export function hitMarks(vars: [string, string][]): { masked: number; cut: number } {
  const n = { masked: 0, cut: 0 };
  const walk = (x: unknown) => {
    if (x === PROBE_MASKED) n.masked++;
    else if (x === PROBE_CUT) n.cut++;
    else if (Array.isArray(x)) x.forEach(walk);
    else if (x && typeof x === "object") Object.values(x).forEach(walk);
  };
  for (const [, v] of vars) walk(valueTree(v));
  return n;
}

/** A value on one line, as the snapshot page writes it beside the code: a list or a map by its size. */
export function valueShort(v: string, max = 48): string {
  const x = valueTree(v);
  if (Array.isArray(x)) return `[${x.length} ${x.length === 1 ? "item" : "items"}]`;
  if (x && typeof x === "object") {
    const k = Object.keys(x).length;
    return `{${k} ${k === 1 ? "field" : "fields"}}`;
  }
  return v.length > max ? `${v.slice(0, max - 1)}…` : v;
}

// Watches (the canvas's Snapshot frame): a Go-like expression worked out in the browser from the values one hit
// kept. Nothing runs in the service and nothing is sent anywhere. The grammar is small and read by hand, never
// by eval: names and paths (`total.Cents`, `c.Coupons[0]`, `m["key"]`), `len(x)`, the literals true, false, nil,
// numbers and "strings", `!` and unary `-`, `+ - *`, the comparisons `== != < <= > >=`, and `&& ||`.

/** What a watch comes to on one hit. `value` is the answer as the page writes it (a string quoted, a list or a map
 *  by its size). `masked` and `cut` mean it reads a value the probe masked as a secret or cut for its budget;
 *  `unset` that a name it reads was not kept; `error` that it cannot be read or worked out. `text` says which. */
export type WatchResult = { kind: "value" | "masked" | "cut" | "unset" | "error"; text: string };

/** The longest watch the page takes, in characters. */
export const WATCH_MAX = 200;
/** The most watches one probe keeps. */
export const WATCHES_MAX = 12;

type WTok = { k: "num" | "str" | "id" | "op"; v: string; at: number };
type WNode =
  | { t: "lit"; v: unknown }
  | { t: "name"; name: string }
  | { t: "field"; of: WNode; name: string }
  | { t: "index"; of: WNode; at: WNode }
  | { t: "len"; of: WNode }
  | { t: "not" | "neg"; x: WNode }
  | { t: "bin"; op: string; a: WNode; b: WNode };

class WatchStop extends Error {
  readonly kind: WatchResult["kind"];
  constructor(kind: WatchResult["kind"], text: string) {
    super(text);
    this.kind = kind;
  }
}
const watchError = (text: string) => new WatchStop("error", text);

const WATCH_OPS = ["&&", "||", "==", "!=", "<=", ">=", "<", ">", "!", "-", "+", "*", "(", ")", "[", "]", "."];

/** A number as written: an integer past 2^53 stays exact as a bigint. */
const watchNumber = (s: string): number | bigint => (/^-?\d+$/.test(s) && !Number.isSafeInteger(Number(s)) ? BigInt(s) : Number(s));

function watchTokens(s: string): WTok[] {
  const out: WTok[] = [];
  for (let i = 0; i < s.length; ) {
    const rest = s.slice(i);
    const ws = /^\s+/.exec(rest);
    const num = /^\d+(?:\.\d+)?(?:[eE][+-]?\d+)?/.exec(rest);
    const id = /^[A-Za-z_][A-Za-z0-9_]*/.exec(rest);
    const str = /^"(?:[^"\\\n]|\\.)*"/.exec(rest) ?? /^`[^`]*`/.exec(rest);
    if (ws) i += ws[0].length;
    else if (num) out.push({ k: "num", v: num[0], at: i }), (i += num[0].length);
    else if (id) out.push({ k: "id", v: id[0], at: i }), (i += id[0].length);
    else if (str) {
      let v = str[0].slice(1, -1);
      if (str[0][0] === '"') {
        try {
          v = JSON.parse(str[0]) as string;
        } catch {
          throw watchError(`The string at column ${i + 1} has an escape that cannot be read.`);
        }
      }
      out.push({ k: "str", v, at: i });
      i += str[0].length;
    } else {
      const op = WATCH_OPS.find((o) => s.startsWith(o, i));
      if (!op) throw watchError(rest[0] === '"' || rest[0] === "`" ? `The string at column ${i + 1} has no closing quote.` : `"${rest[0]}" at column ${i + 1} is not part of a watch.`);
      out.push({ k: "op", v: op, at: i });
      i += op.length;
    }
  }
  return out;
}

function watchParse(src: string): WNode {
  const ts = watchTokens(src);
  let i = 0;
  const is = (v: string) => ts[i]?.k === "op" && ts[i].v === v;
  const fail = (what: string) => watchError(ts[i] ? `${what} at "${ts[i].v}" (column ${ts[i].at + 1}).` : `${what} at the end.`);
  const want = (v: string) => {
    if (!is(v)) throw fail(`Expected ${v}`);
    i++;
  };
  const bin = (next: () => WNode, ops: string[]) => (): WNode => {
    let a = next();
    while (ts[i]?.k === "op" && ops.includes(ts[i].v)) {
      const op = ts[i++].v;
      a = { t: "bin", op, a, b: next() };
    }
    return a;
  };
  const primary = (): WNode => {
    const t = ts[i];
    if (t?.k === "num") return i++, { t: "lit", v: watchNumber(t.v) };
    if (t?.k === "str") return i++, { t: "lit", v: t.v };
    if (t?.k === "id") {
      i++;
      if (t.v === "true" || t.v === "false") return { t: "lit", v: t.v === "true" };
      if (t.v === "nil") return { t: "lit", v: null };
      if (t.v === "len" && is("(")) {
        i++;
        const of = or();
        want(")");
        return { t: "len", of };
      }
      return { t: "name", name: t.v };
    }
    if (is("(")) {
      i++;
      const x = or();
      want(")");
      return x;
    }
    throw fail("Expected a value");
  };
  const postfix = (): WNode => {
    let x = primary();
    for (;;) {
      if (is(".")) {
        i++;
        const t = ts[i];
        if (t?.k !== "id") throw fail("Expected a field name");
        i++;
        x = { t: "field", of: x, name: t.v };
      } else if (is("[")) {
        i++;
        const at = or();
        want("]");
        x = { t: "index", of: x, at };
      } else return x;
    }
  };
  const unary = (): WNode => {
    if (is("!")) return i++, { t: "not", x: unary() };
    if (is("-")) return i++, { t: "neg", x: unary() };
    return postfix();
  };
  const mul = bin(unary, ["*"]);
  const add = bin(mul, ["+", "-"]);
  const cmp = bin(add, ["==", "!=", "<", "<=", ">", ">="]);
  const and = bin(cmp, ["&&"]);
  const or = bin(and, ["||"]);
  if (!ts.length) throw watchError("Write an expression.");
  const n = or();
  if (i < ts.length) throw fail("Unexpected");
  return n;
}

/** The expression a node was read from, for messages. */
const watchSrc = (n: WNode): string =>
  n.t === "name"
    ? n.name
    : n.t === "field"
      ? `${watchSrc(n.of)}.${n.name}`
      : n.t === "index"
        ? `${watchSrc(n.of)}[${watchSrc(n.at)}]`
        : n.t === "len"
          ? `len(${watchSrc(n.of)})`
          : n.t === "lit"
            ? watchText(n.v)
            : "the expression";

/** A path of plain names (`a.b.c`) as its parts, or null. */
const watchPath = (n: WNode): string[] | null => (n.t === "name" ? [n.name] : n.t === "field" ? ((p) => (p ? [...p, n.name] : null))(watchPath(n.of)) : null);

/** A kept list's own length and the length it had: the SDK ends a list it cut with "[+n more]". */
function keptLength(a: unknown[]): { kept: number; total: number } {
  const m = typeof a.at(-1) === "string" ? /^\[\+(\d+) more\]$/.exec(a.at(-1) as string) : null;
  const kept = m ? a.length - 1 : a.length;
  return { kept, total: m ? kept + Number(m[1]) : kept };
}

/** A kept map's own fields and the number it had: the SDK keeps a map it cut under the key "…" as "[+n more]". */
function keptFields(o: Record<string, unknown>): { keys: string[]; total: number } {
  const keys = Object.keys(o).filter((k) => k !== "…");
  const m = typeof o["…"] === "string" ? /^\[\+(\d+) more\]$/.exec(o["…"]) : null;
  return { keys, total: keys.length + (m ? Number(m[1]) : 0) };
}

/** A value read from a hit, stopped when the probe masked or cut it. A nil the SDK wrote as text reads as nil. */
function live(x: unknown, label: string): unknown {
  if (x === PROBE_MASKED) throw new WatchStop("masked", `${label} was masked as a secret.`);
  if (x === PROBE_CUT) throw new WatchStop("cut", `${label} was cut for the probe's byte budget.`);
  return x === "nil" ? null : x;
}

/** A top-level value the gateway sent as text: a number, a bool or nil when it reads as one, else a string. */
function keptScalar(v: string): unknown {
  if (/^-?\d+$/.test(v)) return watchNumber(v);
  if (/^-?\d+(?:\.\d+)?(?:[eE][+-]?\d+)?$/.test(v)) return Number(v);
  if (v === "true" || v === "false") return v === "true";
  return v;
}

const watchKind = (x: unknown) =>
  x === null ? "nil" : Array.isArray(x) ? "a list" : typeof x === "object" ? "a map" : typeof x === "bigint" || typeof x === "number" ? "a number" : typeof x === "string" ? "text" : "a bool";

function watchStep(x0: unknown, key: unknown, label: string, at: string): unknown {
  const x = live(x0, label);
  if (Array.isArray(x)) {
    if (typeof key !== "number" && typeof key !== "bigint") throw watchError(`${label} is a list: index it with a number.`);
    const i = Number(key);
    if (!Number.isInteger(i) || i < 0) throw watchError(`${String(key)} is not an index of ${label}.`);
    const { kept, total } = keptLength(x);
    if (i < kept) return x[i];
    if (i < total) throw new WatchStop("cut", `${label} had ${total} items and the probe kept the first ${kept}.`);
    throw watchError(`Index ${i} is out of range: ${label} has ${total} ${total === 1 ? "item" : "items"}.`);
  }
  if (x && typeof x === "object") {
    const o = x as Record<string, unknown>;
    const k = String(key);
    if (Object.hasOwn(o, k) && k !== "…") return o[k];
    if (keptFields(o).total > keptFields(o).keys.length) throw new WatchStop("cut", `${label} had more fields than the probe kept, and ${k} is not among them.`);
    throw watchError(`${label} has no field ${k}.`);
  }
  if (x === null) throw watchError(`${label} is nil.`);
  throw watchError(`${label} is ${watchKind(x)}, so it has no ${at}.`);
}

const isNum = (x: unknown): x is number | bigint => typeof x === "number" || typeof x === "bigint";

/** Two numbers as the same kind: an integer number joins a bigint exactly; a fraction cannot. */
function numPair(a: number | bigint, b: number | bigint, src: string): [number, number] | [bigint, bigint] {
  if (typeof a === "number" && typeof b === "number") return [a, b];
  if ((typeof a === "number" && !Number.isInteger(a)) || (typeof b === "number" && !Number.isInteger(b))) throw watchError(`${src} mixes a fraction with an integer too large to work out exactly.`);
  return [BigInt(a), BigInt(b)];
}

function watchEval(n: WNode, vars: Map<string, unknown>): unknown {
  switch (n.t) {
    case "lit":
      return n.v;
    case "name":
      if (!vars.has(n.name)) throw new WatchStop("unset", `${n.name} is not among the values this hit kept.`);
      return vars.get(n.name);
    case "field": {
      // A kept name may itself hold dots (a probe can keep `req.URL`): the longest kept prefix of the path wins.
      const p = watchPath(n);
      for (let k = p ? p.length : 0; k > 1; k--) {
        const key = p!.slice(0, k).join(".");
        if (!vars.has(key)) continue;
        let x = vars.get(key);
        for (let j = k; j < p!.length; j++) x = watchStep(x, p![j], p!.slice(0, j).join("."), `field ${p![j]}`);
        return x;
      }
      return watchStep(watchEval(n.of, vars), n.name, watchSrc(n.of), `field ${n.name}`);
    }
    case "index": {
      const at = live(watchEval(n.at, vars), watchSrc(n.at));
      return watchStep(watchEval(n.of, vars), at, watchSrc(n.of), "items");
    }
    case "len": {
      const label = watchSrc(n.of);
      const x = live(watchEval(n.of, vars), label);
      if (x === null) return 0;
      if (Array.isArray(x)) return keptLength(x).total;
      if (typeof x === "object") return keptFields(x as Record<string, unknown>).total;
      if (typeof x === "string") {
        if (x.endsWith("…")) throw new WatchStop("cut", `${label} may have been cut to the probe's text limit, so its length is not known.`);
        return new TextEncoder().encode(x).length;
      }
      throw watchError(`len needs a list, a map or text, and ${label} is ${watchKind(x)}.`);
    }
    case "not": {
      const x = live(watchEval(n.x, vars), watchSrc(n.x));
      if (typeof x !== "boolean") throw watchError(`! needs a bool, and ${watchSrc(n.x)} is ${watchKind(x)}.`);
      return !x;
    }
    case "neg": {
      const x = live(watchEval(n.x, vars), watchSrc(n.x));
      if (!isNum(x)) throw watchError(`- needs a number, and ${watchSrc(n.x)} is ${watchKind(x)}.`);
      return -x;
    }
    case "bin": {
      const a = live(watchEval(n.a, vars), watchSrc(n.a));
      if (n.op === "&&" || n.op === "||") {
        if (typeof a !== "boolean") throw watchError(`${n.op} needs bools, and ${watchSrc(n.a)} is ${watchKind(a)}.`);
        if (n.op === "&&" ? !a : a) return a;
        const b = live(watchEval(n.b, vars), watchSrc(n.b));
        if (typeof b !== "boolean") throw watchError(`${n.op} needs bools, and ${watchSrc(n.b)} is ${watchKind(b)}.`);
        return b;
      }
      const b = live(watchEval(n.b, vars), watchSrc(n.b));
      const both = `${watchSrc(n.a)} (${watchKind(a)}) and ${watchSrc(n.b)} (${watchKind(b)})`;
      if (n.op === "==" || n.op === "!=") {
        let eq: boolean;
        if (a === null || b === null) eq = a === b;
        else if (isNum(a) && isNum(b)) {
          const [x, y] = numPair(a, b, both);
          eq = x === y;
        }
        else if (typeof a === typeof b && (typeof a === "string" || typeof a === "boolean")) eq = a === b;
        else if (typeof a === "object" || typeof b === "object") throw watchError(`A list or a map can only be compared with nil: ${both}.`);
        else throw watchError(`${n.op} cannot compare ${both}.`);
        return n.op === "==" ? eq : !eq;
      }
      if (n.op === "+" && typeof a === "string" && typeof b === "string") return a + b;
      if (!(isNum(a) && isNum(b)) && !(typeof a === "string" && typeof b === "string" && n.op !== "-" && n.op !== "*"))
        throw watchError(`${n.op} cannot work on ${both}.`);
      const [x, y] = typeof a === "string" ? [a, b as string] : numPair(a as number | bigint, b as number | bigint, both);
      switch (n.op) {
        case "<":
          return x < y;
        case "<=":
          return x <= y;
        case ">":
          return x > y;
        case ">=":
          return x >= y;
        case "+":
          return (x as number) + (y as number);
        case "-":
          return (x as number) - (y as number);
        default:
          return (x as number) * (y as number);
      }
    }
  }
}

/** A watch's answer as the page writes it: text quoted, nil as nil, a list or a map by its size. */
export function watchText(x: unknown): string {
  if (x === null) return "nil";
  if (typeof x === "string") return JSON.stringify(x);
  if (Array.isArray(x)) {
    const t = keptLength(x).total;
    return `[${t} ${t === 1 ? "item" : "items"}]`;
  }
  if (x && typeof x === "object") {
    const t = keptFields(x as Record<string, unknown>).total;
    return `{${t} ${t === 1 ? "field" : "fields"}}`;
  }
  return String(x);
}

/** Why a watch cannot be read, or "" when it can: the page checks it before keeping it. */
export function watchProblem(expr: string): string {
  const src = expr.trim();
  if (src.length > WATCH_MAX) return `A watch is at most ${WATCH_MAX} characters.`;
  try {
    watchParse(src);
    return "";
  } catch (e) {
    if (e instanceof WatchStop) return e.message;
    if (e instanceof RangeError) return "The expression is nested too deeply to read.";
    throw e;
  }
}

/** A watch worked out on the values one hit kept (`probeVars`): lists and maps as the gateway sent them (JSON), and
 *  a top-level scalar from its text, so a kept string that reads as a number compares as one. */
export function watchValue(expr: string, vars: [string, string][]): WatchResult {
  const problem = watchProblem(expr);
  if (problem) return { kind: "error", text: problem };
  const kept = new Map<string, unknown>(
    vars.map(([k, v]) => {
      const t = valueTree(v);
      return [k, t === v ? keptScalar(v) : t];
    }),
  );
  try {
    const x = live(watchEval(watchParse(expr.trim()), kept), expr.trim());
    return { kind: "value", text: watchText(x) };
  } catch (e) {
    if (e instanceof WatchStop) return { kind: e.kind, text: e.message };
    if (e instanceof RangeError) return { kind: "error", text: "The expression is nested too deeply to work out." };
    throw e;
  }
}

/** The watches kept for one probe in this browser (`readWatches`, `writeWatches`): a list of distinct expressions. */
export const watchesKey = (probe: string) => `ahto.debug.watches.${probe}`;
export function parseWatches(text: string | null): string[] {
  try {
    const v = JSON.parse(text ?? "[]") as unknown;
    if (!Array.isArray(v)) return [];
    const out: string[] = [];
    for (const x of v) if (typeof x === "string" && x.trim() && x.length <= WATCH_MAX && !out.includes(x.trim())) out.push(x.trim());
    return out.slice(0, WATCHES_MAX);
  } catch {
    return [];
  }
}

/** Why a new probe cannot be asked for yet, or "" when it can: a logpoint needs a message, and a message has a
 *  byte limit. */
export function probeProblem(p: Pick<NewProbe, "kind" | "message" | "service" | "version" | "line">): string {
  if (!p.service || !p.version) return "Pick a running build.";
  if (!(p.line >= 1)) return "Pick a line.";
  const m = p.message ?? "";
  if (p.kind === "logpoint" && !m.trim()) return "A logpoint needs a message.";
  if (p.kind !== "logpoint" && m) return `A ${p.kind} takes no message.`;
  if (new TextEncoder().encode(m).length > PROBE_LIMITS.message) return `The message is over ${PROBE_LIMITS.message} bytes.`;
  return "";
}

// Agent runs (chunk 4): the run table that `ahto serve` keeps (RFC 0024), read through the agent service's
// ListRuns, GetRun and ListRunEvents (GET /v1/agents/runs). Admins only, and UNAVAILABLE outside `ahto serve`.
// The same three are MCP tools (agent_list_runs, agent_get_run, agent_list_run_events), so an agent reads what
// this page shows.

/** One run as GET /v1/agents/runs writes it. `exit_code` is absent until the run ends, and for a lost run. */
export type AgentRun = {
  id: string;
  agent: string;
  peer: string;
  state: string;
  created_at: string | null;
  queued_at: string | null;
  assigned_at: string | null;
  started_at: string | null;
  ended_at: string | null;
  lease_until: string | null;
  exit_code?: number | null;
  error: string;
  seq: string;
  task_id: string;
  base_commit: string;
  /** The model the run used. Empty for a run made before the gateway kept it; absent on an older gateway. */
  model?: string;
  /** What the run used, set when it ends: tokens read, written and served from the model's cache (int64, so
   *  strings), the cost when the agent reports one (the claude CLI does, chat agents do not) and its turns.
   *  0 means not reported. */
  input_tokens?: string | number;
  output_tokens?: string | number;
  cached_tokens?: string | number;
  cost_usd?: number;
  /** Whether the gateway knows the price (RFC 0030 part D). A gateway before it sends no such field. */
  cost_known?: boolean;
  turns?: number;
  /** The tool calls the run made and how many failed, set when it ends. An older gateway sends neither, and
   *  0 means none or not reported. */
  tool_calls?: number;
  failed_tool_calls?: number;
};
/** One entry of a run's log: a state change (`from` and `to`) or what the agent did (`text`, cut to 8 KiB). */
export type RunEvent = { run_id: string; seq: string; time: string | null; kind: string; from: string; to: string; peer: string; text: string };
export type RunFilter = { agent?: string; peer?: string; states?: string[]; page_size?: number; page_token?: string };

/** The states in the order a run moves through them; the last four are ends. `cancelled` is CancelRun's end
 *  (src/runs: Cancelled), which keeps what the run had. */
export const RUN_STATES = ["queued", "assigned", "running", "finished", "failed", "lost", "cancelled"] as const;
/** The agents a run can name (proto/ahto/agent/v1/agent.proto). */
export const RUN_AGENTS = ["claude", "codex", "grok", "mistral", "ollama"] as const;
/** The exit code the gateway writes when a run ended with no exit status (src/runs: NoExitCode). */
export const NO_EXIT = -1;
/** The most events the gateway gives in one read (ListRunEvents' limit). */
export const RUN_EVENTS_MAX = 1000;

export const runQuery = (f: RunFilter) => {
  const q = new URLSearchParams();
  if (f.agent) q.set("agent", f.agent);
  if (f.peer) q.set("peer", f.peer);
  for (const s of f.states ?? []) q.append("states", s);
  if (f.page_size) q.set("page_size", String(f.page_size));
  if (f.page_token) q.set("page_token", f.page_token);
  const s = q.toString();
  return s ? `?${s}` : "";
};
const runAt = (id: string) => `/v1/agents/runs/${encodeURIComponent(id)}`;

/** The peers to offer in a Peer filter: the ones the runs name, plus the one picked (its runs may be gone), sorted. */
export const runPeers = (runs: Pick<AgentRun, "peer">[], picked = ""): string[] =>
  [...new Set([...runs.map((r) => r.peer), picked].filter(Boolean))].sort();

export const listRuns = (f: RunFilter, signal?: AbortSignal) => call<{ runs: AgentRun[]; next_page_token: string }>(`/v1/agents/runs${runQuery(f)}`, opt(signal));
export const getRun = (id: string, signal?: AbortSignal) => call<{ run: AgentRun }>(runAt(id), opt(signal)).then((r) => r.run);
export const listRunEvents = (id: string, after: number, signal?: AbortSignal, limit = RUN_EVENTS_MAX) =>
  call<{ events: RunEvent[] }>(`${runAt(id)}/events?after_seq=${after}&limit=${limit}`, opt(signal)).then((r) => r.events ?? []);

/** One MCP session the gateway logged: a stdio or SSE session, or a stateless HTTP client's calls until it
 *  rests for AGENT_LIMITS.restMinutes (src/protocol/calllog.go). */
export type AgentSession = { id: string; transport: string; client: string; start_time: string | null; last_time: string | null; calls: number; errors: number };
/** One tools/call of a session. `arguments` and `result` are kept cut, with secret-looking keys masked; an
 *  identity tool keeps neither. `result_bytes` is the whole answer's size. */
export type AgentCall = {
  seq: number;
  time: string | null;
  tool: string;
  duration_ms: string | number;
  error: string;
  arguments: string;
  arguments_cut: boolean;
  result: string;
  result_cut: boolean;
  result_bytes: string | number;
};
/** What the log keeps (src/protocol/calllog.go: maxLog*, httpSessionGap). */
export const AGENT_LIMITS = { sessions: 100, calls: 1000, argumentBytes: 2048, resultBytes: 4096, restMinutes: 30 } as const;
/** The text a masked value is kept as. */
export const MASKED = "[masked]";

export const listAgentSessions = (signal?: AbortSignal) =>
  call<{ sessions: AgentSession[]; enabled: boolean }>("/v1/debug/agent/sessions", opt(signal)).then((r) => ({ sessions: r.sessions ?? [], enabled: !!r.enabled }));
export const getAgentSession = (id: string, signal?: AbortSignal) =>
  call<{ session: AgentSession; calls: AgentCall[] }>(`/v1/debug/agent/sessions/${encodeURIComponent(id)}`, opt(signal)).then((r) => ({ session: r.session, calls: r.calls ?? [] }));

/** How many values the log masked in kept text. */
export const maskedCount = (s: string) => s.split(`"${MASKED}"`).length - 1;

/** Kept JSON laid out two spaces deep, every token as it was (no number is re-read, so none loses digits).
 *  Text that is cut or is not one JSON value comes back as it was. */
export function indentJSON(s: string, cut = false): string {
  if (cut || !s) return s;
  try {
    JSON.parse(s);
  } catch {
    return s;
  }
  let out = "";
  let depth = 0;
  let str = false;
  const nl = () => `\n${"  ".repeat(depth)}`;
  for (let i = 0; i < s.length; i++) {
    const c = s[i];
    if (str) {
      out += c;
      if (c === "\\") out += s[++i];
      else if (c === '"') str = false;
      continue;
    }
    if (c === " " || c === "\n" || c === "\t" || c === "\r") continue;
    if (c === '"') {
      str = true;
      out += c;
    } else if (c === "{" || c === "[") {
      let j = i + 1;
      while (" \n\t\r".includes(s[j] ?? "x")) j++;
      if (s[j] === (c === "{" ? "}" : "]")) {
        out += c + s[j];
        i = j;
      } else {
        depth++;
        out += c + nl();
      }
    } else if (c === "}" || c === "]") {
      depth--;
      out += nl() + c;
    } else if (c === ",") out += c + nl();
    else if (c === ":") out += ": ";
    else out += c;
  }
  return out;
}

/** Whether a run can still change: queued, assigned or running. */
export const runOpen = (r: Pick<AgentRun, "state">) => r.state === "queued" || r.state === "assigned" || r.state === "running";

/** The run views in the address (`state`): every run, the ones that can still change, or one end. The ends come
 *  from RUN_STATES and are worded by `runStateText`, so a new end state shows here with no second list. */
export const RUN_VIEWS: [string, string][] = [
  ["", "All"],
  ["open", "Open"],
  ...RUN_STATES.slice(3).map((s): [string, string] => [s, runStateText(s)[0]]),
];

/** What a run's state means to a person, as [label, tone]. */
export function runStateText(state: string): [string, "muted" | "info" | "warn" | "live" | "bad"] {
  switch (state) {
    case "queued":
      return ["Queued", "muted"];
    case "assigned":
      return ["Assigned", "info"];
    case "running":
      return ["Running", "live"];
    case "finished":
      return ["Finished", "info"];
    case "failed":
      return ["Failed", "bad"];
    case "lost":
      return ["Lost", "warn"];
    case "cancelled":
      return ["Cancelled", "muted"];
    default:
      return [state || "unknown", "muted"];
  }
}

/** A run's exit code as a person reads it, as [short, long]: "0" is a good end, -1 none, absent on a lost or open
 *  run. */
export function exitText(r: Pick<AgentRun, "state" | "exit_code">): [string, string] {
  const c = r.exit_code;
  if (c === undefined || c === null) {
    if (r.state === "lost") return ["—", "None: the run was lost before it ended."];
    if (r.state === "cancelled") return ["—", "None: the run was cancelled before it ended."];
    return runOpen(r) ? ["", "Not ended yet."] : ["—", "No exit code was recorded."];
  }
  if (c === NO_EXIT) return ["none", "No exit status: the agent talks HTTP, never started a program, or was stopped first."];
  if (c === 0) return ["0", "Exit 0: the agent ended well."];
  return [String(c), `Exit ${c}: the agent's program ended with an error.`];
}

/** One step of a run: how long it was in a state. `ms` runs to `now` for the state it is in. */
export type RunStep = { state: "queued" | "assigned" | "running"; start: string; ms: number; current: boolean };

/** The time a run spent queued, assigned and running, from its row's times. A step the run never reached is left
 *  out; an open run's current step runs to `now`. */
export function runSteps(r: AgentRun, now: number): RunStep[] {
  const end = r.ended_at ? Date.parse(r.ended_at) : NaN;
  const marks: [RunStep["state"], string | null][] = [
    ["queued", r.queued_at || r.created_at],
    ["assigned", r.assigned_at],
    ["running", r.started_at],
  ];
  const out: RunStep[] = [];
  marks.forEach(([state, start], i) => {
    if (!start) return;
    const t = Date.parse(start);
    if (Number.isNaN(t)) return;
    const next = marks.slice(i + 1).find(([, s]) => s && !Number.isNaN(Date.parse(s)));
    const stop = next?.[1] ? Date.parse(next[1]) : Number.isNaN(end) ? now : end;
    const current = !next && Number.isNaN(end) && runOpen(r);
    out.push({ state, start, ms: Math.max(0, stop - t), current });
  });
  return out;
}

/** How long a run ran: from its start to its end, or to `now` while it runs; null before it starts. */
export function runMs(r: Pick<AgentRun, "started_at" | "ended_at" | "state">, now: number): number | null {
  const s = r.started_at ? Date.parse(r.started_at) : NaN;
  if (Number.isNaN(s)) return null;
  const e = r.ended_at ? Date.parse(r.ended_at) : runOpen(r) ? now : NaN;
  return Number.isNaN(e) ? null : Math.max(0, e - s);
}

/** An open run's lease as a person reads it. The peer renews it every third of its length; when it runs out the
 *  gateway marks the run lost, so a lease already out says the peer stopped answering. */
export function leaseText(leaseUntil: string | null | undefined, now: number): string {
  const at = leaseUntil ? Date.parse(leaseUntil) : NaN;
  if (Number.isNaN(at)) return "—";
  return at > now ? `${usText((at - now) * 1000)} left` : `ran out ${usText((now - at) * 1000)} ago: the run is about to be marked lost`;
}

/** Where a run's events skip a seq: each gap as [first missing, last missing]. The log starts at 1 and adds one
 *  per event, so a gap means the gateway dropped or has not yet written an event in between. */
export function seqGaps(events: Pick<RunEvent, "seq">[]): [number, number][] {
  const out: [number, number][] = [];
  let want = 1;
  for (const e of events) {
    const n = int(e.seq);
    if (n > want) out.push([want, n - 1]);
    if (n >= want) want = n + 1;
  }
  return out;
}

/** An event kind's name for a person; a kind this page does not know shows as sent, with spaces. */
export function eventKindText(kind: string): string {
  const known: Record<string, string> = {
    state: "State",
    prompt: "Prompt",
    tool_call: "Tool call",
    tool_result: "Tool result",
    usage: "Usage",
    answer: "Answer",
    late_finish: "Late finish",
    dispatched: "Dispatched",
    patch: "Changes",
    error: "Error",
  };
  return known[kind] ?? (kind ? kind[0].toUpperCase() + kind.slice(1).replaceAll("_", " ") : "Event");
}

/** An event's text as the page shows it. A dispatched run's "by <person>, caller run <id>" shows the person
 *  through personText, so an address never reaches the page; any other text is as sent. */
export function eventText(kind: string, text: string): string {
  if (kind !== "dispatched") return text;
  const m = /^by (.*?), caller run (.*)$/s.exec(text);
  return m ? `by ${personText(m[1]) || "someone"}, caller run ${m[2]}` : personText(text);
}

/** A tool event's text split into the tool's name and the rest: a call is "name input", a result "name: output"
 *  or "name failed: output". `failed` is true for a failed result. Any other text is all `rest`. */
export function toolParts(kind: string, text: string): { name: string; rest: string; failed: boolean } {
  if (kind === "tool_call") {
    const i = text.indexOf(" ");
    return i < 0 ? { name: text, rest: "", failed: false } : { name: text.slice(0, i), rest: text.slice(i + 1), failed: false };
  }
  if (kind === "tool_result") {
    const m = /^(\S+?)( failed)?: ([\s\S]*)$/.exec(text);
    if (m) return { name: m[1], rest: m[3], failed: !!m[2] };
  }
  return { name: "", rest: text, failed: false };
}

/** The most characters of a prompt a run's title keeps. */
export const RUN_TITLE = 90;

/** A run's title: the first line of what the agent was asked (its prompt event), on one line, masked as
 *  `hideLocal` masks and cut to RUN_TITLE characters. "" when the run has no prompt event. */
export function runTitle(events: Pick<RunEvent, "kind" | "text">[]): string {
  const p = events.find((e) => e.kind === "prompt");
  const t = oneLine(hideLocal(p?.text.split("\n").find((l) => l.trim()) ?? ""));
  return t.length > RUN_TITLE ? `${t.slice(0, RUN_TITLE - 1).trimEnd()}…` : t;
}

/** What a run changed, read from its last patch event (PatchText in src/agent/runs.go): the files, the
 *  commands the agent ran, the hosts its sandbox reached and the ones it was refused, each masked as
 *  `hideLocal` masks. `tooLarge` is a diff cut at its size limit, `cut` a list cut at its cap. The diff's
 *  hash is left out. null for a run with no patch event. */
export type RunChanges = { files: string[]; commands: string[]; hosts: string[]; refused: string[]; tooLarge: boolean; cut: boolean };
export function runChanges(events: Pick<RunEvent, "kind" | "text">[]): RunChanges | null {
  const p = [...events].reverse().find((e) => e.kind === "patch");
  if (!p) return null;
  const out: RunChanges = { files: [], commands: [], hosts: [], refused: [], tooLarge: false, cut: false };
  const key = { files: "files", commands: "commands", hosts: "hosts", "refused hosts": "refused" } as const;
  for (const line of p.text.split("\n")) {
    const m = /^(files|commands|hosts|refused hosts): (.*)$/.exec(line);
    if (m) {
      const k = m[1] as keyof typeof key;
      out[key[k]] = m[2] === "none" ? [] : m[2].split(k === "commands" ? "; " : ", ").map(hideLocal);
    } else if (line.startsWith("diff sha256: ")) out.tooLarge = line.endsWith(" (too large to send)");
    else if (line === "some lists are cut at their cap") out.cut = true;
  }
  return out;
}

/** A run's tool calls: how many it made, how many answered with a failure and the newest failure's seq. */
export function toolTally(events: Pick<RunEvent, "kind" | "text" | "seq">[]): { calls: number; failed: number; lastFailed: string } {
  let calls = 0;
  let failed = 0;
  let lastFailed = "";
  for (const e of events) {
    if (e.kind === "tool_call") calls++;
    else if (e.kind === "tool_result" && toolParts(e.kind, e.text).failed) {
      failed++;
      lastFailed = e.seq;
    }
  }
  return { calls, failed, lastFailed };
}

/** int64 fields come as strings; a missing one is 0. */
export const int = (s: string | number | null | undefined) => {
  const n = typeof s === "number" ? s : Number(s ?? 0);
  return Number.isFinite(n) ? n : 0;
};

/** What a run used, or null when it reported nothing: a run still open, a run made before the gateway kept
 *  usage, or an agent that sends none. */
export type RunUsage = { input: number; output: number; cached: number; cost: number; costKnown: boolean; turns: number; tools: number; failed: number };
/** The one rule for whether a run's price is known: the gateway says so with cost_known; a gateway or a row
 *  without the field reads known only when it carries a cost above 0, so a 0 never passes for a price. */
export const runCostKnown = (r: AgentRun): boolean => (typeof r.cost_known === "boolean" ? r.cost_known : int(r.cost_usd) > 0);
export const runUsage = (r: AgentRun): RunUsage | null => {
  const u = { input: int(r.input_tokens), output: int(r.output_tokens), cached: int(r.cached_tokens), cost: int(r.cost_usd), costKnown: runCostKnown(r), turns: int(r.turns), tools: int(r.tool_calls), failed: int(r.failed_tool_calls) };
  return u.input || u.output || u.cached || u.cost || u.turns || u.tools || u.failed ? u : null;
};

/** A run's tool calls for a table cell: the count and how many failed, or null when none were reported. */
export const toolsText = (u: RunUsage | null): { text: string; failed: string } | null =>
  u && (u.tools || u.failed) ? { text: String(u.tools), failed: u.failed ? `${u.failed} failed` : "" } : null;

/** A cost in US dollars: cents, or four places under a cent so a cheap run does not read as $0.00. */
export const usdText = (usd: number) => `$${usd.toFixed(usd > 0 && usd < 0.01 ? 4 : 2)}`;

/** A run's cost for a cell: the dollars when the price is known, else "cost unknown" (never "$0.00"). */
export const costText = (u: RunUsage): { text: string; known: boolean } =>
  u.costKnown ? { text: usdText(u.cost), known: true } : { text: "cost unknown", known: false };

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

/** A span attribute's value under the first of `keys` it carries; "" when none. */
export function attrOf(s: Span, ...keys: string[]): string {
  for (const k of keys) {
    const a = s.attributes.find((x) => x.key === k);
    if (a && a.value !== "") return a.value;
  }
  return "";
}

/** The HTTP status a span answered, under the current semantic conventions or the old one; "" when it has none. */
export const httpStatusOf = (s: Span) => attrOf(s, "http.response.status_code", "http.status_code");

/** What a waterfall bar shows: a failed span, a database call, a call out of the service, or work inside it. */
export type SpanSort = "error" | "db" | "out" | "in";
export function spanSort(s: Span): SpanSort {
  if (s.error) return "error";
  if (attrOf(s, "db.system", "db.system.name")) return "db";
  if (s.kind === "client" || s.kind === "producer") return "out";
  return "in";
}

/** The span a trace opens on: the failed span where the error began (one with an exception event, else the
 *  deepest failed one), or the root when nothing failed. "" for a trace with no spans. */
export function focusOf(bars: Bar[]): string {
  const failed = bars.filter((b) => b.span.error);
  const thrown = failed.find((b) => b.span.events.some((e) => e.name === "exception"));
  if (thrown) return thrown.span.span_id;
  const deepest = failed.reduce<Bar | null>((d, b) => (!d || b.depth > d.depth ? b : d), null);
  return (deepest ?? bars[0])?.span.span_id ?? "";
}

/** The services in a trace in the order they first appear, with their span and failed-span counts. */
export function servicesOf(spans: Span[]): { service: string; spans: number; errors: number }[] {
  const by = new Map<string, { service: string; spans: number; errors: number }>();
  for (const s of spans) {
    const name = s.service || "unknown";
    const row = by.get(name) ?? { service: name, spans: 0, errors: 0 };
    row.spans++;
    if (s.error) row.errors++;
    by.set(name, row);
  }
  return [...by.values()];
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

/** The attribute keys OpenTelemetry writes a span's source file under, new and old. */
const FILE_KEYS = new Set(["code.file.path", "code.filepath"]);

/** A folder on a build or run machine inside a value: under a home, build or system root, or a Windows
 *  drive, up to the next space, quote or ":line". A URL path ("/v1/source/file") is not one. */
const DISK_PATH =
  /(?<![\w.~/-])(?:\/(?:home|Users|root|tmp|private|var|opt|srv|mnt|usr|go|build|builds|workspace|workspaces|runner|github)\/|[A-Za-z]:[\\/]|~[\\/])[^\s"'():]+/g;

/** Attributes that hold an address or a route rather than a file. */
const NOT_A_FILE = /^(http|url|server|client|network|rpc|messaging)\./;

/** A home folder at the start of a path: "/Users/<name>", "/home/<name>", "/root" or "C:\\Users\\<name>"
 *  (also with the doubled backslashes of JSON text). */
const HOME = /^(?:\/(?:Users|home)\/[^/\\]+|\/root|[A-Za-z]:[\\/]+Users[\\/]+[^\\/]+)(?=[\\/]|$)/i;

/** A path without the machine's folders: cut to its last three segments after "…/" when it has more, and
 *  a home folder written "~", so a short path under a home never shows the person's name. */
const lastSegs = (p: string) => {
  const home = HOME.exec(p)?.[0] ?? (/^~(?=[\\/]|$)/.test(p) ? "~" : "");
  const segs = p.slice(home.length).split(/[\/\\]/).filter(Boolean);
  if (segs.length > 3) return `…/${segs.slice(-3).join("/")}`;
  return home ? ["~", ...segs].join("/") : p;
};

/** A file: URL's scheme, so the path in it is read as a path on a disk. */
const FILE_URL = /\bfile:\/\/(?:localhost)?(?=\/)/gi;

/** A home folder anywhere in a path, with the folders before it on the same path: "/Users/<name>",
 *  "/home/<name>", "/mnt/c/Users/<name>", "/var/home/<name>", "-I/Users/<name>" and "C:\\Users\\<name>". A
 *  name with spaces ("Jane Doe") runs to the next separator or the end of the text. */
const HOME_ANY =
  /(?:[A-Za-z]:[\\/]+[Uu]sers|(?:[\\/][\w.-]+)*?[\\/]+(?:Users|home))[\\/]+(?:[\w.-]+(?: [\w.-]+)+(?=[\\/]|$)|[^\s\\/"'<>|:*?()]+)/g;

/** Another person's home written the shell's way: "~sam/work". */
const TILDE_USER = /(?<![\w~])~[A-Za-z_][\w.-]*(?=[\\/])/g;

/** The start of an address that a byte limit cut ("name.surname@exa"), at the end of a kept text. */
const CUT_EMAIL = /[\w.!#$%&'*+=?^`{|}~-]+@[\w.-]*$/;

/** One text with nothing of this machine in it: a file: URL loses its scheme, a home folder and the
 *  folders before it read "~", another folder on a disk is cut as `lastSegs` cuts it, and an email
 *  address is hidden (`hideEmails`). */
const hideText = (s: string) =>
  hideEmails(s.replace(FILE_URL, "").replace(TILDE_USER, "~").replace(HOME_ANY, "~").replace(DISK_PATH, lastSegs));

/** A JSON string, a run of text without quotes, or a lone quote (a string a byte limit cut). */
const PIECES = /"(?:[^"\\\n]|\\.)*"|[^"]+|"/g;

/** Text with nothing of this machine in it, as `hideText` masks it. Each JSON string is decoded, masked
 *  and written back, so an escape next to a path ("\"/Users/x\"", "\\n<addr>") is never cut and text
 *  that was JSON stays JSON. An address a byte limit cut at the end of the text is hidden too. */
export const hideLocal = (s: string) =>
  s
    .replace(PIECES, (m) => {
      if (m.length > 1 && m.startsWith('"') && m.endsWith('"')) {
        try {
          const v: unknown = JSON.parse(m);
          if (typeof v === "string") return JSON.stringify(hideText(v));
        } catch {
          // Not a JSON string (text with a quote in it): masked as text.
        }
      }
      return hideText(m);
    })
    .replace(CUT_EMAIL, EMAIL_HIDDEN);

/** A key or a string an argument line shows bare: not empty, no space, quote or "=" in it. */
const bare = (x: string) => x !== "" && !/[\s"=]/.test(x);

/** A call's arguments on one line as `key=value`: a string as it is (as JSON when it holds a space, a quote
 *  or "=", and a key the same), any other value as its JSON. Text that is not one JSON object (an argument
 *  list cut short) is kept on one line as it was. Masked first, so no path or address of this machine
 *  shows. */
export function argsLine(s: string): string {
  const text = hideLocal(s);
  let v: unknown;
  try {
    v = JSON.parse(text);
  } catch {
    return oneLine(text);
  }
  if (!v || typeof v !== "object" || Array.isArray(v)) return oneLine(text);
  return Object.entries(v)
    .map(([k, x]) => `${bare(k) ? k : JSON.stringify(k)}=${typeof x === "string" && bare(x) ? x : JSON.stringify(x)}`)
    .join(" ");
}

/** What a call answered, in a few words: the failure; "N rows" for a query; the path of a file it read;
 *  the answer's first list that has items, with its length or, when it is the only list, the answer's
 *  whole-number `total` ("files: 2"); else the kept text on one line. Masked as `hideLocal` masks. An
 *  answer too big to keep says so. */
export function answerSummary(c: Pick<AgentCall, "error" | "result" | "result_cut">): string {
  if (c.error) return oneLine(hideLocal(c.error));
  if (!c.result) return c.result_cut ? "too big to keep" : "";
  const text = hideLocal(c.result);
  let v: unknown;
  try {
    v = JSON.parse(text);
  } catch {
    return oneLine(text);
  }
  if (!v || typeof v !== "object" || Array.isArray(v)) return oneLine(text);
  const o = v as Record<string, unknown>;
  if (Array.isArray(o.rows)) return `${o.rows.length} ${o.rows.length === 1 ? "row" : "rows"}${o.truncated === true ? ", cut" : ""}`;
  if (Array.isArray(o.groups)) {
    const n = o.groups.reduce((sum: number, g) => sum + (Number((g as { total?: unknown })?.total) || 0), 0);
    return `${n} ${n === 1 ? "hit" : "hits"}`;
  }
  const entry = o.entry as { path?: unknown; lines?: unknown } | undefined;
  if (entry && typeof entry.path === "string") return entry.lines ? `${entry.path}, ${entry.lines} lines` : entry.path;
  const lists = Object.entries(o).filter((e): e is [string, unknown[]] => Array.isArray(e[1]));
  const list = lists.find(([, x]) => x.length) ?? lists[0];
  if (list) {
    const t = o.total;
    const total = typeof t === "number" ? t : typeof t === "string" && /^\d+$/.test(t) ? Number(t) : NaN;
    return `${list[0]}: ${lists.length === 1 && Number.isInteger(total) ? total : list[1].length}`;
  }
  return oneLine(text);
}

/** A span's attributes as the inspector shows them, without the build machine's folders. The source file
 *  is the repository's own path when the span's code resolved ("src/source/service.go"), and the folder
 *  above it is cut from the other values too (an exception's stack trace). Any other folder on a disk
 *  keeps its last three segments after "…/". */
export function attrRows(attrs: { key: string; value: string }[], code: CodeRef | null | undefined): [string, string][] {
  const file = attrs.find((a) => FILE_KEYS.has(a.key))?.value ?? "";
  const rel = code?.path ?? "";
  const root = rel && file.endsWith(`/${rel}`) ? file.slice(0, file.length - rel.length) : "";
  const tidy = (v: string) => hideText(root ? v.split(root).join("") : v);
  return attrs.map((a) => {
    if (FILE_KEYS.has(a.key)) return [a.key, root || a.value === rel ? rel || a.value : hideText(a.value)];
    return [a.key, NOT_A_FILE.test(a.key) ? hideEmails(a.value) : tidy(a.value)];
  });
}

/** A Go function name without its module path: "github.com/a/b/src/source.(*Server).file" reads
 *  "source.(*Server).file". A slash inside a receiver or type parameters is kept. */
export function funcText(fn: string): string {
  const name = fn.replace(/\((?:\.\.\.|[^()]*)\)$/, ""); // the argument list a Go stack prints: (...), (), (0x1, 0x2)
  const stop = name.search(/[([]/);
  const head = stop < 0 ? name : name.slice(0, stop);
  return name.slice(head.lastIndexOf("/") + 1);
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
 *  `shown` is the hook's `error`; `held` is its `detail` (api.ts userError): for an internal or unavailable failure
 *  `shown` is only a short line, so the patterns below match the server's text in `held` when there is one.
 *  The store cases follow src/debug/service.go, which answers UNAVAILABLE with "the debug store is not open"
 *  and, when opening failed, the reason ("the next call tries again: …"); the gateway opens the store again on
 *  the next call, so Try again is the way back. DuckDB names the process that holds its lock. */
export function readFailure(shown: string, held = ""): { title: string; text: string; detail: string } {
  const error = held || shown;
  // `held` is text the page must not show (it goes to the console); only a line the page may already show goes under Details.
  const detail = held ? "" : serverText(shown);
  const where = held ? "The console" : "Details";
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
      ? { title: "The Debugger's store could not open", text: `${where} has the reason. Fix it, then try again.`, detail }
      : { title: "The Debugger's store is not open", text: "Only ahto serve opens it. Start this gateway with ahto serve.", detail };
  return { title: "Could not read from the Debugger", text: `The gateway answered with an error. Try again. ${where} has its text.`, detail };
}

/** A failed run read as people read it, in readFailure's shape. The cases follow src/agent (refuse and table)
 *  and src/identity/authorize.go, where the agent service is for admins only. */
export function runFailure(shown: string, held = ""): { title: string; text: string; detail: string } {
  const error = held || shown;
  // `held` is text the page must not show (it goes to the console); only a line the page may already show goes under Details.
  const detail = held ? "" : serverText(shown);
  const where = held ? "The console" : "Details";
  if (unserved(error)) return { title: "This gateway keeps no agent runs", text: "Start it from a build of ahto that runs agents.", detail };
  if (/keeps no run table/i.test(error))
    return { title: "Runs are kept by ahto serve", text: "This gateway keeps no run table. Start it with ahto serve; runs started after that show here.", detail };
  if (/run table is not open/i.test(error)) return { title: "The run table could not open", text: `${where} has the reason. Fix it, then try again.`, detail };
  if (/agents run on the owner's machine only|agents are off while/i.test(error))
    return { title: "Agents are off on this gateway", text: "Agents run only on a gateway that is not public and takes no remote clients.", detail };
  if (/no grant of yours allows this call/i.test(error))
    return { title: "Runs are for admins", text: "Only an admin of this gateway can read agent runs. Sign in as one.", detail };
  return { title: "Could not read the runs", text: `The gateway answered with an error. Try again. ${where} has its text.`, detail };
}

/** A failed read of the agent session log, in readFailure's shape. The cases follow src/debug/agent.go. */
export function agentFailure(shown: string, held = ""): { title: string; text: string; detail: string } {
  const error = held || shown;
  // `held` is text the page must not show (it goes to the console); only a line the page may already show goes under Details.
  const detail = held ? "" : serverText(shown);
  const where = held ? "The console" : "Details";
  if (unserved(error)) return { title: "This gateway keeps no agent log", text: "Start it from a build of ahto that logs agent calls.", detail };
  if (/this gateway is public/i.test(error))
    return { title: "The agent log is off on a public gateway", text: "It is kept only on a gateway that listens on this machine.", detail };
  if (/accepts remote clients/i.test(error))
    return { title: "The agent log is off while remote clients are allowed", text: "Turn off protocol.allow_remote to keep it.", detail };
  if (/is not in the log|keeps no agent sessions/i.test(error))
    return { title: "This session is no longer in the log", text: "The log is kept in memory: a restart, or newer sessions past the limit, drop it.", detail };
  return { title: "Could not read the agent log", text: `The gateway answered with an error. Try again. ${where} has its text.`, detail };
}

/** A Go line without its comments and with its strings and runes emptied, so their braces and names are not read. */
function goCode(line: string): string {
  return line
    .replace(/"(?:[^"\\]|\\.)*"|`[^`]*`|'(?:[^'\\]|\\.)*'/g, '""')
    .replace(/\/\*.*?\*\//g, " ")
    .replace(/\/\/.*$/, "");
}

/** goCode for each line, and a `/* ... *\/` comment over several lines is dropped too. */
function goLines(lines: string[]): string[] {
  let inComment = false;
  return lines.map((raw) => {
    let s = raw;
    if (inComment) {
      const end = s.indexOf("*/");
      if (end < 0) return "";
      s = s.slice(end + 2);
      inComment = false;
    }
    s = goCode(s);
    const open = s.indexOf("/*");
    if (open >= 0) {
      inComment = true;
      s = s.slice(0, open);
    }
    return s;
  });
}

/** How many more `)` than `(` a text has. */
function parens(s: string): number {
  let d = 0;
  for (const ch of s) d += ch === ")" ? 1 : ch === "(" ? -1 : 0;
  return d;
}

/** Where in `t`, which ends with the `{` that opens a block, the `func` whose body that `{` opens starts, or -1.
 *  The `func` must reach the `{` with its parentheses closed and no other brace on the way, so a func-typed
 *  parameter (`cb func(int) error`) and a func type in a literal (`[]func() error{a, b}`) are not it. The braces of
 *  an `interface{...}` or `struct{...}` type on the way are passed over (`map[string]interface{} {`). The first
 *  such `func` is it, so a func-typed result (`func mk(n int) func() int {`) is not taken for the function. */
function bodyFunc(t: string): number {
  const end = t.length - 1;
  for (const m of t.matchAll(/\bfunc\b/g)) {
    const at = m.index ?? 0;
    let depth = 0;
    let c = at;
    for (; c < end; c++) {
      const ch = t[c];
      if (ch === "(") depth++;
      else if (ch === ")" && --depth < 0) break;
      else if (ch === "{" && /\b(?:interface|struct)\s*$/.test(t.slice(at, c))) {
        let inner = 0;
        for (; c < end; c++) {
          if (t[c] === "{") inner++;
          else if (t[c] === "}" && --inner === 0) break;
        }
        if (c >= end) c = -1;
        if (c < 0) break;
      } else if ((ch === "{" || ch === "}") && depth === 0) break;
    }
    if (c === end && depth === 0) return at;
  }
  return -1;
}

/** The line a hit's function starts on, looking back at most 200 lines from `hit`: the nearest line at or above it
 *  whose `{` opens a block still open at the hit and is a function's body (a declaration or a function literal; see
 *  bodyFunc), with `isFunc` true and `sig` the signature from the `func` line to that `{`, joined when it runs over
 *  several lines. A function literal that closes before the hit is not it. A `}` at column 0 first ends the search
 *  (the end of the declaration before), and so does the first line given: then `line` is the line after it, or
 *  `first`, `isFunc` is false and `sig` is empty. This reads the text only; it is the excerpt's own guess, used
 *  where the lake's symbol spans are not loaded. */
export function funcStart(lines: string[], first: number, hit: number): { line: number; isFunc: boolean; sig: string } {
  const top = Math.max(first, hit - 200);
  const code = goLines(lines);
  const text = (n: number) => code[n - first] ?? "";
  let closed = 0;
  for (let n = hit; n >= top; n--) {
    const t = text(n);
    if (n < hit && /^}/.test(t)) return { line: n + 1, isFunc: false, sig: "" };
    for (let c = t.length - 1; c >= 0; c--) {
      if (t[c] === "}") closed++;
      else if (t[c] === "{") {
        if (closed > 0) {
          closed--;
          continue;
        }
        const head = t.slice(0, c);
        // A signature over several lines: the `)` before this `{` closes a `(` opened on a `func` line above. That is
        // tried first, so `) func(http.Handler) http.Handler {` ends a signature and is not taken for a literal.
        let depth = parens(head);
        if (depth > 0) {
          const parts = [head];
          for (let m = n - 1; m >= Math.max(top, n - 30) && depth > 0; m--) {
            const u = text(m);
            parts.unshift(u);
            depth += parens(u);
            const sig = parts.join(" ") + "{";
            const at = bodyFunc(sig);
            if (depth <= 0 && at >= 0 && at < sig.length - head.length - 1) return { line: m, isFunc: true, sig };
          }
        }
        if (bodyFunc(head + "{") >= 0) return { line: n, isFunc: true, sig: head + "{" };
      }
    }
  }
  return { line: top, isFunc: false, sig: "" };
}

/** The names of a function line's parameters, receiver and named results: of the `func` whose body opens at the
 *  `{` that ends `line` (bodyFunc; a func-typed parameter is skipped). The types are not names (`t time.Time` names
 *  `t`, not `time`). */
export function funcParams(line: string): string[] {
  const t = goCode(line).replace(/\s+$/, "");
  const at = bodyFunc(t);
  if (at < 0) return [];
  const names: string[] = [];
  let depth = 0;
  let group = "";
  // The text between groups, to tell a func-typed result's own parameters (`func(a int) int`) from the function's.
  let between = "";
  let groups = 0;
  let typed = false;
  // What is inside brackets and braces is never a parameter and holds no list of them: type parameters
  // (`func f[F func(a int) int](n int)`), type arguments (`x Pair[int, string]`) and the methods of an
  // interface type (`interface{ M(z int) }`). In a group it stays as an empty pair, so `n []int` keeps its type.
  let inner = 0;
  for (const ch of t.slice(at, -1)) {
    if (ch === "[" || ch === "{" || (inner > 0 && (ch === "]" || ch === "}"))) {
      const open = ch === "[" || ch === "{";
      if (open && inner === 0 && depth === 1) group += ch === "[" ? "[]" : "{}";
      inner += open ? 1 : -1;
      if (inner === 0 && depth === 0) between += " ";
      continue;
    }
    if (inner > 0) continue;
    if (ch === "(") {
      if (depth++ === 0) {
        typed = groups++ > 0 && /\bfunc\s*$/.test(between);
        group = "";
      } else group += "()";
    } else if (ch === ")") {
      if (--depth === 0) {
        between = "";
        const items = group.split(",").map((x) => x.trim()).filter(Boolean);
        if (!typed && items.some((x) => /^(?!(?:chan|func|map|struct|interface)\b)[A-Za-z_]\w*\s+\S/.test(x))) for (const x of items) names.push(/^[A-Za-z_]\w*/.exec(x)?.[0] ?? "");
      }
    } else if (depth === 1) group += ch;
    else if (depth === 0) between += ch;
  }
  return names.filter(Boolean);
}

/** The code name a probe call on `line` gives the value labelled `label`: "total" for `probe.Int("sum", total)`,
 *  "req.ID" for `probe.Str("id", req.ID)`. "" when it gives an expression that is not a name (`len(xs)`), so
 *  no line of the code sets it. The label itself when the line has no `"label",` (the call runs over several
 *  lines, or the value is not from a call on this line). */
export function labelName(line: string, label: string): string {
  const at = line.indexOf(JSON.stringify(label));
  if (at < 0) return label;
  let i = at + JSON.stringify(label).length;
  while (line[i] === " " || line[i] === "\t") i++;
  if (line[i] !== ",") return label;
  let depth = 0;
  let expr = "";
  for (i++; i < line.length; i++) {
    const ch = line[i];
    if ("([{".includes(ch)) depth++;
    else if (")]}".includes(ch) && depth-- === 0) break;
    else if (ch === "," && depth === 0) break;
    expr += ch;
  }
  expr = expr.trim();
  return /^[A-Za-z_]\w*(?:\.[A-Za-z_]\w*)*$/.test(expr) ? expr : "";
}

/** Where a hit's values go in the file around it, as the canvas shows them. A value goes beside the last line before
 *  the hit, in the function the hit ran in (funcStart), that sets its name (`name :=`, `name =`, `name +=`,
 *  `name <<=`, `name++`, `a, name :=`, `var name`, a `for ... range` name), when that line is in a block still open
 *  at the hit and so ran before it; or beside the function's first line when the name is a parameter there
 *  (funcParams) and nothing sets it before the hit. It stays on the hit line whenever the page cannot tell which
 *  line set it: the last line that sets it is in a block that closed before the hit (it may not have run), or in
 *  another `case` of a switch or select that holds the hit; the hit line sets it; a line later in a loop that holds
 *  the hit sets it (it may come from the pass before); or nothing the page can see sets it. A `:=` or `var` in a
 *  block that closed, or in another case, makes a new variable, so it is passed over. Only the text is read: a name
 *  set through a pointer or inside a call is not seen. A value is looked for under the name the hit line's probe call
 *  gives its label (labelName); one given as an expression stays on the hit line. `lines[0]` is line `first`. Lines
 *  are numbered from 1. */
export function placeValues(lines: string[], first: number, hit: number, vars: [string, string][]): Map<number, [string, string][]> {
  const code = goLines(lines);
  const text = (n: number) => code[n - first] ?? "";
  const last = first + lines.length - 1;
  const start = funcStart(lines, first, hit);
  // Walk up from the hit: a line ran before the hit only when no block closes between it and the hit and it is not
  // in another case of a switch that holds the hit. Note how many blocks out each `for` whose body holds the hit
  // is. The hit line's own `}` close blocks above it, and the blocks it opens are open below it.
  const open = new Set<number>();
  const loops: number[] = [];
  let closed = 0;
  let outward = 0;
  let opened = 0;
  // Whether the case the hit is in has been passed at this many blocks out: the lines above it, up to the switch's
  // `{`, are in other cases.
  let inCase = false;
  // The lines whose block opened and closed above the hit, at the hit's level, and what they hold before their first
  // `{`: that part ran (`body, err := json.Marshal(Req{` over several lines). An `if`, `for`, `switch` or `select`
  // header is not one: what it declares lives only in its blocks.
  const heads = new Map<number, string>();
  const control = /^\s*(?:}\s*else\s+)?(?:if|for|switch|select)\b/;
  const elseLine = /^\s*}\s*else\b/;
  const caseLine = /^\s*(?:case\b|default\s*:)/;
  // While walking up an if chain whose `} else` holds the hit, the number of blocks closed just after that `}`: the
  // `if` line that closes it ran, and what its header declares is what the hit sees.
  let chain = -1;
  const own = text(hit);
  for (let c = own.length - 1; c >= 0; c--) {
    if (own[c] === "}") closed++;
    else if (own[c] === "{") {
      if (closed > 0) closed--;
      else opened++;
    }
  }
  for (let n = hit - 1; n > start.line; n--) {
    const t = text(n);
    let shut = false;
    let local = 0;
    let out = false;
    let linked = false;
    for (let c = t.length - 1; c >= 0; c--) {
      if (t[c] === "}") {
        closed++;
        local++;
      } else if (t[c] === "{") {
        if (local > 0) {
          // A block that opens and closes on this line, as `sort.Slice(xs, func(i, j int) bool { ... })`.
          local--;
          closed--;
        } else if (closed > 0) {
          if (closed === chain) linked = true;
          closed--;
          shut = true;
        } else {
          outward++;
          out = true;
          if (/^\s*for\b/.test(t)) loops.push(outward);
        }
      }
    }
    // A line that opens a block holding the hit ran, even when it first closes another (`} else if y := g(); y > 0 {`).
    if (linked) {
      open.add(n);
      chain = elseLine.test(t) ? closed : -1;
      continue;
    }
    if (out) {
      open.add(n);
      // A case that opens its own block (`case 2: {`) is the hit's case; the ones above it did not run.
      inCase = caseLine.test(t);
      if (elseLine.test(t)) chain = closed;
      continue;
    }
    if (shut && closed === 0 && !inCase && !control.test(t)) heads.set(n, t.slice(0, t.indexOf("{")));
    if (closed > 0 || shut) continue;
    if (caseLine.test(t)) {
      // The first case met is the hit's own, and its line runs (`case v := <-ch:`); the ones above did not.
      if (!inCase) open.add(n);
      inCase = true;
    } else if (!inCase) open.add(n);
  }
  // The lines after the hit that are still in the outermost loop holding it. A block the hit line opens is
  // inside that loop.
  const after: number[] = [];
  if (loops.length) {
    const out = Math.max(...loops);
    let depth = opened;
    for (let n = hit + 1; n <= last; n++) {
      const t = text(n);
      let done = false;
      for (const ch of t) {
        if (ch === "{") depth++;
        else if (ch === "}" && --depth <= -out) {
          done = true;
          break;
        }
      }
      after.push(n);
      if (done) break;
    }
  }
  const params = start.isFunc ? funcParams(start.sig) : [];
  const out = new Map<number, [string, string][]>();
  const put = (n: number, kv: [string, string]) => out.set(n, [...(out.get(n) ?? []), kv]);
  const hitLine = lines[hit - first] ?? "";
  // A line's text without the blocks that open and close on it: a setter in one (`defer func() { x = 2 }()`,
  // `if ok { x = 2 }`) may not have run before the hit.
  const flat = (s: string) => {
    for (let p = ""; p !== s; ) {
      p = s;
      s = s.replace(/\{[^{}]*\}/g, "");
    }
    return s;
  };
  for (const kv of vars) {
    const name = labelName(hitLine, kv[0]);
    if (!name) {
      put(hit, kv);
      continue;
    }
    const k = escapeRe(name);
    const lead = `(?:^|[\\s,(;])${k}(?:\\s*,\\s*[\\w.]+)*\\s*`;
    const declares = new RegExp(`${lead}:=|\\bvar\\s+${k}\\b`);
    const sets = new RegExp(`${lead}(?::=|(?:<<|>>|&\\^|[-+*/%&|^])?=(?!=))|\\bvar\\s+${k}\\b|(?:^|[\\s;(])${k}\\s*(?:\\+\\+|--)`);
    if (sets.test(text(hit)) || after.some((n) => sets.test(text(n)))) {
      put(hit, kv);
      continue;
    }
    let at = 0;
    for (let n = hit - 1; n > start.line; n--) {
      const t = text(n);
      if (!sets.test(t)) continue;
      const head = heads.get(n);
      if (open.has(n) && sets.test(flat(t))) at = n;
      else if (head !== undefined && sets.test(head)) at = n;
      else if (declares.test(t)) continue;
      else at = hit;
      break;
    }
    put(at || (params.includes(name) ? start.line : hit), kv);
  }
  return out;
}

/** The lines to show around a crashing line: `around` before and after, from line 1. */
export function excerptOf(line: number, around = 10): { start: number; end: number } {
  return { start: Math.max(1, line - around), end: Math.max(1, line) + around };
}

/** What to write beside the line that panicked: the panic's first line, without Go's "panic:" and
 *  "runtime error:" lead-ins, cut to `max` characters. */
export function panicNote(panic: string, max = 120): string {
  const first = (panic.split("\n").find((l) => l.trim()) ?? "").trim();
  const t = first.replace(/^panic:\s*/i, "").replace(/^runtime error:\s*/i, "").replace(/\s*\[recovered\]$/, "");
  return t.length > max ? `${t.slice(0, max - 1)}…` : t;
}

/** The index and the length a Go "index out of range [i] with length n" panic names; null for any other panic. */
export function outOfRange(panic: string): { index: number; length: number } | null {
  const m = /index out of range \[(-?\d+)\] with length (\d+)/.exec(panic);
  return m ? { index: Number(m[1]), length: Number(m[2]) } : null;
}

/** Whether a goroutine group matches what was typed: its state or any frame's function or file, any case. */
export function groupMatches(g: GoroutineGroup, typed: string): boolean {
  const t = typed.trim().toLowerCase();
  if (!t) return true;
  return g.state.toLowerCase().includes(t) || g.frames.some((f) => f.function.toLowerCase().includes(t) || f.file.toLowerCase().includes(t));
}

/** One row of the Overview's Recent list: a crash or a failed trace. */
/** A row of the Recent list: what broke and where (`title`), what it said (`detail`). */
export type Event = { kind: "crash" | "error"; id: string; title: string; detail: string; service: string; at: string | null; count: number };

/** Crashes and failed traces, newest first, at most `n`. A crash reads "Panic in <function>" when its top frame
 *  is known; a failed trace reads its root span, with the error under it. */
export function recentOf(crashes: CrashSummary[], traces: TraceSummary[], n = 6): Event[] {
  const out: Event[] = [
    ...crashes.map((c): Event => {
      const fn = c.top?.function ? funcText(c.top.function) : "";
      return { kind: "crash", id: c.id, title: fn ? `Panic in ${fn}` : c.panic || "A crash", detail: fn ? c.panic : "", service: c.service, at: c.last_seen, count: c.count };
    }),
    ...traces.map((t): Event => ({
      kind: "error",
      id: t.trace_id,
      title: t.root || t.error_message || "A failed trace",
      detail: t.root ? t.error_message : "",
      service: t.service,
      at: t.start,
      count: 1,
    })),
  ];
  return out.sort((a, b) => (usOf(b.at) || 0) - (usOf(a.at) || 0)).slice(0, n);
}

/** The MCP tools whose calls the log keeps no text of, from the catalog's `secret` (Secret in src/protocol/mcp.go). */
const SECRET_TOOLS = new Set(catalog.filter((o) => (o as { secret?: boolean }).secret).map((o) => `${o.tag}_${snake(o.name)}`));
/** Whether the call log keeps no argument or answer text for a tool: a sign-in, an invite's token. */
export const keepsNoText = (tool: string) => SECRET_TOOLS.has(tool);
