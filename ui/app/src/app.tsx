// The app shell: the hash router, the page table, Simple mode's top bar and Developer mode's Frame with
// the sidebar. Copied from eye (ui/app/src/app.tsx, 2026-11-23) and cut to the shell: useRoute, useSidebar,
// PAGES with fit (self, wide, full), NAV, DevSwitch, DevPill, the Simple top bar, the Frame with
// ContextCard, Filter, sections with drop zones, FooterButtons, StatusSwitch and UserCard. Left out: eye's
// pages, Welcome, the InOrbit banner and sign-in, the live stream, Discover's folded addresses and UNDER.
// Added for ahto on 2026-11-23: the code browser's page (`#/code/...`, views/code.tsx), which gets the rest
// of the address, and its sidebar section with one row per repository in the lake.
import { Frame, type UpdateSidebar } from "@inorbithr/ui/frame/frame";
import { parseFrame, type SidebarFrame } from "@inorbithr/ui/frame/sidebar-frame";
import { cn } from "@inorbithr/ui/frame/cn";
import { Activity, Code, Columns3, FolderGit2, House, Info, LifeBuoy, Maximize2, PanelTop, Server, ServerOff, Settings } from "lucide-react";
import { type ReactNode, useCallback, useEffect, useRef, useState } from "react";
import { AhtoLogo } from "./brand.tsx";
import { formatCode, parseCode } from "./code-route.ts";
import { SIMPLE_MODE, setDevMode, useDevMode } from "./devmode.ts";
import { useNav } from "./nav.tsx";
import { flatOrder, SECTION_NAMES, SECTIONS, type NavSpec, type SectionId } from "./nav-layout.ts";
import { NotifyBell, useNotifications } from "./notifications.tsx";
import { ActionsSlot, ShellEnd } from "./pages.tsx";
import { PageBoundary, Switch } from "./parts.tsx";
import { ContextCard, Filter, FooterButtons, moveFocus, Row, SectionHeader, StatusSwitch, UserCard } from "./sidebar.tsx";
import { AboutPage } from "./views/about.tsx";
import { FullPage } from "./views/full.tsx";
import { HelpPage } from "./views/help.tsx";
import { LakeLive, useSourceLoad } from "./views/code.tsx";
import { WorkbenchPage } from "./views/workbench.tsx";
import { HomePage, ServicesPage } from "./views/home.tsx";
import { SelfPage } from "./views/self.tsx";
import { SettingsPage } from "./views/settings.tsx";
import { WidePage } from "./views/wide.tsx";
import { listRepositories } from "./source.ts";

/** `#/wide?x=1` is { page: "wide", rest: "", params }. `#/code/a/blob/b/c.go#L3` is { page: "code",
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
    const on = () => setRoute(read());
    addEventListener("hashchange", on);
    return () => removeEventListener("hashchange", on);
  }, []);
  return route;
}

const KEY = "ahto.sidebar";

/** The sidebar's open, rail and width, kept in localStorage. */
function useSidebar(): [SidebarFrame, UpdateSidebar] {
  const [s, set] = useState<SidebarFrame>(() => {
    try {
      return parseFrame(JSON.parse(localStorage.getItem(KEY) ?? "null"));
    } catch {
      return parseFrame(null);
    }
  });
  const update: UpdateSidebar = useCallback((f) => set((cur) => f(cur)), []);
  useEffect(() => {
    try {
      localStorage.setItem(KEY, JSON.stringify(s));
    } catch {
      // Private window: the sidebar just resets next time.
    }
  }, [s]);
  return [s, update];
}

/** What a page gets from the app: the URL's query, and what follows the page's id in the path. */
type Ctx = { params: URLSearchParams; rest: string };
/** self: the page lays itself out. wide: the app centres it. full: it fills the frame. */
type Fit = "self" | "wide" | "full";
type PageDef = {
  title: string;
  icon: ReactNode;
  fit: Fit | ((params: URLSearchParams) => Fit);
  render: (c: Ctx) => ReactNode;
};

/** Every page, by the id in `#/<id>`. Add a page here and in NAV (or SIMPLE) to show it. */
const PAGES: Record<string, PageDef> = {
  home: { title: "Home", icon: <House />, fit: "wide", render: () => <HomePage /> },
  code: { title: "Code", icon: <Code />, fit: "full", render: ({ rest }) => <WorkbenchPage rest={rest} /> },
  services: { title: "Services", icon: <Server />, fit: "wide", render: () => <ServicesPage /> },
  self: { title: "Self", icon: <PanelTop />, fit: "self", render: () => <SelfPage /> },
  wide: { title: "Wide", icon: <Columns3 />, fit: "wide", render: () => <WidePage /> },
  full: { title: "Full", icon: <Maximize2 />, fit: "full", render: () => <FullPage /> },
  settings: { title: "Settings", icon: <Settings />, fit: "self", render: ({ params }) => <SettingsPage pane={params.get("pane") ?? ""} /> },
  help: { title: "Help", icon: <LifeBuoy />, fit: "wide", render: () => <HelpPage /> },
  about: { title: "About", icon: <Info />, fit: "wide", render: () => <AboutPage /> },
};

/** The sidebar's pages and where they start. The person reorders them. Settings, Help and About sit in the footer. */
const NAV: NavSpec = {
  ids: ["home", "code", "services", "self", "wide", "full"],
  home: { code: "code", services: "gateway", self: "examples", wide: "examples", full: "examples" },
  pinned: ["home"],
};
const titleOf = (id: string) => PAGES[id]?.title ?? id;

/** Developer mode's switch, top right where Simple mode's pill sits, so the way back is always in the same place. */
const DevSwitch = ({ on }: { on: boolean }) => (
  <span className="text-muted-foreground flex items-center gap-2 text-[12px]">
    Developer
    <Switch on={on} label="Developer mode" onChange={setDevMode} />
  </span>
);

/** Simple mode's top bar (Developer mode off): these pages; the others still open by address. */
const SIMPLE = ["home", "code", "settings"];

/** Simple mode's Developer switch: the whole pill turns it on. */
const DevPill = () => (
  <button
    type="button"
    role="switch"
    aria-checked={false}
    onClick={() => setDevMode(true)}
    title="Every page, in a sidebar"
    className="border-border/80 bg-card/70 text-muted-foreground hover:text-foreground hover:border-foreground/25 focus-visible:ring-ring/50 flex shrink-0 items-center gap-2 rounded-full border py-1 pr-1.5 pl-2.5 text-[13px] sm:pl-3 whitespace-nowrap shadow-xs transition-colors outline-none focus-visible:ring-[3px]"
  >
    <span className="max-[420px]:hidden">Developer mode</span>
    <span className="min-[421px]:hidden">Dev</span>
    <Switch on={false} label="" small />
  </button>
);

export function App() {
  const route = useRoute();
  const dev = useDevMode();
  const [sidebar, update] = useSidebar();
  const [actions, setActions] = useState<ReactNode>(null);
  const [filter, setFilter] = useState("");
  const filterRef = useRef<HTMLInputElement>(null);
  const page = PAGES[route.page] ? route.page : "home";
  const params = route.params;
  // The Code section lists the repositories under its page row; the list is shared with the code pages.
  const repos = useSourceLoad(listRepositories, "repos");
  const codeRoute = page === "code" ? parseCode(route.rest) : null;
  const atRepo = codeRoute && codeRoute.view !== "repos" ? codeRoute.repo : "";
  const { gateway } = useNotifications();
  const up = !gateway.error && !!gateway.data;

  // ⌘K focuses the filter, as in the Mac app.
  useEffect(() => {
    const on = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") {
        e.preventDefault();
        filterRef.current?.focus();
        filterRef.current?.select();
      }
    };
    addEventListener("keydown", on);
    return () => removeEventListener("keydown", on);
  }, []);

  const q = filter.trim().toLowerCase();
  const match = (...text: (string | undefined)[]) => !q || text.some((t) => t?.toLowerCase().includes(q));
  const { nav, note, rowOrder, sectionDrop } = useNav(NAV, titleOf, !!q);
  const repoNames = (repos.data ?? []).map((r) => r.name);
  const shown = (s: SectionId) => nav.order[s].filter((id) => match(PAGES[id].title, ...(id === "code" ? repoNames : [])));
  // The sidebar badges count the same list the bell shows (notifications.tsx), per page.
  const notes = useNotifications();
  const navMark: Record<string, { badge?: number; live?: boolean; title: string }> = Object.fromEntries(
    Object.keys(PAGES)
      .map((id) => [id, notes.count(id)] as const)
      .filter(([, n]) => n > 0)
      .map(([id, n]) => [id, { badge: n, title: `${n} ${n === 1 ? "thing waits" : "things wait"} on you here` }]),
  );

  const pinnedRow = (id: string, rail: boolean, section: SectionId | null = null) => (
    <Row
      key={id}
      rail={rail}
      order={rowOrder(id, section)}
      href={`#/${id}`}
      label={PAGES[id].title}
      icon={PAGES[id].icon}
      active={page === id && !(id === "code" && atRepo)}
      {...(navMark[id] ?? {})}
    />
  );
  // One row per repository after the Code row: not reorderable, and left out of the rail.
  const repoRows = () =>
    repoNames
      .filter((name) => match("Code", name))
      .map((name) => (
        <Row
          key={`repo ${name}`}
          rail={false}
          href={formatCode({ view: "overview", repo: name, ref: "", path: "" })}
          label={name.split("/").slice(-2).join("/")}
          title={name}
          icon={<FolderGit2 />}
          active={atRepo === name}
        />
      ));

  const def = PAGES[page];
  const fit = typeof def.fit === "function" ? def.fit(params) : def.fit;
  // The page draws inside a boundary: a page that throws shows its error in place, not a white app.
  // Within the code page the boundary is keyed by the address (not its #L anchor), so an error in one
  // folder or file does not stay on the next.
  const content = <PageBoundary key={route.rest.split("#")[0]}>{def.render({ params, rest: route.rest })}</PageBoundary>;
  const body =
    fit === "wide" ? (
      <div className="mx-auto w-full max-w-6xl px-6 py-6">{content}</div>
    ) : fit === "full" ? (
      <div className="h-full">{content}</div>
    ) : (
      content
    );
  // A new page mounts afresh. Add the params that should remount a page here, as eye does.
  const bodyKey = page;

  // The bell, the gateway's state and Help sit top right in both modes (owner, 2026-11-23: Developer mode
  // had lost them; eye's Frame actions carried only the page's actions and the switch).
  const help = (
    <a
      href="#/help"
      aria-label="Help"
      title="Help"
      aria-current={page === "help" ? "page" : undefined}
      className={cn(
        "focus-visible:ring-ring/50 grid size-8 place-items-center rounded-lg outline-none transition-colors focus-visible:ring-[3px] [&>svg]:size-4",
        page === "help" ? "bg-muted text-foreground" : "text-muted-foreground hover:bg-muted hover:text-foreground",
      )}
    >
      <LifeBuoy />
    </a>
  );
  const status = (
    <span
      role="status"
      aria-label={up ? "gateway up" : "gateway down"}
      title={up ? "The gateway answers on /api" : (gateway.error ?? "Checking the gateway")}
      className={cn(
        "flex h-7 items-center gap-1.5 rounded-full border px-2.5 font-mono text-[10.5px] tracking-[0.12em] uppercase",
        up ? "border-success/30 bg-success/8 text-foreground/80" : "border-border text-muted-foreground",
      )}
    >
      <span className="relative flex size-1.5">
        {up ? <span className="bg-success absolute inset-0 animate-ping rounded-full opacity-60 motion-reduce:hidden" /> : null}
        <span className={cn("relative size-1.5 rounded-full", up ? "bg-success" : "bg-muted-foreground/50")} />
      </span>
      <span className="max-sm:hidden">{up ? "up" : "down"}</span>
    </span>
  );

  // At a repository the workbench is the whole window, as on the design (artifact project/*.dc.html): its
  // own top bar carries these controls, its own icon rail replaces the sidebar (owner, 2026-11-23).
  if (codeRoute && codeRoute.view !== "repos")
    return (
      <ActionsSlot.Provider value={setActions}>
        <ShellEnd.Provider
          value={
            <>
              {actions}
              <LakeLive />
              {status}
              <NotifyBell />
              {help}
            </>
          }
        >
          <div key={bodyKey} className="bg-background text-foreground h-dvh">
            {content}
          </div>
        </ShellEnd.Provider>
      </ActionsSlot.Provider>
    );

  // Developer mode off: Simple, a top bar over the same pages. On: the full app below.
  if (!dev)
    return (
      <ActionsSlot.Provider value={setActions}>
        <div className="bg-background text-foreground flex h-dvh flex-col">
          {/* The Simple top bar: the logo, the pages as one segmented control in the middle, status and help
              at the right, an amber hairline under. */}
          <header className="bg-background/75 sticky top-0 z-20 flex flex-wrap items-center gap-x-3 gap-y-2.5 px-4 pt-3 pb-2.5 backdrop-blur-xl lg:grid lg:grid-cols-[1fr_auto_1fr] lg:gap-x-6 lg:px-6 lg:py-2.5">
            <a
              href="#/home"
              aria-label="ahto, home"
              title="ahto gateway"
              className="focus-visible:ring-ring/50 -m-1 justify-self-start rounded-lg p-1 outline-none focus-visible:ring-[3px]"
            >
              <AhtoLogo />
            </a>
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
                    aria-current={page === id ? "page" : undefined}
                    className={cn(
                      "focus-visible:ring-ring/50 relative flex h-8 flex-1 shrink-0 items-center justify-center gap-1.5 rounded-lg px-2 text-[13px] font-medium sm:px-3 sm:text-[13.5px] whitespace-nowrap transition-[color,background-color,box-shadow] duration-150 outline-none focus-visible:ring-[3px] sm:flex-none",
                      page === id
                        ? "bg-background text-foreground ring-border/60 shadow-xs ring-1"
                        : "text-muted-foreground hover:bg-background/50 hover:text-foreground",
                    )}
                  >
                    <span
                      aria-hidden
                      className={cn(
                        "contents max-lg:[&>svg]:hidden [&>svg]:size-[15px]",
                        page === id ? "[&>svg]:text-[var(--brand-amber)]" : "[&>svg]:opacity-70",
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
                    {page === id ? (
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
              {actions}
              <LakeLive />
              {status}
              <NotifyBell />
              {help}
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
          {SIMPLE.includes(page) || page === "help" || page === "about" ? null : (
            <p className="text-muted-foreground border-b px-4 py-2 text-[12.5px] sm:px-6">
              {PAGES[page].title} is a Developer page.{" "}
              <button type="button" onClick={() => setDevMode(true)} className="text-foreground underline underline-offset-2">
                Turn on Developer mode
              </button>{" "}
              for the sidebar with every page.
            </p>
          )}
          <main key={bodyKey} className="min-h-0 flex-1 overflow-y-auto">
            {body}
          </main>
        </div>
      </ActionsSlot.Provider>
    );

  return (
    <ActionsSlot.Provider value={setActions}>
      <Frame
        sidebar={sidebar}
        update={update}
        title={<span className="text-[13px] font-medium">{PAGES[page].title}</span>}
        actions={
          <div className="flex items-center gap-2">
            {actions}
            <LakeLive />
            {status}
            <NotifyBell />
            {help}
            {SIMPLE_MODE ? <DevSwitch on /> : null}
          </div>
        }
        sidebarTop={(rail) => (
          <ContextCard rail={rail} href="#/home" name="ahto" line={gateway.data ? `gateway › ${gateway.data.info.environment}` : "gateway › 127.0.0.1:8080"} title="ahto gateway, through /api" />
        )}
        sidebarBody={(rail) =>
          rail ? (
            <nav className="flex flex-col gap-1 py-2" onKeyDown={moveFocus}>
              {flatOrder(nav).map((id) => pinnedRow(id, true))}
            </nav>
          ) : (
            <nav className="flex h-full flex-col" onKeyDown={moveFocus}>
              <Filter value={filter} onChange={setFilter} inputRef={filterRef} />
              <div className="flex flex-1 flex-col gap-2.5 overflow-y-auto px-2 pt-2 pb-2">
                {SECTIONS.map((sec) => {
                  const ids = shown(sec);
                  if (!ids.length) return null;
                  const zone = sectionDrop(sec);
                  return (
                    <section
                      key={sec}
                      onDragOver={zone.onDragOver}
                      onDrop={zone.onDrop}
                      className={cn("rounded-md transition-colors", zone.target && "bg-sidebar-accent/50")}
                    >
                      <SectionHeader name={SECTION_NAMES[sec]} pinned={sec === "pinned"} open={sec !== "pinned"} />
                      <ul className="flex flex-col gap-px">{ids.flatMap((id) => [pinnedRow(id, false, sec), ...(id === "code" ? repoRows() : [])])}</ul>
                    </section>
                  );
                })}
                {q && !SECTIONS.some((s) => shown(s).length) ? (
                  <p className="text-muted-foreground px-2 py-1 text-xs">No page matches “{filter.trim()}”.</p>
                ) : null}
                {gateway.error && !q ? (
                  <p className="text-muted-foreground px-2 py-1 text-xs">The gateway is not answering on :8080.</p>
                ) : null}
              </div>
              {/* Always there so a screen reader hears each change; outside the scroll so it is seen. */}
              <p role="status" className={cn("text-muted-foreground border-sidebar-border truncate px-4 font-mono text-[10.5px]", note && "border-t py-1.5")}>
                {note}
              </p>
            </nav>
          )
        }
        sidebarFooter={(rail) => (
          <>
            <FooterButtons
              rail={rail}
              items={[
                { href: "#/settings", label: "Settings", icon: <Settings />, active: page === "settings" },
                { href: "#/help", label: "Help", icon: <LifeBuoy />, active: page === "help" },
                { href: "#/about", label: "About", icon: <Info />, active: page === "about" },
              ]}
            />
            <StatusSwitch
              rail={rail}
              on={up}
              icon={up ? <Activity /> : <ServerOff className="text-muted-foreground" />}
              label={up ? "gateway up" : gateway.loading && !gateway.error ? "gateway…" : "gateway down"}
              title={up ? `ahto ${gateway.data?.info.version} answers on /api` : `The gateway is not answering: ${gateway.error ?? "checking"}`}
            />
            <UserCard rail={rail} name="Local developer" line="127.0.0.1, no sign-in" />
          </>
        )}
      >
        <div className="flex h-full flex-col">
          <div key={bodyKey} className="min-h-0 flex-1 overflow-y-auto">
            {body}
          </div>
        </div>
      </Frame>
    </ActionsSlot.Provider>
  );
}
