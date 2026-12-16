// The docs at /docs (atlas/prd/0003): the repository's README and docs/*.md as pages (split at build time by
// vite.config.ts, private blocks left out), and the API explorer under /docs/api (docs-api.tsx). Everything is
// served by this ahto, so a person and an agent read the docs of the build they run, without ahto.dev.
// The docs open inside the app's own window (main.tsx hands DocsApp to App): its top bar, its rail in Developer
// mode, its pages in Simple. Under that: the sidebar with the groups of pages and then the API reference, the page's
// headings at the right from xl, and a sliding menu on a phone. Search is the app's own ⌘K (views/search.tsx).
import { cn } from "@inorbithr/ui/frame/cn";
import {
  ArrowLeft,
  ArrowRight,
  BookMarked,
  Bot,
  Boxes,
  Cable,
  Braces,
  ChevronRight,
  Lock,
  Compass,
  Database,
  Download,
  FileCode2,
  FileText,
  House,
  KeyRound,
  Languages,
  Layers,
  type LucideIcon,
  Menu,
  MessageSquareText,
  Network,
  Plug,
  Rocket,
  Scale,
  Search,
  Settings2,
  ShieldCheck,
  Terminal,
  Waypoints,
  Wrench,
  X,
} from "lucide-react";
import {
  type MouseEvent,
  type ReactNode,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { pages } from "virtual:ahto-docs";
import { API, call, useLoad } from "../api.ts";
import { docLink, docMdUrl, docTitle, docUrl, GROUP_BLURBS, GROUP_NAMES, GROUP_ORDER, type DocGroup, type DocPage } from "../docs-data.ts";
import { renderMarkdown, type TocEntry } from "../markdown-render.ts";
import { Markdown } from "../markdown.tsx";
import { go, ownLink, useLocation } from "../nav.ts";
import { matches, operations, opSlug, type Spec } from "../openapi.ts";
import {
  EYEBROW,
  outlineButton,
  PageBoundary,
  primaryButton,
  useDismiss,
  useMedia,
  WIDE,
} from "../parts.tsx";
import { ApiIndex, ApiOperation, HeroCard, Method, MethodCounts, rise } from "./docs-api.tsx";

const GROUP_ICON: Record<DocGroup, LucideIcon> = {
  start: Compass,
  api: Network,
  use: BookMarked,
  config: Settings2,
  operate: Wrench,
  project: Layers,
};
const GROUPS: [DocGroup, string, LucideIcon][] = GROUP_ORDER.map((g) => [g, GROUP_NAMES[g], GROUP_ICON[g]]);

/** Each page's icon in the sidebar and on the overview; a page not named here gets a plain page. */
const PAGE_ICON: Record<string, LucideIcon> = {
  "": House,
  "getting-started": Rocket,
  mcp: Cable,
  install: Download,
  "what-you-get": Boxes,
  languages: Languages,
  licence: Scale,
  license: Scale,
  gateway: Network,
  "the-api": Braces,
  adapters: Plug,
  development: Wrench,
  commands: Terminal,
  configuration: Settings2,
  lake: Database,
  parsing: FileCode2,
  "private-repositories": KeyRound,
  querying: Search,
  security: ShieldCheck,
};
const iconOf = (slug: string) => PAGE_ICON[slug] ?? FileText;
const AMBER = "text-[var(--brand-amber)]";

const getSpec = (signal: AbortSignal) =>
  call<Spec>("/openapi.json", { signal });

/** The OpenAPI document and its operations, each with its address under /docs/api. */
function useApi() {
  const spec = useLoad(getSpec, "openapi");
  const ops = useMemo(
    () => (spec.data ? operations(spec.data) : []),
    [spec.data],
  );
  const slugs = useMemo(
    () => new Map(ops.map((o) => [o, opSlug(o, ops)])),
    [ops],
  );
  return { spec, ops, slugs };
}
type Api = ReturnType<typeof useApi>;

/** What /docs/<rest> shows. */
type View =
  | { kind: "page"; page: DocPage }
  | { kind: "api" }
  | { kind: "op"; slug: string }
  | { kind: "missing" };

/** Addresses that moved: the Quick start page is part of Getting started now. */
const OLD_SLUG: Record<string, string> = { "quick-start": "getting-started" };

function viewOf(path: string): View {
  const rest = path.replace(/^\/docs\/?/, "").replace(/\/+$/, "");
  if (rest === "api") return { kind: "api" };
  if (rest.startsWith("api/")) return { kind: "op", slug: rest.slice(4) };
  const page = pages.find((p) => p.slug === (OLD_SLUG[rest] ?? rest));
  return page ? { kind: "page", page } : { kind: "missing" };
}

export function DocsApp() {
  const { path, hash } = useLocation();
  const view = viewOf(path);
  const api = useApi();
  const [menu, setMenu] = useState(false);
  const scroller = useRef<HTMLElement>(null);
  const op =
    view.kind === "op"
      ? api.ops.find((o) => api.slugs.get(o) === view.slug)
      : undefined;

  const title =
    view.kind === "page"
      ? view.page.slug
        ? view.page.title
        : "Docs"
      : view.kind === "api"
        ? "API explorer"
        : view.kind === "op"
          ? op
            ? `${op.tag}.${op.name}`
            : "API"
          : "Not found";
  // The same title as the page written for crawlers (seo.ts), so the tab does not change when the app starts.
  const tab = view.kind === "page" ? docTitle(view.page) : `${title} · ahto docs`;
  useEffect(() => {
    document.title = tab;
    return () => {
      document.title = "ahto";
    };
  }, [tab]);

  // A new page starts at its top, or at the heading its address names.
  useEffect(() => {
    setMenu(false);
    const box = scroller.current;
    if (!box) return;
    const target = hash
      ? box.querySelector(`[id="${CSS.escape(hash)}"]`)
      : null;
    if (target) target.scrollIntoView({ block: "start" });
    else box.scrollTo({ top: 0 });
    // An operation's page draws once the document is in: scroll again then.
  }, [path, hash, op !== undefined]);

  // Links to other docs pages move without loading the app again.
  const onClick = (e: MouseEvent) => {
    const href = ownLink(e);
    if (!href) return;
    e.preventDefault();
    go(href);
  };

  let body: ReactNode;
  if (view.kind === "page")
    body = view.page.slug ? (
      <DocArticle page={view.page} />
    ) : (
      <Overview api={api} />
    );
  else if (view.kind === "api")
    body = <ApiIndex spec={api.spec} ops={api.ops} slugs={api.slugs} />;
  else if (view.kind === "op")
    body = op ? (
      <ApiOperation key={view.slug} op={op} ops={api.ops} slugs={api.slugs} />
    ) : api.spec.loading && !api.spec.data ? (
      <p className="text-muted-foreground py-16 text-center text-[14px]">
        Reading the gateway's API…
      </p>
    ) : (
      <Missing
        what={
          api.spec.error
            ? `The gateway did not send its API: ${api.spec.error}`
            : "No operation of the gateway has this address."
        }
      />
    );
  else body = <Missing what="No page of the docs has this address." />;

  return (
    <div
      className="bg-background text-foreground flex h-full min-h-0 flex-col"
      onClick={onClick}
    >
      <div className="relative flex min-h-0 flex-1">
        <Sidebar
          api={api}
          path={path}
          open={menu}
          onClose={() => setMenu(false)}
        />
        <main
          ref={scroller}
          className="min-w-0 flex-1 overflow-y-auto scroll-smooth [scroll-padding-top:1.5rem]"
        >
          <div className="bg-background/80 sticky top-0 z-10 flex items-center gap-2 border-b px-3 py-2 backdrop-blur-xl lg:hidden">
            <button
              type="button"
              onClick={() => setMenu((m) => !m)}
              aria-label={menu ? "Close the docs menu" : "Open the docs menu"}
              aria-expanded={menu}
              className="text-muted-foreground hover:bg-muted hover:text-foreground grid size-8 shrink-0 place-items-center rounded-lg transition-colors [&>svg]:size-4"
            >
              {menu ? <X /> : <Menu />}
            </button>
            <span className="min-w-0 truncate text-[15px] font-medium">{title}</span>
          </div>
          <PageBoundary key={path} at={path}>
            <div className="docs-rise">{body}</div>
          </PageBoundary>
        </main>
      </div>
    </div>
  );
}

/** One line of the sidebar: its icon, its name, and, when it is the page you are on, the amber bar and tint. */
function NavLink({
  href,
  here,
  icon,
  children,
}: {
  href: string;
  here: boolean;
  icon?: ReactNode;
  children: ReactNode;
}) {
  return (
    <a
      href={href}
      aria-current={here ? "page" : undefined}
      className={cn(
        "group/nav focus-visible:ring-ring/50 relative flex min-h-8 items-center gap-2.5 rounded-lg px-2.5 py-1 text-[14px] outline-none transition-all duration-200 focus-visible:ring-[3px]",
        here
          ? "text-foreground bg-[var(--brand-amber)]/10 font-medium"
          : "text-muted-foreground hover:bg-muted/70 hover:text-foreground motion-safe:hover:translate-x-0.5",
      )}
    >
      {here ? (
        <span
          aria-hidden
          className="docs-fade absolute inset-y-1.5 -left-px w-[3px] rounded-full bg-[var(--brand-amber)] shadow-[0_0_8px_var(--brand-amber)]"
        />
      ) : null}
      {icon ? (
        <span
          aria-hidden
          className={cn(
            "grid size-4 shrink-0 place-items-center transition-colors [&>svg]:size-4",
            here ? AMBER : "opacity-60 group-hover/nav:opacity-100",
          )}
        >
          {icon}
        </span>
      ) : null}
      <span className="min-w-0 truncate">{children}</span>
    </a>
  );
}

/** A group's heading in the sidebar: its icon on a tinted tile, its name and how many pages it holds. */
function GroupHead({
  icon: Icon,
  label,
  n,
}: {
  icon: LucideIcon;
  label: string;
  n?: number;
}) {
  return (
    <p className="flex items-center gap-2 px-2.5 pb-1.5">
      <span className="bg-muted text-foreground/70 grid size-5 place-items-center rounded-md ring-1 ring-black/5 dark:ring-white/10">
        <Icon aria-hidden className="size-3" />
      </span>
      <span className={EYEBROW}>{label}</span>
      {n ? (
        <span className="text-muted-foreground/70 ml-auto font-mono text-[11.5px] tabular-nums">
          {n}
        </span>
      ) : null}
    </p>
  );
}

function Sidebar({
  api,
  path,
  open,
  onClose,
}: {
  api: Api;
  path: string;
  open: boolean;
  onClose: () => void;
}) {
  const wide = useMedia("(min-width: 64rem)");
  const here = path.replace(/\/+$/, "") || "/docs";
  const [find, setFind] = useState("");
  const tags = [...new Set(api.ops.map((o) => o.tag))];
  const openTag = here.startsWith("/docs/api/") ? here.split("/")[3] : "";
  const box = useDismiss<HTMLElement>(open && !wide, onClose);
  if (!wide && !open) return null;
  return (
    <>
      {!wide ? (
        <div
          aria-hidden
          className="docs-fade absolute inset-0 z-10 bg-black/30 backdrop-blur-[2px]"
        />
      ) : null}
      <nav
        ref={box}
        aria-label="Docs"
        className={cn(
          "flex shrink-0 flex-col gap-6 overflow-y-auto px-3 py-5 [scrollbar-width:thin]",
          wide
            ? "bg-card/40 w-68 border-r"
            : "docs-drawer bg-background absolute inset-y-0 left-0 z-20 w-[min(19rem,86vw)] border-r shadow-2xl",
        )}
      >
        {GROUPS.map(([g, label, icon]) => {
            const list = pages.filter((p) => p.group === g);
            if (!list.length) return null;
            return (
              <div key={g} className="flex flex-col gap-0.5">
                <GroupHead icon={icon} label={label} n={list.length} />
                {list.map((p) => {
                  const Icon = iconOf(p.slug);
                  return (
                    <NavLink
                      key={p.slug}
                      href={docUrl(p.slug)}
                      here={here === docUrl(p.slug)}
                      icon={<Icon />}
                    >
                      {p.slug ? p.title : "Overview"}
                    </NavLink>
                  );
                })}
              </div>
            );
          })}
          <div className="flex flex-col gap-0.5">
            <GroupHead icon={Braces} label="API reference" n={api.ops.length} />
            <NavLink
              href="/docs/api"
              here={here === "/docs/api"}
              icon={<Waypoints />}
            >
              Explorer
            </NavLink>
            {api.ops.length ? (
              <input
                type="search"
                value={find}
                onChange={(e) => setFind(e.target.value)}
                placeholder="Find a method"
                aria-label="Find a method in the API"
                className="bg-background placeholder:text-muted-foreground focus-visible:border-ring mx-1 my-1 h-8 rounded-lg border px-2.5 text-[13.5px] outline-none"
              />
            ) : null}
            {tags.map((t) => {
              const ops = api.ops.filter((o) => o.tag === t && matches(o, find));
              if (!ops.length) return null;
              return (
                <details key={t} open={t === openTag || find.trim() !== ""} className="group/tag">
                  <summary className="text-muted-foreground hover:bg-muted/70 hover:text-foreground flex min-h-8 cursor-pointer list-none items-center gap-2.5 rounded-lg px-2.5 py-1 text-[14px] transition-colors group-open/tag:text-foreground [&::-webkit-details-marker]:hidden">
                    <ChevronRight
                      aria-hidden
                      className="size-4 shrink-0 opacity-60 transition-transform duration-200 group-open/tag:rotate-90"
                    />
                    <span className="min-w-0 truncate">{t}</span>
                    <span className="bg-muted ml-auto rounded-full px-1.5 font-mono text-[11.5px] tabular-nums">
                      {ops.length}
                    </span>
                  </summary>
                  <div className="docs-fade border-border/70 my-0.5 ml-[1.15rem] flex flex-col gap-0.5 border-l pl-2">
                    {ops.map((o) => {
                      const href = `/docs/api/${api.slugs.get(o)}`;
                      return (
                        <NavLink key={href} href={href} here={here === href}>
                          <span className="flex min-w-0 items-center gap-2" title={o.served ? undefined : `Documented only: ${o.reason}`}>
                            <Method m={o.method} className={o.served ? undefined : "opacity-50"} />
                            <span className={cn("min-w-0 truncate", !o.served && "opacity-60")}>{o.name}</span>
                            {o.served ? null : <Lock aria-label={o.reason} className="ml-auto size-3 shrink-0 opacity-60" />}
                          </span>
                        </NavLink>
                      );
                    })}
                  </div>
                </details>
              );
            })}
            {api.spec.loading && !api.spec.data ? (
              <p className="text-muted-foreground px-2.5 py-1 text-[13px]">
                Reading the gateway's API…
              </p>
            ) : null}
            {api.spec.error && !api.spec.data ? (
              <p className="text-muted-foreground px-2.5 py-1 text-[13px]">
                The gateway's API is not in reach.
              </p>
            ) : null}
          </div>
      </nav>
    </>
  );
}

/** A docs page: its group, its text, its headings at the right from xl, the page before and after. */
function DocArticle({ page }: { page: DocPage }) {
  const toc = useMemo(
    () =>
      renderMarkdown(page.text).toc.filter(
        (t) => t.level === 2 || t.level === 3,
      ),
    [page.text],
  );
  const wide = useMedia(WIDE);
  const at = pages.indexOf(page);
  const prev = pages[at - 1];
  const next = pages[at + 1];
  const group = GROUPS.find(([g]) => g === page.group);
  const Icon = iconOf(page.slug);
  return (
    <div className="mx-auto flex max-w-6xl gap-10 px-5 py-8 sm:px-8 lg:py-10">
      <div className="min-w-0 flex-1">
        <p className="mb-4 flex items-center gap-2">
          <span className="grid size-6 place-items-center rounded-md bg-[var(--brand-amber)]/12 text-[var(--brand-amber)] ring-1 ring-[var(--brand-amber)]/25">
            <Icon aria-hidden className="size-3.5" />
          </span>
          <span className={EYEBROW}>{group?.[1]}</span>
        </p>
        <Markdown text={page.text} front="hide" className="md-docs max-w-3xl" link={docLink} />
        <PageFoot page={page} />
        <nav
          aria-label="Next and previous"
          className="mt-8 grid max-w-3xl gap-3 sm:grid-cols-2"
        >
          {prev ? (
            <Step
              href={docUrl(prev.slug)}
              dir="prev"
              title={prev.slug ? prev.title : "Overview"}
            />
          ) : (
            <span />
          )}
          {next ? (
            <Step href={docUrl(next.slug)} dir="next" title={next.title} />
          ) : (
            <Step href="/docs/api" dir="next" title="API explorer" />
          )}
        </nav>
      </div>
      {wide && toc.length > 1 ? <Toc toc={toc} /> : null}
    </div>
  );
}

function PageFoot({ page }: { page: DocPage }) {
  return (
    <p className="text-muted-foreground mt-10 flex max-w-3xl flex-wrap items-center gap-x-4 gap-y-1 border-t pt-4 text-[13.5px]">
      <span className="inline-flex items-center gap-1.5">
        <FileText className="size-3.5" />
        From <code className="font-mono">{page.source}</code> in this build
      </span>
      <a
        href={docMdUrl(page.slug)}
        className="hover:text-foreground inline-flex items-center gap-1.5 underline-offset-4 hover:underline"
      >
        <Bot className="size-3.5" />
        This page as Markdown
      </a>
    </p>
  );
}

function Step({
  href,
  dir,
  title,
}: {
  href: string;
  dir: "prev" | "next";
  title: string;
}) {
  return (
    <a
      href={href}
      className={cn(
        "bg-card hover:border-foreground/20 group flex flex-col gap-0.5 rounded-xl border px-4 py-3 shadow-xs transition-all duration-200 motion-safe:hover:-translate-y-0.5 hover:shadow-md",
        dir === "next" && "text-right sm:col-start-2",
      )}
    >
      <span className="text-muted-foreground text-[12.5px]">
        {dir === "prev" ? "Previous" : "Next"}
      </span>
      <span
        className={cn(
          "flex items-center gap-1.5 text-[15px] font-medium",
          dir === "next" && "justify-end",
        )}
      >
        {dir === "prev" ? (
          <ArrowLeft className="size-3.5 transition-transform group-hover:-translate-x-0.5 group-hover:text-[var(--brand-amber)]" />
        ) : null}
        {title}
        {dir === "next" ? (
          <ArrowRight className="size-3.5 transition-transform group-hover:translate-x-0.5 group-hover:text-[var(--brand-amber)]" />
        ) : null}
      </span>
    </a>
  );
}

/** The page's headings, the one in view marked in amber. */
function Toc({ toc }: { toc: TocEntry[] }) {
  const [seen, setSeen] = useState(toc[0]?.id ?? "");
  useEffect(() => {
    const els = toc
      .map((t) => document.getElementById(t.id))
      .filter((e): e is HTMLElement => !!e);
    if (!els.length) return;
    const io = new IntersectionObserver(
      (entries) => {
        const top = entries
          .filter((e) => e.isIntersecting)
          .sort(
            (a, b) => a.boundingClientRect.top - b.boundingClientRect.top,
          )[0];
        if (top) setSeen(top.target.id);
      },
      { rootMargin: "0px 0px -70% 0px" },
    );
    for (const e of els) io.observe(e);
    return () => io.disconnect();
  }, [toc]);
  return (
    <aside className="sticky top-0 w-52 shrink-0 self-start pt-8">
      <p className={cn(EYEBROW, "mb-2")}>On this page</p>
      <ul className="flex flex-col gap-0.5 border-l text-[13.5px]">
        {toc.map((t) => (
          <li key={t.id}>
            <a
              href={`#${t.id}`}
              onClick={(e) => {
                e.preventDefault();
                history.replaceState(null, "", `#${t.id}`);
                document
                  .getElementById(t.id)
                  ?.scrollIntoView({ behavior: "smooth", block: "start" });
                setSeen(t.id);
              }}
              className={cn(
                "-ml-px block border-l-2 py-1 pr-2 transition-colors duration-200",
                t.level === 3 ? "pl-6" : "pl-3",
                seen === t.id
                  ? "text-foreground border-[var(--brand-amber)]"
                  : "text-muted-foreground hover:text-foreground border-transparent",
              )}
            >
              {t.title}
            </a>
          </li>
        ))}
      </ul>
    </aside>
  );
}

/** A card's delay as it rises in, so the overview's cards come in turn. */

/** /docs: what ahto does in one picture, three steps in, the ways to read on, then the README's opening. */
function Overview({ api }: { api: Api }) {
  const home = pages.find((p) => p.slug === "")!;
  const first = pages.find((p) => p.slug === "getting-started");
  const base = docUrl(
    first?.slug ?? pages.find((p) => p.group === "start")?.slug ?? "",
  );
  const steps: [string, string, string, LucideIcon][] = [
    [
      "Install",
      "Get the ahto binary on your machine.",
      `${base}#install`,
      Download,
    ],
    [
      "Add a repository",
      "Read its history into your own lake.",
      `${base}#add-a-repository`,
      Waypoints,
    ],
    [
      "Ask a question",
      "Query the lake from the command line or the app.",
      `${base}#a-first-question`,
      MessageSquareText,
    ],
  ];
  return (
    <div className="mx-auto flex max-w-6xl flex-col gap-10 px-5 py-8 sm:px-8 lg:py-10">
      <HeroCard>
        <div className="grid items-center gap-6 p-6 sm:p-8 lg:grid-cols-[1.05fr_1fr] lg:gap-4 lg:p-10">
          <div className="flex flex-col gap-4">
            <p className="flex items-center gap-2">
              <span
                aria-hidden
                className="size-1.5 rounded-full bg-[var(--brand-amber)] shadow-[0_0_8px_var(--brand-amber)]"
              />
              <span className={EYEBROW}>ahto docs</span>
            </p>
            <h1 className="text-[28px] leading-[1.15] font-semibold tracking-tight text-balance sm:text-[34px]">
              Your repositories' history,{" "}
              <span className="text-[var(--brand-amber)]">as data</span> you
              can ask.
            </h1>
            <p className="text-muted-foreground max-w-xl text-[16px] leading-relaxed text-pretty">
              {home.summary}
            </p>
            <div className="mt-1 flex flex-wrap items-center gap-2">
              <a href={base} className={cn(primaryButton, "h-9 px-4")}>
                <Rocket /> Get started
              </a>
              <a href="/docs/api" className={cn(outlineButton, "h-9 px-4")}>
                <Braces /> API explorer
                {api.ops.length ? (
                  <span className="bg-muted text-muted-foreground rounded-full px-1.5 font-mono text-[11.5px] tabular-nums">
                    {api.ops.length}
                  </span>
                ) : null}
              </a>
            </div>
          </div>
          <LakePicture />
        </div>
      </HeroCard>

      <section aria-labelledby="docs-start" className="flex flex-col gap-3">
        <h2 id="docs-start" className={EYEBROW}>
          Start here
        </h2>
        <ol className="grid gap-3 sm:grid-cols-3">
          {steps.map(([t, text, href, Icon], i) => (
            <li key={t} className="docs-rise" style={rise(i + 1)}>
              <a
                href={href}
                className="bg-card hover:border-foreground/20 group relative flex h-full flex-col gap-3 overflow-hidden rounded-xl border p-4 shadow-xs transition-all duration-200 motion-safe:hover:-translate-y-0.5 hover:shadow-md"
              >
                <span className="flex items-center justify-between">
                  <span className="grid size-9 place-items-center rounded-lg bg-gradient-to-br from-[var(--brand-amber)]/25 to-[var(--brand-amber)]/5 text-[var(--brand-amber)] ring-1 ring-[var(--brand-amber)]/25 transition-transform duration-200 group-hover:scale-105">
                    <Icon aria-hidden className="size-[18px]" />
                  </span>
                  <span className="text-muted-foreground/50 font-mono text-[22px] font-semibold tabular-nums">
                    0{i + 1}
                  </span>
                </span>
                <span className="flex min-w-0 flex-col gap-1">
                  <span className="flex items-center gap-1.5 text-[16px] font-medium">
                    {t}
                    <ArrowRight className="size-3.5 opacity-0 transition-all duration-200 group-hover:translate-x-0.5 group-hover:opacity-100" />
                  </span>
                  <span className="text-muted-foreground text-[14px] text-pretty">
                    {text}
                  </span>
                </span>
              </a>
            </li>
          ))}
        </ol>
      </section>

      <section aria-labelledby="docs-read" className="flex flex-col gap-3">
        <h2 id="docs-read" className={EYEBROW}>
          Read on
        </h2>
        <div className="grid gap-3 lg:grid-cols-3">
          {GROUPS.filter(([g]) => g !== "start").map(([g, label, icon], n) => {
            const list = pages.filter((p) => p.group === g);
            return (
              <ReadCard
                key={g}
                i={n + 4}
                icon={icon}
                title={label}
                text={GROUP_BLURBS[g]}
                href={docUrl(list[0]?.slug ?? "")}
              >
                <Chips list={list} />
              </ReadCard>
            );
          })}
          <ReadCard
            i={GROUPS.length + 4}
            icon={Braces}
            title="API explorer"
            text="Every operation of this gateway, with real requests you can send."
            href="/docs/api"
          >
            {api.ops.length ? (
              <MethodCounts ops={api.ops} />
            ) : (
              <span className="text-muted-foreground text-[13px]">
                {api.spec.error
                  ? "The gateway's API is not in reach."
                  : "Reading the gateway's API…"}
              </span>
            )}
          </ReadCard>
        </div>
        <div
          className="docs-rise bg-card flex flex-col gap-3 rounded-xl border p-4 shadow-xs"
          style={rise(7)}
        >
          <p className="flex items-center gap-2 text-[15px] font-medium">
            <span className="bg-muted grid size-7 place-items-center rounded-lg ring-1 ring-black/5 dark:ring-white/10">
              <Bot aria-hidden className="size-4" />
            </span>
            For agents
            <span className="text-muted-foreground text-[13.5px] font-normal max-sm:hidden">
              The same docs and API, in forms an agent reads.
            </span>
          </p>
          <ul className="grid gap-2 text-[14px] sm:grid-cols-2 lg:grid-cols-3">
            <AgentLink
              href="/llms.txt"
              text="The docs' index, one line per page"
            />
            <AgentLink
              href="/llms-full.txt"
              text="Every docs page in one file"
            />
            <AgentLink
              href={`${API}/llms.txt`}
              text="The gateway's live API, for an agent"
            />
            <AgentLink
              href={`${API}/agent`}
              text="The same as a page with no JavaScript"
            />
            <AgentLink
              href={`${API}/openapi.json`}
              text="The OpenAPI document"
            />
            <AgentLink href={docMdUrl("")} text="This overview as Markdown" />
          </ul>
        </div>
      </section>

      <section className="border-t pt-8">
        <Markdown text={home.text} front="hide" className="md-docs max-w-3xl" link={docLink} />
        <PageFoot page={home} />
      </section>
    </div>
  );
}

/** The overview's picture: commits from three repositories flow into the local lake, and out of it to SQL, agents
 *  and the API. Drawn, not a chart: no numbers in it. */
function LakePicture() {
  const rows = [44, 100, 156];
  const outs: [number, string][] = [
    [44, "SQL"],
    [100, "Agents"],
    [156, "API"],
  ];
  return (
    <figure className="m-0">
      <svg
        viewBox="0 0 360 200"
        role="img"
        aria-label="Commits from your repositories flow into a lake on your machine, which answers SQL, agents and the API."
        className="mx-auto h-auto w-full max-w-[460px] overflow-visible"
      >
        {rows.map((y, r) => (
          <g key={y}>
            <line
              x1={14}
              y1={y}
              x2={104}
              y2={y}
              className="stroke-border"
              strokeWidth={1.5}
              strokeLinecap="round"
            />
            {[24, 50, 76].map((x, c) => (
              <circle
                key={x}
                cx={x}
                cy={y}
                r={4.5}
                className="docs-pulse fill-card stroke-[var(--brand-amber)]"
                strokeWidth={2}
                style={{ animationDelay: `${(r * 3 + c) * 260}ms` }}
              />
            ))}
            <path
              d={`M104 ${y} C 140 ${y}, 136 100, 164 100`}
              fill="none"
              className="stroke-border"
              strokeWidth={1.5}
            />
            <path
              d={`M104 ${y} C 140 ${y}, 136 100, 164 100`}
              fill="none"
              className="docs-flow stroke-[var(--brand-amber)]"
              strokeWidth={2}
              strokeLinecap="round"
              style={{ animationDelay: `${r * 300}ms` }}
            />
          </g>
        ))}
        <text
          x={14}
          y={22}
          className="fill-muted-foreground font-mono text-[10px] tracking-[0.12em] uppercase"
        >
          Commits
        </text>

        <g>
          <path
            d="M166 74 v52 a36 10 0 0 0 72 0 v-52"
            className="fill-[var(--tone-blue)]/10 stroke-[var(--tone-blue)]"
            strokeWidth={1.5}
          />
          <ellipse
            cx={202}
            cy={74}
            rx={36}
            ry={10}
            className="fill-card stroke-[var(--tone-blue)]"
            strokeWidth={1.5}
          />
          {[94, 108].map((y, i) => (
            <path
              key={y}
              d={`M172 ${y} q 7.5 -4 15 0 t 15 0 t 15 0 t 15 0`}
              fill="none"
              className="docs-wave stroke-[var(--tone-blue)]"
              strokeOpacity={0.6}
              strokeWidth={1.5}
              strokeLinecap="round"
              style={{ animationDelay: `${i * 800}ms` }}
            />
          ))}
          <text
            x={202}
            y={160}
            textAnchor="middle"
            className="fill-muted-foreground font-mono text-[10px] tracking-[0.12em] uppercase"
          >
            Your lake
          </text>
        </g>

        {outs.map(([y, label], i) => (
          <g key={label}>
            <path
              d={`M240 100 C 266 100, 262 ${y}, 288 ${y}`}
              fill="none"
              className="stroke-border"
              strokeWidth={1.5}
            />
            <path
              d={`M240 100 C 266 100, 262 ${y}, 288 ${y}`}
              fill="none"
              className="docs-flow stroke-[var(--tone-blue)]"
              strokeWidth={2}
              strokeLinecap="round"
              style={{ animationDelay: `${i * 300 + 150}ms` }}
            />
            <rect
              x={288}
              y={y - 12}
              width={62}
              height={24}
              rx={7}
              className="fill-card stroke-border"
              strokeWidth={1.5}
            />
            <text
              x={319}
              y={y + 4}
              textAnchor="middle"
              className="fill-foreground text-[12px] font-medium"
            >
              {label}
            </text>
          </g>
        ))}
      </svg>
    </figure>
  );
}

/** One card of "Read on": a tinted icon, the name as its link, a line, and what is in it. */
function ReadCard({
  i,
  icon: Icon,
  title,
  text,
  href,
  children,
}: {
  i: number;
  icon: LucideIcon;
  title: string;
  text: string;
  href: string;
  children: ReactNode;
}) {
  return (
    <div
      className="docs-rise bg-card hover:border-foreground/20 group relative flex flex-col gap-3 rounded-xl border p-4 shadow-xs transition-all duration-200 motion-safe:hover:-translate-y-0.5 hover:shadow-md"
      style={rise(i)}
    >
      <span className="bg-muted text-foreground/80 grid size-9 place-items-center rounded-lg ring-1 ring-black/5 transition-colors group-hover:text-[var(--brand-amber)] dark:ring-white/10">
        <Icon aria-hidden className="size-[18px]" />
      </span>
      <span className="flex flex-col gap-1">
        <a
          href={href}
          className="flex items-center gap-1.5 text-[16px] font-medium outline-none after:absolute after:inset-0 after:rounded-xl focus-visible:after:ring-[3px] focus-visible:after:ring-ring/50"
        >
          {title}
          <ArrowRight className="size-3.5 transition-transform duration-200 group-hover:translate-x-0.5" />
        </a>
        <span className="text-muted-foreground text-[14px] text-pretty">
          {text}
        </span>
      </span>
      <div className="relative z-10 mt-auto">{children}</div>
    </div>
  );
}

/** A few pages as small links, the rest counted. */
function Chips({ list }: { list: DocPage[] }) {
  const shown = list.slice(0, 5);
  return (
    <span className="flex flex-wrap gap-1.5">
      {shown.map((p) => {
        const Icon = iconOf(p.slug);
        return (
          <a
            key={p.slug}
            href={docUrl(p.slug)}
            className="bg-muted/60 text-muted-foreground hover:text-foreground hover:bg-muted inline-flex min-h-6 items-center gap-1 rounded-md px-2 py-0.5 text-[13px] transition-colors"
          >
            <Icon aria-hidden className="size-3" />
            {p.title}
          </a>
        );
      })}
      {list.length > shown.length ? (
        <span className="text-muted-foreground px-1 py-0.5 text-[13px]">
          +{list.length - shown.length} more
        </span>
      ) : null}
    </span>
  );
}

function AgentLink({ href, text }: { href: string; text: string }) {
  return (
    <li>
      <a
        href={href}
        target="_blank"
        rel="noreferrer"
        className="hover:bg-muted/50 hover:border-foreground/20 group flex items-center gap-3 rounded-lg border px-3 py-2 transition-colors"
      >
        <code className="shrink-0 font-mono text-[13px] group-hover:text-[var(--brand-amber)]">
          {href}
        </code>
        <span className="text-muted-foreground min-w-0 truncate text-[13.5px]">
          {text}
        </span>
      </a>
    </li>
  );
}

function Missing({ what }: { what: string }) {
  return (
    <div className="mx-auto flex max-w-xl flex-col items-center gap-3 px-6 py-20 text-center">
      <p className="text-[20px] font-semibold">Not found</p>
      <p className="text-muted-foreground text-[15px]">{what}</p>
      <a href="/docs" className={outlineButton}>
        <ArrowLeft /> The docs' overview
      </a>
    </div>
  );
}
