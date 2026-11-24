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
  ChevronDown,
  ChevronRight,
  Code,
  Database,
  File,
  GitCommitHorizontal,
  History,
  LayoutDashboard,
  PanelRight,
  Play,
  Search,
  Settings,
  ShieldCheck,
  Shapes,
  X,
} from "lucide-react";
import {
  createContext,
  lazy,
  Suspense,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { createPortal } from "react-dom";
import { useLoad } from "../api.ts";
import { AhtoMark } from "../brand.tsx";
import {
  formatCode,
  parentsOf,
  parseCode,
  shortRef,
  type AtRoute,
  type CodeRoute,
  type Lines,
} from "../code-route.ts";
import { bytesText } from "../format.ts";
import { ShellEnd, useNow } from "../pages.tsx";
import { localStore } from "../local.ts";
import { Dot, EYEBROW, Note, Pill } from "../parts.tsx";
import {
  commitOf,
  findFiles,
  getActivity,
  getFile,
  getTree,
  listHistory,
  listRepositories,
  sortEntries,
} from "../source.ts";
import {
  fillMonths,
  languageOf,
  langTone,
  outlineOf,
  upkeep,
  UPKEEP_TEXT,
  type Month,
} from "../workbench-data.ts";
import { CodePage, linesText, useSourceLoad } from "./code.tsx";
import { readFile } from "./code-file.tsx";

const Lenses = lazy(() => import("./lenses.tsx"));
const OverviewSide = lazy(() => import("./lenses.tsx").then((m) => ({ default: m.OverviewSide })));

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

// ── Panels a lens fills ─────────────────────────────────────────────────────

type Side = "left" | "right";
const Slots = createContext<{
  el: Record<Side, HTMLElement | null>;
  claim: (side: Side, by: number) => void;
} | null>(null);

/** Puts a lens's own panel where the folder tree (left) or the inspector (right) is, as the design does:
 *  City's Layers and Building, Overview's Repositories and Lately. The default panel comes back when the
 *  lens goes. */
function SidePanel({ side, children }: { side: Side; children: ReactNode }) {
  const slots = useContext(Slots);
  const claim = slots?.claim;
  useEffect(() => {
    if (!claim) return;
    claim(side, 1);
    return () => claim(side, -1);
  }, [claim, side]);
  const el = slots?.el[side];
  return el ? createPortal(children, el) : null;
}
export const LeftPanel = ({ children }: { children: ReactNode }) => (
  <SidePanel side="left">{children}</SidePanel>
);
export const RightPanel = ({ children }: { children: ReactNode }) => (
  <SidePanel side="right">{children}</SidePanel>
);

/** The workbench at a repository, the whole window as on the design (artifact project/*.dc.html): the top
 *  bar, the 56px lens rail with Settings at its foot, the left panel (256px), the lens, the inspector
 *  (332px), the time bar and the status bar. */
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
  const repos = useSourceLoad(listRepositories, "repos");
  const info = repos.data?.find((x) => x.name === repo);
  const commit = head.data ?? "";
  const lens = lensOf(route.view);
  const here: At = { repo, ref, path, commit };
  const go = useCallback(
    (id: LensId) =>
      (location.hash = lensHref(id, repo, ref, route).replace(/^#/, "")),
    [repo, ref, route],
  );
  const [inspector, toggleInspector] = useInspectorOpen();
  const keys = useWorkbenchKeys(go, toggleInspector);
  const [left, setLeft] = useState<HTMLElement | null>(null);
  const [right, setRight] = useState<HTMLElement | null>(null);
  const [claims, setClaims] = useState({ left: 0, right: 0 });
  const claim = useCallback(
    (side: Side, by: number) =>
      setClaims((c) => ({ ...c, [side]: c[side] + by })),
    [],
  );
  const slots = useMemo(
    () => ({ el: { left, right }, claim }),
    [left, right, claim],
  );
  const wide = lens === "code" || lens === "history";
  const blob = route.view === "blob" ? route : null;

  return (
    <Slots.Provider value={slots}>
      <div className="grid h-full min-h-0 grid-cols-[56px_minmax(0,1fr)] grid-rows-[46px_minmax(0,1fr)_78px_28px]">
        <TopBar here={here} branch={info?.defaultBranch} onFind={keys.open} inspector={inspector} onInspector={toggleInspector} />
        <nav
          aria-label="Lenses"
          className="bg-card row-span-2 flex flex-col items-center gap-1 border-r py-2.5"
        >
          {RAIL.map((l, i) => (
            <a
              key={l.id}
              href={lensHref(l.id, repo, ref, route)}
              title={`${l.label}: ${l.hint} (⌥${i + 1})`}
              aria-label={l.label}
              aria-current={lens === l.id ? "page" : undefined}
              className={cn(
                "text-muted-foreground hover:bg-accent hover:text-foreground flex size-10 items-center justify-center rounded-[10px] transition-colors [&_svg]:size-[18px] [&_svg]:stroke-[1.75]",
                lens === l.id && "bg-accent text-foreground",
              )}
            >
              {l.icon}
            </a>
          ))}
          <a
            href="#/settings"
            title="Settings"
            aria-label="Settings"
            className="text-muted-foreground hover:bg-accent hover:text-foreground mt-auto flex size-10 items-center justify-center rounded-[10px] transition-colors [&_svg]:size-[18px] [&_svg]:stroke-[1.75]"
          >
            <Settings />
          </a>
        </nav>
        <div className="flex min-h-0 min-w-0">
          <aside
            aria-label="Panel"
            className="bg-card hidden w-64 shrink-0 flex-col border-r lg:flex"
          >
            {claims.left ? null : (
              <>
                <div className="flex h-10 shrink-0 items-center justify-between px-3.5">
                  <span className={EYEBROW}>Explorer</span>
                  {commit ? (
                    <span
                      className="text-muted-foreground truncate font-mono text-[11px]"
                      title={`${shortRef(at)} is commit ${commit}`}
                    >
                      {folderLabel(blob ? blob.path.split("/").slice(0, -1).join("/") : here.path) ??
                        shortRef(at)}
                    </span>
                  ) : null}
                </div>
                <div className="min-h-0 flex-1 overflow-auto pb-2">
                  {commit ? (
                    <TreePanel here={here} route={route} lens={lens} />
                  ) : head.error ? (
                    <Note>{head.error}</Note>
                  ) : null}
                </div>
                {blob && commit ? <Outline here={here} path={blob.path} lines={blob.lines} /> : null}
              </>
            )}
            <div
              ref={setLeft}
              className={claims.left ? "min-h-0 flex-1 overflow-auto" : "hidden"}
            />
          </aside>
          <main
            className={cn(
              "min-w-0 flex-1",
              wide && !blob ? "overflow-auto" : "overflow-hidden",
            )}
          >
            {blob ? (
              <CodePage rest={rest} />
            ) : wide ? (
              <div className="px-6 py-5">
                <CodePage rest={rest} />
              </div>
            ) : !commit ? (
              <Note>{head.error ?? "Resolving the ref…"}</Note>
            ) : (
              <Suspense fallback={<Note>Loading the lens…</Note>}>
                <Lenses lens={lens} here={here} />
              </Suspense>
            )}
          </main>
          <aside
            aria-label="Inspector"
            className={cn("bg-card hidden w-[332px] shrink-0 flex-col border-l", inspector && "xl:flex")}
          >
            <div className="flex h-10 shrink-0 items-center justify-between border-b pr-2 pl-4">
              <span className={EYEBROW}>Inspector</span>
              <button
                type="button"
                onClick={toggleInspector}
                title="Close (⌘J opens it again)"
                aria-label="Close the inspector"
                className="text-muted-foreground hover:bg-accent hover:text-foreground flex size-7 items-center justify-center rounded-md transition-colors"
              >
                <X className="size-4" />
              </button>
            </div>
            {claims.right ? null : (
              <div className="min-h-0 flex-1 overflow-auto">
                {commit ? <Inspector here={here} route={route} /> : null}
              </div>
            )}
            <div
              ref={setRight}
              className={claims.right ? "min-h-0 flex-1 overflow-auto" : "hidden"}
            />
          </aside>
        </div>
        <div className="bg-card min-w-0 border-t">
          {commit ? <TimeBar here={here} lens={lens} file={!!blob} /> : null}
        </div>
        <StatusBar here={here} lens={lens} branch={info?.defaultBranch} lake={repos} blob={blob} />
        {keys.finding && commit ? (
          <GoToFile here={here} onClose={keys.close} />
        ) : null}
      </div>
    </Slots.Provider>
  );
}

/** The design's top bar: the logo, the repository and where in it, the command bar (⌘K, Go to file for
 *  now: symbols, commits, people and questions come with their RPCs), and the app's own controls. */
function TopBar({
  here,
  branch,
  onFind,
  inspector,
  onInspector,
}: {
  here: At;
  branch?: string;
  onFind: () => void;
  inspector: boolean;
  onInspector: () => void;
}) {
  const end = useContext(ShellEnd);
  const short = here.repo.replace(/^github\.com\//, "");
  return (
    <header className="bg-card col-span-2 flex min-w-0 items-center gap-3 border-b pr-3">
      <a
        href="#/home"
        aria-label="ahto home"
        className="flex w-14 shrink-0 justify-center self-stretch items-center border-r"
      >
        <AhtoMark className="size-[22px]" />
      </a>
      <div className="hidden shrink-0 flex-col leading-none sm:flex">
        <span className="text-[14px] font-semibold tracking-[-0.01em]">ahto</span>
        <span className="text-muted-foreground mt-0.5 font-mono text-[10px]">code lake</span>
      </div>
      <a
        href="#/code"
        title="All repositories"
        className="hover:bg-accent flex h-[30px] min-w-0 shrink items-center gap-2 rounded-lg border px-2.5 transition-colors"
      >
        <Dot tone="ok" className="size-1.5" />
        <span className="truncate text-[13px] font-semibold">{short}</span>
        <span className="text-muted-foreground hidden truncate font-mono text-[12px] md:inline">
          · {shortRef(here.ref || branch || "HEAD")}
          {here.commit ? ` @ ${here.commit.slice(0, 7)}` : ""}
        </span>
        <ChevronDown className="text-muted-foreground size-3.5 shrink-0" />
      </a>
      <div className="flex min-w-0 flex-1 justify-center">
        <button
          type="button"
          onClick={onFind}
          className="bg-background/60 text-muted-foreground hover:border-foreground/20 flex h-[30px] w-full max-w-[560px] items-center gap-2 rounded-lg border px-3 text-left text-[13px] transition-colors"
        >
          <Search className="size-3.5 shrink-0" />
          <span className="min-w-0 flex-1 truncate">Go to a file in {short}</span>
          <kbd className="bg-muted rounded border px-1.5 font-mono text-[10px] leading-4">⌘K</kbd>
        </button>
      </div>
      <div className="flex shrink-0 items-center gap-1.5">
        {end}
        <button
          type="button"
          onClick={onInspector}
          title={`${inspector ? "Hide" : "Show"} the inspector (⌘J)`}
          aria-label={`${inspector ? "Hide" : "Show"} the inspector`}
          aria-pressed={inspector}
          className={cn(
            "text-muted-foreground hover:bg-accent hover:text-foreground hidden size-8 items-center justify-center rounded-md transition-colors xl:flex",
            inspector && "text-foreground",
          )}
        >
          <PanelRight className="size-4" />
        </button>
      </div>
    </header>
  );
}

// ── The folder tree ─────────────────────────────────────────────────────────

/** The repository's folders, opened one at a time (GetTree per folder, kept). The folders above where you
 *  are start open. A folder's name goes to that folder in the lens you are in; a file opens in Code. */
/** The Explorer header names the folder you are in, as the design does ("hello/"); null at the root. */
const folderLabel = (dir: string) => (dir ? `${dir.split("/").at(-1)}/` : null);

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
                <span
                  className={cn(
                    "size-1.5 shrink-0 rounded-full",
                    folder && (isOpen ? "bg-[var(--tone-blue)]" : "bg-muted-foreground/45"),
                  )}
                  style={folder ? undefined : { background: langTone(languageOf(e.name)) }}
                />
                <span className={cn("truncate", !folder && "font-mono text-[12px]")}>
                  {e.name}
                </span>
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
      {file ? (
        <FileFacts here={here} path={file} lines={route.view === "blob" ? route.lines : undefined} />
      ) : (
        <Suspense fallback={<Sec title="Lately"><Note>Loading…</Note></Sec>}>
          <OverviewSide here={here} path={path} />
        </Suspense>
      )}
      <PathPulse here={here} path={path} />
    </div>
  );
}

/** One inspector section, the design canvas's `.sec` (v19): 14px by 16px, a rule below, a small-caps head. */
export function Sec({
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
export function Kv({ rows }: { rows: [string, ReactNode][] }) {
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

/** A date as the design writes it: Jul 28, 2023. */
export const dayText = (ms: number) =>
  new Date(ms).toLocaleDateString("en", { month: "short", day: "numeric", year: "numeric", timeZone: "UTC" });

/** The design's File inspector: the selected line's change (blame), the file's life (its commits), what
 *  changes with it, and its facts. Owners are on the file page's path row. */
function FileFacts({ here, path, lines }: { here: At; path: string; lines?: Lines }) {
  const f = useLoad(
    () => getFile(here.repo, here.commit, path),
    `${here.repo}\u0000${here.commit}\u0000${path}`,
  );
  const life = useLoad(
    () => listHistory(here.repo, here.commit, path, "", 8),
    `${here.repo}\u0000${here.commit}\u0000${path}\u0000life`,
  );
  const e = f.data?.entry;
  if (!f.data) return f.error ? <Note>{f.error}</Note> : null;
  const flags = e
    ? (
        ["vendored", "generated", "test", "documentation", "binary"] as const
      ).filter((k) => e[k])
    : [];
  const rows: [string, ReactNode][] = [];
  if (e?.size !== undefined) rows.push(["Size", `${bytesText(Number(e.size))} · ${Number(e.size).toLocaleString("en")} bytes`]);
  if (e?.lines !== undefined) rows.push(["Lines", linesText(e.lines)]);
  if (e?.language) rows.push(["Language", e.language]);
  if (e)
    rows.push(
      ["Mode", e.mode],
      ["Blob", <span title={e.oid}>{e.oid.slice(0, 12)}</span>],
    );
  if (e?.lastChange?.authorTime)
    rows.push(["Last change", dayText(timestampMs(e.lastChange.authorTime))]);
  const most = Math.max(1, ...f.data.coChanges.map((c) => Number(c.commits)));
  const commits = life.data?.commits ?? [];
  const blob = (p: string) => formatCode({ view: "blob", repo: here.repo, ref: here.ref || "HEAD", path: p });
  return (
    <>
      {lines ? (
        <Sec title={lines.to > lines.from ? `Lines ${lines.from}–${lines.to}` : `Line ${lines.from}`}>
          <NotYet what="Who last changed this line" by="Comes with GetBlame." />
        </Sec>
      ) : null}
      <Sec
        title="Its life"
        aside={
          commits.length ? (
            <span className="text-muted-foreground text-[11px]">
              {commits.length}
              {life.data?.nextPageToken ? "+" : ""} {commits.length === 1 ? "change" : "changes"}
            </span>
          ) : null
        }
      >
        {commits.length ? (
          <ol className="flex flex-col gap-3">
            {commits.map((c, i) => (
              <li key={c.commit} className="grid grid-cols-[14px_1fr] gap-x-1.5">
                <span
                  className="mt-[5px] size-2 rounded-full"
                  style={{ background: i ? "var(--muted-foreground)" : "var(--tone-teal)" }}
                />
                <a
                  href={formatCode({ view: "commit", repo: here.repo, id: c.commit })}
                  className="min-w-0 hover:underline"
                  title={c.subject}
                >
                  <span className="block truncate text-[13px] font-medium">{c.subject}</span>
                  <span className="text-muted-foreground block truncate text-[11.5px]">
                    {c.author}
                    {c.authorTime ? ` · ${dayText(timestampMs(c.authorTime))}` : ""} ·{" "}
                    <span className="font-mono">{c.commit.slice(0, 7)}</span>
                  </span>
                </a>
              </li>
            ))}
          </ol>
        ) : life.data || life.error ? (
          <NotYet what="This file's history" by="Comes when the crawl indexes history." />
        ) : (
          <p className="text-muted-foreground text-[12px]">Reading the history…</p>
        )}
      </Sec>
      <Sec title="Often changed with it">
        {f.data.coChanges.length ? (
          <ul className="flex flex-col gap-[7px] text-[12.5px]">
            {f.data.coChanges.map((c) => (
              <li key={c.path} className="flex items-center justify-between gap-2">
                <a className="truncate font-mono text-[12px] hover:underline" title={c.path} href={blob(c.path)}>
                  {c.path}
                </a>
                <span className="text-muted-foreground flex shrink-0 items-center gap-1.5 text-[11.5px] tabular-nums">
                  <span className="bg-[var(--tone-blue)] h-1.5 rounded-sm" style={{ width: 4 + (14 * Number(c.commits)) / most }} />
                  {Number(c.commits)} {Number(c.commits) === 1 ? "time" : "times"}
                </span>
              </li>
            ))}
          </ul>
        ) : (
          <NotYet what="Files changed together" by="Comes with the changes table." />
        )}
      </Sec>
      <Sec
        title="File"
        aside={
          flags.length ? (
            <span className="flex gap-1">
              {flags.map((k) => (
                <Pill square key={k}>
                  {k}
                </Pill>
              ))}
            </span>
          ) : null
        }
      >
        <Kv rows={rows} />
      </Sec>
    </>
  );
}

/** The design's Outline under the Explorer: what the open file declares, each a link to its line; the
 *  declaration holding the selected line is marked. */
function Outline({ here, path, lines }: { here: At; path: string; lines?: Lines }) {
  const lang = languageOf(path);
  const t = useLoad(
    () => readFile(here.repo, here.ref || "HEAD", path),
    `${here.repo}\u0000${here.ref}\u0000${path}\u0000outline`,
  );
  const syms = useMemo(() => (t.data?.text != null ? outlineOf(t.data.text, lang) : []), [t.data, lang]);
  if (!syms.length) return null;
  const at = lines?.from ?? 0;
  let mark = -1;
  syms.forEach((s, i) => at && s.line <= at && (mark = i));
  return (
    <div className="flex max-h-[42%] min-h-0 shrink-0 flex-col border-t">
      <div className="flex h-9 shrink-0 items-center justify-between px-3.5">
        <span className={EYEBROW}>Outline</span>
        <span className="text-muted-foreground truncate font-mono text-[10.5px]">{path.split("/").pop()}</span>
      </div>
      <ul className="min-h-0 flex-1 overflow-auto pb-2">
        {syms.map((s, i) => (
          <li key={`${s.line} ${s.name}`}>
            <a
              href={formatCode({ view: "blob", repo: here.repo, ref: here.ref || "HEAD", path, lines: { from: s.line, to: s.line } })}
              className={cn(
                "grid h-[26px] grid-cols-[40px_1fr_auto] items-center gap-1.5 px-3.5 font-mono text-[12px]",
                i === mark ? "bg-accent text-foreground" : "hover:bg-accent/60",
              )}
            >
              <span className="text-[10.5px]" style={{ color: KIND_TONE[s.kind] ?? "var(--muted-foreground)" }}>
                {s.kind}
              </span>
              <span className="truncate">{s.name}</span>
              <span className="text-muted-foreground/70 text-[10.5px] tabular-nums">{s.line}</span>
            </a>
          </li>
        ))}
      </ul>
    </div>
  );
}

const KIND_TONE: Record<string, string> = {
  pkg: "var(--tone-blue)",
  func: "var(--tone-blue)",
  method: "var(--tone-blue)",
  class: "var(--tone-teal)",
  type: "var(--tone-teal)",
  var: "var(--brand-amber)",
  const: "var(--tone-violet)",
  target: "var(--tone-green)",
};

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
/** The narrowest year segment that still prints its year: four mono digits at 10.5px and the 4px inset. */
const YEAR_LABEL_PX = 34;

function TimeBar({ here, lens, file }: { here: At; lens: LensId; file: boolean }) {
  const { months, error } = useMonths(here, here.path);
  const [hover, setHover] = useState<Month | null>(null);
  const [wide, setWide] = useState(0);
  const barsRef = useRef<HTMLDivElement | null>(null);
  useEffect(() => {
    const el = barsRef.current;
    if (!el || typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(([e]) => setWide(e.contentRect.width));
    ro.observe(el);
    return () => ro.disconnect();
  }, [months]);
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
      className="flex h-full items-stretch gap-4 px-4 py-2.5"
      aria-label="Time bar"
    >
      <div className="flex w-[150px] shrink-0 flex-col justify-center gap-1">
        <span className="text-[12.5px] font-semibold">
          {lens === "city"
            ? "Rebuild the city at"
            : file
              ? "This file in time"
              : "Commits per month"}
        </span>
        <span
          className="text-muted-foreground truncate font-mono text-[10.5px]"
          title={here.commit}
        >
          {hover
            ? monthLine(hover)
            : `Now · ${here.commit.slice(0, 7)}`}
        </span>
        <span className="text-muted-foreground truncate text-[10.5px]">
          {here.path || "whole repository"}
        </span>
      </div>
      <div className="flex shrink-0 items-center">
        <button
          type="button"
          disabled
          title="Playing through time needs each month's tree in the lake (not there yet)"
          aria-label="Play through time"
          className="flex size-8 items-center justify-center rounded-lg border opacity-60"
        >
          <Play className="size-3.5 fill-current" />
        </button>
      </div>
      <div ref={barsRef} className="relative flex min-w-0 flex-1 flex-col justify-end">
        {months?.length && months.some((m) => m.commits) ? (
          <>
            <Bars months={months} height={38} onHover={setHover} />
            <div className="mt-1 flex h-4">
              {years.map(({ y, n }) => (
                <span
                  key={y}
                  title={String(y)}
                  className="text-muted-foreground min-w-0 overflow-hidden border-l pl-1 font-mono text-[10.5px] leading-4 whitespace-nowrap"
                  style={{ flex: n }}
                >
                  {/* A year too short for its label (a first or last part-year, or a narrow window) keeps its tick only. */}
                  {(wide * n) / months.length >= YEAR_LABEL_PX ? y : null}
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
        <span className="bg-foreground text-background inline-flex h-7 items-center rounded-lg px-2.5 text-[12px] font-medium">
          Now
        </span>
      </div>
    </div>
  );
}

function StatusBar({
  here,
  lens,
  branch,
  lake: repos,
  blob,
}: {
  here: At;
  lens: LensId;
  branch?: string;
  blob: { path: string; lines?: Lines } | null;
  lake: { data?: { name: string; lastSnapshot?: string }[] | null; error?: string | null };
}) {
  const r = repos.data?.find((x) => x.name === here.repo);
  const files = useLoad(
    () =>
      here.commit
        ? findFiles(here.repo, here.commit, "", 1)
        : Promise.resolve(null),
    `${here.repo}\u0000${here.commit}\u0000count`,
  );
  return (
    <footer className="bg-card text-muted-foreground col-span-2 flex min-w-0 items-center gap-[18px] overflow-hidden border-t px-4 font-mono text-[11px] whitespace-nowrap">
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
      <span>{shortRef(here.ref || branch || "HEAD")}</span>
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
      {blob ? <span className="text-foreground/80">{blob.path}</span> : null}
      {blob?.lines ? (
        <span>
          Ln {blob.lines.from}
          {blob.lines.to > blob.lines.from ? `–${blob.lines.to}` : ""}
        </span>
      ) : null}
      <span className="ml-auto">⌘K go to file · ⌥1–7 lenses</span>
      {blob ? <span>{languageOf(blob.path)}</span> : null}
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

const INSPECTOR_KEY = "ahto.workbench.inspector";

/** Whether the inspector is open (⌘J or its X toggles it). Kept per viewer in this browser; open by default. */
function useInspectorOpen() {
  const [open, setOpen] = useState(() => localStore()?.getItem(INSPECTOR_KEY) !== "0");
  const toggle = useCallback(
    () =>
      setOpen((o) => {
        try {
          localStore()?.setItem(INSPECTOR_KEY, o ? "0" : "1");
        } catch {
          /* blocked site data: it stays as it is for this page only */
        }
        return !o;
      }),
    [],
  );
  return [open, toggle] as const;
}

/** Go to file on ⌘K, ⌘P or `t`, and a lens on ⌥1 to ⌥7, in the order of the rail. */
function useWorkbenchKeys(go: (lens: LensId) => void, toggleInspector: () => void) {
  const [finding, setFinding] = useState(false);
  useEffect(() => {
    const typing = (t: EventTarget | null) =>
      t instanceof HTMLElement &&
      (t.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(t.tagName));
    const on = (e: KeyboardEvent) => {
      if (e.defaultPrevented) return;
      const mod = e.metaKey || e.ctrlKey;
      if (
        (mod && !e.shiftKey && !e.altKey && /^[pk]$/.test(e.key.toLowerCase())) ||
        (!mod && !e.altKey && e.key === "t" && !typing(e.target))
      ) {
        e.preventDefault();
        setFinding(true);
        return;
      }
      if (mod && !e.shiftKey && !e.altKey && e.key.toLowerCase() === "j") {
        e.preventDefault();
        toggleInspector();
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
  }, [go, toggleInspector]);
  return {
    finding,
    open: useCallback(() => setFinding(true), []),
    close: useCallback(() => setFinding(false), []),
  };
}

export type { AtRoute };
