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
import { formatCode, shortRef, type Lens } from "../code-route.ts";
import { bytesText } from "../format.ts";
import {
  Dot,
  FIELD,
  GRID,
  Note,
  outlineButton,
  Panel,
  Planned,
} from "../parts.tsx";
import type { JsonValue } from "@bufbuild/protobuf";
import {
  fileRows,
  getActivity,
  getCommit,
  listAuthors,
  listHistory,
  runQuery,
  unserved,
} from "../source.ts";
import {
  groupUnder,
  languageMix,
  upkeep,
  UPKEEP_TEXT,
  type FileStat,
  type Month,
} from "../workbench-data.ts";
import {
  monthsOf,
  NotYet,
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

const num = (n: number) => n.toLocaleString("en");
const blobHref = (here: At, path: string) =>
  formatCode({ view: "blob", repo: here.repo, ref: here.ref || "HEAD", path });
const join = (base: string, name: string) => (base ? `${base}/${name}` : name);

/** Every file under the path with size and lines: ListFileStats, or GetTree walked while that is not served
 *  (both kept, so the lenses share one load). `cutText` says what part is shown when it is not all. */
function useFiles(here: At) {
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

/** One number, the design canvas's `.kpi`: the value in mono, colored by what it means, then what it is. */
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
    <div className="bg-card flex min-w-0 flex-col gap-0.5 rounded-xl border px-3.5 py-3">
      <b
        className={cn(
          "truncate font-mono text-[22px] leading-[1.2] font-medium tracking-[-0.02em] tabular-nums",
          tone && KPI_TONE[tone],
        )}
      >
        {v}
      </b>
      <span className="text-[12px]">{k}</span>
      {sub ? (
        <span className="text-muted-foreground truncate text-[11px]">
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
 *  as on the design canvas. `fill` lets the body take the height left (City, Canvas). */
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
    <div className={cn("flex flex-col", fill ? "h-full" : "min-h-full")}>
      <div className="flex min-h-10 shrink-0 flex-wrap items-center gap-x-2.5 gap-y-1 border-b px-5 py-2.5 text-[12.5px]">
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

function Overview({ here }: { here: At }) {
  const { months, now, error: aerr } = useMonths(here, here.path);
  const { files, cutText, from, error } = useFiles(here);
  const c = useLoad(
    () => getCommit(here.repo, here.commit),
    `${here.repo}\u0000${here.commit}\u0000commit`,
  );
  const groups = useMemo(
    () => (files ? groupUnder(files, here.path) : []),
    [files, here.path],
  );
  const langs = useMemo(() => (files ? languageMix(files) : []), [files]);
  const lines = files?.reduce((n, f) => n + f.lines, 0) ?? 0;
  const size = files?.reduce((n, f) => n + f.size, 0) ?? 0;
  const commits = months?.reduce((n, m) => n + m.commits, 0) ?? 0;
  const active = months?.filter((m) => m.commits > 0) ?? [];
  const u = months ? upkeep(months, now) : null;
  const years = useMemo(() => byYear(months ?? []), [months]);
  const sig = c.data?.author;

  const lastYear = months
    ? months.slice(-12).reduce((n, m) => n + m.commits, 0)
    : 0;
  return (
    <Frame
      here={here}
      lens="Overview"
      badge={months ? <UpkeepPill months={months} now={now} /> : null}
      meta={
        c.data
          ? `${c.data.commit.slice(0, 12)}${sig?.time ? ` · ${day(timestampMs(sig.time))}` : ""}`
          : undefined
      }
    >
      <div className={KPIS}>
        <Kpi
          k="Files"
          v={files ? num(files.length) : "…"}
          sub={
            files
              ? `${bytesText(size)}${cutText ? ` · ${cutText}` : ""}`
              : undefined
          }
        />
        <Kpi
          k="Lines"
          v={files ? num(lines) : "…"}
          sub={langs[0] ? `mostly ${langs[0].lang}` : undefined}
        />
        <Kpi
          k="Languages"
          v={files ? num(langs.length) : "…"}
          sub={from === "stats" ? "the lake's (go-enry)" : "by extension"}
        />
        <Kpi
          k="Commits"
          v={months ? num(commits) : "…"}
          sub={active.length ? `${active.length} active months` : undefined}
          tone="info"
        />
        <Kpi
          k="Last 12 months"
          v={months ? num(lastYear) : "…"}
          sub="commits"
          tone={u ? STATE_KPI[u.state] : undefined}
        />
        <Kpi
          k="Last commit"
          v={u?.last !== undefined ? monthText(u.last) : months ? "—" : "…"}
          sub={
            u && u.state !== "unknown"
              ? `${u.idle} mo idle · ${UPKEEP_TEXT[u.state].toLowerCase()}`
              : undefined
          }
          tone={u ? STATE_KPI[u.state] : undefined}
        />
      </div>
      {error || aerr ? <Note>{error ?? aerr}</Note> : null}

      <div className={SPLIT}>
        <div className={COLUMN}>
          <Panel
            title="Pulse"
            description={
              active.length
                ? `commits per year · ${new Date(active[0].start).getUTCFullYear()} → now`
                : "commits per year"
            }
            pad
          >
            {years.length ? (
              <div className="flex h-32 items-end gap-1 pt-5">
                {years.map((y) => (
                  <div
                    key={y.year}
                    className="group flex min-w-0 flex-1 flex-col items-center gap-1"
                    title={`${y.year}: ${y.commits} commits`}
                  >
                    <span className="text-muted-foreground font-mono text-[10px] opacity-0 group-hover:opacity-100">
                      {y.commits}
                    </span>
                    <div
                      className="w-full rounded-t-[2px] bg-[var(--tone-blue)]/75 group-hover:bg-[var(--brand-amber)]"
                      style={{
                        height: `${Math.max(y.commits ? 3 : 0, (y.commits / years.max) * 84)}px`,
                      }}
                    />
                    <span className="text-muted-foreground font-mono text-[10px]">
                      {String(y.year).slice(2)}
                    </span>
                  </div>
                ))}
              </div>
            ) : (
              <Note>
                {months
                  ? "No commits for this path in the lake."
                  : "Reading the activity…"}
              </Note>
            )}
          </Panel>
          <Panel
            title="Where the code is"
            description="folders and files here · by lines"
          >
            {files ? (
              <GroupTable
                here={here}
                groups={groups.slice(0, 14)}
                total={lines}
              />
            ) : (
              <Note>Walking the folders…</Note>
            )}
          </Panel>
          <Panel title="Recent commits" description="ListHistory">
            <RecentCommits here={here} />
          </Panel>
        </div>
        <div className={COLUMN}>
          <Panel
            title="Latest commit"
            description={here.ref ? shortRef(here.ref) : "default branch"}
            pad
          >
            {c.data ? (
              <div className="space-y-1.5">
                <a
                  href={formatCode({
                    view: "commit",
                    repo: here.repo,
                    id: c.data.commit,
                  })}
                  className="block text-[13px] font-medium hover:underline"
                >
                  {c.data.message.split("\n")[0]}
                </a>
                <p className="text-muted-foreground text-[12px]">
                  {sig?.name}
                  {sig?.time ? ` · ${day(timestampMs(sig.time))}` : ""}
                  {c.data.committer && c.data.committer.name !== sig?.name
                    ? ` · committed by ${c.data.committer.name}`
                    : ""}
                </p>
              </div>
            ) : (
              <Note>{c.error ?? "Reading the commit…"}</Note>
            )}
          </Panel>
          <Panel title="Languages" description="by lines" pad>
            {langs.length ? (
              <LangMix langs={langs} total={lines} />
            ) : (
              <Note>{files ? "No files." : "…"}</Note>
            )}
          </Panel>
          <Panel
            title="People"
            description="most commits first · ListAuthors"
            pad
          >
            <People here={here} path={here.path} />
          </Panel>
        </div>
      </div>
    </Frame>
  );
}

function RecentCommits({ here }: { here: At }) {
  const h = useLoad(
    () => listHistory(here.repo, here.commit, here.path, "", 8),
    `${here.repo}\u0000${here.commit}\u0000${here.path}\u0000recent`,
  );
  if (!h.data) return <Note>{h.error ?? "Reading the history…"}</Note>;
  if (!h.data.commits.length)
    return (
      <div className="px-3.5 pb-3">
        <NotYet
          what={here.path ? "The commits for this folder" : "The commit list"}
          by="ListHistory answers empty for this path (asked of the lake on 2026-11-23)."
        />
      </div>
    );
  return (
    <table className={cn(GRID.table, "table-fixed")}>
      <tbody>
        {h.data.commits.map((c) => (
          <tr key={c.commit}>
            <td
              className={cn(
                GRID.td,
                GRID.mono,
                "text-muted-foreground w-[92px]",
              )}
            >
              {c.commit.slice(0, 8)}
            </td>
            <td className={cn(GRID.td, "truncate")}>
              <a
                href={formatCode({
                  view: "commit",
                  repo: here.repo,
                  id: c.commit,
                })}
                className="hover:underline"
                title={c.subject}
              >
                {c.subject}
              </a>
            </td>
            <td
              className={cn(
                GRID.td,
                "text-muted-foreground w-[120px] truncate",
              )}
            >
              {c.author}
            </td>
            <td
              className={cn(
                GRID.td,
                GRID.mono,
                "text-muted-foreground w-[104px] text-right",
              )}
            >
              {c.authorTime ? day(timestampMs(c.authorTime)) : ""}
            </td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}

const day = (ms: number) => new Date(ms).toISOString().slice(0, 10);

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
  const authors = a.data;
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
  const top = Number(authors[0].commits) || 1;
  return (
    <ul className="space-y-1.5 text-[12.5px]">
      {authors.slice(0, max).map((o) => (
        <li
          key={`${o.name}\u0000${o.email}`}
          className="flex items-center gap-3"
        >
          <span className="w-40 min-w-0 truncate">{o.name || o.email}</span>
          <span className="bg-muted h-1.5 flex-1 overflow-hidden rounded-full">
            <span
              className="bg-primary/70 block h-full"
              style={{ width: `${(Number(o.commits) / top) * 100}%` }}
            />
          </span>
          <span className="text-muted-foreground w-24 shrink-0 text-right font-mono text-[11px]">
            {num(Number(o.commits))} ·{" "}
            {o.lastTime ? day(timestampMs(o.lastTime)) : ""}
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

function byYear(months: Month[]) {
  const by = new Map<number, number>();
  for (const m of months) {
    const y = new Date(m.start).getUTCFullYear();
    by.set(y, (by.get(y) ?? 0) + m.commits);
  }
  const out = [...by].map(([year, commits]) => ({ year, commits }));
  return Object.assign(out, { max: Math.max(1, ...out.map((y) => y.commits)) });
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

// ── City ────────────────────────────────────────────────────────────────────

type Building = {
  path: string;
  x: number;
  y: number;
  h: number;
  lines: number;
  district: number;
};
type District = {
  name: string;
  folder: boolean;
  x: number;
  y: number;
  w: number;
  lines: number;
};

/** Districts (one per folder right here) laid in rows; inside each, a square grid of buildings, one per
 *  file, biggest first. Height grows with the square root of the lines, so one big file does not hide the rest. */
function layoutCity(files: FileStat[], base: string, maxFiles = 1200) {
  const groups = groupUnder(files, base);
  const by = new Map<string, FileStat[]>();
  for (const f of files) {
    const rest = base ? f.path.slice(base.length + 1) : f.path;
    const cut = rest.indexOf("/");
    const key = cut < 0 ? "\u0000loose" : rest.slice(0, cut);
    by.set(key, [...(by.get(key) ?? []), f]);
  }
  const maxLines = Math.max(1, ...files.map((f) => f.lines));
  const districts: District[] = [];
  const buildings: Building[] = [];
  const folders = groups.filter((g) => g.folder);
  const loose = by.get("\u0000loose") ?? [];
  const sets = [
    ...folders.map((g) => ({
      name: g.name,
      folder: true,
      files: by.get(g.name) ?? [],
    })),
    ...(loose.length
      ? [{ name: "(files here)", folder: false, files: loose }]
      : []),
  ];
  const budget = Math.max(1, Math.floor(maxFiles / Math.max(1, sets.length)));
  const sides = sets.map(
    (s) => Math.ceil(Math.sqrt(Math.min(s.files.length, budget))) + 1,
  );
  const rowWidth = Math.max(
    8,
    Math.ceil(Math.sqrt(sides.reduce((n, s) => n + s * s, 0)) * 1.2),
  );
  let cx = 0;
  let cy = 0;
  let rowH = 0;
  sets.forEach((s, d) => {
    const side = sides[d];
    if (cx && cx + side > rowWidth) {
      cx = 0;
      cy += rowH + 1;
      rowH = 0;
    }
    const lines = s.files.reduce((n, f) => n + f.lines, 0);
    districts.push({
      name: s.name,
      folder: s.folder,
      x: cx,
      y: cy,
      w: side,
      lines,
    });
    [...s.files]
      .sort((a, b) => b.lines - a.lines)
      .slice(0, budget)
      .forEach((f, i) => {
        buildings.push({
          path: f.path,
          x: cx + 0.5 + (i % (side - 1)),
          y: cy + 0.5 + Math.floor(i / (side - 1)),
          h: 0.25 + Math.sqrt(f.lines / maxLines) * 7,
          lines: f.lines,
          district: d,
        });
      });
    cx += side + 1;
    rowH = Math.max(rowH, side);
  });
  return { districts, buildings, shown: buildings.length };
}

const ISO = { c: Math.cos(Math.PI / 6), s: Math.sin(Math.PI / 6) };
const iso = (x: number, y: number, z = 0) =>
  [(x - y) * ISO.c, (x + y) * ISO.s - z] as const;
const pts = (p: (readonly [number, number])[]) =>
  p.map(([a, b]) => `${a.toFixed(2)},${b.toFixed(2)}`).join(" ");

function City({ here }: { here: At }) {
  const { files, cut, error } = useFiles(here);
  const city = useMemo(
    () => (files ? layoutCity(files, here.path) : null),
    [files, here.path],
  );
  const [hover, setHover] = useState<Building | null>(null);
  if (error) return <Note>{error}</Note>;
  if (!city) return <Note>Walking the folders to build the city…</Note>;
  if (!city.buildings.length) return <Note>No files here.</Note>;
  const corners = city.districts.flatMap((d) => [
    iso(d.x, d.y),
    iso(d.x + d.w, d.y),
    iso(d.x, d.y + d.w),
    iso(d.x + d.w, d.y + d.w),
    iso(d.x, d.y, 8),
  ]);
  const minX = Math.min(...corners.map((p) => p[0])) - 1;
  const maxX = Math.max(...corners.map((p) => p[0])) + 1;
  const minY = Math.min(...corners.map((p) => p[1])) - 1;
  const maxY = Math.max(...corners.map((p) => p[1])) + 1;
  const order = [...city.buildings].sort((a, b) => a.x + a.y - (b.x + b.y));
  const k = 0.8;
  return (
    <Frame
      here={here}
      lens="City"
      fill
      meta={`${num(city.shown)} of ${num(files!.length)} files · ${city.districts.length} districts · height is √lines${cut ? " · first 400 folders" : ""}`}
    >
      <div className="bg-card relative min-h-[420px] flex-1 overflow-hidden rounded-xl border">
        <svg
          viewBox={`${minX} ${minY} ${maxX - minX} ${maxY - minY}`}
          className="h-full w-full"
          role="img"
          aria-label="The code as a city"
        >
          {city.districts.map((d) => (
            <g key={d.name}>
              <polygon
                points={pts([
                  iso(d.x, d.y),
                  iso(d.x + d.w, d.y),
                  iso(d.x + d.w, d.y + d.w),
                  iso(d.x, d.y + d.w),
                ])}
                fill="var(--muted)"
                stroke="var(--border)"
                strokeWidth={0.04}
              />
              <a
                href={
                  d.folder
                    ? formatCode({
                        view: "city",
                        repo: here.repo,
                        ref: here.ref || "HEAD",
                        path: join(here.path, d.name),
                      })
                    : undefined
                }
              >
                <text
                  x={iso(d.x, d.y + d.w)[0]}
                  y={iso(d.x, d.y + d.w)[1] + 0.9}
                  fontSize={0.7}
                  fill="var(--muted-foreground)"
                  className="font-mono"
                >
                  {d.name}
                </text>
              </a>
            </g>
          ))}
          {order.map((b) => {
            const x0 = b.x - k / 2;
            const y0 = b.y - k / 2;
            const top = [
              iso(x0, y0, b.h),
              iso(x0 + k, y0, b.h),
              iso(x0 + k, y0 + k, b.h),
              iso(x0, y0 + k, b.h),
            ];
            const left = [
              iso(x0, y0 + k),
              iso(x0 + k, y0 + k),
              iso(x0 + k, y0 + k, b.h),
              iso(x0, y0 + k, b.h),
            ];
            const right = [
              iso(x0 + k, y0),
              iso(x0 + k, y0 + k),
              iso(x0 + k, y0 + k, b.h),
              iso(x0 + k, y0, b.h),
            ];
            const on = hover?.path === b.path;
            const tone = on
              ? "var(--brand-amber)"
              : LANG_TONES[b.district % LANG_TONES.length];
            return (
              <a
                key={b.path}
                href={blobHref(here, b.path)}
                onMouseEnter={() => setHover(b)}
                onMouseLeave={() => setHover(null)}
              >
                <polygon points={pts(left)} fill={tone} opacity={0.7} />
                <polygon points={pts(right)} fill={tone} opacity={0.5} />
                <polygon points={pts(top)} fill={tone} opacity={0.95} />
              </a>
            );
          })}
        </svg>
        {hover ? (
          <div className="bg-popover pointer-events-none absolute top-3 left-3 rounded-lg border px-3 py-2 text-[12px] shadow-sm">
            <p className="font-mono">{hover.path}</p>
            <p className="text-muted-foreground">{num(hover.lines)} lines</p>
          </div>
        ) : null}
      </div>
    </Frame>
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

/** The upkeep state as the design canvas's heat dot. */
const UPKEEP_DOT = {
  active: "ok",
  slowing: "warn",
  unmaintained: "bad",
  unknown: "idle",
} as const;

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

/** Ask the lake. Today that is FindFiles (paths containing the text); RunQuery adds SQL over the tables. */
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
  const [sql, setSql] = useState(FIRST_SQL);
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
