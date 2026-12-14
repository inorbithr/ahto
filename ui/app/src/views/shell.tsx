// The workbench and lake shell: the window every page draws in (rail, top bar, status bar, inspector panels, the ⌘K
// search entry) and the small parts the lazy pages share with it. Split out of views/workbench.tsx so the entry chunk
// holds the shell and not the repository workbench (study 0073, follow-up 2026-12-14).

import { cn } from "@inorbithr/ui/frame/cn";
import { Building2, Check, ChevronDown, Code, Database, FolderGit2, History, LayoutDashboard, PanelLeft, PanelLeftClose, PanelRight, Plus, Search, ShieldCheck, Shapes, X } from "lucide-react";
import { createContext, Fragment, lazy, useCallback, useContext, useEffect, useId, useMemo, useRef, useState, type ReactNode } from "react";
import { createPortal } from "react-dom";

import { AhtoMark, HomeLink } from "../brand.tsx";
import { overviewOf, shortRef } from "../code-route.ts";

import { ShellEnd, ShellNav } from "../pages.tsx";
import { menuDestinations } from "../shell-nav.ts";

import { timeButtonName } from "../time-fold.ts";
import { Dot, EYEBROW, KeyHint, MENU_ITEM, useDismiss } from "../parts.tsx";

import { useRepos } from "./code.tsx";

// The ⌘K search loads when first opened: it pulls the agent picker and the security reads into the shell otherwise.
export const SearchDialog = lazy(() => import("./search.tsx").then((m) => ({ default: m.SearchDialog })));

/** Where the workbench is: the repository, the ref as typed ("" is the default branch), and the path. */
export type At = { repo: string; ref: string; path: string; commit: string };

export type LensId =
  "overview" | "code" | "history" | "query" | "city" | "security" | "canvas";
export const RAIL: { id: LensId; label: string; icon: ReactNode; hint: string }[] = [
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

/** The event a file click in the explorer sends in the Canvas lens (views/canvas.tsx puts it on the board). */
export const CANVAS_ADD = "ahto:canvas-add";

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