// The docs at /docs (atlas/prd/0003): the repository's README and docs/*.md as pages (split at build time by
// vite.config.ts, private blocks left out), and the API explorer under /docs/api (docs-api.tsx). Everything is
// served by this ahto, so a person and an agent read the docs of the build they run, without ahto.dev.
// The layout follows developers.inorbit.hr: a top bar with search, the pages at the left, the page's headings
// at the right from xl, a menu on a phone.
import { cn } from "@inorbithr/ui/frame/cn";
import { ArrowLeft, ArrowRight, BookOpen, Bot, Braces, FileText, Menu, Search, X } from "lucide-react";
import { type KeyboardEvent, type MouseEvent, type ReactNode, useEffect, useMemo, useRef, useState } from "react";
import { pages } from "virtual:ahto-docs";
import { API, call, useLoad } from "../api.ts";
import { AhtoLogo } from "../brand.tsx";
import { docMdUrl, docUrl, type DocGroup, type DocPage } from "../docs-data.ts";
import { renderMarkdown, type TocEntry } from "../markdown-render.ts";
import { Markdown } from "../markdown.tsx";
import { go, ownLink, useLocation } from "../nav.ts";
import { GatewayStatus } from "../notifications.tsx";
import { operations, opSlug, type Operation, type Spec } from "../openapi.ts";
import { EYEBROW, KeyHint, outlineButton, PageBoundary, useDismiss, useMedia, WIDE } from "../parts.tsx";
import { ApiIndex, ApiOperation, METHOD_TONE } from "./docs-api.tsx";

const GROUPS: [DocGroup, string][] = [
  ["start", "Start"],
  ["guides", "Guides"],
  ["reference", "Reference"],
];

const getSpec = (signal: AbortSignal) => call<Spec>("/openapi.json", { signal });

/** The OpenAPI document and its operations, each with its address under /docs/api. */
function useApi() {
  const spec = useLoad(getSpec, "openapi");
  const ops = useMemo(() => (spec.data ? operations(spec.data) : []), [spec.data]);
  const slugs = useMemo(() => new Map(ops.map((o) => [o, opSlug(o, ops)])), [ops]);
  return { spec, ops, slugs };
}
type Api = ReturnType<typeof useApi>;

/** What /docs/<rest> shows. */
type View = { kind: "page"; page: DocPage } | { kind: "api" } | { kind: "op"; slug: string } | { kind: "missing" };

function viewOf(path: string): View {
  const rest = path.replace(/^\/docs\/?/, "").replace(/\/+$/, "");
  if (rest === "api") return { kind: "api" };
  if (rest.startsWith("api/")) return { kind: "op", slug: rest.slice(4) };
  const page = pages.find((p) => p.slug === rest);
  return page ? { kind: "page", page } : { kind: "missing" };
}

export function DocsApp() {
  const { path, hash } = useLocation();
  const view = viewOf(path);
  const api = useApi();
  const [menu, setMenu] = useState(false);
  const scroller = useRef<HTMLElement>(null);
  const op = view.kind === "op" ? api.ops.find((o) => api.slugs.get(o) === view.slug) : undefined;

  const title =
    view.kind === "page" ? (view.page.slug ? view.page.title : "Docs") : view.kind === "api" ? "API explorer" : view.kind === "op" ? (op ? `${op.tag}.${op.name}` : "API") : "Not found";
  useEffect(() => {
    document.title = `${title} · ahto docs`;
    return () => {
      document.title = "ahto";
    };
  }, [title]);

  // A new page starts at its top, or at the heading its address names.
  useEffect(() => {
    setMenu(false);
    const box = scroller.current;
    if (!box) return;
    const target = hash ? box.querySelector(`[id="${CSS.escape(hash)}"]`) : null;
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
  if (view.kind === "page") body = view.page.slug ? <DocArticle page={view.page} /> : <Overview api={api} />;
  else if (view.kind === "api") body = <ApiIndex spec={api.spec} ops={api.ops} slugs={api.slugs} />;
  else if (view.kind === "op")
    body = op ? (
      <ApiOperation key={view.slug} op={op} />
    ) : api.spec.loading && !api.spec.data ? (
      <p className="text-muted-foreground py-16 text-center text-[13px]">Reading the gateway's API…</p>
    ) : (
      <Missing what={api.spec.error ? `The gateway did not send its API: ${api.spec.error}` : "No operation of the gateway has this address."} />
    );
  else body = <Missing what="No page of the docs has this address." />;

  return (
    <div className="bg-background text-foreground flex h-dvh flex-col" onClick={onClick}>
      <DocsTop api={api} onMenu={() => setMenu((m) => !m)} menu={menu} />
      <div className="relative flex min-h-0 flex-1">
        <Sidebar api={api} path={path} open={menu} onClose={() => setMenu(false)} />
        <main ref={scroller} className="min-w-0 flex-1 overflow-y-auto scroll-smooth [scroll-padding-top:1.5rem]">
          <PageBoundary key={path} at={path}>
            {body}
          </PageBoundary>
        </main>
      </div>
    </div>
  );
}

function DocsTop({ api, onMenu, menu }: { api: Api; onMenu: () => void; menu: boolean }) {
  return (
    <header className="bg-background/80 relative z-30 flex h-14 shrink-0 items-center gap-2 border-b px-3 backdrop-blur-xl sm:gap-3 lg:px-5">
      <button
        type="button"
        onClick={onMenu}
        aria-label={menu ? "Close the menu" : "Open the menu"}
        aria-expanded={menu}
        className="text-muted-foreground hover:bg-muted hover:text-foreground grid size-8 place-items-center rounded-lg lg:hidden [&>svg]:size-4"
      >
        {menu ? <X /> : <Menu />}
      </button>
      <a href="/docs" aria-label="ahto docs" className="focus-visible:ring-ring/50 -m-1 flex shrink-0 items-center gap-2 rounded-lg p-1 outline-none focus-visible:ring-[3px]">
        <AhtoLogo />
        <span className="text-muted-foreground border-l pl-2 text-[13.5px] font-medium max-sm:hidden">Docs</span>
      </a>
      <DocsSearch api={api} />
      <div className="ml-auto flex shrink-0 items-center gap-1.5 sm:gap-2">
        <GatewayStatus />
        <a href="/" className={cn(outlineButton, "max-sm:px-2")} title="Open the app">
          <ArrowLeft />
          <span className="max-sm:hidden">Open the app</span>
        </a>
      </div>
    </header>
  );
}

/** One line of the sidebar. */
function NavLink({ href, here, children, mono }: { href: string; here: boolean; children: ReactNode; mono?: boolean }) {
  return (
    <a
      href={href}
      aria-current={here ? "page" : undefined}
      className={cn(
        "focus-visible:ring-ring/50 flex min-h-7 items-center gap-2 rounded-md px-2 py-1 text-[13px] outline-none focus-visible:ring-[3px]",
        mono && "font-mono text-[12px]",
        here ? "bg-muted text-foreground font-medium" : "text-muted-foreground hover:bg-muted/60 hover:text-foreground",
      )}
    >
      {children}
    </a>
  );
}

function Sidebar({ api, path, open, onClose }: { api: Api; path: string; open: boolean; onClose: () => void }) {
  const wide = useMedia("(min-width: 64rem)");
  const here = path.replace(/\/+$/, "") || "/docs";
  const tags = [...new Set(api.ops.map((o) => o.tag))];
  const openTag = here.startsWith("/docs/api/") ? here.split("/")[3] : "";
  const box = useDismiss<HTMLElement>(open && !wide, onClose);
  if (!wide && !open) return null;
  return (
    <>
      {!wide ? <div aria-hidden className="fixed inset-0 top-14 z-10 bg-black/30" /> : null}
      <nav
        ref={box}
        aria-label="Docs"
        className={cn(
          "flex w-64 shrink-0 flex-col gap-5 overflow-y-auto border-r px-3 py-5",
          wide ? "bg-muted/20" : "bg-background fixed inset-y-0 top-14 left-0 z-20 w-[min(18rem,85vw)] shadow-xl",
        )}
      >
        {GROUPS.map(([g, label]) => (
          <div key={g} className="flex flex-col gap-0.5">
            <p className={cn(EYEBROW, "px-2 pb-1")}>{label}</p>
            {pages
              .filter((p) => p.group === g)
              .map((p) => (
                <NavLink key={p.slug} href={docUrl(p.slug)} here={here === docUrl(p.slug)}>
                  {p.slug ? p.title : "Overview"}
                </NavLink>
              ))}
          </div>
        ))}
        <div className="flex flex-col gap-0.5">
          <p className={cn(EYEBROW, "px-2 pb-1")}>API</p>
          <NavLink href="/docs/api" here={here === "/docs/api"}>
            Explorer
          </NavLink>
          {tags.map((t) => (
            <details key={t} open={t === openTag} className="group">
              <summary className="text-muted-foreground hover:bg-muted/60 hover:text-foreground flex min-h-7 cursor-pointer list-none items-center gap-2 rounded-md px-2 py-1 text-[13px] [&::-webkit-details-marker]:hidden">
                <ArrowRight className="size-3 transition-transform group-open:rotate-90" />
                {t}
                <span className="ml-auto font-mono text-[11px] opacity-60">{api.ops.filter((o) => o.tag === t).length}</span>
              </summary>
              <div className="ml-3 flex flex-col gap-0.5 border-l pl-2">
                {api.ops
                  .filter((o) => o.tag === t)
                  .map((o) => {
                    const href = `/docs/api/${api.slugs.get(o)}`;
                    return (
                      <NavLink key={href} href={href} here={here === href}>
                        <span className={cn("w-8 shrink-0 font-mono text-[9.5px] font-semibold", METHOD_TONE[o.method])}>{o.method}</span>
                        <span className="truncate">{o.name}</span>
                      </NavLink>
                    );
                  })}
              </div>
            </details>
          ))}
          {api.spec.error && !api.spec.data ? <p className="text-muted-foreground px-2 text-[12px]">The gateway's API is not in reach.</p> : null}
        </div>
      </nav>
    </>
  );
}

/** A docs page: its text, its headings at the right from xl, the page before and after, and its Markdown. */
function DocArticle({ page }: { page: DocPage }) {
  const toc = useMemo(() => renderMarkdown(page.text).toc.filter((t) => t.level === 2 || t.level === 3), [page.text]);
  const wide = useMedia(WIDE);
  const at = pages.indexOf(page);
  const prev = pages[at - 1];
  const next = pages[at + 1];
  return (
    <div className="mx-auto flex max-w-6xl gap-10 px-5 py-8 sm:px-8 lg:py-10">
      <div className="min-w-0 flex-1">
        <p className={cn(EYEBROW, "mb-3")}>{GROUPS.find(([g]) => g === page.group)?.[1]}</p>
        <Markdown text={page.text} front="hide" className="max-w-3xl" />
        <PageFoot page={page} />
        <nav aria-label="Next and previous" className="mt-8 grid max-w-3xl gap-3 sm:grid-cols-2">
          {prev ? <Step href={docUrl(prev.slug)} dir="prev" title={prev.slug ? prev.title : "Overview"} /> : <span />}
          {next ? <Step href={docUrl(next.slug)} dir="next" title={next.title} /> : <Step href="/docs/api" dir="next" title="API explorer" />}
        </nav>
      </div>
      {wide && toc.length > 1 ? <Toc toc={toc} /> : null}
    </div>
  );
}

function PageFoot({ page }: { page: DocPage }) {
  return (
    <p className="text-muted-foreground mt-10 flex max-w-3xl flex-wrap items-center gap-x-4 gap-y-1 border-t pt-4 text-[12.5px]">
      <span className="inline-flex items-center gap-1.5">
        <FileText className="size-3.5" />
        From <code className="font-mono">{page.source}</code> in this build
      </span>
      <a href={docMdUrl(page.slug)} className="hover:text-foreground inline-flex items-center gap-1.5 underline-offset-4 hover:underline">
        <Bot className="size-3.5" />
        This page as Markdown
      </a>
    </p>
  );
}

function Step({ href, dir, title }: { href: string; dir: "prev" | "next"; title: string }) {
  return (
    <a
      href={href}
      className={cn("hover:bg-muted/50 group flex flex-col gap-0.5 rounded-xl border px-4 py-3 transition-colors", dir === "next" && "text-right sm:col-start-2")}
    >
      <span className="text-muted-foreground text-[11.5px]">{dir === "prev" ? "Previous" : "Next"}</span>
      <span className={cn("flex items-center gap-1.5 text-[14px] font-medium", dir === "next" && "justify-end")}>
        {dir === "prev" ? <ArrowLeft className="size-3.5" /> : null}
        {title}
        {dir === "next" ? <ArrowRight className="size-3.5" /> : null}
      </span>
    </a>
  );
}

/** The page's headings, the one in view marked. */
function Toc({ toc }: { toc: TocEntry[] }) {
  const [seen, setSeen] = useState(toc[0]?.id ?? "");
  useEffect(() => {
    const els = toc.map((t) => document.getElementById(t.id)).filter((e): e is HTMLElement => !!e);
    if (!els.length) return;
    const io = new IntersectionObserver(
      (entries) => {
        const top = entries.filter((e) => e.isIntersecting).sort((a, b) => a.boundingClientRect.top - b.boundingClientRect.top)[0];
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
      <ul className="flex flex-col gap-0.5 border-l text-[12.5px]">
        {toc.map((t) => (
          <li key={t.id}>
            <a
              href={`#${t.id}`}
              onClick={(e) => {
                e.preventDefault();
                history.replaceState(null, "", `#${t.id}`);
                document.getElementById(t.id)?.scrollIntoView({ behavior: "smooth", block: "start" });
                setSeen(t.id);
              }}
              className={cn(
                "-ml-px block border-l py-1 pr-2 transition-colors",
                t.level === 3 ? "pl-6" : "pl-3",
                seen === t.id ? "border-foreground text-foreground" : "text-muted-foreground hover:text-foreground border-transparent",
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

/** /docs: what ahto is, the way in for a person, a developer and an agent, then the README's opening. */
function Overview({ api }: { api: Api }) {
  const home = pages.find((p) => p.slug === "")!;
  const guides = pages.filter((p) => p.group === "guides");
  const reference = pages.filter((p) => p.group === "reference");
  return (
    <div className="mx-auto flex max-w-5xl flex-col gap-10 px-5 py-8 sm:px-8 lg:py-12">
      <section className="flex flex-col gap-3">
        <p className={EYEBROW}>ahto docs</p>
        <h1 className="text-[28px] leading-tight font-semibold tracking-tight text-balance sm:text-[34px]">Everything this ahto can do, served by itself.</h1>
        <p className="text-muted-foreground max-w-2xl text-[15px] text-pretty">
          {home.summary} The guides and reference below come with this build, and the API explorer sends real requests to the gateway you are looking at.
        </p>
      </section>

      <section className="grid gap-3 sm:grid-cols-3">
        <Door icon={<BookOpen />} title="Guides" href={docUrl(guides[0]?.slug ?? "")} text="Install, run and use ahto, step by step." />
        <Door icon={<Braces />} title="API explorer" href="/docs/api" text={`${api.ops.length || "Every"} operation${api.ops.length === 1 ? "" : "s"}, with a form, a Send button and the same call in curl, fetch, Go and JSON-RPC.`} />
        <Door icon={<Bot />} title="For agents" href="/llms.txt" text="llms.txt, every page as Markdown, and the gateway's own page for agents." raw />
      </section>

      <section className="grid gap-8 sm:grid-cols-2">
        <PageList title="Guides" list={guides} />
        <PageList title="Reference" list={reference} />
      </section>

      <section className="flex flex-col gap-3">
        <p className={EYEBROW}>For agents</p>
        <ul className="grid gap-2 text-[13px] sm:grid-cols-2">
          <AgentLink href="/llms.txt" text="The docs' index, one line per page" />
          <AgentLink href="/llms-full.txt" text="Every docs page in one file" />
          <AgentLink href={`${API}/llms.txt`} text="The gateway's live API, for an agent" />
          <AgentLink href={`${API}/agent`} text="The same as a page with no JavaScript" />
          <AgentLink href={`${API}/openapi.json`} text="The OpenAPI document" />
          <AgentLink href={docMdUrl("")} text="This overview as Markdown" />
        </ul>
      </section>

      <section className="border-t pt-8">
        <Markdown text={home.text} front="hide" className="max-w-3xl" />
        <PageFoot page={home} />
      </section>
    </div>
  );
}

function Door({ icon, title, href, text, raw }: { icon: ReactNode; title: string; href: string; text: string; raw?: boolean }) {
  return (
    <a
      href={href}
      target={raw ? "_blank" : undefined}
      rel={raw ? "noreferrer" : undefined}
      className="bg-card hover:border-foreground/25 group flex flex-col gap-2 rounded-xl border p-4 shadow-xs transition-colors"
    >
      <span className="text-muted-foreground group-hover:text-foreground flex items-center gap-2 text-[14px] font-medium [&>svg]:size-4">
        {icon}
        <span className="text-foreground">{title}</span>
        <ArrowRight className="ml-auto size-3.5 opacity-0 transition-opacity group-hover:opacity-100" />
      </span>
      <span className="text-muted-foreground text-[13px] text-pretty">{text}</span>
    </a>
  );
}

function PageList({ title, list }: { title: string; list: DocPage[] }) {
  return (
    <div className="flex flex-col gap-2">
      <p className={EYEBROW}>{title}</p>
      <ul className="flex flex-col divide-y rounded-xl border">
        {list.map((p) => (
          <li key={p.slug}>
            <a href={docUrl(p.slug)} className="hover:bg-muted/40 flex flex-col gap-0.5 px-4 py-2.5 transition-colors">
              <span className="text-[13.5px] font-medium">{p.title}</span>
              {p.summary ? <span className="text-muted-foreground line-clamp-2 text-[12.5px]">{p.summary}</span> : null}
            </a>
          </li>
        ))}
      </ul>
    </div>
  );
}

function AgentLink({ href, text }: { href: string; text: string }) {
  return (
    <li>
      <a href={href} target="_blank" rel="noreferrer" className="hover:bg-muted/40 flex items-baseline gap-3 rounded-lg border px-3 py-2 transition-colors">
        <code className="shrink-0 font-mono text-[12px]">{href}</code>
        <span className="text-muted-foreground min-w-0 truncate text-[12.5px]">{text}</span>
      </a>
    </li>
  );
}

function Missing({ what }: { what: string }) {
  return (
    <div className="mx-auto flex max-w-xl flex-col items-center gap-3 px-6 py-20 text-center">
      <p className="text-[18px] font-semibold">Not found</p>
      <p className="text-muted-foreground text-[13.5px]">{what}</p>
      <a href="/docs" className={outlineButton}>
        <ArrowLeft /> The docs' overview
      </a>
    </div>
  );
}

/** One thing search finds: a page, a heading on a page, or an operation of the API. */
type Hit = { href: string; title: string; where: string; kind: "page" | "heading" | "op"; method?: Operation["method"] };

function useIndex(api: Api): (Hit & { text: string })[] {
  const docHits = useMemo(
    () =>
      pages.flatMap((p) => [
        { href: docUrl(p.slug), title: p.slug ? p.title : "Overview", where: p.summary, kind: "page" as const, text: `${p.title} ${p.summary}`.toLowerCase() },
        ...renderMarkdown(p.text)
          .toc.filter((t) => t.level === 2 || t.level === 3)
          .map((t) => ({ href: `${docUrl(p.slug)}#${t.id}`, title: t.title, where: p.slug ? p.title : "Overview", kind: "heading" as const, text: `${t.title} ${p.title}`.toLowerCase() })),
      ]),
    [],
  );
  const opHits = useMemo(
    () =>
      api.ops.map((o) => ({
        href: `/docs/api/${api.slugs.get(o)}`,
        title: o.short,
        where: `${o.method} ${o.path}`,
        kind: "op" as const,
        method: o.method,
        text: `${o.canonical} ${o.short} ${o.tool} ${o.path} ${o.description}`.toLowerCase(),
      })),
    [api.ops, api.slugs],
  );
  return useMemo(() => [...docHits, ...opHits], [docHits, opHits]);
}

/** Every word of the search in the text; a title that holds them ranks first. */
function find(index: (Hit & { text: string })[], q: string): Hit[] {
  const words = q.toLowerCase().split(/\s+/).filter(Boolean);
  if (!words.length) return [];
  return index
    .filter((h) => words.every((w) => h.text.includes(w)))
    .map((h) => ({ h, score: (words.every((w) => h.title.toLowerCase().includes(w)) ? 0 : 1) + (h.kind === "heading" ? 0.5 : 0) }))
    .sort((a, b) => a.score - b.score)
    .slice(0, 12)
    .map((x) => x.h);
}

function DocsSearch({ api }: { api: Api }) {
  const index = useIndex(api);
  const [q, setQ] = useState("");
  const [open, setOpen] = useState(false);
  const [sel, setSel] = useState(0);
  const input = useRef<HTMLInputElement>(null);
  const hits = useMemo(() => find(index, q), [index, q]);
  const box = useDismiss(open, () => setOpen(false));

  // "/" from anywhere on the page.
  useEffect(() => {
    const on = (e: globalThis.KeyboardEvent) => {
      const t = e.target as HTMLElement;
      if (e.key !== "/" || e.metaKey || e.ctrlKey || t.closest("input, textarea, select, [contenteditable]")) return;
      e.preventDefault();
      input.current?.focus();
    };
    addEventListener("keydown", on);
    return () => removeEventListener("keydown", on);
  }, []);

  const pick = (h: Hit) => {
    setOpen(false);
    setQ("");
    input.current?.blur();
    go(h.href);
  };
  const onKey = (e: KeyboardEvent<HTMLInputElement>) => {
    if (e.key === "ArrowDown") setSel((s) => Math.min(s + 1, hits.length - 1));
    else if (e.key === "ArrowUp") setSel((s) => Math.max(s - 1, 0));
    else if (e.key === "Enter" && hits[sel]) pick(hits[sel]);
    else if (e.key === "Escape") {
      setOpen(false);
      input.current?.blur();
    } else return;
    e.preventDefault();
  };

  return (
    <div ref={box} className="relative min-w-0 flex-1 sm:max-w-md">
      <label className="bg-muted/50 focus-within:ring-ring/50 focus-within:border-ring flex h-8 items-center gap-2 rounded-lg border px-2.5 focus-within:ring-[3px]">
        <Search className="text-muted-foreground size-3.5 shrink-0" />
        <input
          ref={input}
          value={q}
          onChange={(e) => {
            setQ(e.target.value);
            setSel(0);
            setOpen(true);
          }}
          onFocus={() => setOpen(true)}
          onKeyDown={onKey}
          placeholder="Search the docs and the API"
          aria-label="Search the docs and the API"
          role="combobox"
          aria-expanded={open && hits.length > 0}
          aria-controls="docs-search-hits"
          className="placeholder:text-muted-foreground min-w-0 flex-1 bg-transparent text-[13px] outline-none"
        />
        <KeyHint combo="/" wide />
      </label>
      {open && q.trim() ? (
        <ul id="docs-search-hits" role="listbox" className="bg-background absolute inset-x-0 top-10 z-40 max-h-[70dvh] overflow-y-auto rounded-xl border p-1 shadow-lg max-sm:fixed max-sm:inset-x-3 max-sm:top-14">
          {hits.length ? (
            hits.map((h, i) => (
              <li key={h.href} role="option" aria-selected={i === sel}>
                <a
                  href={h.href}
                  onMouseEnter={() => setSel(i)}
                  onClick={(e) => {
                    e.preventDefault();
                    pick(h);
                  }}
                  className={cn("flex items-center gap-3 rounded-lg px-3 py-2", i === sel && "bg-muted")}
                >
                  <span className="text-muted-foreground w-9 shrink-0 font-mono text-[9.5px] font-semibold">
                    {h.kind === "op" ? <span className={METHOD_TONE[h.method!]}>{h.method}</span> : h.kind === "page" ? "PAGE" : "#"}
                  </span>
                  <span className="min-w-0 flex-1">
                    <span className={cn("block truncate text-[13px] font-medium", h.kind === "op" && "font-mono text-[12.5px]")}>{h.title}</span>
                    {h.where ? <span className="text-muted-foreground block truncate text-[12px]">{h.where}</span> : null}
                  </span>
                </a>
              </li>
            ))
          ) : (
            <li className="text-muted-foreground px-3 py-6 text-center text-[13px]">Nothing in the docs or the API matches.</li>
          )}
        </ul>
      ) : null}
    </div>
  );
}
