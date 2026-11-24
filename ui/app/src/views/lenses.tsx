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
  Pin,
  Plus,
  Search,
  StickyNote,
  Trash2,
} from "lucide-react";
import {
  useEffect,
  useMemo,
  useRef,
  useState,
  type PointerEvent as RPointerEvent,
  type ReactNode,
} from "react";
import { useLoad } from "../api.ts";
import City from "./city.tsx";
import { formatCode, monthOf, sqlOf, withMonth, type Lens } from "../code-route.ts";
import { bytesText } from "../format.ts";
import {
  Avatar,
  Dot,
  FIELD,
  GRID,
  HOVER_PANEL,
  Note,
  outlineButton,
  Panel,
  personTone,
  Planned,
  useHoverPanel,
} from "../parts.tsx";
import type { JsonValue } from "@bufbuild/protobuf";
import {
  fileRows,
  getActivity,
  getCommit,
  historyBetween,
  listAuthors,
  runQuery,
  unserved,
  walkCommits,
} from "../source.ts";
import {
  churn,
  fillMonths,
  groupUnder,
  languageMix,
  monthBuckets,
  touches,
  treemap,
  under,
  upkeep,
  UPKEEP_TEXT,
  type AuthorChurn,
  type Change,
  type FileChurn,
  type FileStat,
  type Group,
  type Month,
} from "../workbench-data.ts";
import {
  dayText,
  monthsOf,
  Sec,
  NotYet,
  UPKEEP_DOT,
  UpkeepPill,
  useFind,
  useMonths,
  type At,
} from "./workbench.tsx";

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

export const num = (n: number) => n.toLocaleString("en");
export const blobHref = (here: At, path: string) =>
  formatCode({ view: "blob", repo: here.repo, ref: here.ref || "HEAD", path });
export const join = (base: string, name: string) => (base ? `${base}/${name}` : name);

/** Every file under the path with size and lines: ListFileStats, or GetTree walked while that is not served
 *  (both kept, so the lenses share one load). `cutText` says what part is shown when it is not all. */
export function useFiles(here: At) {
  const w = useLoad(
    () => fileRows(here.repo, here.commit, here.path),
    `${here.repo}\u0000${here.commit}\u0000${here.path}\u0000rows`,
  );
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

type KpiTone = "ok" | "warn" | "bad" | "info";
const KPI_TONE: Record<KpiTone, string> = {
  ok: "text-success",
  warn: "text-warning",
  bad: "text-destructive",
  info: "text-[var(--tone-blue)]",
};
const STATE_KPI = {
  active: "ok",
  slowing: "warn",
  unmaintained: "bad",
  unknown: undefined,
} as const;

/** One number, as on the design's Main screen: what it is, the value (colored by what it means), a quiet line. */
function Kpi({
  k,
  v,
  sub,
  tone,
}: {
  k: string;
  v: string;
  sub?: string;
  tone?: KpiTone;
}) {
  return (
    <div className="bg-card flex min-w-0 flex-col rounded-xl border px-4 py-3.5">
      <span className="text-muted-foreground text-[12.5px]">{k}</span>
      <b
        className={cn(
          "mt-1 truncate text-[25px] leading-[1.15] font-semibold tracking-[-0.02em] tabular-nums",
          tone && KPI_TONE[tone],
        )}
      >
        {v}
      </b>
      {sub ? (
        <span className="text-muted-foreground mt-1 truncate text-[12px]">
          {sub}
        </span>
      ) : null}
    </div>
  );
}

const KPIS = "grid grid-cols-2 gap-3 sm:grid-cols-3 xl:grid-cols-6";
const SPLIT = "grid gap-3.5 lg:grid-cols-[minmax(0,1.35fr)_minmax(0,1fr)]";
const COLUMN = "flex min-w-0 flex-col gap-3.5";

/** A lens's page: the breadcrumb bar (repo / path / lens, a badge, quiet facts on the right) over the body,
 *  as on the design canvas. `fill` lets the body take the height left (City, Canvas); otherwise the lens
 *  scrolls in the centre pane under its sticky header (the workbench's main does not scroll for a lens). */
function Frame({
  here,
  lens,
  badge,
  meta,
  fill,
  children,
}: {
  here: At;
  lens: string;
  badge?: ReactNode;
  meta?: ReactNode;
  fill?: boolean;
  children: ReactNode;
}) {
  const parts = here.path ? here.path.split("/") : [];
  return (
    <div className={cn("flex h-full flex-col", !fill && "overflow-auto")}>
      <div className="bg-background top-0 z-10 flex min-h-10 shrink-0 sm:sticky flex-wrap items-center gap-x-2.5 gap-y-1 border-b px-5 py-2.5 text-[12.5px]">
        <span className="text-muted-foreground">{here.repo}</span>
        {parts.map((p, i) => (
          <span key={i} className="text-muted-foreground contents">
            <span>/</span>
            <a
              className="hover:text-foreground"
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
          <span className="text-muted-foreground ml-auto min-w-0 truncate">
            {meta}
          </span>
        ) : null}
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
  "Security posture": "security",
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
// hot spots come from the commits walked back from HEAD (walkCommits) while ListHistory answers empty and
// ListAuthors and ListFileStats are not served; the months from GetActivity.

const TABS = ["Overview", "Activity", "Hot spots", "People"] as const;
type Tab = (typeof TABS)[number];

const yearOf = (ms: number) => new Date(ms).getUTCFullYear();

/** A GetCommit answer as the Overview counts it. */
const changeOf = (c: Awaited<ReturnType<typeof getCommit>>): Change => ({
  commit: c.commit,
  author: c.author?.name || "unknown", // names only: an author's email is never shown on the site
  time: c.author?.time ? timestampMs(c.author.time) : 0,
  subject: c.message.split("\n")[0],
  paths: c.changes.map((x) => x.path),
});

/** The commits from HEAD back as the Overview counts them; one walk, kept, shared by page and inspector. */
export function useChanges(here: At) {
  const w = useLoad(
    () => walkCommits(here.repo, here.commit).then(({ commits, cut }) => ({ cut, changes: commits.map(changeOf) })),
    `${here.repo}\u0000${here.commit}\u0000walk`,
  );
  return { changes: w.data?.changes ?? null, cut: !!w.data?.cut, error: w.error };
}

/** Changed files are read for at most this many of a month's commits; the rest list without a file count. */
const MONTH_FILES = 300;

/** Every commit of `here.path` in the month that starts at `month` (UTC), newest first: ListHistory paged
 *  back from HEAD (so a month older than the 400-commit walk lists too), each with its files from GetCommit
 *  (kept, so the walk's are free). Null while reading or with no month; `read` counts the history read. */
function useMonthChanges(here: At, month: number | null) {
  const [read, setRead] = useState(0);
  const key = month === null ? "" : `${here.repo}\u0000${here.commit}\u0000${here.path}\u0000${month}`;
  const r = useLoad(async (signal) => {
    if (month === null) return { key, rows: [] as Change[] };
    setRead(0);
    const d = new Date(month);
    const end = Date.UTC(d.getUTCFullYear(), d.getUTCMonth() + 1, 1);
    const list = await historyBetween(here.repo, here.commit, here.path, month, end, (n) => !signal.aborted && setRead(n));
    const rows: Change[] = list.map((c) => ({
      commit: c.commit,
      author: c.author || "unknown",
      time: c.authorTime ? timestampMs(c.authorTime) : 0,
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

function Overview({ here }: { here: At }) {
  const [tab, setTab] = useState<Tab>("Overview");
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
        setTab((t) => (t === "Overview" ? "Activity" : t));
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
    setTab((t) => (t === "Overview" ? "Activity" : t));
  };
  const pickYear = (y: number | null) => {
    setYear(y);
    if (month !== null) setMonth(null);
  };
  const picked = useMonthChanges(here, month);
  const { months: lakeMonths, now, error: aerr } = useMonths(here, here.path);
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

  const lines = files?.reduce((n, f) => n + f.lines, 0) ?? 0;
  const size = files?.reduce((n, f) => n + f.size, 0) ?? 0;
  const inScope = (months ?? []).filter((m) => (month !== null ? m.start === month : year === null || yearOf(m.start) === year));
  const total = inScope.reduce((n, m) => n + m.commits, 0);
  const mine = changes?.filter((c) => touches(c, here.path)) ?? [];
  const first = !cut && mine.length ? mine[mine.length - 1].time : inScope.find((m) => m.commits)?.start;
  // A month's commits come from the path's own history, so each touches it even before its files are read.
  const mineIn = (cs: Change[] | null) => (month !== null ? cs : (cs?.filter((c) => touches(c, here.path)) ?? null));
  const last = mineIn(scoped)?.[0];
  const top = ch?.authors.slice(0, 6) ?? [];
  const folders = groups.filter((g) => g.folder).length;
  const dash = "…";
  // GetCommit answers changes: [] until the lake has diffed the history; then no file has a change count.
  const undiffed = !!changes?.length && changes.every((c) => !c.paths.length);

  return (
    <div className="flex h-full flex-col overflow-auto">
      <div className="bg-background top-0 z-10 flex shrink-0 flex-wrap items-end gap-1 border-b px-4 sm:sticky">
        {TABS.map((t) => (
          <button
            key={t}
            type="button"
            onClick={() => setTab(t)}
            className={cn(
              "-mb-px border-b-2 px-3.5 py-2.5 text-[13px] whitespace-nowrap",
              t === tab ? "border-foreground text-foreground font-medium" : "text-muted-foreground hover:text-foreground border-transparent",
            )}
          >
            {t}
          </button>
        ))}
        {here.path ? <span className="text-muted-foreground mb-2.5 ml-2 truncate font-mono text-[12px]">{here.path}/</span> : null}
        {lakeMonths?.length ? <span className="mb-2 ml-2"><UpkeepPill months={lakeMonths} now={now} /></span> : null}
        <div className="mb-1.5 ml-auto flex items-center gap-1.5">
          {[null, ...years.slice(0, 3)].map((y) => (
            <button
              key={y ?? "all"}
              type="button"
              onClick={() => pickYear(y)}
              className={cn(
                "rounded-md border px-2.5 py-1 text-[12px] tabular-nums",
                y === year && month === null ? "bg-foreground text-background border-foreground" : "text-muted-foreground hover:text-foreground",
              )}
            >
              {y ?? "All time"}
            </button>
          ))}
          {month !== null ? (
            <button
              type="button"
              onClick={() => setMonth(null)}
              aria-label={`Clear ${monthText(month)}`}
              className="bg-foreground text-background border-foreground flex items-center gap-1 rounded-md border px-2.5 py-1 text-[12px] tabular-nums"
            >
              {monthText(month)} <span aria-hidden>×</span>
            </button>
          ) : null}
        </div>
      </div>

      <div className="flex flex-col gap-3.5 px-5 py-4">
        <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 xl:grid-cols-5">
          <Kpi
            k="Changes"
            v={months ? num(total) : dash}
            sub={month !== null ? `in ${monthText(month)}` : year !== null ? `in ${year}` : first !== undefined ? `since ${dayText(first)}` : undefined}
          />
          <Kpi
            k="People"
            v={ch ? num(ch.authors.length) : dash}
            sub={top.length ? `top ${top.length} wrote ${num(top.reduce((n, a) => n + a.changes, 0))} changes` : undefined}
          />
          <Kpi k="Files" v={files ? num(files.length) : dash} sub={files ? (folders ? `in ${num(folders)} folders` : "in this folder") : undefined} />
          <Kpi k="Size" v={files ? bytesText(size) : dash} sub={`at ${here.commit.slice(0, 7)}`} />
          <Kpi
            k="Last change"
            v={last ? new Date(last.time).toLocaleDateString("en", { month: "short", day: "numeric", timeZone: "UTC" }) : scoped ? "—" : dash}
            sub={last ? `${yearOf(last.time)} · ${last.author}` : undefined}
          />
        </div>
        {error || aerr || werr || picked.error ? <Note>{error ?? aerr ?? werr ?? picked.error}</Note> : null}
        {cut && month === null ? <Note>People, changes per file and Lately count the newest 400 commits.</Note> : null}

        {tab === "Overview" || tab === "Activity" ? (
          <div className={cn("grid gap-3.5", tab === "Overview" && "lg:grid-cols-[minmax(0,1.12fr)_minmax(0,1fr)]")}>
            <WorkHeat months={months} year={year} month={month} onMonth={pickMonth} onYear={pickYear} />
            {tab === "Overview" ? (
              <Areas here={here} groups={groups} files={hot} />
            ) : (
              <CommitList
                here={here}
                rows={mineIn(scoped)}
                month={month}
                counted={month !== null ? inScope[0]?.commits : undefined}
                reading={picked.read}
              />
            )}
          </div>
        ) : null}
        {tab === "Overview" || tab === "Hot spots" ? (
          <HotSpots
            here={here}
            rows={hot}
            limit={tab === "Overview" ? 6 : 40}
            all={files?.length}
            onAll={tab === "Overview" ? () => setTab("Hot spots") : undefined}
            empty={undiffed ? "The lake has not diffed these commits yet, so no file has a change count. The crawl's diff step fills it." : undefined}
          />
        ) : null}
        {tab === "Hot spots" ? (
          <div className={SPLIT}>
            <Panel title="Where the code is" description={`folders and files here · by lines${cutText ? ` · ${cutText}` : ""}`}>
              {files ? <GroupTable here={here} groups={groups.slice(0, 14)} total={lines} /> : <Note>Walking the folders…</Note>}
            </Panel>
            <Panel title="Languages" description="by lines" pad>
              {langs.length ? <LangMix langs={langs} total={lines} /> : <Note>{files ? "No files." : "…"}</Note>}
            </Panel>
          </div>
        ) : null}
        {tab === "People" ? <PeopleTable authors={ch?.authors ?? null} /> : null}
      </div>
    </div>
  );
}

const MONTH_INITIALS = ["J", "F", "M", "A", "M", "J", "J", "A", "S", "O", "N", "D"];

const monthLong = (ms: number) => new Date(ms).toLocaleDateString("en", { month: "long", year: "numeric", timeZone: "UTC" });
const plural = (n: number, one: string, many = `${one}s`) => `${num(n)} ${n === 1 ? one : many}`;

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
  const ys = [...new Set(months.map((m) => yearOf(m.start)))].sort((a, b) => a - b);
  const max = Math.max(1, ...months.map((m) => m.commits));
  const busiest = months.reduce<Month | null>((b, m) => (!b || m.commits > b.commits ? m : b), null);
  const chosen = month === null ? null : (by.get(month) ?? { start: month, commits: 0, authors: 0 });
  const level = (n: number) => (n ? 22 + Math.round((n / max) * 70) : 0);
  const numbers = (m: Month) => `${plural(m.commits, "change")}${m.authors ? ` by ${plural(m.authors, "person", "people")}` : ""}`;
  return (
    <Panel title="When the work happened" description="per month · click one" pad>
      {ys.length ? (
        <div className="space-y-3">
          <div ref={box} className="grid grid-cols-[36px_repeat(12,minmax(0,1fr))] gap-[3px] font-mono text-[10.5px]">
            <span />
            {MONTH_INITIALS.map((m, i) => (
              <span key={i} className="text-muted-foreground text-center">{m}</span>
            ))}
            {ys.map((y) => (
              <div key={y} className={cn("contents", year !== null && y !== year && "[&>*]:opacity-35")}>
                <button
                  type="button"
                  onClick={() => onYear(y === year && month === null ? null : y)}
                  className={cn("text-left leading-[15px] hover:underline", y === year ? "text-foreground font-semibold" : "text-muted-foreground hover:text-foreground")}
                  aria-pressed={y === year}
                  aria-label={y === year && month === null ? `Show all time` : `Show ${y}`}
                >
                  {y}
                </button>
                {MONTH_INITIALS.map((_, i) => {
                  const start = Date.UTC(y, i, 1);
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
            ))}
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
              <th className={cn(GRID.th, "w-[120px]")}>Last change</th>
              <th className={cn(GRID.th, "w-[190px]")}>Knows it best</th>
            </tr>
          </thead>
          <tbody>
            {top.map((f) => {
              const cutAt = f.path.lastIndexOf("/") + 1;
              return (
                <tr key={f.path}>
                  <td className={cn(GRID.td, GRID.mono, "truncate")}>
                    <a href={blobHref(here, f.path)} className="hover:underline" title={f.path}>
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
                  <td className={cn(GRID.td, "text-muted-foreground")}>{dayText(f.last)}</td>
                  <td className={GRID.td}>
                    <span className="flex min-w-0 items-center gap-2">
                      <Avatar name={f.owner} />
                      <span className="truncate">{f.owner}</span>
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
                <li key={c.commit} className="flex items-start gap-3 border-t px-3.5 py-2.5">
                  <Avatar name={c.author} />
                  <div className="min-w-0 flex-1">
                    <a href={formatCode({ view: "commit", repo: here.repo, id: c.commit })} className="line-clamp-1 text-[13px] hover:underline" title={c.subject}>
                      {c.subject}
                    </a>
                    <p className="text-muted-foreground font-mono text-[11.5px]">
                      {c.commit.slice(0, 7)} · {dayText(c.time)} · {c.author}{c.paths.length ? ` · ${plural(c.paths.length, "file")}` : ""}
                    </p>
                  </div>
                </li>
              ))}
            </ul>
          )}
        </>
      )}
    </Panel>
  );
}

/** Everyone who changed something here, most changes first. */
function PeopleTable({ authors }: { authors: AuthorChurn[] | null }) {
  const max = Math.max(1, ...(authors ?? []).map((a) => a.changes));
  return (
    <Panel title="People" description={authors ? `${num(authors.length)} people · most changes first` : undefined}>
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
                    <span className="truncate">{a.name}</span>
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
  const people = useMemo(() => (changes ? churn(changes, path).authors : null), [changes, path]);
  const max = Math.max(1, ...(people ?? []).map((a) => a.changes));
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
              <li key={c.commit} className="flex items-start gap-2.5">
                <Avatar name={c.author} size={20} />
                <div className="min-w-0 flex-1">
                  <a href={formatCode({ view: "commit", repo: here.repo, id: c.commit })} className="line-clamp-2 text-[13px] leading-snug hover:underline">
                    {c.subject}
                  </a>
                  <p className="text-muted-foreground mt-0.5 text-[11.5px]">
                    <span className="font-mono">{c.commit.slice(0, 7)}</span> · {dayText(c.time)}{c.paths.length ? ` · ${c.paths.length} ${c.paths.length === 1 ? "file" : "files"}` : ""}
                  </p>
                </div>
              </li>
            ))}
          </ul>
        )}
      </Sec>
      <Sec title="People" aside={people ? <span className="text-muted-foreground text-[11.5px]">{num(people.length)} in all</span> : undefined}>
        {!people ? (
          <Note>Reading the commits…</Note>
        ) : (
          <ul className="space-y-2.5">
            {people.slice(0, 6).map((a) => (
              <li key={a.name} className="flex items-center gap-2.5 text-[13px]">
                <Avatar name={a.name} size={20} />
                <span className="w-[120px] min-w-0 truncate">{a.name}</span>
                <span className="bg-muted h-1 flex-1 overflow-hidden rounded-full">
                  <span className="block h-full rounded-full" style={{ width: `${(a.changes / max) * 100}%`, background: personTone(a.name) }} />
                </span>
                <span className="text-muted-foreground w-6 text-right font-mono text-[12px] tabular-nums">{a.changes}</span>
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
  const a = useLoad(
    () =>
      listAuthors(here.repo, here.commit, path).then(
        (r) => r.authors,
        (e) => (unserved(e) ? null : Promise.reject(e)),
      ),
    `${here.repo}\u0000${here.commit}\u0000${path}\u0000authors`,
  );
  if (a.error) return <Note>{a.error}</Note>;
  if (a.loading && !a.data) return <Note>Reading who works here…</Note>;
  // One person per name, as churn() counts them: the lake keeps a row per name and email, so someone who
  // committed from two addresses would show twice.
  const authors = a.data
    ? [
        ...a.data
          .reduce((by, o) => {
            const key = o.name || o.email;
            const t = by.get(key);
            const ms = o.lastTime ? timestampMs(o.lastTime) : 0;
            if (!t) by.set(key, { key, name: o.name, email: o.email, commits: Number(o.commits), last: ms });
            else {
              t.commits += Number(o.commits);
              t.last = Math.max(t.last, ms);
            }
            return by;
          }, new Map<string, { key: string; name: string; email: string; commits: number; last: number }>())
          .values(),
      ].sort((x, y) => y.commits - x.commits || y.last - x.last)
    : a.data;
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
    <ul className="space-y-1.5 text-[12.5px]">
      {authors.slice(0, max).map((o) => (
        <li key={o.key} className="flex items-center gap-3">
          <span className="w-32 min-w-0 shrink-0 truncate">{o.name || "unknown"}</span>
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

/** Files that name a project's dependencies, by name. Seen in the tree, not yet read. */
const MANIFESTS = new Set([
  "go.mod",
  "package.json",
  "Cargo.toml",
  "requirements.txt",
  "pyproject.toml",
  "Gemfile",
  "pom.xml",
  "build.gradle",
  "composer.json",
  "pubspec.yaml",
  "Package.swift",
  "mix.exs",
]);

/** Each folder's upkeep from its own GetActivity, read in one go (not one hook per row). A folder the lake
 *  has no history for is null; on 2026-11-23 every subpath answered empty, so the columns hide then. */
function useFolderUpkeep(here: At, paths: string[], now: number) {
  const a = useLoad(
    () =>
      Promise.all(
        paths.map((p) =>
          getActivity(here.repo, here.commit, p, "month").catch(() => []),
        ),
      ),
    `${here.repo}\u0000${here.commit}\u0000folders\u0000${paths.join("\u0000")}`,
  );
  return useMemo(() => {
    if (!a.data) return null;
    const out = new Map<string, ReturnType<typeof upkeep> | null>();
    paths.forEach((p, i) => {
      const u = upkeep(monthsOf(a.data![i] ?? [], now), now);
      out.set(p, u.state === "unknown" ? null : u);
    });
    return out;
  }, [a.data, now, paths]);
}

function Security({ here }: { here: At }) {
  const { months, now } = useMonths(here, here.path);
  const { files } = useFiles(here);
  const folders = useMemo(
    () =>
      files
        ? groupUnder(files, here.path)
            .filter((g) => g.folder)
            .slice(0, 24)
        : [],
    [files, here.path],
  );
  const paths = useMemo(
    () => folders.map((g) => join(here.path, g.name)),
    [folders, here.path],
  );
  const per = useFolderUpkeep(here, paths, now);
  const manifests = useMemo(
    () =>
      (files ?? []).filter((f) => MANIFESTS.has(f.path.split("/").pop() ?? "")),
    [files],
  );
  const u = months ? upkeep(months, now) : null;
  const total = months?.reduce((n, m) => n + m.commits, 0) ?? 0;
  const lines = files?.reduce((n, f) => n + f.lines, 0) ?? 0;
  const known = per ? [...per.values()].filter((x) => x !== null) : [];
  const history = known.length > 0;
  const maxIdle = Math.max(12, ...known.map((x) => x!.idle));
  const dash = "—";
  return (
    <Frame
      here={here}
      lens="Security posture"
      badge={months ? <UpkeepPill months={months} now={now} /> : null}
      meta={
        files
          ? `${num(folders.length)} folders · ${num(manifests.length)} manifests · ${num(files.length)} files`
          : null
      }
    >
      <div className={KPIS}>
        <Kpi
          k="Upkeep"
          v={u ? UPKEEP_TEXT[u.state] : dash}
          tone={u ? STATE_KPI[u.state] : undefined}
          sub={
            u && u.state !== "unknown"
              ? `${u.idle} mo since the last commit`
              : "no commits for this path"
          }
        />
        <Kpi k="Last 12 months" v={u ? num(u.lastYear) : dash} sub="commits" />
        <Kpi
          k="Commits"
          v={months ? num(total) : dash}
          tone="info"
          sub="in the lake"
        />
        <Kpi
          k="Folders"
          v={files ? num(folders.length) : dash}
          sub={per ? `${known.length} with history` : "reading history…"}
          tone={per && !history ? "warn" : undefined}
        />
        <Kpi
          k="Manifests"
          v={files ? num(manifests.length) : dash}
          sub="versions not parsed yet"
        />
        <Kpi
          k="Files"
          v={files ? num(files.length) : dash}
          sub={files ? `${num(lines)} lines` : undefined}
        />
      </div>
      <div className={SPLIT}>
        <div className={COLUMN}>
          <Panel
            title="Folders"
            description={
              history ? "upkeep from each folder's own commits" : undefined
            }
            aside={
              per && !history ? (
                <Planned title="GetActivity answers empty for every subpath (2026-11-23)">
                  per-folder history not in the lake yet
                </Planned>
              ) : null
            }
          >
            {!files ? (
              <Note>Walking the folders…</Note>
            ) : !folders.length ? (
              <Note>No folders here.</Note>
            ) : (
              <table className={GRID.table}>
                <thead>
                  <tr>
                    <th className={GRID.th}>Folder</th>
                    <th className={cn(GRID.th, "text-right")}>Files</th>
                    <th className={cn(GRID.th, "text-right")}>Lines</th>
                    {history ? (
                      <th className={cn(GRID.th, "text-right")}>Last commit</th>
                    ) : null}
                    {history ? (
                      <th className={cn(GRID.th, "text-right")}>Idle</th>
                    ) : null}
                  </tr>
                </thead>
                <tbody>
                  {folders.map((g, i) => {
                    const f = per?.get(paths[i]) ?? null;
                    return (
                      <tr key={g.name}>
                        <td className={GRID.td}>
                          <a
                            href={formatCode({
                              view: "security",
                              repo: here.repo,
                              ref: here.ref || "HEAD",
                              path: paths[i],
                            })}
                            className="flex items-center gap-2 hover:underline"
                          >
                            <Dot
                              tone={f ? UPKEEP_DOT[f.state] : "idle"}
                              className="size-[7px]"
                              title={
                                f
                                  ? UPKEEP_TEXT[f.state]
                                  : "no history in the lake"
                              }
                            />
                            <span className="truncate font-mono text-[12px]">
                              {g.name}/
                            </span>
                          </a>
                        </td>
                        <td
                          className={cn(
                            GRID.td,
                            GRID.mono,
                            "text-muted-foreground text-right",
                          )}
                        >
                          {num(g.files)}
                        </td>
                        <td className={cn(GRID.td, GRID.mono, "text-right")}>
                          {num(g.lines)}
                        </td>
                        {history ? (
                          <td
                            className={cn(
                              GRID.td,
                              GRID.mono,
                              "text-muted-foreground text-right",
                            )}
                          >
                            {f?.last !== undefined ? monthText(f.last) : dash}
                          </td>
                        ) : null}
                        {history ? (
                          <td className={cn(GRID.td, GRID.mono, "text-right")}>
                            {f ? `${f.idle} mo` : dash}
                          </td>
                        ) : null}
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            )}
          </Panel>
          {history ? (
            <Panel
              title="Upkeep"
              description="months since each folder's last commit"
              pad
            >
              <div className="flex flex-col gap-2 pt-1">
                {folders.map((g, i) => {
                  const f = per?.get(paths[i]);
                  if (!f) return null;
                  return (
                    <div
                      key={g.name}
                      className="grid grid-cols-[150px_1fr_120px] items-center gap-3 text-[12px]"
                    >
                      <span className="truncate font-mono">{g.name}/</span>
                      <div className="flex h-2 justify-end overflow-hidden rounded-[2px] bg-[#1f1f1f]">
                        <div
                          className={cn(
                            "h-full rounded-[2px]",
                            f.state === "active"
                              ? "bg-success"
                              : f.state === "slowing"
                                ? "bg-warning"
                                : "bg-destructive",
                          )}
                          style={{
                            width: `${Math.max(2, (f.idle / maxIdle) * 100)}%`,
                          }}
                        />
                      </div>
                      <span className="text-muted-foreground text-right font-mono text-[11px]">
                        {f.last !== undefined ? monthText(f.last) : dash} ·{" "}
                        {f.idle} mo idle
                      </span>
                    </div>
                  );
                })}
              </div>
            </Panel>
          ) : null}
        </div>
        <div className={COLUMN}>
          <Panel
            title="Dependencies"
            description="manifest files in the tree"
            aside={<Planned>versions and licences</Planned>}
          >
            {!files ? (
              <Note>Walking the folders…</Note>
            ) : manifests.length ? (
              <table className={GRID.table}>
                <thead>
                  <tr>
                    <th className={GRID.th}>Manifest</th>
                    <th className={cn(GRID.th, "text-right")}>Lines</th>
                  </tr>
                </thead>
                <tbody>
                  {manifests.map((m) => (
                    <tr key={m.path}>
                      <td className={cn(GRID.td, GRID.mono)}>
                        <a
                          href={blobHref(here, m.path)}
                          className="hover:underline"
                        >
                          {m.path}
                        </a>
                      </td>
                      <td
                        className={cn(
                          GRID.td,
                          GRID.mono,
                          "text-muted-foreground text-right",
                        )}
                      >
                        {num(m.lines)}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            ) : (
              <Note>No manifest files here.</Note>
            )}
          </Panel>
          <Panel title="Known vulnerabilities" aside={<Planned />} pad>
            <NotYet
              what="Advisories against the dependencies"
              by="Comes with an advisory feed (OSV) joined to the dependencies table the lake will parse from the manifests."
            />
          </Panel>
        </div>
      </div>
    </Frame>
  );
}

// ── Query ───────────────────────────────────────────────────────────────────

/** Ask the lake: SQL over its tables (RunQuery), and the files whose path holds some text (FindFiles). Plain-language
 *  questions (views/search.tsx) open here with their SQL filled in. */
function Query({ here }: { here: At }) {
  const [text, setText] = useState("");
  const r = useFind(here, text, 200);
  return (
    <Frame here={here} lens="Query" meta="FindFiles · RunQuery">
      <div className={SPLIT}>
        <Panel
          title="SQL"
          description="one read-only SELECT or WITH over the lake's tables · ⌘↵ runs it"
        >
          <Sql />
        </Panel>
        <Panel
          title="Find files"
          description={
            r.data
              ? `${num(Number(r.data.total))} ${Number(r.data.total) === 1 ? "file" : "files"}${Number(r.data.total) > r.data.files.length ? `, first ${r.data.files.length}` : ""}`
              : "paths that contain the text"
          }
        >
          <div className="px-3.5 pt-1 pb-2.5">
            <label className="relative block">
              <Search className="text-muted-foreground absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2" />
              <input
                autoFocus
                value={text}
                onChange={(e) => setText(e.target.value)}
                placeholder="e.g. main.go, weave, _test"
                className={cn(FIELD, "pl-8")}
                aria-label="Find files"
              />
            </label>
          </div>
          {r.data ? (
            <div className="max-h-[60vh] overflow-auto">
              <table className={cn(GRID.table, "table-fixed")}>
                <tbody>
                  {r.data.files.map((f) => (
                    <tr key={f.path}>
                      <td className={cn(GRID.td, GRID.mono, "truncate")}>
                        <a
                          href={blobHref(here, f.path)}
                          className="flex items-center gap-2 hover:underline"
                          title={f.path}
                        >
                          <File className="text-muted-foreground size-3.5 shrink-0" />
                          <span className="truncate">{f.path}</span>
                        </a>
                      </td>
                      <td
                        className={cn(
                          GRID.td,
                          GRID.mono,
                          "text-muted-foreground w-[72px] text-right text-[11px]",
                        )}
                      >
                        {f.kind}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          ) : (
            <Note>{r.error ?? "Asking the lake…"}</Note>
          )}
        </Panel>
      </div>
    </Frame>
  );
}

const FIRST_SQL = "SELECT count(*) AS commits FROM commits";
const cellText = (v: JsonValue) =>
  v === null ? "∅" : typeof v === "object" ? JSON.stringify(v) : String(v);

/** The SQL box: runs on ⌘↵ or the button, shows the first 1,000 rows; says so while RunQuery is not served. */
function Sql() {
  const [given] = useState(() => sqlOf(location.hash));
  const [sql, setSql] = useState(given ?? FIRST_SQL);
  const [run, setRun] = useState<{
    busy: boolean;
    out?: Awaited<ReturnType<typeof runQuery>>;
    error?: string;
    off?: boolean;
    ms?: number;
  }>({ busy: false });
  const ctl = useRef<AbortController | null>(null);
  useEffect(() => () => ctl.current?.abort(), []);
  const go = () => {
    if (!sql.trim()) return;
    ctl.current?.abort();
    const c = (ctl.current = new AbortController());
    const t0 = performance.now();
    setRun((r) => ({ ...r, busy: true }));
    runQuery(sql, 1000, c.signal).then(
      (out) =>
        !c.signal.aborted &&
        setRun({ busy: false, out, ms: performance.now() - t0 }),
      (e: unknown) =>
        !c.signal.aborted &&
        setRun({
          busy: false,
          off: unserved(e),
          error: e instanceof Error ? e.message : "failed",
        }),
    );
  };
  // A question from Home (sqlHref) runs as the lens opens.
  // eslint-disable-next-line react-hooks/exhaustive-deps
  useEffect(() => void (given && go()), []);
  if (run.off)
    return (
      <div className="px-3.5 pt-1 pb-3">
        <NotYet
          what="Queries over the lake's tables"
          by="Comes with RunQuery, asked of the lake on 2026-11-23; this ahto does not serve it yet."
        />
      </div>
    );
  const out = run.out;
  return (
    <div className="flex flex-col gap-2.5 pt-1">
      <div className="flex flex-col gap-2.5 px-3.5">
        <textarea
          value={sql}
          onChange={(e) => setSql(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) {
              e.preventDefault();
              go();
            }
          }}
          rows={5}
          spellCheck={false}
          aria-label="SQL"
          className={cn(
            FIELD,
            "h-auto py-2 font-mono text-[12.5px] leading-[1.55]",
          )}
        />
        <div className="flex items-center gap-3">
          <button
            type="button"
            onClick={go}
            disabled={run.busy}
            className={cn(outlineButton, "h-7 px-2.5 text-[12px]")}
          >
            {run.busy ? "Running…" : "Run"}
          </button>
          {out ? (
            <span className="text-muted-foreground font-mono text-[11px]">
              {num(out.rows.length)} {out.rows.length === 1 ? "row" : "rows"}
              {out.truncated ? ", the first ones only" : ""} ·{" "}
              {Math.round(run.ms ?? 0)} ms
            </span>
          ) : null}
        </div>
      </div>
      {run.error ? <Note>{run.error}</Note> : null}
      {out ? (
        <div className="max-h-[50vh] overflow-auto">
          <table className={GRID.table}>
            <thead className="bg-card sticky top-0">
              <tr>
                {out.columns.map((c) => (
                  <th key={c} className={GRID.th}>
                    {c}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {out.rows.map((row, i) => (
                <tr key={i}>
                  {row.map((v, j) => (
                    <td
                      key={j}
                      className={cn(
                        GRID.td,
                        GRID.mono,
                        "max-w-[28rem] truncate",
                        typeof v === "number" && "text-right",
                      )}
                      title={cellText(v)}
                    >
                      {cellText(v)}
                    </td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : (
        <div className="pb-1" />
      )}
    </div>
  );
}

// ── Canvas ──────────────────────────────────────────────────────────────────

type Item = {
  id: string;
  kind: "note" | "file" | "folder";
  x: number;
  y: number;
  text: string;
};
const boardKey = (repo: string) => `ahto.canvas.${repo}`;

function loadBoard(repo: string): Item[] {
  try {
    const raw = localStorage.getItem(boardKey(repo));
    const v: unknown = raw ? JSON.parse(raw) : [];
    return Array.isArray(v) ? (v as Item[]) : [];
  } catch {
    return [];
  }
}

/** Your board for this repository: notes and pinned files and folders, moved by dragging. Kept in this
 *  browser only (localStorage) until the lake has a place for boards. */
function Canvas({ here }: { here: At }) {
  const [items, setItems] = useState<Item[]>(() => loadBoard(here.repo));
  const [pin, setPin] = useState(here.path);
  const drag = useRef<{ id: string; dx: number; dy: number } | null>(null);
  const area = useRef<HTMLDivElement>(null);
  useEffect(() => setItems(loadBoard(here.repo)), [here.repo]);
  useEffect(() => {
    try {
      localStorage.setItem(boardKey(here.repo), JSON.stringify(items));
    } catch {
      /* a private window: the board lives until the page closes */
    }
  }, [items, here.repo]);
  const add = (kind: Item["kind"], text: string) =>
    setItems((xs) => [
      ...xs,
      {
        id: `${Date.now().toString(36)}${Math.random().toString(36).slice(2, 6)}`,
        kind,
        text,
        x: 24 + (xs.length % 6) * 28,
        y: 24 + (xs.length % 6) * 28,
      },
    ]);
  const move = (e: RPointerEvent) => {
    const d = drag.current;
    const r = area.current?.getBoundingClientRect();
    if (!d || !r) return;
    setItems((xs) =>
      xs.map((i) =>
        i.id === d.id
          ? {
              ...i,
              x: Math.max(0, e.clientX - r.left - d.dx),
              y: Math.max(0, e.clientY - r.top - d.dy),
            }
          : i,
      ),
    );
  };
  return (
    <Frame
      here={here}
      lens="Canvas"
      fill
      meta={`${items.length} ${items.length === 1 ? "item" : "items"} · kept in this browser`}
    >
      <div className="flex shrink-0 flex-wrap items-center gap-2">
        <button
          type="button"
          className={outlineButton}
          onClick={() => add("note", "")}
        >
          <StickyNote /> Note
        </button>
        <form
          className="flex items-center gap-2"
          onSubmit={(e) => {
            e.preventDefault();
            const p = pin.trim().replace(/^\/+|\/+$/g, "");
            if (p) add(/\.[^/]+$/.test(p) ? "file" : "folder", p);
          }}
        >
          <input
            value={pin}
            onChange={(e) => setPin(e.target.value)}
            placeholder="path to pin"
            className={cn(FIELD, "h-7 w-52 font-mono text-[12px]")}
            aria-label="Path to pin"
          />
          <button type="submit" className={outlineButton}>
            <Pin /> Pin
          </button>
        </form>
      </div>
      <div
        ref={area}
        className="bg-card relative min-h-[420px] flex-1 overflow-auto rounded-xl border [background-image:radial-gradient(var(--border)_1px,transparent_1px)] [background-size:20px_20px]"
        onPointerMove={move}
        onPointerUp={() => (drag.current = null)}
        onPointerLeave={() => (drag.current = null)}
      >
        {items.length ? null : (
          <div className="text-muted-foreground absolute inset-0 flex flex-col items-center justify-center gap-2 text-[13px]">
            <Plus className="size-5" />
            Add a note or pin a path. The board is kept in this browser.
          </div>
        )}
        {items.map((i) => (
          <div
            key={i.id}
            className={cn(
              "bg-background absolute w-56 rounded-lg border shadow-sm select-none",
              i.kind === "note" &&
                "border-[var(--brand-amber)]/50 bg-[var(--brand-amber)]/5",
            )}
            style={{ left: i.x, top: i.y }}
          >
            <div
              className="text-muted-foreground flex h-7 cursor-grab items-center gap-1.5 border-b px-2 text-[11px] active:cursor-grabbing"
              onPointerDown={(e) => {
                const box = (
                  e.currentTarget.parentElement as HTMLElement
                ).getBoundingClientRect();
                drag.current = {
                  id: i.id,
                  dx: e.clientX - box.left,
                  dy: e.clientY - box.top,
                };
              }}
            >
              {i.kind === "note" ? (
                <StickyNote className="size-3" />
              ) : i.kind === "file" ? (
                <File className="size-3" />
              ) : (
                <Folder className="size-3" />
              )}
              <span className="flex-1 uppercase tracking-[0.1em]">
                {i.kind}
              </span>
              <button
                type="button"
                aria-label="Remove"
                className="hover:text-destructive"
                onClick={() =>
                  setItems((xs) => xs.filter((x) => x.id !== i.id))
                }
              >
                <Trash2 className="size-3" />
              </button>
            </div>
            {i.kind === "note" ? (
              <textarea
                value={i.text}
                onChange={(e) =>
                  setItems((xs) =>
                    xs.map((x) =>
                      x.id === i.id ? { ...x, text: e.target.value } : x,
                    ),
                  )
                }
                placeholder="Write a note…"
                className="block h-24 w-full resize-none bg-transparent p-2 text-[12.5px] outline-none"
              />
            ) : (
              <a
                href={
                  i.kind === "file"
                    ? blobHref(here, i.text)
                    : formatCode({
                        view: "tree",
                        repo: here.repo,
                        ref: here.ref || "HEAD",
                        path: i.text,
                      })
                }
                className="block truncate p-2 font-mono text-[12px] hover:underline"
                title={i.text}
              >
                {i.text || here.repo}
              </a>
            )}
          </div>
        ))}
      </div>
    </Frame>
  );
}
