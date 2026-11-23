// The workbench lenses that are not the code browser itself: Overview, City, Security, Query and Canvas
// (atlas/prd/0002-ahto-ui-code-browser.md, "Developer workbench", design canvas v19). Written for ahto on
// 2026-11-23. Every number is from the lake: sizes and lines from GetTree walked folder by folder
// (source.ts walkFiles), activity from GetActivity, the file count from FindFiles. What the lake does not
// hold yet (people, recent commits, dependencies, vulnerabilities, SQL) says so and names what fills it.
import { timestampMs } from "@bufbuild/protobuf/wkt";
import { cn } from "@inorbithr/ui/frame/cn";
import { File, Folder, Pin, Plus, Search, StickyNote, Trash2 } from "lucide-react";
import { useEffect, useMemo, useRef, useState, type PointerEvent as RPointerEvent } from "react";
import { useLoad } from "../api.ts";
import { formatCode, type Lens } from "../code-route.ts";
import { bytesText } from "../format.ts";
import { Card, EYEBROW, FIELD, Note, outlineButton, Pill } from "../parts.tsx";
import type { JsonValue } from "@bufbuild/protobuf";
import { fileRows, getCommit, listAuthors, listHistory, runQuery, unserved } from "../source.ts";
import { groupUnder, languageMix, upkeep, UPKEEP_TEXT, type FileStat, type Month } from "../workbench-data.ts";
import { Bars, NotYet, UPKEEP_TONE, UpkeepPill, useFind, useMonths, type At } from "./workbench.tsx";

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
const blobHref = (here: At, path: string) => formatCode({ view: "blob", repo: here.repo, ref: here.ref || "HEAD", path });
const join = (base: string, name: string) => (base ? `${base}/${name}` : name);

/** Every file under the path with size and lines: ListFileStats, or GetTree walked while that is not served
 *  (both kept, so the lenses share one load). `cutText` says what part is shown when it is not all. */
function useFiles(here: At) {
  const w = useLoad(() => fileRows(here.repo, here.commit, here.path), `${here.repo}\u0000${here.commit}\u0000${here.path}\u0000rows`);
  const d = w.data;
  const cutText = !d?.cut ? "" : d.from === "stats" ? `the first ${num(d.files.length)} of ${num(d.total)} files` : "the first 400 folders";
  return { files: (d?.files ?? null) as FileStat[] | null, cut: !!d?.cut, cutText, from: d?.from, error: w.error };
}

function Tile({ k, v, sub }: { k: string; v: string; sub?: string }) {
  return (
    <div className="bg-card rounded-xl border px-4 py-3 shadow-xs">
      <p className={EYEBROW}>{k}</p>
      <p className="mt-1 text-[22px] leading-tight font-semibold tracking-[-0.02em] tabular-nums">{v}</p>
      {sub ? <p className="text-muted-foreground mt-0.5 text-[11.5px]">{sub}</p> : null}
    </div>
  );
}

function Title({ here, lens, aside }: { here: At; lens: string; aside?: React.ReactNode }) {
  return (
    <div className="mb-5 flex flex-wrap items-end justify-between gap-3">
      <div className="min-w-0">
        <p className={EYEBROW}>{lens}</p>
        <h1 className="mt-1 truncate text-[22px] leading-tight font-semibold tracking-[-0.02em]">
          {here.repo}
          {here.path ? <span className="text-muted-foreground font-normal"> / {here.path}</span> : null}
        </h1>
      </div>
      {aside}
    </div>
  );
}

// ── Overview ────────────────────────────────────────────────────────────────

function Overview({ here }: { here: At }) {
  const { months, now, error: aerr } = useMonths(here, here.path);
  const { files, cutText, from, error } = useFiles(here);
  const c = useLoad(() => getCommit(here.repo, here.commit), `${here.repo}\u0000${here.commit}\u0000commit`);
  const groups = useMemo(() => (files ? groupUnder(files, here.path) : []), [files, here.path]);
  const langs = useMemo(() => (files ? languageMix(files) : []), [files]);
  const lines = files?.reduce((n, f) => n + f.lines, 0) ?? 0;
  const size = files?.reduce((n, f) => n + f.size, 0) ?? 0;
  const commits = months?.reduce((n, m) => n + m.commits, 0) ?? 0;
  const active = months?.filter((m) => m.commits > 0) ?? [];
  const u = months ? upkeep(months, now) : null;
  const years = useMemo(() => byYear(months ?? []), [months]);
  const sig = c.data?.author;

  return (
    <div className="space-y-5">
      <Title here={here} lens="Overview" aside={months ? <UpkeepPill months={months} now={now} /> : null} />
      {u?.state === "unmaintained" ? (
        <div className="border-destructive/40 bg-destructive/5 text-destructive rounded-xl border px-4 py-3 text-[13px]">
          {here.path ? "This folder" : "This repository"} is not maintained: its last commit was {u.idle} months ago, and nothing in the last 18 months.
        </div>
      ) : u?.state === "slowing" ? (
        <div className="border-warning/40 bg-warning/5 text-warning rounded-xl border px-4 py-3 text-[13px]">
          Slowing down: the last commit was {u.idle} months ago ({u.lastYear} in the last 12 months).
        </div>
      ) : null}

      <div className="grid grid-cols-2 gap-3 md:grid-cols-4">
        <Tile k="Files" v={files ? num(files.length) : "…"} sub={files ? `${bytesText(size)}${cutText ? ` · ${cutText}` : ""}` : undefined} />
        <Tile k="Lines" v={files ? num(lines) : "…"} sub={langs[0] ? `mostly ${langs[0].lang}` : undefined} />
        <Tile k="Commits" v={months ? num(commits) : "…"} sub={active.length ? `${active.length} active months` : undefined} />
        <Tile
          k="Active"
          v={active.length ? `${new Date(active[0].start).getUTCFullYear()}–${new Date(active[active.length - 1].start).getUTCFullYear()}` : months ? "—" : "…"}
          sub={u && u.state !== "unknown" ? `last ${new Date(u.last ?? 0).toISOString().slice(0, 7)}` : undefined}
        />
      </div>
      {error || aerr ? <Note>{error ?? aerr}</Note> : null}

      <div className="grid gap-5 lg:grid-cols-[1.4fr_1fr]">
        <Card title="Pulse" description="Commits per year at this path, from GetActivity.">
          {years.length ? (
            <div className="flex h-36 items-end gap-1.5 pt-6">
              {years.map((y) => (
                <div key={y.year} className="group flex min-w-0 flex-1 flex-col items-center gap-1" title={`${y.year}: ${y.commits} commits`}>
                  <span className="text-muted-foreground font-mono text-[10px] opacity-0 group-hover:opacity-100">{y.commits}</span>
                  <div className="w-full rounded-t-sm bg-[var(--tone-blue)]/75 group-hover:bg-[var(--brand-amber)]" style={{ height: `${Math.max(y.commits ? 3 : 0, (y.commits / years.max) * 100)}px` }} />
                  <span className="text-muted-foreground font-mono text-[10px]">{String(y.year).slice(2)}</span>
                </div>
              ))}
            </div>
          ) : (
            <Note>{months ? "No commits for this path in the lake." : "Reading the activity…"}</Note>
          )}
        </Card>
        <Card title="Latest commit" description={`At ${here.ref || "the default branch"}.`}>
          {c.data ? (
            <div className="space-y-2">
              <a href={formatCode({ view: "commit", repo: here.repo, id: c.data.commit })} className="block text-[13.5px] font-medium hover:underline">
                {c.data.message.split("\n")[0]}
              </a>
              <p className="text-muted-foreground text-[12px]">
                {sig?.name}
                {sig?.time ? ` · ${new Date(timestampMs(sig.time)).toISOString().slice(0, 10)}` : ""}
                {c.data.committer && c.data.committer.name !== sig?.name ? ` · committed by ${c.data.committer.name}` : ""}
              </p>
              <p className="text-muted-foreground font-mono text-[11px]">{c.data.commit.slice(0, 12)}</p>
            </div>
          ) : (
            <Note>{c.error ?? "Reading the commit…"}</Note>
          )}
        </Card>
      </div>

      <div className="grid gap-5 lg:grid-cols-[1.4fr_1fr]">
        <Card title="Where the code is" description="Folders and files right here, by lines." bodyClass="pb-2">
          {files ? <GroupTable here={here} groups={groups.slice(0, 14)} total={lines} /> : <Note>Walking the folders…</Note>}
        </Card>
        <Card title="Languages" description={from === "stats" ? "By lines; the language is the lake's (go-enry)." : "By lines; the language is the file's extension."}>
          {langs.length ? <LangMix langs={langs} total={lines} /> : <Note>{files ? "No files." : "…"}</Note>}
        </Card>
      </div>

      <div className="grid gap-5 lg:grid-cols-2">
        <Card title="Recent commits" description="The latest commits that change this path, from ListHistory.">
          <RecentCommits here={here} />
        </Card>
        <Card title="People" description="Who changed this path, the most commits first, from ListAuthors.">
          <People here={here} path={here.path} />
        </Card>
      </div>
    </div>
  );
}

function RecentCommits({ here }: { here: At }) {
  const h = useLoad(() => listHistory(here.repo, here.commit, here.path, "", 8), `${here.repo}\u0000${here.commit}\u0000${here.path}\u0000recent`);
  if (!h.data) return <Note>{h.error ?? "Reading the history…"}</Note>;
  if (!h.data.commits.length) return <NotYet what="The commit list" by="The lake's history table is empty for this commit; ListHistory fills this once it is indexed." />;
  return (
    <ul className="divide-y text-[12.5px]">
      {h.data.commits.map((c) => (
        <li key={c.commit} className="flex items-baseline gap-3 py-1.5">
          <a href={formatCode({ view: "commit", repo: here.repo, id: c.commit })} className="min-w-0 flex-1 truncate hover:underline">
            {c.subject}
          </a>
          <span className="text-muted-foreground shrink-0 text-[11.5px]">{c.author}</span>
          <span className="text-muted-foreground shrink-0 font-mono text-[11px]">{c.authorTime ? day(timestampMs(c.authorTime)) : ""}</span>
        </li>
      ))}
    </ul>
  );
}

const day = (ms: number) => new Date(ms).toISOString().slice(0, 10);

/** Who changed `path`, most commits first, from ListAuthors; says so while the route is not served. */
export function People({ here, path, max = 8 }: { here: At; path: string; max?: number }) {
  const a = useLoad(
    () => listAuthors(here.repo, here.commit, path).then((r) => r.authors, (e) => (unserved(e) ? null : Promise.reject(e))),
    `${here.repo}\u0000${here.commit}\u0000${path}\u0000authors`,
  );
  if (a.error) return <Note>{a.error}</Note>;
  if (a.loading && !a.data) return <Note>Reading who works here…</Note>;
  const authors = a.data;
  if (!authors?.length)
    return <NotYet what="Who works here" by={authors ? "The lake has no authors for this path yet." : "Comes with ListAuthors, asked of the lake on 2026-11-23."} />;
  const top = Number(authors[0].commits) || 1;
  return (
    <ul className="space-y-1.5 text-[12.5px]">
      {authors.slice(0, max).map((o) => (
        <li key={`${o.name}\u0000${o.email}`} className="flex items-center gap-3">
          <span className="w-40 min-w-0 truncate">{o.name || o.email}</span>
          <span className="bg-muted h-1.5 flex-1 overflow-hidden rounded-full">
            <span className="bg-primary/70 block h-full" style={{ width: `${(Number(o.commits) / top) * 100}%` }} />
          </span>
          <span className="text-muted-foreground w-24 shrink-0 text-right font-mono text-[11px]">
            {num(Number(o.commits))} · {o.lastTime ? day(timestampMs(o.lastTime)) : ""}
          </span>
        </li>
      ))}
      {authors.length > max ? <li className="text-muted-foreground text-[11.5px]">and {num(authors.length - max)} more</li> : null}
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

function GroupTable({ here, groups, total }: { here: At; groups: ReturnType<typeof groupUnder>; total: number }) {
  return (
    <table className="w-full text-[12.5px]">
      <tbody>
        {groups.map((g) => (
          <tr key={`${g.folder}${g.name}`} className="border-t first:border-t-0">
            <td className="py-1.5 pr-2">
              <a
                href={g.folder ? formatCode({ view: "overview", repo: here.repo, ref: here.ref || "HEAD", path: join(here.path, g.name) }) : blobHref(here, join(here.path, g.name))}
                className="flex items-center gap-1.5 hover:underline"
              >
                {g.folder ? <Folder className="size-3.5 text-[var(--tone-blue)]" /> : <File className="text-muted-foreground size-3.5" />}
                <span className="truncate">{g.name}</span>
              </a>
            </td>
            <td className="w-[38%] py-1.5">
              <div className="bg-muted h-1.5 overflow-hidden rounded-full">
                <div className="h-full rounded-full bg-[var(--tone-blue)]" style={{ width: `${total ? (g.lines / total) * 100 : 0}%` }} />
              </div>
            </td>
            <td className="text-muted-foreground py-1.5 pl-2 text-right font-mono text-[11px] whitespace-nowrap">{num(g.lines)}</td>
            <td className="text-muted-foreground py-1.5 pl-2 text-right font-mono text-[11px] whitespace-nowrap">{g.folder ? `${g.files} files` : bytesText(g.size)}</td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}

const LANG_TONES = ["var(--tone-blue)", "var(--tone-teal)", "var(--brand-amber)", "var(--tone-violet)", "var(--tone-green)", "var(--tone-red)"];

function LangMix({ langs, total }: { langs: ReturnType<typeof languageMix>; total: number }) {
  const top = langs.slice(0, 6);
  const rest = langs.slice(6).reduce((n, l) => n + l.lines, 0);
  return (
    <div className="space-y-3">
      <div className="flex h-2.5 overflow-hidden rounded-full">
        {top.map((l, i) => (
          <div key={l.lang} style={{ width: `${total ? (l.lines / total) * 100 : 0}%`, background: LANG_TONES[i] }} title={l.lang} />
        ))}
        {rest ? <div className="bg-muted-foreground/30" style={{ width: `${(rest / total) * 100}%` }} title="other" /> : null}
      </div>
      <ul className="space-y-1 text-[12.5px]">
        {top.map((l, i) => (
          <li key={l.lang} className="flex items-center gap-2">
            <span className="size-2 rounded-full" style={{ background: LANG_TONES[i] }} />
            <span className="flex-1 truncate">{l.lang}</span>
            <span className="text-muted-foreground font-mono text-[11px]">{l.files} files</span>
            <span className="w-20 text-right font-mono text-[11px]">{total ? ((l.lines / total) * 100).toFixed(1) : "0"}%</span>
          </li>
        ))}
      </ul>
    </div>
  );
}

// ── City ────────────────────────────────────────────────────────────────────

type Building = { path: string; x: number; y: number; h: number; lines: number; district: number };
type District = { name: string; folder: boolean; x: number; y: number; w: number; lines: number };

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
  const sets = [...folders.map((g) => ({ name: g.name, folder: true, files: by.get(g.name) ?? [] })), ...(loose.length ? [{ name: "(files here)", folder: false, files: loose }] : [])];
  const budget = Math.max(1, Math.floor(maxFiles / Math.max(1, sets.length)));
  const sides = sets.map((s) => Math.ceil(Math.sqrt(Math.min(s.files.length, budget))) + 1);
  const rowWidth = Math.max(8, Math.ceil(Math.sqrt(sides.reduce((n, s) => n + s * s, 0)) * 1.2));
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
    districts.push({ name: s.name, folder: s.folder, x: cx, y: cy, w: side, lines });
    [...s.files]
      .sort((a, b) => b.lines - a.lines)
      .slice(0, budget)
      .forEach((f, i) => {
        buildings.push({ path: f.path, x: cx + 0.5 + (i % (side - 1)), y: cy + 0.5 + Math.floor(i / (side - 1)), h: 0.25 + Math.sqrt(f.lines / maxLines) * 7, lines: f.lines, district: d });
      });
    cx += side + 1;
    rowH = Math.max(rowH, side);
  });
  return { districts, buildings, shown: buildings.length };
}

const ISO = { c: Math.cos(Math.PI / 6), s: Math.sin(Math.PI / 6) };
const iso = (x: number, y: number, z = 0) => [(x - y) * ISO.c, (x + y) * ISO.s - z] as const;
const pts = (p: (readonly [number, number])[]) => p.map(([a, b]) => `${a.toFixed(2)},${b.toFixed(2)}`).join(" ");

function City({ here }: { here: At }) {
  const { files, cut, error } = useFiles(here);
  const city = useMemo(() => (files ? layoutCity(files, here.path) : null), [files, here.path]);
  const [hover, setHover] = useState<Building | null>(null);
  if (error) return <Note>{error}</Note>;
  if (!city) return <Note>Walking the folders to build the city…</Note>;
  if (!city.buildings.length) return <Note>No files here.</Note>;
  const corners = city.districts.flatMap((d) => [iso(d.x, d.y), iso(d.x + d.w, d.y), iso(d.x, d.y + d.w), iso(d.x + d.w, d.y + d.w), iso(d.x, d.y, 8)]);
  const minX = Math.min(...corners.map((p) => p[0])) - 1;
  const maxX = Math.max(...corners.map((p) => p[0])) + 1;
  const minY = Math.min(...corners.map((p) => p[1])) - 1;
  const maxY = Math.max(...corners.map((p) => p[1])) + 1;
  const order = [...city.buildings].sort((a, b) => a.x + a.y - (b.x + b.y));
  const k = 0.8;
  return (
    <div className="flex h-full min-h-[480px] flex-col">
      <Title
        here={here}
        lens="City"
        aside={
          <span className="text-muted-foreground text-[12px]">
            {num(city.shown)} of {num(files!.length)} files · {city.districts.length} districts · height is √lines{cut ? " · first 400 folders" : ""}
          </span>
        }
      />
      <div className="bg-card relative min-h-0 flex-1 overflow-hidden rounded-xl border">
        <svg viewBox={`${minX} ${minY} ${maxX - minX} ${maxY - minY}`} className="h-full w-full" role="img" aria-label="The code as a city">
          {city.districts.map((d) => (
            <g key={d.name}>
              <polygon points={pts([iso(d.x, d.y), iso(d.x + d.w, d.y), iso(d.x + d.w, d.y + d.w), iso(d.x, d.y + d.w)])} fill="var(--muted)" stroke="var(--border)" strokeWidth={0.04} />
              <a href={d.folder ? formatCode({ view: "city", repo: here.repo, ref: here.ref || "HEAD", path: join(here.path, d.name) }) : undefined}>
                <text x={iso(d.x, d.y + d.w)[0]} y={iso(d.x, d.y + d.w)[1] + 0.9} fontSize={0.7} fill="var(--muted-foreground)" className="font-mono">
                  {d.name}
                </text>
              </a>
            </g>
          ))}
          {order.map((b) => {
            const x0 = b.x - k / 2;
            const y0 = b.y - k / 2;
            const top = [iso(x0, y0, b.h), iso(x0 + k, y0, b.h), iso(x0 + k, y0 + k, b.h), iso(x0, y0 + k, b.h)];
            const left = [iso(x0, y0 + k), iso(x0 + k, y0 + k), iso(x0 + k, y0 + k, b.h), iso(x0, y0 + k, b.h)];
            const right = [iso(x0 + k, y0), iso(x0 + k, y0 + k), iso(x0 + k, y0 + k, b.h), iso(x0 + k, y0, b.h)];
            const on = hover?.path === b.path;
            const tone = on ? "var(--brand-amber)" : LANG_TONES[b.district % LANG_TONES.length];
            return (
              <a key={b.path} href={blobHref(here, b.path)} onMouseEnter={() => setHover(b)} onMouseLeave={() => setHover(null)}>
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
    </div>
  );
}

// ── Security ────────────────────────────────────────────────────────────────

/** Files that name a project's dependencies, by name. Seen in the tree, not yet read. */
const MANIFESTS = new Set(["go.mod", "package.json", "Cargo.toml", "requirements.txt", "pyproject.toml", "Gemfile", "pom.xml", "build.gradle", "composer.json", "pubspec.yaml", "Package.swift", "mix.exs"]);

function Security({ here }: { here: At }) {
  const { months, now } = useMonths(here, here.path);
  const { files } = useFiles(here);
  const folders = useMemo(() => (files ? groupUnder(files, here.path).filter((g) => g.folder).slice(0, 16) : []), [files, here.path]);
  const manifests = useMemo(() => (files ?? []).filter((f) => MANIFESTS.has(f.path.split("/").pop() ?? "")), [files]);
  const u = months ? upkeep(months, now) : null;
  return (
    <div className="space-y-5">
      <Title here={here} lens="Security" aside={months ? <UpkeepPill months={months} now={now} /> : null} />
      <Card title="Upkeep" description="Is it looked after: a commit within 6 months is maintained, 6 to 18 slowing down, none in 18 not maintained.">
        {u ? (
          <p className="text-[13px]">
            <span className={cn("font-medium", u.state === "unmaintained" && "text-destructive", u.state === "slowing" && "text-warning", u.state === "active" && "text-success")}>
              {UPKEEP_TEXT[u.state]}.
            </span>{" "}
            {u.state === "unknown" ? "The lake has no commits for this path." : `Last commit ${u.idle} months ago; ${u.lastYear} commits in the last 12 months.`}
          </p>
        ) : (
          <Note>Reading the activity…</Note>
        )}
      </Card>
      <Card title="Folders" description="Upkeep per folder, from each folder's own activity." bodyClass="pb-2">
        {files ? (
          folders.length ? (
            <table className="w-full text-[12.5px]">
              <thead>
                <tr className={cn(EYEBROW, "text-left")}>
                  <th className="pb-1.5 font-normal">Folder</th>
                  <th className="pb-1.5 font-normal">Last 5 years</th>
                  <th className="pb-1.5 text-right font-normal">Last commit</th>
                  <th className="pb-1.5 text-right font-normal">Upkeep</th>
                </tr>
              </thead>
              <tbody>
                {folders.map((g) => (
                  <FolderUpkeep key={g.name} here={here} path={join(here.path, g.name)} name={g.name} />
                ))}
              </tbody>
            </table>
          ) : (
            <Note>No folders here.</Note>
          )
        ) : (
          <Note>Walking the folders…</Note>
        )}
      </Card>
      <div className="grid gap-5 lg:grid-cols-2">
        <Card title="Dependencies" description="Manifest files found in the tree.">
          {manifests.length ? (
            <ul className="mb-3 space-y-1 text-[12.5px]">
              {manifests.map((m) => (
                <li key={m.path}>
                  <a href={blobHref(here, m.path)} className="font-mono hover:underline">
                    {m.path}
                  </a>
                </li>
              ))}
            </ul>
          ) : files ? (
            <p className="text-muted-foreground mb-3 text-[12.5px]">No manifest files here.</p>
          ) : null}
          <NotYet what="The dependency list and versions" by="Comes with the dependencies table the lake will parse from these files." />
        </Card>
        <Card title="Known vulnerabilities">
          <NotYet what="Advisories against the dependencies" by="Comes with an advisory feed (OSV) joined to the dependencies table." />
        </Card>
      </div>
    </div>
  );
}

function FolderUpkeep({ here, path, name }: { here: At; path: string; name: string }) {
  const { months, error, now } = useMonths(here, path);
  const u = months ? upkeep(months, now) : null;
  return (
    <tr className="border-t">
      <td className="py-1.5 pr-2">
        <a href={formatCode({ view: "security", repo: here.repo, ref: here.ref || "HEAD", path })} className="flex items-center gap-1.5 hover:underline">
          <Folder className="size-3.5 text-[var(--tone-blue)]" />
          {name}
        </a>
      </td>
      <td className="w-[32%] py-1.5">{months ? <Bars months={months.slice(-60)} height={16} label={false} /> : null}</td>
      <td className="text-muted-foreground py-1.5 text-right font-mono text-[11px]">{u?.last !== undefined ? new Date(u.last).toISOString().slice(0, 7) : error ? "error" : months ? "—" : "…"}</td>
      <td className="py-1.5 pl-2 text-right">{u ? <Pill tone={UPKEEP_TONE[u.state]}>{UPKEEP_TEXT[u.state]}</Pill> : null}</td>
    </tr>
  );
}

// ── Query ───────────────────────────────────────────────────────────────────

/** Ask the lake. Today that is FindFiles (paths containing the text); RunQuery adds SQL over the tables. */
function Query({ here }: { here: At }) {
  const [text, setText] = useState("");
  const r = useFind(here, text, 200);
  return (
    <div className="space-y-5">
      <Title here={here} lens="Query" />
      <Card title="Find files" description="Paths that contain the text, from FindFiles.">
        <label className="relative block">
          <Search className="text-muted-foreground absolute top-1/2 left-3 size-4 -translate-y-1/2" />
          <input autoFocus value={text} onChange={(e) => setText(e.target.value)} placeholder="e.g. main.go, weave, _test" className={cn(FIELD, "pl-9")} aria-label="Find files" />
        </label>
        <div className="mt-3">
          {r.data ? (
            <>
              <p className="text-muted-foreground mb-2 text-[12px]">
                {num(Number(r.data.total))} {Number(r.data.total) === 1 ? "file" : "files"}
                {Number(r.data.total) > r.data.files.length ? `, the first ${r.data.files.length} shown` : ""}
              </p>
              <ul className="divide-y text-[12.5px]">
                {r.data.files.map((f) => (
                  <li key={f.path} className="flex items-center gap-2 py-1.5">
                    <File className="text-muted-foreground size-3.5" />
                    <a href={blobHref(here, f.path)} className="min-w-0 flex-1 truncate font-mono hover:underline">
                      {f.path}
                    </a>
                    <span className="text-muted-foreground font-mono text-[11px]">{f.kind}</span>
                  </li>
                ))}
              </ul>
            </>
          ) : (
            <Note>{r.error ?? "Asking the lake…"}</Note>
          )}
        </div>
      </Card>
      <Card title="SQL" description="One read-only SELECT or WITH over the lake's tables, from RunQuery. ⌘↵ runs it.">
        <Sql />
      </Card>
    </div>
  );
}

const FIRST_SQL = "SELECT count(*) AS commits FROM commits";
const cellText = (v: JsonValue) => (v === null ? "∅" : typeof v === "object" ? JSON.stringify(v) : String(v));

/** The SQL box: runs on ⌘↵ or the button, shows the first 1,000 rows; says so while RunQuery is not served. */
function Sql() {
  const [sql, setSql] = useState(FIRST_SQL);
  const [run, setRun] = useState<{ busy: boolean; out?: Awaited<ReturnType<typeof runQuery>>; error?: string; off?: boolean; ms?: number }>({ busy: false });
  const ctl = useRef<AbortController | null>(null);
  useEffect(() => () => ctl.current?.abort(), []);
  const go = () => {
    if (!sql.trim()) return;
    ctl.current?.abort();
    const c = (ctl.current = new AbortController());
    const t0 = performance.now();
    setRun((r) => ({ ...r, busy: true }));
    runQuery(sql, 1000, c.signal).then(
      (out) => !c.signal.aborted && setRun({ busy: false, out, ms: performance.now() - t0 }),
      (e: unknown) => !c.signal.aborted && setRun({ busy: false, off: unserved(e), error: e instanceof Error ? e.message : "failed" }),
    );
  };
  if (run.off) return <NotYet what="Queries over the lake's tables" by="Comes with RunQuery, asked of the lake on 2026-11-23; this ahto does not serve it yet." />;
  const out = run.out;
  return (
    <div className="space-y-3">
      <textarea
        value={sql}
        onChange={(e) => setSql(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) {
            e.preventDefault();
            go();
          }
        }}
        rows={4}
        spellCheck={false}
        aria-label="SQL"
        className={cn(FIELD, "h-auto py-2 font-mono text-[12.5px]")}
      />
      <div className="flex items-center gap-3">
        <button type="button" onClick={go} disabled={run.busy} className={outlineButton}>
          {run.busy ? "Running…" : "Run"}
        </button>
        {out ? (
          <span className="text-muted-foreground text-[12px]">
            {num(out.rows.length)} {out.rows.length === 1 ? "row" : "rows"}
            {out.truncated ? ", the first ones only" : ""} · {Math.round(run.ms ?? 0)} ms
          </span>
        ) : null}
      </div>
      {run.error ? <Note>{run.error}</Note> : null}
      {out ? (
        <div className="max-h-[50vh] overflow-auto rounded-md border">
          <table className="w-full text-left font-mono text-[12px]">
            <thead className="bg-muted/60 sticky top-0">
              <tr>
                {out.columns.map((c) => (
                  <th key={c} className="px-2 py-1.5 font-medium whitespace-nowrap">
                    {c}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {out.rows.map((row, i) => (
                <tr key={i} className="border-t">
                  {row.map((v, j) => (
                    <td key={j} className={cn("max-w-[28rem] truncate px-2 py-1", typeof v === "number" && "text-right")} title={cellText(v)}>
                      {cellText(v)}
                    </td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : null}
    </div>
  );
}

// ── Canvas ──────────────────────────────────────────────────────────────────

type Item = { id: string; kind: "note" | "file" | "folder"; x: number; y: number; text: string };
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
    setItems((xs) => [...xs, { id: `${Date.now().toString(36)}${Math.random().toString(36).slice(2, 6)}`, kind, text, x: 24 + (xs.length % 6) * 28, y: 24 + (xs.length % 6) * 28 }]);
  const move = (e: RPointerEvent) => {
    const d = drag.current;
    const r = area.current?.getBoundingClientRect();
    if (!d || !r) return;
    setItems((xs) => xs.map((i) => (i.id === d.id ? { ...i, x: Math.max(0, e.clientX - r.left - d.dx), y: Math.max(0, e.clientY - r.top - d.dy) } : i)));
  };
  return (
    <div className="flex h-full min-h-[480px] flex-col">
      <Title
        here={here}
        lens="Canvas"
        aside={
          <div className="flex flex-wrap items-center gap-2">
            <button type="button" className={outlineButton} onClick={() => add("note", "")}>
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
              <input value={pin} onChange={(e) => setPin(e.target.value)} placeholder="path to pin" className={cn(FIELD, "h-8 w-52 font-mono text-[12px]")} aria-label="Path to pin" />
              <button type="submit" className={outlineButton}>
                <Pin /> Pin
              </button>
            </form>
          </div>
        }
      />
      <div
        ref={area}
        className="bg-card relative min-h-0 flex-1 overflow-auto rounded-xl border [background-image:radial-gradient(var(--border)_1px,transparent_1px)] [background-size:20px_20px]"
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
            className={cn("bg-background absolute w-56 rounded-lg border shadow-sm select-none", i.kind === "note" && "border-[var(--brand-amber)]/50 bg-[var(--brand-amber)]/5")}
            style={{ left: i.x, top: i.y }}
          >
            <div
              className="text-muted-foreground flex h-7 cursor-grab items-center gap-1.5 border-b px-2 text-[11px] active:cursor-grabbing"
              onPointerDown={(e) => {
                const box = (e.currentTarget.parentElement as HTMLElement).getBoundingClientRect();
                drag.current = { id: i.id, dx: e.clientX - box.left, dy: e.clientY - box.top };
              }}
            >
              {i.kind === "note" ? <StickyNote className="size-3" /> : i.kind === "file" ? <File className="size-3" /> : <Folder className="size-3" />}
              <span className="flex-1 uppercase tracking-[0.1em]">{i.kind}</span>
              <button type="button" aria-label="Remove" className="hover:text-destructive" onClick={() => setItems((xs) => xs.filter((x) => x.id !== i.id))}>
                <Trash2 className="size-3" />
              </button>
            </div>
            {i.kind === "note" ? (
              <textarea
                value={i.text}
                onChange={(e) => setItems((xs) => xs.map((x) => (x.id === i.id ? { ...x, text: e.target.value } : x)))}
                placeholder="Write a note…"
                className="block h-24 w-full resize-none bg-transparent p-2 text-[12.5px] outline-none"
              />
            ) : (
              <a
                href={i.kind === "file" ? blobHref(here, i.text) : formatCode({ view: "tree", repo: here.repo, ref: here.ref || "HEAD", path: i.text })}
                className="block truncate p-2 font-mono text-[12px] hover:underline"
                title={i.text}
              >
                {i.text || here.repo}
              </a>
            )}
          </div>
        ))}
      </div>
    </div>
  );
}
