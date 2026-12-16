// The workbench lenses that are not the code browser itself: Overview, City, Security, Query and Canvas
// (atlas/prd/0002-ahto-ui-code-browser.md, "Developer workbench", design canvas v19). Written for ahto on
// 2026-11-23. Every number is from the lake: sizes and lines from GetTree walked folder by folder
// (source.ts walkFiles), activity from GetActivity, the file count from FindFiles. What the lake does not
// hold yet (people, recent commits, dependencies, vulnerabilities, SQL) says so and names what fills it.
import { timestampMs } from "@bufbuild/protobuf/wkt";
import { cn } from "@inorbithr/ui/frame/cn";
import {
  File,
  Folder,
} from "lucide-react";
import {
  lazy,
  Suspense,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { useLoad } from "../api.ts";
import { rowsMatching } from "../debug.ts";
import { FilterBox, useTyped } from "../row-list.tsx";
import { FLAT } from "../row-window.ts";
import { panelCache } from "../overview-panels.ts";
import { mergedAuthors, type Person } from "../lake-data.ts";
import { filesUnder, usePlay } from "../playback.ts";
import { Kpi, Trend } from "../charts.tsx";
import City from "./city.tsx";
import { formatCode, monthOf, OVERVIEW_TABS, overviewTabAt, overviewTabHref, withMonth, type Lens, type OverviewTab } from "../code-route.ts";
import { bytesText, dayText, num, plural } from "../format.ts";
import {
  Avatar,
  CommitRow,
  GRID,
  HOVER_PANEL,
  Note,
  Panel,
  personTone,
  PICKED,
  PersonName,
  type PersonFacts,
  ReadFailed,
  tabClass,
  useHashQuery,
  useHoverPanel,
} from "../parts.tsx";
import {
  changesBetween,
  fileRows,
  getCommit,
  historyBetween,
  landedMs,
  listAuthors,
  unserved,
  walkCommits,
} from "../source.ts";
import {
  add,
  churn,
  commitsIn,
  deltaText,
  fillMonths,
  liveMonths,
  periodsOf,
  startOf,
  wholeMonths,
  yearRows,
  groupUnder,
  languageMix,
  monthBuckets,
  touches,
  treemap,
  under,
  type AuthorChurn,
  type Change,
  type FileChurn,
  type FileStat,
  type Group,
  type Month,
} from "../workbench-data.ts";
import { UpkeepPill, useMonths } from "./workbench.tsx";
import { Sec, NotYet, type At } from "./shell.tsx";

export default function Lenses({ lens, here }: { lens: Lens; here: At }) {
  switch (lens) {
    case "overview":
      return <Overview here={here} />;
    case "city":
      return <City here={here} />;
    case "security":
      return <Security here={here} />;
    case "query":
      return <Query here={here} />;
    case "canvas":
      return <Canvas here={here} />;
  }
}

export { num };
export const blobHref = (here: At, path: string, line = 0) =>
  formatCode({ view: "blob", repo: here.repo, ref: here.ref || "HEAD", path, lines: line > 0 ? { from: line, to: line } : undefined });
export const join = (base: string, name: string) => (base ? `${base}/${name}` : name);

/** Every file under the path with size and lines: ListFileStats, or GetTree walked while that is not served
 *  (both kept, so the lenses share one load). `cutText` says what part is shown when it is not all. */
export function useFiles(here: At) {
  const w = useLoad(
    () => fileRows(here.repo, here.commit, here.path),
    `${here.repo}\u0000${here.commit}\u0000${here.path}\u0000rows`,
  );
  // While Play runs: the frame's files under the path, all of them (the stream carries the whole tree).
  const play = usePlay();
  const played = useMemo(() => (play ? filesUnder(play, here.path) : null), [play, here.path]);
  if (played) return { files: played, cut: false, cutText: "", from: "stream" as const, error: null };
  const d = w.data;
  const cutText = !d?.cut
    ? ""
    : d.from === "stats"
      ? `the first ${num(d.files.length)} of ${num(d.total)} files`
      : "the first 400 folders";
  return {
    files: (d?.files ?? null) as FileStat[] | null,
    cut: !!d?.cut,
    cutText,
    from: d?.from,
    error: w.error,
  };
}

/** Everyone who committed to `path` from ListAuthors, merged by email and name, most commits first; merges are left
 *  out. `since` and `until` (ms) make a window; while Play runs the window ends at its frame's month. `people` is
 *  null while this window loads (`last` is the window before it, to show meanwhile) and when the lake does not serve
 *  ListAuthors (`none`). Names only are ever shown: a Person's email is for merging. */
export function usePeople(here: At, path: string, since?: number, until?: number, off = false) {
  const end = usePlay()?.end;
  const cap = end === undefined ? undefined : add(startOf(end - 1, "month"), "month", 1);
  const to = cap === undefined ? until : until === undefined ? cap : Math.min(until, cap);
  const key = off ? "" : `${here.repo}\u0000${here.commit}\u0000${path}\u0000${since ?? ""}\u0000${to ?? ""}\u0000people`;
  const r = useLoad(
    async () =>
      off
        ? { key, people: null }
        : listAuthors(here.repo, here.commit, path, since, to).then(
            (a) => ({ key, people: mergedAuthors(a) as Person[] | null }),
            (e) => (unserved(e) ? { key, people: null } : Promise.reject(e)),
          ),
    key,
  );
  const fresh = !off && r.data?.key === key;
  return {
    people: fresh ? r.data!.people : null,
    last: off ? null : (r.data?.people ?? null),
    none: fresh && r.data!.people === null,
    error: off ? null : r.error,
    reload: r.reload,
  };
}

export const SPLIT = "grid gap-3.5 lg:grid-cols-[minmax(0,1.35fr)_minmax(0,1fr)]";
export const COLUMN = "flex min-w-0 flex-col gap-3.5";

/** A lens's page: the breadcrumb bar (repo / path / lens, a badge, quiet facts on the right) over the body,
 *  as on the design canvas. `fill` lets the body take the height left (City, Canvas); otherwise the lens
 *  scrolls in the centre pane under its sticky header (the workbench's main does not scroll for a lens). */
export function Frame({
  here,
  lens,
  badge,
  meta,
  fill,
  tabs,
  children,
}: {
  here: At;
  lens: string;
  badge?: ReactNode;
  meta?: ReactNode;
  fill?: boolean;
  /** A row of tabs under the breadcrumb bar, sticky with it (Security, chunk 50). */
  tabs?: ReactNode;
  children: ReactNode;
}) {
  const parts = here.path ? here.path.split("/") : [];
  return (
    <div className={cn("flex h-full flex-col", !fill && "overflow-auto")}>
      <div className="bg-background top-0 z-10 shrink-0 sm:sticky">
      <div className="flex min-h-10 flex-wrap items-center gap-x-2.5 gap-y-1 border-b px-5 py-2.5 text-[12.5px]">
        <a
          className="hit text-muted-foreground hover:text-foreground"
          data-crumb-root
          title={`The whole of ${here.repo}`}
          href={formatCode({ view: LENS_VIEW[lens] ?? "overview", repo: here.repo, ref: here.ref || "HEAD", path: "" })}
        >
          {here.repo}
        </a>
        {parts.map((p, i) => (
          <span key={i} className="text-muted-foreground contents">
            <span>/</span>
            <a
              className="hit hover:text-foreground"
              href={formatCode({
                view: LENS_VIEW[lens] ?? "overview",
                repo: here.repo,
                ref: here.ref || "HEAD",
                path: parts.slice(0, i + 1).join("/"),
              })}
            >
              {p}
            </a>
          </span>
        ))}
        <span className="text-muted-foreground">/</span>
        <span>{lens}</span>
        {badge}
        {meta ? (
          <span className="text-muted-foreground min-w-0 truncate max-sm:basis-full max-sm:text-[11.5px] sm:ml-auto">
            {meta}
          </span>
        ) : null}
      </div>
      {tabs}
      </div>
      <div
        className={cn(
          "flex flex-col gap-3.5 px-5 py-4",
          fill && "min-h-0 flex-1",
        )}
      >
        {children}
      </div>
    </div>
  );
}

const LENS_VIEW: Record<string, Lens> = {
  Overview: "overview",
  City: "city",
  Security: "security",
  Query: "query",
  Canvas: "canvas",
};

/** Months as the design canvas says them: "Sep 2025". */
const monthText = (ms: number) =>
  new Date(ms).toLocaleDateString("en", {
    month: "short",
    year: "numeric",
    timeZone: "UTC",
  });

// ── Overview ────────────────────────────────────────────────────────────────
// The design canvas's Main screen (d-Main): tabs and year chips, five numbers, when the work happened, the
// areas, the hot spots; the inspector beside it holds Lately and People (OverviewSide). Changes, people and
// hot spots come from the newest 400 commits with their files, one StreamHistory asking for paths (useChanges;
// the GetCommit walk on a lake without it); the months from GetActivity.


const yearOf = (ms: number) => new Date(ms).getUTCFullYear();
const timestampMsOr = (t: Parameters<typeof timestampMs>[0] | undefined) => (t ? timestampMs(t) : 0);

/** A GetCommit answer as the Overview counts it. */
const changeOf = (c: Awaited<ReturnType<typeof getCommit>>): Change => ({
  commit: c.commit,
  author: c.author?.name || "unknown", // names only: an author's email is never shown on the site
  time: timestampMsOr(c.committer?.time ?? c.author?.time), // when it landed, as History dates it
  subject: c.message.split("\n")[0],
  paths: c.changes.map((x) => x.path),
});

/** The newest WALK commits from HEAD as the Overview counts them, each with its files: one StreamHistory asking for
 *  paths, kept, shared by page and inspector; on a lake that cannot say the paths, the GetCommit walk. */
const WALK = 400;
export function useChanges(here: At) {
  const w = useLoad(
    async () =>
      (await changesBetween(here.repo, here.commit, "", 0, Infinity, WALK)) ??
      walkCommits(here.repo, here.commit, WALK).then(({ commits, cut }) => ({ cut, changes: commits.map(changeOf) })),
    `${here.repo}\u0000${here.commit}\u0000walk`,
  );
  // While Play runs, the commits up to the end of its frame.
  const end = usePlay()?.end;
  const all = w.data?.changes;
  const changes = useMemo(() => (all && end !== undefined ? all.filter((c) => c.time < end) : all), [all, end]);
  return { changes: changes ?? null, cut: !!w.data?.cut, error: w.error };
}

/** Changed files are read for at most this many of a month's commits; the rest list without a file count. */
const MONTH_FILES = 300;

/** Every commit of `here.path` in the month that starts at `month` (UTC), newest first, with its files: one
 *  StreamHistory for the month asking for paths (so a month older than the 400-commit walk lists too). On a lake
 *  that cannot say the paths, the month's history and the files from GetCommit for its first MONTH_FILES commits
 *  (kept, so the walk's are free). Null while reading or with no month; `read` counts the history read. */
function useMonthChanges(here: At, month: number | null) {
  const [read, setRead] = useState(0);
  const key = month === null ? "" : `${here.repo}\u0000${here.commit}\u0000${here.path}\u0000${month}`;
  const r = useLoad(async (signal) => {
    if (month === null) return { key, rows: [] as Change[] };
    setRead(0);
    const d = new Date(month);
    const end = Date.UTC(d.getUTCFullYear(), d.getUTCMonth() + 1, 1);
    const heard = (n: number) => !signal.aborted && setRead(n);
    const pathed = await changesBetween(here.repo, here.commit, here.path, month, end, Infinity, heard);
    if (pathed) return { key, rows: pathed.changes };
    const list = await historyBetween(here.repo, here.commit, here.path, month, end, heard);
    const rows: Change[] = list.map((c) => ({
      commit: c.commit,
      author: c.author || "unknown",
      time: landedMs(c),
      subject: c.subject,
      paths: [],
    }));
    for (let i = 0; i < Math.min(rows.length, MONTH_FILES) && !signal.aborted; i += 8) {
      const got = await Promise.all(rows.slice(i, Math.min(i + 8, MONTH_FILES)).map((c) => getCommit(here.repo, c.commit).catch(() => null)));
      got.forEach((g, j) => g && (rows[i + j] = changeOf(g)));
    }
    return { key, rows };
  }, key);
  const fresh = r.data?.key === key && month !== null;
  return { rows: fresh ? r.data!.rows : null, read, error: month === null ? null : r.error };
}

/** How many of the newest years the Overview's header shows as chips; every earlier year is in the picker
 *  after them (owner, 2026-11-27: "repositories can have more date"). */
const YEAR_CHIPS = 5;

function Overview({ here }: { here: At }) {
  const play = usePlay();
  // The tab is in the address (`?tab=`): a link, a reload and Back and Forward land on it.
  const { hash: addr, set: setQuery } = useHashQuery();
  const tab: OverviewTab = overviewTabAt(addr);
  const setTab = (t: OverviewTab) => {
    if (t !== tab) location.hash = overviewTabHref(location.hash, t);
  };
  /** A picked month lists its commits on Activity, without a new history entry. */
  const toActivity = () => {
    if (overviewTabAt(location.hash) === "Overview") setQuery({ tab: "activity" });
  };
  const [year, setYear] = useState<number | null>(() => {
    const m = monthOf(location.hash);
    return m === null ? null : yearOf(m);
  });
  // A picked month (?month=YYYY-MM) lists its commits; the grid, the time bar and Back set it.
  const [month, setMonthState] = useState<number | null>(() => monthOf(location.hash));
  useEffect(() => {
    const read = () => {
      const m = monthOf(location.hash);
      setMonthState(m);
      if (m !== null) {
        setYear(yearOf(m));
        toActivity();
      }
    };
    read();
    addEventListener("hashchange", read);
    return () => removeEventListener("hashchange", read);
  }, []);
  /** Picks `m` (null for none) and keeps it in the address without a new history entry. */
  const setMonth = (m: number | null) => {
    setMonthState(m);
    history.replaceState(history.state, "", withMonth(location.hash, m));
  };
  const pickMonth = (m: number) => {
    if (m === month) return setMonth(null);
    setMonth(m);
    setYear(yearOf(m));
    toActivity();
  };
  const pickYear = (y: number | null) => {
    setYear(y);
    if (month !== null) setMonth(null);
  };
  const picked = useMonthChanges(here, month);
  const { months: lakeMonths, now, asOf, error: aerr } = useMonths(here, here.path);
  const { files, cutText, error } = useFiles(here);
  const { changes, cut, error: werr } = useChanges(here);
  // The lake's months for the repository; under a folder GetActivity answers empty, so the walk's.
  const months = useMemo(
    () => (lakeMonths?.length || !changes ? lakeMonths : fillMonths(monthBuckets(changes, here.path), now)),
    [lakeMonths, changes, here.path, now],
  );
  const scoped = useMemo(
    () => (month !== null ? picked.rows : (changes?.filter((c) => year === null || yearOf(c.time) === year) ?? null)),
    [changes, year, month, picked.rows],
  );
  const ch = useMemo(() => (scoped ? churn(scoped, here.path) : null), [scoped, here.path]);
  const groups = useMemo(() => (files ? groupUnder(files, here.path) : []), [files, here.path]);
  const langs = useMemo(() => (files ? languageMix(files) : []), [files]);
  const atHead = useMemo(() => (files ? new Set(files.map((f) => f.path)) : null), [files]);
  const hot = useMemo(() => (ch ? ch.files.filter((f) => !atHead || atHead.has(f.path)) : null), [ch, atHead]);
  const years = useMemo(
    () => [...new Set((months ?? []).filter((m) => m.commits).map((m) => yearOf(m.start)))].sort((a, b) => b - a),
    [months],
  );

  // Worked out when the data changes, not on every render: a tab click renders the Overview again with the same data.
  const [lines, size] = useMemo(() => (files ? [files.reduce((n, f) => n + f.lines, 0), files.reduce((n, f) => n + f.size, 0)] : [0, 0]), [files]);
  const inScope = useMemo(
    () => (months ?? []).filter((m) => (month !== null ? m.start === month : year === null || yearOf(m.start) === year)),
    [months, month, year],
  );
  const total = useMemo(() => inScope.reduce((n, m) => n + m.commits, 0), [inScope]);
  const mine = useMemo(() => changes?.filter((c) => touches(c, here.path)) ?? [], [changes, here.path]);
  const first = !cut && mine.length ? mine[mine.length - 1].time : inScope.find((m) => m.commits)?.start;
  // A month's commits come from the path's own history, so each touches it even before its files are read.
  const mineScoped = useMemo(
    () => (month !== null ? scoped : (scoped?.filter((c) => touches(c, here.path)) ?? null)),
    [month, scoped, here.path],
  );
  const last = mineScoped?.[0];
  const folders = useMemo(() => groups.filter((g) => g.folder).length, [groups]);
  const dash = "…";
  // GetCommit answers changes: [] until the lake has diffed the history; then no file has a change count.
  const undiffed = !!changes?.length && changes.every((c) => !c.paths.length);

  // People over the whole scope from ListAuthors (merges left out), not the 400-commit walk; the walk's only on a
  // lake that does not serve it. The two windows the numbers compare come from periodsOf: whole months only.
  const win: [number | undefined, number | undefined] =
    month !== null ? [month, add(month, "month", 1)] : year !== null ? [Date.UTC(year, 0, 1), Date.UTC(year + 1, 0, 1)] : [undefined, undefined];
  const ppl = usePeople(here, here.path, ...win);
  const periods = play ? null : periodsOf(year, month, now);
  const pCur = usePeople(here, here.path, periods?.cur[0], periods?.cur[1], !periods);
  const pPrev = usePeople(here, here.path, periods?.prev[0], periods?.prev[1], !periods);
  const shownPeople = ppl.people ?? ppl.last;
  const peopleN = ppl.none ? ch?.authors.length : shownPeople?.length;
  const changeDelta = periods && months ? deltaText(commitsIn(months, ...periods.cur), commitsIn(months, ...periods.prev)) : "";
  const peopleDelta = periods && pCur.people && pPrev.people ? deltaText(pCur.people.length, pPrev.people.length) : "";
  const scopeText = month !== null ? `in ${monthText(month)}` : year !== null ? `in ${year}` : first !== undefined ? "all time" : undefined;

  // The trend charts: all time from the first month that is not a stray (liveMonths), a year its twelve months.
  const live = useMemo(() => (months ? liveMonths(months) : null), [months]);
  const shown = useMemo(() => {
    if (!months || !live) return null;
    const y = month !== null ? yearOf(month) : year;
    return y === null ? live.months : months.filter((m) => yearOf(m.start) === y);
  }, [months, live, year, month]);
  // Whole months as of now or Play's frame, like periodsOf's numbers (wholeMonths).
  const plot = useMemo(() => (shown ? wholeMonths(shown, asOf) : null), [shown, asOf]);
  const spark = (pick: (m: Month) => number) =>
    plot && plot.months.length > 1 ? (
      <Trend bare height={36} what="" partial={plot.partial} points={plot.months.slice(-24).map((m) => ({ start: m.start, value: pick(m) }))} />
    ) : undefined;
  // The actions the tab panels call, stable across renders so a panel's element can be kept (see `panels` below).
  const act = useRef({ pickMonth, pickYear, setTab });
  useEffect(() => {
    act.current = { pickMonth, pickYear, setTab };
  });
  const onMonth = useCallback((m: number) => act.current.pickMonth(m), []);
  const onYear = useCallback((y: number | null) => act.current.pickYear(y), []);
  const onAll = useCallback(() => act.current.setTab("Hot spots"), []);
  const trends = useMemo(
    () =>
    shown && plot && plot.months.length > 1 ? (
      <>
        <div className="grid gap-3.5 @3xl:grid-cols-2">
          <Panel title="Changes per month" description={`${plural(shown.reduce((n, m) => n + m.commits, 0), "commit")} · click a month`} pad>
            <Trend
              what="Changes"
              partial={plot.partial}
              points={plot.months.map((m) => ({ start: m.start, value: m.commits }))}
              picked={month}
              onPick={onMonth}
            />
          </Panel>
          <Panel title="People per month" description="merges left out" pad>
            <Trend
              what="People"
              color="var(--tone-violet)"
              partial={plot.partial}
              points={plot.months.map((m) => ({ start: m.start, value: m.authors }))}
              picked={month}
              onPick={onMonth}
            />
          </Panel>
        </div>
        {year === null && month === null && live?.before ? (
          <p className="text-muted-foreground -mt-1.5 text-[12px] text-pretty">
            The charts start in {monthLong(live.months[0].start)}. {plural(live.before.commits, "earlier commit")}, dated {yearOf(live.before.from)}
            {yearOf(live.before.to) !== yearOf(live.before.from) ? ` to ${yearOf(live.before.to)}` : ""} and followed by a gap of over a year, are
            counted in the numbers above.
          </p>
        ) : null}
      </>
    ) : null,
    [shown, plot, month, year, live, onMonth],
  );

  // Each tab's subtree is an element built from its own data only (never from `tab`): a click re-renders the Overview
  // and mounts the tab shown, and the elements kept for the others are not built again. Keeping the tabs mounted
  // (React's Activity) was measured too: it made a revisit cheaper but drew five times the DOM and held 5 MB more
  // heap, so a tab not shown is unmounted, as before (study 0073, PR 12).
  const [panel] = useState(panelCache);
  const panels = {
    Overview: () =>
      panel(
        "Overview",
        () => (
          <>
            <Areas here={here} groups={groups} files={hot} />
            <HotSpots here={here} rows={hot} limit={6} all={files?.length} onAll={onAll} empty={undiffed ? UNDIFFED : undefined} />
          </>
        ),
        [here.repo, here.ref, here.path, here.commit, groups, hot, files?.length, onAll, undiffed],
      ),
    Activity: () =>
      panel(
        "Activity",
        () => (
          <div className="grid gap-3.5">
            <WorkHeat months={months} year={year} month={month} onMonth={onMonth} onYear={onYear} />
            <CommitList here={here} rows={mineScoped} month={month} counted={month !== null ? inScope[0]?.commits : undefined} reading={picked.read} />
          </div>
        ),
        [here.repo, here.ref, here.path, here.commit, months, year, month, onMonth, onYear, mineScoped, inScope, picked.read],
      ),
    "Hot spots": () =>
      panel(
        "Hot spots",
        () => (
          <>
            <HotSpots here={here} rows={hot} limit={40} all={files?.length} empty={undiffed ? UNDIFFED : undefined} />
            <div className={SPLIT}>
              <Panel title="Where the code is" description={`folders and files here · by lines${cutText ? ` · ${cutText}` : ""}`}>
                {files ? <GroupTable here={here} groups={groups.slice(0, 14)} total={lines} /> : <Note>Walking the folders…</Note>}
              </Panel>
              <Panel title="Languages" description="by lines" pad>
                {langs.length ? <LangMix langs={langs} total={lines} /> : <Note>{files ? "No files." : "…"}</Note>}
              </Panel>
            </div>
          </>
        ),
        [here.repo, here.ref, here.path, here.commit, hot, files, undiffed, cutText, groups, lines, langs],
      ),
    People: () =>
      panel(
        "People",
        () => <PeopleTable at={here.repo} people={ppl.people} none={ppl.none} scope={scopeText} walk={ch?.authors ?? null} />,
        [here.repo, ppl.people, ppl.none, scopeText, ch],
      ),
    Security: () =>
      panel(
        "Security",
        () => (
          <Suspense fallback={<Note>Loading…</Note>}>
            <SecuritySummary here={here} now={now} />
          </Suspense>
        ),
        [here.repo, here.ref, here.path, here.commit, now],
      ),
  };
  return (
    <div className="flex h-full flex-col overflow-auto">
      <div className="bg-background top-0 z-10 flex shrink-0 flex-wrap items-end gap-1 border-b px-4 sm:sticky">
        {OVERVIEW_TABS.map((t) => (
          <button
            key={t}
            type="button"
            aria-pressed={t === tab}
            onClick={() => setTab(t)}
            className={tabClass(t === tab)}
          >
            {t}
          </button>
        ))}
        {here.path ? <span className="text-muted-foreground mb-2.5 ml-2 truncate font-mono text-[12px]">{here.path}/</span> : null}
        {lakeMonths?.length ? <span className="mb-2 ml-2"><UpkeepPill months={lakeMonths} now={asOf} /></span> : null}
        <div className="mb-1.5 ml-auto flex flex-wrap items-center justify-end gap-1.5">
          {[null, ...years.slice(0, years.length > YEAR_CHIPS + 1 ? YEAR_CHIPS : undefined)].map((y) => (
            <button
              key={y ?? "all"}
              type="button"
              onClick={() => pickYear(y)}
              className={cn(
                "rounded-md border px-2.5 py-1 text-[12px] tabular-nums",
                y === year && month === null ? PICKED : "text-muted-foreground hover:text-foreground",
              )}
            >
              {y ?? "All time"}
            </button>
          ))}
          {years.length > YEAR_CHIPS + 1 ? (
            // Every other year of the history, newest first, in one picker so the header keeps one line.
            <select
              aria-label="Earlier years"
              value={year !== null && years.indexOf(year) >= YEAR_CHIPS ? String(year) : ""}
              onChange={(e) => pickYear(e.target.value ? Number(e.target.value) : null)}
              className={cn(
                "bg-background rounded-md border px-1.5 py-1 text-[12px] tabular-nums",
                year !== null && month === null && years.indexOf(year) >= YEAR_CHIPS ? PICKED : "text-muted-foreground hover:text-foreground",
              )}
            >
              <option value="">Earlier…</option>
              {years.slice(YEAR_CHIPS).map((y) => (
                <option key={y} value={y}>
                  {y}
                </option>
              ))}
            </select>
          ) : null}
          {month !== null ? (
            <button
              type="button"
              onClick={() => setMonth(null)}
              aria-label={`Clear ${monthText(month)}`}
              className={cn(PICKED, "flex items-center gap-1 rounded-md border px-2.5 py-1 text-[12px] tabular-nums")}
            >
              {monthText(month)} <span aria-hidden>×</span>
            </button>
          ) : null}
        </div>
      </div>

      <div className="@container flex flex-col gap-3.5 px-5 py-4">
        {/* Sized by the pane, not the window: two wide tiles over three, or one row of five when there is room. */}
        <div className="grid grid-cols-2 gap-3 @lg:grid-cols-6 @5xl:grid-cols-5">
          <Kpi
            className={WIDE}
            label="Changes"
            value={months ? num(total) : dash}
            sub={<KpiSub scope={scopeText} delta={changeDelta} label={periods?.label} />}
            chart={spark((m) => m.commits)}
          />
          <Kpi
            className={WIDE}
            label="People"
            value={peopleN !== undefined ? <span className={cn(!ppl.people && !ppl.none && "opacity-50")}>{num(peopleN)}</span> : dash}
            sub={
              <KpiSub
                scope={ppl.none ? "in the newest 400 commits" : `${scopeText ? `${scopeText} · ` : ""}merges left out`}
                delta={peopleDelta}
                label={periods?.label}
              />
            }
            chart={spark((m) => m.authors)}
          />
          <Kpi
            className={NARROW}
            label="Files"
            value={files ? num(files.length) : dash}
            sub={files ? (folders ? `in ${num(folders)} folders` : "in this folder") : undefined}
          />
          <Kpi className={NARROW} label="Size" value={files ? bytesText(size) : dash} sub={`at ${(play?.commit ?? here.commit).slice(0, 7)}`} />
          <Kpi
            className={cn(NARROW, "col-span-2")}
            label="Last change"
            value={last ? new Date(last.time).toLocaleDateString("en", { month: "short", day: "numeric", timeZone: "UTC" }) : scoped ? "—" : dash}
            sub={last ? `${yearOf(last.time)} · ${last.author}` : undefined}
          />
        </div>
        {error || aerr || werr || picked.error || ppl.error ? <Note>{error ?? aerr ?? werr ?? picked.error ?? ppl.error}</Note> : null}
        {cut && month === null && (tab === "Overview" || tab === "Hot spots") ? <Note>Hot spots and Lately count the newest 400 commits.</Note> : null}

        {tab === "Overview" || tab === "Activity" ? trends : null}
        {panels[tab]()}
      </div>
    </div>
  );
}

const UNDIFFED = "The lake has not diffed these commits yet, so no file has a change count. The crawl's diff step fills it.";

const SecuritySummary = lazy(() => import("./security.tsx").then((m) => ({ default: m.SecuritySummary })));

/** A KPI's quiet lines: what it counts, then how it moved against the period before (neutral ink: a rise in
 *  changes is neither good nor bad). */
// The Overview's KPI tiles on a six-column grid: Changes and People take half a row, the other three a third.
const WIDE = "@lg:col-span-3 @5xl:col-span-1";
const NARROW = "@lg:col-span-2 @5xl:col-span-1";

function KpiSub({ scope, delta, label }: { scope?: string; delta: string; label?: string }) {
  return (
    <>
      {scope ? <span className="block">{scope}</span> : null}
      {delta && label ? (
        <span className="block">
          <span className="text-foreground font-medium tabular-nums">{delta}</span> · {label}
        </span>
      ) : null}
    </>
  );
}

const MONTH_INITIALS = ["J", "F", "M", "A", "M", "J", "J", "A", "S", "O", "N", "D"];

const monthLong = (ms: number) => new Date(ms).toLocaleDateString("en", { month: "long", year: "numeric", timeZone: "UTC" });

/** Commits per month as a years × months grid, the design's "When the work happened". A month shows its
 *  numbers on hover or focus and lists its commits on a click (`onMonth`); a year label picks the year. */
function WorkHeat({
  months,
  year,
  month,
  onMonth,
  onYear,
}: {
  months: Month[] | null;
  year: number | null;
  month: number | null;
  onMonth: (m: number) => void;
  onYear: (y: number | null) => void;
}) {
  const [hovered, setHovered] = useState<Month | null>(null);
  const { open, box, show, close, enter, leave, style } = useHoverPanel(248, 140);
  if (!months) return <Panel title="When the work happened" description="changes per month" pad><Note>Reading the activity…</Note></Panel>;
  const by = new Map(months.map((m) => [m.start, m]));
  const rows = yearRows(months);
  const max = Math.max(1, ...months.map((m) => m.commits));
  const busiest = months.reduce<Month | null>((b, m) => (!b || m.commits > b.commits ? m : b), null);
  const chosen = month === null ? null : (by.get(month) ?? { start: month, commits: 0, authors: 0 });
  const level = (n: number) => (n ? 22 + Math.round((n / max) * 70) : 0);
  const numbers = (m: Month) => `${plural(m.commits, "change")}${m.authors ? ` by ${plural(m.authors, "person", "people")}` : ""}`;
  return (
    <Panel title="When the work happened" description="per month · click one" pad>
      {rows.length ? (
        <div className="space-y-3">
          <div ref={box} className="grid grid-cols-[36px_repeat(12,minmax(0,1fr))] gap-[3px] font-mono text-[10.5px]">
            <span />
            {MONTH_INITIALS.map((m, i) => (
              <span key={i} className="text-muted-foreground text-center">{m}</span>
            ))}
            {rows.map((r) =>
              "from" in r ? (
                <div
                  key={`gap-${r.from}`}
                  data-year-gap={`${r.from}-${r.to}`}
                  className={cn("text-muted-foreground col-span-full flex items-center gap-2 py-0.5 leading-[15px]", year !== null && "opacity-35")}
                >
                  <span className="shrink-0">{r.from}–{r.to}</span>
                  <span className="border-border h-0 flex-1 border-t border-dashed" />
                  <span className="shrink-0 font-sans text-[11px]">no changes in {r.to - r.from + 1} years</span>
                </div>
              ) : (
                  <div key={r.year} className={cn("contents", year !== null && r.year !== year && "[&>*]:opacity-35")}>
                    <button
                      type="button"
                      onClick={() => onYear(r.year === year && month === null ? null : r.year)}
                      className={cn("text-left leading-[15px] hover:underline", r.year === year ? "text-foreground font-semibold" : "text-muted-foreground hover:text-foreground")}
                      aria-pressed={r.year === year}
                      aria-label={r.year === year && month === null ? `Show all time` : `Show ${r.year}`}
                    >
                      {r.year}
                    </button>
                    {MONTH_INITIALS.map((_, i) => {
                      const start = Date.UTC(r.year, i, 1);
                      const m = by.get(start) ?? { start, commits: 0, authors: 0 };
                      const on = month === start;
                      return (
                        <button
                          key={i}
                          type="button"
                          data-month={new Date(start).toISOString().slice(0, 7)}
                          aria-pressed={on}
                          aria-label={`${monthLong(start)}: ${numbers(m)}${on ? ", picked" : ""}`}
                          onClick={() => {
                            close();
                            onMonth(start);
                          }}
                          onPointerEnter={(e) => {
                            setHovered(m);
                            enter(e, e.currentTarget);
                          }}
                          onPointerLeave={leave}
                          onFocus={(e) => {
                            setHovered(m);
                            if (e.currentTarget.matches(":focus-visible")) show("hover", e.currentTarget);
                          }}
                          onBlur={close}
                          className={cn(
                            "h-[15px] cursor-pointer rounded-[3px] outline-offset-1 transition-[filter] hover:brightness-125 focus-visible:outline-2 focus-visible:outline-[var(--brand-amber)]",
                            !m.commits && "bg-muted/60 hover:bg-muted",
                            on && "outline-foreground outline-2",
                          )}
                          style={m.commits ? { background: `color-mix(in oklab, var(--tone-blue) ${level(m.commits)}%, transparent)` } : undefined}
                        />
                      );
                    })}
                  </div>
              ),
            )}
          </div>
          {open && style && hovered ? (
            <div role="tooltip" style={style} className={cn(HOVER_PANEL, "pointer-events-none")}>
              <p className="text-[13px] font-medium">{monthLong(hovered.start)}</p>
              <p className="text-muted-foreground mt-0.5 text-[12.5px]">{numbers(hovered)}</p>
              <p className="text-muted-foreground mt-1.5 text-[11.5px]">
                {month === hovered.start ? "Picked · click to clear" : hovered.commits ? "Click to list its commits" : "Nothing changed this month"}
              </p>
            </div>
          ) : null}
          <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5 text-[12.5px]">
            {chosen ? (
              <span className="min-w-0 flex-1">
                <b>{monthLong(chosen.start)}:</b> {numbers(chosen)}.{" "}
                <button type="button" onClick={() => onMonth(chosen.start)} className="text-muted-foreground hover:text-foreground underline underline-offset-2">
                  Clear
                </button>
              </span>
            ) : busiest?.commits ? (
              <button
                type="button"
                onClick={() => onMonth(busiest.start)}
                className="min-w-0 flex-1 text-left hover:underline"
                title="List the busiest month's commits"
              >
                Busiest: {monthLong(busiest.start)}, <b>{plural(busiest.commits, "change")}</b>
              </button>
            ) : (
              <span className="flex-1" />
            )}
            <span className="text-muted-foreground flex items-center gap-1 text-[11.5px]">
              less
              {[0, 30, 55, 92].map((p) => (
                <span key={p} className={cn("size-2.5 rounded-[2px]", !p && "bg-muted/60")} style={p ? { background: `color-mix(in oklab, var(--tone-blue) ${p}%, transparent)` } : undefined} />
              ))}
              more
            </span>
          </div>
        </div>
      ) : (
        <Note>No commits for this path in the lake.</Note>
      )}
    </Panel>
  );
}

/** The folders here as a treemap: size is the files in it, colour how recently it changed. */
function Areas({ here, groups, files }: { here: At; groups: Group[]; files: FileChurn[] | null }) {
  const W = 140;
  const H = 100;
  const shown = groups.filter((g) => g.folder).length > 1 ? groups.filter((g) => g.folder) : groups;
  const lastOf = (g: Group) => {
    const at = join(here.path, g.name);
    return files?.reduce((t, f) => (under(f.path, at) ? Math.max(t, f.last) : t), 0) ?? 0;
  };
  const lasts = shown.map(lastOf).filter(Boolean);
  const lo = Math.min(...lasts);
  const hi = Math.max(...lasts);
  const tiles = treemap(shown.map((g) => ({ value: g.files, item: g })), { w: W, h: H });
  return (
    <Panel title="Areas" description="size = files · colour = last change" pad>
      {tiles.length ? (
        <div className="relative h-[268px]">
          {tiles.map((t) => {
            const g = t.item;
            const last = lastOf(g);
            const fresh = last && hi > lo ? (last - lo) / (hi - lo) : last ? 1 : 0;
            const small = t.w < 22 || t.h < 26;
            const tiny = t.w < 12 || t.h < 12;
            return (
              <a
                key={g.name}
                href={g.folder ? formatCode({ view: "overview", repo: here.repo, ref: here.ref || "HEAD", path: join(here.path, g.name) }) : blobHref(here, join(here.path, g.name))}
                className="absolute p-[2px]"
                style={{ left: `${(t.x / W) * 100}%`, top: `${(t.y / H) * 100}%`, width: `${(t.w / W) * 100}%`, height: `${(t.h / H) * 100}%` }}
                title={`${g.name}: ${num(g.files)} files${last ? ` · last change ${dayText(last)}` : ""}`}
              >
                <span
                  className="flex h-full flex-col justify-between overflow-hidden rounded-[5px] p-2 text-[12px] hover:outline hover:outline-[var(--tone-blue)]"
                  style={{ background: `color-mix(in oklab, var(--tone-blue) ${last ? 14 + Math.round(fresh * 38) : 6}%, var(--card))` }}
                >
                  {tiny ? null : <b className="truncate leading-tight font-semibold">{g.name}</b>}
                  {small ? null : (
                    <span className="text-muted-foreground text-[11.5px] leading-tight">
                      {num(g.files)} files{last ? ` · ${monthText(last)}` : ""}
                    </span>
                  )}
                </span>
              </a>
            );
          })}
        </div>
      ) : (
        <Note>{groups.length ? "No folders here." : "Walking the folders…"}</Note>
      )}
    </Panel>
  );
}

/** The files that change most: changes, last change, who knows it best (most changes to it). */
function HotSpots({ here, rows, limit, all, onAll, empty }: { here: At; rows: FileChurn[] | null; limit: number; all?: number; onAll?: () => void; empty?: string }) {
  const top = rows?.slice(0, limit) ?? [];
  const max = Math.max(1, ...top.map((f) => f.changes));
  return (
    <Panel
      title="Hot spots: the files that change most"
      description={
        onAll && all ? (
          <button type="button" onClick={onAll} className="hover:text-foreground">
            All {num(all)} files
          </button>
        ) : undefined
      }
    >
      {!rows ? (
        <div className="px-3.5 pb-3"><Note>Reading the commits…</Note></div>
      ) : !top.length ? (
        <div className="px-3.5 pb-3"><Note>{empty ?? "No changes here in this time."}</Note></div>
      ) : (
        <table className={cn(GRID.table, "table-fixed")}>
          <thead>
            <tr>
              <th className={GRID.th}>File</th>
              <th className={cn(GRID.th, "w-[34%]")}>Changes</th>
              {/* A narrow pane keeps the file and its count: who knows it next, then when. */}
              <th className={cn(GRID.th, "hidden w-[120px] @xl:table-cell")}>Last change</th>
              <th className={cn(GRID.th, "hidden w-[190px] @md:table-cell")}>Knows it best</th>
            </tr>
          </thead>
          <tbody>
            {top.map((f) => {
              const cutAt = f.path.lastIndexOf("/") + 1;
              return (
                <tr key={f.path}>
                  <td className={cn(GRID.td, GRID.mono, "truncate")}>
                    <a href={blobHref(here, f.path)} className="hit-lg hover:underline" title={f.path}>
                      <span className="text-muted-foreground">{f.path.slice(0, cutAt)}</span>
                      {f.path.slice(cutAt)}
                    </a>
                  </td>
                  <td className={GRID.td}>
                    <div className="flex items-center gap-3">
                      <div className="bg-muted h-1.5 flex-1 overflow-hidden rounded-full">
                        <div className="h-full rounded-full bg-[var(--tone-blue)]" style={{ width: `${(f.changes / max) * 100}%` }} />
                      </div>
                      <span className="w-7 text-right font-mono text-[12px] tabular-nums">{f.changes}</span>
                    </div>
                  </td>
                  <td className={cn(GRID.td, "text-muted-foreground hidden @xl:table-cell")}>{dayText(f.last)}</td>
                  <td className={cn(GRID.td, "hidden @md:table-cell")}>
                    <span className="flex min-w-0 items-center gap-2">
                      <Avatar name={f.owner} />
                      <PersonName name={f.owner} at={here.repo} className="min-w-0" />
                    </span>
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table>
      )}
    </Panel>
  );
}

/** The commits in the chosen time, newest first: the Activity tab's list beside the grid. */
function CommitList({
  here,
  rows,
  month = null,
  counted,
  reading = 0,
}: {
  here: At;
  rows: Change[] | null;
  /** The picked month: the rows are its commits, read from the path's history. */
  month?: number | null;
  /** The month's change count in the activity, to say when the history lists a different number. */
  counted?: number;
  reading?: number;
}) {
  const when = month === null ? "" : ` in ${monthLong(month)}`;
  return (
    <Panel title="Changes" description={rows ? `${plural(rows.length, "commit")}${when}, newest first` : undefined}>
      {!rows ? (
        <div className="px-3.5 pb-3">
          <Note>{month === null ? "Reading the commits…" : `Reading ${monthLong(month)}'s commits…${reading ? ` ${num(reading)} read back from HEAD` : ""}`}</Note>
        </div>
      ) : (
        <>
          {month !== null && counted !== undefined && counted !== rows.length ? (
            <div className="px-3.5 pb-2.5">
              <Note>
                The activity counts {plural(counted, "change")} this month; the history from HEAD lists {plural(rows.length, "commit")}.
              </Note>
            </div>
          ) : null}
          {!rows.length ? (
            <div className="px-3.5 pb-3"><Note>No commits{when}.</Note></div>
          ) : (
            <ul className="max-h-[520px] overflow-auto">
              {rows.map((c) => (
                <CommitRow
                  key={c.commit}
                  href={formatCode({ view: "commit", repo: here.repo, id: c.commit })}
                  subject={c.subject}
                  author={c.author}
                  title={c.subject}
                  className="items-start gap-3 border-t px-3.5 py-2.5"
                  subjectClassName="line-clamp-1 text-[13px] hover:underline"
                  metaClassName="items-baseline font-mono text-[11.5px] whitespace-pre"
                  meta={
                    <>
                      {c.commit.slice(0, 7)} · {dayText(c.time)} · <PersonName name={c.author} at={here.repo} className="min-w-0" />
                      {c.paths.length ? ` · ${plural(c.paths.length, "file")}` : ""}
                    </>
                  }
                />
              ))}
            </ul>
          )}
        </>
      )}
    </Panel>
  );
}

/** At most this many people are listed; the rest are counted. */
const PEOPLE_ROWS = 300;

/** Everyone who committed here in the scope, from ListAuthors, most commits first: name, commits, first and last
 *  commit. Names only, never an email. On a lake without ListAuthors, the walk's people (`walk`). */
function PeopleTable({ at, people, none, scope, walk }: { at: string; people: Person[] | null; none: boolean; scope?: string; walk: AuthorChurn[] | null }) {
  if (none) return <WalkPeople at={at} authors={walk} />;
  return (
    <Panel
      title="People"
      description={people ? `${plural(people.length, "person", "people")}${scope ? ` ${scope}` : ""} · most commits first · merges left out` : undefined}
    >
      {!people ? (
        <div className="px-3.5 pb-3"><Note>Reading who committed…</Note></div>
      ) : !people.length ? (
        <div className="px-3.5 pb-3"><Note>Nobody committed here in this time.</Note></div>
      ) : (
        <PeopleRows at={at} people={people} />
      )}
    </Panel>
  );
}

/** The people table. Past FLAT people it has a box that narrows the list by name or account, so a person far down is
 *  reached by typing; the first PEOPLE_ROWS of the matches are listed, all drawn (a window was measured on this list
 *  and lost on script time in a fling, atlas/studies/0073). */
function PeopleRows({ at, people }: { at: string; people: Person[] }) {
  const { typed, applied, set: setTyped } = useTyped();
  const found = useMemo(() => rowsMatching(people, applied, (p) => `${p.name}\n${p.profile?.login ?? ""}`), [people, applied]);
  const rows = found.length > PEOPLE_ROWS ? found.slice(0, PEOPLE_ROWS) : found;
  const max = useMemo(() => Math.max(1, ...rows.map((p) => p.commits)), [rows]);
  const n = rows.length;
  return (
    <>
      {people.length > FLAT ? (
        <div className="flex px-3.5 pb-3">
          <FilterBox value={typed} set={setTyped} label="Filter people" placeholder="Filter people by name or account" count={applied.trim() ? `${found.length} of ${people.length}` : ""} />
        </div>
      ) : null}
      {!n ? (
        <div className="px-3.5 pb-3"><Note>Nobody here matches.</Note></div>
      ) : (
        <table className={cn(GRID.table, "table-fixed")}>
          <thead>
            <tr>
              <th className={GRID.th}>Person</th>
              {/* On a phone the bar and the first day are left out so a name keeps room to be read and clicked;
                  the person's card still says both. */}
              <th className={cn(GRID.th, "w-[72px] px-2 text-right sm:w-[38%] sm:px-3 sm:text-left")}>Commits</th>
              <th className={cn(GRID.th, "hidden w-[120px] sm:table-cell")}>First</th>
              <th className={cn(GRID.th, "w-[100px] sm:w-[110px]")}>Last</th>
            </tr>
          </thead>
          <tbody>
            {rows.map((p, i) => (
              <tr key={`${p.name}\u0000${i}`}>
                <td className={GRID.td}>
                  <span className="flex min-w-0 items-center gap-2">
                    <Avatar name={p.name || p.profile?.login || "?"} />
                    <PersonName {...p} at={at} className="min-w-0" />
                  </span>
                </td>
                <td className={cn(GRID.td, "px-2 sm:px-3")}>
                  <div className="flex items-center gap-3">
                    <div className="bg-muted hidden h-1.5 flex-1 overflow-hidden rounded-full sm:block">
                      <div className="h-full rounded-full" style={{ width: `${(p.commits / max) * 100}%`, background: personTone(p.name) }} />
                    </div>
                    <span className="ml-auto w-12 text-right font-mono text-[12px] tabular-nums">{num(p.commits)}</span>
                  </div>
                </td>
                <td className={cn(GRID.td, "text-muted-foreground hidden sm:table-cell")}>{p.first ? dayText(p.first) : "—"}</td>
                <td className={cn(GRID.td, "text-muted-foreground")}>{p.last ? dayText(p.last) : "—"}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      {found.length > PEOPLE_ROWS ? (
        <p className="text-muted-foreground px-3.5 py-2.5 text-[12px]">and {plural(found.length - PEOPLE_ROWS, "more person", "more people")}</p>
      ) : null}
    </>
  );
}

/** The people of the newest 400 commits, for a lake that does not serve ListAuthors. */
function WalkPeople({ at, authors }: { at: string; authors: AuthorChurn[] | null }) {
  const max = Math.max(1, ...(authors ?? []).map((a) => a.changes));
  return (
    <Panel title="People" description={authors ? `${plural(authors.length, "person", "people")} in the newest 400 commits · most changes first` : undefined}>
      {!authors ? (
        <div className="px-3.5 pb-3"><Note>Reading the commits…</Note></div>
      ) : (
        <table className={cn(GRID.table, "table-fixed")}>
          <thead>
            <tr>
              <th className={GRID.th}>Person</th>
              <th className={cn(GRID.th, "w-[34%]")}>Changes</th>
              <th className={cn(GRID.th, "w-[90px] text-right")}>Files</th>
              <th className={cn(GRID.th, "w-[130px]")}>Last change</th>
            </tr>
          </thead>
          <tbody>
            {authors.map((a) => (
              <tr key={a.name}>
                <td className={GRID.td}>
                  <span className="flex min-w-0 items-center gap-2">
                    <Avatar name={a.name} />
                    <PersonName name={a.name} last={a.last} at={at} className="min-w-0" />
                  </span>
                </td>
                <td className={GRID.td}>
                  <div className="flex items-center gap-3">
                    <div className="bg-muted h-1.5 flex-1 overflow-hidden rounded-full">
                      <div className="h-full rounded-full" style={{ width: `${(a.changes / max) * 100}%`, background: personTone(a.name) }} />
                    </div>
                    <span className="w-7 text-right font-mono text-[12px] tabular-nums">{a.changes}</span>
                  </div>
                </td>
                <td className={cn(GRID.td, GRID.mono, "text-muted-foreground text-right")}>{num(a.files)}</td>
                <td className={cn(GRID.td, "text-muted-foreground")}>{dayText(a.last)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </Panel>
  );
}

/** The Overview's inspector, as on the design's Main screen: the latest changes, then the people. */
export function OverviewSide({ here, path }: { here: At; path: string }) {
  const { changes } = useChanges(here);
  const mine = useMemo(() => changes?.filter((c) => touches(c, path)) ?? null, [changes, path]);
  // Everyone in the history from ListAuthors; the walk's people only on a lake without it.
  const all = usePeople(here, path);
  const walk = useMemo(() => (all.none && changes ? churn(changes, path).authors.map((a) => ({ name: a.name, commits: a.changes })) : null), [all.none, changes, path]);
  // Each person keeps their account and first and last commit, for the card their name opens (parts.tsx PersonName).
  const people: PersonFacts[] | null = all.none ? walk : (all.people ?? all.last) ?? null;
  const max = Math.max(1, ...(people ?? []).slice(0, 6).map((a) => a.commits ?? 0));
  return (
    <>
      <Sec
        title="Lately"
        aside={
          <a href={formatCode({ view: "commits", repo: here.repo, ref: here.ref || "HEAD", path })} className="text-[11.5px] font-medium hover:underline">
            History
          </a>
        }
      >
        {!mine ? (
          <Note>Reading the commits…</Note>
        ) : (
          <ul className="space-y-3">
            {mine.slice(0, 5).map((c) => (
              <CommitRow
                key={c.commit}
                href={formatCode({ view: "commit", repo: here.repo, id: c.commit })}
                subject={c.subject}
                author={c.author}
                size={20}
                className="items-start gap-2.5"
                subjectClassName="line-clamp-2 text-[13px] leading-snug hover:underline"
                metaClassName="items-baseline text-[11.5px] whitespace-pre"
                meta={
                  <>
                    <span className="font-mono">{c.commit.slice(0, 7)}</span> · <PersonName name={c.author} at={here.repo} className="min-w-0" /> · {dayText(c.time)}
                    {c.paths.length ? ` · ${c.paths.length} ${c.paths.length === 1 ? "file" : "files"}` : ""}
                  </>
                }
              />
            ))}
          </ul>
        )}
      </Sec>
      <Sec
        title="People"
        aside={people ? <span className="text-muted-foreground text-[11.5px]">{num(people.length)} {all.none ? "in the newest 400 commits" : "in all"}</span> : undefined}
      >
        {all.error ? (
          <ReadFailed title="Could not read who committed" error={all.error} retry={all.reload} />
        ) : !people ? (
          <Note>Reading who committed…</Note>
        ) : (
          <ul className="space-y-2.5">
            {people.slice(0, 6).map((a, i) => (
              <li key={`${a.name}\u0000${i}`} className="flex items-center gap-2.5 text-[13px]">
                <Avatar name={a.name || a.profile?.login || "?"} size={20} />
                <PersonName {...a} at={here.repo} className="w-[120px] min-w-0 shrink-0" />
                <span className="bg-muted h-1 flex-1 overflow-hidden rounded-full">
                  <span className="block h-full rounded-full" style={{ width: `${((a.commits ?? 0) / max) * 100}%`, background: personTone(a.name) }} />
                </span>
                <span className="text-muted-foreground min-w-6 text-right font-mono text-[12px] tabular-nums">{num(a.commits ?? 0)}</span>
              </li>
            ))}
          </ul>
        )}
      </Sec>
    </>
  );
}


/** Who changed `path`, most commits first, from ListAuthors; says so while the route is not served. */
export function People({
  here,
  path,
  max = 8,
}: {
  here: At;
  path: string;
  max?: number;
}) {
  // One person per email and name (mergePeople): the lake keeps a row per name and email, so someone who
  // committed from two addresses would otherwise show twice.
  const a = usePeople(here, path);
  if (a.error) return <ReadFailed title="Could not read who works here" error={a.error} retry={a.reload} />;
  if (!a.people && !a.none) return <Note>Reading who works here…</Note>;
  const authors = a.people;
  if (!authors?.length)
    return (
      <NotYet
        what="Who works here"
        by={
          authors
            ? "The lake has no authors for this path yet."
            : "Comes with ListAuthors, asked of the lake on 2026-11-23."
        }
      />
    );
  const top = authors[0].commits || 1;
  return (
    <ul className="space-y-2 text-[12.5px]">
      {authors.slice(0, max).map((o, i) => (
        <li key={`${o.name}\u0000${i}`} className="flex items-center gap-3">
          <PersonName {...o} at={here.repo} className="w-32 shrink-0" />
          <span className="bg-muted h-1.5 min-w-6 flex-1 overflow-hidden rounded-full">
            <span
              className="bg-primary/70 block h-full"
              style={{ width: `${(o.commits / top) * 100}%` }}
            />
          </span>
          <span className="text-muted-foreground shrink-0 text-right font-mono text-[11px] whitespace-nowrap">
            {num(o.commits)} · {o.last ? dayText(o.last) : ""}
          </span>
        </li>
      ))}
      {authors.length > max ? (
        <li className="text-muted-foreground text-[11.5px]">
          and {num(authors.length - max)} more
        </li>
      ) : null}
    </ul>
  );
}

function GroupTable({
  here,
  groups,
  total,
}: {
  here: At;
  groups: ReturnType<typeof groupUnder>;
  total: number;
}) {
  return (
    <table className={GRID.table}>
      <thead>
        <tr>
          <th className={GRID.th}>Name</th>
          <th className={cn(GRID.th, "w-[34%]")}>Share</th>
          <th className={cn(GRID.th, "text-right")}>Lines</th>
          <th className={cn(GRID.th, "text-right")}>Files</th>
        </tr>
      </thead>
      <tbody>
        {groups.map((g) => (
          <tr key={`${g.folder}${g.name}`}>
            <td className={GRID.td}>
              <a
                href={
                  g.folder
                    ? formatCode({
                        view: "overview",
                        repo: here.repo,
                        ref: here.ref || "HEAD",
                        path: join(here.path, g.name),
                      })
                    : blobHref(here, join(here.path, g.name))
                }
                className="flex items-center gap-1.5 hover:underline"
              >
                {g.folder ? (
                  <Folder className="size-3.5 text-[var(--tone-blue)]" />
                ) : (
                  <File className="text-muted-foreground size-3.5" />
                )}
                <span className="truncate">{g.name}</span>
              </a>
            </td>
            <td className={GRID.td}>
              <div className="h-2 overflow-hidden rounded-[2px] bg-[#1f1f1f]">
                <div
                  className="h-full rounded-[2px] bg-[var(--tone-blue)]"
                  style={{ width: `${total ? (g.lines / total) * 100 : 0}%` }}
                />
              </div>
            </td>
            <td className={cn(GRID.td, GRID.mono, "text-right")}>
              {num(g.lines)}
            </td>
            <td
              className={cn(
                GRID.td,
                GRID.mono,
                "text-muted-foreground text-right",
              )}
            >
              {g.folder ? num(g.files) : bytesText(g.size)}
            </td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}

const LANG_TONES = [
  "var(--tone-blue)",
  "var(--tone-teal)",
  "var(--brand-amber)",
  "var(--tone-violet)",
  "var(--tone-green)",
  "var(--tone-red)",
];

function LangMix({
  langs,
  total,
}: {
  langs: ReturnType<typeof languageMix>;
  total: number;
}) {
  const top = langs.slice(0, 6);
  const rest = langs.slice(6).reduce((n, l) => n + l.lines, 0);
  return (
    <div className="space-y-3">
      <div className="flex h-2.5 overflow-hidden rounded-full">
        {top.map((l, i) => (
          <div
            key={l.lang}
            style={{
              width: `${total ? (l.lines / total) * 100 : 0}%`,
              background: LANG_TONES[i],
            }}
            title={l.lang}
          />
        ))}
        {rest ? (
          <div
            className="bg-muted-foreground/30"
            style={{ width: `${(rest / total) * 100}%` }}
            title="other"
          />
        ) : null}
      </div>
      <ul className="space-y-1 text-[12.5px]">
        {top.map((l, i) => (
          <li key={l.lang} className="flex items-center gap-2">
            <span
              className="size-2 rounded-full"
              style={{ background: LANG_TONES[i] }}
            />
            <span className="flex-1 truncate">{l.lang}</span>
            <span className="text-muted-foreground font-mono text-[11px]">
              {l.files} files
            </span>
            <span className="w-20 text-right font-mono text-[11px]">
              {total ? ((l.lines / total) * 100).toFixed(1) : "0"}%
            </span>
          </li>
        ))}
      </ul>
    </div>
  );
}

// ── Security ────────────────────────────────────────────────────────────────

/** The Security posture lens (views/security.tsx) loads with the lens, so its code stays out of the first
 *  page load. It draws its own Frame: the header's pill and counts come from its data. */
const SecurityPosture = lazy(() => import("./security.tsx"));

function Security({ here }: { here: At }) {
  return (
    <Suspense fallback={<Note>Loading the security posture…</Note>}>
      <SecurityPosture here={here} />
    </Suspense>
  );
}

// ── Query ───────────────────────────────────────────────────────────────────

/** The SQL designer (views/query.tsx) loads with the lens, so its editor stays out of the first page load. */
const QueryDesigner = lazy(() => import("./query.tsx").then((m) => ({ default: m.QueryDesigner })));

/** Ask the lake: SQL over its tables, the rows shown as StreamQuery sends them (RunQuery on a lake without it).
 *  Plain-language questions (views/search.tsx) open here with their SQL filled in; finding a file by its path
 *  is the finder's (⌘K or t), not this lens's. */
function Query({ here }: { here: At }) {
  return (
    <Frame here={here} lens="Query" meta="StreamQuery">
      <Suspense fallback={<Note>Loading the SQL designer…</Note>}>
        <QueryDesigner />
      </Suspense>
    </Frame>
  );
}

// ── Canvas ──────────────────────────────────────────────────────────────────

/** The diagram builder (views/canvas.tsx) loads with the lens, so React Flow and dagre stay out of the first
 *  page load. */
const CodeCanvas = lazy(() => import("./canvas.tsx").then((m) => ({ default: m.CodeCanvas })));

/** Build a diagram of the code: files and folders from the explorer or search, dug into down to functions,
 *  with the calls and imports between them drawn from the lake. */
function Canvas({ here }: { here: At }) {
  return (
    <Frame here={here} lens="Canvas" fill meta="Click files to add · double-click to dig in">
      <Suspense fallback={<Note>Loading the canvas…</Note>}>
        <CodeCanvas here={here} />
      </Suspense>
    </Frame>
  );
}
