// The Debugger page (atlas/prd/0005, chunk 1; atlas/studies/0028): what running services sent to ahto,
// OpenTelemetry traces and logs over OTLP/HTTP and Go panics, each joined to the code at the build that ran.
// `#/debugger?tab=overview|traces|logs|crashes` lists them, with the filters (and `range`, a time range) in the
// address; `#/debugger/trace/<id>` opens a trace as a waterfall (`?span=<id>` opens a span in the inspector), and
// `#/debugger/crash/<id>` opens a crash group beside the service's other crashes (`?view=goroutines` lists
// every goroutine). `?tab=runs` lists the agent runs `ahto serve` keeps (chunk 4), and `#/debugger/run/<id>`
// opens one run with its steps and its event log. Nothing here pauses or runs anything. A public gateway, or one that takes remote clients,
// refuses the whole service, so the page says so and makes no call.
// Written for ahto on 2026-11-30. Every number comes from the gateway (debug.ts); nothing is invented.
import { cn } from "@inorbithr/ui/frame/cn";
import { Lock, Search, ShieldCheck, X } from "lucide-react";
import { createContext, Fragment, useContext, useEffect, useMemo, useRef, useState, type MouseEvent, type ReactNode } from "react";
import { API, unserved, useLoad } from "../api.ts";
import { codeLang, codeLines } from "../code-highlight.ts";
import { formatCode, isBase, shortRef, type Lines } from "../code-route.ts";
import { Pieces, useLanguage } from "../code.tsx";
import {
  codeHref,
  debuggerAt,
  debugOff,
  type DebugTab,
  excerptOf,
  focusOf,
  findTraces,
  getCrash,
  getTrace,
  httpStatusOf,
  funcText,
  groupMatches,
  int,
  listCrashes,
  listLogs,
  listTargets,
  outOfRange,
  panicNote,
  placeText,
  attrRows,
  RANGES,
  rangeOf,
  readFailure,
  recentOf,
  severityTone,
  servicesOf,
  sinceOf,
  spanSort,
  usOf,
  usText,
  waterfall,
  buildsOf,
  commitsSince,
  lastGoodBuild,
  ranClean,
  approveProbe,
  createProbe,
  hitFrames,
  hitGoroutine,
  placeValues,
  funcStart,
  listProbes,
  minutesLeft,
  personText,
  PROBE_LIMITS,
  probeKind,
  RECORD_LIMITS,
  recordings,
  stepBefore,
  stepMoves,
  varChanges,
  type Recording,
  type RecordStep,
  probeOpen,
  probeOrder,
  probesMatching,
  hitText,
  hitsMatching,
  probeStateText,
  probeVars,
  probePageAt,
  valueTree,
  hitMarks,
  valueShort,
  PROBE_MASKED,
  PROBE_CUT,
  removeProbe,
  eventKindText,
  eventText,
  exitText,
  getRun,
  leaseText,
  listRunEvents,
  listRuns,
  RUN_AGENTS,
  runPeers,
  toolsText,
  RUN_EVENTS_MAX,
  runFailure,
  runMs,
  runOpen,
  runStateText,
  RUN_VIEWS,
  runSteps,
  costText,
  runUsage,
  seqGaps,
  toolParts,
  type AgentRun,
  type RunEvent,
  type Probe,
  type Bar,
  type Build,
  type BuildRow,
  type CodeRef,
  type Crash,
  type CrashSummary,
  type Frame,
  type LogRecord,
  type Range,
  type SpanSort,
  type Span,
  type Target,
  type Targets,
  type TraceSummary,
  crashAt,
  runPageAt,
  traceAt,
  LIVE_EVERY,
  parseWatches,
  watchesKey,
  watchProblem,
  watchValue,
  WATCH_MAX,
  WATCHES_MAX,
  type WatchResult,
  agentFailure,
  agentSessionAt,
  AGENT_LIMITS,
  answerSummary,
  argsLine,
  getAgentSession,
  hideLocal,
  indentJSON,
  runChanges,
  runTitle,
  toolTally,
  type RunChanges,
  listAgentSessions,
  maskedCount,
  MASKED,
  type AgentCall,
  type AgentSession,
  keepsNoText,
} from "../debug.ts";
import { localStore, writeSafe } from "../local.ts";
import { hunkNear, type Row } from "../diff.ts";
import { bytesText, num, plural, whenText } from "../format.ts";
import { useNotifications } from "../notifications.tsx";
import { useNow } from "../pages.tsx";
import { useMore } from "../paging.ts";
import { ariaRowCount, ariaRowIndex, useRowList } from "../row-window.ts";
import { getFileLines, listHistory, sharedRead, type CommitSummary } from "../source.ts";
import { Back, CopyButton, Dot, ErrorCard, EYEBROW, Facts, InspectorHead, MoreFooter, Note, Pill, ReadFailed, Seg, TAB_LINE, TabNav, tabClass, type Tone, useDebounced, useHashQuery, useKeepInView } from "../parts.tsx";
import { blameOn, MARK, readSides, tint, TONE, useLineDiff, type Sides } from "./code-file.tsx";
import { BTN, BTN_PRI, CARD, FIELD_LG } from "./lake.tsx";
import { useRepos } from "./code.tsx";
import { Code, COPY_SMALL, Preview, RunHere, Snippet } from "../off.tsx";
import { LineCallers, Why } from "./selection-bar.tsx";
import { TapTab, TurnView } from "./agent-tap.tsx";
import { Kv, LeftPanel, RightPanel, Sec, shortName } from "./workbench.tsx";

/** The RPC whose refusal (GetInfo's denied_rpcs) means the whole debug service is off. */
const PAGE = 50;
const EVERY = 15_000;

type Tab = DebugTab;
const TABS: Tab[] = ["overview", "traces", "logs", "crashes", "probes", "runs", "agents", "tap"];


/** Milliseconds since the epoch from an RFC 3339 time; NaN when there is none. */
const msOf = (ts: string | null | undefined) => usOf(ts) / 1000;
/** The wall clock to the millisecond, UTC: how a trace's logs line up. */
const clockText = (ts: string | null | undefined) => {
  const ms = msOf(ts);
  return Number.isNaN(ms) ? "" : new Date(ms).toISOString().slice(11, 23);
};

export const TABLE = "w-full min-w-[820px] text-left text-[12.5px]";
export const HEAD =
  "bg-muted/40 text-muted-foreground border-b font-mono text-[10.5px] tracking-[0.06em] uppercase [&>th]:px-3 [&>th]:py-2 [&>th]:font-medium [&>th:first-child]:pl-3.5";
export const ROW = "hover:bg-accent/50 aria-selected:bg-accent/70 cursor-pointer border-b last:border-b-0 [&>td]:px-3 [&>td]:py-2 [&>td]:align-top [&>td:first-child]:pl-3.5";
export const LINK = "text-[var(--tone-blue)] hover:underline";

/** The lake's repositories by id, as the lake names them: builds and frames carry the id. */
const RepoNames = createContext<Map<string, string>>(new Map());
/** A repository's name, or the start of its id while the lake has not answered or does not hold it. */
function useRepoName() {
  const names = useContext(RepoNames);
  return (id: string) => names.get(id) ?? id.slice(0, 8);
}

export function DebuggerPage({ rest }: { rest: string }) {
  const g = useNotifications().gateway;
  const info = g.data?.info;
  const repos = useRepos();
  const names = useMemo(() => new Map((repos.data ?? []).map((r) => [r.id, shortName(r.name)])), [repos.data]);
  const [kind, raw = ""] = rest.split("#")[0].split("/");
  const id = decodeURIComponent(raw);
  if (!info) return <Frame>{g.error ? <ReadFailed title="The gateway is not answering" error={g.error} retry={g.reload} /> : <Note>Loading…</Note>}</Frame>;
  if (debugOff(info)) return <Frame><Off remote={!info.public && info.allow_remote} /></Frame>;
  return (
    <RepoNames.Provider value={names}>
      {kind === "trace" && id ? <TraceView id={id} /> : kind === "crash" && id ? <CrashView id={id} /> : kind === "run" && id ? <RunView id={id} /> : kind === "probe" && id ? <ProbeView id={id} /> : kind === "agent" && id ? <AgentView id={id} /> : kind === "turn" && id ? <TurnView id={id} /> : <Lists />}
    </RepoNames.Provider>
  );
}

/** What a read gave: the failure card, "Loading…", or the data drawn by `children`. */
function Loaded<T>({ r, children }: { r: { data: T | null; error: string | null; detail?: string; reload: () => void }; children: (d: T) => ReactNode }) {
  if (r.error && !r.data) return <Failed error={r.error} detail={r.detail} retry={r.reload} />;
  if (!r.data) return <Note>Loading…</Note>;
  return <>{children(r.data)}</>;
}

/** The page: the Debugger's title and what it does, an action on the right, then the view. */
function Frame({ children, head = true, action }: { children: ReactNode; head?: boolean; action?: ReactNode }) {
  return (
    <div className="mx-auto flex w-full max-w-[1180px] flex-col gap-[22px] px-[clamp(16px,4vw,40px)] py-7">
      {head ? (
        <header className="flex flex-wrap items-end justify-between gap-x-6 gap-y-3">
          <div className="min-w-0">
            <div className={EYEBROW}>Debugger</div>
            <h1 className="mt-1 text-[24px] font-semibold tracking-[-0.01em]">Debug running services without stopping them</h1>
            <p className="text-muted-foreground mt-1.5 max-w-[660px] text-[13.5px] leading-[1.55]">
              Traces, logs and Go panics from your services, each opened at the line of code that ran. Nothing is paused and no code is changed.
            </p>
          </div>
          {action}
        </header>
      ) : null}
      {children}
    </div>
  );
}

/** The header's action: the lines that connect a service, on the Overview. */
function ConnectButton() {
  const go = (e: MouseEvent<HTMLAnchorElement>) => {
    const el = document.getElementById("connect");
    if (!el) return;
    e.preventDefault();
    el.scrollIntoView({ behavior: "smooth", block: "start" });
  };
  return (
    <a
      href={debuggerAt("overview", { connect: "1" })}
      onClick={go}
      className="hover:bg-accent inline-flex h-8 shrink-0 items-center rounded-md border px-3.5 text-[13px] font-medium"
    >
      Connect a service
    </a>
  );
}

/** The Debugger on a gateway that refuses it (public, or open to other machines): one line on why, the two
 *  lines that run it on your own machine, and small pictures of what it then shows. The pictures are drawn
 *  examples, not data from any service. */
function Off({ remote }: { remote: boolean }) {
  return (
    <div className="grid gap-4">
      <RunHere
        text={
          <>
            <Code>ahto serve</Code> opens the Debugger on <Code>127.0.0.1:8080</Code> and takes OpenTelemetry on <Code>127.0.0.1:4318</Code>. Point a
            service there and its traces, logs and panics show up here.
          </>
        }
        why={
          <>
            Off on this {remote ? "gateway: it takes clients from other machines" : "public gateway"}, because traces can hold anything a service
            wrote.
          </>
        }
      />
      <div className="grid gap-4 md:grid-cols-3">
        <Preview title="Every request as a waterfall" text="Each span opens the line that ran it, at the commit that was deployed.">
          <PreviewTrace />
        </Preview>
        <Preview title="A panic, at its line" text="The stack of a Go panic, with the frame that failed opened in the code.">
          <PreviewPanic />
        </Preview>
        <Preview title="Logs beside the code" text="Logs from the same request, each at the file and line that wrote it.">
          <PreviewLogs />
        </Preview>
      </div>
    </div>
  );
}

const PreviewTrace = () => (
  <div className="grid gap-[7px] font-mono text-[10.5px]">
    {(
      [
        ["GET /checkout", 0, 100, "in", 0],
        ["auth.Check", 2, 14, "in", 1],
        ["SELECT orders", 18, 34, "db", 1],
        ["POST payments", 54, 30, "out", 1],
        ["cart.Total", 86, 12, "error", 1],
      ] as [string, number, number, SpanSort, number][]
    ).map(([name, at, len, k, depth]) => (
      <div key={name} className="grid grid-cols-[96px_minmax(0,1fr)] items-center gap-2">
        <span className={cn("truncate", k === "error" && "text-destructive")} style={{ paddingLeft: depth * 10 }}>
          {name}
        </span>
        <span className="bg-muted relative h-2.5 rounded-[3px]">
          <span className={cn("absolute inset-y-0 rounded-[3px]", BAR[k])} style={{ left: `${at}%`, width: `${len}%` }} />
        </span>
      </div>
    ))}
  </div>
);

const PreviewPanic = () => (
  <div className="font-mono text-[10.5px] leading-[1.6]">
    <div className="text-destructive truncate font-semibold">panic: index out of range [5]</div>
    <div className="text-muted-foreground">goroutine 1 [running]:</div>
    <div className="bg-destructive/10 -mx-3 mt-0.5 px-3 shadow-[inset_3px_0_0_var(--destructive)]">
      main.pick <span className="text-muted-foreground">main.go:12</span>
    </div>
    <div className="text-muted-foreground">main.main main.go:7</div>
    <div className="bg-muted/60 mt-1.5 rounded px-2 py-1 leading-[1.5]">
      <div>
        <span className="text-muted-foreground mr-2">11</span>func pick(xs []int) int {"{"}
      </div>
      <div className="text-destructive">
        <span className="mr-2">12</span>
        {"  "}return xs[5]
      </div>
    </div>
  </div>
);

const PreviewLogs = () => (
  <div className="grid gap-[6px] font-mono text-[10.5px]">
    {(
      [
        ["INFO", "", "order received", "handler.go:41"],
        ["DEBUG", "", "cart has 2 items", "cart.go:88"],
        ["WARN", "text-warning", "payment retry", "pay.go:120"],
        ["ERROR", "text-destructive", "total failed", "cart.go:12"],
        ["INFO", "", "response sent", "handler.go:57"],
      ] as const
    ).map(([lvl, tone, msg, at]) => (
      <div key={msg} className="grid grid-cols-[40px_minmax(0,1fr)_auto] gap-2">
        <span className={cn("font-semibold", tone || "text-muted-foreground")}>{lvl}</span>
        <span className="truncate">{msg}</span>
        <span className="text-[var(--tone-blue)]">{at}</span>
      </div>
    ))}
  </div>
);

/** A failed read, as a card that says what went wrong and what to do (readFailure), with the gateway's text
 *  under Details when the page may show it (a failure a person can act on); the text a hook hides arrives as `detail`
 *  and only picks the title, never shown. A gateway with no debug service has nothing to try again. Runs read their failures with
 *  runFailure: they come from another service. */
function Failed({
  error,
  detail,
  retry,
  read = readFailure,
}: {
  error: string;
  detail?: string;
  retry: () => void;
  read?: (error: string, detail?: string) => { title: string; text: string; detail: string };
}) {
  const f = read(error, detail);
  const none = unserved(error);
  return <ErrorCard title={f.title} text={f.text} detail={none ? undefined : f.detail} action={none ? undefined : "Try again"} onAction={retry} />;
}

/** A file and line that opens the code browser at the build's commit, or plain text when the build is not in the lake. */
function CodeLink({ code, file = "", line = 0 }: { code: CodeRef | null | undefined; file?: string; line?: number }) {
  const repoName = useRepoName();
  const href = codeHref(code);
  const text = placeText(code?.path || file, code?.line || line);
  if (!text) return <span className="text-muted-foreground">—</span>;
  if (!href || !code) return <span className="text-muted-foreground font-mono text-[12px]" title="This build is not in the lake">{text}</span>;
  const at = `${repoName(code.repository)} at ${shortRef(code.commit || "HEAD")}`;
  return (
    <a href={href} className={cn(LINK, "font-mono text-[12px]")} title={code.modified ? `${at}. Built from a checkout with changes: the lines may not match.` : at}>
      {text}
      {code.modified ? <span className="text-[var(--tone-amber,inherit)]"> *</span> : null}
    </a>
  );
}

export function When({ ts, now, clock }: { ts: string | null | undefined; now: number; clock?: boolean }) {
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
  const ts = t.data?.targets ?? [];
  const keep = (k: string) => (params.get(k) ? { [k]: params.get(k) as string } : {});
  const tabs = TABS.map((k) => ({
    key: k,
    href: debuggerAt(k, k === "overview" || k === "runs" || k === "agents" || k === "tap" ? {} : keep("service")),
    text: k === "tap" ? "Agent tap" : k[0].toUpperCase() + k.slice(1),
    count: k === "overview" || k === "probes" || k === "runs" || k === "agents" || k === "tap" || !t.data ? undefined : total(ts, k),
  }));
  if (tab === "overview")
    return (
      <Frame action={<ConnectButton />}>
        <TabNav label="Debugger" tabs={tabs} current={tab} />
        <Loaded r={t}>{(d) => <Overview d={d} />}</Loaded>
      </Frame>
    );
  const service = params.get("service") ?? "";
  // A list's own address, with the service (or agent) swapped: the side panel's links keep every other filter.
  const swap = (k: "service" | "agent" | "peer") => (v: string) => {
    const q = new URLSearchParams(params);
    q.delete("tab");
    q.delete("probe");
    if (v) q.set(k, v);
    else q.delete(k);
    return debuggerAt(tab, Object.fromEntries(q));
  };
  const timed = tab === "traces" || tab === "logs" || tab === "crashes";
  const title = tab === "tap" ? "Agent tap" : tab === "runs" ? "Agent runs" : tab === "agents" ? "Agent sessions" : `${TAB_TITLES[tab]}${service ? ` from ${service}` : ""}`;
  return (
    <Workspace
      title={title}
      sub={tab === "tap" ? "what your coding agents send to models, tools and MCP · live, on this machine only" : tab === "runs" ? "newest first · admins only" : tab === "agents" ? "MCP calls, newest session first · kept in memory until the gateway restarts" : statusText(t.data)}
      aside={timed ? <Seg<Range> label="Time range" value={rangeIn(params)} options={RANGES.map(([v, l]) => [v, l])} onChange={(v) => set({ range: v || null })} /> : null}
      tabs={<TabNav label="Debugger" tabs={tabs} current={tab} className="px-4" />}
    >
      {tab === "tap" ? (
        <TapTab params={params} set={set} />
      ) : tab === "agents" ? (
        // The call log is the gateway's own memory, not the debug store: it shows even when the store does not answer.
        <>
          <LeftPanel>
            <AgentLimits />
          </LeftPanel>
          <AgentSessions />
        </>
      ) : tab === "runs" ? (
        // Runs come from the run table, not the debug store: they show even when the store does not answer.
        <RunsTab params={params} set={set} swap={swap} />
      ) : (
        <>
          <DebugSide d={t.data} current={service} href={swap("service")} rows={targetRows(ts, Date.now())} all />
          {t.error && !t.data ? (
            <Failed error={t.error} detail={t.detail} retry={t.reload} />
          ) : tab === "traces" ? (
            <Traces targets={ts} params={params} set={set} />
          ) : tab === "logs" ? (
            <Logs targets={ts} params={params} set={set} />
          ) : tab === "probes" ? (
            <Probes targets={ts} params={params} set={set} />
          ) : (
            <Crashes targets={ts} params={params} set={set} />
          )}
        </>
      )}
    </Workspace>
  );
}

/** The Runs tab: the Agent and Peer side lists, then the runs. The peers come from an unfiltered read of the
 *  newest runs, so the list stays whole while one peer is picked. */
function RunsTab({ params, set, swap }: Pick<ListProps, "params" | "set"> & { swap: (k: "agent" | "peer") => (v: string) => string }) {
  const rawPeer = params.get("peer") ?? "";
  const all = useLoad((s) => listRuns({ page_size: PAGE }, s), "debug:runs:peers", EVERY);
  const peers = runPeers(all.data?.runs ?? [], rawPeer);
  return (
    <>
      <LeftPanel>
        <SideList
          title="Agents"
          aside="agent"
          all="Every agent"
          current={RUN_AGENTS.includes(params.get("agent") as (typeof RUN_AGENTS)[number]) ? (params.get("agent") as string) : ""}
          href={swap("agent")}
          rows={RUN_AGENTS.map((a) => ({ key: a, text: a }))}
        />
        <SideList title="Peers" aside="peer" all="Every peer" current={rawPeer} href={swap("peer")} rows={peers.map((p) => ({ key: p, text: shortPeer(p), title: p }))} />
      </LeftPanel>
      <Runs params={params} set={set} peers={peers} />
    </>
  );
}

const TAB_TITLES: Record<Exclude<Tab, "overview" | "runs" | "agents" | "tap">, string> = { traces: "Traces", logs: "Logs", crashes: "Crashes", probes: "Probes" };

/** The mono line under a list's title: how many services report, where OTLP comes in, how long it is kept. */
const statusText = (d: Targets | null) =>
  d ? [plural(d.targets.length, "service"), d.ingest_on ? `OTLP/HTTP on ${d.ingest_address}` : "OTLP intake off", `kept ${plural(d.retention_days, "day")}`].join(" · ") : "";

/** A list tab as the canvas's boards draw it: a slim head (the title, a mono line of what is true now, the time
 *  range on the right), the tabs, then the view, full width between the side panels. */
export function Workspace({ title, sub, aside, tabs, children }: { title: string; sub?: string; aside?: ReactNode; tabs: ReactNode; children: ReactNode }) {
  return (
    <div className="flex w-full min-w-0 flex-col">
      <header className="flex flex-wrap items-center justify-between gap-x-6 gap-y-2 px-4 pt-3.5 pb-2.5">
        <div className="min-w-0">
          <h1 className="truncate text-[15px] font-semibold">{title}</h1>
          {sub ? <p className="text-muted-foreground mt-0.5 font-mono text-[11px] break-words">{sub}</p> : null}
        </div>
        {aside}
      </header>
      {tabs}
      <div className="flex min-w-0 flex-col gap-3 px-4 py-4">{children}</div>
    </div>
  );
}

type SideRow = { key: string; text: string; tone?: Tone; aside?: string; title?: string };

/** A list in a side panel: a head, then rows that link to the view they pick, the current one marked. */
export function SideList({ title, aside, rows, current, href, all }: { title: string; aside?: string; rows: SideRow[]; current: string; href: (key: string) => string; all?: string }) {
  return (
    <>
      <div className="flex items-baseline justify-between gap-2 px-3.5 pt-3.5 pb-2">
        <h3 className="text-[13px] font-semibold">{title}</h3>
        {aside ? <span className="text-muted-foreground font-mono text-[11px]">{aside}</span> : null}
      </div>
      <ul className="grid grid-cols-[minmax(0,1fr)] gap-0.5 px-2 pb-3">
        {all ? (
          <li>
            <a href={href("")} aria-current={!current ? "true" : undefined} className={SIDE_ROW}>
              <span className="min-w-0 flex-1 truncate text-[12.5px]">{all}</span>
            </a>
          </li>
        ) : null}
        {rows.map((v) => (
          <li key={v.key}>
            <a href={href(v.key)} aria-current={v.key === current ? "true" : undefined} title={v.title} className={SIDE_ROW}>
              {v.tone ? <Dot tone={v.tone} /> : null}
              <span className="min-w-0 flex-1 truncate font-mono text-[12px]">{v.text}</span>
              {v.aside ? <span className="text-muted-foreground font-mono text-[11px] tabular-nums">{v.aside}</span> : null}
            </a>
          </li>
        ))}
      </ul>
    </>
  );
}
const SIDE_ROW = "hover:bg-accent/60 aria-[current=true]:bg-accent flex items-center gap-2 rounded-md px-2 py-1.5";

/** The services as side rows: green when one sent something in the last five minutes, and the build it runs. */
const targetRows = (ts: Target[], now: number): SideRow[] =>
  ts.map((t) => {
    const b = buildsOf([t])[0]?.build;
    const live = now - msOf(t.last_seen) < LIVE;
    return { key: t.service, text: t.service, tone: live ? "ok" : "idle", aside: b ? buildName(b) : undefined, title: `${t.service}: ${live ? "reporting now" : "quiet for five minutes or more"}${b ? `, build ${buildName(b)}` : ""}` };
  });

/** The left panel of every list and of a trace: where data comes in, the services (each opens its view), and how
 *  long ahto keeps what it is sent. */
function DebugSide({ d, rows, current, href, all }: { d: Targets | null; rows: SideRow[]; current: string; href: (service: string) => string; all?: boolean }) {
  const now = Date.now();
  const receiving = !!d?.ingest_on && d.targets.some((t) => now - msOf(t.last_seen) < LIVE);
  return (
    <LeftPanel>
      {d ? (
        <>
          <div className="flex items-baseline justify-between gap-2 border-b px-3.5 pt-3.5 pb-2.5">
            <h3 className="text-[13px] font-semibold">Sources</h3>
            <a href={debuggerAt("overview", { connect: "1" })} className={cn(LINK, "text-[12px]")}>
              Connect
            </a>
          </div>
          <SourceRow
            name="OTLP/HTTP"
            tone={receiving ? "ok" : "idle"}
            state={<Pill tone={receiving ? "live" : "muted"}>{!d.ingest_on ? "off" : receiving ? "receiving" : "listening"}</Pill>}
            address={d.ingest_on ? d.ingest_address : undefined}
            text={d.ingest_on ? "traces and logs from any OpenTelemetry SDK, and the panics their spans record" : "not taking OTLP now; what it kept is still listed"}
          />
          <SourceRow name="Crash reports" tone="idle" address="POST /v1/debug/crashes" text="a Go panic's text, or the debug_report_crash tool" />
        </>
      ) : null}
      <SideList title="Services" aside="service.name" all={all ? "Every service" : undefined} rows={rows} current={current} href={href} />
      {d ? (
        <div className="border-t px-3.5 py-3">
          <h3 className="text-[13px] font-semibold">Kept for</h3>
          <dl className="mt-2 grid grid-cols-[auto_1fr] gap-x-6 gap-y-1 text-[12px]">
            {["Traces", "Logs", "Crashes"].map((k) => (
              <Fragment key={k}>
                <dt className="text-muted-foreground">{k}</dt>
                <dd className="font-mono">{plural(d.retention_days, "day")}</dd>
              </Fragment>
            ))}
          </dl>
          <p className="text-muted-foreground mt-2 text-[11.5px] leading-[1.45]">
            Then deleted. <span className="text-foreground font-mono">debug.retention_days</span> in the gateway&apos;s config sets it, 1 to 90.
          </p>
        </div>
      ) : null}
    </LeftPanel>
  );
}

/** One way data comes in, as the canvas's Sources list draws it: name and state, the address, what it takes. */
function SourceRow({ name, tone, state, address, text }: { name: string; tone: Tone; state?: ReactNode; address?: string; text: string }) {
  return (
    <div className="border-b px-3.5 py-2.5">
      <div className="flex items-center gap-2">
        <Dot tone={tone} />
        <span className="min-w-0 flex-1 truncate text-[13px] font-semibold">{name}</span>
        {state}
      </div>
      {address ? <div className="mt-1 truncate font-mono text-[12px]">{address}</div> : null}
      <p className="text-muted-foreground mt-0.5 text-[11.5px] leading-[1.45]">{text}</p>
    </div>
  );
}

/** A section's title with a short line beside it, as the design's section heads, and an action on the right. */
function Head({ title, sub, aside, as = "h2" }: { title: string; sub?: ReactNode; aside?: ReactNode; as?: "h2" | "h3" }) {
  const H = as;
  return (
    <div className="flex flex-wrap items-baseline justify-between gap-x-4 gap-y-1">
      <div className="flex min-w-0 flex-wrap items-baseline gap-x-2.5 gap-y-0.5">
        <H className="text-[15px] font-semibold">{title}</H>
        {sub ? <span className="text-muted-foreground font-mono text-[11px]">{sub}</span> : null}
      </div>
      {aside}
    </div>
  );
}

/** True when an address listens on this machine only. */
const loopback = (addr: string) => /^(127\.|localhost[:/]|localhost$|\[::1\])/.test(addr);

/** What is reporting: the services as cards, the newest crashes and failed traces beside the lines that connect a
 *  service, the builds that ran, and what ahto does and does not do. Probes have their own tab; instances and
 *  profiles are not here: the gateway does not take them yet. */
function Overview({ d }: { d: Targets }) {
  const now = useNow();
  const { params } = useHashQuery();
  const n = d.targets.length;
  const builds = useMemo(() => buildsOf(d.targets), [d.targets]);
  const live = d.targets.filter((t) => now - msOf(t.last_seen) < LIVE).length;
  const connect = params.get("connect") === "1";
  useEffect(() => {
    if (connect) document.getElementById("connect")?.scrollIntoView({ block: "start" });
  }, [connect]);
  return (
    <>
      <section className="grid gap-3" aria-label="Targets">
        <Head title="Targets" sub="a target is a service that sends data to this gateway" />
        <div className="grid grid-cols-[repeat(auto-fill,minmax(min(100%,300px),1fr))] gap-3">
          {d.targets.map((t) => (
            <TargetCard key={t.service} t={t} now={now} builds={builds.filter((b) => b.service === t.service)} />
          ))}
          {n < 4 ? (
            <a
              href="#connect"
              onClick={(e) => (e.preventDefault(), document.getElementById("connect")?.scrollIntoView({ behavior: "smooth", block: "start" }))}
              className="text-muted-foreground hover:bg-accent/40 hover:text-foreground grid min-h-[150px] place-content-center gap-1 rounded-xl border border-dashed px-4 py-3.5 text-center text-[12.5px]"
            >
              <span className="text-foreground text-[13.5px] font-medium">{n ? "Connect another service" : "Connect a service"}</span>
              <span>Set its OTLP endpoint to this gateway and it shows up here.</span>
            </a>
          ) : null}
        </div>
      </section>
      <div className="grid items-start gap-4 lg:grid-cols-[minmax(0,1.15fr)_minmax(0,1fr)]">
        <div className="grid min-w-0 gap-4">
          <Recent now={now} />
          {builds.length ? <BuildsTable rows={builds} targets={d.targets} now={now} /> : null}
          <Guard d={d} />
        </div>
        <Ingest d={d} />
      </div>
      <p className="text-muted-foreground flex flex-wrap gap-x-2 gap-y-1 border-t pt-3 font-mono text-[11px]" aria-label="Status">
        <span>{plural(n, "target")}</span>
        <span aria-hidden>·</span>
        <span>{num(live)} reporting now</span>
        <span aria-hidden>·</span>
        <span>{d.ingest_on ? `OTLP/HTTP receiving on ${d.ingest_address}` : "OTLP off"}</span>
        <span aria-hidden>·</span>
        <span>kept {plural(d.retention_days, "day")}</span>
      </p>
    </>
  );
}

/** A service counts as reporting when it sent something in the last five minutes. */
const LIVE = 5 * 60_000;

/** A build's name: its commit when it has one, else the version it reported. */
const buildName = (b: Build) => (b.commit ? shortRef(b.commit) : b.version || "unknown");

/** One service: what it sent, the build it runs now, the repository that build maps to, and where to look. */
function TargetCard({ t, now, builds }: { t: Target; now: number; builds: BuildRow[] }) {
  const repoName = useRepoName();
  const b = builds[0]?.build;
  const live = now - msOf(t.last_seen) < LIVE;
  const link = (n: number, text: string, href: string, bad = false) => (
    <a href={href} className="hover:text-foreground hover:underline">
      <span className={cn("tabular-nums", bad && n ? "text-destructive" : "text-foreground")}>{num(n)}</span> {text}
    </a>
  );
  const traces = int(t.traces), errors = int(t.errors), logs = int(t.logs), crashes = int(t.crashes);
  return (
    <article className={cn(CARD, "grid content-start gap-2.5 p-3.5 text-[13px]")}>
      <div className="flex items-center gap-2">
        <Dot tone={live ? "ok" : "idle"} title={live ? "Sent data in the last 5 minutes" : "Quiet for more than 5 minutes"} />
        <a href={debuggerAt("traces", { service: t.service })} className="min-w-0 truncate text-[14px] font-semibold hover:underline">
          {t.service}
        </a>
        <span className="text-muted-foreground ml-auto shrink-0 font-mono text-[11px]">
          <When ts={t.last_seen} now={now} />
        </span>
      </div>
      <p className="text-muted-foreground flex flex-wrap content-start gap-x-1.5 gap-y-0.5 text-[12.5px]">
        <span>
          {link(traces, traces === 1 ? "trace" : "traces", debuggerAt("traces", { service: t.service }))}
          {errors ? <>, {link(errors, "failed", debuggerAt("traces", { service: t.service, errors: "1" }), true)}</> : null}
        </span>
        <span aria-hidden>·</span>
        {link(logs, logs === 1 ? "log" : "logs", debuggerAt("logs", { service: t.service }))}
        <span aria-hidden>·</span>
        {link(crashes, crashes === 1 ? "crash" : "crashes", debuggerAt("crashes", { service: t.service }), true)}
      </p>
      <dl className="grid grid-cols-[auto_minmax(0,1fr)] items-baseline gap-x-3 gap-y-1.5">
        <dt className="text-muted-foreground text-[12.5px]">Build</dt>
        <dd className="min-w-0 truncate">
          {b ? (
            <>
              <span className="font-mono text-[12px]" title={b.commit ? `${b.version || b.commit}, commit ${b.commit}` : b.version}>
                {buildName(b)}
              </span>
              {b.modified ? <span className="text-warning text-[12px]"> · modified</span> : null}
              {builds.length > 1 ? <span className="text-muted-foreground text-[12px]"> · {plural(builds.length, "build")} seen</span> : null}
            </>
          ) : (
            <span className="text-muted-foreground text-[12.5px]">none reported</span>
          )}
        </dd>
        <dt className="text-muted-foreground text-[12.5px]">Repository</dt>
        <dd className="min-w-0 truncate">
          {b?.repository ? (
            <span className="font-mono text-[12px]">{repoName(b.repository)}</span>
          ) : (
            <span className="text-muted-foreground text-[12.5px]" title="service.version names no commit the lake holds">
              not in the lake
            </span>
          )}
        </dd>
      </dl>
      <div className="flex items-center justify-between gap-2 border-t pt-2.5">
        <span className="text-muted-foreground font-mono text-[11px]">{live ? "reporting now" : "quiet"}</span>
        <span className="flex gap-3 text-[12.5px]">
          <a href={debuggerAt("traces", { service: t.service })} className={LINK}>
            Traces
          </a>
          <a href={debuggerAt("crashes", { service: t.service })} className={LINK}>
            Crashes
          </a>
        </span>
      </div>
    </article>
  );
}

/** The newest crashes and failed traces, from every service. */
function Recent({ now }: { now: number }) {
  const c = useLoad((s) => listCrashes({ page_size: 6 }, s), "debug:recent:crashes", EVERY);
  const e = useLoad((s) => findTraces({ errors_only: true, page_size: 6 }, s), "debug:recent:errors", EVERY);
  const events = useMemo(() => recentOf(c.data?.crashes ?? [], e.data?.traces ?? []), [c.data, e.data]);
  const error = (!c.data && c.error) || (!e.data && e.error);
  const detail = (!c.data && c.error ? c.detail : "") || (!e.data && e.error ? e.detail : "");
  return (
    <section className={cn(CARD, "min-w-0")} aria-label="Recent">
      <div className="px-4 pt-3.5 pb-2.5">
        <Head
          title="Recent"
          sub="panics and failed traces, newest first"
          aside={
            <span className="flex gap-3 text-[12.5px]">
              <a href={debuggerAt("crashes")} className={LINK}>
                All crashes
              </a>
              <a href={debuggerAt("traces", { errors: "1" })} className={LINK}>
                All failed traces
              </a>
            </span>
          }
        />
      </div>
      {error ? (
        <div className="px-4 pb-4">
          <Failed error={error} detail={detail} retry={() => (c.reload(), e.reload())} />
        </div>
      ) : !c.data || !e.data ? (
        <p className="text-muted-foreground border-t px-4 py-3 text-[13px]">Loading…</p>
      ) : events.length ? (
        <ul>
          {events.map((v) => (
            <li key={`${v.kind}:${v.id}`}>
              <a href={v.kind === "crash" ? crashAt(v.id) : traceAt(v.id)} className="hover:bg-accent/50 flex items-start gap-3 border-t px-4 py-2.5">
                <Dot tone={v.kind === "crash" ? "bad" : "warn"} className="mt-[5px]" title={v.kind === "crash" ? "A panic" : "A failed trace"} />
                <span className="min-w-0 flex-1">
                  <span className="block truncate text-[13px] font-medium">{v.title}</span>
                  <span className="text-muted-foreground block truncate font-mono text-[11px]">
                    {[v.service, v.detail, v.count > 1 ? `${num(v.count)} times` : ""].filter(Boolean).join(" · ")}
                  </span>
                </span>
                <span className="text-muted-foreground shrink-0 text-[11.5px]">
                  <When ts={v.at} now={now} />
                </span>
              </a>
            </li>
          ))}
        </ul>
      ) : (
        <p className="text-muted-foreground border-t px-4 py-3 text-[13px]">No panic and no failed trace is kept. They show up here as they come in.</p>
      )}
    </section>
  );
}

/** One row per service and build, the newest first, each with the code it ran when the lake holds that commit. */
function BuildsTable({ rows, targets, now }: { rows: BuildRow[]; targets: Target[]; now: number }) {
  const repoName = useRepoName();
  return (
    <section className="grid gap-3" aria-label="Builds running now">
      <Head title="Builds running now" sub="the commit comes from each build's version control stamp" />
      <div className={cn(CARD, "relative overflow-x-auto")}>
        <table className="w-full min-w-[540px] text-left text-[13px]">
          <thead>
            <tr className="text-muted-foreground border-b text-[11.5px] [&>th]:px-3 [&>th]:py-[7px] [&>th]:font-medium [&>th:first-child]:pl-4 [&>th:last-child]:pr-4">
              <th>Target</th>
              <th>Running</th>
              <th>Last good build</th>
              <th>Changed since</th>
              <th className="text-right">What changed</th>
            </tr>
          </thead>
          <tbody>
            {rows.map(({ service, build: b, versions }) => {
              const t = targets.find((x) => x.service === service);
              const clean = ranClean(b);
              const range = t && b.commit && !clean ? lastGoodBuild(t, t.builds.find((x) => x.commit === b.commit)?.version ?? b.version) : null;
              return (
                <tr
                  key={`${service}:${b.commit || b.version}`}
                  className="border-b align-top whitespace-nowrap last:border-b-0 [&>td]:px-3 [&>td]:py-[7px] [&>td:first-child]:pl-4 [&>td:last-child]:pr-4"
                >
                  <td className="font-medium">{service}</td>
                  <td>
                    {b.repository && b.commit ? (
                      <a
                        href={formatCode({ view: "tree", repo: b.repository, ref: b.commit, path: "" })}
                        title={`Open ${repoName(b.repository)} at this build${versions > 1 ? ` (reported as ${versions} versions of one commit)` : ""}`}
                        className={cn(LINK, "font-mono text-[12px]")}
                      >
                        {buildName(b)}
                      </a>
                    ) : (
                      <span
                        className="font-mono text-[12px]"
                        title={b.repository ? repoName(b.repository) : "This build's repository is not in the lake"}
                      >
                        {buildName(b)}
                      </span>
                    )}
                    <div className="text-muted-foreground text-[11.5px]">
                      since <When ts={b.first_seen} now={now} />
                      {b.modified ? <span className="text-warning"> · modified</span> : null}
                    </div>
                  </td>
                  <td className="text-muted-foreground font-mono text-[12px]">
                    {clean ? (
                      <span className="font-sans">this build</span>
                    ) : range ? (
                      <span title={`Ran clean, last seen ${whenText(msOf(range.good.build.last_seen), now)}`}>{buildName(range.good.build)}</span>
                    ) : (
                      <span className="font-sans">none</span>
                    )}
                  </td>
                  <SinceCells b={b} range={range} clean={clean} />
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>
    </section>
  );
}

/** A build row's "Changed since" and "What changed": the commits since the last good build (read from the
 *  repository's history at this build) with what this build sent that went wrong, and where to read them. */
function SinceCells({ b, range, clean }: { b: Build; range: { bad: BuildRow; good: BuildRow } | null; clean: boolean }) {
  const repo = range?.bad.build.repository ?? "";
  const bad = range?.bad.build.commit ?? "";
  const good = range?.good.build.commit ?? "";
  const s = useLoad(() => (range ? loadSince(repo, bad, good, "") : Promise.resolve(null)), sinceKey(repo, bad, good, ""));
  const errors = int(b.errors);
  const crashes = int(b.crashes);
  const count = s.data ? sinceCount(s.data) : null;
  const one = s.data?.found && s.data.commits.length === 1 ? s.data.commits[0] : null;
  return (
    <>
      <td className="text-[12px]">
        {clean ? (
          <span className="text-muted-foreground">ran clean</span>
        ) : !range ? (
          <span className="text-muted-foreground" title="No earlier build of this service from the same repository ran clean">
            no clean build before
          </span>
        ) : s.data ? (
          <span>{count ?? "not in this build's history"}</span>
        ) : (
          <span className="text-muted-foreground">{s.error ? "could not be read" : "reading…"}</span>
        )}
        {errors || crashes ? (
          <div className="text-destructive text-[11.5px]">
            {[errors ? plural(errors, "error") : "", crashes ? plural(crashes, "crash", "crashes") : ""].filter(Boolean).join(" · ")}
          </div>
        ) : null}
      </td>
      <td className="text-right text-[12px]">
        {range && s.data && (s.data.commits.length || !s.data.found) ? (
          <a
            href={one ? formatCode({ view: "commit", repo, id: one.commit }) : formatCode({ view: "commits", repo, ref: bad, path: "" })}
            className={LINK}
          >
            {one ? "Open the commit" : "Open the commits"}
          </a>
        ) : (
          <span className="text-muted-foreground">none</span>
        )}
      </td>
    </>
  );
}

/** How to send the Debugger something, as three steps with lines to copy: point an OpenTelemetry SDK at the
 *  gateway, record a panic on its span, and post one that stopped the process. The header's "Connect a
 *  service" scrolls here. */
function Ingest({ d }: { d: Targets }) {
  const crashUrl = `${location.origin}${API}/v1/debug/crashes`;
  const env = [
    `OTEL_EXPORTER_OTLP_ENDPOINT=http://${d.ingest_address || "127.0.0.1:4318"}`,
    "OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf",
    "OTEL_SERVICE_NAME=my-service",
    'OTEL_RESOURCE_ATTRIBUTES="service.version=$(git rev-parse HEAD)"',
  ].join("\n");
  const span = `ctx, span := tracer.Start(ctx, "checkout")
defer span.End(trace.WithStackTrace(true))`;
  const post = `jq -Rs --arg v "$(git rev-parse HEAD)" \\
  '{service: "my-service", version: $v, text: .}' \\
  panic.txt | curl -s --json @- \\
  ${crashUrl}`;
  return (
    <section id="connect" className={cn(CARD, "min-w-0 scroll-mt-4 text-[13px]")} aria-label="Connect a service">
      <div className="flex items-baseline justify-between gap-3 border-b px-4 py-3">
        <h2 className="text-[14px] font-semibold">Connect a service</h2>
        <span className="text-muted-foreground inline-flex items-center gap-1.5 font-mono text-[11px]">
          <Dot tone={d.ingest_on ? "ok" : "idle"} />
          {d.ingest_on ? `OTLP/HTTP on ${d.ingest_address}` : "OTLP intake off"}
        </span>
      </div>
      <ol className="grid gap-4 px-4 pt-3.5 pb-4">
        <Step n={1} title="Send traces and logs" code={<Snippet lang="shell" text={env} />}>
          {d.ingest_on ? (
            <>
              Put these in the service's environment. Any OpenTelemetry SDK reads them{loopback(d.ingest_address) ? "; the port answers on this machine only" : ""}.
            </>
          ) : (
            <>This gateway is not taking OTLP now, so nothing new arrives. What it kept is still listed.</>
          )}
        </Step>
        <Step n={2} title="Catch a panic on its span" code={<Snippet lang="go" text={span} />}>
          With the stack option, <Code>span.End</Code> records a panic and its goroutine stack, then lets the panic go on. It shows up under Crashes,
          tied to the trace.
        </Step>
        <Step n={3} title="Report a panic that stopped the process" code={<Snippet lang="shell" text={post} />}>
          The process died before its spans were sent. Save what it printed to <Code>panic.txt</Code> and post it. An agent can send the same text
          with the <Code>debug_report_crash</Code> tool.
        </Step>
      </ol>
      <p className="text-muted-foreground border-t px-4 py-3 text-[12px] leading-[1.5]">
        <Code>service.version</Code> is the commit the service was built from. With it, every span and stack frame opens the right line of code.
      </p>
    </section>
  );
}

/** One numbered step of Connect a service. */
function Step({ n, title, code, children }: { n: number; title: string; code: ReactNode; children: ReactNode }) {
  return (
    <li className="grid grid-cols-[22px_minmax(0,1fr)] gap-x-2.5">
      <span className="bg-accent text-foreground grid size-[22px] place-content-center rounded-full font-mono text-[11px] font-semibold">{n}</span>
      <div className="min-w-0">
        <h3 className="text-[13px] leading-[22px] font-semibold">{title}</h3>
        <div className="text-muted-foreground mt-0.5 leading-[1.5]">{children}</div>
      </div>
      <div className="col-span-2 min-w-0">{code}</div>
    </li>
  );
}

/** What ahto does with what services send, and what it never does. Every line is true of the gateway. */
function Guard({ d }: { d: Targets }) {
  return (
    <aside className={cn(CARD, "flex items-start gap-3 px-4 py-3.5")}>
      <span className="bg-accent grid size-[34px] shrink-0 place-content-center rounded-[9px]" aria-hidden>
        <ShieldCheck className="size-4" />
      </span>
      <p className="text-muted-foreground text-[13px] leading-[1.55]">
        <span className="text-foreground font-semibold">Read only.</span> ahto keeps what your services send and shows it next to the code. It
        never pauses a service, runs its code or changes a value; a probe reads a line&apos;s values only after a person approves it. The
        Debugger answers only on this machine, and data is kept {plural(d.retention_days, "day")}.
      </p>
    </aside>
  );
}

export type ListProps = { targets: Target[]; params: URLSearchParams; set: (patch: Record<string, string | null>, push?: boolean) => void };

/** The time range a list asks for, from the address. */
const rangeIn = (params: URLSearchParams): Range => rangeOf(params.get("range"));

/** The filter row: a service (below lg, where the left panel that lists them is hidden), the tab's own controls,
 *  and a search when the tab takes one. The time range sits in the page's head. */
function Filters({ targets, params, set, children, placeholder }: ListProps & { children?: ReactNode; placeholder?: string }) {
  const service = params.get("service") ?? "";
  const names = targets.map((t) => t.service);
  if (service && !names.includes(service)) names.unshift(service);
  return (
    <div className="flex flex-wrap items-center gap-2.5">
      {/* FIELD_LG is w-full and cn does not merge classes: the wrapper sets the width. */}
      <span className="w-52 max-w-full flex-none lg:hidden">
        <select aria-label="Service" value={service} onChange={(e) => set({ service: e.target.value || null })} className={FIELD_LG}>
          <option value="">Every service</option>
          {names.map((n) => (
            <option key={n} value={n}>
              {n}
            </option>
          ))}
        </select>
      </span>
      {children}
      {placeholder ? <SearchBox params={params} set={set} placeholder={placeholder} /> : null}
    </div>
  );
}

export function SearchBox({ params, set, placeholder }: Pick<ListProps, "params" | "set"> & { placeholder: string }) {
  const [q, setQ] = useState(params.get("q") ?? "");
  const dq = useDebounced(q.trim(), 250);
  useEffect(() => set({ q: dq || null }), [dq, set]);
  return (
    <label className="relative min-w-56 flex-1">
      <Search className="text-muted-foreground pointer-events-none absolute top-1/2 left-3 size-3.5 -translate-y-1/2" />
      <input value={q} onChange={(e) => setQ(e.target.value)} placeholder={placeholder} aria-label={placeholder} className={cn(FIELD_LG, "pl-8")} />
    </label>
  );
}

function Traces(p: ListProps) {
  const now = useNow();
  const range = rangeIn(p.params);
  const f = { service: p.params.get("service") ?? "", errors_only: p.params.get("errors") === "1", query: p.params.get("q") ?? "", page_size: PAGE };
  const key = JSON.stringify({ ...f, range });
  const at = () => ({ ...f, since: sinceOf(range, Date.now()) });
  const r = useLoad((s) => findTraces(at(), s), `debug:traces:${key}`, EVERY);
  const m = useMore<TraceSummary>(
    key,
    r.data?.traces,
    r.data?.next_page_token ?? "",
    (token) => findTraces({ ...at(), page_token: token }).then((x) => ({ rows: x.traces, next: x.next_page_token })),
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
          <Failed error={r.error} detail={r.detail} retry={r.reload} />
        ) : !r.data ? (
          <Note>Loading…</Note>
        ) : !m.rows.length ? (
          <Note>{f.service || f.query || f.errors_only || range ? "No trace matches." : "No traces yet."}</Note>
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
  const range = rangeIn(p.params);
  const f = { service: p.params.get("service") ?? "", min_severity: level === "all" ? "" : level, query: p.params.get("q") ?? "", page_size: PAGE };
  const key = JSON.stringify({ ...f, range });
  const at = () => ({ ...f, since: sinceOf(range, Date.now()) });
  const r = useLoad((s) => listLogs(at(), s), `debug:logs:${key}`, EVERY);
  const m = useMore<LogRecord>(
    key,
    r.data?.logs,
    r.data?.next_page_token ?? "",
    (token) => listLogs({ ...at(), page_token: token }).then((x) => ({ rows: x.logs, next: x.next_page_token })),
    (l) => `${l.time}|${l.span_id}|${l.body}`,
  );
  return (
    <>
      <Filters {...p} placeholder="Find text in a log line">
        <Seg label="Lowest level" value={level} options={LEVELS} onChange={(v) => p.set({ severity: v === "all" ? null : v })} />
      </Filters>
      <section className={cn(CARD, "overflow-x-auto")}>
        {r.error && !r.data ? (
          <Failed error={r.error} detail={r.detail} retry={r.reload} />
        ) : !r.data ? (
          <Note>Loading…</Note>
        ) : !m.rows.length ? (
          <Note>{f.service || f.query || f.min_severity || range ? "No log line matches." : "No logs yet."}</Note>
        ) : (
          <LogTable logs={m.rows} />
        )}
        <MoreFooter m={m} size={PAGE} />
      </section>
    </>
  );
}

/** Log lines in the Logs tab: when, how bad, which service, the message, the line that wrote it and its trace. */
function LogTable({ logs }: { logs: LogRecord[] }) {
  const now = useNow();
  return (
    <table className={TABLE}>
      <thead>
        <tr className={HEAD}>
          <th>Time</th>
          <th>Level</th>
          <th>Service</th>
          <th>Message</th>
          <th>Code</th>
          <th>Trace</th>
        </tr>
      </thead>
      <tbody>
        {logs.map((l, i) => (
          <tr key={`${l.time}|${l.span_id}|${i}`} className="border-b last:border-b-0 [&>td]:px-3 [&>td]:py-2 [&>td]:align-top [&>td:first-child]:pl-4">
            <td className="font-mono text-[12px]">
              <When ts={l.time} now={now} clock />
            </td>
            <td>
              <Pill tone={severityTone(l.severity)}>{l.severity || "—"}</Pill>
            </td>
            <td className="whitespace-nowrap">{l.service}</td>
            <td className="max-w-[520px] font-mono text-[12px] break-words whitespace-pre-wrap">{l.body}</td>
            <td>
              <CodeLink code={l.code} />
            </td>
            <td className="font-mono text-[12px]">
              {l.trace_id ? (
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

/** The Probes tab's state filter: what needs a person first. */
const PROBE_VIEWS: [string, string][] = [
  ["", "All"],
  ["pending", "Waiting"],
  ["live", "Live"],
  ["done", "Done"],
  ["expired", "Expired"],
];

/** Probes: lines of a running build asked to record their values the first few times they run. A probe does
 *  nothing until a person approves it here; the service's probe package picks it up on its next poll. A row opens
 *  the values each hit recorded. */
function Probes(p: ListProps) {
  const now = useNow();
  const raw = p.params.get("state") ?? "";
  const state = PROBE_VIEWS.some(([v]) => v === raw) ? raw : "";
  const f = { service: p.params.get("service") ?? "", state, page_size: PAGE };
  const key = JSON.stringify(f);
  const r = useLoad((s) => listProbes(f, s), `debug:probes:${key}`, LIVE_EVERY);
  const m = useMore<Probe>(
    key,
    r.data?.probes,
    r.data?.next_page_token ?? "",
    (token) => listProbes({ ...f, page_token: token }).then((x) => ({ rows: x.probes, next: x.next_page_token })),
    (x) => x.id,
  );
  const open = p.params.get("probe") ?? "";
  const all = useMemo(() => probeOrder(m.rows), [m.rows]);
  // The box filters all the probes the list holds, before they are windowed. The browser's find in page sees only the
  // drawn rows; this is the way to search every one.
  const [typed, setTyped] = useState("");
  const rows = useMemo(() => probesMatching(all, typed), [all, typed]);
  const L = PROBE_LIMITS;
  return (
    <>
      <Filters {...p}>
        <Seg label="Which probes" value={state} options={PROBE_VIEWS} onChange={(v) => p.set({ state: v || null, probe: null })} />
        <FilterBox value={typed} set={setTyped} label="Filter probes" placeholder="Filter probes by file, service, state or message" count={typed.trim() ? `${rows.length} of ${all.length}` : ""} />
      </Filters>
      <p className="text-muted-foreground max-w-[860px] text-[12.5px] leading-relaxed">
        A probe records a line&apos;s values the first {L.hits} times it runs in a running build, without pausing it. It does nothing
        until a person approves it, ends after {L.minutes} minutes, and a build takes {L.perBuild} at a time. ahto&apos;s Go probe
        package sends values named like a secret as <span className="font-mono">[redacted]</span>, before they leave the service.
      </p>
      {/* relative: the table's sr-only header is placed in this card, not on the page */}
      <section className={cn(CARD, "relative overflow-x-auto")}>
        {r.error && !r.data ? (
          <Failed error={r.error} detail={r.detail} retry={r.reload} />
        ) : !r.data ? (
          <Note>Loading…</Note>
        ) : !all.length ? (
          <Note>
            {f.service || f.state ? (
              "No probe matches."
            ) : (
              <>
                No probes yet. Open a file in Code, pick a line and choose <span className="text-foreground">Add probe</span>.
                <br />A service takes probes when it links ahto&apos;s Go probe package.
              </>
            )}
          </Note>
        ) : !rows.length ? (
          <Note>No probe has &ldquo;{typed.trim()}&rdquo; in its row. Escape clears the box.</Note>
        ) : (
          <ProbeTable rows={rows} open={open} now={now} pick={(id) => p.set({ probe: id })} reload={r.reload} />
        )}
        <MoreFooter m={m} size={PAGE} />
      </section>
    </>
  );
}

/** The box over a windowed table: it narrows the rows to those with the text in them (the table's whole list, before it
 *  is windowed), says how many are left in a live region, and Escape clears it. The browser's find in page sees only the
 *  drawn rows; this is the way to search every one. */
function FilterBox({ value, set, label, placeholder, count, className }: { value: string; set: (v: string) => void; label: string; placeholder: string; count: string; className?: string }) {
  return (
    <label className={cn("relative min-w-56 flex-1", className)}>
      <Search className="text-muted-foreground pointer-events-none absolute top-1/2 left-3 size-3.5 -translate-y-1/2" />
      <input
        value={value}
        onChange={(e) => set(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === "Escape" && value) {
            e.preventDefault();
            set("");
          }
        }}
        placeholder={placeholder}
        aria-label={label}
        spellCheck={false}
        className={cn(FIELD_LG, "pl-8")}
      />
      <span aria-live="polite" className="text-muted-foreground absolute top-1/2 right-3 -translate-y-1/2 text-[12px] tabular-nums">
        {count}
      </span>
    </label>
  );
}

/** The rows a windowed table leaves out, as one blank row of their height. */
function Gap({ rows, px, cols }: { rows: number; px: number; cols: number }) {
  return rows > 0 ? (
    <tr aria-hidden="true" style={{ height: rows * px }}>
      <td colSpan={cols} className="p-0" />
    </tr>
  ) : null;
}

/** A hit row is one line of 12.5 px text and its padding, until a drawn row is measured. */
const HIT_ROW_PX = 37;

/** Rows measured as this tall (px) until a drawn row is measured: the probe row's two lines of 12.5 px text and its padding. */
const PROBE_ROW_PX = 53;

/** The probe rows. A list of more than FLAT rows is drawn as a window of them (row-window.ts): the rows on the screen,
 *  OVER each side, the lit row and the open one, with spacers between. Up, Down, Page Up, Page Down, Home and End move
 *  the lit row through all of them (one tab stop, the lit row's: a roving tabindex), Enter and Space open it. The
 *  browser's find in page sees only the drawn rows; the list's filters narrow it. */
export function ProbeTable({ rows, open, now, pick, reload }: { rows: Probe[]; open: string; now: number; pick: (id: string | null) => void; reload: () => void }) {
  const L = PROBE_LIMITS;
  const n = rows.length;
  const shownAt = rows.findIndex((x) => x.id === open);
  const { body, windowed, px, lit, setActive, runs, keys } = useRowList({
    n,
    row: PROBE_ROW_PX,
    shownAt,
    above: (first, tb) => (shownAt >= 0 && shownAt + 1 < first ? (tb?.querySelector<HTMLElement>("[data-detail]")?.offsetHeight ?? 0) : 0),
  });
  const spacer = (key: string, skipped: number) => <Gap key={key} rows={skipped} px={px} cols={7} />;
  let end = 0;
  return (
    <table className={TABLE} aria-rowcount={ariaRowCount(n)}>
      <thead>
        <tr className={HEAD} aria-rowindex={windowed ? 1 : undefined}>
          <th>State</th>
          <th>Line</th>
          <th>Service</th>
          <th>Records</th>
          <th className="text-right">Hits</th>
          <th>Asked</th>
          <th className="text-right">
            <span className="sr-only">Actions</span>
          </th>
        </tr>
      </thead>
      <tbody ref={body}>
        {runs.flatMap(([a, z]) => {
          const gap = spacer(`gap${a}`, a - 1 - end);
          end = z;
          // One flat list, keyed by probe: a row that stays drawn keeps its element (and the focus) as the band moves.
          return [
            gap,
            ...rows.slice(a - 1, z).map((x, k) => {
                const i = a - 1 + k;
                const [label, tone] = probeStateText(x.state);
                const left = minutesLeft(x, now);
                const shown = open === x.id;
                return (
                  <Fragment key={x.id}>
                    <tr
                      className={cn(ROW, "focus-visible:bg-accent/70 focus-visible:ring-ring outline-none focus-visible:ring-2 focus-visible:ring-inset")}
                      data-i={i}
                      tabIndex={i === lit ? 0 : -1}
                      aria-selected={shown}
                      aria-expanded={shown}
                      aria-rowindex={ariaRowIndex(i, n)}
                      onClick={() => {
                        setActive(i);
                        pick(shown ? null : x.id);
                      }}
                      onKeyDown={(e) => keys(e, i, () => pick(shown ? null : x.id))}
                    >
                      <td>
                        <Pill tone={tone}>{label}</Pill>
                      </td>
                      <td onClick={(e) => e.stopPropagation()}>
                        <CodeLink code={x.code} file={x.file} line={x.line} />
                      </td>
                      <td className="whitespace-nowrap">
                        {x.service}
                        <div className="text-muted-foreground font-mono text-[11.5px]" title={x.version}>
                          {x.version ? shortRef(x.version) : "—"}
                        </div>
                      </td>
                      <td className="max-w-[300px]">
                        {x.kind === "logpoint" ? (
                          <>
                            A log line
                            <div className="text-muted-foreground truncate font-mono text-[12px]" title={x.message}>
                              {x.message}
                            </div>
                          </>
                        ) : x.kind === "record" ? (
                          "A recording of the call, step by step"
                        ) : (
                          "The values at the line"
                        )}
                      </td>
                      <td className="text-right whitespace-nowrap tabular-nums">
                        {x.hits} of {x.max_hits || L.hits}
                        {left !== null && x.state === "live" ? <div className="text-muted-foreground text-[11.5px]">{left} min left</div> : null}
                      </td>
                      <td className="whitespace-nowrap">
                        {personText(x.requested_by) || "—"}
                        <div className="text-muted-foreground text-[11.5px]">
                          <When ts={x.create_time} now={now} />
                          {x.approved_by ? ` · approved by ${personText(x.approved_by)}` : ""}
                        </div>
                      </td>
                      <td className="text-right">
                        <ProbeActions probe={x} done={reload} />
                      </td>
                    </tr>
                    {shown ? (
                      <tr data-detail className="bg-muted/30 border-b last:border-b-0">
                        <td colSpan={7} className="px-4 py-3">
                          <ProbeHits probe={x} />
                        </td>
                      </tr>
                    ) : null}
                  </Fragment>
                );
            }),
          ];
        })}
        {spacer("tail", n - end)}
      </tbody>
    </table>
  );
}

/** Approve (a waiting probe) and Remove (an open one). The gateway's answer, such as the build's limit, shows
 *  under the buttons. */
function ProbeActions({ probe, done }: { probe: Probe; done: () => void }) {
  const [busy, setBusy] = useState<"" | "approve" | "remove">("");
  const [error, setError] = useState("");
  if (!probeOpen(probe)) return null;
  const act = (what: "approve" | "remove") => (e: MouseEvent) => {
    e.stopPropagation();
    setBusy(what);
    setError("");
    (what === "approve" ? approveProbe(probe.id) : removeProbe(probe.id))
      .then(done, (err: unknown) => setError(err instanceof Error ? err.message : String(err)))
      .finally(() => setBusy(""));
  };
  return (
    <div className="flex flex-col items-end gap-1">
      <div className="flex gap-1.5">
        {probe.state === "pending" ? (
          <button type="button" className={BTN_PRI} disabled={!!busy} onClick={act("approve")} title="Turn it on: the service picks it up on its next poll">
            {busy === "approve" ? "Approving…" : "Approve"}
          </button>
        ) : null}
        <button type="button" className={BTN} disabled={!!busy} onClick={act("remove")} title="End it now: the service stops recording this line">
          {busy === "remove" ? "Removing…" : "Remove"}
        </button>
      </div>
      {error ? (
        <div role="alert" className="text-destructive max-w-[280px] text-right text-[12px] whitespace-normal">
          {error}
        </div>
      ) : null}
    </div>
  );
}

/** The file in the newest commit of the repository's default branch, named when the lake knows it. */
function OpenAtTip({ code }: { code: CodeRef }) {
  const repos = useRepos();
  const branch = repos.data?.find((r) => r.id === code.repository)?.defaultBranch;
  const ref = branch ? shortRef(branch) : "HEAD";
  return (
    <a href={codeHref({ ...code, commit: ref }) ?? undefined} className={TOOL} title="The newest commit of the default branch: the line may have moved since the build that ran">
      Open at {ref}
    </a>
  );
}

/** Asks for a record probe on this probe's line and opens it. It waits for a person to approve it, as every probe does. */
function RecordButton({ p }: { p: Probe }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const ask = () => {
    setBusy(true);
    setError("");
    createProbe({ service: p.service, version: p.version, file: p.file, line: p.line, kind: "record" })
      .then(
        (made) => {
          location.hash = probePageAt(made.id);
        },
        (err: unknown) => setError(err instanceof Error ? err.message : String(err)),
      )
      .finally(() => setBusy(false));
  };
  return (
    <>
      <button type="button" className={TOOL} disabled={busy} onClick={ask} title="Follow the function this line is in, step by step, the next time it runs">
        {busy ? "Asking…" : "Record this function"}
      </button>
      {error ? (
        <span role="alert" className="text-destructive text-[12px]">
          {error}
        </span>
      ) : null}
    </>
  );
}

/** What a probe recorded: one block per hit, with its time, its log line (a logpoint), its trace and its values. */
function ProbeHits({ probe }: { probe: Probe }) {
  const now = useNow();
  const r = useLoad((s) => listLogs({ probe_id: probe.id, page_size: PAGE }, s), `debug:probe-hits:${probe.id}:${probe.hits}`);
  if (r.error && !r.data) return <Failed error={r.error} detail={r.detail} retry={r.reload} />;
  if (!r.data) return <div className="text-muted-foreground text-[12.5px]">Loading the hits…</div>;
  const hits = r.data.logs;
  if (!hits.length) {
    return (
      <div className="text-muted-foreground text-[12.5px]">
        {probe.state === "pending"
          ? "No hits: the probe waits for a person to approve it."
          : probeOpen(probe)
            ? "No hits yet. A hit shows here when the line runs after the service picks the probe up."
            : "The line did not run while the probe was on."}
      </div>
    );
  }
  return (
    <ol className="grid gap-2.5">
      {hits.map((h, i) => {
        const vars = probeVars(h);
        return (
          <li key={`${h.time}|${i}`} className="bg-background rounded-md border px-3 py-2.5">
            <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1 text-[12px]">
              <a href={probePageAt(probe.id, hits.length - i)} className={cn(LINK, "font-medium")}>
                Hit {hits.length - i}
              </a>
              <span className="text-muted-foreground font-mono">
                <When ts={h.time} now={now} clock />
              </span>
              {h.trace_id ? (
                <a href={traceAt(h.trace_id, h.span_id || undefined)} className={cn(LINK, "font-mono")}>
                  trace {h.trace_id.slice(0, 8)}
                </a>
              ) : null}
            </div>
            {probe.kind === "logpoint" ? <div className="mt-1.5 font-mono text-[12px] break-words whitespace-pre-wrap">{h.body}</div> : null}
            {vars.length ? (
              <dl className="mt-2 grid grid-cols-[minmax(80px,max-content)_1fr] gap-x-4 gap-y-1 text-[12px]">
                {vars.map(([k, v]) => (
                  <div key={k} className="contents">
                    <dt className="text-muted-foreground font-mono">{k}</dt>
                    <dd className="min-w-0 font-mono break-all whitespace-pre-wrap">{v}</dd>
                  </div>
                ))}
              </dl>
            ) : probe.kind !== "logpoint" ? (
              <div className="text-muted-foreground mt-1.5 text-[12px]">The site sent no values.</div>
            ) : null}
          </li>
        );
      })}
    </ol>
  );
}

/** One probe by id. The API has no read by id (debug.proto has GET on the list only), so this pages through the
 *  list, newest first, until it meets the id: the store keeps few probes, so it is a page or two. */
async function findProbe(id: string, signal?: AbortSignal): Promise<{ probe: Probe | null }> {
  let token = "";
  for (let i = 0; i < 20; i++) {
    const r = await listProbes({ page_size: 500, ...(token ? { page_token: token } : {}) }, signal);
    const probe = r.probes.find((x) => x.id === id);
    if (probe) return { probe };
    if (!r.next_page_token) break;
    token = r.next_page_token;
  }
  return { probe: null };
}

/** A probe's page, as the canvas's Snapshot frame draws it: the hit's facts and the probe's on the left; the
 *  line at the build that ran with the hit's values on it, and every hit as a table, in the middle; the values as
 *  a tree in the inspector. `?hit=<n>` picks a hit, 1 being the first; the newest is picked when none is. */
function ProbeView({ id }: { id: string }) {
  const now = useNow();
  const [open, setOpen] = useState(true);
  const r = useLoad((s) => findProbe(id, s), `debug:probe:${id}`, open ? LIVE_EVERY : undefined);
  const p = r.data?.probe ?? null;
  useEffect(() => {
    if (p) setOpen(probeOpen(p));
  }, [p]);
  return (
    <div className="flex w-full min-w-0 flex-col gap-4 px-4 py-4">
      <Back href={debuggerAt("probes", p?.service ? { service: p.service } : {})} text={p?.service ? `Probes on ${p.service}` : "Probes"} />
      {r.error && !r.data ? (
        <Failed error={r.error} detail={r.detail} retry={r.reload} />
      ) : !r.data ? (
        <Note>Loading…</Note>
      ) : !p ? (
        <Note>The gateway has no probe with this id. It keeps ended probes for a while, then drops them.</Note>
      ) : p.kind === "record" ? (
        <RecordBody p={p} now={now} reload={r.reload} />
      ) : (
        <ProbeBody p={p} now={now} reload={r.reload} />
      )}
    </div>
  );
}

function ProbeBody({ p, now, reload }: { p: Probe; now: number; reload: () => void }) {
  const { params, set } = useHashQuery();
  const h = useLoad((s) => listLogs({ probe_id: p.id, page_size: 500 }, s), `debug:probe-hits:${p.id}:${p.hits}`);
  // The gateway answers newest first; hit 1 is the first time the line ran.
  const hits = useMemo(() => [...(h.data?.logs ?? [])].reverse(), [h.data]);
  const asked = Number(params.get("hit"));
  const n = Number.isInteger(asked) && asked >= 1 && asked <= hits.length ? asked : hits.length;
  const hit = n ? hits[n - 1] : undefined;
  const vars = hit ? probeVars(hit) : [];
  const [watches, saveWatches] = useWatches(p.id);
  const [label, tone] = probeStateText(p.state);
  const go = (k: number) => set({ hit: String(k) });
  const snapshot = p.kind !== "logpoint";
  const name = p.file.split("/").pop() || p.file;
  const code = p.code?.repository ? p.code : null;
  const browse = code ? codeHref(code) : "";
  const after = hit && !snapshot ? <span className="text-warning ml-6 font-sans text-[11.5px]">→ {hit.body}</span> : null;
  // How many hits kept the same values as this one: a line that always sees the same values says so at once.
  const same = useMemo(() => {
    if (!snapshot || !hit || hits.length < 2) return 0;
    const key = (l: LogRecord) => JSON.stringify(probeVars(l));
    const k = key(hit);
    return hits.filter((l) => key(l) === k).length;
  }, [hits, hit, snapshot]);
  return (
    <>
      <LeftPanel>
        <ProbeSide p={p} hit={hit} n={n} of={hits.length} vars={vars} now={now} />
      </LeftPanel>
      <header className="flex min-w-0 items-start justify-between gap-3">
        <div className="min-w-0">
          <h1 className="text-[15px] font-semibold tracking-[-0.01em]">
            {snapshot ? "Snapshot" : "Logpoint"} at {name}:{p.line}
          </h1>
          <p className="text-muted-foreground mt-1 flex flex-wrap items-center gap-x-1.5 gap-y-1 font-mono text-[11.5px]">
            <span>{p.service}</span>
            <span>·</span>
            <span>build {shortRef(p.version)}</span>
            <span>·</span>
            <span>{hits.length ? `hit ${n} of ${hits.length}` : h.data ? "no hits yet" : "reading the hits…"}</span>
            {hit ? (
              <>
                <span>·</span>
                <When ts={hit.time} now={now} clock />
              </>
            ) : null}
          </p>
        </div>
        <div className="flex shrink-0 flex-col items-end gap-2">
          <Pill tone={tone}>{label}</Pill>
          <ProbeActions probe={p} done={reload} />
        </div>
      </header>
      <div role="toolbar" aria-label="This probe" className="flex flex-wrap items-center gap-2">
        <span className="inline-flex">
          <button type="button" disabled={n <= 1} onClick={() => go(n - 1)} className={cn(TOOL, "rounded-r-none px-2")} aria-label="Earlier hit" title="Earlier hit">
            ‹
          </button>
          <button
            type="button"
            disabled={!hits.length || n >= hits.length}
            onClick={() => go(n + 1)}
            className={cn(TOOL, "-ml-px rounded-l-none px-2")}
            aria-label="Later hit"
            title="Later hit"
          >
            ›
          </button>
        </span>
        <RecordButton p={p} />
        {code ? <OpenAtTip code={code} /> : null}
        {browse ? (
          <a href={browse} onClick={blameOn} className={TOOL} title="Who last changed each line, at the build that ran">
            Blame
          </a>
        ) : null}
        <CopyButton text={typeof location === "undefined" ? "" : location.href} label="Copy link" className={COPY_SMALL} />
        {snapshot && vars.length ? <span className="text-muted-foreground ml-auto text-[11.5px]">values as they were at the hit</span> : null}
      </div>
      <div className="lg:hidden">
        <section className={CARD}>
          <ProbeSide p={p} hit={hit} n={n} of={hits.length} vars={vars} now={now} />
        </section>
      </div>
      {code ? (
        <Excerpt code={code} probe full after={after} vars={snapshot ? vars : undefined} />
      ) : (
        <section className={cn(CARD, "px-4 py-3.5 text-[13px] leading-[1.55]")}>
          <h2 className="font-semibold">The code for this build is not in the lake</h2>
          <p className="text-muted-foreground mt-1">
            The service runs build <span className="text-foreground font-mono">{p.version || "(none)"}</span>, and no repository in the lake has a commit by that
            name, so the lines around {p.file}:{p.line} can't be shown.
          </p>
        </section>
      )}
      <section className={cn(CARD, "min-w-0 overflow-hidden")}>
        <div className="flex flex-wrap items-baseline justify-between gap-2 border-b px-4 py-2.5">
          <h2 className="text-[13px] font-semibold">Hits</h2>
          <span className="text-muted-foreground font-mono text-[11px]">
            {same ? `same values in ${same} of ${hits.length} hits · ` : ""}
            {p.hits} of {p.max_hits || PROBE_LIMITS.hits} kept{probeOpen(p) ? " · reading every 5 s" : ""}
          </span>
        </div>
        {h.error && !h.data ? (
          <Failed error={h.error} detail={h.detail} retry={h.reload} />
        ) : !h.data ? (
          <Note>Loading…</Note>
        ) : !hits.length ? (
          <Note>
            {p.state === "pending"
              ? "No hits: the probe waits for a person to approve it."
              : probeOpen(p)
                ? "No hits yet. A hit shows here when the line runs after the service picks the probe up."
                : "The line did not run while the probe was on."}
          </Note>
        ) : (
          <HitTable hits={hits} n={n} snapshot={snapshot} watches={watches} now={now} go={go} />
        )}
      </section>
      {hit ? (
        <section className={cn(CARD, "overflow-hidden xl:hidden")}>
          <HitDetail p={p} hit={hit} n={n} vars={vars} snapshot={snapshot} watches={watches} saveWatches={saveWatches} now={now} />
        </section>
      ) : null}
      {hit ? (
        <RightPanel>
          <InspectorHead sentence title={`Hit ${n} · ${snapshot ? "values" : "log line"}`} />
          <HitDetail p={p} hit={hit} n={n} vars={vars} snapshot={snapshot} watches={watches} saveWatches={saveWatches} now={now} />
        </RightPanel>
      ) : null}
    </>
  );
}

/** A record probe: its recordings, one open, stepped through. A step is a site the recorded call ran, with the
 *  values in scope there; the controls move between the steps the way a debugger steps, over the recording. */
function RecordBody({ p, now, reload }: { p: Probe; now: number; reload: () => void }) {
  const { params, set } = useHashQuery();
  const h = useLoad((s) => listLogs({ probe_id: p.id, page_size: 500 }, s), `debug:probe-hits:${p.id}:${p.hits}`);
  const recs = useMemo(() => recordings(h.data?.logs ?? []), [h.data]);
  const [watches, saveWatches] = useWatches(p.id);
  const rec = recs.find((r) => r.id === params.get("rec")) ?? recs[0];
  const steps = rec?.steps ?? [];
  const found = steps.findIndex((s) => String(s.step) === params.get("step"));
  const i = found >= 0 ? found : 0;
  const cur: RecordStep | undefined = steps[i];
  const vars = cur ? probeVars(cur.log) : [];
  const b = cur ? stepBefore(steps, i) : null;
  const before = b === null ? null : steps[b];
  const changed = cur && before ? varChanges({ fn: before.fn, vars: probeVars(before.log) }, { fn: cur.fn, vars }) : new Set<string>();
  const moves = stepMoves(steps, i);
  const [label, tone] = probeStateText(p.state);
  const go = (j: number | null) => {
    if (rec && j !== null && steps[j]) set({ rec: rec.id, step: String(steps[j].step) });
  };
  const name = p.file.split("/").pop() || p.file;
  const code = cur?.log.code?.repository ? cur.log.code : null;
  const browse = code ? codeHref(code) : "";
  const last = steps.length ? steps[steps.length - 1].step : 0;
  const controls: [string, number | null, string][] = [
    ["Restart", moves.restart, "Back to step 1, where the call started"],
    ["← Back", moves.back, "The step before this one"],
    ["Step over", moves.over, "The next step in this function or a caller: the calls this step makes are run through"],
    ["Step into", moves.into, "The next step, inside a call this step makes when it makes one"],
    ["Step out", moves.out, "The next step after this function returns, in the function that called it"],
  ];
  const pick = (id: string) => set({ rec: id, step: null });
  const side =
    rec && cur ? <RecordSide p={p} recs={recs} rec={rec} pick={pick} now={now} /> : <ProbeSide p={p} hit={undefined} n={0} of={0} vars={[]} now={now} />;
  return (
    <>
      <LeftPanel>{side}</LeftPanel>
      <header className="flex min-w-0 items-start justify-between gap-3">
        <div className="min-w-0">
          <h1 className="text-[15px] font-semibold tracking-[-0.01em]">
            Recording at {name}:{p.line}
          </h1>
          <p className="text-muted-foreground mt-1 flex flex-wrap items-center gap-x-1.5 gap-y-1 font-mono text-[11.5px]">
            <span>{p.service}</span>
            <span>·</span>
            <span>build {shortRef(p.version)}</span>
            <span>·</span>
            <span>
              {rec ? `call ${recs.length - recs.indexOf(rec)} of ${recs.length}` : h.data ? "no recordings yet" : "reading the recordings…"}
            </span>
            {cur ? (
              <>
                <span>·</span>
                <When ts={cur.log.time} now={now} clock />
              </>
            ) : null}
          </p>
        </div>
        <div className="flex shrink-0 flex-col items-end gap-2">
          <Pill tone={tone}>{label}</Pill>
          <ProbeActions probe={p} done={reload} />
        </div>
      </header>
      {cur ? (
        <div className="flex flex-wrap items-center gap-2" role="toolbar" aria-label="Step through the recording">
          <span className="inline-flex">
            {controls.map(([text, j, title], k) => (
              <button
                key={text}
                type="button"
                disabled={j === null}
                onClick={() => go(j)}
                title={title}
                className={cn(
                  TOOL,
                  k > 0 && "-ml-px",
                  k > 0 && "rounded-l-none",
                  k < controls.length - 1 && "rounded-r-none",
                  "whitespace-nowrap",
                  text === "Step over" && "bg-foreground text-background border-foreground hover:bg-foreground/90 relative font-medium",
                )}
              >
                {text.startsWith("Step ") ? (
                  <span>
                    <span className="max-sm:hidden">Step </span>
                    {text.slice(5)}
                  </span>
                ) : (
                  text
                )}
              </button>
            ))}
          </span>
          <button type="button" disabled={moves.again === null} onClick={() => go(moves.again)} title="The next step on this same line" className={TOOL}>
            Run to line {cur.line}
          </button>
          {code ? <OpenAtTip code={code} /> : null}
          {browse ? (
            <a href={browse} onClick={blameOn} className={TOOL} title="Who last changed each line, at the build that ran">
              Blame
            </a>
          ) : null}
          <CopyButton text={typeof location === "undefined" ? "" : location.href} label="Copy link" className={COPY_SMALL} />
          <span className="text-muted-foreground ml-auto font-mono text-[11.5px] tabular-nums">
            step {cur.step} of {last}
          </span>
        </div>
      ) : null}
      {cur ? (
        code ? (
          <Excerpt code={code} probe full vars={vars} focus={`${rec.id}:${cur.step}`} />
        ) : (
          <section className={cn(CARD, "px-4 py-3.5 text-[13px] leading-[1.55]")}>
            <h2 className="font-semibold">The code for this build is not in the lake</h2>
            <p className="text-muted-foreground mt-1">
              The service runs build <span className="text-foreground font-mono">{p.version || "(none)"}</span>, and no repository in the lake has a commit by that
              name, so the lines around {placeText(cur.path, cur.line)} can't be shown.
            </p>
          </section>
        )
      ) : null}
      <section className={cn(CARD, "min-w-0 overflow-hidden", rec && "lg:sticky lg:bottom-2 lg:z-10 lg:shadow-lg")}>
        <div className="flex flex-wrap items-baseline justify-between gap-2 border-b px-4 py-2.5">
          <h2 className="text-[13px] font-semibold">{rec ? `Steps in call ${recs.length - recs.indexOf(rec)}` : "Steps"}</h2>
          <span className="text-muted-foreground font-mono text-[11px]">
            {rec ? `${plural(steps.length, "step")} · ` : ""}
            {p.hits} of {p.max_hits || RECORD_LIMITS.hits} kept over all calls · at most {RECORD_LIMITS.steps} a call
            {probeOpen(p) ? " · reading every 5 s" : ""}
          </span>
        </div>
        {h.error && !h.data ? (
          <Failed error={h.error} detail={h.detail} retry={h.reload} />
        ) : !h.data ? (
          <Note>Loading…</Note>
        ) : !rec ? (
          <Note>
            {p.state === "pending"
              ? "No recordings: the probe waits for a person to approve it."
              : probeOpen(p)
                ? "No recordings yet. One starts when the line runs after the service picks the probe up."
                : "The line did not run while the probe was on."}
          </Note>
        ) : (
          <StepStrip rec={rec} i={i} go={go} />
        )}
      </section>
      {rec ? (
        <details className={cn(CARD, "min-w-0 overflow-hidden")}>
          <summary className="text-muted-foreground hover:text-foreground cursor-pointer px-4 py-2.5 text-[12.5px]">All steps as a table, with the watches</summary>
          <div className="border-t">
            <StepTable rec={rec} i={i} watches={watches} go={go} />
          </div>
        </details>
      ) : null}
      {cur && rec ? (
        <section className={cn(CARD, "overflow-hidden xl:hidden")}>
          <StepDetail p={p} rec={rec} cur={cur} i={i} before={before} vars={vars} changed={changed} watches={watches} saveWatches={saveWatches} now={now} />
        </section>
      ) : null}
      <div className="lg:hidden">
        <section className={CARD}>{side}</section>
      </div>
      {cur && rec ? (
        <RightPanel>
          <InspectorHead sentence title={`Step ${cur.step} · values`} />
          <StepDetail p={p} rec={rec} cur={cur} i={i} before={before} vars={vars} changed={changed} watches={watches} saveWatches={saveWatches} now={now} />
        </RightPanel>
      ) : null}
    </>
  );
}

/** The time a step ran after the recording's first, to the microsecond the agent sent; "" when unreadable. */
function stepAfter(rec: Recording, s: RecordStep): string {
  const d = usOf(s.log.time) - usOf(rec.steps[0].log.time);
  return Number.isFinite(d) && d >= 0 ? `+${usText(d)}` : "";
}

/** A recording's steps in order, each indented by how deep it ran below the recorded call; a row opens it.
 *  A watch's column shows it across the steps. */
function StepTable({ rec, i, watches, go }: { rec: Recording; i: number; watches: string[]; go: (j: number) => void }) {
  const shown = watches.slice(0, 3);
  return (
    <div className="overflow-x-auto">
      <table className="w-full text-left text-[12.5px]">
        <thead>
          <tr className={HEAD}>
            <th>#</th>
            <th>Function</th>
            <th>Line</th>
            <th>After</th>
            {shown.map((e) => (
              <th key={`w:${e}`} className="max-w-[200px] truncate font-mono normal-case tracking-normal" title={`Watch: ${e}`}>
                {e}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rec.steps.map((s, j) => {
            const vars = probeVars(s.log);
            return (
              <tr key={s.step} className={ROW} aria-selected={j === i} onClick={() => go(j)}>
                <td className="font-mono tabular-nums">{s.step}</td>
                <td className="max-w-[320px] truncate font-mono" title={s.fn} style={{ paddingLeft: `${12 + Math.min(s.depth, 8) * 14}px` }}>
                  {s.depth ? <span className="text-muted-foreground">↳ </span> : null}
                  {funcText(s.fn) || "—"}
                </td>
                <td className="font-mono whitespace-nowrap">{placeText(s.path, s.line)}</td>
                <td className="text-muted-foreground font-mono whitespace-nowrap tabular-nums">{stepAfter(rec, s) || "—"}</td>
                {shown.map((e) => {
                  const r = watchValue(e, vars);
                  return (
                    <td key={`w:${e}`} className="max-w-[200px] truncate font-mono" title={r.text}>
                      <WatchAnswer r={r} />
                    </td>
                  );
                })}
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}

/** A recording's steps as a strip, in order: each shows its line, a dot that is filled when a value changed since the
 *  step before in the same function, and the first such value. A click opens the step. */
function StepStrip({ rec, i, go }: { rec: Recording; i: number; go: (j: number) => void }) {
  const marks = useMemo(
    () =>
      rec.steps.map((s, j) => {
        const b = stepBefore(rec.steps, j);
        if (b === null) return null;
        const vars = probeVars(s.log);
        const ch = varChanges({ fn: rec.steps[b].fn, vars: probeVars(rec.steps[b].log) }, { fn: s.fn, vars });
        return vars.find(([k]) => ch.has(k)) ?? null;
      }),
    [rec],
  );
  const box = useKeepInView('[aria-current="step"]', "x", `${rec.id}:${i}`);
  return (
    <div ref={box} className="relative overflow-x-auto px-2 py-2">
      <ol className="flex min-w-max gap-0.5" aria-label="Steps">
        {rec.steps.map((s, j) => {
          const m = marks[j];
          const here = j === i;
          return (
            <li key={s.step}>
              <button
                type="button"
                onClick={() => go(j)}
                aria-current={here ? "step" : undefined}
                title={`Step ${s.step}: ${funcText(s.fn) || "—"} at ${placeText(s.path, s.line)}${s.depth ? `, ${s.depth} below the recorded call` : ""}${m ? `; ${m[0]} changed` : ""}`}
                className={cn(
                  "flex w-[68px] flex-col items-center gap-1 rounded-md px-1 py-1.5 font-mono text-[11px]",
                  here ? "bg-warning/10 shadow-[inset_0_0_0_1px_var(--color-warning)]" : "hover:bg-accent/60",
                )}
              >
                <span className={cn("tabular-nums", here ? "font-semibold" : "text-muted-foreground")}>{s.line}</span>
                <span aria-hidden className={cn("size-2.5 rounded-full border-2", m ? "bg-warning border-warning" : "border-muted-foreground/70")} />
                <span className="text-muted-foreground max-w-full truncate">{m ? m[0] : s.depth ? `↳ ${s.depth}` : "\u00a0"}</span>
                <span className="max-w-full truncate">{m ? valueShort(m[1], 10) : "\u00a0"}</span>
              </button>
            </li>
          );
        })}
      </ol>
    </div>
  );
}

/** The left panel of a recording: the calls the probe recorded (oldest is call 1), the callers when the open one
 *  started, then the probe's facts. */
function RecordSide({ p, recs, rec, pick, now }: { p: Probe; recs: Recording[]; rec: Recording; pick: (id: string) => void; now: number }) {
  const first = rec.steps[0];
  const g = first.step === 1 ? hitGoroutine(first.log) : 0;
  return (
    <>
      <Sec title="Calls" aside={<span className="tabular-nums">{recs.length}</span>}>
        <ul className="grid grid-cols-[minmax(0,1fr)] gap-1">
          {recs.map((r, k) => {
            const s0 = r.steps[0];
            const full = r.steps.length >= RECORD_LIMITS.steps;
            return (
              <li key={r.id}>
                <button
                  type="button"
                  onClick={() => pick(r.id)}
                  aria-current={r.id === rec.id ? "true" : undefined}
                  title={`Recording ${r.id}`}
                  className={cn(
                    SIDE_ROW,
                    "w-full flex-col items-stretch gap-0.5 border text-left",
                    r.id === rec.id ? "border-warning bg-warning/10 aria-[current=true]:bg-warning/10" : "border-border",
                  )}
                >
                  <span className="text-[12.5px] font-medium">Call {recs.length - k}</span>
                  <span className="text-muted-foreground flex min-w-0 items-center gap-1.5 font-mono text-[11px]">
                    <When ts={s0.log.time} now={now} clock />
                    <span>·</span>
                    <span className="shrink-0">{plural(r.steps.length, "step")}</span>
                    {full ? <span className="shrink-0">(the most kept)</span> : null}
                  </span>
                </button>
              </li>
            );
          })}
        </ul>
      </Sec>
      <Sec title="Frames at step 1" aside={g ? `goroutine ${g}` : null}>
        {first.step !== 1 ? (
          <p className="text-muted-foreground text-[12.5px]">The first step of this call was not kept, so its callers are not known.</p>
        ) : rec.frames.length ? (
          <CallStack frames={rec.frames} code={p.code} />
        ) : (
          <p className="text-muted-foreground text-[12.5px]">The agent sent no callers for this call.</p>
        )}
      </Sec>
      <ProbeSide p={p} hit={undefined} n={0} of={0} vars={[]} now={now} />
    </>
  );
}

/** The open step: its values as a tree, the ones changed since the step before in the same function marked, its
 *  watches, then the request it ran in. */
function StepDetail({
  p,
  rec,
  cur,
  i,
  before,
  vars,
  changed,
  watches,
  saveWatches,
  now,
}: {
  p: Probe;
  rec: Recording;
  cur: RecordStep;
  i: number;
  before: RecordStep | null;
  vars: [string, string][];
  changed: Set<string>;
  watches: string[];
  saveWatches: (next: string[]) => void;
  now: number;
}) {
  const all = JSON.stringify(Object.fromEntries(vars.map(([k, v]) => [k, valueTree(v)])), null, 2);
  const mark = <span className="text-warning shrink-0 font-sans text-[10.5px] font-medium tracking-[0.02em] uppercase">changed</span>;
  const m = hitMarks(vars);
  const after = stepAfter(rec, cur);
  const rows: [string, ReactNode][] = [
    ["Function", funcText(cur.fn) || "—"],
    ["Line", placeText(cur.path, cur.line)],
    ["Depth", cur.depth ? `${cur.depth} below the recorded call` : "the recorded call"],
    ["Time", <When key="t" ts={cur.log.time} now={now} clock />],
    ...(i > 0 && after ? ([["After step 1", after]] as [string, ReactNode][]) : []),
    ...(m.masked ? ([["Masked", `${plural(m.masked, "value")} kept back as secret`]] as [string, ReactNode][]) : []),
    ...(m.cut ? ([["Cut", `${plural(m.cut, "value")} past the 16 KB budget`]] as [string, ReactNode][]) : []),
  ];
  return (
    <>
      <Sec title="Variables" aside={vars.length ? <CopyButton text={all} label="Copy as JSON" className={COPY_SMALL} /> : null}>
        {vars.length ? (
          <>
            <ul className="font-mono text-[12px] leading-[1.7]">
              {vars.map(([k, v]) => (
                <ValueRow key={k} name={k} v={valueTree(v)} depth={0} mark={changed.has(k) ? mark : undefined} />
              ))}
            </ul>
            <p className="text-muted-foreground mt-2 text-[11.5px]">
              {before
                ? changed.size
                  ? `${plural(changed.size, "value")} new or changed since step ${before.step}, the step before in ${funcText(cur.fn) || "this function"}.`
                  : `Nothing changed since step ${before.step}, the step before in ${funcText(cur.fn) || "this function"}.`
                : cur.depth || cur.step > 1
                  ? "The first step in this call of the function, so nothing to compare with."
                  : "The values when the recorded call reached this line."}
            </p>
          </>
        ) : (
          <p className="text-muted-foreground text-[12.5px]">Step {cur.step} sent no values.</p>
        )}
      </Sec>
      <Watches vars={vars} watches={watches} save={saveWatches} />
      <Sec title="This step">
        <Facts rows={rows} wrap />
      </Sec>
      <RequestSec hit={cur.log} what="step" />
      <ChangedSince service={p.service} version={p.version} code={p.code} now={now} />
    </>
  );
}

const TOOL =
  "border-input bg-background hover:bg-accent inline-flex h-7 items-center rounded-md border px-2.5 text-[12px] disabled:pointer-events-none disabled:opacity-50";

/** Values beside a line of code, as the canvas writes them after it: the first few, short. */
function OnLine({ vars, max = 4, width = 32 }: { vars: [string, string][]; max?: number; width?: number }) {
  const shown = vars.slice(0, max);
  return (
    <span className="text-warning ml-6 font-sans text-[11.5px] italic">
      {shown.map(([k, v]) => `${k} = ${valueShort(v, width)}`).join("   ")}
      {vars.length > shown.length ? `   +${vars.length - shown.length} more` : ""}
    </span>
  );
}

/** A hit's callers as the agent named them, innermost first: the function, then its file and line. A frame in the
 *  probe's own file links to that line at the build that ran; the agent sends base names only, so the others
 *  can't be placed in the lake. */
function CallStack({ frames, code }: { frames: { fn: string; place: string }[]; code: CodeRef | null | undefined }) {
  const base = code?.repository ? code.path.split("/").pop() : "";
  return (
    <ol className="font-mono text-[12px] leading-[1.6]">
      {frames.map((f, k) => {
        const m = /^(.+):(\d+)$/.exec(f.place);
        const href = code && base && m && m[1] === base ? codeHref({ ...code, line: Number(m[2]) }) : null;
        return (
          <li key={k} className="flex min-w-0 items-baseline justify-between gap-2">
            <span className={cn("min-w-0 truncate", k === 0 && "font-semibold")} title={f.fn}>
              {funcText(f.fn)}
            </span>
            {href ? (
              <a href={href} className={cn(LINK, "shrink-0")}>
                {f.place}
              </a>
            ) : (
              <span className="text-muted-foreground shrink-0">{f.place}</span>
            )}
          </li>
        );
      })}
    </ol>
  );
}

/** The left panel: the open hit (its goroutine, build and values), the callers it ran under, then the probe. */
function ProbeSide({ p, hit, n, of, vars, now }: { p: Probe; hit: LogRecord | undefined; n: number; of: number; vars: [string, string][]; now: number }) {
  const m = hitMarks(vars);
  const left = minutesLeft(p, now);
  const g = hit ? hitGoroutine(hit) : 0;
  const frames = hit ? hitFrames(hit) : [];
  const rows: [string, ReactNode][] = hit
    ? [
        ["Goroutine", g ? String(g) : "not sent"],
        ["Build", shortRef(p.version)],
        ...(p.kind === "logpoint" ? [] : ([["Values", vars.length ? plural(vars.length, "value") : "none"]] as [string, ReactNode][])),
        ...(m.masked ? ([["Masked", `${plural(m.masked, "value")} kept back as secret`]] as [string, ReactNode][]) : []),
        ...(m.cut ? ([["Cut", `${plural(m.cut, "value")} past the 16 KB budget`]] as [string, ReactNode][]) : []),
      ]
    : [];
  return (
    <>
      {hit ? (
        <>
          <Sec title={`Hit ${n} of ${of}`} aside={<When ts={hit.time} now={now} clock />}>
            <Facts rows={rows} wrap />
          </Sec>
          <Sec title="Frames" aside={frames.length ? <span className="tabular-nums">{frames.length}</span> : null}>
            {frames.length ? (
              <CallStack frames={frames} code={p.code} />
            ) : (
              <p className="text-muted-foreground text-[12.5px]">The agent sent no callers for this hit.</p>
            )}
          </Sec>
        </>
      ) : null}
      <Sec title="Probe">
        <Facts
          wrap
          rows={[
            ["Kind", probeKind(p.kind)],
            ["Line", `${p.file}:${p.line}`],
            ["State", probeStateText(p.state)[0]],
            p.kind === "record" ? ["Steps", `${p.hits} of ${p.max_hits || RECORD_LIMITS.hits}`] : ["Hits", `${p.hits} of ${p.max_hits || PROBE_LIMITS.hits}`],
            ["Asked by", personText(p.requested_by) || "—"],
            ...(p.approved_by ? ([["Approved by", personText(p.approved_by)]] as [string, ReactNode][]) : []),
            p.end_time
              ? ["Ended", <When key="e" ts={p.end_time} now={now} />]
              : left !== null
                ? ["Ends", `in ${left} min`]
                : ["Asked", <When key="c" ts={p.create_time} now={now} />],
          ]}
        />
      </Sec>
    </>
  );
}

/** Every hit, oldest first, with the first values and the first watches (a snapshot) or the log line (a logpoint);
 *  a row picks it. A watch's column shows it across the hits. More than FLAT hits are drawn as a window of rows, like
 *  the probe list (row-window.ts): Up, Down, Page Up, Page Down, Home and End move the lit row (one tab stop), Enter
 *  and Space pick it, and the box over the table searches every hit. */
function HitTable({ hits, n, snapshot, watches, now, go }: { hits: LogRecord[]; n: number; snapshot: boolean; watches: string[]; now: number; go: (n: number) => void }) {
  const cols = useMemo(() => {
    const seen: string[] = [];
    for (const h of hits) for (const [k] of probeVars(h)) if (!seen.includes(k)) seen.push(k);
    return seen.slice(0, 3);
  }, [hits]);
  const shown = snapshot ? watches.slice(0, 3) : [];
  // Each hit's watch answers, worked out once: the cells show them and the box matches them.
  const answers = useMemo(() => hits.map((h) => shown.map((e) => watchValue(e, probeVars(h)))), [hits, shown.join("\n")]); // eslint-disable-line react-hooks/exhaustive-deps
  const [typed, setTyped] = useState("");
  const rows = useMemo(
    () => hitsMatching(hits, typed, (h, i) => hitText(h, i, snapshot, cols, shown.map((e, k) => [e, answers[i][k].text]))),
    [hits, typed, snapshot, cols, answers], // eslint-disable-line react-hooks/exhaustive-deps
  );
  const m = rows.length;
  const { body, windowed, px, lit, setActive, runs, keys } = useRowList({ n: m, row: HIT_ROW_PX, shownAt: rows.findIndex((r) => r.i + 1 === n) });
  const span = 3 + (snapshot ? cols.length : 1) + shown.length;
  let end = 0;
  return (
    <>
      {hits.length > 1 ? (
        <div className="flex border-b px-4 py-2">
          <FilterBox value={typed} set={setTyped} label="Filter hits" placeholder="Filter hits by number, time, trace or value" count={typed.trim() ? `${m} of ${hits.length}` : ""} />
        </div>
      ) : null}
      {!m ? (
        <Note>No hit has &ldquo;{typed.trim()}&rdquo; in its row. Escape clears the box.</Note>
      ) : (
        <div className="overflow-x-auto">
          <table className="w-full text-left text-[12.5px]" aria-rowcount={ariaRowCount(m)}>
            <thead>
              <tr className={HEAD} aria-rowindex={windowed ? 1 : undefined}>
                <th>#</th>
                <th>Time</th>
                <th>Trace</th>
                {snapshot ? cols.map((k) => <th key={k} className="normal-case tracking-normal">{k}</th>) : <th>Log line</th>}
                {shown.map((e) => (
                  <th key={`w:${e}`} className="max-w-[200px] truncate font-mono normal-case tracking-normal" title={`Watch: ${e}`}>
                    {e}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody ref={body}>
              {runs.flatMap(([a, z]) => {
                const gap = <Gap key={`gap${a}`} rows={a - 1 - end} px={px} cols={span} />;
                end = z;
                return [
                  gap,
                  ...rows.slice(a - 1, z).map(({ h, i: at }, k) => {
                    const i = a - 1 + k;
                    const vars = new Map(probeVars(h));
                    return (
                      <tr
                        key={`${h.time}|${at}`}
                        className={cn(ROW, windowed && "focus-visible:bg-accent/70 focus-visible:ring-ring outline-none focus-visible:ring-2 focus-visible:ring-inset")}
                        data-i={i}
                        tabIndex={windowed ? (i === lit ? 0 : -1) : undefined}
                        aria-selected={at + 1 === n}
                        aria-rowindex={ariaRowIndex(i, m)}
                        onClick={() => {
                          setActive(i);
                          go(at + 1);
                        }}
                        onKeyDown={windowed ? (e) => keys(e, i, () => go(at + 1)) : undefined}
                      >
                        <td className="font-mono tabular-nums">{at + 1}</td>
                        <td className="font-mono whitespace-nowrap">
                          <When ts={h.time} now={now} clock />
                        </td>
                        <td onClick={(e) => e.stopPropagation()}>
                          {h.trace_id ? (
                            <a href={traceAt(h.trace_id, h.span_id || undefined)} className={cn(LINK, "font-mono")}>
                              {h.trace_id.slice(0, 8)}
                            </a>
                          ) : (
                            <span className="text-muted-foreground">—</span>
                          )}
                        </td>
                        {snapshot ? (
                          cols.map((c) => (
                            <td key={c} className="max-w-[220px] truncate font-mono" title={vars.get(c)}>
                              {vars.has(c) ? valueShort(vars.get(c) ?? "", 40) : <span className="text-muted-foreground">—</span>}
                            </td>
                          ))
                        ) : (
                          <td className="font-mono break-words whitespace-pre-wrap">{h.body}</td>
                        )}
                        {shown.map((e, c) => (
                          <td key={`w:${e}`} className="max-w-[200px] truncate font-mono" title={answers[at][c].text}>
                            <WatchAnswer r={answers[at][c]} />
                          </td>
                        ))}
                      </tr>
                    );
                  }),
                ];
              })}
              <Gap rows={m - end} px={px} cols={span} />
            </tbody>
          </table>
        </div>
      )}
    </>
  );
}

/** The watches kept for one probe in this browser (`watchesKey`). Without storage they hold for this page only. */
function readWatches(probe: string): string[] {
  try {
    return parseWatches(localStore()?.getItem(watchesKey(probe)) ?? null);
  } catch {
    return [];
  }
}

function useWatches(probe: string): [string[], (next: string[]) => void] {
  const [s, set] = useState(() => ({ probe, list: readWatches(probe) }));
  const list = s.probe === probe ? s.list : readWatches(probe);
  const save = (next: string[]) => {
    set({ probe, list: next });
    const st = localStore();
    if (st) writeSafe(st, watchesKey(probe), JSON.stringify(next));
  };
  return [list, save];
}

/** A watch's answer, short: the value, or why there is none. */
function WatchAnswer({ r }: { r: WatchResult }) {
  if (r.kind === "value") return <span className="break-all whitespace-pre-wrap">{r.text}</span>;
  if (r.kind === "masked")
    return (
      <span className="text-muted-foreground inline-flex items-center gap-1 italic">
        <Lock className="size-3" aria-hidden /> masked
      </span>
    );
  return <span className="text-muted-foreground italic">{r.kind === "cut" ? "cut" : r.kind === "unset" ? "not kept" : "can't work out"}</span>;
}

/** The canvas's Watches: expressions worked out from this hit's kept values (`watchValue`), kept per probe. */
function Watches({ vars, watches, save }: { vars: [string, string][]; watches: string[]; save: (next: string[]) => void }) {
  const [draft, setDraft] = useState<string | null>(null);
  const text = draft?.trim() ?? "";
  const problem = !text ? "" : watches.includes(text) ? "That watch is already on the list." : watchProblem(text);
  const full = watches.length >= WATCHES_MAX;
  const add = () => {
    if (!text || problem || full) return;
    save([...watches, text]);
    setDraft(null);
  };
  return (
    <Sec
      title="Watches"
      aside={
        draft === null && !full ? (
          <button type="button" onClick={() => setDraft("")} className={cn(BTN, COPY_SMALL)}>
            Add
          </button>
        ) : null
      }
    >
      {watches.length ? (
        <ul className="font-mono text-[12px] leading-[1.7]">
          {watches.map((e) => {
            const r = watchValue(e, vars);
            return (
              <li key={e} className="group flex items-start gap-1.5">
                <div className="min-w-0 flex-1">
                  <span className="text-[var(--tone-blue)] break-all">{e}</span>
                  <span className="text-muted-foreground"> → </span>
                  <WatchAnswer r={r} />
                  {r.kind !== "value" && r.kind !== "masked" ? <p className="text-muted-foreground font-sans text-[11.5px] leading-[1.45]">{r.text}</p> : null}
                </div>
                <button
                  type="button"
                  onClick={() => save(watches.filter((x) => x !== e))}
                  aria-label={`Remove the watch ${e}`}
                  title="Remove"
                  className="text-muted-foreground hover:text-foreground hover:bg-accent mt-0.5 inline-flex size-5 shrink-0 items-center justify-center rounded"
                >
                  <X className="size-3" aria-hidden />
                </button>
              </li>
            );
          })}
        </ul>
      ) : draft === null ? (
        <p className="text-muted-foreground text-[12.5px]">
          No watches yet. A watch is an expression on the kept values, like <span className="text-foreground font-mono">{vars[0] ? `len(${vars[0][0]})` : "len(items)"}</span> or{" "}
          <span className="text-foreground font-mono">total.Cents &lt; 0</span>.
        </p>
      ) : null}
      {draft !== null ? (
        <form
          className="mt-2 flex flex-col gap-1.5"
          onSubmit={(e) => {
            e.preventDefault();
            add();
          }}
        >
          <input
            autoFocus
            value={draft}
            maxLength={WATCH_MAX}
            spellCheck={false}
            autoComplete="off"
            placeholder="total.Cents < 0"
            aria-label="Watch expression"
            aria-invalid={!!problem}
            onChange={(e) => setDraft(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Escape") setDraft(null);
            }}
            className={cn(FIELD_LG, "h-8 font-mono text-[12px]")}
          />
          {problem ? <p className="text-destructive text-[11.5px]">{problem}</p> : null}
          <div className="flex items-center gap-2">
            <button type="submit" disabled={!text || !!problem} className={cn(BTN_PRI, "h-7! px-2.5! text-[12px]!")}>
              Add watch
            </button>
            <button type="button" onClick={() => setDraft(null)} className={TOOL}>
              Cancel
            </button>
          </div>
        </form>
      ) : null}
      <p className="text-muted-foreground mt-2 text-[11.5px]">Worked out from the kept values. Nothing runs in the service.</p>
    </Sec>
  );
}

/** The picked hit: its values as a tree (a snapshot) or its log line (a logpoint), its watches (a snapshot), then
 *  the request it ran in. */
function HitDetail({
  p,
  hit,
  n,
  vars,
  snapshot,
  watches,
  saveWatches,
  now,
}: {
  p: Probe;
  hit: LogRecord;
  n: number;
  vars: [string, string][];
  snapshot: boolean;
  watches: string[];
  saveWatches: (next: string[]) => void;
  now: number;
}) {
  const all = JSON.stringify(Object.fromEntries(vars.map(([k, v]) => [k, valueTree(v)])), null, 2);
  return (
    <>
      {snapshot ? (
        <Sec title="Variables" aside={vars.length ? <CopyButton text={all} label="Copy as JSON" className={COPY_SMALL} /> : null}>
          {vars.length ? (
            <ul className="font-mono text-[12px] leading-[1.7]">
              {vars.map(([k, v]) => (
                <ValueRow key={k} name={k} v={valueTree(v)} depth={0} />
              ))}
            </ul>
          ) : (
            <p className="text-muted-foreground text-[12.5px]">Hit {n} sent no values.</p>
          )}
        </Sec>
      ) : (
        <Sec title="Log line">
          <p className="font-mono text-[12px] break-words whitespace-pre-wrap">{hit.body}</p>
        </Sec>
      )}
      {snapshot ? <Watches vars={vars} watches={watches} save={saveWatches} /> : null}
      <RequestSec hit={hit} what="hit" />
      <ChangedSince service={p.service} version={p.version} code={p.code} now={now} />
    </>
  );
}

/** The request a hit or a step ran in: its trace and span, each a link to the trace. */
function RequestSec({ hit, what }: { hit: LogRecord; what: string }) {
  return (
    <Sec title="Request">
      {hit.trace_id ? (
        <Facts
          rows={[
            [
              "Trace",
              <a key="t" href={traceAt(hit.trace_id)} className={LINK}>
                {hit.trace_id.slice(0, 16)}
              </a>,
            ],
            ...(hit.span_id
              ? ([
                  [
                    "Span",
                    <a key="s" href={traceAt(hit.trace_id, hit.span_id)} className={LINK}>
                      {hit.span_id}
                    </a>,
                  ],
                ] as [string, ReactNode][])
              : []),
          ]}
        />
      ) : (
        <p className="text-muted-foreground text-[12.5px]">The line ran outside a traced request, so this {what} has no trace.</p>
      )}
    </Sec>
  );
}

/** One value in the tree: a list or a map opens to its items (the top level starts open); a masked or cut value
 *  says so rather than showing a value. */
function ValueRow({ name, v, depth, mark }: { name: string; v: unknown; depth: number; mark?: ReactNode }) {
  const [open, setOpen] = useState(depth === 0);
  const kids = Array.isArray(v) ? v.map((x, i) => [String(i), x] as const) : v && typeof v === "object" ? Object.entries(v as Record<string, unknown>) : null;
  const leaf =
    v === PROBE_MASKED ? (
      <span className="text-muted-foreground inline-flex items-center gap-1 italic">
        <Lock className="size-3" aria-hidden /> masked
      </span>
    ) : v === PROBE_CUT ? (
      <span className="text-muted-foreground italic">cut (over the budget)</span>
    ) : (
      <span className="break-all whitespace-pre-wrap">{typeof v === "string" ? v : JSON.stringify(v)}</span>
    );
  return (
    <li>
      {kids ? (
        <button type="button" onClick={() => setOpen(!open)} aria-expanded={open} className="hover:bg-accent/60 flex w-full gap-1.5 rounded text-left">
          <span className="text-muted-foreground w-3 shrink-0">{open ? "▾" : "▸"}</span>
          <span className="text-[var(--tone-blue)]">{name}</span>
          <span className="text-muted-foreground">{Array.isArray(v) ? `[${kids.length}]` : `{${kids.length}}`}</span>
          {mark}
        </button>
      ) : (
        <div className="flex gap-1.5">
          <span className="w-3 shrink-0" />
          <span className="text-[var(--tone-blue)] shrink-0">{name}</span>
          <span className="text-muted-foreground">=</span>
          {leaf}
          {mark}
        </div>
      )}
      {kids && open ? (
        <ul className="border-border ml-1.5 border-l pl-2">
          {kids.length ? kids.map(([k, x]) => <ValueRow key={k} name={k} v={x} depth={depth + 1} />) : <li className="text-muted-foreground pl-4">empty</li>}
        </ul>
      ) : null}
    </li>
  );
}

function Crashes(p: ListProps) {
  const now = useNow();
  const service = p.params.get("service") ?? "";
  const range = rangeIn(p.params);
  const f = { service, page_size: PAGE };
  const key = JSON.stringify({ ...f, range });
  const at = () => ({ ...f, since: sinceOf(range, Date.now()) });
  const r = useLoad((s) => listCrashes(at(), s), `debug:crashes:${key}`, EVERY);
  const m = useMore<CrashSummary>(
    key,
    r.data?.crashes,
    r.data?.next_page_token ?? "",
    (token) => listCrashes({ ...at(), page_token: token }).then((x) => ({ rows: x.crashes, next: x.next_page_token })),
    (c) => c.id,
  );
  return (
    <>
      <Filters {...p}>
        <span className="text-muted-foreground text-[12.5px]">Grouped by the crashing stack and the build.</span>
      </Filters>
      <section className={cn(CARD, "overflow-x-auto")}>
        {r.error && !r.data ? (
          <Failed error={r.error} detail={r.detail} retry={r.reload} />
        ) : !r.data ? (
          <Note>Loading…</Note>
        ) : !m.rows.length ? (
          <Note>{service ? `No crash from ${service}${range ? " in this time range" : ""}.` : range ? "No crash in this time range." : "No crashes yet."}</Note>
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

// ── Agent runs (chunk 4) ─────────────────────────────────────────────────────

/** The states a run view asks the gateway for. */
const runStates = (view: string) => (view === "open" ? ["queued", "assigned", "running"] : view ? [view] : []);
/** A run's short id: the end of its ULID. The start is the time it was made, so runs made together share it. */
const shortRun = (id: string) => id.slice(-8);
/** A peer's id as a short tail; the whole id is the title. */
const shortPeer = (peer: string) => (peer.length > 16 ? `…${peer.slice(-8)}` : peer);
const taskAt = (id: string) => `#/tasks/${encodeURIComponent(id)}`;
const tookText = (ms: number | null) => (ms === null ? "—" : usText(ms * 1000));

/** Agent runs: every run `ahto serve` started, newest first, read again every few seconds while one is open. */
function Runs({ params, set, peers }: Pick<ListProps, "params" | "set"> & { peers: string[] }) {
  const now = useNow();
  const rawAgent = params.get("agent") ?? "";
  const agent = (RUN_AGENTS as readonly string[]).includes(rawAgent) ? rawAgent : "";
  const rawView = params.get("state") ?? "";
  const view = RUN_VIEWS.some(([v]) => v === rawView) ? rawView : "";
  const peer = params.get("peer") ?? "";
  const f = { agent, peer, states: runStates(view), page_size: PAGE };
  const key = JSON.stringify(f);
  const [live, setLive] = useState(false);
  const r = useLoad((s) => listRuns(f, s), `debug:runs:${key}`, live ? LIVE_EVERY : EVERY);
  const m = useMore<AgentRun>(
    key,
    r.data ? (r.data.runs ?? []) : undefined,
    r.data?.next_page_token ?? "",
    (token) => listRuns({ ...f, page_token: token }).then((x) => ({ rows: x.runs ?? [], next: x.next_page_token })),
    (x) => x.id,
  );
  const anyOpen = m.rows.some(runOpen);
  useEffect(() => setLive(anyOpen), [anyOpen]);
  return (
    <>
      <div className="flex flex-wrap items-center gap-2.5">
        <span className="w-52 max-w-full flex-none lg:hidden">
          <select aria-label="Agent" value={agent} onChange={(e) => set({ agent: e.target.value || null })} className={FIELD_LG}>
            <option value="">Every agent</option>
            {RUN_AGENTS.map((a) => (
              <option key={a} value={a}>
                {a}
              </option>
            ))}
          </select>
        </span>
        <span className="w-52 max-w-full flex-none lg:hidden">
          <select aria-label="Peer" value={peer} onChange={(e) => set({ peer: e.target.value || null })} className={FIELD_LG}>
            <option value="">Every peer</option>
            {peers.map((p) => (
              <option key={p} value={p} title={p}>
                {shortPeer(p)}
              </option>
            ))}
          </select>
        </span>
        <Seg label="Which runs" value={view} options={RUN_VIEWS} onChange={(v) => set({ state: v || null })} />
      </div>
      <p className="text-muted-foreground max-w-[860px] text-[12.5px] leading-relaxed">
        Every agent run this gateway started: which peer took it, how long it ran and how it ended. Open a run for its steps and
        every event the agent sent. Only admins read runs; an agent reads the same with the MCP tools{" "}
        <span className="font-mono">agent_list_runs</span>, <span className="font-mono">agent_get_run</span> and{" "}
        <span className="font-mono">agent_list_run_events</span>.
      </p>
      <section className={cn(CARD, "relative overflow-x-auto")}>
        {r.error && !r.data ? (
          <Failed error={r.error} detail={r.detail} retry={r.reload} read={runFailure} />
        ) : !r.data ? (
          <Note>Loading…</Note>
        ) : !m.rows.length ? (
          <Note>
            {agent || peer || view ? (
              "No run matches."
            ) : (
              <>
                No agent runs yet. A run starts when someone runs an agent on a task, or calls{" "}
                <span className="font-mono">agent_run</span> over MCP.
              </>
            )}
          </Note>
        ) : (
          <table className={TABLE}>
            <thead>
              <tr className={HEAD}>
                <th>Run</th>
                <th>State</th>
                <th>Created</th>
                <th className="text-right">Ran for</th>
                <th className="text-right">Exit</th>
                <th>Model</th>
                <th className="text-right">Tokens</th>
                <th className="text-right">Turns</th>
                <th className="text-right">Tools</th>
                <th>Peer</th>
                <th>Task</th>
              </tr>
            </thead>
            <tbody>
              {m.rows.map((x) => {
                const [label, tone] = runStateText(x.state);
                const [exit, exitLong] = exitText(x);
                const use = runUsage(x);
                const tools = toolsText(use);
                return (
                  <tr key={x.id} className={ROW} onClick={() => (location.hash = runPageAt(x.id))}>
                    <td className="max-w-[380px]">
                      <a href={runPageAt(x.id)} className={cn(LINK, "font-medium")} onClick={(e) => e.stopPropagation()}>
                        {x.agent || "agent"}
                      </a>
                      <span className="text-muted-foreground ml-2 font-mono text-[11.5px]" title={x.id}>
                        {shortRun(x.id)}
                      </span>
                      {x.error ? (
                        <div className="text-destructive truncate text-[12px]" title={x.error}>
                          {x.error}
                        </div>
                      ) : null}
                    </td>
                    <td>
                      <Pill tone={tone}>{label}</Pill>
                    </td>
                    <td>
                      <When ts={x.created_at} now={now} />
                    </td>
                    <td className="text-right whitespace-nowrap tabular-nums">{tookText(runMs(x, now))}</td>
                    <td className={cn("text-right font-mono tabular-nums", exit !== "0" && exit !== "" && exit !== "—" && "text-destructive")} title={exitLong}>
                      {exit}
                    </td>
                    <td className="max-w-[200px] truncate font-mono text-[12px]" title={x.model || undefined}>
                      {x.model || <span className="text-muted-foreground">—</span>}
                    </td>
                    <td
                      className="text-right whitespace-nowrap tabular-nums"
                      title={use ? `${num(use.input)} in, ${num(use.output)} out${use.cached ? `, ${num(use.cached)} from cache` : ""}` : runOpen(x) ? "Set when the run ends" : "Not reported"}
                    >
                      {use && (use.input || use.output) ? num(use.input + use.output) : <span className="text-muted-foreground">—</span>}
                    </td>
                    <td className="text-right whitespace-nowrap tabular-nums">{use?.turns ? use.turns : <span className="text-muted-foreground">—</span>}</td>
                    <td className="text-right whitespace-nowrap tabular-nums" title={tools ? `${tools.text} tool calls${tools.failed ? `, ${tools.failed}` : ""}` : runOpen(x) ? "Set when the run ends" : "Not reported"}>
                      {tools ? (
                        <>
                          {tools.text}
                          {tools.failed ? <span className="text-destructive ml-1.5 text-[12px]">{tools.failed}</span> : null}
                        </>
                      ) : (
                        <span className="text-muted-foreground">—</span>
                      )}
                    </td>
                    <td className="text-muted-foreground font-mono text-[12px] whitespace-nowrap" title={x.peer || "No peer has taken it yet"}>
                      {x.peer ? shortPeer(x.peer) : "—"}
                    </td>
                    <td className="whitespace-nowrap">
                      {x.task_id ? (
                        <a href={taskAt(x.task_id)} className={cn(LINK, "font-mono text-[12px]")} onClick={(e) => e.stopPropagation()} title={x.task_id}>
                          {x.task_id.length > 14 ? `…${x.task_id.slice(-8)}` : x.task_id}
                        </a>
                      ) : (
                        <span className="text-muted-foreground">—</span>
                      )}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        )}
      </section>
      <MoreFooter m={m} size={PAGE} />
    </>
  );
}

/** One run: its state, how it ended, where its time went and every event it wrote, read again while it is open. */
function RunView({ id }: { id: string }) {
  const now = useNow();
  const [open, setOpen] = useState(true);
  const r = useLoad((s) => getRun(id, s), `debug:run:${id}`, open ? LIVE_EVERY : undefined);
  const x = r.data;
  useEffect(() => {
    if (x) setOpen(runOpen(x));
  }, [x]);
  return (
    <div className="flex w-full min-w-0 flex-col gap-4 px-4 py-4">
      <Back href={debuggerAt("runs")} text="Agent runs" />
      {r.error && !x ? (
        <Failed error={r.error} detail={r.detail} retry={r.reload} read={runFailure} />
      ) : !x ? (
        <Note>Loading…</Note>
      ) : (
        <RunBody x={x} now={now} open={open} />
      )}
    </div>
  );
}

/** A run as the canvas's Agent run board draws it: recent runs, this run's facts and where its time went on
 *  the left; the run's head and its events as a table in the middle; the event picked in the inspector on the
 *  right. `?event=<seq>` picks an event and `?event=none` closes the inspector. Below xl the event sits under
 *  the table; below lg the facts sit above it. */
function RunBody({ x, now, open }: { x: AgentRun; now: number; open: boolean }) {
  const { params, set } = useHashQuery();
  const ev = useRunEvents(x.id, open);
  const events = ev.events ?? [];
  const [label, tone] = runStateText(x.state);
  const asked = params.get("event") ?? "";
  const pick = asked === "none" ? "" : events.some((e) => e.seq === asked) ? asked : focusEvent(events);
  const picked = events.find((e) => e.seq === pick);
  const choose = (seq: string) => set({ event: seq === pick ? "none" : seq });
  const close = () => set({ event: "none" });
  const t0 = runStart(x, events);
  const ran = runMs(x, now);
  const title = runTitle(events);
  return (
    <>
      <RunSide x={x} now={now} open={open} />
      <header className="flex min-w-0 items-start justify-between gap-3">
        <div className="min-w-0">
          <h1 className="text-[18px] font-semibold tracking-[-0.01em] break-words">{title || `${x.agent || "Agent"} run`}</h1>
          <p className="text-muted-foreground mt-1 flex flex-wrap items-center gap-x-1.5 gap-y-1 font-mono text-[11.5px]">
            {title ? (
              <>
                <span className="font-sans">{x.agent || "Agent"} run</span>
                <span>·</span>
              </>
            ) : null}
            <span className="break-all">{x.id}</span>
            <CopyButton text={x.id} label="Copy id" className={COPY_SMALL} />
            {x.peer ? (
              <>
                <span>·</span>
                <span title={x.peer}>on {shortPeer(x.peer)}</span>
              </>
            ) : null}
            {x.started_at ? (
              <>
                <span>·</span>
                <span>started {clockText(x.started_at).slice(0, 8)} UTC</span>
              </>
            ) : null}
            {ran !== null ? (
              <>
                <span>·</span>
                <span>
                  {open ? "running for" : "ran for"} {tookText(ran)}
                </span>
              </>
            ) : null}
          </p>
          {x.error ? <p className="text-destructive mt-2 font-mono text-[12.5px] break-words whitespace-pre-wrap">{hideLocal(x.error)}</p> : null}
        </div>
        <Pill tone={tone}>{label}</Pill>
      </header>
      <div className="flex flex-col gap-4 lg:hidden">
        <section className={CARD}>
          <h2 className="border-b px-4 py-2.5 text-[13px] font-semibold">This run</h2>
          <div className="px-4 py-3">
            <RunFacts x={x} now={now} open={open} />
          </div>
        </section>
        <RunTime x={x} now={now} card />
      </div>
      {ev.events ? <RunResult events={events} open={open} pick={pick} choose={choose} /> : null}
      <section className={cn(CARD, "min-w-0 overflow-hidden")}>
        <div className="flex flex-wrap items-baseline justify-between gap-2 border-b px-4 py-2.5">
          <h2 className="text-[13px] font-semibold">Events</h2>
          <span className="text-muted-foreground font-mono text-[11px]">
            {ev.events ? plural(events.length, "event") : ""}
            {open ? " · reading every 5 s" : ""} · times from the first event
          </span>
        </div>
        {ev.error && !ev.events ? (
          <Failed error={ev.error} retry={ev.retry} read={runFailure} />
        ) : !ev.events ? (
          <Note>Loading…</Note>
        ) : !events.length ? (
          <Note>{open ? "No events yet: the agent has not started." : "This run wrote no events."}</Note>
        ) : (
          <>
            {ev.gaps.length ? (
              <p className="text-muted-foreground border-b px-4 py-2 text-[12px]">
                Missing {ev.gaps.map(([a, b]) => (a === b ? `#${a}` : `#${a}–#${b}`)).join(", ")}: the gateway kept no event with{" "}
                {ev.gaps.length === 1 && ev.gaps[0][0] === ev.gaps[0][1] ? "that number" : "those numbers"}.
              </p>
            ) : null}
            <div role="row" className={cn(EVENT_GRID, "text-muted-foreground border-b py-2 text-[12px]")}>
              <span role="columnheader">#</span>
              <span role="columnheader">Time</span>
              <span role="columnheader" className="max-sm:hidden">
                Type
              </span>
              <span role="columnheader">What</span>
            </div>
            <ol role="rowgroup">
              {events.map((e) => (
                <EventRow key={e.seq} e={e} t0={t0} picked={e.seq === pick} onPick={choose} />
              ))}
            </ol>
          </>
        )}
      </section>
      {picked ? (
        <section className={cn(CARD, "overflow-hidden xl:hidden")}>
          <div className="flex items-center justify-between gap-2 border-b px-4 py-2.5">
            <h2 className="min-w-0 truncate text-[13px] font-semibold">
              Event {picked.seq} · {picked.kind}
            </h2>
            <button type="button" onClick={close} className="text-muted-foreground hover:text-foreground text-[12px]">
              Close
            </button>
          </div>
          <EventDetail e={picked} t0={t0} />
        </section>
      ) : null}
      {picked ? (
        <RightPanel>
          <InspectorHead sentence title={`Event ${picked.seq} · ${picked.kind}`} onClose={close} />
          <EventDetail e={picked} t0={t0} />
        </RightPanel>
      ) : null}
    </>
  );
}

/** How many changed files the Result card names before it says "and N more". */
const RESULT_FILES = 8;

/** What the run came to, read from its events: the agent's answer, what it changed and its tool calls. */
function RunResult({ events, open, pick, choose }: { events: RunEvent[]; open: boolean; pick: string; choose: (seq: string) => void }) {
  const answer = [...events].reverse().find((e) => e.kind === "answer");
  const changes = runChanges(events);
  const tools = toolTally(events);
  return (
    <section className={cn(CARD, "min-w-0 overflow-hidden")}>
      <h2 className="border-b px-4 py-2.5 text-[13px] font-semibold">Result</h2>
      <Sec sentence title="Answer">
        {answer?.text ? (
          <Folded text={answer.text} mono={false} bad={false} />
        ) : (
          <p className="text-muted-foreground text-[12.5px]">{open ? "The answer shows here when the run ends." : "The agent wrote no answer."}</p>
        )}
      </Sec>
      <Sec sentence title="Changes">
        {changes ? <ChangesList c={changes} /> : <p className="text-muted-foreground text-[12.5px]">{open ? "Changes show here when the run ends." : "No changes were recorded."}</p>}
      </Sec>
      <Sec sentence title="Tool calls">
        <p className="flex flex-wrap items-center gap-x-2 gap-y-1 text-[12.5px]">
          <span>{tools.calls ? plural(tools.calls, "call") : "No tool calls"}</span>
          {tools.failed ? (
            <>
              <span className="text-muted-foreground">·</span>
              <span className="text-destructive">{num(tools.failed)} failed</span>
              {tools.lastFailed !== pick ? (
                <button type="button" className="text-[12px] text-[var(--tone-blue)] hover:underline" onClick={() => choose(tools.lastFailed)}>
                  Show the last failure
                </button>
              ) : null}
            </>
          ) : null}
        </p>
      </Sec>
    </section>
  );
}

/** A patch event's lists: the files changed, the commands run and the hosts reached or refused. */
function ChangesList({ c }: { c: RunChanges }) {
  const more = c.files.length - RESULT_FILES;
  return (
    <div className="flex flex-col gap-2 text-[12.5px]">
      {c.files.length ? (
        <ul className="flex flex-col gap-0.5 font-mono text-[12px]">
          {c.files.slice(0, RESULT_FILES).map((f) => (
            <li key={f} className="break-all">
              {f}
            </li>
          ))}
          {more > 0 ? <li className="text-muted-foreground font-sans text-[12px]">and {plural(more, "more file")}</li> : null}
        </ul>
      ) : (
        <p className="text-muted-foreground">No files changed.</p>
      )}
      <Kv
        rows={[
          ["Commands", c.commands.length ? plural(c.commands.length, "command") : "none"],
          ["Hosts", c.hosts.length ? <span key="h" className="font-mono break-all">{c.hosts.join(", ")}</span> : "none"],
          ...(c.refused.length
            ? ([["Refused", <span key="r" className="text-warning font-mono break-all">{c.refused.join(", ")}</span>]] as [string, ReactNode][])
            : []),
        ]}
      />
      {c.tooLarge || c.cut ? (
        <p className="text-muted-foreground text-[12px]">
          {[c.tooLarge ? "The diff was too large to send." : "", c.cut ? "Some lists are cut at their cap." : ""].filter(Boolean).join(" ")}
        </p>
      ) : null}
    </div>
  );
}

/** The event the inspector opens on: the last tool call that failed, else the newest event. */
function focusEvent(events: RunEvent[]): string {
  for (let i = events.length - 1; i >= 0; i--) {
    const e = events[i];
    if (e.kind === "tool_result" && toolParts(e.kind, e.text).failed) return e.seq;
  }
  return events.length ? events[events.length - 1].seq : "";
}

/** Where a run's event times count from: its first event, else when it started, else when it was created. */
function runStart(x: AgentRun, events: RunEvent[]): number {
  for (const e of events) {
    const ms = msOf(e.time);
    if (!Number.isNaN(ms)) return ms;
  }
  const s = msOf(x.started_at);
  return Number.isNaN(s) ? msOf(x.created_at) : s;
}

/** Time since the run's first event, as the canvas writes it: +0.000, +14.20, +2m 05s. */
function sinceText(ms: number, t0: number): string {
  if (Number.isNaN(ms) || Number.isNaN(t0)) return "—";
  const d = Math.max(0, ms - t0) / 1000;
  if (d < 10) return `+${d.toFixed(3)}`;
  if (d < 100) return `+${d.toFixed(2)}`;
  if (d < 600) return `+${d.toFixed(1)}`;
  const m = Math.floor(d / 60);
  return `+${m}m ${String(Math.floor(d % 60)).padStart(2, "0")}s`;
}

/** The left panel of a run: the newest runs (this one marked), this run's facts and where its time went. */
function RunSide({ x, now, open }: { x: AgentRun; now: number; open: boolean }) {
  const r = useLoad((s) => listRuns({ page_size: SIDE_RUNS }, s), "debug:runs:side", open ? LIVE_EVERY : EVERY);
  const runs = r.data?.runs ?? [];
  return (
    <LeftPanel>
      <div className="flex items-baseline justify-between gap-2 px-3.5 pt-3.5 pb-2">
        <h3 className="text-[13px] font-semibold">Agent runs</h3>
        <a href={debuggerAt("runs")} className={cn(LINK, "text-[12px]")}>
          All runs
        </a>
      </div>
      {runs.length ? (
        <ul className="grid grid-cols-[minmax(0,1fr)] gap-0.5 px-2 pb-3">
          {runs.map((v) => {
            const [l, t] = runStateText(v.state);
            return (
              <li key={v.id}>
                <a href={runPageAt(v.id)} aria-current={v.id === x.id ? "true" : undefined} title={v.id} className={cn(SIDE_ROW, "flex-col items-stretch gap-1")}>
                  <span className="flex min-w-0 items-baseline gap-2">
                    <span className="min-w-0 truncate text-[12.5px] font-medium">{v.agent || "agent"} run</span>
                    <span className="text-muted-foreground font-mono text-[11px]">{shortRun(v.id)}</span>
                  </span>
                  <span className="text-muted-foreground flex min-w-0 items-center gap-2 font-mono text-[11px]">
                    <Pill tone={t}>{l}</Pill>
                    {v.peer ? <span className="min-w-0 truncate">{shortPeer(v.peer)}</span> : null}
                    <span className="ml-auto shrink-0">
                      <When ts={v.created_at} now={now} />
                    </span>
                  </span>
                </a>
              </li>
            );
          })}
        </ul>
      ) : (
        <p className="text-muted-foreground px-3.5 pb-3 text-[12px]">{r.error ? "The runs could not be read." : r.data ? "No runs." : "Loading…"}</p>
      )}
      <div className="border-t px-3.5 py-3">
        <h3 className="mb-2 text-[13px] font-semibold">This run</h3>
        <RunFacts x={x} now={now} open={open} />
      </div>
      <div className="border-t px-3.5 py-3">
        <RunTime x={x} now={now} />
      </div>
    </LeftPanel>
  );
}
const SIDE_RUNS = 8;

/** A run's facts: how it ended, how long it ran, when, on which peer, for which task and from which commit. */
function RunFacts({ x, now, open }: { x: AgentRun; now: number; open: boolean }) {
  const [, exitLong] = exitText(x);
  return (
    <Facts
      sans
      wrap
      rows={[
        ["Exit", exitLong],
        ["Ran for", tookText(runMs(x, now))],
        ["Created", <When key="c" ts={x.created_at} now={now} />],
        ["Started", <When key="s" ts={x.started_at} now={now} />],
        ["Ended", <When key="e" ts={x.ended_at} now={now} />],
        ...runUseRows(x, open),
        ...(open ? ([["Lease", <span key="l" title={x.lease_until ? new Date(x.lease_until).toLocaleString() : undefined}>{leaseText(x.lease_until, now)}</span>]] as [string, ReactNode][]) : []),
        ["Peer", x.peer ? <span className="flex flex-wrap items-center gap-x-1.5 gap-y-1"><span className="font-mono text-[12px] whitespace-nowrap" title={x.peer}>{shortPeer(x.peer)}</span><CopyButton text={x.peer} className={COPY_SMALL} /></span> : "None has taken it yet"],
        [
          "Task",
          x.task_id ? (
            <a href={taskAt(x.task_id)} className={cn(LINK, "font-mono text-[12px] break-all")}>
              {x.task_id}
            </a>
          ) : (
            "—"
          ),
        ],
        ["Base commit", x.base_commit ? <span className="font-mono text-[12px]" title={x.base_commit}>{shortRef(x.base_commit)}</span> : "—"],
      ]}
    />
  );
}

/** A run's model and what it used. A gateway from before it kept them sends none of these fields, and the
 *  rows stay out; turns and cost show only when the agent reported them. */
function runUseRows(x: AgentRun, open: boolean): [string, ReactNode][] {
  const rows: [string, ReactNode][] = [];
  if (x.model !== undefined) rows.push(["Model", x.model ? <span key="m" className="font-mono text-[12px] break-all">{x.model}</span> : "Not recorded"]);
  if (x.input_tokens === undefined) return rows;
  const u = runUsage(x);
  rows.push([
    "Tokens",
    u && (u.input || u.output) ? (
      <span key="t" className="tabular-nums">
        {num(u.input)} in · {num(u.output)} out{u.cached ? ` · ${num(u.cached)} from cache` : ""}
      </span>
    ) : open ? (
      "Set when the run ends"
    ) : (
      "Not reported"
    ),
  ]);
  if (u?.turns) rows.push(["Turns", <span key="n" className="tabular-nums">{num(u.turns)}</span>]);
  const tools = toolsText(u);
  if (tools) rows.push(["Tool calls", <span key="tc" className="tabular-nums">{tools.text}{tools.failed ? <span className="text-destructive"> · {tools.failed}</span> : null}</span>]);
  if (u) {
    const c = costText(u);
    rows.push(["Cost", c.known ? <span key="u" className="tabular-nums" title={`${u.cost} US dollars, as the agent reported it`}>{c.text}</span> : <span key="u" className="text-muted-foreground">{c.text}</span>]);
  }
  return rows;
}

/** How long a run spent in each state, as bars of one whole. Nothing when it has no steps yet. */
function RunTime({ x, now, card }: { x: AgentRun; now: number; card?: boolean }) {
  const steps = runSteps(x, now);
  const whole = steps.reduce((n, s) => n + s.ms, 0);
  if (!steps.length) return card ? null : <p className="text-muted-foreground text-[12px]">No time spent yet.</p>;
  return (
    <section className={card ? cn(CARD, "flex flex-col gap-2.5 p-4") : "flex flex-col gap-2.5"}>
      <h3 className="text-[13px] font-semibold">Where the time went</h3>
      <ol className="flex flex-col gap-2">
        {steps.map((s) => (
          <li key={s.state} className="grid grid-cols-[72px_minmax(0,1fr)_auto] items-center gap-2.5 text-[12.5px]">
            <span>{runStateText(s.state)[0]}</span>
            <span className="bg-muted h-1.5 overflow-hidden rounded-full">
              <span
                className={cn("block h-full rounded-full", s.current ? "bg-[var(--tone-blue)]" : "bg-foreground/35")}
                style={{ width: `${whole ? Math.max(2, (s.ms / whole) * 100) : 0}%` }}
              />
            </span>
            <span className="text-muted-foreground font-mono text-[11.5px] tabular-nums">
              {usText(s.ms * 1000)}
              {s.current ? " so far" : ""}
            </span>
          </li>
        ))}
      </ol>
    </section>
  );
}

/** A run's event log: every page from the first event, then the new ones every few seconds while the run is open. */
function useRunEvents(id: string, open: boolean) {
  const [events, setEvents] = useState<RunEvent[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [nudge, setNudge] = useState(0);
  const live = useRef(open);
  live.current = open;
  useEffect(() => {
    const ctl = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    let all: RunEvent[] = [];
    let last = 0;
    setEvents(null);
    setError(null);
    const read = async () => {
      try {
        for (;;) {
          const page = await listRunEvents(id, last, ctl.signal);
          if (page.length) {
            // Event text can carry this machine's paths and emails (a started state names its dir): mask them once, here.
            for (const e of page) all.push({ ...e, text: hideLocal(e.text) });
            last = int(page[page.length - 1].seq);
          }
          if (page.length < RUN_EVENTS_MAX) break;
        }
        setEvents(all.slice());
        setError(null);
      } catch (e) {
        if (ctl.signal.aborted) return;
        setError(e instanceof Error ? e.message : "failed");
      }
      // One more read after the run ends picks up its last events; then it stops.
      if (!ctl.signal.aborted && live.current) timer = setTimeout(() => void read(), LIVE_EVERY);
    };
    void read();
    return () => {
      ctl.abort();
      clearTimeout(timer);
    };
  }, [id, nudge]);
  const gaps = useMemo(() => (events ? seqGaps(events) : []), [events]);
  return { events, error, gaps, retry: () => setNudge((n) => n + 1) };
}

/** Text longer than this many characters opens folded, with a button to show it all. */
const FOLD = 700;

/** The events table's columns: number, time since the first event, kind (from sm), and what happened. */
const EVENT_GRID = "grid grid-cols-[40px_64px_minmax(0,1fr)] items-baseline gap-x-3 px-4 sm:grid-cols-[40px_72px_minmax(0,128px)_minmax(0,1fr)]";

/** One line of what an event says: a state change in words, a tool's name and arguments, or its text. */
function eventLine(e: RunEvent): string {
  if (e.kind === "state") return `${e.from ? runStateText(e.from)[0] : "New"} → ${runStateText(e.to)[0]}${e.peer ? ` on ${shortPeer(e.peer)}` : ""}${e.text ? ` · ${e.text}` : ""}`;
  if (e.kind === "tool_call" || e.kind === "tool_result") {
    const t = toolParts(e.kind, e.text);
    return [t.name, t.rest].filter(Boolean).join(" · ");
  }
  return eventText(e.kind, e.text);
}

function EventRow({ e, t0, picked, onPick }: { e: RunEvent; t0: number; picked: boolean; onPick: (seq: string) => void }) {
  const tool = e.kind === "tool_call" || e.kind === "tool_result" ? toolParts(e.kind, e.text) : null;
  const bad = !!tool?.failed;
  const line = eventLine(e).split("\n")[0];
  return (
    <li role="row" aria-selected={picked}>
      <button
        type="button"
        onClick={() => onPick(e.seq)}
        className={cn(
          EVENT_GRID,
          "hover:bg-accent/50 w-full border-b py-2 text-left text-[12.5px]",
          picked && "bg-warning/10 shadow-[inset_3px_0_0_var(--color-warning)] hover:bg-warning/15",
        )}
      >
        <span className="text-muted-foreground font-mono text-[11.5px] tabular-nums">{e.seq}</span>
        <span className="text-muted-foreground font-mono text-[11.5px] tabular-nums" title={e.time ? `${clockText(e.time)} UTC` : undefined}>
          {sinceText(msOf(e.time), t0)}
        </span>
        <span className={cn("truncate font-mono text-[12px] max-sm:hidden", bad ? "text-destructive" : e.kind === "late_finish" ? "text-warning" : "")} title={eventKindText(e.kind)}>
          {e.kind}
        </span>
        <span className={cn("min-w-0 truncate", bad && "text-destructive", (tool || e.kind === "usage") && "font-mono text-[12px]")} title={line}>
          <span className={cn("text-muted-foreground mr-1.5 font-mono text-[11px] sm:hidden", bad && "text-destructive")}>{e.kind}</span>
          {line || <span className="text-muted-foreground">—</span>}
        </span>
      </button>
    </li>
  );
}

/** The inspector for one event: what it says in full, when, and the row as the gateway keeps it. */
function EventDetail({ e, t0 }: { e: RunEvent; t0: number }) {
  const tool = e.kind === "tool_call" || e.kind === "tool_result" ? toolParts(e.kind, e.text) : null;
  const row = JSON.stringify(e, null, 2);
  return (
    <>
      <Sec sentence title={tool?.failed ? "Tool failed" : eventKindText(e.kind)}>
        {e.kind === "state" ? (
          <p className="text-[13px]">{eventLine(e)}</p>
        ) : tool ? (
          <div className="flex flex-col gap-1.5">
            {tool.name ? <span className="font-mono text-[12.5px] font-semibold">{tool.name}</span> : null}
            <Folded text={tool.rest} mono bad={tool.failed} />
          </div>
        ) : (
          <Folded text={eventText(e.kind, e.text)} mono={e.kind === "usage"} bad={false} />
        )}
        {!e.text && e.kind !== "state" ? <p className="text-muted-foreground text-[12px]">No text.</p> : null}
      </Sec>
      <Sec sentence title="When">
        <Kv
          rows={[
            ["Number", `#${e.seq}`],
            ["Into the run", sinceText(msOf(e.time), t0)],
            ["Time", e.time ? `${clockText(e.time)} UTC` : "—"],
            ...(e.peer ? ([["Peer", <span key="p" className="font-mono break-all">{e.peer}</span>]] as [string, ReactNode][]) : []),
          ]}
        />
      </Sec>
      <Sec sentence title="Row" aside={<CopyButton text={row} className={COPY_SMALL} />}>
        <pre className={PRE}>{row}</pre>
      </Sec>
    </>
  );
}

/** An event's text, folded to a few lines when it is long. */
function Folded({ text, mono, bad }: { text: string; mono: boolean; bad: boolean }) {
  const [all, setAll] = useState(false);
  if (!text) return null;
  const long = text.length > FOLD || text.split("\n").length > 8;
  return (
    <div className="flex flex-col items-start gap-1">
      <p
        className={cn(
          "max-w-full break-words whitespace-pre-wrap",
          mono ? "font-mono text-[12px] leading-relaxed" : "text-[13px] leading-relaxed",
          bad && "text-destructive",
          long && !all && "line-clamp-6",
        )}
      >
        {text}
      </p>
      {long ? (
        <button type="button" className="text-[11.5px] text-[var(--tone-blue)] hover:underline" onClick={() => setAll((v) => !v)}>
          {all ? "Show less" : "Show all"}
        </button>
      ) : null}
    </div>
  );
}

/** How a person names an MCP transport the call log records (src/protocol/calllog.go). */
const transportText = (t: string) => (t === "http" ? "Streamable HTTP" : t === "sse" ? "SSE" : t === "stdio" ? "stdio" : t || "—");
const utf8Bytes = (s: string) => new TextEncoder().encode(s).length;
const SIDE_SESSIONS = 8;

/** What the call log keeps and for how long, as the canvas's Agent session board lists it on the left. */
function AgentLimits({ top }: { top?: boolean }) {
  const L = AGENT_LIMITS;
  const rows: [string, string][] = [
    ["Sessions", `${L.sessions} newest`],
    ["Calls", `${num(L.calls)} in all`],
    ["Arguments", `${bytesText(L.argumentBytes)} a call`],
    ["Answers", `${bytesText(L.resultBytes)} a call`],
    ["HTTP session", `ends after ${L.restMinutes} min idle`],
  ];
  return (
    <div className={cn("px-3.5 py-3", top && "border-t")}>
      <h3 className="text-[13px] font-semibold">Kept for agents</h3>
      <dl className="mt-2 grid grid-cols-[auto_1fr] gap-x-6 gap-y-1 text-[12px]">
        {rows.map(([k, v]) => (
          <Fragment key={k}>
            <dt className="text-muted-foreground">{k}</dt>
            <dd className="font-mono">{v}</dd>
          </Fragment>
        ))}
      </dl>
      <p className="text-muted-foreground mt-2 text-[11.5px] leading-[1.45]">
        Kept in memory: a restart empties it. A value whose key looks secret (a token, a password, a key) is kept as{" "}
        <span className="text-foreground font-mono">{MASKED}</span>; sign-in tools keep no text at all.
      </p>
    </div>
  );
}

/** The Agent sessions tab: every MCP session the gateway logged, the newest call first, read every 5 s. */
function AgentSessions() {
  const now = useNow();
  const r = useLoad((s) => listAgentSessions(s), "debug:agents", LIVE_EVERY);
  const d = r.data;
  return (
    <>
      <p className="text-muted-foreground max-w-[860px] text-[12.5px] leading-relaxed">
        Every MCP tool call an agent made on this gateway, per session: which tool, how long it took, what it was asked and what it
        answered. A stdio or SSE connection is one session; an HTTP client&apos;s calls are one session until it rests{" "}
        {AGENT_LIMITS.restMinutes} minutes. Only a gateway that listens on this machine keeps the log.
      </p>
      <section className={cn(CARD, "relative overflow-x-auto")}>
        {r.error && !d ? (
          <Failed error={r.error} detail={r.detail} retry={r.reload} read={agentFailure} />
        ) : !d ? (
          <Note>Loading…</Note>
        ) : !d.enabled ? (
          <Note>This gateway keeps no agent log.</Note>
        ) : !d.sessions.length ? (
          <Note>
            No agent has called a tool since the gateway started. Point an agent at its <span className="font-mono">/mcp</span> address and
            each call shows here.
          </Note>
        ) : (
          <table className={TABLE}>
            <thead>
              <tr className={HEAD}>
                <th>Client</th>
                <th>Transport</th>
                <th>Started</th>
                <th>Last call</th>
                <th className="text-right">Calls</th>
                <th className="text-right">Errors</th>
              </tr>
            </thead>
            <tbody>
              {d.sessions.map((s) => (
                <tr key={s.id} className={ROW} onClick={() => (location.hash = agentSessionAt(s.id))}>
                  <td className="max-w-[420px]">
                    <a href={agentSessionAt(s.id)} className={cn(LINK, "font-medium break-all")} onClick={(e) => e.stopPropagation()}>
                      {s.client || "Unnamed client"}
                    </a>
                    <span className="text-muted-foreground ml-2 font-mono text-[11.5px]">{s.id}</span>
                  </td>
                  <td className="whitespace-nowrap">{transportText(s.transport)}</td>
                  <td>
                    <When ts={s.start_time} now={now} />
                  </td>
                  <td>
                    <When ts={s.last_time} now={now} />
                  </td>
                  <td className="text-right tabular-nums">{num(s.calls)}</td>
                  <td className={cn("text-right tabular-nums", s.errors > 0 ? "text-destructive" : "text-muted-foreground")}>{num(s.errors)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </section>
    </>
  );
}

/** One agent session, read every 5 s while it is open. */
function AgentView({ id }: { id: string }) {
  const now = useNow();
  const r = useLoad((s) => getAgentSession(id, s), `debug:agent:${id}`, LIVE_EVERY);
  return (
    <div className="flex w-full min-w-0 flex-col gap-4 px-4 py-4">
      <Back href={debuggerAt("agents")} text="Agent sessions" />
      {r.error && !r.data ? (
        <Failed error={r.error} detail={r.detail} retry={r.reload} read={agentFailure} />
      ) : !r.data ? (
        <Note>Loading…</Note>
      ) : (
        <AgentBody s={r.data.session} calls={r.data.calls} now={now} />
      )}
    </div>
  );
}

/** The call the inspector opens on: the last one that failed, else the newest. */
function focusCall(calls: AgentCall[]): number {
  for (let i = calls.length - 1; i >= 0; i--) if (calls[i].error) return calls[i].seq;
  return calls.length ? calls[calls.length - 1].seq : 0;
}

/** A session as the canvas's Agent session board draws it: the sessions, this session's facts and what the log
 *  keeps on the left; its calls as a table in the middle; the call picked, asked and answered, on the right.
 *  `?call=<seq>` picks a call and `?call=none` closes the inspector. Below xl the call sits under the table;
 *  below lg the facts sit above it. */
function AgentBody({ s, calls, now }: { s: AgentSession; calls: AgentCall[]; now: number }) {
  const { params, set } = useHashQuery();
  const asked = params.get("call") ?? "";
  const pick = asked === "none" ? 0 : calls.some((c) => String(c.seq) === asked) ? Number(asked) : focusCall(calls);
  const picked = calls.find((c) => c.seq === pick);
  const choose = (seq: number) => set({ call: seq === pick ? "none" : String(seq) });
  const close = () => set({ call: "none" });
  const t0 = msOf(s.start_time);
  const dropped = s.calls - calls.length;
  const returned = calls.reduce((sum, c) => sum + (Number(c.result_bytes) || 0), 0);
  return (
    <>
      <AgentSide s={s} now={now} />
      <header className="flex min-w-0 items-start justify-between gap-3">
        <div className="min-w-0">
          <h1 className="text-[18px] font-semibold tracking-[-0.01em] break-all">{s.client || "Unnamed client"}</h1>
          <p className="text-muted-foreground mt-1 flex flex-wrap items-center gap-x-1.5 gap-y-1 font-mono text-[11.5px]">
            <span>session {s.id}</span>
            <CopyButton text={s.id} label="Copy id" className={COPY_SMALL} />
            <span>·</span>
            <span>{transportText(s.transport)}</span>
            {s.start_time ? (
              <>
                <span>·</span>
                <span>started {clockText(s.start_time).slice(0, 8)} UTC</span>
              </>
            ) : null}
            <span>·</span>
            <span>{plural(s.calls, "call")}</span>
          </p>
        </div>
        {s.errors > 0 ? <Pill tone="bad">{plural(s.errors, "error")}</Pill> : <Pill tone="info">No errors</Pill>}
      </header>
      <section className={cn(CARD, "lg:hidden")}>
        <h2 className="border-b px-4 py-2.5 text-[13px] font-semibold">This session</h2>
        <div className="px-4 py-3">
          <AgentFacts s={s} now={now} />
        </div>
      </section>
      <section className={cn(CARD, "min-w-0 overflow-hidden")}>
        <div className="flex flex-wrap items-baseline justify-between gap-2 border-b px-4 py-2.5">
          <h2 className="text-[13px] font-semibold">Calls</h2>
          <span className="text-muted-foreground font-mono text-[11px]">
            {dropped > 0 ? `${num(calls.length)} of ${plural(s.calls, "call")} kept` : plural(calls.length, "call")} · {bytesText(returned)} returned
            {dropped > 0 ? " by the kept calls" : ""} · reading every 5 s · times from the first call
          </span>
        </div>
        {!calls.length ? (
          <Note>The log keeps none of this session&apos;s calls: newer calls took their place.</Note>
        ) : (
          <>
            {dropped > 0 ? (
              <p className="text-muted-foreground border-b px-4 py-2 text-[12px]">
                The first {plural(dropped, "call")} of this session {dropped === 1 ? "is" : "are"} no longer kept: the log keeps{" "}
                {num(AGENT_LIMITS.calls)} calls in all, the newest.
              </p>
            ) : null}
            <div role="row" className={cn(CALL_GRID, "text-muted-foreground border-b py-2 text-[12px]")}>
              <span role="columnheader">#</span>
              <span role="columnheader">Time</span>
              <span role="columnheader">Tool</span>
              <span role="columnheader" className="max-md:hidden">
                Arguments
              </span>
              <span role="columnheader" className="max-md:hidden">
                Answer
              </span>
              <span role="columnheader">Result</span>
              <span role="columnheader" className="text-right max-md:hidden">
                Size
              </span>
            </div>
            <ol role="rowgroup">
              {calls.map((c) => (
                <CallRow key={c.seq} c={c} t0={t0} picked={c.seq === pick} onPick={choose} />
              ))}
            </ol>
          </>
        )}
      </section>
      {picked ? (
        <section className={cn(CARD, "overflow-hidden xl:hidden")}>
          <div className="flex items-center justify-between gap-2 border-b px-4 py-2.5">
            <h2 className="min-w-0 truncate text-[13px] font-semibold">
              Call {picked.seq} · {picked.tool}
            </h2>
            <button type="button" onClick={close} className="text-muted-foreground hover:text-foreground text-[12px]">
              Close
            </button>
          </div>
          <CallDetail c={picked} t0={t0} />
        </section>
      ) : null}
      {picked ? (
        <RightPanel>
          <InspectorHead sentence title={`Call ${picked.seq} · ${picked.tool}`} onClose={close} />
          <CallDetail c={picked} t0={t0} />
        </RightPanel>
      ) : null}
    </>
  );
}

/** The calls table's columns: number, time since the first call, tool, arguments and answer (from md),
 *  result, size (from md). */
const CALL_GRID =
  "grid grid-cols-[28px_56px_minmax(0,1fr)_48px] items-baseline gap-x-3 px-4 md:grid-cols-[32px_64px_minmax(0,160px)_minmax(0,1fr)_minmax(0,1fr)_48px_64px]";

function CallRow({ c, t0, picked, onPick }: { c: AgentCall; t0: number; picked: boolean; onPick: (seq: number) => void }) {
  const bad = !!c.error;
  const quiet = keepsNoText(c.tool);
  const args = argsLine(c.arguments);
  const answer = answerSummary(c);
  return (
    <li role="row" aria-selected={picked}>
      <button
        type="button"
        onClick={() => onPick(c.seq)}
        className={cn(
          CALL_GRID,
          "hover:bg-accent/50 w-full border-b py-2 text-left text-[12.5px]",
          picked && "bg-warning/10 shadow-[inset_3px_0_0_var(--color-warning)] hover:bg-warning/15",
        )}
      >
        <span className="text-muted-foreground font-mono text-[11.5px] tabular-nums">{c.seq}</span>
        <span className="text-muted-foreground font-mono text-[11.5px] tabular-nums" title={c.time ? `${clockText(c.time)} UTC` : undefined}>
          {sinceText(msOf(c.time), t0)}
        </span>
        <span className={cn("min-w-0 truncate font-mono text-[12px] font-medium", bad && "text-destructive")} title={c.tool}>
          {c.tool}
        </span>
        <span className="text-muted-foreground min-w-0 truncate font-mono text-[11.5px] max-md:hidden" title={args || undefined}>
          {quiet ? "not kept" : args || "—"}
        </span>
        <span className={cn("min-w-0 truncate font-mono text-[11.5px] max-md:hidden", bad ? "text-destructive" : "text-muted-foreground")} title={answer || undefined}>
          {quiet && !bad ? "not kept" : answer || "—"}
        </span>
        <span className={cn("font-mono text-[11.5px]", bad ? "text-destructive font-medium" : "text-muted-foreground")}>{bad ? "failed" : "ok"}</span>
        <span className="text-muted-foreground text-right font-mono text-[11.5px] tabular-nums max-md:hidden">{bytesText(Number(c.result_bytes) || 0)}</span>
      </button>
    </li>
  );
}

/** A JSON or text block in an inspector: it wraps at spaces, and breaks a word only when the word is longer
 *  than a line. */
const PRE = "bg-muted/40 max-h-[360px] overflow-auto rounded-md border p-3 font-mono text-[11.5px] leading-relaxed whitespace-pre-wrap [overflow-wrap:anywhere]";

/** The inspector for one call: what the agent asked, what the gateway answered, when, and what the log left out. */
function CallDetail({ c, t0 }: { c: AgentCall; t0: number }) {
  const quiet = keepsNoText(c.tool);
  const args = indentJSON(hideLocal(c.arguments), c.arguments_cut);
  const result = indentJSON(hideLocal(c.result), c.result_cut);
  const size = Number(c.result_bytes) || 0;
  const kept = utf8Bytes(c.result);
  const masked = maskedCount(c.arguments) + maskedCount(c.result);
  const out: string[] = [];
  if (quiet) out.push("The arguments and the answer: sign-in tools keep neither.");
  if (masked) out.push(`${plural(masked, "value")} masked: ${masked === 1 ? "its key looks" : "their keys look"} secret.`);
  if (c.arguments_cut) out.push(`The arguments past the first ${bytesText(AGENT_LIMITS.argumentBytes)}.`);
  if (c.result_cut && c.result) out.push(`The answer past the first ${bytesText(AGENT_LIMITS.resultBytes)}: ${bytesText(Math.max(0, size - kept))} not kept.`);
  if (c.result_cut && !c.result) out.push(`The whole answer: at ${bytesText(size)} it is too big to mask, so only its size is kept.`);
  return (
    <>
      <Sec sentence title="Request" aside={c.arguments ? <CopyButton text={args} className={COPY_SMALL} /> : undefined}>
        {quiet ? (
          <p className="text-muted-foreground text-[12px]">Not kept: sign-in tools keep no text.</p>
        ) : c.arguments ? (
          <pre className={PRE}>{args}</pre>
        ) : (
          <p className="text-muted-foreground text-[12px]">No arguments.</p>
        )}
        {c.arguments_cut ? <p className="text-muted-foreground mt-1.5 text-[11.5px]">Cut at {bytesText(AGENT_LIMITS.argumentBytes)}.</p> : null}
      </Sec>
      <Sec
        sentence
        title={c.error ? "Failed" : "Response"}
        aside={
          c.result_cut && c.result ? (
            <span className="text-muted-foreground font-mono text-[11px]">
              kept {bytesText(kept)} of {bytesText(size)}
            </span>
          ) : c.result ? (
            <CopyButton text={result} className={COPY_SMALL} />
          ) : undefined
        }
      >
        {c.error ? <p className="text-destructive mb-2 font-mono text-[12.5px] break-words whitespace-pre-wrap">{hideLocal(c.error)}</p> : null}
        {quiet ? (
          <p className="text-muted-foreground text-[12px]">Not kept: sign-in tools keep no text.</p>
        ) : c.result ? (
          <pre className={PRE}>{result}</pre>
        ) : c.result_cut ? (
          <p className="text-muted-foreground text-[12px]">Not kept: at {bytesText(size)} the answer is too big to mask.</p>
        ) : !c.error ? (
          <p className="text-muted-foreground text-[12px]">No answer text.</p>
        ) : null}
        {c.result_cut && c.result ? (
          <div className="mt-1.5">
            <CopyButton text={result} label="Copy kept part" className={COPY_SMALL} />
          </div>
        ) : null}
      </Sec>
      <Sec sentence title="When">
        <Kv
          rows={[
            ["Number", `#${c.seq}`],
            ["Into the session", sinceText(msOf(c.time), t0)],
            ["Time", c.time ? `${clockText(c.time)} UTC` : "—"],
            ["Took", Number(c.duration_ms) >= 1 ? tookText(Number(c.duration_ms)) : "under 1 ms"],
            ["Answer size", bytesText(size)],
          ]}
        />
      </Sec>
      <Sec sentence title="Kept out of the log">
        {out.length ? (
          <ul className="flex list-disc flex-col gap-1 pl-4 text-[12.5px] leading-relaxed">
            {out.map((t) => (
              <li key={t}>{t}</li>
            ))}
          </ul>
        ) : (
          <p className="text-[12.5px]">Nothing: the call is kept whole.</p>
        )}
      </Sec>
    </>
  );
}

/** The left panel of a session: the newest sessions (this one marked), this session's facts and what the log keeps. */
function AgentSide({ s, now }: { s: AgentSession; now: number }) {
  const r = useLoad((sig) => listAgentSessions(sig), "debug:agents", LIVE_EVERY);
  const list = (r.data?.sessions ?? []).slice(0, SIDE_SESSIONS);
  return (
    <LeftPanel>
      <div className="flex items-baseline justify-between gap-2 px-3.5 pt-3.5 pb-2">
        <h3 className="text-[13px] font-semibold">Agent sessions</h3>
        <a href={debuggerAt("agents")} className={cn(LINK, "text-[12px]")}>
          All sessions
        </a>
      </div>
      {list.length ? (
        <ul className="grid grid-cols-[minmax(0,1fr)] gap-0.5 px-2 pb-3">
          {list.map((v) => (
            <li key={v.id}>
              <a href={agentSessionAt(v.id)} aria-current={v.id === s.id ? "true" : undefined} className={cn(SIDE_ROW, "flex-col items-stretch gap-1")}>
                <span className="min-w-0 truncate text-[12.5px] font-medium" title={v.client}>
                  {v.client || "Unnamed client"}
                </span>
                <span className="text-muted-foreground flex min-w-0 items-center gap-2 font-mono text-[11px]">
                  <span>{plural(v.calls, "call")}</span>
                  {v.errors > 0 ? <span className="text-destructive">{plural(v.errors, "error")}</span> : null}
                  <span className="ml-auto shrink-0">
                    <When ts={v.last_time} now={now} />
                  </span>
                </span>
              </a>
            </li>
          ))}
        </ul>
      ) : (
        <p className="text-muted-foreground px-3.5 pb-3 text-[12px]">{r.error ? "The sessions could not be read." : r.data ? "No sessions." : "Loading…"}</p>
      )}
      <div className="border-t px-3.5 py-3">
        <h3 className="mb-2 text-[13px] font-semibold">This session</h3>
        <AgentFacts s={s} now={now} />
      </div>
      <AgentLimits top />
    </LeftPanel>
  );
}

function AgentFacts({ s, now }: { s: AgentSession; now: number }) {
  return (
    <Facts
      sans
      wrap
      rows={[
        ["Client", <span key="c" className="break-all">{s.client || "—"}</span>],
        ["Transport", transportText(s.transport)],
        ["Started", <When key="s" ts={s.start_time} now={now} />],
        ["Last call", <When key="l" ts={s.last_time} now={now} />],
        ["Calls", num(s.calls)],
        ["Errors", s.errors > 0 ? <span key="e" className="text-destructive">{num(s.errors)}</span> : "0"],
      ]}
    />
  );
}

/** A trace as the canvas's Telemetry board draws it: the services in it and how long ahto keeps data on the
 *  left; the trace's spans as a waterfall and the logs that carry its id in the middle; the span the trace
 *  turns on (the one that threw, else the deepest failure, else the root) in the inspector on the right.
 *  `?span=<id>` picks another span and `?span=none` closes the inspector. Below xl the span sits under the
 *  waterfall; below lg the left panel gives way to the Back link. */
function TraceView({ id }: { id: string }) {
  const now = useNow();
  const { params, set } = useHashQuery();
  const r = useLoad((s) => getTrace(id, s), `debug:trace:${id}`);
  const t = useLoad((s) => listTargets(s), "debug:targets", EVERY);
  const spans = r.data?.spans ?? [];
  const logs = r.data?.logs ?? [];
  const bars = useMemo(() => waterfall(r.data?.spans ?? []), [r.data]);
  const asked = params.get("span") ?? "";
  const pick = asked === "none" ? "" : bars.some((b) => b.span.span_id === asked) ? asked : focusOf(bars);
  const picked = bars.find((b) => b.span.span_id === pick)?.span;
  const s = r.data?.summary;
  const length = s ? int(s.duration_us) : 0;
  const t0 = Math.min(...spans.map((x) => usOf(x.start)).filter((n) => !Number.isNaN(n)));
  const names = useMemo(() => new Map(spans.map((x) => [x.span_id, x.name])), [spans]);
  const choose = (sid: string) => set({ span: sid === pick ? "none" : sid });
  const close = () => set({ span: "none" });
  return (
    <div className="flex w-full min-w-0 flex-col gap-4 px-4 py-4">
      <Back href={debuggerAt("traces", s?.service ? { service: s.service } : {})} text={s?.service ? `Traces from ${s.service}` : "Traces"} />
      {r.data ? (
        <DebugSide
          d={t.data}
          current={s?.service ?? ""}
          href={(v) => debuggerAt("traces", { service: v })}
          rows={servicesOf(spans).map((v) => ({
            key: v.service,
            text: v.service,
            tone: v.errors ? "bad" : "ok",
            aside: plural(v.spans, "span"),
            title: `${plural(v.spans, "span")} in this trace${v.errors ? `, ${num(v.errors)} failed` : ""}. Open the traces from ${v.service}.`,
          }))}
        />
      ) : null}
      {r.error && !r.data ? (
        <Failed error={r.error} detail={r.detail} retry={r.reload} />
      ) : !r.data || !s ? (
        <Note>Loading…</Note>
      ) : (
        <>
          <header className="min-w-0">
            <h1 className="flex flex-wrap items-baseline gap-x-2 text-[18px] font-semibold tracking-[-0.01em]">
              <span className="min-w-0 font-mono break-all">{s.root || id}</span>
              <span className="text-muted-foreground text-[14px] font-normal">on {s.service || "an unnamed service"}</span>
            </h1>
            <p className="text-muted-foreground mt-1 flex flex-wrap items-baseline gap-x-1.5 font-mono text-[11.5px]">
              <span title={s.version || undefined}>build {s.version ? shortRef(s.version) : "not reported"}</span>
              <span>·</span>
              <span>started {clockText(s.start).slice(0, 8)} UTC,</span>
              <When ts={s.start} now={now} />
            </p>
            {s.error && s.error_message ? <p className="text-destructive mt-2 font-mono text-[12.5px] break-words">{s.error_message}</p> : null}
          </header>
          <section className={cn(CARD, "overflow-hidden")}>
            <TraceHead id={id} bars={bars} length={length} start={s.start} />
            {bars.length ? (
              <div className="overflow-x-auto">
                <Waterfall bars={bars} length={length} pick={pick} onPick={choose} />
              </div>
            ) : (
              <Note>The trace has no spans yet. Spans arrive in batches, so a trace can be read before all of them are in.</Note>
            )}
            <Legend bars={bars} />
          </section>
          {picked ? (
            <section className={cn(CARD, "overflow-hidden xl:hidden")}>
              <div className="flex items-center justify-between gap-2 border-b px-4 py-2.5">
                <h2 className="min-w-0 truncate text-[13px] font-semibold">Span · {picked.name}</h2>
                <button type="button" onClick={close} className="text-muted-foreground hover:text-foreground text-[12px]">
                  Close
                </button>
              </div>
              <SpanDetail span={picked} t0={t0} logs={logs} version={s.version} />
            </section>
          ) : null}
          <TraceLogs logs={logs} names={names} pick={pick} onPick={(sid) => set({ span: sid })} />
          <Intake d={t.data} />
          {picked ? (
            <RightPanel>
              <InspectorHead sentence title={`Span · ${picked.name}`} onClose={close} />
              <SpanDetail span={picked} t0={t0} logs={logs} version={s.version} />
            </RightPanel>
          ) : null}
        </>
      )}
    </div>
  );
}

/** The trace card's head: its id, how long it took and how many spans, and the root's outcome. */
function TraceHead({ id, bars, length, start }: { id: string; bars: Bar[]; length: number; start: string | null }) {
  const errors = bars.filter((b) => b.span.error).length;
  const status = bars[0] ? httpStatusOf(bars[0].span) : "";
  const bad = errors > 0 || Number(status) >= 500;
  const tag = status ? (errors ? `${status} · ${plural(errors, "error")}` : status) : errors ? plural(errors, "error") : "ok";
  return (
    <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1 border-b px-3.5 py-2.5">
      <span className="text-[12px] font-semibold">Trace</span>
      <span className="min-w-0 truncate font-mono text-[12px]" title={id}>
        {id}
      </span>
      <CopyButton text={id} className={COPY_SMALL} />
      <span className="text-muted-foreground font-mono text-[11px] tabular-nums">
        {usText(length)} · {plural(bars.length, "span")} · {clockText(start)}
      </span>
      <span className="ml-auto">
        <Pill square tone={bad ? "bad" : "live"} title={status ? "The root span's HTTP status, and the spans that failed" : "Spans that ended with an error"}>
          {tag}
        </Pill>
      </span>
    </div>
  );
}

const BAR: Record<SpanSort, string> = {
  in: "bg-[var(--tone-blue)]",
  db: "bg-[var(--tone-teal)]",
  out: "bg-[var(--tone-green)]",
  error: "bg-destructive",
};
const SORT_TEXT: Record<SpanSort, string> = { in: "in the service", db: "database call", out: "call to another service", error: "ended with an error" };
const WATERFALL = "grid grid-cols-[minmax(0,1.5fr)_96px_minmax(0,1.3fr)_64px] items-center gap-x-3 px-3.5";

/** The spans in tree order, each a bar on the trace's time line. A row picks its span. */
export function Waterfall({ bars, length, pick, onPick }: { bars: Bar[]; length: number; pick: string; onPick: (id: string) => void }) {
  return (
    <div className="min-w-[640px] text-[12.5px]">
      <div className={cn(WATERFALL, "text-muted-foreground border-b py-2 text-[11px]")}>
        <span>Span</span>
        <span>Service</span>
        <span className="flex justify-between font-mono tabular-nums">
          <span>0</span>
          <span>{usText(length / 2)}</span>
          <span>{usText(length)}</span>
        </span>
        <span className="text-right">Time</span>
      </div>
      <ul aria-label="Spans">
        {bars.map(({ span, depth, left, width }) => (
          <li key={span.span_id}>
            <button
              type="button"
              aria-pressed={span.span_id === pick}
              onClick={() => onPick(span.span_id)}
              title={`${span.name} · ${SORT_TEXT[spanSort(span)]}`}
              className={cn(WATERFALL, "hover:bg-accent/50 aria-pressed:bg-accent w-full border-b py-[7px] text-left last:border-b-0")}
            >
              <span className={cn("min-w-0 truncate", span.error && "text-destructive font-semibold")} style={{ paddingLeft: `${depth * 14}px` }}>
                {span.name || "(no name)"}
              </span>
              <span className="text-muted-foreground truncate font-mono text-[11.5px]">{span.service}</span>
              <span className="relative h-2.5">
                <span className="bg-border absolute inset-y-[-6px] left-1/2 w-px" />
                <span className={cn("absolute inset-y-0 rounded-[3px]", BAR[spanSort(span)])} style={{ left: `${left * 100}%`, width: `max(3px, ${width * 100}%)` }} />
              </span>
              <span className="text-right font-mono text-[11.5px] tabular-nums">{usText(int(span.duration_us))}</span>
            </button>
          </li>
        ))}
      </ul>
    </div>
  );
}

/** What the bar colours mean, for the kinds of span this trace has. */
export function Legend({ bars }: { bars: Bar[] }) {
  const sorts = (["in", "db", "out", "error"] as SpanSort[]).filter((k) => bars.some((b) => spanSort(b.span) === k));
  if (sorts.length < 2) return null;
  return (
    <div className="text-muted-foreground flex flex-wrap gap-x-4 gap-y-1 border-t px-3.5 py-2 text-[11.5px]">
      {sorts.map((k) => (
        <span key={k} className="inline-flex items-center gap-1.5">
          <span className={cn("h-2 w-3 rounded-[2px]", BAR[k])} />
          {SORT_TEXT[k]}
        </span>
      ))}
    </div>
  );
}

const LEVEL_TEXT = { bad: "text-destructive", warn: "text-warning", info: "text-[var(--tone-blue)]", muted: "text-muted-foreground" } as const;

/** The log records that carry this trace's id, in time order, each naming the span that wrote it. */
function TraceLogs({ logs, names, pick, onPick }: { logs: LogRecord[]; names: Map<string, string>; pick: string; onPick: (id: string) => void }) {
  return (
    <section className={cn(CARD, "overflow-hidden")}>
      <div className="flex flex-wrap items-baseline justify-between gap-x-4 gap-y-0.5 border-b px-3.5 py-2.5">
        <h2 className="text-[13px] font-semibold">Logs with this trace id</h2>
        <span className="text-muted-foreground font-mono text-[11px]">OTLP logs · trace_id and span_id on each record</span>
      </div>
      {logs.length ? (
        <ul>
          {logs.map((l, i) => (
            <li
              key={`${l.time}|${l.span_id}|${i}`}
              className={cn(
                "grid grid-cols-[88px_44px_minmax(0,1fr)] gap-x-3 gap-y-0.5 border-b px-3.5 py-2 text-[12.5px] last:border-b-0 md:grid-cols-[88px_44px_minmax(0,1fr)_minmax(0,240px)]",
                l.span_id && l.span_id === pick && "bg-accent/50",
              )}
            >
              <span className="text-muted-foreground font-mono text-[11.5px] tabular-nums">{clockText(l.time)}</span>
              <span className={cn("font-mono text-[11px] font-semibold", LEVEL_TEXT[severityTone(l.severity)])}>{l.severity || "—"}</span>
              <span className="min-w-0 font-mono text-[12px] break-words whitespace-pre-wrap">{l.body}</span>
              <span className="col-start-3 flex min-w-0 flex-wrap items-baseline gap-x-2 md:col-start-auto md:justify-end">
                {l.span_id ? (
                  <button type="button" className={cn(LINK, "max-w-full truncate text-[12px]")} onClick={() => onPick(l.span_id)} title={`Span ${l.span_id}`}>
                    {names.get(l.span_id) || l.span_id.slice(0, 8)}
                  </button>
                ) : null}
                <CodeLink code={l.code} />
              </span>
            </li>
          ))}
        </ul>
      ) : (
        <p className="text-muted-foreground px-3.5 py-3 text-[12.5px] leading-[1.55]">
          No log record carries this trace id. A log joins its trace when the logger is given the request's context, so the record gets the active span's
          trace_id and span_id: with OpenTelemetry's slog bridge, log with <span className="text-foreground font-mono">slog.InfoContext(ctx, …)</span>.
        </p>
      )}
    </section>
  );
}

/** The line under the page: whether the gateway is taking OTLP, and how long it keeps it. */
function Intake({ d }: { d: Targets | null }) {
  if (!d) return null;
  return (
    // From lg up the left panel's Sources and Kept for say this.
    <p className="text-muted-foreground flex flex-wrap items-center gap-x-2 gap-y-1 font-mono text-[11.5px] lg:hidden">
      <Dot tone={d.ingest_on ? "ok" : "idle"} />
      <span>{d.ingest_on ? `OTLP/HTTP receiving on ${d.ingest_address}` : "OTLP intake is off"}</span>
      <span>·</span>
      <span>kept {plural(d.retention_days, "day")}</span>
    </p>
  );
}

/** One span: whether it failed and why, its OpenTelemetry attributes and events, the logs it wrote, and the
 *  line of code that made it, opened at the build that ran. */
export function SpanDetail({ span, t0, logs, version }: { span: Span; t0: number; logs: LogRecord[]; version: string }) {
  const at = usOf(span.start);
  const mine = logs.filter((l) => l.span_id === span.span_id);
  const href = codeHref(span.code);
  const where = placeText(span.code?.path ?? "", span.code?.line ?? 0);
  return (
    <>
      <Sec sentence title="Status">
        <div className="flex items-start gap-2">
          <Pill square tone={span.error ? "bad" : "live"}>
            {span.error ? "Error" : "Ok"}
          </Pill>
          <span className={cn("min-w-0 pt-px font-mono text-[12px] break-words", span.error ? "text-destructive" : "text-muted-foreground")}>
            {span.status_message || (span.error ? "No status message." : "Ended without an error.")}
          </span>
        </div>
        <div className="mt-3">
          <Kv
            rows={[
              ["Service", span.service || "—"],
              ["Kind", span.kind || "—"],
              ["Started", Number.isNaN(at) || !Number.isFinite(t0) ? "—" : `+${usText(at - t0)} into the trace`],
              ["Took", usText(int(span.duration_us))],
              [
                "Span id",
                <span className="flex items-center gap-1.5">
                  <span className="min-w-0 truncate font-mono text-[12px]">{span.span_id}</span>
                  <CopyButton text={span.span_id} className={COPY_SMALL} />
                </span>,
              ],
            ]}
          />
        </div>
      </Sec>
      <Sec sentence title="Go deeper">
        {href && span.code ? (
          <div className="grid gap-1 text-[12.5px]">
            <a href={href} className={LINK}>
              Open the code at {shortRef(span.code.commit || "HEAD")}
            </a>
            <span className="text-muted-foreground font-mono text-[11.5px] break-all">
              {where}
              {span.code.function ? ` · ${funcText(span.code.function)}` : ""}
            </span>
            {span.code.modified ? <span className="text-[12px] text-[var(--tone-amber,inherit)]">Built from a checkout with changes: the lines may not match.</span> : null}
          </div>
        ) : span.code?.path ? (
          <p className="text-muted-foreground text-[12px] leading-[1.5]">
            The span names <span className="text-foreground font-mono">{where}</span>, but build{" "}
            <span className="text-foreground font-mono">{version || "(none)"}</span> is not a commit in the lake, so it cannot be opened. Set{" "}
            <span className="text-foreground font-mono">service.version</span> to the commit the service was built from, and add its repository to the lake.
          </p>
        ) : (
          <p className="text-muted-foreground text-[12px] leading-[1.5]">
            The span has no <span className="text-foreground font-mono">code.file.path</span> or <span className="text-foreground font-mono">code.filepath</span>{" "}
            attribute, so there is no line to open.
          </p>
        )}
        <p className="text-muted-foreground mt-2.5 text-[11.5px] leading-[1.5]">
          <span className="font-mono">service.version</span> names the build. ahto opens the code at that commit, with blame and history.
        </p>
      </Sec>
      <Sec sentence title="Attributes" aside={<span className="text-muted-foreground font-mono text-[11px]">OpenTelemetry</span>}>
        {span.attributes.length ? (
          <Facts keys rows={attrRows(span.attributes, span.code)} />
        ) : (
          <p className="text-muted-foreground text-[12px]">The span has no attributes.</p>
        )}
      </Sec>
      {span.events.length ? (
        <Sec sentence title={`Events · ${span.events.length}`}>
          <ul className="grid gap-2.5 text-[12.5px]">
            {span.events.map((e, i) => {
              const et = usOf(e.time);
              return (
                <li key={i}>
                  <div className="flex items-baseline justify-between gap-2">
                    <span className={cn("font-mono text-[12px] font-medium", e.name === "exception" && "text-destructive")}>{e.name}</span>
                    <span className="text-muted-foreground font-mono text-[11px]">{Number.isNaN(et) || Number.isNaN(at) ? "" : `+${usText(et - at)}`}</span>
                  </div>
                  {e.attributes.length ? (
                    <div className="mt-1">
                      <Facts keys rows={attrRows(e.attributes, span.code)} />
                    </div>
                  ) : null}
                </li>
              );
            })}
          </ul>
        </Sec>
      ) : null}
      <Sec sentence title={`Logs from this span · ${mine.length}`}>
        {mine.length ? (
          <ul className="grid gap-1.5 text-[12px]">
            {mine.map((l, i) => (
              <li key={i} className="flex items-baseline gap-2">
                <span className={cn("font-mono text-[11px] font-semibold", LEVEL_TEXT[severityTone(l.severity)])}>{l.severity || "—"}</span>
                <span className="min-w-0 font-mono break-words">{l.body}</span>
              </li>
            ))}
          </ul>
        ) : (
          <p className="text-muted-foreground text-[12px]">The span wrote no log record.</p>
        )}
      </Sec>
    </>
  );
}

type CrashTab = "panic" | "goroutines";

/** A crash group as the canvas's Crash board draws it: the service's other crashes on the left, the panic with
 *  the code around the line that broke (or every goroutine, grouped by stack) in the middle, and the inspector,
 *  Where it broke, on the right. Below xl the inspector's facts sit under the panic; below lg the list gives way
 *  to the Back link. */
function CrashView({ id }: { id: string }) {
  const now = useNow();
  const { params, set } = useHashQuery();
  const tab: CrashTab = params.get("view") === "goroutines" ? "goroutines" : "panic";
  const r = useLoad((s) => getCrash(id, s), `debug:crash:${id}`);
  const c = r.data;
  const s = c?.summary ?? null;
  const total = c ? c.groups.reduce((n, g) => n + g.count, 0) : 0;
  const since = useSince(s?.service ?? "", s?.version ?? "", crashTop(c)?.code);
  return (
    <div className="flex w-full min-w-0 flex-col gap-4 px-4 py-4">
      <Back href={debuggerAt("crashes", s?.service ? { service: s.service } : {})} text={s?.service ? `Crashes from ${s.service}` : "Crashes"} />
      {s?.service ? <CrashList service={s.service} current={s} now={now} /> : null}
      {r.error && !c ? (
        <Failed error={r.error} detail={r.detail} retry={r.reload} />
      ) : !c ? (
        <Note>Loading…</Note>
      ) : (
        <>
          <div className={cn("flex flex-wrap items-end justify-between gap-x-4", TAB_LINE)}>
            <TabNav
              label="Crash"
              line={false}
              current={tab}
              tabs={[
                { key: "panic", href: crashAt(id), text: "Panic" },
                { key: "goroutines", href: `${crashAt(id)}?view=goroutines`, text: "Goroutines", count: total },
              ]}
            />
            <span className="text-muted-foreground pb-2.5 font-mono text-[11.5px] whitespace-nowrap">
              {s?.service}
              {s?.version ? ` · build ${shortRef(s.version)}` : ""}
              {s?.last_seen ? ` · ${clockText(s.last_seen).slice(0, 8)}` : ""}
            </span>
          </div>
          {tab === "panic" ? <PanicTab c={c} now={now} since={since} /> : <GoroutinesTab c={c} params={params} set={set} />}
          <RightPanel>
            <InspectorHead sentence />
            <WhereItBroke c={c} now={now} since={since} />
          </RightPanel>
        </>
      )}
    </div>
  );
}

/** The service's crashes in the last day, the open one marked: the canvas's left panel. */
function CrashList({ service, current, now }: { service: string; current: CrashSummary; now: number }) {
  const r = useLoad((sig) => listCrashes({ service, since: sinceOf("1d", Date.now()), page_size: PAGE }, sig), `debug:crashes:${service}:1d`, EVERY);
  const listed = r.data?.crashes ?? [];
  const rows = listed.some((k) => k.id === current.id) ? listed : [current, ...listed];
  return (
    <LeftPanel>
      <div className="flex items-baseline justify-between gap-2 px-3.5 pt-3.5 pb-2">
        <h3 className="text-[13px] font-semibold">Crashes</h3>
        <span className="text-muted-foreground font-mono text-[11px]">last 24 h</span>
      </div>
      {r.error && !r.data ? <p className="text-muted-foreground px-3.5 text-[12px]">{readFailure(r.error, r.detail).title}</p> : null}
      <ul className="grid grid-cols-[minmax(0,1fr)] gap-0.5 px-2 pb-3">
        {rows.map((k) => (
          <li key={k.id}>
            <a
              href={crashAt(k.id)}
              aria-current={k.id === current.id ? "page" : undefined}
              title={k.panic}
              className="hover:bg-accent/60 aria-[current=page]:bg-accent block rounded-md px-2 py-1.5"
            >
              <span className="flex items-baseline justify-between gap-2">
                <span className="min-w-0 truncate font-mono text-[12px] font-medium">{k.top ? funcText(k.top.function) : "panic"}</span>
                <span className="text-muted-foreground font-mono text-[11px] tabular-nums" title={`${plural(k.count, "time")}`}>
                  {num(k.count)}×
                </span>
              </span>
              <span className="text-destructive block truncate text-[11.5px]">{k.panic}</span>
              <span className="text-muted-foreground block truncate font-mono text-[11px]">
                {k.version ? shortRef(k.version) : "no build"} · <When ts={k.last_seen} now={now} />
              </span>
            </a>
          </li>
        ))}
      </ul>
      {listed.length === 1 && listed[0].id === current.id ? (
        <p className="text-muted-foreground px-3.5 pb-3 text-[12px] leading-[1.5]">No other crash from {service} in the last 24 hours.</p>
      ) : null}
    </LeftPanel>
  );
}

/** The frame that broke: the summary's, else the crashing goroutine's first. */
const crashTop = (c: Crash | null | undefined) => c?.summary?.top ?? c?.crashing?.frames[0] ?? null;

function PanicTab({ c, now, since }: { c: Crash; now: number; since: SinceState }) {
  const s = c.summary;
  const top = crashTop(c);
  const g = c.crashing;
  const firstSeen = clockText(s?.first_seen).slice(0, 8);
  const seen = !s ? "" : s.count > 1 ? `first seen ${firstSeen}, ${num(s.count)} times since` : `seen once, at ${firstSeen}`;
  const fresh = useNewLines(since, top?.code);
  return (
    <>
      <header className="border-destructive/25 bg-destructive/[0.06] rounded-lg border px-4 py-3">
        <div className="flex items-start gap-2.5">
          <span className="pt-px">
            <Pill square tone="bad">
              panic
            </Pill>
          </span>
          <h1 className="text-destructive min-w-0 font-mono text-[15px] leading-[22px] font-semibold break-words">{s?.panic || "panic"}</h1>
        </div>
        <p className="text-muted-foreground mt-1 flex flex-wrap items-baseline gap-x-1.5 text-[12.5px]">
          {g ? (
            <span>
              goroutine {g.id} [{g.state}]
            </span>
          ) : null}
          {top ? (
            <>
              <span>· in</span>
              <span className="text-foreground font-mono text-[12px]">{funcText(top.function)}</span>
              <span>at</span>
              <CodeLink code={top.code} file={top.file} line={top.line} />
            </>
          ) : null}
          {seen ? <span>· {seen}</span> : null}
        </p>
      </header>
      <section className="grid gap-3 xl:hidden">
        <div className={cn(CARD, "px-4 py-3.5")}>
          <BrokeFacts c={c} now={now} />
        </div>
      </section>
      {top?.code && codeHref(top.code) ? (
        <Excerpt
          code={top.code}
          notes={fresh}
          after={s?.panic ? <span className="text-destructive/80 ml-6 font-sans text-[11.5px] italic">{panicNote(s.panic)}</span> : undefined}
        />
      ) : (
        <NotInLake version={s?.version ?? ""} />
      )}
      <section className={cn(CARD, "overflow-hidden empty:hidden xl:hidden")}>
        <ChangedSinceCard since={since} service={s?.service ?? ""} version={s?.version ?? ""} now={now} />
      </section>
      <StackAndRaw c={c} />
    </>
  );
}

/** The lines around the one that broke (or that a probe watched), read from the lake at the build's commit and
 *  highlighted. `probe` marks the line in the warning colour and says "the build that ran"; `after` is written
 *  beside the line. `full` shows the whole file (up to 1,000 lines either side), scrolled to the line, with a dot
 *  beside the first line of the function it is in. `vars` are a hit's values, written beside the lines that set
 *  them (placeValues); `notes` are words for other lines, such as "new in <commit>". `focus` names what the line
 *  stands for (a recording's step): when it changes the line comes back into view even if the line is the same. */
function Excerpt({
  code,
  probe,
  after,
  full,
  vars,
  notes,
  focus = "",
}: {
  code: CodeRef;
  probe?: boolean;
  after?: ReactNode;
  full?: boolean;
  vars?: [string, string][];
  notes?: Map<number, string>;
  focus?: string;
}) {
  const repoName = useRepoName();
  const { start, end } = excerptOf(code.line, full ? 1000 : 10);
  const r = useLoad(() => getFileLines(code.repository, code.commit, code.path, start, end), `debug:excerpt:${code.repository}:${code.commit}:${code.path}:${start}`);
  const lang = codeLang(code.path);
  const ready = useLanguage(lang);
  const text = r.data?.text ?? "";
  const lines = useMemo(() => (text ? codeLines(text.replace(/\n$/, ""), lang) : []), [text, lang, ready]);
  const raw = useMemo(() => (text ? text.replace(/\n$/, "").split("\n") : []), [text]);
  const placed = useMemo(() => (vars?.length ? placeValues(raw, start, code.line, vars) : null), [raw, start, code.line, vars]);
  const fn = useMemo(() => {
    if (!full || !raw.length) return 0;
    const f = funcStart(raw, start, code.line);
    return f.isFunc ? f.line : 0;
  }, [full, raw, start, code.line]);
  const box = useKeepInView("[data-hit]", "y", full ? `${code.path}:${code.line}:${focus}` : "");
  const parts = code.path.split("/");
  const href = codeHref(code);
  return (
    <section className={cn(CARD, "overflow-hidden")}>
      <div className="flex flex-wrap items-baseline justify-between gap-x-4 gap-y-1 border-b px-4 py-2.5 text-[12.5px]">
        <span className="min-w-0 font-mono text-[12px] break-all">
          <span className="text-muted-foreground">{repoName(code.repository)}</span>
          {parts.map((p, i) => (
            <span key={i}>
              <span className="text-muted-foreground"> / </span>
              <span className={i === parts.length - 1 ? "font-semibold" : "text-muted-foreground"}>{p}</span>
            </span>
          ))}
        </span>
        <span className="text-muted-foreground font-mono text-[11.5px]">
          at {shortRef(code.commit)}, the build that {probe ? "ran" : "crashed"}
          {code.modified ? <span className="text-[var(--tone-amber,inherit)]"> · built with local changes, lines may differ</span> : null}
        </span>
      </div>
      {r.error && !r.data ? (
        <p className="text-muted-foreground px-4 py-3 text-[12.5px]">
          The lake could not read {placeText(code.path, 0)} at {shortRef(code.commit)}: {readFailure(r.error, r.detail).title}
        </p>
      ) : !r.data ? (
        <p className="text-muted-foreground px-4 py-3 text-[12.5px]">Reading the file…</p>
      ) : r.data.binary ? (
        <p className="text-muted-foreground px-4 py-3 text-[12.5px]">This file is binary.</p>
      ) : (
        <div ref={box} className={cn("overflow-x-auto py-2", full && "relative max-h-[60vh] overflow-y-auto")}>
          <pre className="min-w-max font-mono text-[12.5px] leading-[1.6]">
            {lines.map((line, i) => {
              const n = start + i;
              const hit = n === code.line;
              const here = placed?.get(n);
              const note = notes?.get(n);
              return (
                <div
                  key={n}
                  data-hit={hit ? "" : undefined}
                  className={cn(
                    "grid pr-4",
                    full ? "grid-cols-[16px_48px_1fr]" : "grid-cols-[56px_1fr]",
                    hit && (probe ? "bg-warning/10 shadow-[inset_3px_0_0_var(--color-warning)]" : "bg-destructive/10 shadow-[inset_3px_0_0_var(--destructive)]"),
                  )}
                >
                  {full ? (
                    <span className="flex items-center justify-center select-none">
                      {n === fn ? <span className="bg-warning size-1.5 rounded-full" title="The function the line is in" /> : null}
                    </span>
                  ) : null}
                  <span className={cn("pr-4 text-right tabular-nums select-none", hit ? (probe ? "text-warning" : "text-destructive") + " font-semibold" : "text-muted-foreground")}>{n}</span>
                  <code>
                    {line.length ? <Pieces line={line} /> : " "}
                    {here?.length ? <OnLine vars={here} max={3} width={24} /> : null}
                    {note && !(hit && after) ? <span className="text-muted-foreground ml-6 font-sans text-[11.5px] italic">{note}</span> : null}
                    {hit && after ? after : null}
                  </code>
                </div>
              );
            })}
          </pre>
        </div>
      )}
      {href ? (
        <div className="border-t px-4 py-2 text-[12px]">
          <a href={href} className={LINK}>
            Open {parts[parts.length - 1]} in the code browser
          </a>
        </div>
      ) : null}
    </section>
  );
}

/** What to do when the build that crashed is not a commit the lake holds. */
function NotInLake({ version }: { version: string }) {
  return (
    <section className={cn(CARD, "px-4 py-3.5 text-[13px] leading-[1.55]")}>
      <h2 className="font-semibold">The code for this build is not in the lake</h2>
      <p className="text-muted-foreground mt-1">
        The service reported build <span className="text-foreground font-mono">{version || "(none)"}</span>, and no repository in the lake has a commit by that name, so the
        lines around the panic can't be shown. The stack below gives each file and line as the binary printed them.
      </p>
      <p className="text-muted-foreground mt-2">
        To open the code next time, set <span className="text-foreground font-mono">service.version</span> to the commit the service was built from, and add its
        repository to the lake.
      </p>
    </section>
  );
}

/** The crashing goroutine's frames, or the text the service sent, behind one switch. */
function StackAndRaw({ c }: { c: Crash }) {
  const [raw, setRaw] = useState(false);
  const g = c.crashing;
  const top = c.summary?.top;
  const commit = top?.code?.repository ? shortRef(top.code.commit) : "";
  return (
    <section className={cn(CARD, "overflow-hidden")}>
      <div className="flex flex-wrap items-end justify-between gap-x-4 border-b pr-4">
        <div role="tablist" aria-label="Stack or raw output" className="flex">
          <button type="button" role="tab" aria-selected={!raw} onClick={() => setRaw(false)} className={tabClass(!raw)}>
            Stack
          </button>
          <button type="button" role="tab" aria-selected={raw} onClick={() => setRaw(true)} className={tabClass(raw)}>
            Raw output
          </button>
        </div>
        <span className="text-muted-foreground pb-2.5 pl-4 font-mono text-[11.5px] sm:pl-0">
          {raw ? (c.raw ? <CopyButton text={c.raw} label="Copy the output" /> : null) : commit ? `frames are links into the code at ${commit}` : "this build is not in the lake"}
        </span>
      </div>
      {raw ? (
        c.raw ? (
          <pre className="max-h-[520px] overflow-auto px-4 py-3 font-mono text-[11.5px] leading-[1.55]">{c.raw}</pre>
        ) : (
          <Note>The service sent no text with this crash.</Note>
        )
      ) : g ? (
        <>
          <Frames frames={g.frames} mark={top ?? undefined} />
          {g.created_by ? <p className="text-muted-foreground border-t px-4 py-2 font-mono text-[11.5px]">created by {g.created_by}</p> : null}
        </>
      ) : (
        <Note>The crash has no goroutine stack.</Note>
      )}
    </section>
  );
}

function Frames({ frames, mark }: { frames: Frame[]; mark?: Frame }) {
  if (!frames.length) return <Note>No frames.</Note>;
  return (
    <ol className="text-[12.5px]">
      {frames.map((f, i) => {
        const hit = !!mark && f.function === mark.function && f.line === mark.line;
        return (
          <li key={i} className={cn("grid grid-cols-1 items-baseline gap-x-3 gap-y-0.5 border-b px-4 py-1.5 last:border-b-0 sm:grid-cols-[minmax(0,1fr)_auto]", hit && "bg-destructive/10")}>
            <span className={cn("min-w-0 font-mono text-[12px] break-all sm:truncate sm:break-normal", hit && "font-semibold")} title={f.function}>
              {funcText(f.function)}
            </span>
            <CodeLink code={f.code} file={f.file} line={f.line} />
          </li>
        );
      })}
    </ol>
  );
}

function GoroutinesTab({ c, params, set }: { c: Crash; params: URLSearchParams; set: ListProps["set"] }) {
  const typed = params.get("q") ?? "";
  const [open, setOpen] = useState<Set<number>>(() => new Set());
  const total = c.groups.reduce((n, g) => n + g.count, 0);
  const shown = c.groups.map((g, i) => ({ g, i })).filter(({ g }) => groupMatches(g, typed));
  const crashed = c.crashing?.id ?? "";
  const flip = (i: number) =>
    setOpen((o) => {
      const n = new Set(o);
      if (n.has(i)) n.delete(i);
      else n.add(i);
      return n;
    });
  return (
    <>
      <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
        <SearchBox params={params} set={set} placeholder="Filter by function, file or state" />
        <span className="text-muted-foreground font-mono text-[11.5px]">
          {plural(total, "goroutine")} in {plural(c.groups.length, "group")} · grouped by identical stacks
          {typed.trim() ? ` · ${num(shown.length)} shown` : ""}
        </span>
      </div>
      <section className={cn(CARD, "relative overflow-x-auto")}>
        {shown.length ? (
          <table className="w-full min-w-[620px] text-left text-[13px]">
            <thead>
              <tr className={HEAD}>
                <th className="w-20">Count</th>
                <th className="w-36">State</th>
                <th>Where it is</th>
              </tr>
            </thead>
            <tbody>
              {shown.map(({ g, i }) => {
                const f = g.frames[0];
                const on = open.has(i);
                const hasCrashed = !!crashed && g.ids.includes(crashed);
                return (
                  <Fragment key={i}>
                    <tr className={ROW} aria-expanded={on} onClick={() => flip(i)}>
                      <td className="font-mono tabular-nums">{num(g.count)}</td>
                      <td>
                        <span className={g.state === "running" ? "text-foreground" : "text-muted-foreground"}>{g.state || "—"}</span>
                        {hasCrashed ? (
                          <span className="ml-2">
                            <Pill tone="bad">crashed</Pill>
                          </span>
                        ) : null}
                      </td>
                      <td>
                        <span className="flex min-w-0 flex-wrap items-baseline gap-x-3">
                          <button type="button" className="min-w-0 truncate text-left font-mono text-[12px]" title={f?.function} aria-label={`${on ? "Hide" : "Show"} the stack of ${funcText(f?.function ?? "")}`}>
                            {funcText(f?.function ?? "")}
                          </button>
                          {f ? (
                            <span onClick={(e) => e.stopPropagation()}>
                              <CodeLink code={f.code} file={f.file} line={f.line} />
                            </span>
                          ) : null}
                          <span className="text-muted-foreground text-[11.5px]">{plural(g.frames.length, "frame")}</span>
                        </span>
                      </td>
                    </tr>
                    {on ? (
                      <tr className="bg-muted/30 border-b">
                        <td colSpan={3} className="p-0">
                          <p className="text-muted-foreground px-4 pt-2 font-mono text-[11px]">
                            {g.ids.length ? `goroutine${g.ids.length === 1 ? "" : "s"} ${g.ids.join(", ")}` : ""}
                          </p>
                          <Frames frames={g.frames} />
                        </td>
                      </tr>
                    ) : null}
                  </Fragment>
                );
              })}
            </tbody>
          </table>
        ) : (
          <Note>No group has a frame or a state matching “{typed.trim()}”.</Note>
        )}
      </section>
    </>
  );
}

/** The inspector: the line, what the panic says about it, the build and when it happened. */
/** How many commits "Changed since the last good build" reads back from a failing build. */
const SINCE_MAX = 200;
/** How many rows of a file's change the inspector shows before "The whole change". */
const SINCE_ROWS = 12;
const NO_SIDES = { before: null, after: null };

/** What changed between the last build that ran clean and a failing one: the commits after `good` read back
 *  from `bad` (`read` says how many were read, so a full page means "at least"), the ones of them that touched
 *  `path`, and the file at both builds. `goodId` is the good build's full id when the history holds it. */
type Since = {
  commits: CommitSummary[];
  found: boolean;
  read: number;
  goodId: string;
  file: CommitSummary[] | null;
  sides: Sides | null;
  sidesError: boolean;
  fileError: boolean;
};

/** One read per (repository, builds, file), shared by every card that asks: the page shows "Changed since" twice
 *  (inspector and narrow layout) and marks the same lines in the code. The builds are commits, so a result never
 *  goes stale. A read that failed, in whole or in part (the file's history or its two sides), is dropped once it
 *  settles, so the next ask reads again (sharedRead). */
const sinceRead = new Map<string, Promise<Since>>();
function loadSince(repo: string, bad: string, good: string, path: string): Promise<Since> {
  return sharedRead(sinceRead, sinceKey(repo, bad, good, path), () => readSince(repo, bad, good, path), {
    keep: (r) => !r.sidesError && !r.fileError,
    max: 32,
  });
}

async function readSince(repo: string, bad: string, good: string, path: string): Promise<Since> {
  const [all, touched, sides] = await Promise.all([
    listHistory(repo, bad, ".", "", SINCE_MAX),
    path ? listHistory(repo, bad, path, "", SINCE_MAX).catch(() => "failed" as const) : null,
    path ? readSides(repo, bad, good, path).catch(() => "failed" as const) : null,
  ]);
  const { commits, found } = commitsSince(all.commits, good);
  const ids = new Set(commits.map((c) => c.commit));
  return {
    commits,
    found,
    read: all.commits.length,
    goodId: found ? (all.commits[commits.length]?.commit ?? good) : good,
    file: touched && touched !== "failed" && found ? touched.commits.filter((c) => ids.has(c.commit)) : null,
    sides: sides === "failed" ? null : sides,
    sidesError: sides === "failed",
    fileError: touched === "failed",
  };
}

const sinceKey = (repo: string, bad: string, good: string, path: string) => ["debug:since", repo, bad, good, path].join("\u0000");

/** "3 commits" between two builds, "more than 200 commits" when a full page was read without reaching the good
 *  build, and null when the history read back is shorter and does not hold it (not an ancestor). */
const sinceCount = (s: Since) => (s.found ? plural(s.commits.length, "commit") : s.read >= SINCE_MAX ? `more than ${plural(SINCE_MAX, "commit")}` : null);

/** The canvas's "Changed since the last good build" on a crash or a probe hit: the build of the same service
 *  and repository that last ran clean, the commits between it and this build, and the change to the file
 *  that broke nearest the line, with the commit, why it was made, and the callers and tests of those lines. */
/** The last good build of a service before `version`, what changed since in `code`'s file, and that file's diff. */
function useSince(service: string, version: string, code: CodeRef | null | undefined) {
  const t = useLoad((s) => listTargets(s), "debug:targets", EVERY);
  const target = t.data?.targets.find((x) => x.service === service);
  const range = target ? lastGoodBuild(target, version) : null;
  const repo = range?.bad.build.repository ?? "";
  const bad = range?.bad.build.commit ?? "";
  const good = range?.good.build.commit ?? "";
  const path = code?.path && code.repository === repo ? code.path : "";
  const line = path ? code?.line || 0 : 0;
  const s = useLoad(() => (range ? loadSince(repo, bad, good, path) : Promise.resolve(null)), sinceKey(repo, bad, good, path));
  const d = useLineDiff(s.data?.sides ?? NO_SIDES);
  return { t, target, range, repo, bad, good, path, line, s, d, code };
}
type SinceState = ReturnType<typeof useSince>;

/** The lines of `code`'s file that are new since the last good build, each with what to write beside it:
 *  "new in <commit>" when one commit made them, else "new since <build>". Empty until the diff is read, and when
 *  the code is not the build that the service sent. */
function useNewLines(since: SinceState, code: CodeRef | null | undefined): Map<number, string> {
  const { range, bad, path, s, d } = since;
  return useMemo(() => {
    const out = new Map<number, string>();
    if (!range || !path || !d.diff || code?.commit !== bad) return out;
    const one = s.data?.file?.length === 1 ? s.data.file[0] : null;
    const label = one ? `new in ${shortRef(one.commit)}` : `new since ${buildName(range.good.build)}`;
    for (const r of d.diff.rows) if (r.kind === "add" && r.b != null) out.set(r.b, label);
    return out;
  }, [range, path, d.diff, code?.commit, bad, s.data]);
}

function ChangedSince({ service, version, code, now }: { service: string; version: string; code: CodeRef | null | undefined; now: number }) {
  return <ChangedSinceCard since={useSince(service, version, code)} service={service} version={version} now={now} />;
}

/** ChangedSince for a page that already read `since` (the Crash page reads it once for both cards and the code). */
function ChangedSinceCard({ since, service, version, now }: { since: SinceState; service: string; version: string; now: number }) {
  const { t, target, range, repo, bad, good, path, line, s, d, code } = since;
  const [open, setOpen] = useState<"why" | "callers" | null>(null);
  const title = "Changed since the last good build";
  const note = (text: ReactNode) => (
    <Sec sentence title={title}>
      <p className="text-muted-foreground text-[12.5px]">{text}</p>
    </Sec>
  );
  if (!service || !version) return null;
  if (!t.data) return t.error ? note("The builds could not be read.") : null;
  if (!target?.builds.find((b) => b.version === version)?.commit) return note("This build sent no commit, so there is nothing to compare it with.");
  if (!range) return note(`No earlier build of ${service} from the same repository ran clean, so there is nothing to compare this one with.`);
  if (s.error && !s.data) return note("The history between the two builds could not be read.");
  if (!s.data) return note("Reading what changed…");

  const x = s.data;
  const base = path.split("/").pop() || path;
  const hunk = d.diff ? hunkNear(d.diff.rows, line || 1, 2) : null;
  const added = (hunk ?? []).flatMap((r) => (r.kind === "add" && r.b != null ? [r.b] : []));
  const lo = added.length ? Math.min(...added) : 0;
  const hi = added.length ? Math.max(...added) : 0;
  const one = x.file?.length === 1 ? x.file[0] : !path && x.commits.length === 1 ? x.commits[0] : null;
  const lines: Lines = added.length ? { from: lo, to: hi } : { from: line || 1, to: line || 1 };
  const count = sinceCount(x);
  const shown = (hunk ?? []).slice(0, SINCE_ROWS);
  const unchanged = !!d.diff && d.count === 0;
  const whole = path && isBase(x.goodId) ? formatCode({ view: "blob", repo, ref: bad, path, vs: x.goodId, lines }) : "";
  const commitHref = one ? formatCode({ view: "commit", repo, id: one.commit }) : formatCode({ view: "commits", repo, ref: bad, path });
  const blob = x.sides?.after?.file.entry?.oid ?? "";
  const crashRow = (r: Row) => !!line && r.b === line && r.kind !== "del";

  let what: ReactNode = null;
  if (!path) what = code?.path ? "The line that broke is in another repository." : "The build sent no line in its own code.";
  else if (x.sidesError) what = `${base} could not be read at both builds.`;
  else if (!x.sides?.before && !x.sides?.after) what = `${base} is not in either build.`;
  else if (!d.diff) what = `${base} is not text that can be compared here.`;
  else if (unchanged) what = `${base} did not change since then.`;
  else if (added.length) {
    const where = lo === hi ? `Line ${lo} is` : `Lines ${lo} to ${hi} are`;
    const by = x.file?.length === 1 ? `new in ${shortRef(x.file[0].commit)}` : "new since the last good build";
    const hit = line >= lo && line <= hi ? ` Line ${line}, where it broke, is ${lo === hi ? "that line" : "one of them"}.` : "";
    what = `${where} ${by}.${hit}`;
  } else if (hunk) what = `Lines were removed from ${base} near line ${hunk.find((r) => r.b != null)?.b ?? line}.`;

  return (
    <Sec sentence title={title}>
      <p className="text-muted-foreground text-[12.5px] leading-relaxed">
        <span className="text-foreground font-mono">{buildName(range.good.build)}</span> ran clean, last seen <When ts={range.good.build.last_seen} now={now} />.{" "}
        {count ? `${count[0].toUpperCase()}${count.slice(1)} since.` : `${shortRef(good)} is not in the history of this build, so no line of commits joins them.`} {what}
      </p>
      {shown.length && !unchanged ? (
        <div className="bg-background mt-2.5 overflow-hidden rounded-md border font-mono text-[11.5px] leading-[1.65]">
          <div className="text-muted-foreground bg-muted/40 truncate border-b px-2.5 py-1" title={x.file?.length === 1 ? x.file[0].subject : undefined}>
            {x.file?.length === 1 ? (
              <>
                <span className="text-foreground">{shortRef(x.file[0].commit)}</span> {x.file[0].subject}
              </>
            ) : x.file?.length ? (
              `${plural(x.file.length, "commit")} changed ${base}`
            ) : (
              `${base} · ${shortRef(good)} to ${shortRef(bad)}`
            )}
          </div>
          <div className="overflow-x-auto">
            {shown.map((r, i) => (
              <div
                key={i}
                className={cn("flex min-w-max whitespace-pre", crashRow(r) && "shadow-[inset_2px_0_0_var(--tone-red)]")}
                style={{ background: tint(r.kind) }}
                title={crashRow(r) ? "The line where it broke" : undefined}
              >
                <span className="text-muted-foreground w-9 shrink-0 pr-2 text-right tabular-nums select-none">{r.b ?? r.a}</span>
                <span className="w-3.5 shrink-0 select-none" style={{ color: TONE[r.kind] }}>
                  {MARK[r.kind]}
                </span>
                <span className="pr-3">{r.kind === "del" ? d.a[(r.a ?? 1) - 1] : d.b[(r.b ?? 1) - 1]}</span>
              </div>
            ))}
          </div>
        </div>
      ) : null}
      {(!path || unchanged) && x.commits.length ? (
        <ul className="mt-2 grid gap-1 text-[12px]">
          {x.commits.slice(0, 5).map((c) => (
            <li key={c.commit} className="flex min-w-0 gap-2">
              <a href={formatCode({ view: "commit", repo, id: c.commit })} className={cn(LINK, "shrink-0 font-mono")}>
                {shortRef(c.commit)}
              </a>
              <span className="truncate">{c.subject}</span>
            </li>
          ))}
          {x.commits.length > 5 ? <li className="text-muted-foreground">and {plural(x.commits.length - 5, "more commit")}</li> : null}
        </ul>
      ) : null}
      <div className="mt-2.5 flex flex-wrap gap-1.5">
        {x.commits.length || !x.found ? (
          <a href={commitHref} className={TOOL}>
            {one ? "Open the commit" : "Open the commits"}
          </a>
        ) : null}
        {path && x.sides?.after ? (
          <>
            <button type="button" className={cn(TOOL, open === "why" && "bg-accent")} aria-pressed={open === "why"} onClick={() => setOpen(open === "why" ? null : "why")}>
              Why
            </button>
            <button
              type="button"
              className={cn(TOOL, open === "callers" && "bg-accent")}
              aria-pressed={open === "callers"}
              disabled={!blob}
              onClick={() => setOpen(open === "callers" ? null : "callers")}
            >
              Callers &amp; tests
            </button>
          </>
        ) : null}
        {whole && !unchanged && d.diff ? (
          <a href={whole} className={TOOL}>
            The whole change
          </a>
        ) : null}
      </div>
      {open === "why" && path ? (
        <div className="mt-2.5">
          <Why repo={repo} commit={bad} path={path} lines={lines} />
        </div>
      ) : null}
      {open === "callers" && path && blob ? (
        <div className="mt-2.5">
          <LineCallers repo={repo} at={bad} commit={bad} path={path} blob={blob} lines={lines} />
        </div>
      ) : null}
    </Sec>
  );
}

function WhereItBroke({ c, now, since }: { c: Crash; now: number; since: SinceState }) {
  const href = codeHref(c.summary?.top?.code);
  return (
    <>
      <Sec sentence title="Where it broke">
        <BrokeFacts c={c} now={now} />
      </Sec>
      <ChangedSinceCard since={since} service={c.summary?.service ?? ""} version={c.summary?.version ?? ""} now={now} />
      <Sec sentence title="Next">
        <ul className="grid gap-1.5 text-[12.5px]">
          {href ? (
            <li>
              <a href={href} className={LINK}>
                Open the code at the build that crashed
              </a>
            </li>
          ) : null}
          {c.trace_id ? (
            <li>
              <a href={traceAt(c.trace_id)} className={LINK}>
                Open the trace that ended in this panic
              </a>
            </li>
          ) : null}
          <li>
            <a href={`${crashAt(c.summary?.id ?? "")}?view=goroutines`} className={LINK}>
              See what every other goroutine was doing
            </a>
          </li>
          {c.raw ? (
            <li className="flex items-center gap-2">
              <span className="text-muted-foreground">The panic output as sent</span>
              <CopyButton text={c.raw} />
            </li>
          ) : null}
        </ul>
      </Sec>
    </>
  );
}

function BrokeFacts({ c, now }: { c: Crash; now: number }) {
  const s = c.summary;
  const top = s?.top;
  const oor = outOfRange(s?.panic ?? "");
  const rows: [string, ReactNode][] = [
    ["Line", top ? <CodeLink code={top.code} file={top.file} line={top.line} /> : "—"],
    ...(oor
      ? ([
          ["Index", String(oor.index)],
          ["Length", String(oor.length)],
        ] as [string, ReactNode][])
      : []),
    [
      "Build",
      s?.version ? (
        <span title={s.version}>
          {shortRef(s.version)}
          {top?.code?.modified ? " · local changes" : ""}
        </span>
      ) : (
        "—"
      ),
    ],
    ["Times", s ? num(s.count) : "—"],
    ["First seen", <When ts={s?.first_seen} now={now} clock />],
    ["Last seen", <When ts={s?.last_seen} now={now} clock />],
    ["From", s?.source === "otel" ? "a span's exception" : s?.source === "report" ? "posted panic output" : s?.source || "—"],
    ...(c.trace_id
      ? ([
          [
            "Trace",
            <a href={traceAt(c.trace_id)} className={LINK} title={c.trace_id}>
              {c.trace_id.slice(0, 16)}
            </a>,
          ],
        ] as [string, ReactNode][])
      : []),
  ];
  return <Kv rows={rows} />;
}
