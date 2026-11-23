// The Developer workbench (atlas/prd/0002-ahto-ui-code-browser.md, "Developer workbench", design canvas v19):
// a lens rail, the folder tree, the lens in the middle, an inspector on the right, the time bar (commits per
// month from GetActivity) and a status bar, around every page of a repository. Written for ahto on 2026-11-23.
//
// The code browser's own views (folder, file, history, commit: views/code.tsx) are the Code and History
// lenses, unchanged; the Overview, City, Security, Query and Canvas lenses are in views/lenses.tsx. Every
// number comes from the lake; what it does not hold yet says so ("not in the lake yet").
import { timestampMs } from "@bufbuild/protobuf/wkt";
import { cn } from "@inorbithr/ui/frame/cn";
import {
  Building2,
  ChevronRight,
  Code,
  Database,
  File,
  Folder,
  FolderOpen,
  GitCommitHorizontal,
  History,
  LayoutDashboard,
  Search,
  ShieldCheck,
  Shapes,
} from "lucide-react";
import {
  lazy,
  Suspense,
  useCallback,
  useEffect,
  useMemo,
  useState,
  type ReactNode,
} from "react";
import { useLoad } from "../api.ts";
import {
  formatCode,
  parentsOf,
  parseCode,
  shortRef,
  type AtRoute,
  type CodeRoute,
} from "../code-route.ts";
import { bytesText } from "../format.ts";
import { useNow } from "../pages.tsx";
import { Dot, EYEBROW, Note, Pill } from "../parts.tsx";
import {
  commitOf,
  findFiles,
  getActivity,
  getFile,
  getTree,
  listRepositories,
  sortEntries,
} from "../source.ts";
import {
  fillMonths,
  upkeep,
  UPKEEP_TEXT,
  type Month,
} from "../workbench-data.ts";
import { CodePage, linesText, useSourceLoad } from "./code.tsx";

const Lenses = lazy(() => import("./lenses.tsx"));

/** `#/code/...`: the repositories as before; anything at a repository inside the workbench. */
export function WorkbenchPage({ rest }: { rest: string }) {
  const route = parseCode(rest);
  if (!route || route.view === "repos")
    return (
      <div className="h-full overflow-auto">
        <div className="mx-auto w-full max-w-6xl px-6 py-6">
          <CodePage rest={rest} />
        </div>
      </div>
    );
  return <Workbench route={route} rest={rest} />;
}

/** Where the workbench is: the repository, the ref as typed ("" is the default branch), and the path. */
export type At = { repo: string; ref: string; path: string; commit: string };

/** The ref and path of any route at a repository; a commit page is the root at that commit. */
const placeOf = (r: Exclude<CodeRoute, { view: "repos" }>) =>
  r.view === "commit" ? { ref: r.id, path: "" } : { ref: r.ref, path: r.path };

/** The folder a path names, or holds it when it is a file. */
export const folderOf = (r: CodeRoute) =>
  r.view === "blob"
    ? (parentsOf(r.path).at(-1) ?? "")
    : r.view === "repos" || r.view === "commit"
      ? ""
      : r.path;

type LensId =
  "overview" | "code" | "history" | "query" | "city" | "security" | "canvas";
const RAIL: { id: LensId; label: string; icon: ReactNode; hint: string }[] = [
  {
    id: "overview",
    label: "Overview",
    icon: <LayoutDashboard />,
    hint: "Size, pulse, upkeep and people of this repository",
  },
  {
    id: "code",
    label: "Code",
    icon: <Code />,
    hint: "Folders and files at this ref",
  },
  {
    id: "history",
    label: "History",
    icon: <History />,
    hint: "The commits that changed this path",
  },
  {
    id: "query",
    label: "Query",
    icon: <Database />,
    hint: "Ask the lake: find files now, SQL when RunQuery lands",
  },
  {
    id: "city",
    label: "City",
    icon: <Building2 />,
    hint: "The code as a city: a district per folder, a building per file",
  },
  {
    id: "security",
    label: "Security",
    icon: <ShieldCheck />,
    hint: "Upkeep, dependencies and known vulnerabilities",
  },
  {
    id: "canvas",
    label: "Canvas",
    icon: <Shapes />,
    hint: "Your board: pin files, folders and notes",
  },
];

const lensOf = (view: CodeRoute["view"]): LensId =>
  view === "tree" || view === "blob"
    ? "code"
    : view === "commits" || view === "commit"
      ? "history"
      : view === "repos"
        ? "overview"
        : view;

/** The address of a lens at the same ref and path. Code keeps a file open; the others look at its folder. */
function lensHref(
  id: LensId,
  repo: string,
  ref: string,
  route: CodeRoute,
): string {
  const path = folderOf(route);
  if (id === "code")
    return route.view === "blob"
      ? formatCode({ ...route, lines: undefined })
      : formatCode({ view: "tree", repo, ref: ref || "HEAD", path });
  if (id === "history")
    return formatCode({
      view: "commits",
      repo,
      ref: ref || "HEAD",
      path: route.view === "blob" ? route.path : path,
    });
  return formatCode({
    view: id,
    repo,
    ref: id === "overview" && !ref && !path ? "" : ref || "HEAD",
    path,
  });
}

function Workbench({
  route,
  rest,
}: {
  route: Exclude<CodeRoute, { view: "repos" }>;
  rest: string;
}) {
  const { repo } = route;
  const { ref, path } = placeOf(route);
  const at = ref || "HEAD";
  const head = useSourceLoad(() => commitOf(repo, at), `${repo}\u0000${at}`);
  const commit = head.data ?? "";
  const lens = lensOf(route.view);
  const here: At = { repo, ref, path, commit };
  const go = useCallback(
    (id: LensId) =>
      (location.hash = lensHref(id, repo, ref, route).replace(/^#/, "")),
    [repo, ref, route],
  );
  const keys = useWorkbenchKeys(go);

  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex min-h-0 flex-1">
        <nav
          aria-label="Lenses"
          className="bg-card/40 flex w-12 shrink-0 flex-col items-center gap-1 border-r py-2"
        >
          {RAIL.map((l) => (
            <a
              key={l.id}
              href={lensHref(l.id, repo, ref, route)}
              title={`${l.label}: ${l.hint} (⌥${RAIL.indexOf(l) + 1})`}
              aria-label={l.label}
              aria-current={lens === l.id ? "page" : undefined}
              className={cn(
                "text-muted-foreground hover:bg-accent hover:text-foreground flex size-9 items-center justify-center rounded-lg transition-colors [&_svg]:size-[18px]",
                lens === l.id &&
                  "bg-accent text-foreground shadow-[inset_2px_0_0_var(--brand-amber)]",
              )}
            >
              {l.icon}
            </a>
          ))}
        </nav>
        <aside
          aria-label="Files"
          className="hidden w-64 shrink-0 flex-col border-r lg:flex"
        >
          <div className="flex h-9 shrink-0 items-center justify-between border-b px-3">
            <span className={EYEBROW}>Files</span>
            {commit ? (
              <Pill title={`${at} is commit ${commit}`}>{shortRef(at)}</Pill>
            ) : null}
          </div>
          <div className="min-h-0 flex-1 overflow-auto py-1">
            {commit ? (
              <TreePanel here={here} route={route} lens={lens} />
            ) : head.error ? (
              <Note>{head.error}</Note>
            ) : null}
          </div>
        </aside>
        <main className="min-w-0 flex-1 overflow-auto">
          <div
            className={
              lens === "code" || lens === "history"
                ? "mx-auto max-w-6xl px-6 py-5"
                : "h-full"
            }
          >
            {lens === "code" || lens === "history" ? (
              <CodePage rest={rest} />
            ) : !commit ? (
              <Note>{head.error ?? "Resolving the ref…"}</Note>
            ) : (
              <Suspense fallback={<Note>Loading the lens…</Note>}>
                <Lenses lens={lens} here={here} />
              </Suspense>
            )}
          </div>
        </main>
        <aside
          aria-label="Inspector"
          className="hidden w-80 shrink-0 overflow-auto border-l xl:block"
        >
          {commit ? <Inspector here={here} route={route} /> : null}
        </aside>
      </div>
      {commit ? <TimeBar here={here} /> : null}
      <StatusBar here={here} lens={lens} />
      {keys.finding && commit ? (
        <GoToFile here={here} onClose={keys.close} />
      ) : null}
    </div>
  );
}

// ── The folder tree ─────────────────────────────────────────────────────────

/** The repository's folders, opened one at a time (GetTree per folder, kept). The folders above where you
 *  are start open. A folder's name goes to that folder in the lens you are in; a file opens in Code. */
function TreePanel({
  here,
  route,
  lens,
}: {
  here: At;
  route: CodeRoute;
  lens: LensId;
}) {
  const [open, setOpen] = useState<Set<string>>(
    () => new Set([...parentsOf(here.path), here.path]),
  );
  useEffect(
    () => setOpen((o) => new Set([...o, ...parentsOf(here.path), here.path])),
    [here.path],
  );
  const toggle = (p: string) =>
    setOpen((o) => {
      const n = new Set(o);
      if (n.has(p)) n.delete(p);
      else n.add(p);
      return n;
    });
  const folderHref = (p: string) =>
    lens === "code" || lens === "history"
      ? formatCode({
          view: lens === "code" ? "tree" : "commits",
          repo: here.repo,
          ref: here.ref || "HEAD",
          path: p,
        })
      : formatCode({
          view: lens,
          repo: here.repo,
          ref: here.ref || "HEAD",
          path: p,
        });
  const current =
    route.view === "blob" || route.view === "tree" || route.view === "commits"
      ? route.path
      : folderOf(route);
  return (
    <FolderNode
      here={here}
      dir=""
      depth={0}
      open={open}
      toggle={toggle}
      folderHref={folderHref}
      current={current}
    />
  );
}

function FolderNode(props: {
  here: At;
  dir: string;
  depth: number;
  open: Set<string>;
  toggle: (p: string) => void;
  folderHref: (p: string) => string;
  current: string;
}) {
  const { here, dir, depth, open, toggle, folderHref, current } = props;
  const t = useLoad(
    () => getTree(here.repo, here.commit, dir),
    `${here.repo}\u0000${here.commit}\u0000${dir}`,
  );
  if (!t.data)
    return t.error ? (
      <div className="text-destructive px-3 py-1 text-[12px]">{t.error}</div>
    ) : null;
  const pad = { paddingLeft: 8 + depth * 12 };
  return (
    <ul
      role={depth ? "group" : "tree"}
      aria-label={depth ? undefined : "Folders and files"}
    >
      {sortEntries(t.data.entries).map((e) => {
        const folder = e.kind === "tree";
        const isOpen = folder && open.has(e.path);
        const active = current === e.path;
        return (
          <li
            key={e.path}
            role="treeitem"
            aria-expanded={folder ? isOpen : undefined}
            aria-selected={active}
          >
            <div
              className={cn(
                "group flex h-7 items-center gap-1 pr-2 text-[12.5px]",
                active ? "bg-accent text-foreground" : "hover:bg-accent/60",
              )}
              style={pad}
            >
              {folder ? (
                <button
                  type="button"
                  onClick={() => toggle(e.path)}
                  aria-label={isOpen ? `Close ${e.name}` : `Open ${e.name}`}
                  className="text-muted-foreground hover:text-foreground flex size-4 items-center justify-center"
                >
                  <ChevronRight
                    className={cn(
                      "size-3.5 transition-transform",
                      isOpen && "rotate-90",
                    )}
                  />
                </button>
              ) : (
                <span className="size-4" />
              )}
              <a
                href={
                  folder
                    ? folderHref(e.path)
                    : formatCode({
                        view: "blob",
                        repo: here.repo,
                        ref: here.ref || "HEAD",
                        path: e.path,
                      })
                }
                onClick={folder && !isOpen ? () => toggle(e.path) : undefined}
                className="flex min-w-0 flex-1 items-center gap-1.5"
                title={e.path}
              >
                {folder ? (
                  isOpen ? (
                    <FolderOpen className="size-3.5 shrink-0 text-[var(--tone-blue)]" />
                  ) : (
                    <Folder className="size-3.5 shrink-0 text-[var(--tone-blue)]" />
                  )
                ) : (
                  <File className="text-muted-foreground size-3.5 shrink-0" />
                )}
                <span className="truncate">{e.name}</span>
              </a>
              {!folder && e.lines !== undefined ? (
                <span className="text-muted-foreground/70 font-mono text-[10.5px] tabular-nums">
                  {Number(e.lines)}
                </span>
              ) : null}
            </div>
            {isOpen ? (
              <FolderNode {...props} dir={e.path} depth={depth + 1} />
            ) : null}
          </li>
        );
      })}
    </ul>
  );
}

// ── The inspector ───────────────────────────────────────────────────────────

/** Facts about where you are: a file's size, lines, flags, owners and co-changes; a folder's activity and
 *  upkeep. Owners and co-changes are empty until the lake holds the changes table. */
function Inspector({ here, route }: { here: At; route: CodeRoute }) {
  const file = route.view === "blob" ? route.path : "";
  const path = file || folderOf(route);
  return (
    <div>
      <Sec title="Inspector">
        <p
          className="truncate font-mono text-[12.5px]"
          title={path || here.repo}
        >
          {path || here.repo}
        </p>
      </Sec>
      {file ? <FileFacts here={here} path={file} /> : null}
      <PathPulse here={here} path={path} />
    </div>
  );
}

/** One inspector section, the design canvas's `.sec` (v19): 14px by 16px, a rule below, a small-caps head. */
function Sec({
  title,
  aside,
  children,
}: {
  title: string;
  aside?: ReactNode;
  children: ReactNode;
}) {
  return (
    <section className="border-b px-4 py-3.5">
      <div className="mb-2.5 flex min-h-5 items-center justify-between gap-2">
        <h3 className="text-muted-foreground text-[10.5px] font-semibold tracking-[0.09em] uppercase">
          {title}
        </h3>
        {aside}
      </div>
      {children}
    </section>
  );
}

/** Labels and values on a 96px column, 7px apart: the design canvas's `.kv`. */
function Kv({ rows }: { rows: [string, ReactNode][] }) {
  return (
    <dl className="grid grid-cols-[96px_1fr] gap-x-2 gap-y-[7px] text-[12.5px]">
      {rows.map(([k, v]) => (
        <div key={k} className="contents">
          <dt className="text-muted-foreground">{k}</dt>
          <dd className="min-w-0 truncate font-mono text-[12px]">{v}</dd>
        </div>
      ))}
    </dl>
  );
}

/** Shown where the lake has no data for a section yet, with what will fill it. */
export function NotYet({ what, by }: { what: string; by: string }) {
  return (
    <p className="text-muted-foreground rounded-lg border border-dashed px-3 py-2.5 text-[12px] text-pretty">
      {what}: not in the lake yet.{" "}
      <span className="text-muted-foreground/80">{by}</span>
    </p>
  );
}

function FileFacts({ here, path }: { here: At; path: string }) {
  const f = useLoad(
    () => getFile(here.repo, here.commit, path),
    `${here.repo}\u0000${here.commit}\u0000${path}`,
  );
  const e = f.data?.entry;
  if (!f.data) return f.error ? <Note>{f.error}</Note> : null;
  const flags = e
    ? (
        ["vendored", "generated", "test", "documentation", "binary"] as const
      ).filter((k) => e[k])
    : [];
  const rows: [string, ReactNode][] = [];
  if (e?.size !== undefined) rows.push(["Size", bytesText(Number(e.size))]);
  if (e?.lines !== undefined) rows.push(["Lines", linesText(e.lines)]);
  if (e?.language) rows.push(["Language", e.language]);
  if (e)
    rows.push(
      ["Mode", e.mode],
      ["Blob", <span title={e.oid}>{e.oid.slice(0, 12)}</span>],
    );
  if (e?.lastChange?.authorTime)
    rows.push([
      "Last change",
      new Date(timestampMs(e.lastChange.authorTime)).toISOString().slice(0, 10),
    ]);
  return (
    <>
      <Sec title="File">
        <Kv rows={rows} />
        {flags.length ? (
          <div className="mt-2.5 flex flex-wrap gap-1">
            {flags.map((k) => (
              <Pill square key={k}>
                {k}
              </Pill>
            ))}
          </div>
        ) : null}
      </Sec>
      <Sec title="Owners">
        {f.data.owners.length ? (
          <ul className="space-y-1 text-[12.5px]">
            {f.data.owners.map((o) => (
              <li
                key={o.email || o.name}
                className="flex justify-between gap-2"
              >
                <span className="truncate">{o.name}</span>
                <span className="text-muted-foreground font-mono text-[11px]">
                  {Number(o.commits)}
                </span>
              </li>
            ))}
          </ul>
        ) : (
          <NotYet
            what="Who changed this file"
            by="Comes with the changes table and ListAuthors."
          />
        )}
      </Sec>
      <Sec title="Changes with">
        {f.data.coChanges.length ? (
          <ul className="space-y-1 text-[12.5px]">
            {f.data.coChanges.map((c) => (
              <li key={c.path} className="flex justify-between gap-2">
                <a
                  className="truncate hover:underline"
                  href={formatCode({
                    view: "blob",
                    repo: here.repo,
                    ref: here.ref || "HEAD",
                    path: c.path,
                  })}
                >
                  {c.path}
                </a>
                <span className="text-muted-foreground font-mono text-[11px]">
                  {Number(c.commits)}
                </span>
              </li>
            ))}
          </ul>
        ) : (
          <NotYet
            what="Files changed together"
            by="Comes with the changes table."
          />
        )}
      </Sec>
    </>
  );
}

/** The months of a path's activity to now, from GetActivity. Shared by the inspector, the time bar and Overview. */
export function useMonths(here: At, path: string) {
  const now = useNow();
  const a = useLoad(
    () => getActivity(here.repo, here.commit, path, "month"),
    `${here.repo}\u0000${here.commit}\u0000${path}\u0000month`,
  );
  const months = useMemo(
    () => (a.data ? monthsOf(a.data, now) : null),
    [a.data, now],
  );
  return { months, error: a.error, now };
}

/** GetActivity's buckets as continuous months to `now`. */
export const monthsOf = (
  buckets: Awaited<ReturnType<typeof getActivity>>,
  now: number,
) =>
  fillMonths(
    buckets.map((b) => ({
      start: b.start ? timestampMs(b.start) : 0,
      commits: Number(b.commits),
      authors: Number(b.authors),
    })),
    now,
  );

export const UPKEEP_TONE = {
  active: "live",
  slowing: "warn",
  unmaintained: "bad",
  unknown: "muted",
} as const;

/** Is it looked after: the upkeep pill with its reason. */
export function UpkeepPill({ months, now }: { months: Month[]; now: number }) {
  const u = upkeep(months, now);
  const why =
    u.state === "unknown"
      ? "No commits found for this path in the lake"
      : `Last commit ${u.idle} ${u.idle === 1 ? "month" : "months"} ago; ${u.lastYear} in the last 12 months. Maintained: a commit within 6 months; slowing: 6 to 18; not maintained: none in 18.`;
  return (
    <Pill square tone={UPKEEP_TONE[u.state]} title={why}>
      {UPKEEP_TEXT[u.state]}
    </Pill>
  );
}

function PathPulse({ here, path }: { here: At; path: string }) {
  const { months, error, now } = useMonths(here, path);
  if (error) return <Note>{error}</Note>;
  if (!months) return null;
  const u = upkeep(months, now);
  const total = months.reduce((n, m) => n + m.commits, 0);
  const rows: [string, ReactNode][] = [["Commits", total.toLocaleString("en")]];
  if (u.last !== undefined)
    rows.push(["Last active", new Date(u.last).toISOString().slice(0, 7)]);
  if (u.state !== "unknown") rows.push(["Idle", `${u.idle} mo`]);
  rows.push(["Last 12 months", `${u.lastYear} commits`]);
  return (
    <Sec title="Upkeep" aside={<UpkeepPill months={months} now={now} />}>
      <Kv rows={rows} />
      {total ? (
        <div className="mt-3">
          <Bars months={months} height={36} />
        </div>
      ) : null}
    </Sec>
  );
}

/** Commits per month as bars 1px apart; a month without commits is a 2px stub (the design canvas's time
 *  bar, v19). The hovered month says its numbers, in a tip or through `onHover`. */
export function Bars({
  months,
  height,
  onHover,
}: {
  months: Month[];
  height: number;
  onHover?: (m: Month | null) => void;
}) {
  const [hover, setHover] = useState<number | null>(null);
  const max = Math.max(1, ...months.map((m) => m.commits));
  const h = hover === null ? null : months[hover];
  const pick = (i: number | null) => {
    setHover(i);
    onHover?.(i === null ? null : months[i]);
  };
  return (
    <div className="relative">
      <div
        className="flex items-end gap-px"
        style={{ height }}
        role="img"
        aria-label="Commits per month"
        onMouseLeave={() => pick(null)}
      >
        {months.map((m, i) => (
          <div
            key={m.start}
            className="flex h-full min-w-0 flex-1 items-end"
            onMouseEnter={() => pick(i)}
          >
            <div
              className={cn(
                "w-full rounded-[1px]",
                !m.commits
                  ? "bg-border"
                  : hover === i
                    ? "bg-[var(--brand-amber)]"
                    : "bg-[var(--tone-blue)]/80",
              )}
              style={{
                height: m.commits ? Math.max(3, (m.commits / max) * height) : 2,
              }}
            />
          </div>
        ))}
      </div>
      {!onHover && h ? (
        <div className="bg-popover text-popover-foreground pointer-events-none absolute -top-7 left-1/2 -translate-x-1/2 rounded-md border px-2 py-0.5 font-mono text-[11px] whitespace-nowrap shadow-sm">
          {monthLine(h)}
        </div>
      ) : null}
    </div>
  );
}

const monthLine = (m: Month) =>
  `${new Date(m.start).toISOString().slice(0, 7)} · ${m.commits} ${m.commits === 1 ? "commit" : "commits"} · ${m.authors} ${m.authors === 1 ? "author" : "authors"}`;

// ── The time bar and the status bar ─────────────────────────────────────────

/** Commits per month of the path you are at, from the first month to now, with the years marked and the
 *  marker at now. The design canvas's time bar (v19): a 150px label block, 38px bars, year segments, a Now
 *  chip. Moving through time needs the history the lake does not hold yet; until then the bar reads, it
 *  does not travel. */
function TimeBar({ here }: { here: At }) {
  const { months, error } = useMonths(here, here.path);
  const [hover, setHover] = useState<Month | null>(null);
  const years = useMemo(() => {
    const out: { y: number; n: number }[] = [];
    for (const m of months ?? []) {
      const y = new Date(m.start).getUTCFullYear();
      if (out.at(-1)?.y === y) out[out.length - 1].n++;
      else out.push({ y, n: 1 });
    }
    return out;
  }, [months]);
  return (
    <div
      className="flex h-[78px] shrink-0 items-stretch gap-4 border-t px-4 py-2.5"
      aria-label="Time bar"
    >
      <div className="flex w-[150px] shrink-0 flex-col justify-center gap-1">
        <span className="text-[12px] font-semibold">Commits per month</span>
        <span
          className="text-muted-foreground truncate font-mono text-[10.5px]"
          title={here.commit}
        >
          {hover
            ? monthLine(hover)
            : `Showing now · ${here.commit.slice(0, 7)}`}
        </span>
        <span className="text-muted-foreground truncate text-[10.5px]">
          {here.path || "whole repository"}
        </span>
      </div>
      <div className="relative flex min-w-0 flex-1 flex-col justify-end">
        {months?.length && months.some((m) => m.commits) ? (
          <>
            <Bars months={months} height={38} onHover={setHover} />
            <div className="mt-1 flex h-4">
              {years.map(({ y, n }) => (
                <span
                  key={y}
                  className="text-muted-foreground min-w-0 truncate border-l pl-1 font-mono text-[10.5px] leading-4"
                  style={{ flex: n }}
                >
                  {y}
                </span>
              ))}
            </div>
            <span
              className="pointer-events-none absolute right-0 bottom-5 h-[38px] w-0.5 rounded-full bg-[var(--brand-amber)]"
              title="Now"
            />
          </>
        ) : (
          <p className="text-muted-foreground self-start pb-2 text-[12px]">
            {error ?? (months ? "No commits for this path in the lake." : "")}
          </p>
        )}
      </div>
      <div className="flex shrink-0 items-center">
        <span className="inline-flex h-6 items-center rounded-md border border-[var(--brand-amber)]/50 px-2 font-mono text-[11px] text-[var(--brand-amber)]">
          Now
        </span>
      </div>
    </div>
  );
}

function StatusBar({ here, lens }: { here: At; lens: LensId }) {
  const repos = useSourceLoad(listRepositories, "repos");
  const r = repos.data?.find((x) => x.name === here.repo);
  const files = useLoad(
    () =>
      here.commit
        ? findFiles(here.repo, here.commit, "", 1)
        : Promise.resolve(null),
    `${here.repo}\u0000${here.commit}\u0000count`,
  );
  return (
    <footer className="text-muted-foreground flex h-7 shrink-0 items-center gap-[18px] overflow-hidden border-t px-4 font-mono text-[11px] whitespace-nowrap">
      {repos.error ? (
        <span
          className="text-destructive flex items-center gap-1.5"
          title={repos.error}
        >
          <Dot tone="bad" className="size-1.5" /> lake not answering
        </span>
      ) : (
        <span
          className="flex items-center gap-1.5"
          title={r?.lastSnapshot ? `Snapshot ${r.lastSnapshot}` : undefined}
        >
          <Dot tone={r ? "ok" : "idle"} className="size-1.5" /> lake
          {r?.lastSnapshot ? ` · snapshot ${r.lastSnapshot.slice(0, 8)}` : ""}
        </span>
      )}
      <span>{here.repo}</span>
      <span>{shortRef(here.ref || r?.defaultBranch || "HEAD")}</span>
      {here.commit ? (
        <a
          href={formatCode({
            view: "commit",
            repo: here.repo,
            id: here.commit,
          })}
          className="hover:text-foreground flex items-center gap-1"
          title={here.commit}
        >
          <GitCommitHorizontal className="size-3" />
          {here.commit.slice(0, 12)}
        </a>
      ) : null}
      {files.data ? (
        <span>{Number(files.data.total).toLocaleString("en")} files</span>
      ) : null}
      <span className="ml-auto">⌘P go to file · ⌥1–7 lenses</span>
      <span>{RAIL.find((l) => l.id === lens)?.label}</span>
    </footer>
  );
}

// ── Finding files: the Query lens and Go to file ────────────────────────────

/** FindFiles for what is typed, 200 ms after the typing stops; shared by the Query lens and Go to file. */
export function useFind(here: At, text: string, limit: number) {
  const [q, setQ] = useState(text.trim());
  useEffect(() => {
    const t = setTimeout(() => setQ(text.trim()), 200);
    return () => clearTimeout(t);
  }, [text]);
  return useLoad(
    () => findFiles(here.repo, here.commit, q, limit),
    `${here.repo}\u0000${here.commit}\u0000${q}\u0000${limit}\u0000find`,
  );
}

/** ⌘P (or Ctrl+P), or `t` outside a field as on GitHub: a path to open, picked with the arrows and Enter. */
function GoToFile({ here, onClose }: { here: At; onClose: () => void }) {
  const [text, setText] = useState("");
  const [at, setAt] = useState(0);
  const r = useFind(here, text, 30);
  const hits = r.data?.files ?? [];
  useEffect(() => setAt(0), [r.data]);
  useEffect(() => {
    addEventListener("hashchange", onClose);
    return () => removeEventListener("hashchange", onClose);
  }, [onClose]);
  const href = (path: string) =>
    formatCode({
      view: "blob",
      repo: here.repo,
      ref: here.ref || "HEAD",
      path,
    });
  const key = (e: React.KeyboardEvent) => {
    if (e.key === "Escape") onClose();
    else if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      e.preventDefault();
      if (hits.length)
        setAt(
          (i) =>
            (i + (e.key === "ArrowDown" ? 1 : hits.length - 1)) % hits.length,
        );
    } else if (e.key === "Enter" && hits[at])
      location.hash = href(hits[at].path).replace(/^#/, "");
  };
  return (
    <div
      className="fixed inset-0 z-50 flex items-start justify-center bg-black/30 px-4 pt-[12vh]"
      onPointerDown={(e) => e.target === e.currentTarget && onClose()}
    >
      <div
        role="dialog"
        aria-label="Go to file"
        className="bg-background w-full max-w-xl overflow-hidden rounded-xl border shadow-lg"
        onKeyDown={key}
      >
        <label className="relative block border-b">
          <Search className="text-muted-foreground absolute top-1/2 left-3 size-4 -translate-y-1/2" />
          <input
            autoFocus
            value={text}
            onChange={(e) => setText(e.target.value)}
            placeholder={`Go to a file in ${here.repo}`}
            aria-label="Go to file"
            aria-controls="goto-hits"
            aria-activedescendant={hits[at] ? `goto-${at}` : undefined}
            className="h-11 w-full bg-transparent pr-3 pl-9 text-[13.5px] outline-none"
          />
        </label>
        <ul
          id="goto-hits"
          role="listbox"
          className="max-h-[50vh] overflow-y-auto py-1"
        >
          {hits.map((f, i) => {
            const cut = f.path.lastIndexOf("/");
            return (
              <li
                key={f.path}
                id={`goto-${i}`}
                role="option"
                aria-selected={i === at}
              >
                <a
                  href={href(f.path)}
                  onPointerMove={() => setAt(i)}
                  className={cn(
                    "flex items-center gap-2 px-3 py-1.5 text-[12.5px]",
                    i === at && "bg-accent",
                  )}
                >
                  <File className="text-muted-foreground size-3.5 shrink-0" />
                  <span className="font-medium">{f.path.slice(cut + 1)}</span>
                  <span className="text-muted-foreground min-w-0 truncate font-mono text-[11px]">
                    {cut > 0 ? f.path.slice(0, cut) : ""}
                  </span>
                </a>
              </li>
            );
          })}
        </ul>
        <p className="text-muted-foreground border-t px-3 py-1.5 font-mono text-[10.5px]">
          {r.data
            ? `${Number(r.data.total).toLocaleString("en")} ${Number(r.data.total) === 1 ? "file" : "files"}${Number(r.data.total) > hits.length ? `, the first ${hits.length} shown` : ""} · ↑↓ to move · Enter to open · Esc to close`
            : (r.error ?? "Asking the lake…")}
        </p>
      </div>
    </div>
  );
}

/** Go to file on ⌘P or `t`, and a lens on ⌥1 to ⌥7, in the order of the rail. */
function useWorkbenchKeys(go: (lens: LensId) => void) {
  const [finding, setFinding] = useState(false);
  useEffect(() => {
    const typing = (t: EventTarget | null) =>
      t instanceof HTMLElement &&
      (t.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(t.tagName));
    const on = (e: KeyboardEvent) => {
      if (e.defaultPrevented) return;
      const mod = e.metaKey || e.ctrlKey;
      if (
        (mod && !e.shiftKey && !e.altKey && e.key.toLowerCase() === "p") ||
        (!mod && !e.altKey && e.key === "t" && !typing(e.target))
      ) {
        e.preventDefault();
        setFinding(true);
        return;
      }
      // ⌥ digits type characters on a Mac keyboard, so the physical key (code) is read.
      const n = e.altKey && !mod ? /^Digit([1-7])$/.exec(e.code) : null;
      if (n && !typing(e.target)) {
        e.preventDefault();
        go(RAIL[Number(n[1]) - 1].id);
      }
    };
    addEventListener("keydown", on);
    return () => removeEventListener("keydown", on);
  }, [go]);
  return { finding, close: useCallback(() => setFinding(false), []) };
}

export type { AtRoute };
