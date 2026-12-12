// What search engines and link previews read on demo.ahto.dev (atlas/rfc/0025): each page's head, the docs pages
// written out as HTML so a crawler reads them without running the app, sitemap.xml, robots.txt and a 404 page. The
// Vite plugin in vite.config.ts writes them next to index.html; test/seo.test.ts checks them. ahto.dev has the same
// head, built from its own registry (ahto-site src/seo.mjs): the product, the company and the preview image are
// described there, and these pages point to them by @id.
import { docLink, docMdUrl, docTitle, docUrl, GROUP_NAMES, GROUP_ORDER, type DocPage } from "./docs-data.ts";
import catalog from "./api-catalog.json" with { type: "json" };
import { esc } from "./html-escape.ts";
import { renderMarkdown } from "./markdown-render.ts";
import { firstLine, opSlug } from "./openapi.ts";

export const origin = "https://demo.ahto.dev";
const site = "https://ahto.dev";
/** The link preview image ahto.dev serves (1200 by 630). */
export const ogImage = {
  url: `${site}/og/ahto.png`,
  width: 1200,
  height: 630,
  alt: "ahto: every commit, queryable. Open-source code intelligence and Git history as SQL, on your own machine.",
};

/** What a page's head says. `index` false: noindex, no canonical and no structured data (the 404 page). */
export type Head = { path: string; title: string; description: string; index: boolean; kind: "home" | "doc" | "api" | "missing"; page?: DocPage };

const TAGLINE = "open-source code intelligence and Git history as SQL";

export const home: Head = {
  path: "/",
  kind: "home",
  title: "ahto live demo: code intelligence and Git history as SQL",
  description:
    "Try ahto in your browser: a live instance with its lake, a code browser, SQL over every commit, the docs and an API explorer that sends real requests.",
  index: true,
};

export const api: Head = {
  path: "/docs/api",
  kind: "api",
  title: "API explorer · ahto docs",
  description:
    "Every route of the ahto API, with a form that sends a real request and the same call as curl, fetch, Go, JSON-RPC, GraphQL, MCP and gRPC.",
  index: true,
};

export const missing: Head = {
  path: "/404.html",
  kind: "missing",
  title: "Page not found · ahto demo",
  description: "This page does not exist on the ahto demo. The app, the docs, the API explorer and ahto.dev are linked from here.",
  index: false,
};


/** `text` cut at a word to at most `max` characters, ending in "…" when cut. */
function clamp(text: string, max = 160): string {
  if (text.length <= max) return text;
  const cut = text.slice(0, max - 1);
  return `${cut.slice(0, cut.lastIndexOf(" ")).replace(/[\s,;:.]+$/, "")}…`;
}

/** A docs page's description: its first sentence (`summaryOf`) when it is 70 to 160 characters, else that sentence
 *  with what the docs are about after it, or cut at a word. */
export function docDescription(page: Pick<DocPage, "slug" | "title" | "summary">): string {
  if (!page.slug) return "How to install ahto, read Git repositories into a local lake, query every commit with SQL and give AI agents code intelligence over MCP.";
  const s = page.summary.trim();
  if (s.length >= 70) return clamp(s);
  const lead = s || `${page.title}.`;
  return clamp(`${lead} From the ahto docs: ${TAGLINE}, on your own machine.`);
}

export const docHead = (page: DocPage): Head => ({ path: docUrl(page.slug), kind: "doc", title: docTitle(page), description: docDescription(page), index: true, page });

/** Every indexable page, in sitemap order: the app, the docs overview and its pages, the API explorer. */
export const heads = (pages: DocPage[]): Head[] => [home, ...pages.map(docHead), api];


/** schema.org JSON-LD: this site, and the page as part of it, about the product ahto.dev describes. */
function graph(h: Head) {
  const url = `${origin}${h.path}`;
  const website = {
    "@type": "WebSite",
    "@id": `${origin}/#website`,
    url: `${origin}/`,
    name: "ahto demo",
    inLanguage: "en",
    about: { "@id": `${site}/#software` },
    publisher: { "@id": `${site}/#organization` },
  };
  const page = {
    "@type": h.kind === "doc" && h.page?.slug ? "TechArticle" : "WebPage",
    "@id": `${url}#webpage`,
    url,
    name: h.title,
    ...(h.kind === "doc" && h.page?.slug ? { headline: h.page.title } : {}),
    description: h.description,
    inLanguage: "en",
    isPartOf: { "@id": `${origin}/#website` },
    about: { "@id": `${site}/#software` },
    publisher: { "@id": `${site}/#organization` },
    primaryImageOfPage: { "@type": "ImageObject", url: ogImage.url, width: ogImage.width, height: ogImage.height },
  };
  const nodes: object[] = [website, page];
  if (h.path.startsWith("/docs/")) {
    const crumbs = [
      ["ahto docs", `${origin}/docs`],
      [h.kind === "api" ? "API explorer" : (h.page?.title ?? h.title), url],
    ];
    nodes.push({
      "@type": "BreadcrumbList",
      itemListElement: crumbs.map(([name, item], i) => ({ "@type": "ListItem", position: i + 1, name, item })),
    });
  }
  return { "@context": "https://schema.org", "@graph": nodes };
}

export const SEO_START = "<!-- seo:start -->";
export const SEO_END = "<!-- seo:end -->";

/** The head tags of `h`, between the markers the build swaps per page. */
export function headHtml(h: Head): string {
  const url = `${origin}${h.path}`;
  const title = esc(h.title);
  const description = esc(h.description);
  // A data block, never run; "<" escaped so no string in it can close the element.
  const ld = JSON.stringify(graph(h)).replaceAll("<", "\\u003c");
  return [
    SEO_START,
    `<title>${title}</title>`,
    `<meta name="description" content="${description}" />`,
    // The 404 page answers on every unknown path: a canonical would point them all at one address.
    h.index ? `<link rel="canonical" href="${url}" />` : "",
    `<meta name="robots" content="${h.index ? "max-image-preview:large" : "noindex"}" />`,
    `<link rel="icon" href="/favicon.ico" sizes="32x32" />`,
    `<link rel="icon" type="image/svg+xml" href="/favicon.svg" />`,
    `<link rel="apple-touch-icon" href="/apple-touch-icon.png" />`,
    `<meta property="og:type" content="${h.kind === "doc" && h.page?.slug ? "article" : "website"}" />`,
    `<meta property="og:site_name" content="ahto" />`,
    `<meta property="og:locale" content="en_US" />`,
    `<meta property="og:url" content="${url}" />`,
    `<meta property="og:title" content="${title}" />`,
    `<meta property="og:description" content="${description}" />`,
    `<meta property="og:image" content="${ogImage.url}" />`,
    `<meta property="og:image:type" content="image/png" />`,
    `<meta property="og:image:width" content="${ogImage.width}" />`,
    `<meta property="og:image:height" content="${ogImage.height}" />`,
    `<meta property="og:image:alt" content="${esc(ogImage.alt)}" />`,
    `<meta name="twitter:card" content="summary_large_image" />`,
    `<meta name="twitter:title" content="${title}" />`,
    `<meta name="twitter:description" content="${description}" />`,
    `<meta name="twitter:image" content="${ogImage.url}" />`,
    h.index ? `<script type="application/ld+json">${ld}</script>` : "",
    SEO_END,
  ]
    .filter(Boolean)
    .join("\n    ");
}

/** `html` (the built index.html) with its head tags those of `h`. */
export function withHead(html: string, h: Head): string {
  const a = html.indexOf(SEO_START);
  const b = html.indexOf(SEO_END);
  if (a < 0 || b < a) throw new Error("index.html: no <!-- seo:start --> … <!-- seo:end --> block");
  return html.slice(0, a) + headHtml(h) + html.slice(b + SEO_END.length);
}

/** `html` with `body` inside its `#root`, in place of the app's shell bar (index.html), which holds no <div>. The
 *  app draws over it when it starts (main.tsx). */
export function withBody(html: string, body: string): string {
  const root = /<div id="root">(?:(?!<\/?div)[\s\S])*<\/div>/;
  if (!root.test(html)) throw new Error('index.html: no <div id="root">');
  return html.replace(root, () => `<div id="root">${body}</div>`);
}

// ── The page a crawler reads ────────────────────────────────────────────────
// The docs draw in the browser (views/docs.tsx), so without this every address answered the same empty shell. Each
// docs page is written out as plain HTML: the top links, every page by group, the page's text through the same
// renderer as the app (markdown-render.ts), and the pages before and after. Styled with the app's own classes, so
// the moment before the app starts reads as the page it becomes.

const link = (href: string, text: string, cls = "hover:text-foreground underline-offset-4 hover:underline") => `<a href="${esc(href)}" class="${cls}">${esc(text)}</a>`;

function topBar(): string {
  return `<header class="flex h-12 items-center gap-5 border-b px-5 text-[14px] sm:px-8">${link("/", "ahto", "font-semibold")}<nav aria-label="Site" class="text-muted-foreground flex gap-4">${link("/docs", "Docs")}${link("/docs/api", "API")}${link(site, "ahto.dev")}</nav></header>`;
}

function sideNav(pages: DocPage[], here: string): string {
  const groups = GROUP_ORDER
    .map((g) => {
      const items = pages
        .filter((p) => p.group === g)
        .map((p) => {
          const href = docUrl(p.slug);
          const cur = href === here ? ' aria-current="page"' : "";
          return `<li><a href="${href}"${cur} class="hover:text-foreground">${esc(p.slug ? p.title : "Overview")}</a></li>`;
        })
        .join("");
      return items ? `<p class="mt-5 mb-1.5 text-[12px] font-medium tracking-wide uppercase">${GROUP_NAMES[g]}</p><ul class="space-y-1">${items}</ul>` : "";
    })
    .join("");
  const apiCur = here === api.path ? ' aria-current="page"' : "";
  return `<nav aria-label="Docs" class="text-muted-foreground hidden w-56 shrink-0 text-[14px] lg:block">${groups}<p class="mt-5"><a href="/docs/api"${apiCur} class="hover:text-foreground">API explorer</a></p></nav>`;
}

function steps(pages: DocPage[], page: DocPage): string {
  const at = pages.indexOf(page);
  const prev = pages[at - 1];
  const next = pages[at + 1];
  const prevA = prev ? `<a href="${docUrl(prev.slug)}" rel="prev" class="rounded-lg border p-4">← ${esc(prev.slug ? prev.title : "Overview")}</a>` : "<span></span>";
  const nextA = next ? `<a href="${docUrl(next.slug)}" rel="next" class="rounded-lg border p-4 text-right">${esc(next.title)} →</a>` : `<a href="/docs/api" rel="next" class="rounded-lg border p-4 text-right">API explorer →</a>`;
  return `<nav aria-label="Next and previous" class="mt-8 grid max-w-3xl gap-3 sm:grid-cols-2">${prevA}${nextA}</nav>`;
}

function frame(pages: DocPage[], here: string, main: string): string {
  return `${topBar()}<div class="bg-background mx-auto flex max-w-6xl gap-10 px-5 py-8 sm:px-8 lg:py-10">${sideNav(pages, here)}<main class="min-w-0 flex-1">${main}</main></div>`;
}

/** The body of a docs page, for `#root`. */
export function docBody(pages: DocPage[], page: DocPage): string {
  const { html, undrawn } = renderMarkdown(page.text, docLink);
  // A diagram that cannot be drawn must not ship as source text: fail the build (src/diagram.ts).
  if (undrawn.length) throw new Error(`docs ${page.source}: a Mermaid diagram is not drawn: ${undrawn.join("; ")}`);
  const foot = `<p class="text-muted-foreground mt-10 max-w-3xl border-t pt-4 text-[13.5px]">From <code class="font-mono">${esc(page.source)}</code> · ${link(docMdUrl(page.slug), "This page as Markdown")}</p>`;
  return frame(pages, docUrl(page.slug), `<article class="md-docs max-w-3xl min-w-0"><div class="md-prose">${html}</div></article>${foot}${steps(pages, page)}`);
}

/** The API explorer's methods as plain HTML, every service with each method's verb, route and summary: what the app
 *  draws from the live OpenAPI document, written out from the same methods (src/protocol/apicatalog.go, rewritten
 *  by `mise run proto`) so a crawler and a reader without JavaScript see them. */
export function apiMethods(): string {
  const tags = [...new Set(catalog.map((o) => o.tag))];
  return tags
    .map((t) => {
      const list = catalog.filter((o) => o.tag === t);
      const items = list
        .map((o) => {
          const summary = firstLine(o.description);
          return `<li class="py-1.5"><a href="/docs/api/${opSlug(o, catalog)}" class="font-medium underline-offset-4 hover:underline">${esc(o.name)}</a> <code class="text-muted-foreground font-mono text-[13px]">${o.method} /api${esc(o.path)}</code>${o.stream ? " <em>stream</em>" : ""}${summary ? `<br><span class="text-muted-foreground">${esc(summary)}</span>` : ""}</li>`;
        })
        .join("");
      return `<section id="tag-${t}" class="mt-8"><h2 class="font-mono text-[17px] font-semibold">${esc(t)} <span class="text-muted-foreground text-[13px]">${list.length} methods</span></h2><ul class="mt-2 divide-y">${items}</ul></section>`;
    })
    .join("");
}

/** The body of the API explorer, for `#root`: what it is, where the document is and every method. The app draws the
 *  same list from the live OpenAPI document. */
export function apiBody(pages: DocPage[]): string {
  const text = [
    "# API explorer",
    "",
    `Every method of the ahto API: ${catalog.length} in ${new Set(catalog.map((o) => o.tag)).size} services, each with its fields, a form that sends a real request to this instance, the answer as it comes, and the same call as curl, fetch and Go over REST, and over JSON-RPC, GraphQL, WebSocket, MQTT, MCP and gRPC. A gateway runs the ones its mode allows and documents the rest.`,
    "",
    "- The OpenAPI document: [/api/openapi.json](/api/openapi.json)",
    "- For agents: [/llms.txt](/llms.txt) lists every docs page as Markdown, [/llms-full.txt](/llms-full.txt) holds them all.",
    "",
  ].join("\n");
  return frame(pages, api.path, `<article class="md-docs max-w-3xl min-w-0"><div class="md-prose">${renderMarkdown(text, docLink).html}</div>${apiMethods()}</article>`);
}

/** The 404 page's body: no app, only links on. */
export function missingBody(): string {
  return `${topBar()}<main class="bg-background mx-auto max-w-3xl px-5 py-16 sm:px-8"><h1 class="text-2xl font-semibold">This page is not here.</h1><p class="text-muted-foreground mt-3">The address may be old, or mistyped. These are here:</p><ul class="mt-6 space-y-2">${[
    ["/", "The live demo"],
    ["/docs", "The docs"],
    ["/docs/api", "The API explorer"],
    [site, "ahto.dev"],
  ]
    .map(([href, text]) => `<li>${link(href, text, "underline underline-offset-4")}</li>`)
    .join("")}</ul></main>`;
}

/** The built index.html without the app: no module script, no preloads. The 404 page has nothing to start. */
export function withoutApp(html: string): string {
  return html.replace(/\s*<script type="module"[^>]*><\/script>/g, "").replace(/\s*<link rel="modulepreload"[^>]*>/g, "");
}

// ── Files for crawlers ──────────────────────────────────────────────────────

export function sitemap(pages: DocPage[]): string {
  const urls = heads(pages)
    .map((h) => `  <url><loc>${origin}${h.path}</loc></url>`)
    .join("\n");
  return `<?xml version="1.0" encoding="UTF-8"?>\n<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">\n${urls}\n</urlset>\n`;
}

/** Everything may be read, the API too: agents are meant to (llms.txt, /api/agent). */
export const robots = () => `User-agent: *\nAllow: /\n\nSitemap: ${origin}/sitemap.xml\n`;

/** Every file the build writes for search, by its name in dist: the docs pages as `docs.html` and `docs/<slug>.html`
 *  (Caddy serves /docs/<slug> from them, scripts/demo-server.sh), the API explorer, the 404 page, sitemap and robots. */
export function seoFiles(index: string, pages: DocPage[]): Map<string, string> {
  const out = new Map<string, string>();
  for (const page of pages) out.set(page.slug ? `docs/${page.slug}.html` : "docs.html", withBody(withHead(index, docHead(page)), docBody(pages, page)));
  out.set("docs/api.html", withBody(withHead(index, api), apiBody(pages)));
  out.set("404.html", withBody(withHead(withoutApp(index), missing), missingBody()));
  out.set("sitemap.xml", sitemap(pages));
  out.set("robots.txt", robots());
  return out;
}
