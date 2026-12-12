// Home's boxes (atlas/studies/0033-a-home-page-built-on-what-ahto-has.md): the ask bar, the key-number tiles and
// the panels the three tabs arrange. Each box reads only what ahto already serves (the lake, postures, advisory
// feeds, agents and their runs, crashes, tasks, functions, sync jobs) through the calls the other pages use, so
// nothing here is sample data. A box whose service is off on this gateway says so instead of a number.
// The boards (which boxes each tab shows, in what order and how wide) are at the end; views/home-board.tsx lays
// them out and lets a person rearrange them.
import { cn } from "@inorbithr/ui/frame/cn";
import { BookOpen, Plus, Settings2 } from "lucide-react";
import type { ComponentType, ReactNode } from "react";
import { MANAGE_AGENTS, providerOf, stateOf } from "../agents.ts";
import { RPC, useLoad, readError, couldNot, READ_FAILED } from "../api.ts";
import { Fill, HBars, Kpi, LEVEL_TEXT_CLASS, Trend } from "../charts.tsx";
import { formatCode, overviewOf, withQuery } from "../code-route.ts";
import { crashAt, debugOff, debuggerAt, listCrashes, listRuns, runPageAt, runStateText } from "../debug.ts";
import { agoText, bytesText, dayText, num, plural } from "../format.ts";
import { addedMs, isBuiltin, listFunctions } from "../functions.ts";
import type { Board, View } from "../home-layout.ts";
import { activeCount, hostOf, hotSpotsOf, lakeMonths, latestOf, peopleCount, peopleOf, peopleText, totalsOf, type RepoLake } from "../lake-data.ts";
import { go as goTo, plainClick } from "../nav.ts";
import { ReadOnly, useAllowed, useNotifications, usePublic } from "../notifications.tsx";
import { useNow } from "../pages.tsx";
import { Avatar, Dot, Panel, PersonName, Pill } from "../parts.tsx";
import { homeRepos, usePins } from "../pins.ts";
import {
  feedNotice,
  feedsState,
  feedsTile,
  feedsTileText,
  feedFailed,
  gradeLetter,
  LEVELS,
  OLDER_SERVER_TEXT,
  UNKNOWN_STATUS_TEXT,
  gatewayChecks,
  GRADED_KINDS,
  postureNumbers,
  sumGraded,
  unreadNote,
  postureView,
  badgeText,
  NO_REPOSITORIES_TEXT,
  statusPhrases,
  underFeeds,
  type Level,
} from "../security-data.ts";
import { findingsAddress, getPosture, listFindings, postureAddress, type FindingQuery } from "../source.ts";
import type { GetPostureResponse, ListFindingsResponse } from "../gen/ahto/security/v1/security_pb.ts";
import { intervalText, untilText } from "../sync.ts";
import { closed, listTree, STATES, stateKey } from "../tasks.ts";
import { AgentMark, useAgentAvailability } from "./agent-picker.tsx";
import { CARD, LENS_TILES, RepoCard, RepoState, activeJob, lensAt, openAdd, useJobs } from "./lake.tsx";
import { LakeSearch, lakeContext } from "./search.tsx";
import { AdvisoryRows, abortable, cached, ms, useAdvisories, useSources } from "./security-advisories.tsx";
import { FeedsBanner, StatusMark, SeverityBar, SeverityLegend } from "./security-charts.tsx";
import { shortName } from "./workbench.tsx";

// ── The docs entry ──────────────────────────────────────────────────────────────────────────────────────

/** The pages a first visitor wants most; each is a docs page (src/docs-data.ts LAYOUT) or the API explorer. */
export const DOCS_LINKS: [string, string][] = [
  ["/docs/mcp", "Connect your agent over MCP"],
  ["/docs/commands", "The CLI"],
  ["/docs/api", "API explorer"],
];

/** A card at the top of Home (and of Welcome) that says what the docs give and links to them (#1213). */
export function DocsCallout() {
  // The same handler as the top bar's DocsLink: a plain click moves in the page, any other opens the link the browser's way.
  const inApp = (href: string) => (e: React.MouseEvent) => {
    if (!plainClick(e)) return;
    e.preventDefault();
    goTo(href);
  };
  return (
    <aside aria-label="Docs" className={cn(CARD, "flex flex-wrap items-center gap-x-4 gap-y-2.5 px-4 py-3")}>
      <BookOpen aria-hidden className="size-5 shrink-0 text-[var(--brand-amber)]" />
      <div className="min-w-0 flex-1 basis-60">
        <a href="/docs" onClick={inApp("/docs")} className="hit text-[14px] font-semibold hover:underline underline-offset-2">
          Read the docs
        </a>
        <p className="text-muted-foreground text-[12.5px] leading-snug">Connect a coding agent, use the CLI and call the API, with every page also as plain Markdown.</p>
      </div>
      <div className="flex flex-wrap gap-2">
        {DOCS_LINKS.map(([href, label]) => (
          <a key={href} href={href} onClick={inApp(href)} className="bg-muted/40 hover:border-foreground/25 inline-flex h-7 items-center rounded-full border px-3 text-[12.5px] transition-colors">
            {label}
          </a>
        ))}
      </div>
    </aside>
  );
}

// ── Shared reads ────────────────────────────────────────────────────────────────────────────────────────
// Each goes through `cached`, so the tiles and panels that read the same thing share one request a minute.

const HOW_MANY_POSTURES = 12;

/** `g` is the graded findings (ListFindings over GRADED_KINDS): the one count the Security page's Overview shows. */
type RepoPosture = { repo: string; p: Awaited<ReturnType<typeof getPosture>> | null; g: ListFindingsResponse | null; error: string; gError: string };

/** The graded findings of one repository, one row read: only the totals and facets are used (as the Overview's). */
const HOME_GRADED = (repo: string): FindingQuery => ({ repo, kinds: GRADED_KINDS, pageSize: 1 });

/** The posture of each repository (the first twelve), read as the Security page reads it. */
function usePostures(repos: RepoLake[]) {
  const list = repos.slice(0, HOW_MANY_POSTURES).map((r) => r.repo);
  const key = `home:postures:${list.join(",")}`;
  return useLoad(
    (s) =>
      abortable(Promise.allSettled(list.map((repo) => cached(postureAddress({ repo }), () => getPosture({ repo })))), s).then(async (all) => {
        // The severities of the graded findings only (GetPosture's by_severity also holds the dangerous calls).
        const graded = await abortable(Promise.allSettled(list.map((repo) => cached(findingsAddress(HOME_GRADED(repo)), () => listFindings(HOME_GRADED(repo))))), s);
        return all.map(
          (x, i): RepoPosture => ({
            repo: list[i],
            p: x.status === "fulfilled" ? x.value : null,
            g: graded[i].status === "fulfilled" ? graded[i].value : null,
            error: x.status === "rejected" ? (readError(x.reason)) : "",
            gError: graded[i].status === "rejected" ? readError(graded[i].reason) : "",
          }),
        );
      }),
    key,
  );
}

const worstOf = (levels: Level[]): Level => LEVELS.find((l) => levels.includes(l)) ?? "unchecked";

const vulnsLevel = (p: GetPostureResponse | null): Level | undefined => gatewayChecks(p).find((c) => c.key === "vulns")?.level;

/** The postures added up: graded findings, known-exploited and fixable ones, findings by severity, and the
 *  worst level among them. */
function postureSum(all: RepoPosture[] | null) {
  const graded = (all ?? []).filter((x) => x.p && gradeLetter(x.p.grade));
  // One unit for the headline, the fixable count and the bar: the graded findings (every kind but the dangerous
  // call), as the Security page's Overview counts them.
  // A repository whose graded read failed is left out of the sum and counted in `unread`, never dropped silently.
  const read = graded.filter((x) => x.g);
  const unread = graded.filter((x) => !x.g);
  const { findings, kev, fixable, counts } = sumGraded(read.flatMap((x) => (x.g ? [x.g] : [])));
  // The gateway's own findings check (GetPosture checks, key vulns) per repository, the worst of them.
  // None when no repository's gateway sends checks (an older server): no level, never "not checked".
  const levels = graded.flatMap((x) => vulnsLevel(x.p) ?? []);
  const level = graded.length ? (levels.length ? worstOf(levels) : undefined) : "unchecked";
  return { graded, read, unread, counts, findings, kev, fixable, level };
}

/** Whether this gateway serves the Debugger to this browser; unknown counts as off. */
function useDebugOn() {
  const info = useNotifications().gateway.data?.info;
  return !!info && !debugOff(info);
}

/** The agent runs are the Debugger's: read only where it is on (not before GetInfo, not on a public server). */
const useRuns = (on: boolean) => useLoad((s) => (on ? abortable(cached("home:runs", () => listRuns({ page_size: 20 })), s) : Promise.resolve(null)), `home:runs:${on}`);

function useCrashes(on: boolean) {
  return useLoad((s) => (on ? abortable(cached("home:crashes", () => listCrashes({ page_size: 20 })), s) : Promise.resolve(null)), `home:crashes:${on}`);
}

/** The tasks, read once GetInfo says the server is not public (a public server refuses them). */
const useTasks = (on: boolean) => useLoad((s) => (on ? abortable(cached("home:tasks", () => listTree("", 2)), s) : Promise.resolve(null)), `home:tasks:${on}`);
const useFunctions = () => useLoad((s) => abortable(cached("home:functions", () => listFunctions()), s), "home:functions");

function useFeeds() {
  const sources = useSources();
  return { feeds: sources.data ? sources.data.sources.map((s) => ({ name: s.name, status: s.status, error: s.error, fetched: ms(s.fetched), records: Number(s.records) })) : null, error: sources.error };
}

/** The sync state of each repository: syncing now, failed last time, or fine; and the next sync due. */
function useSyncState(repos: RepoLake[]) {
  const jobs = useJobs();
  const rows = repos.map((r) => ({ r, job: activeJob(jobs, r) }));
  const syncing = rows.filter((x) => x.job).length;
  const failed = rows.filter((x) => !x.job && (x.r.error || x.r.sync?.lastStatus === "failed")).length;
  const next = Math.min(...repos.map((r) => (r.sync?.interval ? (r.sync.next ?? Infinity) : Infinity)));
  return { rows, syncing, failed, next: Number.isFinite(next) ? next : null };
}

const go = (hash: string) => () => {
  location.hash = hash;
};
const securityAt = (repos: RepoLake[]) => lensAt("security", repos[0].repo);
const advisoriesAt = (repos: RepoLake[]) => withQuery(securityAt(repos), { tab: "advisories" });
const tsMs = (t: string | null) => (t ? Date.parse(t) : 0);

/** A quiet line in a box that has nothing to show, or whose service is off here. */
const Quiet = ({ children, className }: { children: ReactNode; className?: string }) => (
  <p className={cn("text-muted-foreground px-1 py-4 text-center text-[12.5px] text-pretty", className)}>{children}</p>
);

/** A panel heading's link. */
const More = ({ href, children }: { href: string; children: ReactNode }) => (
  <a href={href} className="hit hover:text-foreground shrink-0 whitespace-nowrap">
    {children}
  </a>
);

// ── Key numbers ─────────────────────────────────────────────────────────────────────────────────────────

type Body = ComponentType<{ repos: RepoLake[] }>;

function KCommits({ repos }: { repos: RepoLake[] }) {
  const pts = lakeMonths(repos);
  const now = pts.at(-1)?.value ?? 0;
  const before = pts.at(-2)?.value ?? 0;
  return (
    <Kpi
      label="Commits this month"
      value={num(now)}
      sub={`so far · ${num(before)} last month`}
      chart={pts.length > 1 ? <Trend bare partial points={pts.slice(-12)} what="commits" height={30} /> : null}
      onOpen={go("#/history")}
    />
  );
}

function KAuthors({ repos }: { repos: RepoLake[] }) {
  const now = useNow(60_000);
  const all = peopleCount(repos);
  const active = activeCount(repos, now);
  // Counted per repository when the lists are cut: someone in two repositories is in both, so it is not "people".
  return (
    <Kpi
      label={all?.exact ? "Active people" : "Active authors"}
      value={active ? num(active.n) : "—"}
      sub={all ? `committed in the last 90 days${all.exact ? "" : ", per repository"} · ${peopleText(all)} in all` : "The lake has not listed its people yet"}
    />
  );
}

function KFindings({ repos }: { repos: RepoLake[] }) {
  const all = usePostures(repos);
  const s = postureSum(all.data);
  return (
    <Kpi
      label="Findings"
      value={all.data ? num(s.findings) : "…"}
      level={all.data ? s.level : undefined}
      sub={all.data ? `${num(s.fixable)} fixable · ${s.read.length} of ${Math.min(repos.length, HOW_MANY_POSTURES)} repositories checked` : "Reading the postures"}
      chart={s.findings ? <SeverityBar counts={s.counts} height={6} what="findings" /> : null}
      onOpen={go(securityAt(repos))}
    />
  );
}

function KKev({ repos }: { repos: RepoLake[] }) {
  const all = usePostures(repos);
  const s = postureSum(all.data);
  const level: Level | undefined = !all.data ? undefined : !s.graded.length ? "unchecked" : underFeeds(s.kev ? "risk" : "good", feedPosture(all.data)?.feeds);
  return (
    <Kpi
      label="Known exploited"
      value={all.data ? num(s.kev) : "…"}
      level={level}
      sub="findings in CISA's catalog of flaws exploited in the wild"
      onOpen={go(securityAt(repos))}
    />
  );
}

function KSync({ repos }: { repos: RepoLake[] }) {
  const now = useNow();
  const s = useSyncState(repos);
  const fine = repos.length - s.failed - s.syncing;
  return (
    <Kpi
      label="In sync"
      value={`${num(fine)}/${num(repos.length)}`}
      level={s.failed ? "watch" : s.syncing ? undefined : "good"}
      sub={s.syncing ? `${s.syncing} syncing now` : s.failed ? `${plural(s.failed, "repository", "repositories")} failed last time` : s.next ? `next sync ${untilText(s.next, now)}` : "no sync scheduled"}
    />
  );
}

function KLake({ repos }: { repos: RepoLake[] }) {
  const t = totalsOf(repos);
  return <Kpi label="Lake size" value={bytesText(t.size)} sub={`${num(t.files)} files · ${num(t.changes)} changes`} />;
}

function KRepos({ repos }: { repos: RepoLake[] }) {
  const by = new Map<string, number>();
  for (const r of repos) by.set(hostOf(r.repo), (by.get(hostOf(r.repo)) ?? 0) + 1);
  const where = [...by].sort((a, b) => b[1] - a[1]).map(([h, n]) => `${n} ${h === "this Mac" ? "on this Mac" : `from ${h}`}`);
  return <Kpi label="Repositories" value={num(repos.length)} sub={where.slice(0, 2).join(" · ")} onOpen={go("#/code")} />;
}

function KCrashes() {
  const on = useDebugOn();
  const r = useCrashes(on);
  const groups = r.data?.crashes ?? [];
  const total = groups.reduce((n, c) => n + c.count, 0);
  if (!on) return <Kpi label="Crashes" value="—" sub="The Debugger is off on this gateway" />;
  return (
    <Kpi
      label="Crashes"
      value={r.data ? num(total) : r.error ? "—" : "…"}
      level={r.data ? (total ? "watch" : "good") : undefined}
      sub={r.error ? "Could not read the Debugger" : `${plural(groups.length, "kind", "kinds")} of panic kept`}
      onOpen={go(debuggerAt("crashes"))}
    />
  );
}

/** The first posture whose advisory feeds never synced or are stale (the status beside it cannot be trusted), if any. */
const feedPosture = (all: readonly RepoPosture[] | null | undefined) => {
  const state = feedsState((all ?? []).flatMap((x) => (x.p ? [{ feeds: x.p.feeds }] : [])))?.feeds;
  return (state && feedNotice(state) && all?.find((x) => x.p?.feeds === state)?.p) || null;
};

/** The gateway's feeds check for the lake's advisory feeds, read from the postures the other tiles read (cached,
 *  so no new request): the tile and panel show its level and answer as they are. */
function useFeedsTile(repos: RepoLake[]) {
  const all = usePostures(repos);
  return feedsTile(all.data ? all.data.map((x) => x.p) : null);
}

function KStatus({ repos }: { repos: RepoLake[] }) {
  const all = usePostures(repos);
  const views = (all.data ?? []).filter((x) => x.p).map((x) => postureView(x.p));
  // The gateway's status per repository; the worst across repositories is the only thing decided here. A
  // repository on an older server has no status: counted apart, never as "not checked".
  const older = views.filter((v) => v.kind === "older").length;
  const unknown = views.filter((v) => v.kind === "unknown").length;
  // Every repository's read failed: say so, never "No repository checked yet" (the read-failed text, api.ts readError).
  const failed = (all.data ?? []).filter((x) => x.error);
  const allFailed = !!all.data?.length && failed.length === all.data.length;
  const known = views.filter((v) => v.kind === "status");
  const levels = known.map((v) => v.level);
  const notice = feedPosture(all.data);
  const [headline, ...rest] = statusPhrases(levels);
  const empty = !!all.data && !all.data.length;
  const word = headline ? headline : empty ? NO_REPOSITORIES_TEXT : allFailed ? "Not read" : older ? OLDER_SERVER_TEXT : unknown ? UNKNOWN_STATUS_TEXT : "—";
  return (
    <Kpi
      label="Security status"
      value={all.data ? word : "…"}
      sub={[headline ? rest.join(" · ") : empty ? "" : all.data ? (allFailed ? failed[0].error : older || unknown ? "" : "No repository checked yet") : "Reading the postures", older ? `${older} on a server older than the page` : "", unknown ? `${unknown} with a status this page does not know` : "", notice ? feedNotice(notice.feeds)?.title : ""].filter(Boolean).join(" · ")}
      onOpen={go(securityAt(repos))}
    />
  );
}

function KSources({ repos }: { repos: RepoLake[] }) {
  const { feeds, error } = useFeeds();
  const tile = useFeedsTile(repos);
  const check = tile.kind === "check" ? tile.check : null;
  const ok = feeds?.filter((f) => f.status !== "failed").length ?? 0;
  return (
    <Kpi
      label="Advisory feeds"
      value={feeds ? `${ok}/${feeds.length}` : error ? "—" : "…"}
      level={check?.level}
      sub={feedsTileText(tile, !!error && !feeds)}
      onOpen={go(advisoriesAt(repos))}
    />
  );
}

// ── Panels ──────────────────────────────────────────────────────────────────────────────────────────────

function PCommits({ repos }: { repos: RepoLake[] }) {
  const pts = lakeMonths(repos);
  const shown = pts.slice(-36);
  const total = shown.reduce((n, p) => n + p.value, 0);
  return (
    <Panel title="Commits by month" description={pts.length ? `${num(total)} in the last ${plural(shown.length, "month")}` : undefined} aside={<More href="#/history">History</More>} pad>
      {shown.length > 1 ? <Trend points={shown} what="commits" partial height={150} /> : <Quiet>Not enough history for a chart yet.</Quiet>}
    </Panel>
  );
}

function PSecurity({ repos }: { repos: RepoLake[] }) {
  const all = usePostures(repos);
  const s = postureSum(all.data);
  return (
    <Panel title="Findings by severity" aside={<More href={securityAt(repos)}>Security</More>} pad>
      {!all.data ? (
        <Quiet>Reading the postures…</Quiet>
      ) : !s.graded.length ? (
        <Quiet>No repository checked yet. Security checks one from its manifests once the advisory feeds are in.</Quiet>
      ) : !s.read.length ? (
        <Quiet>{couldNot("read the findings", s.unread[0]?.gError ?? READ_FAILED)}</Quiet>
      ) : (
        <div className="flex flex-col gap-3">
          <p className="text-[12.5px]">
            <b className="text-[20px] font-semibold tabular-nums">{num(s.findings)}</b>
            <span className="text-muted-foreground"> findings in {plural(s.read.length, "repository", "repositories")} · {num(s.fixable)} fixable</span>
          </p>
          {s.unread.length ? (
            <p role="status" className="text-[11.5px]">
              {unreadNote(s.read.length, s.graded.length, s.unread.length, s.unread[0].gError)}
            </p>
          ) : null}
          <SeverityBar counts={s.counts} what="findings" />
          <SeverityLegend counts={s.counts} />
          <p className="text-muted-foreground text-[11.5px]">
            Findings in dependencies, commits, secrets and sensitive files, as the Security page counts them. Dangerous calls are not counted here.
          </p>
        </div>
      )}
    </Panel>
  );
}

function PPosture({ repos }: { repos: RepoLake[] }) {
  const all = usePostures(repos);
  const rows = all.data ?? [];
  return (
    <Panel title="Posture by repository" description={repos.length > HOW_MANY_POSTURES ? `the first ${HOW_MANY_POSTURES}` : undefined} aside={<More href={securityAt(repos)}>Security</More>} pad>
      {!all.data ? (
        <Quiet>Reading the postures…</Quiet>
      ) : (
        <>
        <FeedsBanner posture={feedPosture(rows)} className="mb-2" />
          <ul className="grid gap-x-6 gap-y-1 @xl:grid-cols-2">
            {rows.map(({ repo, p, error }) => {
              const n = postureNumbers(p);
              const view = postureView(p, error);
              const check = view.checks.find((c) => c.key === "vulns");
              const checked = view.kind === "status" && view.level !== "unchecked";
              return (
                <li key={repo} className="min-w-0">
                  <a href={lensAt("security", repo)} className="hover:bg-accent/60 -mx-1.5 flex items-center gap-2.5 rounded-lg px-1.5 py-1.5" title={error || view.cause.full || check?.why}>
                    {checked ? <StatusMark level={view.level} size={30} caption={false} /> : <span className="text-muted-foreground grid size-[30px] shrink-0 place-items-center rounded-full border text-[11px]">—</span>}
                    <span className="flex min-w-0 flex-1 flex-col">
                      <span className="truncate text-[12.5px] font-medium">{shortName(repo)}</span>
                      <span className={cn("line-clamp-2 text-[11.5px] break-words", checked ? LEVEL_TEXT_CLASS[view.level] : "text-muted-foreground")} title={error ? undefined : view.cause.full || undefined}>
                        {error ? "Not read" : view.kind === "older" ? view.word : checked ? badgeText(view) : check?.answer ?? view.word}
                      </span>
                    </span>
                    {n && checked ? (
                      <span className="text-muted-foreground shrink-0 text-right font-mono text-[11.5px]">
                        {num(n.findings)}
                        {n.kev ? <span className="ml-1.5 text-[var(--sev-high)]">KEV {n.kev}</span> : null}
                      </span>
                    ) : null}
                  </a>
                </li>
              );
            })}
          </ul>
        </>
      )}
    </Panel>
  );
}

function PRuns() {
  const now = useNow();
  const debug = useDebugOn();
  const known = !!useNotifications().gateway.data?.info;
  const r = useRuns(debug);
  const runs = r.data?.runs ?? [];
  return (
    <Panel title="Agent runs" description={runs.length ? `the latest ${runs.length}` : undefined} aside={debug ? <More href={debuggerAt("runs")}>Debugger</More> : null} pad>
      {known && !debug ? (
        <Quiet>The Debugger is off on this gateway, so its agent runs are not shown here.</Quiet>
      ) : r.error ? (
        <Quiet>Could not read the agent runs. Reload the page to try again.</Quiet>
      ) : !r.data ? (
        <Quiet>Reading the runs…</Quiet>
      ) : !runs.length ? (
        <Quiet>No agent has run yet. Ask one from the bar at the top; each answer is a run you can open here.</Quiet>
      ) : (
        <ul className="divide-y">
          {runs.slice(0, 8).map((run) => {
            const [label, tone] = runStateText(run.state);
            const at = tsMs(run.ended_at) || tsMs(run.started_at) || tsMs(run.created_at);
            const row = (
              <>
                <AgentMark name={run.agent} size={20} />
                <span className="flex min-w-0 flex-1 flex-col">
                  <span className="truncate text-[12.5px] font-medium">{run.agent}</span>
                  <span className="text-muted-foreground truncate text-[11.5px]">
                    <span className="font-mono">{run.id.slice(0, 8)}</span>
                    {run.error ? ` · ${run.error}` : ""}
                  </span>
                </span>
                <Pill tone={tone}>{label}</Pill>
                <span className="text-muted-foreground w-16 shrink-0 text-right text-[11.5px]">{at ? agoText(at, now) : ""}</span>
              </>
            );
            return (
              <li key={run.id}>
                {debug ? (
                  <a href={runPageAt(run.id)} className="hover:bg-accent/60 -mx-1.5 flex items-center gap-2.5 rounded-lg px-1.5 py-2">
                    {row}
                  </a>
                ) : (
                  <div className="flex items-center gap-2.5 py-2">{row}</div>
                )}
              </li>
            );
          })}
        </ul>
      )}
    </Panel>
  );
}

function PAgents() {
  const { list, ready: readyAgents } = useAgentAvailability();
  const pub = usePublic();
  const agents = list.data?.agents ?? [];
  const ready = readyAgents.length;
  return (
    <Panel
      title="Agents"
      description={agents.length ? `${ready} of ${agents.length} ready` : undefined}
      aside={
        <a href={MANAGE_AGENTS} className="hit hover:text-foreground inline-flex shrink-0 items-center gap-1 whitespace-nowrap" title="Settings › Agents turns agents on, keys and tests them">
          <Settings2 className="size-3.5" /> Manage
        </a>
      }
      pad
    >
      {pub ? (
        <Quiet>Agents are off on this public server.</Quiet>
      ) : list.error ? (
        <Quiet>Could not read the agents. Reload the page to try again.</Quiet>
      ) : !list.data ? (
        <Quiet>Reading the agents…</Quiet>
      ) : !agents.length ? (
        <Quiet>No agents in ahto's config file.</Quiet>
      ) : (
        <ul className="grid gap-x-6 @xl:grid-cols-2">
          {agents.map((a) => {
            const s = stateOf(a);
            return (
              <li key={a.name} className="flex items-center gap-2.5 py-1.5">
                <AgentMark name={a.name} size={26} />
                <span className="flex min-w-0 flex-1 flex-col">
                  <span className="truncate text-[12.5px] font-medium">
                    {a.name}
                    {a.name === list.data?.default_agent ? <span className="text-muted-foreground font-normal"> · default</span> : null}
                  </span>
                  <span className="text-muted-foreground truncate text-[11.5px]">{providerOf(a.name)}</span>
                </span>
                <span className="text-muted-foreground flex max-w-[45%] min-w-0 items-center gap-1.5 text-[11.5px]" title={s.text}>
                  <Dot tone={s.ready ? "ok" : "idle"} />
                  <span className="truncate">{s.ready ? "Ready" : s.text}</span>
                </span>
              </li>
            );
          })}
        </ul>
      )}
    </Panel>
  );
}

function PRepos({ repos }: { repos: RepoLake[] }) {
  const canAdd = useAllowed(RPC.addRepository);
  const pins = usePins();
  return (
    <Panel title="Repositories" description={plural(repos.length, "repository", "repositories")} aside={<More href="#/code">See all</More>} pad>
      <div className="grid gap-3 @xl:grid-cols-2 @4xl:grid-cols-3">
        {homeRepos(repos, pins, canAdd ? 5 : 6).map((r) => (
          <RepoCard key={r.repo} r={r} pinnable />
        ))}
        {canAdd ? (
          <ReadOnly off={!canAdd}>
            <button
              type="button"
              onClick={() => openAdd()}
              className="text-muted-foreground hover:border-foreground/30 flex flex-col justify-center gap-2 rounded-xl border border-dashed px-4 py-3.5 text-left transition-colors"
            >
              <span className="text-foreground grid size-8 place-items-center rounded-lg border">
                <Plus className="size-4" />
              </span>
              <span className="text-foreground font-semibold">Add a repository</span>
              <span className="text-[12px] leading-normal">A Git URL or a folder on this machine. ahto reads its whole history into the lake.</span>
            </button>
          </ReadOnly>
        ) : null}
      </div>
    </Panel>
  );
}

function PLenses() {
  return (
    <Panel title="Look at it another way" pad>
      <div className="grid grid-cols-2 gap-2.5 @xl:grid-cols-3 @4xl:grid-cols-5">
        {LENS_TILES.map(([id, name, text, icon]) => (
          <a key={id} href={`#/${id}`} className={cn(CARD, "hover:border-foreground/25 flex flex-col gap-1.5 p-3 transition-colors")}>
            <span className="bg-muted/50 grid size-7 place-items-center rounded-md border">{icon}</span>
            <b className="font-semibold">{name}</b>
            <span className="text-muted-foreground text-[12px] leading-[1.45]">{text}</span>
          </a>
        ))}
      </div>
    </Panel>
  );
}

function PHot({ repos }: { repos: RepoLake[] }) {
  const hot = hotSpotsOf(repos, 6);
  return (
    <Panel title={repos.length > 1 ? "Hot spots across the lake" : "Hot spots"} description="files changed most" pad>
      {hot.length ? (
        <ul className="flex flex-col gap-2">
          {hot.map((f) => {
            const cut = f.path.lastIndexOf("/") + 1;
            return (
              <li key={f.repo + f.path}>
                <a
                  href={formatCode({ view: "blob", repo: f.repo, ref: "HEAD", path: f.path })}
                  title={`${f.path} in ${shortName(f.repo)}: ${plural(f.commits, "change")}${f.authors ? ` by ${plural(f.authors, "person", "people")}` : ""}`}
                  className="hit group flex items-center gap-3"
                >
                  <span className="w-[45%] truncate font-mono text-[12px] group-hover:underline">
                    <span className="text-muted-foreground">{f.path.slice(0, cut)}</span>
                    {f.path.slice(cut)}
                  </span>
                  <Fill className="flex-1" value={f.commits / hot[0].commits} />
                  <span className="w-8 text-right font-mono text-[12px]">{f.commits}</span>
                </a>
              </li>
            );
          })}
        </ul>
      ) : (
        <Quiet>No file changed more than once yet.</Quiet>
      )}
    </Panel>
  );
}

function PLately({ repos }: { repos: RepoLake[] }) {
  const latest = latestOf(repos, 6);
  return (
    <Panel title="Lately" aside={<More href="#/history">History</More>} pad>
      {latest.length ? (
        <ul className="flex flex-col gap-3">
          {latest.map((c) => (
            <li key={c.repo + c.commit}>
              <a href={formatCode({ view: "commit", repo: c.repo, id: c.commit })} className="group flex gap-2.5">
                <Avatar name={c.author} />
                <span className="flex min-w-0 flex-col gap-px">
                  <span className="truncate leading-[1.4] group-hover:underline">{c.subject}</span>
                  <span className="text-muted-foreground truncate text-[11.5px]">
                    {c.author.trim() || <i>no name in git</i>} · <span className="font-mono">{c.commit.slice(0, 7)}</span> · {dayText(c.time)}
                    {repos.length > 1 ? ` · ${shortName(c.repo)}` : ""}
                  </span>
                </span>
              </a>
            </li>
          ))}
        </ul>
      ) : (
        <Quiet>No changes in the lake yet.</Quiet>
      )}
    </Panel>
  );
}

function PPeople({ repos }: { repos: RepoLake[] }) {
  const people = peopleOf(repos);
  const all = peopleCount(repos);
  const top = people?.[0]?.commits ?? 1;
  const at = lakeContext(repos).at;
  // The list is the most active of each repository; the count says whether it is people or author entries.
  const total = all ? (all.exact ? `${peopleText(all)} in all` : `${peopleText(all)} across ${plural(repos.length, "repository", "repositories")}`) : undefined;
  return (
    <Panel title="People" description={total} pad>
      {people?.length ? (
        <ul className="grid gap-x-6 gap-y-2 @2xl:grid-cols-2">
          {people.slice(0, 8).map((p, i) => (
            <li key={p.email || p.name || i} className="flex min-w-0 items-center gap-2.5">
              <Avatar name={p.name} />
              <PersonName {...p} at={p.repo ?? at} className="w-32 shrink-0" />
              <Fill className="flex-1" value={p.commits / top} />
              <span className="text-muted-foreground w-12 text-right font-mono text-[12px]">{num(p.commits)}</span>
            </li>
          ))}
        </ul>
      ) : (
        <Quiet>The lake has not listed its people yet.</Quiet>
      )}
    </Panel>
  );
}

function PAdvisories({ repos }: { repos: RepoLake[] }) {
  const r = useAdvisories({ pageSize: 6, order: "epss" });
  const shown = r.data ?? r.last;
  return (
    <Panel title="Most likely to be exploited" description="by EPSS, every ecosystem" aside={<More href={advisoriesAt(repos)}>Advisories</More>}>
      {r.error && !shown ? <Quiet>Could not read the advisory feeds. Reload the page to try again.</Quiet> : <AdvisoryRows rows={shown?.advisories ?? []} hash={advisoriesAt(repos)} empty={shown ? "No advisories synced yet." : "Reading the advisories…"} />}
    </Panel>
  );
}

function PKev({ repos }: { repos: RepoLake[] }) {
  const r = useAdvisories({ kevOnly: true, pageSize: 6, order: "published" });
  const shown = r.data ?? r.last;
  return (
    <Panel title="Known exploited, newest" aside={<More href={withQuery(advisoriesAt(repos), { kev: "1" })}>All</More>}>
      {r.error && !shown ? <Quiet>Could not read the advisory feeds. Reload the page to try again.</Quiet> : <AdvisoryRows rows={shown?.advisories ?? []} hash={advisoriesAt(repos)} empty={shown ? "No known-exploited advisories synced yet." : "Reading the advisories…"} />}
    </Panel>
  );
}

function PSources({ repos }: { repos: RepoLake[] }) {
  const now = useNow(60_000);
  const { feeds, error } = useFeeds();
  const tile = useFeedsTile(repos);
  return (
    <Panel title="Advisory feeds" description={tile.kind === "check" || tile.kind === "older" ? feedsTileText(tile, false) : undefined} aside={<More href={advisoriesAt(repos)}>Advisories</More>} pad>
      {error && !feeds ? (
        <Quiet>Could not read the feeds. Reload the page to try again.</Quiet>
      ) : !feeds ? (
        <Quiet>Reading the feeds…</Quiet>
      ) : !feeds.length ? (
        <Quiet>No feed synced yet. Security syncs OSV, KEV and EPSS when you ask it to.</Quiet>
      ) : (
        <ul className="divide-y">
          {feeds.map((f) => (
            <li key={f.name} className="flex items-center gap-2.5 py-1.5 text-[12.5px]">
              <Dot tone={feedFailed(f) ? "bad" : "ok"} title={f.status} />
              <span className="min-w-0 flex-1 truncate font-mono text-[12px]">{f.name}</span>
              <span className="text-muted-foreground shrink-0 font-mono text-[11.5px]">{num(f.records)}</span>
              <span className="text-muted-foreground w-20 shrink-0 text-right text-[11.5px]">{f.fetched ? agoText(f.fetched, now) : "never"}</span>
            </li>
          ))}
        </ul>
      )}
    </Panel>
  );
}

function PTasks() {
  const pub = usePublic();
  const r = useTasks(pub === false);
  const tasks = r.data ?? [];
  const open = tasks.filter((t) => !closed(t.state)).sort((a, b) => b.updated_at.localeCompare(a.updated_at));
  return (
    <Panel title="Tasks" description={r.data ? `${num(open.length)} open of ${num(tasks.length)}` : undefined} aside={<More href="#/tasks">Tasks</More>} pad>
      {pub ? (
        <Quiet>Tasks are off on this public server.</Quiet>
      ) : r.error ? (
        <Quiet>Could not read the tasks. Reload the page to try again.</Quiet>
      ) : !r.data ? (
        <Quiet>Reading the tasks…</Quiet>
      ) : !tasks.length ? (
        <Quiet>No tasks yet.</Quiet>
      ) : (
        <div className="flex flex-col gap-3">
          <HBars rows={STATES.map((s) => ({ key: s.k, label: s.name, value: tasks.filter((t) => stateKey(t.state) === s.k).length }))} />
          <ul className="flex flex-col gap-1">
            {open.slice(0, 3).map((t) => (
              <li key={t.id}>
                <a href={`#/tasks/${encodeURIComponent(t.id)}`} className="hover:text-foreground text-muted-foreground block truncate text-[12px]">
                  {t.title}
                </a>
              </li>
            ))}
          </ul>
        </div>
      )}
    </Panel>
  );
}

function PFunctions() {
  const r = useFunctions();
  const all = r.data ?? [];
  const added = all.filter((f) => !isBuiltin(f)).sort((a, b) => addedMs(b) - addedMs(a));
  return (
    <Panel title="Functions" description={r.data ? `${all.length - added.length} built in · ${added.length} added` : undefined} aside={<More href="#/functions">Functions</More>} pad>
      {r.error ? (
        <Quiet>Could not read the functions. Reload the page to try again.</Quiet>
      ) : !r.data ? (
        <Quiet>Reading the functions…</Quiet>
      ) : (
        <ul className="flex flex-col gap-2">
          {(added.length ? added : all).slice(0, 5).map((f) => (
            <li key={f.name} className="flex items-center gap-2 text-[12.5px]">
              <a href={`#/functions/${encodeURIComponent(f.name)}`} className="hit min-w-0 flex-1 truncate font-mono text-[12px] hover:underline">
                {f.name}
              </a>
              <span className="text-muted-foreground shrink-0 text-[11.5px]">{isBuiltin(f) ? "built in" : addedMs(f) ? dayText(addedMs(f)) : "added"}</span>
            </li>
          ))}
        </ul>
      )}
    </Panel>
  );
}

function PCrashes() {
  const now = useNow();
  const on = useDebugOn();
  const r = useCrashes(on);
  const groups = r.data?.crashes ?? [];
  return (
    <Panel title="Crashes" description={groups.length ? plural(groups.length, "kind", "kinds") : undefined} aside={on ? <More href={debuggerAt("crashes")}>Debugger</More> : null} pad>
      {!on ? (
        <Quiet>The Debugger is off on this gateway, so its crashes are not shown here.</Quiet>
      ) : r.error ? (
        <Quiet>Could not read the Debugger. Reload the page to try again.</Quiet>
      ) : !r.data ? (
        <Quiet>Reading the crashes…</Quiet>
      ) : !groups.length ? (
        <Quiet>No crash reported.</Quiet>
      ) : (
        <ul className="divide-y">
          {groups.slice(0, 6).map((c) => (
            <li key={c.id}>
              <a href={crashAt(c.id)} className="hover:bg-accent/60 -mx-1.5 flex items-center gap-2.5 rounded-lg px-1.5 py-1.5">
                <span className="flex min-w-0 flex-1 flex-col">
                  <span className="truncate font-mono text-[12px]">{c.panic || "panic"}</span>
                  <span className="text-muted-foreground truncate text-[11.5px]">
                    {c.service}
                    {c.version ? ` ${c.version}` : ""}
                    {c.top?.function ? ` · ${c.top.function}` : ""}
                  </span>
                </span>
                <span className="shrink-0 font-mono text-[12px]">×{num(c.count)}</span>
                <span className="text-muted-foreground w-16 shrink-0 text-right text-[11.5px]">{c.last_seen ? agoText(tsMs(c.last_seen), now) : ""}</span>
              </a>
            </li>
          ))}
        </ul>
      )}
    </Panel>
  );
}

function PSync({ repos }: { repos: RepoLake[] }) {
  const now = useNow();
  const s = useSyncState(repos);
  return (
    <Panel
      title="Sync"
      description={s.syncing ? `${s.syncing} syncing now` : s.failed ? `${s.failed} failed last time` : "every repository read"}
      aside={<More href="#/code">Repositories</More>}
      pad
    >
      <ul className="grid gap-x-6 @2xl:grid-cols-2">
        {s.rows.map(({ r, job }) => (
          <li key={r.repo} className="flex min-w-0 items-center gap-2.5 border-b py-1.5 last:border-b-0">
            <a href={overviewOf(r.repo)} className="hit min-w-16 flex-1 truncate text-[12.5px] font-medium hover:underline">
              {shortName(r.repo)}
            </a>
            {/* A running sync's stage can be long: it gets the next-sync room and clips rather than push the row wide. */}
            <span className={cn("overflow-hidden whitespace-nowrap", job ? "min-w-0" : "shrink-0")}>
              <RepoState r={r} job={job} />
            </span>
            {job ? null : (
              <span className="text-muted-foreground w-24 shrink-0 truncate text-right text-[11.5px]">
                {r.sync?.interval ? (r.sync.next ? `next ${untilText(r.sync.next, now)}` : intervalText(r.sync.interval)) : r.sync?.last ? `read ${agoText(r.sync.last, now)}` : "by hand"}
              </span>
            )}
          </li>
        ))}
      </ul>
    </Panel>
  );
}

function Ask({ repos }: { repos: RepoLake[] }) {
  return <LakeSearch lake={repos} />;
}

// ── The boxes and the boards ────────────────────────────────────────────────────────────────────────────

export type BoxKind = "top" | "kpi" | "panel";
export type BoxDef = { title: string; kind: BoxKind; Body: Body };

export const BOXES: Record<string, BoxDef> = {
  ask: { title: "Ask bar", kind: "top", Body: Ask },
  "k:commits": { title: "Commits this month", kind: "kpi", Body: KCommits },
  "k:authors": { title: "Active people", kind: "kpi", Body: KAuthors },
  "k:findings": { title: "Findings", kind: "kpi", Body: KFindings },
  "k:kev": { title: "Known exploited", kind: "kpi", Body: KKev },
  "k:sync": { title: "In sync", kind: "kpi", Body: KSync },
  "k:lake": { title: "Lake size", kind: "kpi", Body: KLake },
  "k:repos": { title: "Repositories", kind: "kpi", Body: KRepos },
  "k:crashes": { title: "Crashes", kind: "kpi", Body: KCrashes },
  "k:grades": { title: "Security status", kind: "kpi", Body: KStatus },
  "k:sources": { title: "Advisory feeds", kind: "kpi", Body: KSources },
  "p:commits": { title: "Commits by month", kind: "panel", Body: PCommits },
  "p:security": { title: "Findings by severity", kind: "panel", Body: PSecurity },
  "p:posture": { title: "Posture by repository", kind: "panel", Body: PPosture },
  "p:runs": { title: "Agent runs", kind: "panel", Body: PRuns },
  "p:agents": { title: "Agents", kind: "panel", Body: PAgents },
  "p:repos": { title: "Repositories", kind: "panel", Body: PRepos },
  "p:lenses": { title: "Look at it another way", kind: "panel", Body: PLenses },
  "p:hot": { title: "Hot spots", kind: "panel", Body: PHot },
  "p:lately": { title: "Lately", kind: "panel", Body: PLately },
  "p:people": { title: "People", kind: "panel", Body: PPeople },
  "p:adv": { title: "Most likely to be exploited", kind: "panel", Body: PAdvisories },
  "p:kev": { title: "Known exploited, newest", kind: "panel", Body: PKev },
  "p:sources": { title: "Advisory feeds", kind: "panel", Body: PSources },
  "p:tasks": { title: "Tasks", kind: "panel", Body: PTasks },
  "p:fn": { title: "Functions", kind: "panel", Body: PFunctions },
  "p:debug": { title: "Crashes", kind: "panel", Body: PCrashes },
  "p:sync": { title: "Sync", kind: "panel", Body: PSync },
};

/** A board from [id, width] pairs; a tile or the ask bar has no width. */
const board = (items: readonly (string | readonly [string, Board["spans"][string]])[]): Board => {
  const ids: string[] = [];
  const spans: Record<string, Board["spans"][string]> = {};
  for (const x of items) {
    if (typeof x === "string") ids.push(x);
    else {
      ids.push(x[0]);
      spans[x[0]] = x[1];
    }
  }
  return { ids, spans };
};

export const BOARDS: Record<View, Board> = {
  command: board([
    "ask",
    "k:commits",
    "k:authors",
    "k:findings",
    "k:kev",
    "k:sync",
    "k:lake",
    ["p:commits", 8],
    ["p:security", 4],
    ["p:runs", 7],
    ["p:agents", 5],
    ["p:repos", 12],
    ["p:lately", 7],
    ["p:hot", 5],
    ["p:adv", 8],
    ["p:kev", 4],
    ["p:tasks", 4],
    ["p:fn", 4],
    ["p:debug", 4],
    ["p:people", 7],
    ["p:sync", 5],
    ["p:lenses", 12],
  ]),
  fleet: board(["ask", "k:repos", "k:sync", "k:lake", "k:commits", "k:authors", "k:crashes", ["p:sync", 7], ["p:agents", 5], ["p:runs", 12], ["p:repos", 12], ["p:commits", 8], ["p:people", 4]]),
  health: board([
    "ask",
    "k:findings",
    "k:kev",
    "k:grades",
    "k:sources",
    "k:crashes",
    "k:sync",
    ["p:posture", 7],
    ["p:security", 5],
    ["p:adv", 7],
    ["p:kev", 5],
    ["p:sources", 5],
    ["p:debug", 7],
    ["p:sync", 12],
  ]),
};

/** Each tab's line under its heading. */
export const INTRO: Record<View, string> = {
  command: "Everything the lake knows, on one page.",
  fleet: "The repositories, how they sync, and the agents that work on them.",
  health: "Posture, findings, known-exploited packages, crashes and sync health.",
};
