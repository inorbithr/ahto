// The Debugger page (atlas/prd/0005, chunk 1; atlas/studies/0028): what running services sent to ahto,
// OpenTelemetry traces and logs over OTLP/HTTP and Go panics, each joined to the code at the build that ran.
// `#/debugger?tab=overview|traces|logs|crashes` lists them, with the filters in the address;
// `#/debugger/trace/<id>` opens a trace as a waterfall (`?span=<id>` opens a span in the inspector), and
// `#/debugger/crash/<id>` opens a crash group. Nothing here pauses or runs anything. A public gateway, or one
// that takes remote clients, refuses the whole service, so the page says so and makes no call.
// Written for ahto on 2026-11-30. Every number comes from the gateway (debug.ts); nothing is invented.
import { cn } from "@inorbithr/ui/frame/cn";
import { ArrowLeft, Search } from "lucide-react";
import { useEffect, useMemo, useState, type ReactNode } from "react";
import { API, unserved, useLoad } from "../api.ts";
import { shortRef } from "../code-route.ts";
import {
  codeHref,
  findTraces,
  getCrash,
  getTrace,
  funcText,
  int,
  listCrashes,
  listLogs,
  listTargets,
  placeText,
  readFailure,
  severityTone,
  usOf,
  usText,
  waterfall,
  type CodeRef,
  type CrashSummary,
  type Frame,
  type LogRecord,
  type Span,
  type Target,
  type Targets,
  type TraceSummary,
} from "../debug.ts";
import { num, whenText } from "../format.ts";
import { useNotifications } from "../notifications.tsx";
import { useNow, useReload } from "../pages.tsx";
import { useMore } from "../paging.ts";
import { CopyButton, ErrorCard, EYEBROW, Facts, InspectorHead, MoreFooter, Note, Pill, Seg, TabNav, useDebounced, useHashQuery } from "../parts.tsx";
import { CARD, FIELD_LG, plural } from "./lake.tsx";
import { Kv, RightPanel, Sec, shortName } from "./workbench.tsx";

/** The RPC whose refusal (GetInfo's denied_rpcs) means the whole debug service is off. */
const LIST_TARGETS = "ahto.debug.v1.DebugService.ListTargets";
const PAGE = 50;
const EVERY = 15_000;

type Tab = "overview" | "traces" | "logs" | "crashes";
const TABS: Tab[] = ["overview", "traces", "logs", "crashes"];

/** The address of a tab with its filters, of a trace (and a span in it), or of a crash group. */
export const debuggerAt = (tab: Tab = "overview", q: Record<string, string> = {}) => {
  const p = new URLSearchParams(tab === "overview" ? q : { tab, ...q }).toString();
  return `#/debugger${p ? `?${p}` : ""}`;
};
export const traceAt = (id: string, span?: string) => `#/debugger/trace/${encodeURIComponent(id)}${span ? `?span=${encodeURIComponent(span)}` : ""}`;
export const crashAt = (id: string) => `#/debugger/crash/${encodeURIComponent(id)}`;

/** Milliseconds since the epoch from an RFC 3339 time; NaN when there is none. */
const msOf = (ts: string | null | undefined) => usOf(ts) / 1000;
/** The wall clock to the millisecond, UTC: how a trace's logs line up. */
const clockText = (ts: string | null | undefined) => {
  const ms = msOf(ts);
  return Number.isNaN(ms) ? "" : new Date(ms).toISOString().slice(11, 23);
};

const TABLE = "w-full min-w-[820px] text-left text-[13px]";
const HEAD = "text-muted-foreground border-b text-[11.5px] [&>th]:px-3 [&>th]:py-2.5 [&>th]:font-medium [&>th:first-child]:pl-4";
const ROW = "hover:bg-accent/50 aria-selected:bg-accent/70 cursor-pointer border-b last:border-b-0 [&>td]:px-3 [&>td]:py-2.5 [&>td]:align-top [&>td:first-child]:pl-4";
const LINK = "text-[var(--tone-blue)] hover:underline";

export function DebuggerPage({ rest }: { rest: string }) {
  const g = useNotifications().gateway;
  const info = g.data?.info;
  const [kind, raw = ""] = rest.split("#")[0].split("/");
  const id = decodeURIComponent(raw);
  if (!info) return <Frame>{g.error ? <Note>The gateway is not answering: {g.error}</Note> : <Note>Loading…</Note>}</Frame>;
  if (info.public || info.allow_remote || info.denied_rpcs?.includes(LIST_TARGETS)) return <Frame><Off remote={!info.public && info.allow_remote} /></Frame>;
  if (kind === "trace" && id) return <TraceView id={id} />;
  if (kind === "crash" && id) return <CrashView id={id} />;
  return <Lists />;
}

function Frame({ children, head = true }: { children: ReactNode; head?: boolean }) {
  return (
    <div className="mx-auto flex w-full max-w-6xl flex-col gap-5 px-6 py-7 max-sm:px-4">
      {head ? (
        <header>
          <div className={EYEBROW}>Debugger</div>
          <h1 className="mt-1 text-[24px] font-semibold tracking-[-0.01em]">What ran, at the code that ran</h1>
          <p className="text-muted-foreground mt-1 max-w-[66ch] text-[13.5px]">
            Traces, logs and crashes your services send to ahto, each opened at the line and the commit it came from. Nothing here pauses or runs a
            process.
          </p>
        </header>
      ) : null}
      {children}
    </div>
  );
}

/** Why the page shows nothing: the gateway refuses the service. */
function Off({ remote }: { remote: boolean }) {
  return (
    <div className={cn(CARD, "px-5 py-6 text-[13.5px]")}>
      <p className="font-medium">The Debugger is off on this gateway.</p>
      <p className="text-muted-foreground mt-1.5 max-w-[70ch]">
        Traces and logs can hold anything a service wrote, and the gateway has no sign-in yet.{" "}
        {remote ? "This gateway takes clients from other machines, so it" : "A public gateway"} refuses the debug service. Run ahto on your own
        machine, on loopback, to use it.
      </p>
    </div>
  );
}

/** A failed read, as a card that says what went wrong and what to do (readFailure), with the gateway's text
 *  under Details. A gateway with no debug service has nothing to try again. */
function Failed({ error, retry }: { error: string; retry: () => void }) {
  const f = readFailure(error);
  const none = unserved(error);
  return <ErrorCard title={f.title} text={f.text} detail={none ? undefined : f.detail} action={none ? undefined : "Try again"} onAction={retry} />;
}

/** A file and line that opens the code browser at the build's commit, or plain text when the build is not in the lake. */
function CodeLink({ code, file = "", line = 0 }: { code: CodeRef | null | undefined; file?: string; line?: number }) {
  const href = codeHref(code);
  const text = placeText(code?.path || file, code?.line || line);
  if (!text) return <span className="text-muted-foreground">—</span>;
  if (!href || !code) return <span className="text-muted-foreground font-mono text-[12px]" title="This build is not in the lake">{text}</span>;
  const at = `${shortName(code.repository)} at ${shortRef(code.commit || "HEAD")}`;
  return (
    <a href={href} className={cn(LINK, "font-mono text-[12px]")} title={code.modified ? `${at}. Built from a checkout with changes: the lines may not match.` : at}>
      {text}
      {code.modified ? <span className="text-[var(--tone-amber,inherit)]"> *</span> : null}
    </a>
  );
}

function When({ ts, now, clock }: { ts: string | null | undefined; now: number; clock?: boolean }) {
  const ms = msOf(ts);
  if (Number.isNaN(ms)) return <span className="text-muted-foreground">—</span>;
  return (
    <time dateTime={ts ?? undefined} title={new Date(ms).toLocaleString()} className="whitespace-nowrap tabular-nums">
      {whenText(ms, now, clock)}
    </time>
  );
}

const total = (ts: Target[], k: "traces" | "logs" | "crashes") => ts.reduce((n, t) => n + int(t[k]), 0);

function Lists() {
  const { params, set } = useHashQuery();
  const tab = (TABS as string[]).includes(params.get("tab") ?? "") ? (params.get("tab") as Tab) : "overview";
  const t = useLoad((s) => listTargets(s), "debug:targets", EVERY);
  useReload(t.reload);
  const ts = t.data?.targets ?? [];
  const keep = (k: string) => (params.get(k) ? { [k]: params.get(k) as string } : {});
  const tabs = TABS.map((k) => ({
    key: k,
    href: debuggerAt(k, k === "overview" ? {} : keep("service")),
    text: k[0].toUpperCase() + k.slice(1),
    count: k === "overview" || !t.data ? undefined : total(ts, k),
  }));
  return (
    <Frame>
      <TabNav label="Debugger" tabs={tabs} current={tab} />
      {t.error && !t.data ? (
        <Failed error={t.error} retry={t.reload} />
      ) : tab === "overview" ? (
        t.data ? <Overview d={t.data} /> : <Note>Loading…</Note>
      ) : tab === "traces" ? (
        <Traces targets={ts} params={params} set={set} />
      ) : tab === "logs" ? (
        <Logs targets={ts} params={params} set={set} />
      ) : (
        <Crashes targets={ts} params={params} set={set} />
      )}
    </Frame>
  );
}

function Overview({ d }: { d: Targets }) {
  const now = useNow();
  return (
    <>
      <Ingest d={d} />
      <section className={cn(CARD, "overflow-x-auto")}>
        {d.targets.length ? (
          <table className={TABLE}>
            <thead>
              <tr className={HEAD}>
                <th>Service</th>
                <th>Build</th>
                <th className="text-right">Traces</th>
                <th className="text-right">With errors</th>
                <th className="text-right">Logs</th>
                <th className="text-right">Crashes</th>
                <th>Last seen</th>
              </tr>
            </thead>
            <tbody>
              {d.targets.map((t) => (
                <tr key={t.service} className={ROW} onClick={() => (location.hash = debuggerAt("traces", { service: t.service }))}>
                  <td>
                    <a href={debuggerAt("traces", { service: t.service })} className="font-medium hover:underline" onClick={(e) => e.stopPropagation()}>
                      {t.service}
                    </a>
                  </td>
                  <td>
                    <Builds t={t} />
                  </td>
                  <td className="text-right tabular-nums">{num(int(t.traces))}</td>
                  <td className="text-right tabular-nums">{int(t.errors) ? <span className="text-destructive">{num(int(t.errors))}</span> : "0"}</td>
                  <td className="text-right tabular-nums">{num(int(t.logs))}</td>
                  <td className="text-right tabular-nums">
                    {int(t.crashes) ? (
                      <a href={debuggerAt("crashes", { service: t.service })} className="text-destructive hover:underline" onClick={(e) => e.stopPropagation()}>
                        {num(int(t.crashes))}
                      </a>
                    ) : (
                      "0"
                    )}
                  </td>
                  <td>
                    <When ts={t.last_seen} now={now} />
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        ) : (
          <Note>No service has sent anything yet. Point one at the address above.</Note>
        )}
      </section>
    </>
  );
}

/** A service's newest build, and how many more it ran. */
function Builds({ t }: { t: Target }) {
  const b = t.builds[0];
  if (!b) return <span className="text-muted-foreground">—</span>;
  const label = b.commit ? shortRef(b.commit) : b.version || "unknown";
  return (
    <span className="inline-flex flex-wrap items-center gap-1.5">
      <span
        className="font-mono text-[12px]"
        title={b.commit ? `${b.version || b.commit} → ${shortName(b.repository)} at ${b.commit}` : "This build maps to no commit in the lake"}
      >
        {label}
      </span>
      {!b.commit ? <Pill tone="muted">not in the lake</Pill> : null}
      {b.modified ? <Pill tone="warn" title="Built from a checkout with changes: the lines may not match">modified</Pill> : null}
      {t.builds.length > 1 ? <span className="text-muted-foreground text-[12px]">+{t.builds.length - 1} more</span> : null}
    </span>
  );
}

/** Where to send telemetry and crashes, with lines to copy. */
function Ingest({ d }: { d: Targets }) {
  const crashUrl = `${location.origin}${API}/v1/debug/crashes`;
  const env = [
    `OTEL_EXPORTER_OTLP_ENDPOINT=http://${d.ingest_address}`,
    "OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf",
    "OTEL_SERVICE_NAME=my-service",
    'OTEL_RESOURCE_ATTRIBUTES="service.version=$(git rev-parse HEAD)"',
  ].join("\n");
  const crash = `./my-service 2> panic.txt; jq -Rs --arg v "$(git rev-parse HEAD)" '{service:"my-service",version:$v,text:.}' panic.txt \\\n  | curl -s -X POST -H 'content-type: application/json' --data-binary @- ${crashUrl}`;
  return (
    <section className={cn(CARD, "grid gap-4 px-5 py-4 text-[13px] lg:grid-cols-2")}>
      <div className="min-w-0">
        <div className="flex items-center gap-2">
          <h2 className="text-[14px] font-semibold">Traces and logs</h2>
          {d.ingest_on ? <Pill tone="live">taking OTLP/HTTP</Pill> : <Pill tone="muted">off</Pill>}
        </div>
        {d.ingest_on ? (
          <>
            <p className="text-muted-foreground mt-1">
              Any OpenTelemetry SDK sends here on <span className="text-foreground font-mono">{d.ingest_address}</span>, on this machine only. Kept{" "}
              {plural(d.retention_days, "day")}. Spans with <span className="font-mono">code.*</span> attributes open at their line.
            </p>
            <Snippet text={env} />
          </>
        ) : (
          <p className="text-muted-foreground mt-1">This gateway is not taking OTLP. The lists below show what it kept before.</p>
        )}
      </div>
      <div className="min-w-0">
        <h2 className="text-[14px] font-semibold">Crashes</h2>
        <p className="text-muted-foreground mt-1">
          A Go panic in an exception event shows up by itself. To send one a process printed, post its text; set the version to the commit it was built
          from.
        </p>
        <Snippet text={crash} />
      </div>
    </section>
  );
}

function Snippet({ text }: { text: string }) {
  return (
    <div className="bg-muted/40 relative mt-2.5 rounded-lg border">
      <pre className="overflow-x-auto px-3 py-2.5 pr-16 font-mono text-[11.5px] leading-[1.6]">{text}</pre>
      <CopyButton text={text} className="absolute top-1.5 right-1.5" />
    </div>
  );
}

type ListProps = { targets: Target[]; params: URLSearchParams; set: (patch: Record<string, string | null>, push?: boolean) => void };

/** The filter row: a service, the tab's own controls, and a search. */
function Filters({ targets, params, set, children, placeholder }: ListProps & { children?: ReactNode; placeholder: string }) {
  const [q, setQ] = useState(params.get("q") ?? "");
  const dq = useDebounced(q.trim(), 250);
  useEffect(() => set({ q: dq || null }), [dq, set]);
  const service = params.get("service") ?? "";
  const names = targets.map((t) => t.service);
  if (service && !names.includes(service)) names.unshift(service);
  return (
    <div className="flex flex-wrap items-center gap-2.5">
      <select aria-label="Service" value={service} onChange={(e) => set({ service: e.target.value || null })} className={cn(FIELD_LG, "w-auto min-w-40 pr-8")}>
        <option value="">Every service</option>
        {names.map((n) => (
          <option key={n} value={n}>
            {n}
          </option>
        ))}
      </select>
      {children}
      <label className="relative min-w-56 flex-1">
        <Search className="text-muted-foreground pointer-events-none absolute top-1/2 left-3 size-3.5 -translate-y-1/2" />
        <input value={q} onChange={(e) => setQ(e.target.value)} placeholder={placeholder} aria-label={placeholder} className={cn(FIELD_LG, "pl-8")} />
      </label>
    </div>
  );
}

function Traces(p: ListProps) {
  const now = useNow();
  const f = { service: p.params.get("service") ?? "", errors_only: p.params.get("errors") === "1", query: p.params.get("q") ?? "", page_size: PAGE };
  const key = JSON.stringify(f);
  const r = useLoad((s) => findTraces(f, s), `debug:traces:${key}`, EVERY);
  const m = useMore<TraceSummary>(
    key,
    r.data?.traces,
    r.data?.next_page_token ?? "",
    (token) => findTraces({ ...f, page_token: token }).then((x) => ({ rows: x.traces, next: x.next_page_token })),
    (t) => t.trace_id,
  );
  return (
    <>
      <Filters {...p} placeholder="Find a root span, e.g. POST /checkout">
        <Seg
          label="Which traces"
          value={f.errors_only ? "errors" : "all"}
          options={[
            ["all", "All"],
            ["errors", "With errors"],
          ]}
          onChange={(v) => p.set({ errors: v === "errors" ? "1" : null })}
        />
      </Filters>
      <section className={cn(CARD, "overflow-x-auto")}>
        {r.error && !r.data ? (
          <Failed error={r.error} retry={r.reload} />
        ) : !r.data ? (
          <Note>Loading…</Note>
        ) : !m.rows.length ? (
          <Note>{f.service || f.query || f.errors_only ? "No trace matches." : "No traces yet."}</Note>
        ) : (
          <table className={TABLE}>
            <thead>
              <tr className={HEAD}>
                <th>Trace</th>
                <th>Service</th>
                <th>Build</th>
                <th className="text-right">Spans</th>
                <th className="text-right">Duration</th>
                <th>Started</th>
              </tr>
            </thead>
            <tbody>
              {m.rows.map((t) => (
                <tr key={t.trace_id} className={ROW} onClick={() => (location.hash = traceAt(t.trace_id))}>
                  <td className="max-w-[420px]">
                    <a href={traceAt(t.trace_id)} className="font-medium hover:underline" onClick={(e) => e.stopPropagation()}>
                      {t.root || <span className="text-muted-foreground font-mono">{t.trace_id.slice(0, 16)}</span>}
                    </a>
                    {t.error ? <div className="text-destructive mt-0.5 truncate text-[12px]">{t.error_message || "error"}</div> : null}
                  </td>
                  <td>{t.service}</td>
                  <td className="font-mono text-[12px]">{t.version ? shortRef(t.version) : "—"}</td>
                  <td className="text-right tabular-nums">{num(t.spans)}</td>
                  <td className="text-right tabular-nums">{usText(int(t.duration_us))}</td>
                  <td>
                    <When ts={t.start} now={now} clock />
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
        <MoreFooter m={m} size={PAGE} />
      </section>
    </>
  );
}

const LEVELS: ["all" | "INFO" | "WARN" | "ERROR", string][] = [
  ["all", "All"],
  ["INFO", "Info+"],
  ["WARN", "Warn+"],
  ["ERROR", "Error+"],
];

function Logs(p: ListProps) {
  const level = (LEVELS.find(([v]) => v === p.params.get("severity"))?.[0] ?? "all") as (typeof LEVELS)[number][0];
  const f = { service: p.params.get("service") ?? "", min_severity: level === "all" ? "" : level, query: p.params.get("q") ?? "", page_size: PAGE };
  const key = JSON.stringify(f);
  const r = useLoad((s) => listLogs(f, s), `debug:logs:${key}`, EVERY);
  const m = useMore<LogRecord>(
    key,
    r.data?.logs,
    r.data?.next_page_token ?? "",
    (token) => listLogs({ ...f, page_token: token }).then((x) => ({ rows: x.logs, next: x.next_page_token })),
    (l) => `${l.time}|${l.span_id}|${l.body}`,
  );
  return (
    <>
      <Filters {...p} placeholder="Find text in a log line">
        <Seg label="Lowest level" value={level} options={LEVELS} onChange={(v) => p.set({ severity: v === "all" ? null : v })} />
      </Filters>
      <section className={cn(CARD, "overflow-x-auto")}>
        {r.error && !r.data ? (
          <Failed error={r.error} retry={r.reload} />
        ) : !r.data ? (
          <Note>Loading…</Note>
        ) : !m.rows.length ? (
          <Note>{f.service || f.query || f.min_severity ? "No log line matches." : "No logs yet."}</Note>
        ) : (
          <LogTable logs={m.rows} />
        )}
        <MoreFooter m={m} size={PAGE} />
      </section>
    </>
  );
}

/** Log lines: in the Logs tab (with the service and a trace link), or under a trace (`inTrace`: the clock only). */
function LogTable({ logs, inTrace, onSpan }: { logs: LogRecord[]; inTrace?: boolean; onSpan?: (id: string) => void }) {
  const now = useNow();
  return (
    <table className={TABLE}>
      <thead>
        <tr className={HEAD}>
          <th>Time</th>
          <th>Level</th>
          {inTrace ? null : <th>Service</th>}
          <th>Message</th>
          <th>Code</th>
          <th>{inTrace ? "Span" : "Trace"}</th>
        </tr>
      </thead>
      <tbody>
        {logs.map((l, i) => (
          <tr key={`${l.time}|${l.span_id}|${i}`} className="border-b last:border-b-0 [&>td]:px-3 [&>td]:py-2 [&>td]:align-top [&>td:first-child]:pl-4">
            <td className="font-mono text-[12px]">{inTrace ? clockText(l.time) : <When ts={l.time} now={now} clock />}</td>
            <td>
              <Pill tone={severityTone(l.severity)}>{l.severity || "—"}</Pill>
            </td>
            {inTrace ? null : <td className="whitespace-nowrap">{l.service}</td>}
            <td className="max-w-[520px] font-mono text-[12px] break-words whitespace-pre-wrap">{l.body}</td>
            <td>
              <CodeLink code={l.code} />
            </td>
            <td className="font-mono text-[12px]">
              {inTrace ? (
                l.span_id && onSpan ? (
                  <button type="button" className={LINK} onClick={() => onSpan(l.span_id)}>
                    {l.span_id.slice(0, 8)}
                  </button>
                ) : (
                  "—"
                )
              ) : l.trace_id ? (
                <a href={traceAt(l.trace_id, l.span_id || undefined)} className={LINK}>
                  {l.trace_id.slice(0, 8)}
                </a>
              ) : (
                "—"
              )}
            </td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}

function Crashes(p: ListProps) {
  const now = useNow();
  const service = p.params.get("service") ?? "";
  const f = { service, page_size: PAGE };
  const key = JSON.stringify(f);
  const r = useLoad((s) => listCrashes(f, s), `debug:crashes:${key}`, EVERY);
  const m = useMore<CrashSummary>(
    key,
    r.data?.crashes,
    r.data?.next_page_token ?? "",
    (token) => listCrashes({ ...f, page_token: token }).then((x) => ({ rows: x.crashes, next: x.next_page_token })),
    (c) => c.id,
  );
  return (
    <>
      <div className="flex flex-wrap items-center gap-2.5">
        <select aria-label="Service" value={service} onChange={(e) => p.set({ service: e.target.value || null })} className={cn(FIELD_LG, "w-auto min-w-40 pr-8")}>
          <option value="">Every service</option>
          {[...new Set([...(service ? [service] : []), ...p.targets.map((t) => t.service)])].map((n) => (
            <option key={n} value={n}>
              {n}
            </option>
          ))}
        </select>
        <span className="text-muted-foreground text-[12.5px]">Grouped by the crashing stack and the build.</span>
      </div>
      <section className={cn(CARD, "overflow-x-auto")}>
        {r.error && !r.data ? (
          <Failed error={r.error} retry={r.reload} />
        ) : !r.data ? (
          <Note>Loading…</Note>
        ) : !m.rows.length ? (
          <Note>{service ? `No crash from ${service}.` : "No crashes yet."}</Note>
        ) : (
          <table className={TABLE}>
            <thead>
              <tr className={HEAD}>
                <th>Panic</th>
                <th>Service</th>
                <th>Build</th>
                <th>Where</th>
                <th className="text-right">Times</th>
                <th>Last seen</th>
                <th>From</th>
              </tr>
            </thead>
            <tbody>
              {m.rows.map((c) => (
                <tr key={c.id} className={ROW} onClick={() => (location.hash = crashAt(c.id))}>
                  <td className="max-w-[380px]">
                    <a href={crashAt(c.id)} className="text-destructive font-mono text-[12px] break-words hover:underline" onClick={(e) => e.stopPropagation()}>
                      {c.panic || "panic"}
                    </a>
                    {c.top?.function ? <div className="text-muted-foreground mt-0.5 truncate font-mono text-[11.5px]" title={c.top.function}>{funcText(c.top.function)}</div> : null}
                  </td>
                  <td>{c.service}</td>
                  <td className="font-mono text-[12px]">{c.version ? shortRef(c.version) : "—"}</td>
                  <td onClick={(e) => e.stopPropagation()}>{c.top ? <CodeLink code={c.top.code} file={c.top.file} line={c.top.line} /> : "—"}</td>
                  <td className="text-right tabular-nums">{num(c.count)}</td>
                  <td>
                    <When ts={c.last_seen} now={now} />
                  </td>
                  <td className="text-muted-foreground">{c.source}</td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
        <MoreFooter m={m} size={PAGE} />
      </section>
    </>
  );
}

function Back({ href, text }: { href: string; text: string }) {
  return (
    <a href={href} className="text-muted-foreground hover:text-foreground inline-flex items-center gap-1.5 text-[12.5px]">
      <ArrowLeft className="size-3.5" />
      {text}
    </a>
  );
}

function TraceView({ id }: { id: string }) {
  const now = useNow();
  const { params, set } = useHashQuery();
  const r = useLoad((s) => getTrace(id, s), `debug:trace:${id}`);
  useReload(r.reload);
  const bars = useMemo(() => waterfall(r.data?.spans ?? []), [r.data]);
  const pick = params.get("span") ?? "";
  const picked = bars.find((b) => b.span.span_id === pick)?.span;
  const s = r.data?.summary;
  const length = s ? int(s.duration_us) : 0;
  return (
    <Frame head={false}>
      <Back href={debuggerAt("traces", s?.service ? { service: s.service } : {})} text="Traces" />
      {r.error && !r.data ? (
        <Failed error={r.error} retry={r.reload} />
      ) : !r.data ? (
        <Note>Loading…</Note>
      ) : (
        <>
          <header>
            <div className={EYEBROW}>Trace</div>
            <h1 className="mt-1 text-[22px] font-semibold tracking-[-0.01em] break-words">{s?.root || id}</h1>
            <div className="text-muted-foreground mt-1.5 flex flex-wrap items-center gap-x-3 gap-y-1 text-[12.5px]">
              {s?.error ? <Pill tone="bad">error</Pill> : <Pill tone="live">ok</Pill>}
              <span>{s?.service}</span>
              {s?.version ? <span className="font-mono">{shortRef(s.version)}</span> : null}
              <span className="tabular-nums">{usText(length)}</span>
              <span>{plural(bars.length, "span")}</span>
              {s?.start ? <When ts={s.start} now={now} clock /> : null}
              <span className="font-mono">{id}</span>
              <CopyButton text={id} label="Copy id" />
            </div>
            {s?.error && s.error_message ? <p className="text-destructive mt-2 font-mono text-[12.5px] break-words">{s.error_message}</p> : null}
          </header>
          <section className={cn(CARD, "overflow-x-auto")}>
            {bars.length ? <Waterfall bars={bars} length={length} pick={pick} onPick={(sid) => set({ span: sid === pick ? null : sid })} /> : <Note>This trace has no spans.</Note>}
          </section>
          <section className={cn(CARD, "overflow-x-auto")}>
            <h2 className="border-b px-4 py-2.5 text-[13px] font-semibold">Logs in this trace</h2>
            {r.data.logs.length ? <LogTable logs={r.data.logs} inTrace onSpan={(sid) => set({ span: sid })} /> : <Note>No log line carries this trace's id.</Note>}
          </section>
          {picked ? <SpanPanel span={picked} t0={bars.length ? usOf(r.data.spans.map((x) => x.start).sort()[0]) : NaN} logs={r.data.logs} onClose={() => set({ span: null })} /> : null}
        </>
      )}
    </Frame>
  );
}

function Waterfall({ bars, length, pick, onPick }: { bars: ReturnType<typeof waterfall>; length: number; pick: string; onPick: (id: string) => void }) {
  const ticks = [0, 0.25, 0.5, 0.75, 1];
  return (
    <div className="min-w-[760px] text-[12.5px]" role="list" aria-label="Spans">
      <div className="text-muted-foreground grid grid-cols-[minmax(240px,36%)_1fr_84px] border-b text-[11px]">
        <div className="px-4 py-2">Span</div>
        <div className="relative py-2">
          {ticks.map((t) => (
            <span key={t} className="absolute top-2 whitespace-nowrap tabular-nums" style={{ left: `${t * 100}%`, transform: t === 0 ? "none" : t === 1 ? "translateX(-100%)" : "translateX(-50%)" }}>
              {usText(length * t)}
            </span>
          ))}
          &nbsp;
        </div>
        <div className="px-3 py-2 text-right">Duration</div>
      </div>
      {bars.map(({ span, depth, left, width }) => (
        <button
          type="button"
          role="listitem"
          key={span.span_id}
          aria-selected={span.span_id === pick}
          onClick={() => onPick(span.span_id)}
          className="hover:bg-accent/50 aria-selected:bg-accent/70 grid w-full grid-cols-[minmax(240px,36%)_1fr_84px] items-center border-b text-left last:border-b-0"
        >
          <span className="flex min-w-0 items-center gap-1.5 py-1.5 pr-2 pl-4" style={{ paddingLeft: `${16 + depth * 14}px` }}>
            {span.error ? <span className="bg-destructive size-1.5 shrink-0 rounded-full" aria-label="error" /> : null}
            <span className="truncate">{span.name}</span>
            <span className="text-muted-foreground shrink-0 truncate text-[11px]">{span.service}</span>
          </span>
          <span className="relative h-5">
            {[0.25, 0.5, 0.75].map((t) => (
              <span key={t} className="bg-border absolute inset-y-0 w-px" style={{ left: `${t * 100}%` }} />
            ))}
            <span
              className={cn("absolute top-1/2 h-2.5 -translate-y-1/2 rounded-[3px]", span.error ? "bg-destructive" : "bg-[var(--tone-blue)]")}
              style={{ left: `${left * 100}%`, width: `max(2px, ${width * 100}%)` }}
            />
          </span>
          <span className="px-3 text-right font-mono text-[11.5px] tabular-nums">{usText(int(span.duration_us))}</span>
        </button>
      ))}
    </div>
  );
}

function SpanPanel({ span, t0, logs, onClose }: { span: Span; t0: number; logs: LogRecord[]; onClose: () => void }) {
  const at = usOf(span.start);
  const mine = logs.filter((l) => l.span_id === span.span_id);
  return (
    <RightPanel>
      <InspectorHead title="Span" onClose={onClose} />
      <Sec title={span.name || "Span"}>
        <Kv
          rows={[
            ["Service", span.service],
            ["Kind", span.kind || "—"],
            ["Starts at", Number.isNaN(at) || Number.isNaN(t0) ? "—" : `+${usText(at - t0)}`],
            ["Duration", usText(int(span.duration_us))],
            ["Status", span.error ? <span className="text-destructive">error</span> : "ok"],
            ["Span id", span.span_id],
          ]}
        />
        {span.error && span.status_message ? <p className="text-destructive mt-2.5 font-mono text-[12px] break-words">{span.status_message}</p> : null}
      </Sec>
      <Sec title="Code">
        {span.code?.path ? (
          <div className="grid gap-1.5 text-[12.5px]">
            <CodeLink code={span.code} />
            {span.code.function ? <div className="text-muted-foreground font-mono text-[11.5px] break-all">{span.code.function}</div> : null}
            {!span.code.repository ? <p className="text-muted-foreground text-[12px]">This build is not in the lake, so the line cannot be opened.</p> : null}
            {span.code.modified ? <p className="text-[12px] text-[var(--tone-amber,inherit)]">Built from a checkout with changes: the lines may not match.</p> : null}
          </div>
        ) : (
          <p className="text-muted-foreground text-[12px]">This span has no code.* attributes.</p>
        )}
      </Sec>
      <Sec title={`Attributes · ${span.attributes.length}`}>
        {span.attributes.length ? <Facts wrap rows={span.attributes.map((a) => [a.key, a.value] as [string, ReactNode])} /> : <p className="text-muted-foreground text-[12px]">None.</p>}
      </Sec>
      {span.events.length ? (
        <Sec title={`Events · ${span.events.length}`}>
          <ul className="grid gap-2.5 text-[12.5px]">
            {span.events.map((e, i) => {
              const et = usOf(e.time);
              return (
                <li key={i}>
                  <div className="flex items-baseline justify-between gap-2">
                    <span className={cn("font-medium", e.name === "exception" && "text-destructive")}>{e.name}</span>
                    <span className="text-muted-foreground font-mono text-[11px]">{Number.isNaN(et) || Number.isNaN(at) ? "" : `+${usText(et - at)}`}</span>
                  </div>
                  {e.attributes.length ? <Facts wrap rows={e.attributes.map((a) => [a.key, a.value] as [string, ReactNode])} /> : null}
                </li>
              );
            })}
          </ul>
        </Sec>
      ) : null}
      <Sec title={`Logs · ${mine.length}`}>
        {mine.length ? (
          <ul className="grid gap-1.5 text-[12px]">
            {mine.map((l, i) => (
              <li key={i} className="flex gap-2">
                <Pill tone={severityTone(l.severity)}>{l.severity || "—"}</Pill>
                <span className="min-w-0 font-mono break-words">{l.body}</span>
              </li>
            ))}
          </ul>
        ) : (
          <p className="text-muted-foreground text-[12px]">No log line from this span.</p>
        )}
      </Sec>
    </RightPanel>
  );
}

function CrashView({ id }: { id: string }) {
  const now = useNow();
  const r = useLoad((s) => getCrash(id, s), `debug:crash:${id}`);
  useReload(r.reload);
  const c = r.data;
  const s = c?.summary;
  return (
    <Frame head={false}>
      <Back href={debuggerAt("crashes", s?.service ? { service: s.service } : {})} text="Crashes" />
      {r.error && !c ? (
        <Failed error={r.error} retry={r.reload} />
      ) : !c ? (
        <Note>Loading…</Note>
      ) : (
        <>
          <header>
            <div className={EYEBROW}>Crash</div>
            <h1 className="text-destructive mt-1 font-mono text-[18px] font-semibold break-words">{s?.panic || "panic"}</h1>
          </header>
          <section className={cn(CARD, "px-4 py-3.5")}>
            <Facts
              rows={[
                ["Service", s?.service || "—"],
                ["Build", s?.version ? <span className="font-mono">{s.version}</span> : "—"],
                ["Where", s?.top ? <CodeLink code={s.top.code} file={s.top.file} line={s.top.line} /> : "—"],
                ["Times", s ? num(s.count) : "—"],
                ["First seen", <When ts={s?.first_seen} now={now} clock />],
                ["Last seen", <When ts={s?.last_seen} now={now} clock />],
                ["From", s?.source || "—"],
                ...(c.trace_id ? ([["Trace", <a href={traceAt(c.trace_id)} className={cn(LINK, "font-mono")}>{c.trace_id}</a>]] as [string, ReactNode][]) : []),
              ]}
            />
          </section>
          {c.crashing ? (
            <section className={cn(CARD, "overflow-x-auto")}>
              <h2 className="border-b px-4 py-2.5 text-[13px] font-semibold">
                The crashing goroutine <span className="text-muted-foreground font-mono font-normal">{c.crashing.id}</span>{" "}
                <span className="text-muted-foreground font-normal">[{c.crashing.state}]</span>
              </h2>
              <Frames frames={c.crashing.frames} />
              {c.crashing.created_by ? <p className="text-muted-foreground border-t px-4 py-2 font-mono text-[11.5px]">created by {c.crashing.created_by}</p> : null}
            </section>
          ) : null}
          {c.groups.length ? (
            <section className={cn(CARD)}>
              <h2 className="border-b px-4 py-2.5 text-[13px] font-semibold">
                Every goroutine, grouped by stack <span className="text-muted-foreground font-normal">· {plural(c.groups.reduce((n, g) => n + g.count, 0), "goroutine")}</span>
              </h2>
              {c.groups.map((g, i) => (
                <details key={i} className="border-b last:border-b-0" open={c.groups.length <= 3}>
                  <summary className="hover:bg-accent/50 flex cursor-pointer items-center gap-2 px-4 py-2 text-[12.5px]">
                    <Pill tone="muted">{num(g.count)}×</Pill>
                    <span className="text-muted-foreground">[{g.state}]</span>
                    <span className="truncate font-mono text-[12px]" title={g.frames[0]?.function}>{funcText(g.frames[0]?.function ?? "")}</span>
                  </summary>
                  <Frames frames={g.frames} />
                </details>
              ))}
            </section>
          ) : null}
          {c.raw ? (
            <details className={CARD}>
              <summary className="hover:bg-accent/50 flex cursor-pointer items-center justify-between gap-2 px-4 py-2.5 text-[13px] font-semibold">
                The text as received
                <CopyButton text={c.raw} />
              </summary>
              <pre className="max-h-[480px] overflow-auto border-t px-4 py-3 font-mono text-[11.5px] leading-[1.55]">{c.raw}</pre>
            </details>
          ) : null}
        </>
      )}
    </Frame>
  );
}

function Frames({ frames }: { frames: Frame[] }) {
  if (!frames.length) return <Note>No frames.</Note>;
  return (
    <ol className="text-[12.5px]">
      {frames.map((f, i) => (
        <li key={i} className={cn("grid grid-cols-[1fr_auto] items-baseline gap-3 border-b px-4 py-1.5 last:border-b-0", f.code?.repository ? "" : "opacity-70")}>
          <span className="min-w-0 truncate font-mono text-[12px]" title={f.function}>
            {funcText(f.function)}
          </span>
          <CodeLink code={f.code} file={f.file} line={f.line} />
        </li>
      ))}
    </ol>
  );
}
