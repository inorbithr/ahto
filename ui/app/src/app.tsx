// The app shell: the hash router, the page table, Simple mode's top bar and Developer mode's window.
// Cut to the shell on 2026-11-23: useRoute, PAGES with fit (self,
// wide, full), NAV, DevSwitch, DevPill and the Simple top bar. Left out: the other apps' pages, Welcome, the InOrbit
// banner and sign-in, the live stream, Discover's folded addresses and UNDER.
// Added for ahto on 2026-11-23: the code browser's page (`#/code/...`), which gets the rest of the address.
// Changed on 2026-11-24 (atlas/prd/0002, chunk 10): the Frame and sidebar are gone. In Developer mode a
// repository is the workbench (views/workbench.tsx) and every other page sits in the same window at the
// lake level (views/lake.tsx): the top bar, the icon rail of these pages, the Repositories panel, the status bar.
import { cn } from "@inorbithr/ui/frame/cn";
import { Bug, Building2, Database, FolderGit2, History, House, Network, Settings, Shapes, ShieldCheck, SquareFunction, SquareKanban } from "lucide-react";
import { type ReactNode, Suspense, useEffect, useState } from "react";
import { AhtoLogo, HomeLink } from "./brand.tsx";
import { parseCode } from "./code-route.ts";
import { isInviteHash } from "./identity.ts";
import { SIMPLE_MODE, setDevMode, useDevMode } from "./devmode.ts";
import { NotifyBell, useNotifications } from "./notifications.tsx";
import { ShellEnd } from "./pages.tsx";
import { PageBoundary, Switch } from "./parts.tsx";
import { lazyPage } from "./lazy-page.ts";
import { DocsLink, TopMenu } from "./top-menu.tsx";
import { LakeShell, LensAtLake } from "./views/lake.tsx";
import { lensHint, type RailItem } from "./views/shell.tsx";
import { useRepos } from "./views/code.tsx";

// Each page's code loads when its route is first opened (study 0073, follow-up 2026-12-12), so the entry holds
// the shell and first paint does not wait for every page. The same lazy() the lenses and the docs use. Each
// import() runs once, here: the current route's starts at module evaluation, so its chunk downloads while the
// entry runs and React renders, and lazy() reuses that promise instead of asking again.
const LOAD = {
  code: () => import("./views/workbench.tsx").then((m) => ({ default: m.WorkbenchPage })),
  home: () => import("./views/home.tsx").then((m) => ({ default: m.HomePage })),
  functions: () => import("./views/functions.tsx").then((m) => ({ default: m.FunctionsPage })),
  debugger: () => import("./views/debugger.tsx").then((m) => ({ default: m.DebuggerPage })),
  tasks: () => import("./views/tasks.tsx").then((m) => ({ default: m.TasksPage })),
  networks: () => import("./views/networks.tsx").then((m) => ({ default: m.NetworksPage })),
  settings: () => import("./views/settings.tsx").then((m) => ({ default: m.SettingsPage })),
};
const started: Partial<Record<keyof typeof LOAD, ReturnType<(typeof LOAD)[keyof typeof LOAD]>>> = {};
const load = <K extends keyof typeof LOAD>(id: K) => ((started[id] ??= LOAD[id]()) as ReturnType<(typeof LOAD)[K]>);
const WorkbenchPage = lazyPage(() => load("code"), () => delete started.code);
const HomePage = lazyPage(() => load("home"), () => delete started.home);
const FunctionsPage = lazyPage(() => load("functions"), () => delete started.functions);
const DebuggerPage = lazyPage(() => load("debugger"), () => delete started.debugger);
const TasksPage = lazyPage(() => load("tasks"), () => delete started.tasks);
const NetworksPage = lazyPage(() => load("networks"), () => delete started.networks);
const SettingsPage = lazyPage(() => load("settings"), () => delete started.settings);
if (location.pathname === "/") {
  const first = location.hash.replace(/^#\/?/, "").split(/[/?#]/)[0] || "home";
  if (first in LOAD) void load(first as keyof typeof LOAD);
}

/** `#/settings?pane=about` is { page: "settings", rest: "", params }. `#/code/a/blob/b/c.go#L3` is { page: "code",
 *  rest: "a/blob/b/c.go#L3" }: the page is the first segment, and an anchor (after a second `#`) stays on
 *  the rest. No router dependency: the pages are PAGES below. */
function useRoute() {
  const read = () => {
    const h = location.hash.replace(/^#\/?/, "");
    const cut = h.indexOf("#");
    const [path, query = ""] = (cut < 0 ? h : h.slice(0, cut)).split("?");
    const anchor = cut < 0 ? "" : h.slice(cut);
    const slash = path.indexOf("/");
    return {
      page: (slash < 0 ? path : path.slice(0, slash)) || "home",
      rest: (slash < 0 ? "" : path.slice(slash + 1)) + anchor,
      params: new URLSearchParams(query),
    };
  };
  const [route, setRoute] = useState(read);
  useEffect(() => {
    const on = () => {
      if (!isInviteHash(location.hash)) setRoute(read());
    };
    // popstate too: going between the docs (/docs) and the app (/#/home) changes the path, not only the hash.
    addEventListener("hashchange", on);
    addEventListener("popstate", on);
    return () => {
      removeEventListener("hashchange", on);
      removeEventListener("popstate", on);
    };
  }, []);
  return route;
}

/** What a page gets from the app: the URL's query, and what follows the page's id in the path. */
type Ctx = { params: URLSearchParams; rest: string };
/** self: the page lays itself out. full: it fills the window (the workbench). */
type Fit = "self" | "full";
type PageDef = {
  title: string;
  /** One line on what the page shows, in the rail's tip; the lenses take theirs from the workbench. */
  hint?: string;
  icon: ReactNode;
  fit: Fit | ((params: URLSearchParams) => Fit);
  render: (c: Ctx) => ReactNode;
};

/** Every page, by the id in `#/<id>`. Add a page here and in NAV (or SIMPLE) to show it. The lenses
 *  (History to Canvas) belong to a repository: at the lake they open at the only one, or ask which. */
export const PAGES: Record<string, PageDef> = {
  home: { title: "Home", hint: "Where to start: what ahto does and what is in the lake", icon: <House />, fit: "self", render: () => <HomePage /> },
  code: { title: "Repositories", hint: "Every repository in the lake: add one, sync it, open it", icon: <FolderGit2 />, fit: "full", render: ({ rest, params }) => <WorkbenchPage rest={rest} query={params.toString()} /> },
  functions: { title: "Functions", hint: "Small WebAssembly programs that read the lake and give back rows", icon: <SquareFunction />, fit: "self", render: ({ rest }) => <FunctionsPage rest={rest} /> },
  debugger: { title: "Debugger", hint: "Traces, logs and crashes from running services, at the code that ran", icon: <Bug />, fit: "self", render: ({ rest }) => <DebuggerPage rest={rest} /> },
  tasks: { title: "Tasks", hint: "This machine's task tree as a board: drag a card and its guards run", icon: <SquareKanban />, fit: "full", render: ({ rest }) => <TasksPage rest={rest} /> },
  history: { title: "History", icon: <History />, fit: "self", render: () => <LensAtLake lens="history" title="History" /> },
  query: { title: "Query", icon: <Database />, fit: "self", render: () => <LensAtLake lens="query" title="Query" /> },
  city: { title: "City", icon: <Building2 />, fit: "self", render: () => <LensAtLake lens="city" title="City" /> },
  security: { title: "Security", icon: <ShieldCheck />, fit: "self", render: () => <LensAtLake lens="security" title="Security" /> },
  canvas: { title: "Canvas", icon: <Shapes />, fit: "self", render: () => <LensAtLake lens="canvas" title="Canvas" /> },
  networks: { title: "Networks", hint: "Your networks and an organization's: who is connected, invite a machine, join one", icon: <Network />, fit: "self", render: ({ rest }) => <NetworksPage rest={rest} /> },
  settings: { title: "Settings", hint: "The lake and its sync, the look, the gateway, and About and system", icon: <Settings />, fit: "self", render: ({ params }) => <SettingsPage pane={params.get("pane") ?? ""} /> },
};

/** Developer mode's icon rail, as on the design (Home and Repositories, a line, the lenses; ⌥1… goes to
 *  them); FOOT sits at the rail's bottom. */
const NAV = ["home", "code", "functions", "debugger", "tasks", "networks", "history", "query", "city", "security", "canvas"];
const LENS_IDS = new Set(["history", "query", "city", "security", "canvas"]);
const FOOT = ["settings"];

/** Pages that were folded on 2026-11-24 (atlas/prd/0002, the lake pages build), so an old link still lands. */
const MOVED: Record<string, string> = {
  services: "#/settings?pane=about",
  help: "#/settings?pane=about",
  about: "#/settings?pane=about",
  self: "#/home",
  wide: "#/home",
  full: "#/home",
};

/** Developer mode's switch, top right where Simple mode's pill sits, so the way back is always in the same place. */
const DevSwitch = ({ on }: { on: boolean }) => (
  <span className="text-muted-foreground flex items-center gap-2 text-[12px]">
    Developer
    <Switch on={on} label="Developer mode" onChange={setDevMode} />
  </span>
);

/** Simple mode's top bar (Developer mode off): these pages; the others still open by address. */
export const SIMPLE = ["home", "code", "settings"];

/** Simple mode's Developer switch: the whole pill turns it on. */
const DevPill = () => (
  <button
    type="button"
    role="switch"
    aria-checked={false}
    onClick={() => setDevMode(true)}
    title="Every page, in the workbench window"
    className="border-border/80 bg-card/70 text-muted-foreground hover:text-foreground hover:border-foreground/25 focus-visible:ring-ring/50 flex shrink-0 items-center gap-2 rounded-full border py-1 pr-1.5 pl-2.5 text-[13px] sm:pl-3 whitespace-nowrap shadow-xs transition-colors outline-none focus-visible:ring-[3px]"
  >
    <span className="max-[420px]:hidden">Developer mode</span>
    <span className="min-[421px]:hidden">Dev</span>
    <Switch on={false} label="" small />
  </button>
);

/** The app. With `docs` (atlas/prd/0003, /docs and below) the docs fill the page's place, in the same top bar and
 *  rail as every other page (owner, 2026-11-26: the docs had a top bar of their own); no page is current then. */
export function App({ docs: docsPage }: { docs?: ReactNode } = {}) {
  const route = useRoute();
  const dev = useDevMode();
  const inDocs = docsPage != null;
  const page = PAGES[route.page] ? route.page : "home";
  useEffect(() => {
    // Under /docs the hash is a heading's anchor (#help, #about), not a page.
    if (!inDocs && MOVED[route.page]) location.replace(MOVED[route.page]);
  }, [route.page, inDocs]);
  // The lenses fade on the rail while the lake is empty: there is nothing to look at yet. The list alone says
  // so; reading the whole lake here made every page, the City and Query too, wait behind five repositories'
  // activity, authors and history (2026-11-26, PRD 0002 chunk 69).
  const empty = useRepos().data?.length === 0;
  const params = route.params;
  const codeRoute = page === "code" && !inDocs ? parseCode(route.rest) : null;
  const notes = useNotifications();

  // The rail's badges count the same list the bell shows (notifications.tsx), per page.
  const navMark: Record<string, { badge?: number; title: string }> = Object.fromEntries(
    Object.keys(PAGES)
      .map((id) => [id, notes.count(id)] as const)
      .filter(([, n]) => n > 0)
      .map(([id, n]) => [id, { badge: n, title: `${n} ${n === 1 ? "thing waits" : "things wait"} on you here` }]),
  );
  const railItem = (id: string): RailItem => ({
    href: `#/${id}`,
    label: PAGES[id].title,
    hint: PAGES[id].hint ?? lensHint(id),
    note: navMark[id]?.title,
    icon: PAGES[id].icon,
    active: !inDocs && page === id,
    badge: navMark[id]?.badge,
    divider: id === "history",
    dim: empty && LENS_IDS.has(id),
  });

  const def = PAGES[page];
  const fit = inDocs ? "full" : typeof def.fit === "function" ? def.fit(params) : def.fit;
  // The page draws inside a boundary: a page that throws shows its error in place, not a white app. Within a page a new address (not its #L anchor) clears an error, so one in a folder or file does not stay
  // on the next; it does not remount the page (the workbench keeps its time bar playing, its tree and scroll).
  const content = inDocs ? (
    docsPage
  ) : (
    <PageBoundary key={page} at={route.rest.split("#")[0]}>
      <Suspense fallback={<div className="bg-background h-full" />}>{def.render({ params, rest: route.rest })}</Suspense>
    </PageBoundary>
  );
  const body = fit === "full" ? <div className="h-full">{content}</div> : content;
  // A new page mounts afresh. Add the params that should remount a page here.
  const bodyKey = inDocs ? "docs" : page;

  // The top right, in both modes: the bell (what waits on you), then one menu with the gateway's state, the
  // lake's "updated", the account and Help (2026-11-30: one by one they were too many to read). Docs is a link of its own before
  // the bell, on every page (#1213), since a visitor did not find it inside the menu. Help is
  // Settings › About and system. There is no Reload: the lake reads itself again when it moves.
  const helpHere = page === "settings" && params.get("pane") === "about";
  const menu = (
    <>
      <DocsLink inDocs={inDocs} />
      <NotifyBell />
      <TopMenu helpHere={helpHere} />
    </>
  );

  // The controls at the end of the top bar, the same at a repository and at the lake.
  const end = (
    <>
      {menu}
      {SIMPLE_MODE ? <DevSwitch on /> : null}
    </>
  );

  // At a repository the workbench is the whole window, as on the design (artifact project/*.dc.html): its
  // own top bar carries these controls, its own icon rail of lenses (owner, 2026-11-23).
  if (codeRoute && codeRoute.view !== "repos")
    return (
      <ShellEnd.Provider value={end}>
        <div key={bodyKey} className="bg-background text-foreground h-dvh">
          {content}
        </div>
      </ShellEnd.Provider>
    );

  // Developer mode off: Simple, a top bar over the same pages. On: the full app below.
  if (!dev)
    return (
      <div className="bg-background text-foreground flex h-dvh flex-col">
        {/* The Simple top bar: the logo, the pages as one segmented control in the middle, status and help
            at the right, an amber hairline under. */}
        <header className="bg-background/75 sticky top-0 z-20 flex flex-wrap items-center gap-x-3 gap-y-2.5 px-4 pt-3 pb-2.5 backdrop-blur-xl lg:grid lg:grid-cols-[1fr_auto_1fr] lg:gap-x-6 lg:px-6 lg:py-2.5">
          <HomeLink className="-m-1 justify-self-start rounded-lg p-1">
            <AhtoLogo />
          </HomeLink>
          {/* Its own centred row below lg (full width on a phone); the grid's middle column from lg. */}
          <div className="order-last flex w-full min-w-0 justify-center lg:contents">
            <nav
              aria-label="Simple pages"
              className="bg-muted/50 border-border/70 flex w-full min-w-0 items-center gap-0.5 overflow-x-auto rounded-xl border p-1 shadow-[inset_0_1px_0_color-mix(in_oklab,var(--foreground)_4%,transparent)] [scrollbar-width:none] sm:w-auto lg:overflow-visible"
            >
              {SIMPLE.map((id) => (
                <a
                  key={id}
                  href={`#/${id}`}
                  aria-current={!inDocs && page === id ? "page" : undefined}
                  className={cn(
                    "focus-visible:ring-ring/50 relative flex h-8 flex-1 shrink-0 items-center justify-center gap-1.5 rounded-lg px-2 text-[13px] font-medium sm:px-3 sm:text-[13.5px] whitespace-nowrap transition-[color,background-color,box-shadow] duration-150 outline-none focus-visible:ring-[3px] sm:flex-none",
                    !inDocs && page === id
                      ? "bg-background text-foreground ring-border/60 shadow-xs ring-1"
                      : "text-muted-foreground hover:bg-background/50 hover:text-foreground",
                  )}
                >
                  <span
                    aria-hidden
                    className={cn(
                      "contents max-lg:[&>svg]:hidden [&>svg]:size-[15px]",
                      !inDocs && page === id ? "[&>svg]:text-[var(--brand-amber)]" : "[&>svg]:opacity-70",
                    )}
                  >
                    {PAGES[id].icon}
                  </span>
                  {PAGES[id].title}
                  {navMark[id]?.badge ? (
                    <span
                      title={navMark[id].title}
                      className="min-w-4 rounded-full bg-[var(--brand-amber)] px-1 text-center font-mono text-[10px] leading-4 font-semibold text-black"
                    >
                      {navMark[id].badge}
                    </span>
                  ) : null}
                  {!inDocs && page === id ? (
                    <span
                      aria-hidden
                      className="absolute inset-x-4 -bottom-px h-px rounded-full bg-[var(--brand-amber)] shadow-[0_0_6px_var(--brand-amber)]"
                    />
                  ) : null}
                </a>
              ))}
            </nav>
          </div>
          <div className="ml-auto flex items-center gap-1.5 justify-self-end sm:gap-2">
            {menu}
            <DevPill />
          </div>
          <span
            aria-hidden
            className="pointer-events-none absolute inset-x-0 bottom-0 h-px"
            style={{
              background:
                "linear-gradient(90deg, transparent, var(--border) 18%, color-mix(in oklab, var(--brand-amber) 60%, transparent) 50%, var(--border) 82%, transparent)",
            }}
          />
        </header>
        {inDocs || SIMPLE.includes(page) ? null : (
          <p className="text-muted-foreground border-b px-4 py-2 text-[12.5px] sm:px-6">
            {PAGES[page].title} is a Developer page.{" "}
            <button type="button" onClick={() => setDevMode(true)} className="text-foreground underline underline-offset-2">
              Turn on Developer mode
            </button>{" "}
            for every page, with the repositories beside them.
          </p>
        )}
        <main key={bodyKey} className={cn("min-h-0 flex-1", inDocs ? "overflow-hidden" : "overflow-y-auto")}>
          {body}
        </main>
      </div>
    );

  // Every other page in the workbench's window, at the lake level (views/lake.tsx; design d-Main).
  return (
    <ShellEnd.Provider value={end}>
      <LakeShell
        rail={NAV.filter((id) => !(id === "tasks" && notes.gateway.data?.info?.public)).map(railItem)}
        foot={FOOT.map(railItem)}
        mainClass={fit === "full" ? "overflow-hidden" : "overflow-auto"}
      >
        <div key={bodyKey} className={cn(fit === "full" && "h-full")}>
          {body}
        </div>
      </LakeShell>
    </ShellEnd.Provider>
  );
}
