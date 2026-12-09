// The Security lens (atlas/prd/0002-ahto-ui-code-browser.md, chunks 49 and 50): is anything wrong with this
// repository at the chosen commit, and how deep does it go. Six tabs, each its own address (`?tab=`):
// Overview (the grade, the safety level over every check, the headline numbers and the charts), Findings
// (every known flaw in the dependencies, filtered and ranked), Dependencies (what the commit pulls in),
// Advisories (ahto's advisory lake, searched), Maintenance (who keeps the code, by folder and month) and
// Sources (the advisory feeds and when they last synced). Every number is ahto's: SecurityService (RFC 0009)
// for the flaws and the feeds, SourceService.GetUpkeep and StreamActivity for the upkeep.
// People are shown by name only: GetUpkeep carries emails and they never reach the page.
import { timestampMs } from "@bufbuild/protobuf/wkt";
import { cn } from "@inorbithr/ui/frame/cn";
import { ArrowRight } from "lucide-react";
import { Fragment, useMemo, useState, type ReactNode } from "react";
import { useLoad } from "../api.ts";
import { formatCode, withQuery } from "../code-route.ts";
import { bytesText, dayText, plural } from "../format.ts";
import { usePlay } from "../playback.ts";
import { Avatar, Dot, GRID, Note, Panel, PersonName, TabNav, useHashQuery } from "../parts.tsx";
import {
  busFactor,
  changeMap,
  codeCheck,
  feedFailed,
  ecosystems,
  foldersLine,
  gradedCount,
  heatLevel,
  int,
  LEVEL_TEXT,
  maintenanceCheck,
  ownershipCheck,
  osvEcosystems,
  people,
  safety,
  type Check,
  type Ecosystem,
  type Person,
  badgeCause,
} from "../security-data.ts";
import { getUpkeep, streamActivity, type ActivityBucket, type GetSourcesResponse } from "../source.ts";
import { groupUnder, stepsBetween, upkeep, upkeepState, UPKEEP_TEXT, type Month, type UpkeepState } from "../workbench-data.ts";
import { blobHref, Frame, join, num, useFiles } from "./lenses.tsx";
import { AdvisoriesTab, AdvisoryDrawer, ms, useSources } from "./security-advisories.tsx";
import { LEVEL_ICON, LEVEL_TEXT_CLASS } from "../charts.tsx";
import { DependenciesTab, FindingsTab, gradedQuery, useDependencies, useFindings, usePosture, vulnerableQuery } from "./security-findings.tsx";
import type { FeedState } from "../gen/ahto/security/v1/security_pb.ts";
import { OverviewTab, PostureKpis, useChecks, Verdict } from "./security-overview.tsx";
import { Bars, monthsOf, monthsText, monthText, NotYet, UPKEEP_DOT, upkeepWhy, useMonths, type At } from "./workbench.tsx";

/** GetUpkeep for the path at the shown commit, or at a Play frame (its own commit, judged at its end). Null
 *  while it loads, so an answer for another path or frame is never shown against this one. */
function useUpkeep(here: At) {
  const play = usePlay();
  const commit = play?.commit ?? here.commit;
  const asOf = play ? play.end - 1 : undefined;
  const key = `${here.repo}\u0000${commit}\u0000${here.path}\u0000${asOf ?? "now"}`;
  const a = useLoad(
    async () => {
      const r = await getUpkeep(here.repo, commit, here.path, asOf);
      const ms = (t?: Parameters<typeof timestampMs>[0]) => (t ? timestampMs(t) : undefined);
      return {
        key,
        last: ms(r.lastChange),
        idle: r.monthsIdle,
        authors: r.authors,
        asOf: ms(r.asOf) ?? asOf ?? Date.now(),
        active: people(r.activeAuthors.map((o) => ({ name: o.name, commits: Number(o.commits), last: ms(o.lastTime) }))),
      };
    },
    key,
  );
  return { data: a.data?.key === key ? a.data : null, error: a.error };
}

/** Each folder's upkeep from its activity, every folder in one StreamActivity (not one call per row, chunk
 *  43). Null while the folders (`paths`, null until the tree is read) or their activity are read. A folder
 *  the lake has no history for is null; a stream that fails leaves every folder null. */
function useFolderUpkeep(here: At, paths: string[] | null, now: number) {
  const key = `${here.repo}\u0000${here.commit}\u0000folders\u0000${paths ? paths.join("\u0000") : "reading"}`;
  const a = useLoad(
    async (signal) =>
      paths && {
        key,
        rows: await streamActivity(here.repo, here.commit, paths, "month", signal).catch(() => [] as ActivityBucket[][]),
      },
    key,
  );
  return useMemo(() => {
    if (!paths || a.data?.key !== key) return null;
    const rows = a.data.rows;
    const out = new Map<string, ReturnType<typeof upkeep> | null>();
    const months = paths.map((p, i) => {
      const m = monthsOf(rows[i] ?? [], now);
      const u = upkeep(m, now);
      out.set(p, u.state === "unknown" ? null : u);
      return m;
    });
    // The 24 months up to now; when no folder changed in them, the 24 up to the latest change, so the map
    // shows when the work stopped rather than an empty grid (its range is always written above it).
    const latest = Math.max(0, ...[...out.values()].map((u) => u?.last ?? 0));
    const end = latest && stepsBetween(latest, now, "month") >= MAP_MONTHS ? latest : now;
    return { per: out, map: changeMap(months, end, MAP_MONTHS) };
  }, [a.data, key, now, paths]);
}

const TONE_BAR: Record<UpkeepState, string> = {
  active: "bg-success",
  slowing: "bg-warning",
  unmaintained: "bg-destructive",
  unknown: "bg-muted-foreground",
};
const DASH = "—";
/** The change map's five shades of one hue, none to the busiest month (heatLevel). */
const HEAT = ["bg-muted", "bg-[var(--tone-blue)]/30", "bg-[var(--tone-blue)]/55", "bg-[var(--tone-blue)]/80", "bg-[var(--tone-blue)]"];
const MAP_MONTHS = 24;
const commitsText = (n: number) => `${num(n)} ${n === 1 ? "commit" : "commits"}`;

const TABS = ["overview", "findings", "dependencies", "advisories", "maintenance", "sources"] as const;
type Tab = (typeof TABS)[number];
const TAB_TEXT: Record<Tab, string> = {
  overview: "Overview",
  findings: "Findings",
  dependencies: "Dependencies",
  advisories: "Advisories",
  maintenance: "Maintenance",
  sources: "Sources",
};
const tabOf = (v: string | null): Tab => (TABS as readonly string[]).includes(v ?? "") ? (v as Tab) : "overview";

/** The safety level at the shown commit (or Play frame): the posture, the upkeep, and every check over them.
 *  Shared by the lens and the code lens's Security summary, so both say the same thing. */
function useSafety(here: At, now: number) {
  const up = useUpkeep(here);
  const posture = usePosture(here);
  const state: UpkeepState | null = up.data ? (up.data.last === undefined ? "unknown" : upkeepState(up.data.idle)) : null;
  const p = posture.data;
  const upkeepChecks: Check[] = [
    maintenanceCheck(
      state,
      up.error
        ? up.error
        : !up.data
          ? "GetUpkeep for this path"
          : up.data.last === undefined
            ? "the lake has no commits for this path"
            : `last change ${dayText(up.data.last)}${up.data.idle ? `, ${monthsText(up.data.idle)} ago` : ", this month"}`,
    ),
    up.data
      ? ownershipCheck(busFactor(up.data.active), up.data.active.length)
      : { key: "ownership", name: "Ownership", level: "unchecked", answer: up.error ? "Could not ask" : "Reading…", why: up.error ?? "GetUpkeep for this path" },
    codeCheck(p),
  ];
  const checks = useChecks(p, upkeepChecks, now);
  return { up, posture, p, state, checks, level: safety(checks, p?.feeds).level };
}

/** The code lens's Security tab: the Security lens's verdict and headline numbers, each opening the lens. */
export function SecuritySummary({ here, now }: { here: At; now: number }) {
  const { posture, p, checks } = useSafety(here, now);
  const vuln = useDependencies(vulnerableQuery(here));
  const graded = useFindings(gradedQuery(here));
  const base = formatCode({ view: "security", repo: here.repo, ref: here.ref || "HEAD", path: here.path });
  return (
    <div className="@container flex flex-col gap-3">
      {posture.error && !p ? <Note>ahto could not check this commit: {posture.error}.</Note> : null}
      <Verdict posture={p} checks={checks} base={base} />
      <PostureKpis posture={p} graded={graded.data ?? null} checks={checks} vulnDeps={vuln.data ? int(vuln.data.total) : null} now={now} base={base} />
      <a href={base} className="text-muted-foreground hover:text-foreground inline-flex items-center gap-1 self-start text-[13px] font-medium">
        Open the Security lens for findings, dependencies, advisories and upkeep <ArrowRight className="size-3.5" aria-hidden />
      </a>
    </div>
  );
}

export default function Security({ here }: { here: At }) {
  const { hash, params } = useHashQuery();
  const tab = tabOf(params.get("tab"));
  const { months, now } = useMonths(here, here.path);
  const { files, cut, cutText } = useFiles(here);
  const sources = useSources();
  const folders = useMemo(() => (files ? groupUnder(files, here.path).filter((g) => g.folder).slice(0, 24) : []), [files, here.path]);
  const paths = useMemo(() => folders.map((g) => join(here.path, g.name)), [folders, here.path]);
  // The folders' activity is one stream: read it only when the Maintenance tab shows it.
  const fu = useFolderUpkeep(here, files && tab === "maintenance" ? paths : null, now);
  const eco = useMemo(() => (files ? ecosystems(files) : null), [files]);

  const { up, posture, p, state, checks, level } = useSafety(here, now);
  const where = here.path ? `${here.path}/` : "this repository";
  const LevelIcon = LEVEL_ICON[level];
  const own = p?.exposure.length ? p.exposure.map((e) => e.ecosystem) : osvEcosystems(eco ?? []);
  const manifests = p ? p.manifests.length : (eco?.reduce((n, e) => n + e.files.length, 0) ?? 0);

  const counts: Partial<Record<Tab, number>> = {
    findings: p ? gradedCount(p) : undefined,
    dependencies: p?.dependencies ? int(p.dependencies.total) : undefined,
    sources: sources.data ? sources.data.sources.length : undefined,
  };
  const tabs = (
    <TabNav
      label="Security"
      className="bg-background px-4"
      current={tab}
      tabs={TABS.map((k) => ({
        key: k,
        href: withQuery(hash, { tab: k === "overview" ? null : k, id: null }),
        text: TAB_TEXT[k],
        count: counts[k],
        icon:
          k === "overview" ? (
            <LevelIcon className={cn("size-3.5", LEVEL_TEXT_CLASS[level])} aria-hidden />
          ) : k === "maintenance" && state ? (
            <span className={cn("size-1.5 rounded-full", TONE_BAR[state])} aria-hidden />
          ) : null,
      }))}
    />
  );
  const fallback = <DependenciesPanel here={here} eco={eco} cutText={cut ? cutText : ""} where={where} />;

  const word = levelWord(checks, p?.feeds);
  const cause = level === "risk" || level === "watch" ? badgeCause(checks) : { label: "", full: "" };
  return (
    <Frame
      here={here}
      lens="Security"
      tabs={tabs}
      badge={
        <span
          className={cn("inline-flex max-w-full items-center gap-1 rounded-full border px-2 py-0.5 text-[11.5px] font-medium", LEVEL_TEXT_CLASS[level])}
          title={cause.full || undefined}
          aria-label={cause.full ? `${word}. ${cause.full}` : undefined}
        >
          <LevelIcon className="size-3.5 shrink-0" aria-hidden />
          <span className="truncate">{cause.label ? `${word} · ${cause.label}` : word}</span>
        </span>
      }
      meta={
        p
          ? `${plural(int(p.dependencies?.total), "dependency", "dependencies")} · ${plural(manifests, "manifest")}${p.commit ? ` · ${p.commit.slice(0, 12)}` : ""}`
          : files
            ? `${plural(folders.length, "folder")} · ${plural(manifests, "manifest")} · ${plural(files.length, "file")}`
            : null
      }
    >
      {/* Breakpoints follow this pane, not the window: the explorer and the inspector take a third of it. The
          drawer stays outside, as a container is the containing block of a fixed child. */}
      <div className="@container flex flex-col gap-3.5">
      {tab === "overview" ? (
        <OverviewTab here={here} posture={p} postureError={posture.error} checks={checks} now={now} fallback={fallback} />
      ) : tab === "findings" ? (
        <FindingsTab here={here} />
      ) : tab === "dependencies" ? (
        posture.error && !p ? (
          <div className="flex flex-col gap-3">
            <Note>ahto could not read this commit's dependencies: {posture.error}. The manifest files in the tree are below.</Note>
            {fallback}
          </div>
        ) : (
          <DependenciesTab here={here} posture={p} />
        )
      ) : tab === "advisories" ? (
        <AdvisoriesTab own={own} />
      ) : tab === "maintenance" ? (
        <>
          <UpkeepPanel up={up} state={state} months={months} where={where} repo={here.repo} />
          <FoldersPanel here={here} folders={folders} paths={paths} per={fu?.per ?? null} reading={!files} />
          {fu && fu.map.max > 0 ? <ChangeMap names={folders.map((g) => g.name)} map={fu.map} now={now} /> : null}
        </>
      ) : (
        <SourcesTab sources={sources.data} error={sources.error} now={now} />
      )}
      </div>
      <AdvisoryDrawer />
    </Frame>
  );
}

/** The badge's word: the safety level, or the count of checks still reading. */
function levelWord(checks: readonly Check[], feeds?: FeedState) {
  const s = safety(checks, feeds);
  if (s.level !== "unchecked") return LEVEL_TEXT[s.level];
  return checks.some((c) => c.answer === "Reading…") ? "Checking…" : "Not checked";
}

/** The advisory feeds ahto keeps in its lake: each one's state, size and last sync. The server syncs them on
 *  its own timer; the page only reads (no sync button: the public site is read-only). */
function SourcesTab({ sources, error, now }: { sources: GetSourcesResponse | null; error: string | null; now: number }) {
  const rows = sources?.sources ?? [];
  const failed = rows.filter(feedFailed).length;
  const records = rows.reduce((n, s) => n + int(s.records), 0);
  const bytes = rows.reduce((n, s) => n + int(s.bytes), 0);
  const oldest = rows.length ? Math.min(...rows.map((s) => ms(s.fetched) ?? 0)) : 0;
  return (
    <>
      <div className="grid gap-3 @xl:grid-cols-2 @4xl:grid-cols-4">
        <SourceFact label="Feeds" value={sources ? num(rows.length) : "…"} sub={sources ? (failed ? `${num(failed)} failed their last sync` : "every one synced") : (error ?? "GetSources")} tone={failed ? "text-destructive" : undefined} />
        <SourceFact label="Records" value={sources ? num(records) : "…"} sub="advisories, KEV entries and EPSS scores" />
        <SourceFact label="Kept in the lake" value={sources ? bytesText(bytes) : "…"} sub="as fetched, before indexing" />
        <SourceFact label="Oldest sync" value={oldest ? `${ageShort(now - oldest)} ago` : sources ? DASH : "…"} sub={oldest ? dayText(oldest) : "the server syncs on its own timer"} />
      </div>
      <Panel title="Advisory feeds" description="Synced by the server on a timer; this page only reads them">
        {error && !sources ? (
          <Note>ahto could not list its feeds: {error}</Note>
        ) : !sources ? (
          <Note>Reading…</Note>
        ) : !rows.length ? (
          <Note>ahto has not synced a feed yet.</Note>
        ) : (
          <div className="overflow-x-auto">
            <table className="w-full min-w-[640px] text-[12.5px]">
              <thead className="text-muted-foreground text-left text-[11.5px]">
                <tr className="border-b">
                  <th className="px-3.5 py-2 font-medium">Feed</th>
                  <th className="px-3 py-2 font-medium">State</th>
                  <th className="px-3 py-2 text-right font-medium">Records</th>
                  <th className="px-3 py-2 text-right font-medium">Size</th>
                  <th className="px-3 py-2 font-medium">Fetched</th>
                  <th className="px-3 py-2 font-medium">Changed</th>
                  <th className="px-3.5 py-2 text-right font-medium">Took</th>
                </tr>
              </thead>
              <tbody className="divide-y">
                {rows.map((s) => {
                  const bad = feedFailed(s);
                  const fetched = ms(s.fetched);
                  const changed = ms(s.changed);
                  return (
                    <tr key={s.name} className="align-top">
                      <td className="px-3.5 py-2">
                        <span className="font-mono text-[12px] font-medium">{s.name}</span>
                        {s.url ? <span className="text-muted-foreground block max-w-[34ch] truncate font-mono text-[11px]">{s.url}</span> : null}
                        {s.error ? <span className="text-destructive block text-[11.5px] text-pretty">{s.error}</span> : null}
                      </td>
                      <td className="px-3 py-2">
                        <span className={cn("inline-flex items-center gap-1.5", bad ? "text-destructive" : "text-success")}>
                          <Dot tone={bad ? "bad" : "ok"} />
                          {bad ? (s.status && s.status !== "failed" ? s.status : "Failed") : s.status === "unchanged" ? "Unchanged" : "Synced"}
                        </span>
                      </td>
                      <td className="px-3 py-2 text-right font-mono tabular-nums">{num(int(s.records))}</td>
                      <td className="px-3 py-2 text-right font-mono whitespace-nowrap tabular-nums">{bytesText(int(s.bytes))}</td>
                      <td className="text-muted-foreground px-3 py-2 whitespace-nowrap">{fetched ? `${ageShort(now - fetched)} ago` : DASH}</td>
                      <td className="text-muted-foreground px-3 py-2 whitespace-nowrap">{changed ? dayText(changed) : DASH}</td>
                      <td className="text-muted-foreground px-3.5 py-2 text-right font-mono whitespace-nowrap tabular-nums">{s.durationMs ? `${(int(s.durationMs) / 1000).toFixed(1)} s` : DASH}</td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </Panel>
    </>
  );
}

function SourceFact({ label, value, sub, tone }: { label: string; value: ReactNode; sub: ReactNode; tone?: string }) {
  return (
    <div className="bg-card flex min-w-0 flex-col gap-1 rounded-xl border px-3.5 py-3">
      <span className="text-muted-foreground text-[11.5px] font-medium">{label}</span>
      <span className={cn("text-[19px] leading-tight font-semibold tabular-nums", tone)}>{value}</span>
      <span className="text-muted-foreground text-[11.5px] text-pretty">{sub}</span>
    </div>
  );
}

const ageShort = (d: number) => {
  const m = Math.max(0, Math.round(d / 60_000));
  return m < 60 ? `${m} min` : m < 2880 ? `${Math.round(m / 60)} h` : `${Math.round(m / 1440)} days`;
};


function UpkeepPanel({
  up,
  state,
  months,
  where,
  repo,
}: {
  up: ReturnType<typeof useUpkeep>;
  state: UpkeepState | null;
  months: Month[] | null;
  where: string;
  repo: string;
}) {
  const d = up.data;
  const lastYear = months && d ? upkeep(months, d.asOf).lastYear : null;
  const shown = d?.active.slice(0, 8) ?? [];
  const bus = busFactor(d?.active ?? []);
  return (
    <Panel title="Upkeep" description="from GetUpkeep at this commit" pad>
      {up.error ? (
        <Note>{up.error}</Note>
      ) : !d || !state ? (
        <Note>Asking the lake who still changes {where}…</Note>
      ) : (
        <div className="flex flex-col gap-3 pt-1">
          <p className="text-[12.5px] text-pretty">
            {upkeepWhy({ state, idle: d.idle, last: d.last, lastYear: lastYear ?? 0, total: 0 }, d.asOf)}
          </p>
          <dl className="grid grid-cols-2 gap-x-4 gap-y-2 text-[12px] @xl:grid-cols-3">
            <Fact k="Last change" v={d.last !== undefined ? dayText(d.last) : DASH} />
            <Fact k="Without a change" v={d.last !== undefined ? (d.idle ? monthsText(d.idle) : "Under a month") : DASH} />
            <Fact k="Commits, 12 mo" v={lastYear === null ? DASH : num(lastYear)} />
            <Fact k="People in all" v={num(d.authors)} />
            <Fact k="Bus factor" v={bus.n ? `${num(bus.n)} of ${num(d.active.length)}` : DASH} />
            <Fact k="Judged at" v={dayText(d.asOf)} />
          </dl>
          {months?.some((m) => m.commits) ? <Activity months={months} /> : null}
          {d.active.length ? (
            <div className="flex flex-col gap-1.5">
              <span className="text-muted-foreground flex items-baseline justify-between gap-2 text-[11px] font-semibold tracking-[0.06em] uppercase">
                Still changing it
                <span className="font-normal tracking-normal normal-case">share of their {num(bus.total)} commits in all</span>
              </span>
              <ul className="flex flex-col">
                {shown.map((p) => (
                  <PersonRow key={p.name} p={p} at={repo} share={p.commits / bus.total} />
                ))}
              </ul>
              {d.active.length > shown.length ? (
                <span className="text-muted-foreground text-[12px]">and {num(d.active.length - shown.length)} more</span>
              ) : null}
                  {d.active.length === 1 && d.authors > 1 ? (
                <span className="text-muted-foreground text-[12px] text-pretty">
                  One person is the only one still changing it: if they stop, so does the upkeep.
                </span>
              ) : bus.n === 1 && d.active.length > 1 ? (
                <span className="text-muted-foreground text-[12px] text-pretty">
                  {shown[0].name} has {Math.round(bus.top * 100)}% of the commits of those still changing it: the upkeep rests on one person.
                </span>
              ) : null}
            </div>
          ) : (
            <p className="text-muted-foreground text-[12px] text-pretty">
              Nobody changed {where} in the 12 months before {dayText(d.asOf)}
              {d.authors ? `; ${num(d.authors)} ${d.authors === 1 ? "person has" : "people have"} changed it in all.` : "."}
            </p>
          )}
        </div>
      )}
    </Panel>
  );
}

const Fact = ({ k, v }: { k: string; v: ReactNode }) => (
  <div className="flex min-w-0 flex-col">
    <dt className="text-muted-foreground truncate">{k}</dt>
    <dd className="font-mono text-[12.5px]">{v}</dd>
  </div>
);

/** Commits per month over the path's history (the time bar's bars), with the first and last month and the
 *  busiest month written under it. Hover a bar for its numbers. */
function Activity({ months }: { months: Month[] }) {
  const peak = months.reduce((a, m) => (m.commits > a.commits ? m : a), months[0]);
  return (
    <div className="flex flex-col gap-1">
      <span className="text-muted-foreground flex items-baseline justify-between gap-2 text-[11px] font-semibold tracking-[0.06em] uppercase">
        Commits per month
        <span className="font-normal tracking-normal normal-case">
          busiest {monthText(peak.start)}, {num(peak.commits)}
        </span>
      </span>
      <Bars months={months} height={48} />
      <span className="text-muted-foreground flex justify-between font-mono text-[11px]">
        <span>{monthText(months[0].start)}</span>
        <span>{monthText(months[months.length - 1].start)}</span>
      </span>
    </div>
  );
}

/** One person still changing the path: their share of the commits of those still changing it as a bar, the count written. */
function PersonRow({ p, at, share }: { p: Person; at: string; share: number }) {
  const pct = Math.round(share * 100);
  return (
    <li className="flex items-center gap-2 border-t py-1.5 text-[12.5px] first:border-t-0">
      <Avatar name={p.name} size={20} />
      <PersonName name={p.name} commits={p.commits} last={p.last} at={at} className="min-w-0 flex-1" />
      <span className="bg-muted hidden h-1.5 w-20 overflow-hidden rounded-full @xl:block" title={`${pct}% of the commits`}>
        <span className="bg-foreground/60 block h-full rounded-full" style={{ width: `${Math.max(share * 100, 2)}%` }} />
      </span>
      <span className="text-muted-foreground w-9 text-right font-mono text-[12px]">{pct}%</span>
      <span className="text-muted-foreground font-mono text-[12px]">{num(p.commits)}</span>
      <span className="text-muted-foreground hidden w-[92px] text-right font-mono text-[11.5px] @xl:inline">
        {p.last !== undefined ? dayText(p.last) : DASH}
      </span>
    </li>
  );
}

function FoldersPanel({
  here,
  folders,
  paths,
  per,
  reading,
}: {
  here: At;
  folders: { name: string; files: number; lines: number }[];
  paths: string[];
  per: Map<string, ReturnType<typeof upkeep> | null> | null;
  reading: boolean;
}) {
  const known = per ? paths.map((p) => per.get(p) ?? null) : [];
  const history = known.some((x) => x !== null);
  const maxIdle = Math.max(12, ...known.map((x) => x?.idle ?? 0));
  const line = per ? foldersLine(known.map((x) => x?.state ?? "unknown")) : "";
  return (
    <Panel title="Folders" description={per ? line : folders.length ? "reading each folder's history…" : undefined}>
      {reading ? (
        <Note>Walking the folders…</Note>
      ) : !folders.length ? (
        <Note>No folders here.</Note>
      ) : (
        <div className="overflow-x-auto">
          <table className={GRID.table}>
            <thead>
              <tr>
                <th className={GRID.th}>Folder</th>
                <th className={cn(GRID.th, "text-right")}>Files</th>
                <th className={cn(GRID.th, "hidden text-right @xl:table-cell")}>Lines</th>
                {history ? <th className={cn(GRID.th, "text-right")}>Last change</th> : null}
                {history ? <th className={GRID.th}>Without a change</th> : null}
              </tr>
            </thead>
            <tbody>
              {folders.map((g, i) => {
                const f = known[i] ?? null;
                return (
                  <tr key={g.name}>
                    <td className={cn(GRID.td, "max-w-[220px]")}>
                      <a
                        href={formatCode({ view: "security", repo: here.repo, ref: here.ref || "HEAD", path: paths[i] })}
                        className="flex min-w-0 items-center gap-2 hover:underline"
                      >
                        <Dot tone={f ? UPKEEP_DOT[f.state] : "idle"} className="size-[7px]" title={f ? UPKEEP_TEXT[f.state] : "no history in the lake"} />
                        <span className="truncate font-mono text-[12px]">{g.name}/</span>
                      </a>
                    </td>
                    <td className={cn(GRID.td, GRID.mono, "text-muted-foreground text-right")}>{num(g.files)}</td>
                    <td className={cn(GRID.td, GRID.mono, "hidden text-right @xl:table-cell")}>{num(g.lines)}</td>
                    {history ? (
                      <td className={cn(GRID.td, GRID.mono, "text-muted-foreground text-right")}>
                        {f?.last !== undefined ? dayText(f.last) : DASH}
                      </td>
                    ) : null}
                    {history ? (
                      <td className={cn(GRID.td, "w-[160px]")}>
                        {f ? (
                          <span className="flex items-center gap-2">
                            <span className="bg-muted h-1.5 min-w-10 flex-1 overflow-hidden rounded-full">
                              <span
                                className={cn("block h-full rounded-full", TONE_BAR[f.state])}
                                style={{ width: `${Math.max(3, Math.min(100, (f.idle / maxIdle) * 100))}%` }}
                              />
                            </span>
                            <span className="w-11 text-right font-mono text-[11.5px]">{f.idle} mo</span>
                          </span>
                        ) : (
                          <span className="text-muted-foreground">{DASH}</span>
                        )}
                      </td>
                    ) : null}
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
    </Panel>
  );
}

/** Where the code changes: each folder's commits per month as a grid of one-hue shades, folders as rows,
 *  months as columns, the year marked under each January. Hover (or focus) a cell for its count. */
function ChangeMap({ names, map, now }: { names: string[]; map: ReturnType<typeof changeMap>; now: number }) {
  const [tip, setTip] = useState<{ row: number; col: number } | null>(null);
  const first = map.starts[0];
  const last = map.starts[map.starts.length - 1];
  const upToNow = stepsBetween(last, now, "month") === 0;
  const cols = { gridTemplateColumns: `repeat(${map.starts.length}, minmax(0, 1fr))` };
  return (
    <Panel
      title="Changes by month"
      description={`${monthText(first)} – ${monthText(last)}${upToNow ? "" : ", the last 24 months with a change"}`}
    >
      <div className="grid grid-cols-[minmax(0,1fr)_2.5rem] items-center gap-x-3 gap-y-[3px] px-3.5 pt-1 pb-3 @xl:grid-cols-[minmax(0,13rem)_minmax(0,1fr)_3.5rem]" onMouseLeave={() => setTip(null)}>
        {names.map((name, i) => (
          <Fragment key={name}>
            <span className="text-muted-foreground col-span-2 truncate pt-1 font-mono text-[11.5px] @xl:col-span-1 @xl:pt-0">{name}/</span>
            <span className="grid gap-[2px]" style={cols} role="img" aria-label={`${name}/: ${commitsText(map.rows[i].reduce((a, b) => a + b, 0))}, ${monthText(first)} to ${monthText(last)}`}>
              {map.rows[i].map((n, j) => (
                <span
                  key={map.starts[j]}
                  className={cn(
                    "h-4 rounded-[2px] ring-offset-1 ring-offset-[var(--card)]",
                    HEAT[heatLevel(n, map.max)],
                    tip?.row === i && tip.col === j && "ring-foreground ring-1",
                  )}
                  onMouseEnter={() => setTip({ row: i, col: j })}
                  onClick={() => setTip({ row: i, col: j })}
                />
              ))}
            </span>
            <span className="text-right font-mono text-[11.5px]">{num(map.rows[i].reduce((a, b) => a + b, 0))}</span>
          </Fragment>
        ))}
        <span className="hidden @xl:block" />
        <span className="text-muted-foreground grid font-mono text-[10.5px]" style={cols} aria-hidden>
          {map.starts.map((m, j) => (
            <span key={m} className="overflow-visible whitespace-nowrap">
              {new Date(m).getUTCMonth() === 0 || (j === 0 && new Date(m).getUTCMonth() < 9) ? new Date(m).getUTCFullYear() : ""}
            </span>
          ))}
        </span>
        <span className="text-muted-foreground text-right text-[10.5px]">in all</span>
      </div>
      <div className="text-muted-foreground flex flex-wrap items-center gap-x-4 gap-y-1.5 border-t px-3.5 py-2 text-[11px]">
        <span className="min-w-0 flex-1 basis-full truncate font-mono @xl:basis-0" data-tip aria-live="polite">
          {tip ? (
            <>
              <span className="text-foreground">{names[tip.row]}/</span> · {monthText(map.starts[tip.col])} · {commitsText(map.rows[tip.row][tip.col])}
            </>
          ) : (
            "Hover a month to see its commits"
          )}
        </span>
        <span className="flex shrink-0 items-center gap-1.5">
          <span>none</span>
          {HEAT.map((c) => (
            <span key={c} className={cn("size-3 rounded-[2px]", c)} />
          ))}
          <span>{commitsText(map.max)} in a month</span>
        </span>
      </div>
    </Panel>
  );
}

const SHOW_FILES = 6;

function DependenciesPanel({ here, eco, cutText, where }: { here: At; eco: Ecosystem[] | null; cutText: string; where: string }) {
  return (
    <Panel title="Dependencies" description={cutText ? `manifests in ${cutText}` : "manifest files in the tree"} pad>
      {!eco ? (
        <Note>Walking the folders…</Note>
      ) : !eco.length ? (
        <Note>No dependency manifest under {where}.</Note>
      ) : (
        <div className="flex flex-col gap-3 pt-1">
          {eco.map((e) => {
            const shown = e.files.slice(0, SHOW_FILES);
            const more = e.files.length - shown.length;
            return (
              <div key={e.name} className="flex flex-col gap-1">
                <div className="flex items-baseline justify-between gap-2">
                  <span className="text-[12.5px] font-semibold">{e.name}</span>
                  <span className="text-muted-foreground text-[11.5px]">
                    {num(e.files.length)} {e.files.length === 1 ? "file" : "files"}
                    {e.aside ? ` · ${num(e.aside)} in fixtures or vendored` : ""}
                  </span>
                </div>
                <ul className="flex flex-col">
                  {shown.map((m) => (
                    <li key={m.path} className="flex items-center justify-between gap-3 border-t py-1 text-[12px] first:border-t-0">
                      <a href={blobHref(here, m.path)} className="min-w-0 truncate font-mono hover:underline">
                        {m.path}
                      </a>
                      <span className="text-muted-foreground shrink-0 font-mono text-[11.5px]">{num(m.lines)} lines</span>
                    </li>
                  ))}
                </ul>
                {more > 0 ? <span className="text-muted-foreground text-[12px]">and {num(more)} more</span> : null}
              </div>
            );
          })}
          <NotYet
            what="Packages, versions and whether each is direct"
            by="ahto's dependency reader (SecurityService.ListDependencies) parses go.mod, Cargo.lock, package-lock.json, requirements.txt and poetry.lock."
          />
        </div>
      )}
    </Panel>
  );
}
