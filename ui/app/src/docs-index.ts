// What search finds in the docs (atlas/prd/0002, the docs round of 2026-11-26): each page, each of its headings
// and each operation of the API, with its address under /docs. The global ⌘K search (views/search.tsx) loads
// this with the pages and the gateway's OpenAPI document when words are typed; the docs have no search of their
// own. Pure, so node tests load it.
import type { DocPage } from "./docs-data.ts";
import { docUrl } from "./docs-data.ts";
import { renderMarkdown } from "./markdown-render.ts";
import { operations, opSlug, type Operation, type Spec } from "./openapi.ts";
import { score } from "./search.ts";

/** One thing the docs hold: a page, a heading on a page, or an operation of the API. */
export type DocHit = {
  href: string;
  title: string;
  /** The page a heading is on, a page's first sentence, or an operation's method and path. */
  where: string;
  kind: "page" | "heading" | "op";
  method?: Operation["method"];
  /** Everything the words are looked for in, lower case. */
  text: string;
};

/** The docs' pages and headings, and the operations of `spec` when it came. */
export function docsIndex(pages: DocPage[], spec: Spec | null): DocHit[] {
  const docs = pages.flatMap((p) => {
    const page = p.slug ? p.title : "Overview";
    return [
      { href: docUrl(p.slug), title: page, where: p.summary, kind: "page" as const, text: `${p.title} ${p.summary}`.toLowerCase() },
      ...renderMarkdown(p.text)
        .toc.filter((t) => t.level === 2 || t.level === 3)
        .map((t) => ({ href: `${docUrl(p.slug)}#${t.id}`, title: t.title, where: page, kind: "heading" as const, text: `${t.title} ${p.title}`.toLowerCase() })),
    ];
  });
  const ops = spec ? operations(spec) : [];
  return [
    ...docs,
    ...ops.map((o) => ({
      href: `/docs/api/${opSlug(o, ops)}`,
      title: o.short,
      where: `${o.method} ${o.path}`,
      kind: "op" as const,
      method: o.method,
      text: `${o.canonical} ${o.short} ${o.tool} ${o.path} ${o.description}`.toLowerCase(),
    })),
  ];
}

/** The hits that hold every word of `q`, best first, with a score on search.ts's scale so the Docs group ranks
 *  among the others: by how the title matches, a page above a heading, and at least 15 when only the text
 *  holds the words. */
export function findDocs(index: DocHit[], q: string, n = 8): (DocHit & { score: number })[] {
  const words = q.toLowerCase().split(/\s+/).filter(Boolean);
  if (!words.length) return [];
  return index
    .filter((h) => words.every((w) => h.text.includes(w)))
    .map((h) => ({ ...h, score: Math.max(score(h.title, q), 15) - (h.kind === "heading" ? 5 : 0) }))
    .sort((a, b) => b.score - a.score)
    .slice(0, n);
}
