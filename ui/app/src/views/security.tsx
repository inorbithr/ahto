// The Security posture lens (atlas/prd/0002-ahto-ui-code-browser.md, chunk 49): six questions about a repo
// at the chosen commit, each answered from the lake or marked as not checked yet. Live today: is it
// maintained (SourceService.GetUpkeep, the folders from one StreamActivity) and what it depends on (the
// manifest files in the tree, by ecosystem). Known vulnerabilities, affected commits, risky code and the
// advisory data come with ahto's SecurityService (RFC 0009) and stay "not checked yet" until it answers.
// People are shown by name only: GetUpkeep carries emails and they never reach the page.
import { timestampMs } from "@bufbuild/protobuf/wkt";
import { cn } from "@inorbithr/ui/frame/cn";
import { Fragment, useMemo, useRef, useState, type ReactNode, type RefObject } from "react";
import { useLoad } from "../api.ts";
import { formatCode } from "../code-route.ts";
import { usePlay } from "../playback.ts";
import { Avatar, Dot, GRID, Note, Panel, Planned } from "../parts.tsx";
import { busFactor, changeMap, ecosystems, foldersLine, heatLevel, people, type Ecosystem, type Person } from "../security-data.ts";
import { getUpkeep, streamActivity, type ActivityBucket } from "../source.ts";
import { groupUnder, stepsBetween, upkeep, upkeepState, UPKEEP_TEXT, type Month, type UpkeepState } from "../workbench-data.ts";
import { blobHref, COLUMN, Frame, join, num, SPLIT, useFiles } from "./lenses.tsx";
import { Bars, dayText, monthsOf, monthsText, monthText, NotYet, UPKEEP_DOT, upkeepWhy, UpkeepPill, useMonths, type At } from "./workbench.tsx";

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

const TONE_TEXT: Record<UpkeepState, string> = {
  active: "text-success",
  slowing: "text-warning",
  unmaintained: "text-destructive",
  unknown: "text-muted-foreground",
};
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
const scrollTo = (r: RefObject<HTMLDivElement | null>) => r.current?.scrollIntoView({ behavior: "smooth", block: "start" });

/** One of the page's live questions, with the lake's answer; opens its panel below. */
function Question({
  q,
  answer,
  tone,
  sub,
  onOpen,
}: {
  q: string;
  answer: ReactNode;
  tone?: string;
  sub: ReactNode;
  onOpen?: () => void;
}) {
  const body = (
    <>
      <span className="text-muted-foreground text-[11.5px] font-medium">{q}</span>
      <span className={cn("text-[17px] leading-tight font-semibold", tone)}>{answer}</span>
      <span className="text-muted-foreground text-[12px] text-pretty">{sub}</span>
    </>
  );
  const box = "bg-card flex min-w-0 flex-col gap-1.5 rounded-xl border px-3.5 py-3 text-left";
  return onOpen ? (
    <button type="button" onClick={onOpen} className={cn(box, "hover:border-foreground/30 transition-colors")}>
      {body}
    </button>
  ) : (
    <div className={box}>{body}</div>
  );
}

/** The checks ahto's SecurityService will answer (atlas/rfc/0009), shown slim until each is live. */
const COMING = [
  { q: "Known vulnerabilities", sub: "OSV advisories on the dependencies, with KEV, EPSS and the fixing version" },
  { q: "Is this commit affected?", sub: "whether the commit that introduced an advisory is here and its fix is not" },
  { q: "Risky code", sub: "committed secrets (masked), dangerous calls and sensitive files, by line" },
  { q: "Advisory data", sub: "OSV, CISA KEV and EPSS kept in the lake, with the last sync" },
];

function Coming({ q, sub }: { q: string; sub: string }) {
  return (
    <div className="flex min-w-0 flex-col gap-1 rounded-lg border border-dashed px-3 py-2">
      <span className="text-muted-foreground flex items-center justify-between gap-2 text-[12px] font-medium">
        {q}
        <Planned>coming</Planned>
      </span>
      <span className="text-muted-foreground text-[11.5px] leading-snug text-pretty">{sub}</span>
    </div>
  );
}

export default function Security({ here }: { here: At }) {
  const { months, now } = useMonths(here, here.path);
  const { files, cut, cutText } = useFiles(here);
  const up = useUpkeep(here);
  const folders = useMemo(() => (files ? groupUnder(files, here.path).filter((g) => g.folder).slice(0, 24) : []), [files, here.path]);
  const paths = useMemo(() => folders.map((g) => join(here.path, g.name)), [folders, here.path]);
  const fu = useFolderUpkeep(here, files ? paths : null, now);
  const eco = useMemo(() => (files ? ecosystems(files) : null), [files]);
  const manifests = eco?.reduce((n, e) => n + e.files.length, 0) ?? 0;
  const upkeepRef = useRef<HTMLDivElement>(null);
  const depsRef = useRef<HTMLDivElement>(null);

  const state: UpkeepState | null = up.data ? (up.data.last === undefined ? "unknown" : upkeepState(up.data.idle)) : null;
  const where = here.path ? `${here.path}/` : "this repository";
  const own = eco?.map((e) => ({ name: e.name, n: e.files.length - e.aside })).filter((e) => e.n > 0) ?? [];

  return (
    <Frame
      here={here}
      lens="Security posture"
      badge={months ? <UpkeepPill months={months} now={now} /> : null}
      meta={files ? `${num(folders.length)} folders · ${num(manifests)} manifests · ${num(files.length)} files` : null}
    >
      <div className="grid gap-3 sm:grid-cols-2">
        <Question
          q="Is it maintained?"
          answer={up.error ? "Could not ask" : state ? UPKEEP_TEXT[state] : "Reading…"}
          tone={state ? TONE_TEXT[state] : undefined}
          sub={
            up.error
              ? up.error
              : !up.data
                ? "GetUpkeep for this path"
                : up.data.last === undefined
                  ? "the lake has no commits for this path"
                  : `last change ${dayText(up.data.last)}, ${monthsText(up.data.idle)} ago · ${num(up.data.active.length)} of ${num(up.data.authors)} people active this year`
          }
          onOpen={() => scrollTo(upkeepRef)}
        />
        <Question
          q="What does it depend on?"
          answer={!eco ? "Reading…" : own.length ? own.map((e) => e.name).join(", ") : eco.length ? "Only fixtures" : "No manifests"}
          sub={
            !eco
              ? "the manifest files in the tree"
              : eco.length
                ? `${num(manifests)} manifest ${manifests === 1 ? "file" : "files"}${cut ? ` in ${cutText}` : ""} · packages and versions not read yet`
                : `no dependency manifest under ${where}`
          }
          onOpen={() => scrollTo(depsRef)}
        />
      </div>
      <div className="grid gap-2 sm:grid-cols-2 2xl:grid-cols-4">
        {COMING.map((c) => (
          <Coming key={c.q} q={c.q} sub={c.sub} />
        ))}
      </div>
      <div className={SPLIT}>
        <div className={COLUMN}>
          <div ref={upkeepRef} className="scroll-mt-14">
            <UpkeepPanel up={up} state={state} months={months} where={where} />
          </div>
        </div>
        <div className={COLUMN}>
          <div ref={depsRef} className="scroll-mt-14">
            <DependenciesPanel here={here} eco={eco} cutText={cut ? cutText : ""} where={where} />
          </div>
        </div>
      </div>
      <FoldersPanel here={here} folders={folders} paths={paths} per={fu?.per ?? null} reading={!files} />
      {fu && fu.map.max > 0 ? <ChangeMap names={folders.map((g) => g.name)} map={fu.map} now={now} /> : null}
    </Frame>
  );
}

function UpkeepPanel({
  up,
  state,
  months,
  where,
}: {
  up: ReturnType<typeof useUpkeep>;
  state: UpkeepState | null;
  months: Month[] | null;
  where: string;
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
          <dl className="grid grid-cols-2 gap-x-4 gap-y-2 text-[12px] sm:grid-cols-3">
            <Fact k="Last change" v={d.last !== undefined ? dayText(d.last) : DASH} />
            <Fact k="Without a change" v={d.last !== undefined ? monthsText(d.idle) : DASH} />
            <Fact k="Commits, 12 mo" v={lastYear === null ? DASH : num(lastYear)} />
            <Fact k="People in all" v={num(d.authors)} />
            <Fact k="Bus factor, 12 mo" v={bus.n ? `${num(bus.n)} of ${num(d.active.length)}` : DASH} />
            <Fact k="Judged at" v={dayText(d.asOf)} />
          </dl>
          {months?.some((m) => m.commits) ? <Activity months={months} /> : null}
          {d.active.length ? (
            <div className="flex flex-col gap-1.5">
              <span className="text-muted-foreground flex items-baseline justify-between gap-2 text-[11px] font-semibold tracking-[0.06em] uppercase">
                Still changing it
                <span className="font-normal tracking-normal normal-case">share of {num(bus.total)} commits, 12 months</span>
              </span>
              <ul className="flex flex-col">
                {shown.map((p) => (
                  <PersonRow key={p.name} p={p} share={p.commits / bus.total} />
                ))}
              </ul>
              {d.active.length > shown.length ? (
                <span className="text-muted-foreground text-[12px]">and {num(d.active.length - shown.length)} more</span>
              ) : null}
                  {d.active.length === 1 && d.authors > 1 ? (
                <span className="text-muted-foreground text-[12px] text-pretty">
                  One person carries all of this year's changes: if they stop, so does the upkeep.
                </span>
              ) : bus.n === 1 && d.active.length > 1 ? (
                <span className="text-muted-foreground text-[12px] text-pretty">
                  {shown[0].name} made {Math.round(bus.top * 100)}% of this year's changes: the upkeep rests on one person.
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

/** One person still changing the path: their share of the year's commits as a bar, the count written. */
function PersonRow({ p, share }: { p: Person; share: number }) {
  const pct = Math.round(share * 100);
  return (
    <li className="flex items-center gap-2 border-t py-1.5 text-[12.5px] first:border-t-0">
      <Avatar name={p.name} size={20} />
      <span className="min-w-0 flex-1 truncate">{p.name}</span>
      <span className="bg-muted hidden h-1.5 w-20 overflow-hidden rounded-full sm:block" title={`${pct}% of the commits`}>
        <span className="bg-foreground/60 block h-full rounded-full" style={{ width: `${Math.max(share * 100, 2)}%` }} />
      </span>
      <span className="text-muted-foreground w-9 text-right font-mono text-[12px]">{pct}%</span>
      <span className="text-muted-foreground font-mono text-[12px]">{num(p.commits)}</span>
      <span className="text-muted-foreground hidden w-[92px] text-right font-mono text-[11.5px] sm:inline">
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
                <th className={cn(GRID.th, "hidden text-right sm:table-cell")}>Lines</th>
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
                    <td className={cn(GRID.td, GRID.mono, "hidden text-right sm:table-cell")}>{num(g.lines)}</td>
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
      <div className="grid grid-cols-[minmax(0,1fr)_2.5rem] items-center gap-x-3 gap-y-[3px] px-3.5 pt-1 pb-3 sm:grid-cols-[minmax(0,13rem)_minmax(0,1fr)_3.5rem]" onMouseLeave={() => setTip(null)}>
        {names.map((name, i) => (
          <Fragment key={name}>
            <span className="text-muted-foreground col-span-2 truncate pt-1 font-mono text-[11.5px] sm:col-span-1 sm:pt-0">{name}/</span>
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
        <span className="hidden sm:block" />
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
        <span className="min-w-0 flex-1 basis-full truncate font-mono sm:basis-0" data-tip aria-live="polite">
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
