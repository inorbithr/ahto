// The Debugger page (atlas/prd/0005, chunk 1; atlas/studies/0028): what running services sent to ahto,
// OpenTelemetry traces and logs over OTLP/HTTP and Go panics, each joined to the code at the build that ran.
// `#/debugger?tab=overview|traces|logs|crashes` lists them, with the filters (and `range`, a time range) in the
// address; `#/debugger/trace/<id>` opens a trace as a waterfall (`?span=<id>` opens a span in the inspector), and
// `#/debugger/crash/<id>` opens a crash group beside the service's other crashes (`?view=goroutines` lists
// every goroutine). Nothing here pauses or runs anything. A public gateway, or one that takes remote clients,
// refuses the whole service, so the page says so and makes no call.
// Written for ahto on 2026-11-30. Every number comes from the gateway (debug.ts); nothing is invented.
import { cn } from "@inorbithr/ui/frame/cn";
import { ArrowLeft, Search, ShieldCheck } from "lucide-react";
import { createContext, Fragment, useContext, useEffect, useMemo, useState, type MouseEvent, type ReactNode } from "react";
import { API, unserved, useLoad } from "../api.ts";
import { codeLang, codeLines } from "../code-highlight.ts";
import { formatCode, shortRef } from "../code-route.ts";
import { Pieces, useLanguage } from "../code.tsx";
import {
  codeHref,
  excerptOf,
  findTraces,
  getCrash,
  getTrace,
  funcText,
  groupMatches,
  int,
  listCrashes,
  listLogs,
  listTargets,
  outOfRange,
  placeText,
  RANGES,
  rangeOf,
  readFailure,
  recentOf,
  severityTone,
  sinceOf,
  usOf,
  usText,
  waterfall,
  buildsOf,
  type Build,
  type BuildRow,
  type CodeRef,
  type Crash,
  type CrashSummary,
  type Frame,
  type LogRecord,
  type Range,
  type Span,
  type Target,
  type Targets,
  type TraceSummary,
} from "../debug.ts";
import { num, whenText } from "../format.ts";
import { useNotifications } from "../notifications.tsx";
import { useNow } from "../pages.tsx";
import { useMore } from "../paging.ts";
import { getFileLines } from "../source.ts";
import { CopyButton, Dot, ErrorCard, EYEBROW, Facts, InspectorHead, MoreFooter, Note, Pill, Seg, TabNav, tabClass, useDebounced, useHashQuery } from "../parts.tsx";
import { CARD, FIELD_LG, plural, useRepos } from "./lake.tsx";
import { Kv, LeftPanel, RightPanel, Sec, shortName } from "./workbench.tsx";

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
  if (!info) return <Frame>{g.error ? <Note>The gateway is not answering: {g.error}</Note> : <Note>Loading…</Note>}</Frame>;
  if (info.public || info.allow_remote || info.denied_rpcs?.includes(LIST_TARGETS)) return <Frame><Off remote={!info.public && info.allow_remote} /></Frame>;
  return (
    <RepoNames.Provider value={names}>
      {kind === "trace" && id ? <TraceView id={id} /> : kind === "crash" && id ? <CrashView id={id} /> : <Lists />}
    </RepoNames.Provider>
  );
}

/** What a read gave: the failure card, "Loading…", or the data drawn by `children`. */
function Loaded<T>({ r, children }: { r: { data: T | null; error: string | null; reload: () => void }; children: (d: T) => ReactNode }) {
  if (r.error && !r.data) return <Failed error={r.error} retry={r.reload} />;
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
              Traces, logs and Go panics your services send over OpenTelemetry. Nothing is paused and no code is changed. A span or a stack frame opens
              the file and line at the commit the service was built from, when the lake holds that commit.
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
  const ts = t.data?.targets ?? [];
  const keep = (k: string) => (params.get(k) ? { [k]: params.get(k) as string } : {});
  const tabs = TABS.map((k) => ({
    key: k,
    href: debuggerAt(k, k === "overview" ? {} : keep("service")),
    text: k[0].toUpperCase() + k.slice(1),
    count: k === "overview" || !t.data ? undefined : total(ts, k),
  }));
  return (
    <Frame action={<ConnectButton />}>
      <TabNav label="Debugger" tabs={tabs} current={tab} />
      {t.error && !t.data ? (
        <Failed error={t.error} retry={t.reload} />
      ) : tab === "overview" ? (
        <Loaded r={t}>{(d) => <Overview d={d} />}</Loaded>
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
 *  service, the builds that ran, and what ahto does and does not do. Probes, instances and profiles are not here:
 *  the gateway does not take them yet. */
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
      <div className="grid items-start gap-4 lg:grid-cols-[minmax(0,1.4fr)_minmax(0,1fr)]">
        <Recent now={now} />
        <Ingest d={d} />
      </div>
      {builds.length ? <BuildsTable rows={builds} now={now} /> : null}
      <Guard d={d} />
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
          <Failed error={error} retry={() => (c.reload(), e.reload())} />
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
function BuildsTable({ rows, now }: { rows: BuildRow[]; now: number }) {
  const repoName = useRepoName();
  return (
    <section className="grid gap-3" aria-label="Builds running now">
      <Head title="Builds running now" sub="the commit comes from each build's service.version" />
      <div className={cn(CARD, "relative overflow-x-auto")}>
        <table className="w-full min-w-[620px] text-left text-[13px]">
          <thead>
            <tr className="text-muted-foreground border-b text-[11.5px] [&>th]:px-3 [&>th]:py-[7px] [&>th]:font-medium [&>th:first-child]:pl-4">
              <th>Target</th>
              <th>Running</th>
              <th>Repository</th>
              <th>Last seen</th>
              <th>
                <span className="sr-only">Code</span>
              </th>
            </tr>
          </thead>
          <tbody>
            {rows.map(({ service, build: b, versions }) => (
              <tr
                key={`${service}:${b.commit || b.version}`}
                className="border-b whitespace-nowrap last:border-b-0 [&>td]:px-3 [&>td]:py-[7px] [&>td:first-child]:pl-4 [&>td:last-child]:pr-4"
              >
                <td className="font-medium">{service}</td>
                <td>
                  <span className="font-mono text-[12px]" title={versions > 1 ? `Reported as ${versions} versions of one commit` : b.version || undefined}>
                    {buildName(b)}
                  </span>
                  <span className="text-muted-foreground text-[12px]">
                    {" "}
                    · since <When ts={b.first_seen} now={now} />
                  </span>
                  {b.modified ? <span className="text-warning text-[12px]"> · modified</span> : null}
                </td>
                <td>
                  {b.repository ? (
                    <span className="font-mono text-[12px]">{repoName(b.repository)}</span>
                  ) : (
                    <span className="text-muted-foreground">not in the lake</span>
                  )}
                </td>
                <td className="text-muted-foreground">
                  <When ts={b.last_seen} now={now} />
                </td>
                <td className="text-right">
                  {b.repository && b.commit ? (
                    <a href={formatCode({ view: "tree", repo: b.repository, ref: b.commit, path: "" })} className={cn(LINK, "text-[12.5px]")}>
                      Open the code
                    </a>
                  ) : null}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </section>
  );
}

/** Where to send telemetry and panics, with lines to copy. The header's "Connect a service" scrolls here. */
function Ingest({ d }: { d: Targets }) {
  const crashUrl = `${location.origin}${API}/v1/debug/crashes`;
  const env = [
    `OTEL_EXPORTER_OTLP_ENDPOINT=http://${d.ingest_address}`,
    "OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf",
    "OTEL_SERVICE_NAME=my-service",
    'OTEL_RESOURCE_ATTRIBUTES="service.version=$(git rev-parse HEAD)"',
  ].join("\n");
  const crash = `./my-service 2> panic.txt
jq -Rs --arg v "$(git rev-parse HEAD)" \\
  '{service:"my-service",version:$v,text:.}' \\
  panic.txt |
curl -sX POST -H 'content-type: application/json' \\
  --data-binary @- \\
  ${crashUrl}`;
  return (
    <section id="connect" className={cn(CARD, "grid min-w-0 scroll-mt-4 gap-3.5 px-4 pt-3.5 pb-4 text-[13px]")} aria-label="Connect a service">
      <Head title="Connect a service" sub={d.ingest_on ? "OTLP/HTTP" : "OTLP off"} />
      <div className="min-w-0">
        <h3 className="text-[13px] font-medium">Traces and logs</h3>
        {d.ingest_on ? (
          <>
            <p className="text-muted-foreground mt-0.5 leading-[1.5]">
              Set these in the service's environment. Any OpenTelemetry SDK then sends to{" "}
              <span className="text-foreground font-mono text-[12px]">{d.ingest_address}</span>
              {loopback(d.ingest_address) ? ", on this machine only" : ""}.
            </p>
            <Snippet label="environment" text={env} />
          </>
        ) : (
          <p className="text-muted-foreground mt-0.5 leading-[1.5]">This gateway is not receiving OTLP now. What it kept before is still listed.</p>
        )}
      </div>
      <div className="min-w-0">
        <h3 className="text-[13px] font-medium">Go panics</h3>
        <p className="text-muted-foreground mt-0.5 leading-[1.5]">
          A panic recorded on a span shows up by itself. For one a process printed, post its output:
        </p>
        <Snippet label="shell" text={crash} />
      </div>
      <p className="text-muted-foreground text-[12px] leading-[1.5]">
        Set <span className="font-mono">service.version</span> to the commit the service was built from. That is how a frame opens the right code.
      </p>
    </section>
  );
}

/** Lines to copy, under a bar that names them. Long lines wrap inside the box; the page never scrolls sideways. */
function Snippet({ label, text }: { label: string; text: string }) {
  return (
    <div className="bg-muted/40 mt-2 overflow-hidden rounded-lg border">
      <div className="text-muted-foreground flex h-9 items-center justify-between border-b pr-1.5 pl-3 font-mono text-[11px]">
        {label}
        <CopyButton text={text} />
      </div>
      <pre className="px-3 py-2.5 font-mono text-[11.5px] leading-[1.6] whitespace-pre-wrap [overflow-wrap:anywhere]">{text}</pre>
    </div>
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
        never pauses a service, runs its code or changes a value. The Debugger answers only on this machine, and data is kept{" "}
        {plural(d.retention_days, "day")}.
      </p>
    </aside>
  );
}

type ListProps = { targets: Target[]; params: URLSearchParams; set: (patch: Record<string, string | null>, push?: boolean) => void };

/** The time range a list asks for, from the address. */
const rangeIn = (params: URLSearchParams): Range => rangeOf(params.get("range"));

/** The filter row: a service, the time range, the tab's own controls, and a search when the tab takes one. */
function Filters({ targets, params, set, children, placeholder }: ListProps & { children?: ReactNode; placeholder?: string }) {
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
      <Seg<Range> label="Time range" value={rangeIn(params)} options={RANGES.map(([v, l]) => [v, l])} onChange={(v) => set({ range: v || null })} />
      {children}
      {placeholder ? <SearchBox params={params} set={set} placeholder={placeholder} /> : null}
    </div>
  );
}

function SearchBox({ params, set, placeholder }: Pick<ListProps, "params" | "set"> & { placeholder: string }) {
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
          <Failed error={r.error} retry={r.reload} />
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
          <Failed error={r.error} retry={r.reload} />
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
          <Failed error={r.error} retry={r.reload} />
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
  return (
    <div className="mx-auto flex w-full max-w-[1180px] flex-col gap-5 px-[clamp(16px,3vw,32px)] py-6">
      <Back href={debuggerAt("crashes", s?.service ? { service: s.service } : {})} text={s?.service ? `Crashes from ${s.service}` : "Crashes"} />
      {s?.service ? <CrashList service={s.service} current={s} now={now} /> : null}
      {r.error && !c ? (
        <Failed error={r.error} retry={r.reload} />
      ) : !c ? (
        <Note>Loading…</Note>
      ) : (
        <>
          <div className="flex flex-wrap items-end justify-between gap-x-4 border-b">
            <TabNav
              label="Crash"
              className="border-b-0"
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
          {tab === "panic" ? <PanicTab c={c} now={now} /> : <GoroutinesTab c={c} params={params} set={set} />}
          <RightPanel>
            <div className="flex h-10 shrink-0 items-center border-b px-4">
              <span className={EYEBROW}>Inspector</span>
            </div>
            <WhereItBroke c={c} now={now} />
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
      {r.error && !r.data ? <p className="text-muted-foreground px-3.5 text-[12px]">{readFailure(r.error).title}</p> : null}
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

function PanicTab({ c, now }: { c: Crash; now: number }) {
  const s = c.summary;
  const top = s?.top ?? c.crashing?.frames[0] ?? null;
  const g = c.crashing;
  const firstSeen = clockText(s?.first_seen).slice(0, 8);
  const seen = !s ? "" : s.count > 1 ? `first seen ${firstSeen}, ${num(s.count)} times since` : `seen once, at ${firstSeen}`;
  return (
    <>
      <header>
        <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1">
          <span className="text-muted-foreground font-mono text-[11.5px]">panic</span>
          <h1 className="min-w-0 font-mono text-[16px] font-semibold break-words">{s?.panic || "panic"}</h1>
        </div>
        <p className="text-muted-foreground mt-1.5 flex flex-wrap items-baseline gap-x-1.5 text-[12.5px]">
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
      {top?.code && codeHref(top.code) ? <Excerpt code={top.code} /> : <NotInLake version={s?.version ?? ""} />}
      <StackAndRaw c={c} />
    </>
  );
}

/** The lines around the one that broke, read from the lake at the build's commit and highlighted. */
function Excerpt({ code }: { code: CodeRef }) {
  const repoName = useRepoName();
  const { start, end } = excerptOf(code.line);
  const r = useLoad(() => getFileLines(code.repository, code.commit, code.path, start, end), `debug:excerpt:${code.repository}:${code.commit}:${code.path}:${start}`);
  const lang = codeLang(code.path);
  const ready = useLanguage(lang);
  const text = r.data?.text ?? "";
  const lines = useMemo(() => (text ? codeLines(text.replace(/\n$/, ""), lang) : []), [text, lang, ready]);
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
          at {shortRef(code.commit)}, the build that crashed
          {code.modified ? <span className="text-[var(--tone-amber,inherit)]"> · built with local changes, lines may differ</span> : null}
        </span>
      </div>
      {r.error && !r.data ? (
        <p className="text-muted-foreground px-4 py-3 text-[12.5px]">
          The lake could not read {placeText(code.path, 0)} at {shortRef(code.commit)}: {readFailure(r.error).title}
        </p>
      ) : !r.data ? (
        <p className="text-muted-foreground px-4 py-3 text-[12.5px]">Reading the file…</p>
      ) : r.data.binary ? (
        <p className="text-muted-foreground px-4 py-3 text-[12.5px]">This file is binary.</p>
      ) : (
        <div className="overflow-x-auto py-2">
          <pre className="min-w-max font-mono text-[12.5px] leading-[1.6]">
            {lines.map((line, i) => {
              const n = start + i;
              const hit = n === code.line;
              return (
                <div key={n} className={cn("grid grid-cols-[56px_1fr] pr-4", hit && "bg-destructive/10 shadow-[inset_3px_0_0_var(--destructive)]")}>
                  <span className={cn("pr-4 text-right tabular-nums select-none", hit ? "text-destructive font-semibold" : "text-muted-foreground")}>{n}</span>
                  <code>{line.length ? <Pieces line={line} /> : " "}</code>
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
function WhereItBroke({ c, now }: { c: Crash; now: number }) {
  const href = codeHref(c.summary?.top?.code);
  return (
    <>
      <Sec title="Where it broke">
        <BrokeFacts c={c} now={now} />
      </Sec>
      <Sec title="Next">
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
