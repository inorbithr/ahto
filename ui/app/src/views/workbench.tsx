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
  Check,
  ChevronDown,
  ChevronLeft,
  ChevronRight,
  Code,
  Database,
  FolderGit2,
  GitCommitHorizontal,
  History,
  Info,
  LayoutDashboard,
  PanelLeft,
  PanelLeftClose,
  PanelRight,
  Pause,
  Play,
  Plus,
  Search,
  Settings,
  ShieldCheck,
  Shapes,
  X,
  ZoomIn,
} from "lucide-react";
import {
  createContext,
  Fragment,
  lazy,
  Suspense,
  useCallback,
  useContext,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { createPortal } from "react-dom";
import { readsSettled, useLoad, readError } from "../api.ts";
import { entriesAt, lapseFeed, nextStep, filesAfter, playingAt, PlayContext, usePlay, type PlayFiles, type Playing } from "../playback.ts";
import { AhtoMark, HomeLink } from "../brand.tsx";
import {
  formatCode,
  isCommitId,
  overviewOf,
  switchRepoHref,
  parentsOf,
  monthHref,
  monthOf,
  withMonth,
  parseCode,
  shortRef,
  type AtRoute,
  type CodeRoute,
  type Lines,
} from "../code-route.ts";
import { bytesText, dayText, plural } from "../format.ts";
import { go, ownLink } from "../nav.ts";
import { ShellEnd, ShellNav, useNow } from "../pages.tsx";
import { menuDestinations } from "../shell-nav.ts";
import { localStore } from "../local.ts";
import { timeButtonName, timeNote, timeTitle } from "../time-fold.ts";
import { Dot, EYEBROW, HOVER_PANEL, IdText, KeyHint, MENU_ITEM, Note, PICKED, Pill, ReadFailed, Seg, useDismiss, useHoverPanel, useSize } from "../parts.tsx";
import {
  commitOf,
  findFiles,
  getActivity,
  getCommit,
  getFile,
  getTree,
  historyBetween,
  landedMs,
  listHistory,
  sortEntries,
  streamTimeLapse,
  unserved,
} from "../source.ts";
import {
  add,
  bucketText,
  fillBuckets,
  fillMonths,
  monthsAsOf,
  fitScale,
  groupScale,
  languageOf,
  langTone,
  nextStop,
  outlineOf,
  PLAY_SPEEDS,
  playSpeedOf,
  playStepMs,
  type PlaySpeed,
  rangeOf,
  rangeText,
  snap,
  startOf,
  stepsBetween,
  startAfter,
  startAt,
  stopStarts,
  stopsOf,
  bucketStop,
  baseFor,
  windowOf,
  clampFrom,
  axisOf,
  slotOf,
  slotStart,
  slotCount,
  type Slot,
  SCALES,
  type Bucket,
  type Range,
  type Scale,
  upkeep,
  UPKEEP_MONTHS,
  UPKEEP_TEXT,
  type Month,
  type Stop,
  type UpkeepState,
} from "../workbench-data.ts";
import { CodePage, linesText, useRepos, useSourceLoad } from "./code.tsx";
import { SearchDialog } from "./search.tsx";
import { readFile } from "./code-file.tsx";
import { debugOff, listProbes, LIVE_EVERY, repoProbes } from "../debug.ts";
import { useNotifications } from "../notifications.tsx";
import { LineBlame } from "./selection-bar.tsx";

const Lenses = lazy(() => import("./lenses.tsx"));
const OverviewSide = lazy(() => import("./lenses.tsx").then((m) => ({ default: m.OverviewSide })));
const LakeRepos = lazy(() => import("./lake.tsx").then((m) => ({ default: m.LakeRepos })));

/** `#/code/...`: the lake's repositories (inside the lake shell, app.tsx); anything at a repository is the
 *  workbench, the whole window. */
export function WorkbenchPage({ rest, query = "" }: { rest: string; query?: string }) {
  const route = parseCode(rest, query);
  if (!route) return <CodePage rest={rest} />;
  if (route.view === "repos")
    return (
      <Suspense fallback={<Note>Reading the lake…</Note>}>
        <LakeRepos />
      </Suspense>
    );
  return <Workbench route={route} rest={rest} query={query} />;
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
    hint: "Ask the lake in SQL and see the rows",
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
    hint: "Build a diagram: click files, dig into functions, see what calls what",
  },
];

/** A lens's line for the rail's tip, so the lake's rail (app.tsx) says the same of History to Canvas. */
export const lensHint = (id: string): string | undefined => RAIL.find((l) => l.id === id)?.hint;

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
  claim: (side: Side, by: number, open?: boolean) => void;
} | null>(null);

/** Puts a lens's own panel where the folder tree (left) or the inspector (right) is, as the design does:
 *  City's Layers and Building, Overview's Repositories and Lately. The default panel comes back when the
 *  lens goes. */
function SidePanel({ side, open, children }: { side: Side; open?: boolean; children: ReactNode }) {
  const slots = useContext(Slots);
  const claim = slots?.claim;
  useEffect(() => {
    if (!claim) return;
    claim(side, 1, open);
    return () => claim(side, -1, open);
  }, [claim, side, open]);
  const el = slots?.el[side];
  return el ? createPortal(children, el) : null;
}
export const LeftPanel = ({ children }: { children: ReactNode }) => (
  <SidePanel side="left">{children}</SidePanel>
);
/** `open`: shown even when the person closed the inspector, without its Inspector head (the panel brings
 *  its own head and X), as a form the person just asked for (Add probe) must be seen. */
export const RightPanel = ({ open, children }: { open?: boolean; children: ReactNode }) => (
  <SidePanel side="right" open={open}>{children}</SidePanel>
);

/** The workbench at a repository, the whole window as on the design (artifact project/*.dc.html): the top
 *  bar, the 56px lens rail with Settings at its foot, the left panel (256px), the lens, the inspector
 *  (332px), the time bar and the status bar. */
function Workbench({
  route,
  rest,
  query,
}: {
  route: Exclude<CodeRoute, { view: "repos" }>;
  rest: string;
  query: string;
}) {
  const { repo } = route;
  const { ref, path } = placeOf(route);
  const at = ref || "HEAD";
  const headKey = `${repo}\u0000${at}`;
  const head = useSourceLoad(() => commitOf(repo, at).then((commit) => ({ key: headKey, commit })), headKey);
  const repos = useRepos();
  const info = repos.data?.find((x) => x.name === repo);
  // useLoad keeps the last answer while a new key loads; on a repo or ref switch that answer is the old repo's
  // commit, and every lens asked the new repo for it (a wave of 404s). Only this place's own commit counts
  // (2026-11-26, PRD 0002 chunk 69).
  const commit = head.data?.key === headKey ? head.data.commit : "";
  const lens = lensOf(route.view);
  const here: At = { repo, ref, path, commit };
  const go = useCallback(
    (id: LensId) =>
      (location.hash = lensHref(id, repo, ref, route).replace(/^#/, "")),
    [repo, ref, route],
  );
  // The same view at another ref (the time bar's Play and Now); a commit page travels as its root. On a file,
  // `vs` shows its changes against that commit (a month, a Play step); without it the file shows as it is.
  const travel = useCallback(
    (to: string, vs?: string) => {
      const next = formatCode(route.view === "commit" ? { view: "tree", repo, ref: to, path: "" } : { ...route, ref: to, lines: undefined, vs });
      // Already there (Play landing back where it started): the address is left as it was typed.
      if (next !== formatCode(route)) location.hash = next.replace(/^#/, "");
    },
    [repo, route],
  );
  const [inspector, toggleInspector] = usePanelOpen(INSPECTOR_KEY);
  const [explorer, toggleExplorer] = usePanelOpen(EXPLORER_KEY);
  const [timeScale, setTimeScale] = useState<Scale>("month");
  // On a phone the time panel is folded to a bar; the button that opens it and the one that closes it are
  // different elements (the bar, then the panel's title row), so focus is put back on whichever is there.
  const [timeOpen, flipTime] = usePanelOpen(TIME_KEY, false);
  const toggleTime = useCallback(() => {
    flipTime();
    setTimeout(() => document.querySelector<HTMLElement>("[data-time-fold]")?.focus(), 60);
  }, [flipTime]);
  // The frame the time bar's Play shows (chunk 40): the views under it draw that bucket's files in place, the
  // address and `here` stay where they were.
  const [play, setPlay] = useState<Playing | null>(null);
  const keys = useWorkbenchKeys(
    useCallback((i: number) => RAIL[i] && go(RAIL[i].id), [go]),
    RAIL.length,
    toggleInspector,
    toggleExplorer,
  );
  const wide = lens === "code" || lens === "history";
  const blob = route.view === "blob" ? route : null;
  const rail: RailItem[] = RAIL.map((l) => ({
    href: lensHref(l.id, repo, ref, route),
    label: l.label,
    hint: l.hint,
    icon: l.icon,
    active: lens === l.id,
  }));
  // The time bar stays mounted while another ref of this repository resolves (a Play landing, Now, a month):
  // gone for that moment it forgot a pause, its scale and where Play began (2026-11-27, Play went back to the
  // start after a pause).
  const timeRepo = useRef("");
  if (commit) timeRepo.current = repo;

  return (
    <PlayContext.Provider value={play}>
    <Shell
      top={
        <TopBar
          picker={<RepoPicker here={here} branch={info?.defaultBranch} />}
          find={`Search ${shortName(repo)}`}
          onFind={keys.open}
          inspector={{ open: inspector, toggle: toggleInspector }}
        />
      }
      rail={rail}
      railLabel="Lenses"
      foot={[SETTINGS]}
      explorer={{ open: explorer, toggle: toggleExplorer }}
      left={
        <>
          <div className="flex h-10 shrink-0 items-center gap-2 px-3.5">
            <span className={EYEBROW}>Explorer</span>
            {commit ? (
              <span
                className="text-muted-foreground ml-auto min-w-0 truncate font-mono text-[11px]"
                title={`${shortRef(at)} is commit ${commit}`}
              >
                {folderLabel(blob ? blob.path.split("/").slice(0, -1).join("/") : here.path) ??
                  shortRef(at)}
              </span>
            ) : null}
          </div>
          <div className="min-h-0 flex-1 overflow-auto pb-2">
            {commit ? (
              <>
                <TreePanel here={here} route={route} lens={lens} />
                <RepoProbes repo={[repo, info?.id]} />
              </>
            ) : head.error ? (
              <Note>{head.error}</Note>
            ) : null}
          </div>
        </>
      }
      inspector={{
        open: inspector,
        toggle: toggleInspector,
        content: commit ? <Inspector here={here} route={route} /> : null,
      }}
      timeFold={{ title: timeTitle(lens, !!blob, timeScale), note: timeNote(monthOf(location.hash)), open: timeOpen, toggle: toggleTime }}
      time={
        commit || timeRepo.current === repo ? (
          <TimeBar
            key={repo}
            here={here}
            lens={lens}
            file={!!blob}
            // A month opens the Overview of this folder with that month's commits listed; on the City it
            // rebuilds the city at that month, and on a file it shows that month's changes (the time bar's own).
            onPick={(m) => (location.hash = monthHref(here.repo, placeOf(route).ref, folderOf(route), m.start))}
            travel={travel}
            play={play}
            onFrame={setPlay}
            onScale={setTimeScale}
            fold={{ open: timeOpen, toggle: toggleTime, name: timeButtonName(timeOpen, timeTitle(lens, !!blob, timeScale), timeNote(monthOf(location.hash))) }}
          />
        ) : (
          <span />
        )
      }
      status={<StatusBar here={here} lens={lens} branch={info?.defaultBranch} lake={repos} blob={blob} />}
      overlay={keys.finding && commit ? <SearchDialog scope={{ here, pages: rail }} onClose={keys.close} /> : null}
      mainClass={wide && !blob ? "overflow-auto" : "overflow-hidden"}
    >
      {blob ? (
        <CodePage rest={rest} query={query} />
      ) : wide ? (
        <div className="px-6 py-5">
          <CodePage rest={rest} query={query} />
        </div>
      ) : !commit ? (
        <Note>{head.error ?? "Resolving the ref…"}</Note>
      ) : (
        <Suspense fallback={<Note>Loading the lens…</Note>}>
          <Lenses lens={lens} here={here} />
        </Suspense>
      )}
    </Shell>
    </PlayContext.Provider>
  );
}

// ── The shell: one layout for the lake and every repository ────────────────

/** A link on the icon rail: a lens at a repository, a page of the app at the lake. */
export type RailItem = {
  href: string;
  label: string;
  /** One line on what the page or lens shows, in the rail's tip under the label. */
  hint?: string;
  /** A line about the badge ("2 things wait on you here"), in the tip under the hint. */
  note?: string;
  /** The shortcut, as KeyHint writes it. Shell gives the rail's first nine ⌥1…⌥9 (useWorkbenchKeys). */
  keys?: string;
  icon: ReactNode;
  active?: boolean;
  badge?: number;
  /** A short line above the item, as the design's rail splits the lake's pages from the lenses. */
  divider?: boolean;
  /** Faded: the page has nothing to show yet (the lenses while the lake is empty). It still opens. */
  dim?: boolean;
};

export const SETTINGS: RailItem = { href: "#/settings", label: "Settings", icon: <Settings /> };

const RAIL_LINK =
  "text-muted-foreground hover:bg-accent hover:text-foreground relative flex size-10 shrink-0 items-center justify-center rounded-[10px] transition-colors [&_svg]:size-[18px] [&_svg]:stroke-[1.75]";

type TipAt = { item: RailItem; top: number; left: number };

/** The rail's tip (owner, 2026-11-24: an icon alone "is not clear"; the browser's title came a second late and
 *  was easy to miss): the label, a line on what the page shows, the badge's line and the shortcut, to the
 *  right of the icon. A mouse opens it after 300 ms, and moving along the rail while one shows (or within
 *  400 ms of it closing) moves it at once, as macOS's and VS Code's tooltips do; keyboard focus (:focus-visible)
 *  opens it at once. Leaving, a press, Escape, a scroll or a resize closes it. It is fixed, so the rail's own
 *  scroll cannot clip it, and it never takes the pointer. */
function useRailTip() {
  const [at, setAt] = useState<TipAt | null>(null);
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined);
  const closedAt = useRef(0);
  const id = useId();
  const hide = useCallback(() => {
    clearTimeout(timer.current);
    setAt((a) => (a && (closedAt.current = Date.now()), null));
  }, []);
  useEffect(() => () => clearTimeout(timer.current), []);
  useEffect(() => {
    if (!at) return;
    const key = (e: KeyboardEvent) => e.key === "Escape" && hide();
    addEventListener("scroll", hide, true);
    addEventListener("resize", hide);
    addEventListener("keydown", key);
    return () => {
      removeEventListener("scroll", hide, true);
      removeEventListener("resize", hide);
      removeEventListener("keydown", key);
    };
  }, [at, hide]);
  const place = (el: Element, item: RailItem) => {
    const r = el.getBoundingClientRect();
    setAt({ item, left: r.right + 8, top: r.top + r.height / 2 });
  };
  /** The handlers for one anchor on the rail. */
  const on = (item: RailItem) => ({
    onPointerEnter: (e: React.PointerEvent) => {
      if (e.pointerType !== "mouse") return;
      clearTimeout(timer.current);
      const el = e.currentTarget;
      if (at || Date.now() - closedAt.current < 400) place(el, item);
      else timer.current = setTimeout(() => place(el, item), 300);
    },
    onPointerLeave: (e: React.PointerEvent) => e.pointerType === "mouse" && hide(),
    onPointerDown: hide,
    onFocus: (e: React.FocusEvent) => e.currentTarget.matches(":focus-visible") && place(e.currentTarget, item),
    onBlur: hide,
    "aria-describedby": at?.item === item ? id : undefined,
  });
  const tip = at
    ? createPortal(
        <div
          id={id}
          role="tooltip"
          data-rail-tip
          style={{ left: at.left, top: at.top }}
          className="bg-popover text-popover-foreground pointer-events-none fixed z-50 max-w-[260px] -translate-y-1/2 rounded-lg border px-3 py-2 text-left font-sans shadow-lg"
        >
          <div className="flex items-center justify-between gap-3">
            <span className="text-[13px] font-semibold">{at.item.label}</span>
            {at.item.keys ? <KeyHint combo={at.item.keys} /> : null}
          </div>
          {at.item.hint ? <p className="text-muted-foreground mt-0.5 text-[12px] leading-snug">{at.item.hint}</p> : null}
          {at.item.note ? <p className="mt-1 text-[12px] leading-snug text-[var(--brand-amber)]">{at.item.note}</p> : null}
        </div>,
        document.body,
      )
    : null;
  return { on, tip };
}

function RailLink({ item, className, tip }: { item: RailItem; className?: string; tip: ReturnType<typeof useRailTip> }) {
  return (
    <a
      href={item.href}
      {...tip.on(item)}
      aria-label={item.badge ? `${item.label}, ${item.badge} waiting` : item.label}
      aria-current={item.active ? "page" : undefined}
      className={cn(RAIL_LINK, item.active && "bg-accent text-foreground", className)}
    >
      {item.icon}
      {item.badge ? (
        <span className="absolute top-1 right-1 min-w-3.5 rounded-full bg-[var(--brand-amber)] px-1 text-center font-mono text-[9px] leading-3.5 font-semibold text-black">
          {item.badge}
        </span>
      ) : null}
    </a>
  );
}

/** The window as on the design (artifact project/*.dc.html): the top bar, the 56px icon rail with its foot
 *  (Settings) at the bottom, the left panel (256px), the page, the inspector (332px), the time bar when
 *  there is one, and the status bar. The workbench and the lake (views/lake.tsx) both draw in it, so a
 *  page looks the same wherever it is. A page puts its own panels in with LeftPanel and RightPanel. */
export function Shell({
  top,
  rail,
  railLabel,
  foot,
  left,
  explorer,
  inspector,
  time,
  timeFold,
  status,
  overlay,
  mainClass = "overflow-auto",
  children,
}: {
  top: ReactNode;
  rail: RailItem[];
  railLabel: string;
  foot: RailItem[];
  /** The default left panel; a page's LeftPanel replaces it. None: the panel shows only when claimed. */
  left?: ReactNode;
  /** Whether the left panel is open, and its toggle (⌘B, or the button at the top of the rail, beside the
   *  panel it shows; owner, 2026-11-24: in the top bar's far right it was "contra intuitive"). Closed, the panel
   *  is hidden whatever fills it, the default panel or a lens's; a lens's panel stays mounted, so it comes back
   *  as it was. None: always open, with no toggle. */
  explorer?: { open: boolean; toggle: () => void };
  /** The inspector, opened and closed by the person (⌘J). None: it shows only when a page claims it. */
  inspector?: { open: boolean; toggle: () => void; content: ReactNode };
  time?: ReactNode;
  /** Below sm the time panel is a slim bar (its title, and what it is filtered to) over the panel, which one
   *  tap opens and closes; kept per viewer in this browser, closed until chosen. From sm up it is always open. */
  timeFold?: { title: string; note: string; open: boolean; toggle: () => void };
  status: ReactNode;
  overlay?: ReactNode;
  mainClass?: string;
  children: ReactNode;
}) {
  const [leftEl, setLeft] = useState<HTMLElement | null>(null);
  const [rightEl, setRight] = useState<HTMLElement | null>(null);
  const [claims, setClaims] = useState({ left: 0, right: 0, opened: 0 });
  const claim = useCallback(
    (side: Side, by: number, open?: boolean) =>
      setClaims((c) => ({ ...c, [side]: c[side] + by, opened: c.opened + (open && side === "right" ? by : 0) })),
    [],
  );
  const slots = useMemo(() => ({ el: { left: leftEl, right: rightEl }, claim }), [leftEl, rightEl, claim]);
  const hasLeft = !!left || claims.left > 0;
  const showLeft = (explorer?.open ?? true) && hasLeft;
  const showRight = claims.opened > 0 || (inspector ? inspector.open : claims.right > 0);
  const tip = useRailTip();
  const folded = !!time && !!timeFold && !timeFold.open;
  const nav = useMemo(() => ({ label: railLabel, items: menuDestinations(rail, foot) }), [rail, foot, railLabel]);
  // ⌥1…⌥9 go to the rail's links in order (useWorkbenchKeys, as both callers wire it).
  const keyed = useMemo(() => rail.map((r, i) => (r.keys || i >= 9 ? r : { ...r, keys: `⌥${i + 1}` })), [rail]);
  const explorerOpen = explorer?.open;
  const explorerTip = useMemo<RailItem>(
    () => ({
      href: "",
      label: `${explorerOpen ? "Hide" : "Show"} the explorer`,
      hint: "The panel of folders and files beside the page",
      keys: "⌘B",
      icon: null,
    }),
    [explorerOpen],
  );
  return (
    <Slots.Provider value={slots}>
      <ShellNav.Provider value={nav}>
      <div
        className={cn(
          "grid h-full min-h-0 grid-cols-1 sm:grid-cols-[56px_minmax(0,1fr)]",
          !time
            ? "grid-rows-[46px_minmax(0,1fr)_28px]"
            : !timeFold
              ? "grid-rows-[46px_minmax(0,1fr)_138px_28px] sm:grid-rows-[46px_minmax(0,1fr)_78px_28px]"
              : folded
                ? "grid-rows-[46px_minmax(0,1fr)_36px_28px] sm:grid-rows-[46px_minmax(0,1fr)_78px_28px]"
                : "grid-rows-[46px_minmax(0,1fr)_138px_28px] sm:grid-rows-[46px_minmax(0,1fr)_78px_28px]",
        )}
      >
        {top}
        <nav
          aria-label={railLabel}
          className={cn("bg-card flex min-h-0 flex-col items-center gap-1 overflow-y-auto border-r py-2.5 [scrollbar-width:none] max-sm:hidden", !!time && "row-span-2")}
        >
          {explorer && hasLeft ? (
            // Where the panel can show (lg and up), as the panel toggle sits in Xcode's and VS Code's sidebar edge.
            <div className="hidden flex-col items-center gap-1 lg:flex">
              <button
                type="button"
                onClick={explorer.toggle}
                {...tip.on(explorerTip)}
                aria-label={`${explorer.open ? "Hide" : "Show"} the explorer`}
                aria-pressed={explorer.open}
                data-explorer-toggle
                className={cn(RAIL_LINK, explorer.open && "text-foreground")}
              >
                {explorer.open ? <PanelLeftClose /> : <PanelLeft />}
              </button>
              <hr className="my-1.5 w-6 shrink-0 border-t" />
            </div>
          ) : null}
          {keyed.map((item) => (
            <Fragment key={item.href + item.label}>
              {item.divider ? <hr className="my-1.5 w-6 shrink-0 border-t" /> : null}
              <RailLink item={item} tip={tip} className={item.dim ? "opacity-35" : undefined} />
            </Fragment>
          ))}
          {foot.map((item, i) => (
            <RailLink key={item.href + item.label} item={item} tip={tip} className={i === 0 ? "mt-auto" : undefined} />
          ))}
        </nav>
        {tip.tip}
        <div className="flex min-h-0 min-w-0">
          <aside
            aria-label="Panel"
            className={cn("bg-card hidden w-64 shrink-0 flex-col border-r", showLeft && "lg:flex")}
          >
            {claims.left ? null : left}
            <div ref={setLeft} className={claims.left ? "flex min-h-0 flex-1 flex-col overflow-auto" : "hidden"} />
          </aside>
          <main className={cn("min-w-0 flex-1", mainClass)}>{children}</main>
          <aside
            aria-label="Inspector"
            className={cn("bg-card hidden w-[332px] shrink-0 flex-col border-l", showRight && "xl:flex")}
          >
            {inspector && !claims.opened ? (
              <div className="flex h-10 shrink-0 items-center justify-between border-b pr-2 pl-4">
                <span className={EYEBROW}>Inspector</span>
                <button
                  type="button"
                  onClick={inspector.toggle}
                  title="Close (⌘J opens it again)"
                  aria-label="Close the inspector"
                  className="text-muted-foreground hover:bg-accent hover:text-foreground flex size-7 items-center justify-center rounded-md transition-colors"
                >
                  <X className="size-4" />
                </button>
              </div>
            ) : null}
            {claims.right || !inspector ? null : (
              <div className="min-h-0 flex-1 overflow-auto">{inspector.content}</div>
            )}
            <div ref={setRight} className={claims.right ? "min-h-0 flex-1 overflow-auto" : "hidden"} />
          </aside>
        </div>
        {time ? (
          <div className="bg-card flex min-h-0 min-w-0 flex-col border-t">
            {folded && timeFold ? (
              <button
                type="button"
                onClick={timeFold.toggle}
                aria-expanded={false}
                aria-controls="time-panel"
                aria-label={timeButtonName(false, timeFold.title, timeFold.note)}
                data-time-fold
                className="hover:bg-muted flex h-9 w-full shrink-0 items-center gap-2 px-3 text-left sm:hidden"
              >
                <span className="min-w-0 truncate text-[12.5px] font-semibold">{timeFold.title}</span>
                {timeFold.note ? <span className="text-muted-foreground min-w-0 truncate font-mono text-[11px]">{timeFold.note}</span> : null}
                <ChevronDown className="text-muted-foreground ml-auto size-4 shrink-0" aria-hidden />
              </button>
            ) : null}
            {/* Folded, the panel stays mounted (Play and the bars keep their place) but is out of layout, focus and the accessibility tree. */}
            <div id="time-panel" className={cn("min-h-0 min-w-0 flex-1", folded && "max-sm:hidden")}>
              {time}
            </div>
          </div>
        ) : null}
        {status}
        {overlay}
      </div>
      </ShellNav.Provider>
    </Slots.Provider>
  );
}

/** A repository's name without its host, as the design shows it. A repository synced from a folder on
 *  this machine (`file:/…` or an absolute path) shows only the folder's name: the path names a person's
 *  home folder, and a page never shows a local path. */
export const shortName = (repo: string) => {
  if (/^(file:|\/)/.test(repo)) return repo.replace(/^file:(\/\/)?/, "").replace(/\/+$/, "").split("/").pop() || repo;
  return repo.replace(/^github\.com\//, "");
};

/** The design's top bar: the logo, the picker (the repository and where in it, or the lake), the command
 *  bar (⌘K: Search, views/search.tsx: files, symbols, commits, lines of code, people,
 *  repositories, pages and plain-language questions), the app's own controls, and the inspector's toggle. */
export function TopBar({
  picker,
  find,
  onFind,
  inspector,
}: {
  picker: ReactNode;
  find: string;
  onFind: () => void;
  inspector?: { open: boolean; toggle: () => void };
}) {
  const end = useContext(ShellEnd);
  return (
    <header className="bg-card sm:col-span-2 flex min-w-0 items-center gap-3 border-b pr-3">
      <HomeLink className="flex shrink-0 items-center gap-3 self-stretch">
        <span className="flex w-14 items-center justify-center self-stretch border-r">
          <AhtoMark className="size-[22px]" />
        </span>
        <span className="hidden shrink-0 flex-col leading-none sm:flex">
          <span className="text-[14px] font-semibold tracking-[-0.01em]">ahto</span>
          <span className="text-muted-foreground mt-0.5 font-mono text-[10px]">code lake</span>
        </span>
      </HomeLink>
      {picker}
      <div className="flex min-w-0 flex-1 justify-center">
        <button
          type="button"
          onClick={onFind}
          className="bg-background/60 text-muted-foreground hover:border-foreground/20 flex h-[30px] w-full max-w-[560px] min-w-[30px] items-center justify-center gap-2 overflow-hidden rounded-lg border px-2 text-left text-[13px] transition-colors sm:justify-start sm:px-3"
          aria-label={find}
        >
          <Search className="size-3.5 shrink-0" />
          <span className="hidden min-w-0 flex-1 truncate sm:block">{find}</span>
          <KeyHint combo="⌘K" wide />
        </button>
      </div>
      <div className="flex shrink-0 items-center gap-1.5">
        {end}
        {inspector ? (
          <button
            type="button"
            onClick={inspector.toggle}
            title={`${inspector.open ? "Hide" : "Show"} the inspector (⌘J)`}
            aria-label={`${inspector.open ? "Hide" : "Show"} the inspector`}
            aria-pressed={inspector.open}
            className={cn(
              "text-muted-foreground hover:bg-accent hover:text-foreground hidden size-8 items-center justify-center rounded-md transition-colors xl:flex",
              inspector.open && "text-foreground",
            )}
          >
            <PanelRight className="size-4" />
          </button>
        ) : null}
      </div>
    </header>
  );
}

/** The picker's look: a bordered button-height control in the top bar. */
const PICKER =
  "hover:bg-accent aria-expanded:bg-accent flex h-[30px] min-w-0 shrink items-center gap-2 rounded-lg border px-2.5 transition-colors";

/** The top bar's picker: `label` on a button that opens the lake's repositories (each to `hrefOf` it, its Overview by default,
 *  `current` ticked), then All repositories and, where the add dialog lives, Add repository. Both the
 *  lake pages ("Local lake") and a repository's pages (its name and ref) use it. */
export function RepoMenu({
  label,
  current,
  onAdd,
  hrefOf = overviewOf,
}: {
  label: ReactNode;
  current?: string;
  onAdd?: () => void;
  hrefOf?: (repo: string) => string;
}) {
  const [open, setOpen] = useState(false);
  const close = useCallback(() => setOpen(false), []);
  const box = useDismiss(open, close);
  const repos = useRepos();
  const ITEM = MENU_ITEM;
  return (
    <div ref={box} className="relative min-w-0 shrink">
      <button
        type="button"
        aria-haspopup="menu"
        aria-expanded={open}
        title="Repositories in this lake"
        onClick={() => setOpen(!open)}
        className={cn(PICKER, "max-w-full")}
      >
        {label}
        <ChevronDown className={cn("text-muted-foreground size-3.5 shrink-0 transition-transform", open && "rotate-180")} />
      </button>
      {open ? (
        <div
          role="menu"
          aria-label="Repositories in this lake"
          className="bg-background absolute top-full left-0 z-50 mt-1.5 w-[min(20rem,calc(100vw-2rem))] rounded-xl border p-1 shadow-lg"
        >
          <p className={cn(EYEBROW, "px-2 pt-1.5 pb-1")}>Repositories in this lake</p>
          {repos.error ? (
            <p className="text-destructive px-2 py-1.5 text-[12.5px]">{repos.error}</p>
          ) : !repos.data ? (
            <p className="text-muted-foreground px-2 py-1.5 text-[12.5px]">Loading…</p>
          ) : repos.data.length === 0 ? (
            <p className="text-muted-foreground px-2 py-1.5 text-[12.5px]">No repositories yet.</p>
          ) : (
            <ul className="max-h-[50vh] overflow-y-auto">
              {repos.data.map((r) => (
                <li key={r.name}>
                  <a role="menuitem" href={hrefOf(r.name)} aria-current={r.name === current || undefined} className={ITEM}>
                    <Dot tone="ok" className="size-1.5" />
                    <span className="min-w-0 flex-1 truncate font-medium">{shortName(r.name)}</span>
                    {r.defaultBranch ? (
                      <span className="text-muted-foreground font-mono text-[11px]">{shortRef(r.defaultBranch)}</span>
                    ) : null}
                    {r.name === current ? <Check /> : null}
                  </a>
                </li>
              ))}
            </ul>
          )}
          <div className="mt-1 border-t pt-1">
            <a role="menuitem" href="#/code" className={ITEM}>
              <FolderGit2 /> All repositories
            </a>
            {onAdd ? (
              <button
                type="button"
                role="menuitem"
                onClick={() => {
                  close();
                  onAdd();
                }}
                className={ITEM}
              >
                <Plus /> Add repository
              </button>
            ) : null}
          </div>
        </div>
      ) : null}
    </div>
  );
}

function RepoPicker({ here, branch }: { here: At; branch?: string }) {
  return (
    <RepoMenu
      current={here.repo}
      hrefOf={(repo) => switchRepoHref(location.hash, repo)}
      label={
        <>
          <Dot tone="ok" className="size-1.5" />
          <span className="truncate text-[13px] font-semibold">{shortName(here.repo)}</span>
          <span className="text-muted-foreground hidden truncate font-mono text-[12px] md:inline">
            · {shortRef(here.ref || branch || "HEAD")}
            {here.commit ? ` @ ${here.commit.slice(0, 7)}` : ""}
          </span>
        </>
      }
    />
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
  // The repository itself is the tree's first row, so the whole project is one click away from any folder
  // or file (owner, 2026-11-27: "i cannot by any means go back to all and whole overview").
  const atRoot = current === "";
  return (
    <>
      <a
        href={folderHref("")}
        data-tree-root
        aria-current={atRoot ? "page" : undefined}
        title={`The whole of ${here.repo}`}
        className={cn(
          "flex h-7 items-center gap-1.5 pr-2 pl-2 text-[12.5px] font-medium",
          atRoot ? "bg-accent text-foreground" : "hover:bg-accent/60",
        )}
      >
        <FolderGit2 className="text-muted-foreground size-3.5 shrink-0" aria-hidden />
        <span className="min-w-0 truncate">{here.repo.split("/").slice(-2).join("/")}</span>
      </a>
      <FolderNode
        here={here}
        dir=""
        depth={0}
        open={open}
        toggle={toggle}
        folderHref={folderHref}
        current={current}
        canvas={lens === "canvas"}
      />
    </>
  );
}

/** "Probes in this repository", under the tree, as the canvas Probe frame has it: the open probes whose line is in
 *  this repository, each linking to its page. Shown only where the Debugger is (not on a public or remote gateway,
 *  nor when the caller may not list probes), and only when there is one. */
function RepoProbes({ repo }: { repo: readonly (string | undefined)[] }) {
  const info = useNotifications().gateway.data?.info;
  if (!info || debugOff(info) || info.denied_rpcs?.includes("ahto.debug.v1.DebugService.ListProbes")) return null;
  return <RepoProbeList repo={repo} />;
}

function RepoProbeList({ repo }: { repo: readonly (string | undefined)[] }) {
  const list = useLoad((s) => listProbes({ page_size: 500 }, s), "repo-probes", LIVE_EVERY);
  const rows = list.data ? repoProbes(list.data.probes, repo) : [];
  if (!rows.length) return null;
  return (
    <section aria-label="Probes in this repository" className="border-border mt-3 border-t pt-3 pb-1">
      <div className="mb-1.5 flex items-center justify-between gap-2 px-3.5">
        <span className={EYEBROW}>Probes in this repository</span>
        <span className="text-muted-foreground font-mono text-[11px] tabular-nums">{rows.length}</span>
      </div>
      {rows.map((r) => (
        <a key={r.id} href={r.href} title={r.title} className="hover:bg-accent/60 flex items-center gap-2.5 px-3.5 py-1.5">
          <span aria-hidden className="flex w-3.5 shrink-0 justify-center">
            <span
              className={cn(
                "block bg-[var(--brand-amber)]",
                r.kind === "logpoint" ? "size-[7px] rotate-45 rounded-[2px]" : r.kind === "record" ? "size-[8px] rounded-[1.5px]" : "size-[9px] rounded-full",
              )}
            />
          </span>
          <span className="flex min-w-0 flex-col">
            <span className="truncate font-mono text-[12.5px]">{r.where}</span>
            <span className="text-muted-foreground truncate text-[11px]">{r.meta}</span>
          </span>
        </a>
      ))}
    </section>
  );
}

/** The event a file click in the explorer sends in the Canvas lens (views/canvas.tsx puts it on the board). */
export const CANVAS_ADD = "ahto:canvas-add";

function FolderNode(props: {
  here: At;
  dir: string;
  depth: number;
  open: Set<string>;
  toggle: (p: string) => void;
  folderHref: (p: string) => string;
  current: string;
  /** In the Canvas lens a file goes on the board (CANVAS_ADD) rather than opening in Code. */
  canvas?: boolean;
}) {
  const { here, dir, depth, open, toggle, folderHref, current, canvas } = props;
  const t = useLoad(
    () => getTree(here.repo, here.commit, dir),
    `${here.repo}\u0000${here.commit}\u0000${dir}`,
  );
  // While Play runs the folder is drawn from the frame's files (a folder with nothing under it then is empty).
  const play = usePlay();
  const entries = play ? (entriesAt(play.files, dir) ?? []) : t.data?.entries;
  if (!entries)
    return t.error ? <ReadFailed title="Could not read this folder" error={t.error} retry={t.reload} className="m-2 p-3" /> : null;
  const pad = { paddingLeft: 8 + depth * 12 };
  return (
    <ul
      role={depth ? "group" : "tree"}
      aria-label={depth ? undefined : "Folders and files"}
    >
      {sortEntries(entries).map((e) => {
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
                        ref: play?.commit ?? (here.ref || "HEAD"),
                        path: e.path,
                      })
                }
                onClick={
                  folder
                    ? isOpen
                      ? undefined
                      : () => toggle(e.path)
                    : canvas
                      ? (ev) => {
                          if (ev.metaKey || ev.ctrlKey || ev.shiftKey || ev.button !== 0) return;
                          ev.preventDefault();
                          window.dispatchEvent(new CustomEvent(CANVAS_ADD, { detail: { path: e.path } }));
                        }
                      : undefined
                }
                className="flex min-w-0 flex-1 items-center gap-1.5"
                title={canvas && !folder ? `Add ${e.path} to the canvas` : e.path}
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
        <>
          <Outline here={here} path={file} lines={route.view === "blob" ? route.lines : undefined} />
          <FileFacts here={here} path={file} lines={route.view === "blob" ? route.lines : undefined} />
        </>
      ) : (
        <Suspense fallback={<Sec title="Lately"><Note>Loading…</Note></Sec>}>
          <OverviewSide here={here} path={path} />
        </Suspense>
      )}
      <PathPulse here={here} path={path} />
    </div>
  );
}

/** One inspector section, the design canvas's `.sec` (v19): 14px by 16px, a rule below, a small-caps head.
 *  `sentence` writes the head as the Debugger's canvas does: sentence case in the text colour. */
export function Sec({
  title,
  aside,
  sentence,
  children,
}: {
  title: string;
  aside?: ReactNode;
  sentence?: boolean;
  children: ReactNode;
}) {
  return (
    <section className="border-b px-4 py-3.5">
      <div className="mb-2.5 flex min-h-5 items-center justify-between gap-2">
        <h3
          className={
            sentence
              ? "min-w-0 truncate text-[12.5px] font-semibold"
              : "text-muted-foreground text-[10.5px] font-semibold tracking-[0.09em] uppercase"
          }
        >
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
  if (!f.data) return f.error ? <ReadFailed title="Could not read this file" error={f.error} retry={f.reload} /> : null;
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
          <LineBlame repo={here.repo} commit={here.commit} path={path} lines={lines} />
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
                    {landedMs(c) ? ` · ${dayText(landedMs(c))}` : ""} ·{" "}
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

/** The Outline at the top of the inspector: what the open file declares (a README's headings, a Go file's
 *  funcs and types), each a link to its line; the declaration holding the selected line is marked. It sat
 *  under the Explorer until the owner asked for it on the right, at the top (2026-11-25). */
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
    <section className="flex flex-col border-b py-2" aria-label="Outline">
      <div className="flex h-8 shrink-0 items-center justify-between gap-2 px-4">
        <h3 className="text-muted-foreground text-[10.5px] font-semibold tracking-[0.09em] uppercase">Outline</h3>
        <span className="text-muted-foreground truncate font-mono text-[10.5px]">{path.split("/").pop()}</span>
      </div>
      <ul className="max-h-[38vh] overflow-auto">
        {syms.map((s, i) => (
          <li key={`${s.line} ${s.name}`}>
            <a
              href={formatCode({ view: "blob", repo: here.repo, ref: here.ref || "HEAD", path, lines: { from: s.line, to: s.line } })}
              className={cn(
                "grid h-[26px] grid-cols-[40px_1fr_auto] items-center gap-1.5 px-4 font-mono text-[12px]",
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
    </section>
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
  const { buckets, error } = useActivity(here, path, "month");
  // While Play runs the months end at its frame, and upkeep is judged there (monthsAsOf).
  const play = usePlay();
  const start = play?.start;
  const end = play?.end;
  const at = useMemo(
    () => (buckets ? monthsAsOf(buckets, now, start === undefined || end === undefined ? null : { start, end }) : null),
    [buckets, now, start, end],
  );
  return { months: at?.months ?? null, asOf: at?.asOf ?? now, error, now };
}

/** A path's activity per `scale` bucket from GetActivity, only the buckets with commits, oldest first; null
 *  while the buckets of this scale load (the last scale's are never passed off as this one's). */
export function useActivity(here: At, path: string, scale: Scale) {
  const a = useLoad(
    // No commit yet (a ref still resolving): nothing is asked, and the last buckets stay drawn.
    // (Its wait ends when the commit comes and this load is dropped, so it never holds up readsSettled.)
    (signal) =>
      here.commit
        ? getActivity(here.repo, here.commit, path, scale).then((bs) => ({ scale, bs }))
        : new Promise<never>((_, no) => signal.addEventListener("abort", () => no(signal.reason))),
    `${here.repo}\u0000${here.commit}\u0000${path}\u0000${scale}`,
  );
  const buckets = useMemo(
    (): Bucket[] | null =>
      a.data?.scale === scale
        ? a.data.bs.map((b) => {
            const start = b.start ? timestampMs(b.start) : 0;
            const stop = bucketStop(start, { commit: b.commit, time: b.authorTime ? timestampMs(b.authorTime) : 0, first: b.firstCommit });
            return { start, commits: Number(b.commits), authors: Number(b.authors), stop };
          })
        : null,
    [a.data, scale],
  );
  return { buckets, error: a.error };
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

export const monthText = (ms: number) =>
  new Date(ms).toLocaleString("en", { month: "short", year: "numeric", timeZone: "UTC" });
export const monthsText = (n: number) => `${n} ${n === 1 ? "month" : "months"}`;

/** Why the pill says what it says, in one sentence quoting the rule (UPKEEP_MONTHS). */
export function upkeepWhy(u: ReturnType<typeof upkeep>, now: number): string {
  if (u.state === "unknown") return "The lake has no commits for this path yet, so there is nothing to judge.";
  const { slowing, unmaintained } = UPKEEP_MONTHS;
  const since =
    u.idle === 0
      ? `The last commit was this month (${monthText(u.last!)}).`
      : `The last commit was in ${monthText(u.last!)}, ${monthsText(u.idle)} before ${monthText(now)}.`;
  const rule =
    u.state === "active"
      ? `A commit within ${slowing} months reads as maintained.`
      : u.state === "slowing"
        ? `${slowing} to ${unmaintained} months without a commit reads as slowing down.`
        : `${unmaintained} months or more without a commit reads as not maintained.`;
  return `${since} ${rule}`;
}

/** Is it looked after: the upkeep pill. Hovering it shows the proof and clicking pins it: the rule, the
 *  numbers it was judged on and the last 24 months of commits from the lake. */
export function UpkeepPill({ months, now }: { months: Month[]; now: number }) {
  const u = upkeep(months, now);
  const { open, box, show, close, enter, leave, style } = useHoverPanel<HTMLSpanElement>();
  const recent = months.slice(-24);
  const { slowing, unmaintained } = UPKEEP_MONTHS;
  const scale: [UpkeepState, string][] = [
    ["active", `under ${slowing} mo`],
    ["slowing", `${slowing}–${unmaintained} mo`],
    ["unmaintained", `${unmaintained}+ mo`],
  ];
  return (
    <span
      ref={box}
      className="inline-flex"
      onPointerEnter={(e) => enter(e)}
      onPointerLeave={leave}
    >
      <button
        type="button"
        aria-haspopup="dialog"
        aria-expanded={open !== false}
        aria-label={`${UPKEEP_TEXT[u.state]}: why`}
        onClick={() => (open === "pinned" ? close() : show("pinned"))}
        className="focus-visible:ring-ring/50 cursor-pointer rounded-md outline-none focus-visible:ring-[3px]"
      >
        <Pill square tone={UPKEEP_TONE[u.state]}>
          {UPKEEP_TEXT[u.state]}
          <Info className="size-3 opacity-70" />
        </Pill>
      </button>
      {open && style ? (
        <div
          role="dialog"
          aria-label={`Why ${UPKEEP_TEXT[u.state]}`}
          style={style}
          className={HOVER_PANEL}
        >
          <p className={EYEBROW}>Why “{UPKEEP_TEXT[u.state]}”</p>
          <p className="mt-1.5 text-[12.5px] leading-snug">{upkeepWhy(u, now)}</p>
          <div className="mt-2.5 grid grid-cols-3 gap-1">
            {scale.map(([s, range]) => (
              <div
                key={s}
                className={cn(
                  "rounded-md border px-1.5 py-1 text-[11px] leading-tight",
                  s === u.state ? "bg-accent" : "text-muted-foreground border-transparent",
                )}
              >
                <Dot tone={UPKEEP_DOT[s]} className="mr-1 inline-block size-1.5 align-middle" />
                {UPKEEP_TEXT[s]}
                <span className="text-muted-foreground block font-mono text-[10.5px]">{range}</span>
              </div>
            ))}
          </div>
          {u.state !== "unknown" ? (
            <div className="mt-2.5">
              <Kv
                rows={[
                  ["Last commit", monthText(u.last!)],
                  ["Without a commit", monthsText(u.idle)],
                  ["Last 12 months", `${u.lastYear.toLocaleString("en")} commits`],
                  ["All time", `${u.total.toLocaleString("en")} commits`],
                ]}
              />
            </div>
          ) : null}
          {recent.length ? (
            <div className="mt-2.5">
              <Bars months={recent} height={36} />
              <div className="text-muted-foreground mt-1 flex justify-between font-mono text-[10.5px]">
                <span>{monthText(recent[0].start)}</span>
                <span>commits per month</span>
                <span>{monthText(recent[recent.length - 1].start)}</span>
              </div>
            </div>
          ) : null}
          <p className="text-muted-foreground mt-2.5 text-[11px] leading-snug">
            From this path's commits in the lake. The thresholds are ahto's first cut, not an industry standard.
          </p>
        </div>
      ) : null}
    </span>
  );
}

/** The upkeep state as a Dot tone. */
export const UPKEEP_DOT = { active: "ok", slowing: "warn", unmaintained: "bad", unknown: "idle" } as const;

function PathPulse({ here, path }: { here: At; path: string }) {
  const { months, error, asOf } = useMonths(here, path);
  if (error) return <Note>{error}</Note>;
  if (!months) return null;
  const u = upkeep(months, asOf);
  const total = months.reduce((n, m) => n + m.commits, 0);
  const rows: [string, ReactNode][] = [["Commits", total.toLocaleString("en")]];
  if (u.last !== undefined)
    rows.push(["Last active", new Date(u.last).toISOString().slice(0, 7)]);
  if (u.state !== "unknown") rows.push(["Idle", `${u.idle} mo`]);
  rows.push(["Last 12 months", `${u.lastYear} commits`]);
  return (
    <Sec title="Upkeep" aside={<UpkeepPill months={months} now={asOf} />}>
      <Kv rows={rows} />
      {total ? (
        <div className="mt-3">
          <Bars months={months} height={36} />
        </div>
      ) : null}
    </Sec>
  );
}

/** Commits per bucket (a month unless `scale` says otherwise) as bars 1px apart; a bucket without commits is a
 *  2px stub (the design canvas's time bar, v19). The hovered bucket says its numbers, in a tip or through
 *  `onHover`; with `onPick` each bucket is a button (`shift` when Shift was held, to extend a range). With
 *  `onRange`, dragging across the bars selects the buckets dragged over; `range` is drawn as a band, the bars
 *  outside it dimmed. */
export function Bars({
  months,
  height,
  onHover,
  onPick,
  current = -1,
  scale = "month",
  range = null,
  onRange,
  picked = null,
  onClear,
}: {
  /** The buckets, and any folded stretches without commits between them (see `fillBuckets`). */
  months: Slot[];
  height: number;
  onHover?: (m: Slot | null) => void;
  onPick?: (m: Bucket, shift: boolean) => void;
  /** The bucket shown now (the time bar playing), drawn like a hovered one. */
  current?: number;
  scale?: Scale;
  range?: Range | null;
  onRange?: (r: Range) => void;
  /** The start of the bucket picked (the month listed), drawn pressed; picking it again lets it go. */
  picked?: number | null;
  /** Clears `range`, from a × on its band. */
  onClear?: () => void;
}) {
  const [hover, setHover] = useState<number | null>(null);
  const [preview, setPreview] = useState<Range | null>(null);
  const box = useRef<HTMLDivElement>(null);
  const drag = useRef<{ from: number; to: number; moved: boolean } | null>(null);
  const dragged = useRef(false);
  const max = Math.max(1, ...months.map((m) => m.commits));
  const h = hover === null ? null : months[hover];
  const pick = (i: number | null) => {
    setHover(i);
    onHover?.(i === null ? null : months[i]);
  };
  // The bucket under `x`, from where the pointer is rather than what it is over: a touch keeps sending its
  // moves to the bar it began on.
  const indexAt = (x: number) => {
    const r = box.current!.getBoundingClientRect();
    return Math.max(0, Math.min(months.length - 1, Math.floor(((x - r.left) / r.width) * months.length)));
  };
  // A slot's end: a folded stretch ends where it does, a bucket one step on.
  const end = (m: Slot) => (m.gap ? m.gap.to : add(m.start, scale, 1));
  // The time the slots from `a` to `b` cover; a drag that ends on a folded stretch stops at the bucket beside it.
  const spanOf = (a: number, b: number): Range => {
    let lo = Math.min(a, b);
    let hi = Math.max(a, b);
    if (months[lo].gap && lo < hi) lo++;
    if (months[hi].gap && hi > lo) hi--;
    return { from: months[lo].start, to: end(months[hi]) };
  };
  // A drag ends wherever the pointer is let go, on the bars or not.
  useEffect(() => {
    if (!onRange) return;
    const up = () => {
      const d = drag.current;
      drag.current = null;
      if (!d) return;
      setPreview(null);
      if (d.moved) {
        dragged.current = true;
        setTimeout(() => (dragged.current = false), 0);
        onRange(spanOf(d.from, d.to));
      }
    };
    window.addEventListener("pointerup", up);
    window.addEventListener("pointercancel", up);
    return () => {
      window.removeEventListener("pointerup", up);
      window.removeEventListener("pointercancel", up);
    };
  });
  const shown = preview ?? range;
  const inside = (m: Slot) => !shown || (m.start < shown.to && end(m) > shown.from);
  let band: { left: number; width: number } | null = null;
  if (shown && months.length) {
    const i0 = months.findIndex((m) => end(m) > shown.from);
    let i1 = months.length - 1;
    while (i1 >= 0 && months[i1].start >= shown.to) i1--;
    if (i0 >= 0 && i0 <= i1) band = { left: (i0 / months.length) * 100, width: ((i1 - i0 + 1) / months.length) * 100 };
  }
  return (
    <div className="relative">
      {band ? (
        <div
          className="pointer-events-none absolute inset-y-0 rounded-[2px] border-x border-[var(--brand-amber)] bg-[var(--brand-amber)]/10"
          style={{ left: `${band.left}%`, width: `${band.width}%` }}
          data-time-range
        >
          {onClear && range && !preview ? (
            <button
              type="button"
              onClick={onClear}
              aria-label="Clear the range"
              title="Clear the range (Esc)"
              className="bg-background pointer-events-auto absolute -top-2 -right-2 z-10 flex size-4 items-center justify-center rounded-full border border-[var(--brand-amber)] text-[var(--brand-amber)] shadow-sm hover:bg-[var(--brand-amber)] hover:text-white"
              data-time-range-clear
            >
              <X className="size-2.5" strokeWidth={3} />
            </button>
          ) : null}
        </div>
      ) : null}
      <div
        ref={box}
        className={cn("relative flex items-end", onRange && "touch-none select-none")}
        style={{ height }}
        role={onPick ? "group" : "img"}
        aria-label={`Commits per ${scale}`}
        onMouseLeave={() => pick(null)}
        onPointerDown={
          onRange
            ? (e) => {
                if (e.button !== 0 || e.shiftKey || !months.length) return;
                const i = indexAt(e.clientX);
                drag.current = { from: i, to: i, moved: false };
              }
            : undefined
        }
        onPointerMove={
          onRange
            ? (e) => {
                const d = drag.current;
                if (!d) return;
                const i = indexAt(e.clientX);
                if (i === d.to) return;
                d.to = i;
                d.moved ||= i !== d.from;
                if (d.moved) setPreview(spanOf(d.from, d.to));
              }
            : undefined
        }
      >
        {months.map((m, i) => {
          if (m.gap)
            // A folded stretch without commits: a dashed mark, not a bucket to pick.
            return (
              <div
                key={m.start}
                className="flex h-full min-w-0 flex-1 items-end justify-center"
                title={bucketLine(m, scale)}
                data-gap={rangeText(m.gap, scale)}
                onMouseEnter={() => pick(i)}
              >
                <div className={cn("border-muted-foreground/50 h-3/5 w-0 border-l border-dashed", !inside(m) && "opacity-35")} />
              </div>
            );
          const Col = onPick ? "button" : "div";
          const label = bucketText(m.start, scale);
          const isPicked = picked != null && m.start === picked;
          return (
            <Col
              key={m.start}
              {...(onPick
                ? {
                    type: "button" as const,
                    "aria-label": bucketLine(m, scale),
                    "aria-pressed": isPicked,
                    "data-bucket": label,
                    ...(scale === "month" ? { "data-month": label } : {}),
                    ...(range ? { "data-in-range": inside(m) } : {}),
                    onClick: (e: React.MouseEvent) => {
                      if (!dragged.current) onPick(m, e.shiftKey);
                    },
                    onFocus: () => pick(i),
                    onBlur: () => pick(null),
                  }
                : {})}
              className={cn(
                "flex h-full min-w-0 flex-1 items-end justify-center",
                onPick && "cursor-pointer focus-visible:outline-2 focus-visible:outline-[var(--brand-amber)]",
              )}
              onMouseEnter={() => pick(i)}
            >
              {/* The column is the whole slot, so there is no dead gap to miss; the bar keeps 1px of air. */}
              <div
                className={cn(
                  "w-[calc(100%-1px)] rounded-[1px] transition-opacity",
                  !m.commits
                    ? "bg-border"
                    : hover === i || current === i || isPicked
                      ? "bg-[var(--brand-amber)]"
                      : "bg-[var(--tone-blue)]/80",
                  isPicked && "ring-1 ring-[var(--brand-amber)] ring-offset-1 ring-offset-[var(--background)]",
                  !inside(m) && "opacity-35",
                )}
                style={{
                  height: m.commits ? Math.max(3, (m.commits / max) * height) : 2,
                }}
              />
            </Col>
          );
        })}
      </div>
      {!onHover && h ? (
        <div className="bg-popover text-popover-foreground pointer-events-none absolute -top-7 left-1/2 -translate-x-1/2 rounded-md border px-2 py-0.5 font-mono text-[11px] whitespace-nowrap shadow-sm">
          {bucketLine(h, scale)}
        </div>
      ) : null}
    </div>
  );
}

const bucketLine = (m: Slot, scale: Scale) =>
  m.gap
    ? `No commits ${rangeText(m.gap, scale)} · ${plural(stepsBetween(m.gap.from, m.gap.to, scale), scale)}`
    : `${bucketText(m.start, scale)} · ${plural(m.commits, "commit")} · ${plural(m.authors, "author")}`;

// ── The time bar and the status bar ─────────────────────────────────────────

/** Where the time bar keeps Play's speed in this browser. */
const SPEED_KEY = "ahto.timebar.speed";
/** The longest Play waits for a stop's view to draw before it moves on anyway. */
const PLAY_DRAW_CAP_MS = 10_000;
/** Resolves once the browser has painted what was just set (two animation frames), or after half a second in
 *  a tab that does not paint (hidden). */
const painted = () =>
  new Promise<void>((resolve) => {
    const t = setTimeout(resolve, 500);
    requestAnimationFrame(() =>
      requestAnimationFrame(() => {
        clearTimeout(t);
        resolve();
      }),
    );
  });
/** The narrowest a bar gets before the time bar shows a window of them, with ‹ › to move it. */
const BAR_MIN_PX = 6;
/** The time bar's scales, as words. */
const SCALE_TEXT: Record<Scale, [short: string, bar: string]> = { year: ["Y", "a year"], month: ["M", "a month"], day: ["D", "a day"], hour: ["H", "an hour"] };

/** Commits per year, month or day of the path you are at, from the first to now (the design canvas's time
 *  bar, v19: a 150px label block, Play, 38px bars, their years or months under them, a Now chip). When the
 *  buckets do not fit the bar's width, it shows a window of them, kept on the range or the commit you are at,
 *  with ‹ › and the wheel to move it. Dragging across the bars (or a Shift-click after a click) selects a time
 *  range; Zoom fits the bar to it at the finest scale that holds it.
 *
 *  Play walks the path through its own history: every bucket it changed in, at that bucket's newest commit,
 *  the same view at that commit (any commit is a ref, so the tree, the file, the City and the Overview all
 *  stand as they were), then back to now; with a range, only the buckets in it, pausing at its end. On a file
 *  each step shows the file's changes in that bucket, before and after. The bars stay those of where you came
 *  from; the bucket you are at is marked. A bar on the City rebuilds the city as it stood then, on a file it
 *  shows that bucket's changes; on the Overview a month lists that month's commits (`onPick`), and a year or
 *  day goes to the repository as it stood then. */
function TimeBar({
  here,
  lens,
  file,
  onPick,
  travel,
  play: shown,
  onFrame,
  onScale,
  fold,
}: {
  here: At;
  lens: LensId;
  file: boolean;
  onPick?: (m: Month) => void;
  /** Opens the same view at `ref` ("" is the default branch); on a file, with `vs` its changes against it. */
  travel: (ref: string, vs?: string) => void;
  /** The frame Play shows in place (null: the views show `here`). */
  play: Playing | null;
  onFrame: (p: Playing | null) => void;
  /** Told the scale the bars are at, so the page's folded bar names them. */
  onScale?: (s: Scale) => void;
  /** Below sm the panel can be folded away: its title row carries the button that closes it. */
  fold?: { open: boolean; toggle: () => void; name: string };
}) {
  const away = isCommitId(here.ref);
  // Where Play started from, to come back to and to read the bars and stops at; arriving at a commit by its
  // address, the default branch.
  const [home, setHome] = useState<{ ref: string; commit: string } | null>(null);
  useEffect(() => {
    if (!away) setHome(null);
  }, [away]);
  const head = useSourceLoad(() => commitOf(here.repo, "HEAD"), `${here.repo}\u0000HEAD`);
  // Off a commit, the tip is this ref once it has resolved (the bar stays mounted while it does).
  const tip = !away ? (here.commit ? { ref: here.ref, commit: here.commit } : null) : (home ?? (head.data ? { ref: "", commit: head.data } : null));
  const [scale, setScale] = useState<Scale>("month");
  useEffect(() => onScale?.(scale), [onScale, scale]);
  const { buckets, error } = useActivity({ ...here, commit: tip?.commit ?? here.commit }, here.path, scale);
  const now = useNow();
  // When the commit you are at was made, to mark its bucket.
  const at = useSourceLoad(
    () => (away ? getCommit(here.repo, here.ref).then((c) => (c.author?.time ? timestampMs(c.author.time) : null)) : Promise.resolve(null)),
    `${here.repo}\u0000${away ? here.ref : ""}\u0000time`,
  );
  const [hover, setHover] = useState<Slot | null>(null);
  const [playing, setPlaying] = useState(false);
  const [speed, setSpeedState] = useState<PlaySpeed>(() => {
    try {
      return playSpeedOf(localStore()?.getItem(SPEED_KEY));
    } catch {
      return "1";
    }
  });
  const setSpeed = (s: PlaySpeed) => {
    setSpeedState(s);
    try {
      localStore()?.setItem(SPEED_KEY, s);
    } catch {
      /* kept for this page only */
    }
  };
  const [reading, setReading] = useState<number | null>(null);
  const [failed, setFailed] = useState<string | null>(null);
  const [note, setNote] = useState<string | null>(null);
  // The selected time range; the window's first bucket when you moved it (null: kept on the range or on
  // where you are); the last bucket clicked, for a Shift-click to extend from.
  const [range, setRange] = useState<Range | null>(null);
  const [pan, setPan] = useState<number | null>(null);
  const [lastPick, setLastPick] = useState<number | null>(null);
  const { ref: barsRef, w: wide } = useSize();
  useEffect(() => {
    setRange(null);
    setPan(null);
    setLastPick(null);
  }, [here.repo]);

  // The buckets the path changed in at the tip (the bars' own, from GetActivity), the stops Play steps through.
  // Each stop is read on its own from its bucket's window (one StreamHistory with since and until, kept by its
  // address; ListHistory pages on a lake without it), never the whole history up front: the whole of
  // torvalds/linux is 77,748 commits and took 198 s to stream, one month of it 0.9 s (owner, 2026-11-27:
  // "history read is really slow"). Both are on the author time, as the bars are.
  const starts = useMemo(() => (buckets ? stopStarts(buckets) : null), [buckets]);
  const stopIn = useCallback(
    (start: number, heard = true): Promise<Stop | null> => {
      if (!tip) return Promise.resolve(null);
      // The bar's own bucket names its stop: no history read at all.
      const own = buckets?.find((b) => b.start === start)?.stop;
      if (own) return Promise.resolve(own);
      const p = historyBetween(here.repo, tip.commit, here.path, start, add(start, scale, 1), heard ? setReading : undefined).then(
        (cs) => stopsOf(cs.map((c) => ({ commit: c.commit, time: c.authorTime ? timestampMs(c.authorTime) : 0 })), scale).find((s) => s.start === start) ?? null,
      );
      return heard ? p.finally(() => setReading(null)) : p;
    },
    [here.repo, here.path, tip?.commit, scale, buckets], // eslint-disable-line react-hooks/exhaustive-deps
  );

  // Where a Play from the start begins (the first bucket, or the range's), marked at once while its first
  // frame is still read, so the marker never waits at the commit you were at (owner, 2026-11-27: "it does not
  // move things to ABSOLUTE BEGINNING").
  const [cue, setCue] = useState<number | null>(null);
  useEffect(() => {
    if (!playing) setCue(null);
  }, [playing]);
  useEffect(() => setCue(null), [here.repo, here.ref, here.path]);
  // The time you are at: the bucket Play shows, where Play begins, or the commit you are at (null at the tip).
  const when = shown ? shown.start : cue != null ? cue : away ? (at.data ?? null) : null;
  // The bars' axis (long runs with no commits fold into one slot) and the window of it they show.
  const last = buckets?.length ? Math.max(now, buckets[buckets.length - 1].start) : now;
  const axis = useMemo(() => (buckets?.length ? axisOf(buckets, scale, last) : null), [buckets, scale, startOf(last, scale)]); // eslint-disable-line react-hooks/exhaustive-deps
  const cap = wide ? Math.max(8, Math.floor(wide / BAR_MIN_PX)) : Infinity;
  const win = useMemo(() => {
    if (!axis) return null;
    const anchor = shown || away || cue != null ? (when ?? undefined) : buckets![buckets!.length - 1].start;
    const auto = windowOf({ axis, cap, range, anchor });
    const from = pan === null ? auto.from : clampFrom(axis, pan, auto.n);
    return { from, n: auto.n, at: slotOf(axis, from), total: slotCount(axis) };
  }, [axis, cap, range, pan, away, when, cue]); // eslint-disable-line react-hooks/exhaustive-deps
  const months = useMemo(() => (buckets && axis && win ? fillBuckets(buckets, scale, win.from, win.n, axis.gaps) : null), [buckets, axis, win, scale]);
  // Playing past the window's edge turns the page, leaving the bucket you are at near its left.
  useEffect(() => {
    if (!win || !axis || when == null) return;
    const k = slotOf(axis, when) - win.at;
    if (k < 0 || k >= win.n) setPan(slotStart(axis, slotOf(axis, when) - Math.floor(win.n / 5)));
  }, [when]); // eslint-disable-line react-hooks/exhaustive-deps
  const panBy = (k: number) => win && axis && setPan(clampFrom(axis, slotStart(axis, Math.max(0, win.at + k)), win.n));
  // The wheel or a sideways swipe moves the window with the pointer: a bar's width of scroll, one slot.
  const wheel = useRef(0);
  const onWheel = (e: React.WheelEvent) => {
    if (!win || win.total <= win.n || !wide) return;
    const px = wide / win.n;
    wheel.current += (Math.abs(e.deltaX) > Math.abs(e.deltaY) ? e.deltaX : e.deltaY) * (e.deltaMode === 1 ? 16 : 1);
    const k = Math.trunc(wheel.current / px);
    if (!k) return;
    wheel.current -= k * px;
    panBy(Math.max(-Math.ceil(win.n / 4), Math.min(Math.ceil(win.n / 4), k)));
  };
  // The month listed (the address's ?month=), drawn pressed on its bar; picking it again lets it go.
  const [picked, setPicked] = useState<number | null>(() => monthOf(location.hash));
  useEffect(() => {
    const on = () => setPicked(monthOf(location.hash));
    window.addEventListener("hashchange", on);
    return () => window.removeEventListener("hashchange", on);
  }, []);
  // Esc lets the range go (not while typing, nor while a dialog has it).
  useEffect(() => {
    if (!range) return;
    const on = (e: KeyboardEvent) => {
      if (e.key !== "Escape" || e.defaultPrevented) return;
      const t = e.target as HTMLElement | null;
      if (t && (t.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(t.tagName) || t.closest("[role=dialog]"))) return;
      setRange(null);
      setNote(null);
    };
    window.addEventListener("keydown", on);
    return () => window.removeEventListener("keydown", on);
  }, [range]);

  // Playing: at each stop, wait, then go to the next one (a file's stop that deletes it is skipped); after
  // the last, back to where Play began, or, with a range, pause at its last. Anywhere else you go (a click,
  // another file) stops it.
  const expect = useRef<string | null>(null);
  const fresh = useRef(false);
  const placeKey = `${here.repo}\u0000${here.ref}\u0000${here.path}`;
  const placeAt = (ref: string) => `${here.repo}\u0000${ref}\u0000${here.path}`;

  // Off a file, Play reads the repository's TimeLapse once (StreamTimeLapse over the tab's stream) and shows
  // each bucket in place: the tree, the folder, the City and the Overview redraw from its files, the address
  // stays put and nothing is read again per stop. Where it stops (a pause, the end, a click) it lands: the
  // view goes to that commit and, once it has drawn, takes over from the frame. A gateway without the stream
  // plays stop to stop as before.
  const [noStream, setNoStream] = useState(false);
  useEffect(() => setNoStream(false), [here.repo]);
  const streamed = !file && !noStream;
  const lapseKey = tip ? `${here.repo}\u0000${tip.commit}\u0000${scale}` : "";
  // Where Play is in the TimeLapse, kept across a change of speed or range.
  const cursor = useRef<{ key: string; index: number; files: PlayFiles | null; after: number | null } | null>(null);
  // Play goes on from where it was paused only when pressed again there; anywhere else it starts at the
  // beginning (or the range's), whatever commit you are at.
  const pausedAt = useRef<string | null>(null);
  const resume = useRef(false);
  const landing = useRef(0);
  const land = (ref: string, vs?: string) => {
    const n = ++landing.current;
    expect.current = placeAt(ref);
    travel(ref, vs);
    void readsSettled(80, PLAY_DRAW_CAP_MS).then(() => landing.current === n && onFrame(null));
  };
  useEffect(() => () => onFrame(null), []); // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => {
    if (!playing || !streamed || !tip) return;
    if (expect.current !== null && expect.current !== placeKey) {
      // You went somewhere else: Play stops there.
      setPlaying(false);
      onFrame(null);
      return;
    }
    if (resume.current && away && at.data == null && !at.error) return; // the time of the paused commit, to go on after
    landing.current++;
    const feed = lapseFeed(lapseKey, (lapse, tell, signal) => streamTimeLapse(here.repo, tip.commit, scale, lapse, tell, signal));
    if (fresh.current || cursor.current?.key !== lapseKey)
      cursor.current = { key: lapseKey, index: -1, files: null, after: resume.current && away ? (at.data ?? null) : null };
    fresh.current = false;
    const c = cursor.current;
    let gone = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    let unlisten: (() => void) | null = null;
    const drawn = new AbortController();
    // The next frame waits for this one to be drawn: the reads it set off settle and the page paints, then it
    // shows for the speed's time. So the marker never runs ahead of the page on a large repository.
    const next = () =>
      void readsSettled(80, PLAY_DRAW_CAP_MS, drawn.signal)
        .then(painted)
        .then(() => {
          if (!gone) timer = setTimeout(step, playStepMs(speed));
        });
    const stop = (then: () => void) => {
      setReading(null);
      setPlaying(false);
      cursor.current = null;
      then();
    };
    const step = () => {
      unlisten?.();
      unlisten = null;
      if (gone) return;
      let i = nextStep(feed.lapse, c.index + 1, here.path, { range, after: c.index < 0 ? c.after : null });
      // Play from past the range (at its end, or a range picked behind where you paused) plays it from its
      // start; one picked while playing, ahead or behind, is played from its start too.
      if (i === "end" && range) {
        const t = c.index >= 0 ? feed.lapse.frames[c.index].start : c.after;
        if (t != null && (t < range.from || t >= range.to || c.index < 0)) i = nextStep(feed.lapse, 0, here.path, { range });
      }
      if (i === "wait") {
        if (!feed.error) {
          setReading(feed.lapse.frames.length);
          unlisten = feed.listen(step);
          return;
        }
        // Only a gateway from before the stream (it has no such route or rpc) makes Play go stop to stop; a
        // stream that broke or was refused says why.
        if (c.index < 0 && !feed.lapse.frames.length && unserved(feed.error)) {
          setReading(null);
          fresh.current = true;
          setNoStream(true);
          return;
        }
        const why = feed.error;
        return stop(() => {
          setFailed(why);
          if (c.index >= 0) land(feed.lapse.frames[c.index].commit);
          else onFrame(null);
        });
      }
      if (i === "end")
        return stop(() => {
          if (!range) {
            setPan(null);
            land(tip.ref);
          } else if (c.index >= 0) land(feed.lapse.frames[c.index].commit);
          else {
            setNote(`No changes in ${rangeText(range, scale)}`);
            onFrame(null);
          }
        });
      c.files = filesAfter(feed.lapse.frames, i, c.files && { index: c.index, files: c.files });
      c.index = i;
      setReading(null);
      onFrame(playingAt(feed.lapse, i, scale, c.files));
      next();
    };
    // The first frame shows at once; after a change of speed or range, the frame shown keeps its time.
    if (c.index < 0) step();
    else next();
    return () => {
      gone = true;
      drawn.abort();
      clearTimeout(timer);
      unlisten?.();
    };
  }, [playing, streamed, placeKey, lapseKey, at.data, range, speed]); // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    if (!playing || streamed || !tip || !starts) return;
    if (expect.current !== null && expect.current !== placeKey) {
      setPlaying(false);
      return;
    }
    let gone = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const go = (ref: string, vs?: string) => {
      expect.current = placeAt(ref);
      travel(ref, vs);
    };
    const drawn = new AbortController();
    void (async () => {
      try {
        // At a stop, the view there draws first (its reads settle), then it shows for the speed's time; so a
        // fast speed is as fast as the lake answers and never skips a stop unseen.
        // Where you are: the bucket of the commit you are at, and whether you are at its stop.
        const stops = starts.map((start) => ({ start }));
        const when = at.data;
        const k = away && when != null ? starts.indexOf(startOf(when, scale)) : -1;
        const [mine] = await Promise.all([k >= 0 ? stopIn(starts[k]) : null, away ? readsSettled(80, PLAY_DRAW_CAP_MS, drawn.signal) : null]);
        if (gone) return;
        const was = mine && mine.commit === here.ref ? k : -1;
        let i: number;
        if (range) {
          i = nextStop(stops, fresh.current && !resume.current ? -1 : was, range);
          // Play at the range's end plays it again from its start, as does a range picked away from where you are.
          const outside = was >= 0 && (starts[was] < range.from || starts[was] >= range.to);
          if ((fresh.current || outside) && i >= stops.length) i = nextStop(stops, -1, range);
        } else {
          // Off a stop, the next is the first made after the commit you are at: its own bucket's, when newer.
          i = !away || (fresh.current && !resume.current) ? 0 : was >= 0 ? was + 1 : when == null ? 0 : mine && mine.time > when ? k : startAfter(starts, when);
        }
        const starting = fresh.current;
        const fromStart = starting && !resume.current;
        fresh.current = false;
        // A bucket whose window reads no commit has nothing to show, nor, on a file, one whose newest commit is the
        // one that deletes it: Play goes on to the next.
        let s: Stop | null = null;
        while (i < stops.length) {
          s = await stopIn(starts[i]);
          if (gone) return;
          const deletes = s && file ? await getCommit(here.repo, s.commit).then((c) => c.changes.some((x) => x.path === here.path && x.status === "D"), () => false) : false;
          if (gone) return;
          if (s && !deletes) break;
          s = null;
          i = nextStop(stops, i, range);
        }
        if (range && starting && i >= stops.length) {
          setNote(`No changes in ${rangeText(range, scale)}`);
          setPlaying(false);
          return;
        }
        // On a file each step shows what that bucket changed in it, against the stop before (read the step before).
        const base = s && file ? baseFor(i > 0 ? await stopIn(starts[i - 1], false).catch(() => null) : null, s) : undefined;
        if (gone) return;
        // The next stop is read while this one shows.
        const ahead = nextStop(stops, i, range);
        if (ahead < stops.length) void stopIn(starts[ahead], false).catch(() => {});
        timer = setTimeout(
          () => {
            if (s) go(s.commit, base);
            else {
              setPlaying(false);
              if (!range) {
                setPan(null);
                go(tip.ref);
              }
            }
          },
          away && !fromStart ? playStepMs(speed) : 0,
        );
      } catch (e) {
        if (!gone) {
          setFailed(readError(e));
          setPlaying(false);
        }
      }
    })();
    return () => {
      gone = true;
      drawn.abort();
      clearTimeout(timer);
    };
  }, [playing, streamed, placeKey, at.data, range, scale, speed, starts]); // eslint-disable-line react-hooks/exhaustive-deps

  const play = () => {
    setFailed(null);
    setNote(null);
    if (playing) {
      // A pause lands at the bucket shown; Play there goes on from it.
      setPlaying(false);
      const ref = shown?.commit ?? (away ? here.ref : null);
      pausedAt.current = ref ? placeAt(ref) : null;
      if (shown) land(shown.commit);
      return;
    }
    if (!away && tip) setHome(tip);
    resume.current = pausedAt.current === placeKey;
    pausedAt.current = null;
    if (!resume.current) {
      // From the start: the marker and the bars go to the first bucket (the range's) before its frame is read.
      const first = (buckets ?? []).find((b) => b.commits && (!range || (b.start >= range.from && b.start < range.to)));
      setCue(first ? first.start : null);
      setPan(null);
    }
    landing.current++;
    expect.current = placeKey;
    fresh.current = true;
    setPlaying(true);
  };
  const toNow = () => {
    setPlaying(false);
    setPan(null);
    land(tip?.ref ?? "");
    expect.current = null;
  };
  // A bucket on the City rebuilds the city as it stood then; on a file it shows what that bucket changed in
  // it; on the Overview a month lists its commits, a year or a day goes to the repository as it stood then.
  const rebuild = (m: Bucket) => {
    setPlaying(false);
    setFailed(null);
    setNote(null);
    // Only that bucket is read (and, on a file, the one before it, for what the bucket changed).
    const k = starts ? startAt(starts, m.start) : -1;
    if (k < 0) return;
    void Promise.all([stopIn(starts![k]), file && k > 0 ? stopIn(starts![k - 1], false) : null]).then(
      ([s, prev]) => {
        if (!s) return;
        if (!away && tip) setHome(tip);
        land(s.commit, file ? baseFor(prev, s) : undefined);
      },
      (e: unknown) => setFailed(readError(e)),
    );
  };
  const clearRange = () => {
    setRange(null);
    setNote(null);
  };
  const select = (r: Range) => {
    setRange(r);
    setNote(null);
    if (win) setPan(win.from); // the bars stay where they are under the pointer
  };
  const pickBar = (m: Bucket, shift: boolean) => {
    if (shift && lastPick !== null) return select(rangeOf(lastPick, m.start, scale));
    if (win) setPan(win.from); // the bars stay where they are under the pointer
    const listing = !(lens === "city" || file || scale !== "month" || !onPick);
    // The bar picked already, picked again, lets it go: the month's list closes, a past view goes back to now.
    const again = listing ? picked === m.start : away && !playing && when != null && startOf(when, scale) === m.start;
    if (again) {
      setLastPick(null);
      if (listing) location.hash = withMonth(location.hash, null);
      else toNow();
      return;
    }
    setLastPick(m.start);
    if (listing) onPick!(m);
    else rebuild(m);
  };
  const toScale = (s: Scale) => {
    if (s === scale) return;
    setPlaying(false);
    if (playing && shown) land(shown.commit);
    setScale(s);
    setRange((r) => r && snap(r, s));
    setPan(null);
  };
  const zoom = () => range && toScale(fitScale(range, cap));

  // The labels under the bars: each year's, month's or day's span (a year's bars are their own).
  const groups = useMemo(() => {
    // A folded stretch is a part of its own, unlabelled; the label after it starts afresh.
    const out: { key: number; text: string; n: number; gap?: boolean }[] = [];
    const g = scale === "year" ? null : groupScale(scale);
    for (const m of months ?? []) {
      const key = g ? startOf(m.start, g) : m.start;
      if (m.gap) out.push({ key, text: "", n: 1, gap: true });
      else if (out.at(-1)?.key === key && !out.at(-1)?.gap) out[out.length - 1].n++;
      else out.push({ key, text: bucketText(key, g ?? "year"), n: 1 });
    }
    return out;
  }, [months, scale]);
  // The bucket you are at: its index in the bars (-1 when it is outside the window), or now's.
  const atIndex = useMemo(() => {
    if (!months?.length || !win) return -1;
    const t = shown || away || cue != null ? when : now;
    if (t == null) return -1;
    const k = axis ? slotOf(axis, t) - win.at : -1;
    return k >= 0 && k < months.length && !months[k].gap ? k : -1;
  }, [months, win, axis, shown, away, cue, when, now]);
  const atText = when != null ? bucketText(when, scale) : "";
  const hasBars = !!buckets?.some((m) => m.commits);
  const inRange = range ? (buckets ?? []).filter((b) => b.start >= range.from && b.start < range.to).reduce((n, b) => n + b.commits, 0) : 0;
  const rangeLine = range ? `${rangeText(range, scale)} · ${plural(inRange, "commit")}` : "";
  const verb = lens === "city" ? "rebuild it" : file ? "see its changes" : scale === "month" && onPick ? "list it" : "go there";
  const status = failed
    ? failed
    : hover
      ? bucketLine(hover, scale)
      : reading !== null
        ? `Reading the history… ${reading.toLocaleString()}`
        : note
          ? note
          : shown
            ? `${playing ? `Playing ${speed}× · ` : ""}${atText} · ${shown.commit.slice(0, 7)}`
            : away
            ? `${playing ? `Playing ${speed}× · ` : ""}${atText || "…"} · ${here.ref.slice(0, 7)}`
            : playing
              ? `Playing ${speed}×…`
              : range
                ? rangeLine
                : `Click a ${scale} to ${verb}, drag to select`;
  const btn = "hover:bg-muted flex items-center justify-center rounded-md border disabled:opacity-40";
  return (
    // On a phone the bars take a line of their own under the controls, so they keep the full width.
    <div className="flex h-full flex-wrap content-center items-stretch gap-x-2.5 gap-y-2 px-3 py-2.5 sm:flex-nowrap sm:gap-4 sm:px-4" aria-label="Time bar">
      <div className="flex min-w-0 flex-1 flex-col justify-center gap-1 sm:w-[150px] sm:flex-none sm:shrink-0">
        <span className="flex min-w-0 items-center gap-1">
          <span className="truncate text-[12.5px] font-semibold">{timeTitle(lens, file, scale)}</span>
          {fold ? (
            <button
              type="button"
              onClick={fold.toggle}
              aria-expanded={fold.open}
              aria-controls="time-panel"
              aria-label={fold.name}
              title="Hide the panel"
              data-time-fold
              className="text-muted-foreground hover:bg-muted ml-auto flex size-6 shrink-0 items-center justify-center rounded-md sm:hidden"
            >
              <ChevronDown className="size-4" aria-hidden />
            </button>
          ) : null}
        </span>
        <span
          className={cn("truncate font-mono text-[10.5px]", failed ? "text-destructive" : "text-muted-foreground")}
          title={failed ?? (range ? rangeLine : away ? here.ref : here.commit)}
          aria-live="polite"
          data-time-status
        >
          {status}
        </span>
        <span className="flex min-w-0 items-center gap-1.5">
          <span className="contents" data-time-scale={scale}>
            <Seg
              small
              label="Time scale"
              value={scale}
              onChange={toScale}
              options={SCALES.map((s): [Scale, string, { title: string }] => [s, SCALE_TEXT[s][0], { title: `One bar ${SCALE_TEXT[s][1]} (UTC)` }])}
            />
          </span>
          <span className="text-muted-foreground min-w-0 truncate text-[10.5px]">{here.path || "whole repository"}</span>
        </span>
      </div>
      <div className="flex shrink-0 flex-col items-center justify-center gap-1" data-play-speed={speed}>
        <button
          type="button"
          disabled={!hasBars || !tip}
          onClick={play}
          title={
            playing
              ? "Pause"
              : `Play ${here.path || "the repository"} through ${range ? rangeText(range, scale) : "time"}, a ${scale} a step at ${speed}×`
          }
          aria-label={playing ? "Pause" : range ? "Play the range" : "Play through time"}
          aria-pressed={playing}
          className={cn(
            "flex size-8 items-center justify-center rounded-lg border transition-colors disabled:opacity-60",
            playing ? "border-[var(--brand-amber)] text-[var(--brand-amber)]" : "hover:bg-muted",
          )}
        >
          {playing ? <Pause className="size-3.5 fill-current" /> : <Play className="size-3.5 fill-current" />}
        </button>
        <Seg
          small
          label="Play speed"
          value={speed}
          onChange={setSpeed}
          options={PLAY_SPEEDS.map((s): [PlaySpeed, string, { title: string }] => [
            s,
            `${s}×`,
            { title: `${s}×: each ${scale} shows for ${playStepMs(s) / 1000} s once it has drawn` },
          ])}
        />
      </div>
      <div className="order-last flex h-[58px] min-w-0 basis-full items-end gap-1 sm:order-none sm:h-auto sm:basis-0 sm:flex-1">
        {win && win.total > win.n ? (
          <button
            type="button"
            onClick={() => panBy(-Math.max(1, Math.floor(win.n / 2)))}
            disabled={win.at <= 0}
            aria-label={`Earlier ${scale}s`}
            title={`Earlier ${scale}s`}
            className={cn(btn, "mb-5 h-[38px] w-4 shrink-0 border-0")}
          >
            <ChevronLeft className="size-3.5" />
          </button>
        ) : null}
        <div
          ref={barsRef}
          className="relative flex min-w-0 flex-1 flex-col justify-end self-stretch"
          onWheel={onWheel}
        >
          {months && hasBars ? (
            <>
              <Bars
                months={months}
                height={38}
                onHover={setHover}
                onPick={pickBar}
                current={away ? atIndex : -1}
                scale={scale}
                range={range}
                onRange={select}
                picked={lens !== "city" && !file && scale === "month" && onPick ? picked : null}
                onClear={clearRange}
              />
              <div className="mt-1 flex h-4">
                {groups.map(({ key, text, n, gap }, i) => (
                  <span
                    key={`${key}-${i}`}
                    title={text || undefined}
                    className={cn(
                      "text-muted-foreground min-w-0 overflow-hidden font-mono text-[10.5px] leading-4 whitespace-nowrap",
                      !gap && "border-l pl-1",
                    )}
                    style={{ flex: n }}
                  >
                    {/* A span too short for its label (a first or last part, or a narrow window) keeps its tick only. */}
                    {(wide * n) / months.length >= text.length * 6.5 + 8 ? text : null}
                  </span>
                ))}
              </div>
              {atIndex >= 0 ? (
                <span
                  className="pointer-events-none absolute bottom-5 h-[38px] w-0.5 -translate-x-1/2 rounded-full bg-[var(--brand-amber)] transition-[left] duration-500"
                  style={{ left: `${((atIndex + (away ? 0.5 : 1)) / months.length) * 100}%` }}
                  title={away ? atText : "Now"}
                  data-time-marker
                />
              ) : null}
            </>
          ) : (
            <p className="text-muted-foreground min-w-0 self-start pb-2 text-[12px] [overflow-wrap:anywhere]">
              <IdText text={error ?? (buckets ? "No commits for this path in the lake." : "")} />
            </p>
          )}
        </div>
        {win && win.total > win.n ? (
          <button
            type="button"
            onClick={() => panBy(Math.max(1, Math.floor(win.n / 2)))}
            disabled={win.at + win.n >= win.total}
            aria-label={`Later ${scale}s`}
            title={`Later ${scale}s`}
            className={cn(btn, "mb-5 h-[38px] w-4 shrink-0 border-0")}
          >
            <ChevronRight className="size-3.5" />
          </button>
        ) : null}
      </div>
      {range ? (
        <div className="flex shrink-0 flex-col justify-center gap-1">
          <button
            type="button"
            onClick={zoom}
            disabled={fitScale(range, cap) === scale}
            aria-label="Zoom to the range"
            title={`Zoom to ${rangeText(range, scale)}`}
            className={cn(btn, "size-6")}
          >
            <ZoomIn className="size-3.5" />
          </button>
          <button
            type="button"
            onClick={clearRange}
            aria-label="Clear the range"
            title="Clear the range"
            className={cn(btn, "size-6")}
          >
            <X className="size-3.5" />
          </button>
        </div>
      ) : null}
      <div className="flex shrink-0 items-center">
        {away ? (
          <button
            type="button"
            onClick={toNow}
            title={`Back to ${tip?.ref ? shortRef(tip.ref) : "the default branch"}`}
            className="hover:bg-muted inline-flex h-7 items-center rounded-lg border px-2.5 text-[12px] font-medium"
          >
            Now
          </button>
        ) : (
          <span className={cn(PICKED, "inline-flex h-7 items-center rounded-lg border px-2.5 text-[12px] font-medium")} aria-current="time">
            Now
          </span>
        )}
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
    <StatusFooter>
      <LakeDot error={repos.error} ok={!!r} title={r?.lastSnapshot ? `Snapshot ${r.lastSnapshot}` : undefined}>
        <span className="sm:hidden">lake</span>
        <span className="hidden sm:inline">
          lake{r?.lastSnapshot ? ` · snapshot ${r.lastSnapshot.slice(0, 8)}` : ""}
        </span>
      </LakeDot>
      <span className="hidden sm:inline">{here.repo}</span>
      <span className="hidden sm:inline">{shortRef(here.ref || branch || "HEAD")}</span>
      {here.commit ? (
        <a
          href={formatCode({
            view: "commit",
            repo: here.repo,
            id: here.commit,
          })}
          className="hit hover:text-foreground flex items-center gap-1"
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
      <span className="ml-auto hidden sm:inline">⌘K go to file · ⌥1–7 lenses</span>
      {blob ? <span>{languageOf(blob.path)}</span> : null}
      <span>{RAIL.find((l) => l.id === lens)?.label}</span>
    </StatusFooter>
  );
}

/** The status bar's frame: one mono line under the whole window. */
export function StatusFooter({ children }: { children: ReactNode }) {
  return (
    <footer className="bg-card text-muted-foreground sm:col-span-2 flex min-w-0 items-center gap-[18px] overflow-hidden border-t px-4 font-mono text-[11px] whitespace-nowrap">
      {children}
    </footer>
  );
}

/** The lake's health at the start of the status bar: red when the API does not answer. */
export function LakeDot({
  error,
  ok,
  title,
  children,
}: {
  error?: string | null;
  ok: boolean;
  title?: string;
  children: ReactNode;
}) {
  return error ? (
    <span className="text-destructive flex items-center gap-1.5" title={error}>
      <Dot tone="bad" className="size-1.5" /> lake not answering
    </span>
  ) : (
    <span className="flex items-center gap-1.5" title={title}>
      <Dot tone={ok ? "ok" : "idle"} className="size-1.5" /> {children}
    </span>
  );
}

// ── Finding files: the Query lens and Search ────────────────────────────

/** FindFiles for what is typed, 200 ms after the typing stops; shared by the Query lens and Search (views/search.tsx); nothing without a repository. */
export function useFind(here: At, text: string, limit: number) {
  const [q, setQ] = useState(text.trim());
  useEffect(() => {
    const t = setTimeout(() => setQ(text.trim()), 200);
    return () => clearTimeout(t);
  }, [text]);
  return useLoad(
    () => (here.repo && here.commit ? findFiles(here.repo, here.commit, q, limit) : Promise.resolve(null)),
    `${here.repo}\u0000${here.commit}\u0000${q}\u0000${limit}\u0000find`,
  );
}

/** One place a search can open: a file, a repository, a person, a page or a question. `group` heads the run of
 *  hits it starts; `end` sits at the row's end (a repository's name, "Enter to run"). */
/** One hit of a finder. `mono` is a line of code: it is shown in the code face and cut to the width left. */
export type FinderItem = { key: string; href: string; icon: ReactNode; name: string; sub?: string; end?: string; group?: string; mono?: boolean };

/** The hits' keys: the arrows move through them, Enter opens the one picked. Shared by the ⌘K dialog and Home's
 *  search, so both answer the keyboard alike. */
export function useHitKeys(hits: FinderItem[]) {
  const [at, setAt] = useState(0);
  const keys = hits.map((h) => h.key).join("\u0000");
  useEffect(() => setAt(0), [keys]);
  const onKey = (e: React.KeyboardEvent) => {
    if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      e.preventDefault();
      if (hits.length) setAt((i) => (i + (e.key === "ArrowDown" ? 1 : hits.length - 1)) % hits.length);
    } else if (e.key === "Enter" && hits[at]) {
      e.preventDefault();
      openHit(hits[at].href);
    }
  };
  return { at: Math.min(at, Math.max(hits.length - 1, 0)), setAt, onKey };
}

/** Opens a hit: an app page by its hash (#/home), a docs page by its path (/docs/…, nav.ts) without loading
 *  the page again. */
export function openHit(href: string) {
  if (href.startsWith("/")) go(href);
  else location.hash = href.replace(/^#/, "");
}

/** `text` with the part that matches `q` marked. */
function Marked({ text, q }: { text: string; q?: string }) {
  const t = q?.trim().toLowerCase();
  const i = t ? text.toLowerCase().indexOf(t) : -1;
  if (!t || i < 0) return <>{text}</>;
  return (
    <>
      {text.slice(0, i)}
      <mark className="text-foreground rounded-[3px] bg-[color-mix(in_oklab,var(--brand-amber)_28%,transparent)]">{text.slice(i, i + t.length)}</mark>
      {text.slice(i + t.length)}
    </>
  );
}

/** The hits as a listbox, each group under its heading; the picked one is kept in view. */
export function Hits({
  id,
  hits,
  at,
  setAt,
  q,
  className,
}: {
  id: string;
  hits: FinderItem[];
  at: number;
  setAt: (i: number) => void;
  q?: string;
  className?: string;
}) {
  // Braces: Chrome's scrollIntoView now returns a Promise, which React would take for a clean-up.
  useEffect(() => {
    document.getElementById(`${id}-${at}`)?.scrollIntoView({ block: "nearest" });
  }, [id, at]);
  return (
    <ul id={id} role="listbox" aria-label="Results" className={cn("overflow-y-auto py-1", className)}>
      {hits.map((h, i) => (
        <Fragment key={h.key}>
          {h.group && h.group !== hits[i - 1]?.group ? (
            <li role="presentation" className="text-muted-foreground px-3 pt-2.5 pb-1 font-mono text-[10px] tracking-[0.08em] uppercase first:pt-1.5">
              {h.group}
            </li>
          ) : null}
          <li id={`${id}-${i}`} role="option" aria-selected={i === at}>
            <a
              href={h.href}
              onPointerMove={() => i !== at && setAt(i)}
              onClick={(e) => {
                const to = ownLink(e);
                if (!to) return;
                e.preventDefault();
                go(to);
              }}
              className={cn(
                "flex min-w-0 items-center gap-2.5 px-3 py-[7px] text-[13px] [&>svg]:text-muted-foreground [&>svg]:size-3.5 [&>svg]:shrink-0",
                i === at && "bg-accent",
              )}
            >
              {h.icon}
              <span className={h.mono ? "min-w-0 flex-1 truncate font-mono text-[12px]" : "shrink-0 font-medium"}>
                <Marked text={h.name} q={q} />
              </span>
              {h.sub ? <span className="text-muted-foreground min-w-0 truncate text-[11.5px]">{h.sub}</span> : null}
              {h.end ? <span className="text-muted-foreground ml-auto shrink-0 pl-2 font-mono text-[10.5px]">{h.end}</span> : null}
            </a>
          </li>
        </Fragment>
      ))}
    </ul>
  );
}

/** The ⌘K dialog: a field, the places it matches (arrows and Enter, or a click) and a line under them. */
export function Finder({
  label,
  placeholder,
  text,
  setText,
  items: hits,
  footer,
  onClose,
}: {
  label: string;
  placeholder: string;
  text: string;
  setText: (t: string) => void;
  items: FinderItem[];
  footer: ReactNode;
  onClose: () => void;
}) {
  const id = useId();
  const { at, setAt, onKey } = useHitKeys(hits);
  useEffect(() => {
    addEventListener("hashchange", onClose);
    addEventListener("popstate", onClose);
    return () => {
      removeEventListener("hashchange", onClose);
      removeEventListener("popstate", onClose);
    };
  }, [onClose]);
  return (
    <div
      className="fixed inset-0 z-50 flex items-start justify-center bg-black/30 px-3 pt-[10vh] sm:px-4"
      onPointerDown={(e) => e.target === e.currentTarget && onClose()}
    >
      <div
        role="dialog"
        aria-label={label}
        className="bg-background w-full max-w-2xl overflow-hidden rounded-xl border shadow-lg"
        onKeyDown={(e) => (e.key === "Escape" ? onClose() : onKey(e))}
      >
        <label className="relative block border-b">
          <Search className="text-muted-foreground absolute top-1/2 left-3.5 size-4 -translate-y-1/2" />
          <input
            autoFocus
            value={text}
            onChange={(e) => setText(e.target.value)}
            placeholder={placeholder}
            aria-label={label}
            role="combobox"
            aria-expanded={hits.length > 0}
            aria-controls={id}
            aria-activedescendant={hits[at] ? `${id}-${at}` : undefined}
            className="h-12 w-full bg-transparent pr-3 pl-10 text-[14px] outline-none"
          />
        </label>
        <Hits id={id} hits={hits} at={at} setAt={setAt} q={text} className="max-h-[56vh]" />
        <p className="text-muted-foreground border-t px-3 py-1.5 font-mono text-[10.5px]">{footer}</p>
      </div>
    </div>
  );
}

const INSPECTOR_KEY = "ahto.workbench.inspector";
const EXPLORER_KEY = "ahto.workbench.explorer";
const TIME_KEY = "ahto.workbench.time";

/** Whether a side panel is open: the inspector (⌘J or its X) or the explorer (⌘B or its own button). Kept
 *  per viewer in this browser under `key`; open by default, or as `open0` says until the person has chosen. */
export function usePanelOpen(key: string, open0 = true) {
  const [open, setOpen] = useState(() => {
    try {
      const v = localStore()?.getItem(key);
      return v == null ? open0 : v !== "0";
    } catch {
      return open0;
    }
  });
  const toggle = useCallback(
    () =>
      setOpen((o) => {
        try {
          localStore()?.setItem(key, o ? "0" : "1");
        } catch {
          /* blocked site data: it stays as it is for this page only */
        }
        return !o;
      }),
    [key],
  );
  return [open, toggle] as const;
}

/** The finder on ⌘K, ⌘P or `t`, the rail's n-th link on ⌥n (up to ⌥9), the inspector on ⌘J and the
 *  explorer on ⌘B when there are ones. */
export function useWorkbenchKeys(
  go: (i: number) => void,
  count: number,
  toggleInspector?: () => void,
  toggleExplorer?: () => void,
) {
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
      if (toggleInspector && mod && !e.shiftKey && !e.altKey && e.key.toLowerCase() === "j") {
        e.preventDefault();
        toggleInspector();
        return;
      }
      // ⌘B is the editor's own sidebar key (VS Code, Zed); in a text field it stays the field's.
      if (toggleExplorer && mod && !e.shiftKey && !e.altKey && e.key.toLowerCase() === "b" && !typing(e.target)) {
        e.preventDefault();
        toggleExplorer();
        return;
      }
      // ⌥ digits type characters on a Mac keyboard, so the physical key (code) is read.
      const n = e.altKey && !mod ? /^Digit([1-9])$/.exec(e.code) : null;
      if (n && Number(n[1]) <= count && !typing(e.target)) {
        e.preventDefault();
        go(Number(n[1]) - 1);
      }
    };
    addEventListener("keydown", on);
    return () => removeEventListener("keydown", on);
  }, [go, count, toggleInspector, toggleExplorer]);
  return {
    finding,
    open: useCallback(() => setFinding(true), []),
    close: useCallback(() => setFinding(false), []),
  };
}

export type { AtRoute };
