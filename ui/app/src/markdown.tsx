// For the ahto code browser, added 2026-11-23: the renderer and
// Markdown only; there is no table of contents or editor. A Mermaid sequence diagram is drawn (diagram.ts).
// Markdown as the code browser shows it. `Markdown` renders a file in InOrbit's prose style, its front matter as facts.
//
// The renderer has no Decisions parts (mentions, redactions). The text may come from a repository, so nothing in it
// may run or load anything:
//
// - raw HTML is kept only as GitHub's safe subset (markdown-render.ts `Raw`): layout and text tags (div, p
//   align=center, details/summary, sup, kbd, tables …) with a few checked attributes; script, style, iframe,
//   forms, svg and the like are dropped with what they hold; event handlers, style and class never pass; an id
//   is prefixed `user-content-`; any other tag (`Vec<T>`) is text; an HTML comment is dropped;
// - an image, in Markdown or `<img>`, renders as its description; one that is a file of the repository (`at`)
//   is then drawn from the gateway's own /raw (the lake, never a third party); an outside http(s) one is drawn
//   only when its "Show image from <host>" is pressed, with no referrer; a badge reads as its link;
// - a link survives for http(s) (`//host` is read as https) or an anchor in the page (#id); a relative link
//   (`hello/`, `../go.mod`) opens that file or folder in the code browser when the file says where it sits
//   (`at`), and is its text otherwise; any other scheme is its text;
// - every heading gets a unique anchor;
// - a fence is coloured in its named language, or in the one `guessLang` reads from the code when it has none;
//   a Mermaid sequence diagram is drawn as inline SVG (its text escaped), any other Mermaid fence is shown as code.

import { useEffect, useMemo, useRef, useState, type MouseEvent } from "react";
import { cn } from "./cn.ts";
import { languageReady, loadLanguage } from "./code-highlight.ts";
import { renderMarkdown, type LinkTo } from "./markdown-render.ts";
import { repoLinkOf, repoPathOf } from "./code-route.ts";
import { rawSource } from "./raw-file.tsx";
import { commitOf, getFile } from "./source.ts";

export { renderMarkdown, type Rendered, type TocEntry } from "./markdown-render.ts";
import "./markdown.css";

// ── Markdown ────────────────────────────────────────────────────────────────

/** A front matter value: `[a, b]` is a row of chips, `[]` is "none", anything else is itself. */
function FrontValue({ v }: { v: string }) {
  const list = /^\[(.*)\]$/.exec(v.trim());
  if (!list) return <span className="text-foreground">{v || <span className="text-muted-foreground">none</span>}</span>;
  const items = list[1].match(/"(?:[^"\\]|\\.)*"|[^,\s][^,]*/g)?.map((x) => x.trim().replace(/^"(.*)"$/, "$1")) ?? [];
  if (!items.length) return <span className="text-muted-foreground">none</span>;
  return (
    <span className="flex flex-wrap gap-1">
      {items.map((x, i) => (
        <span key={i} className="bg-muted rounded px-1.5 py-px text-[11.5px] whitespace-normal">
          {x}
        </span>
      ))}
    </span>
  );
}

/** Front matter as facts (parts.tsx `Facts`, with wrapping values and chips), never raw YAML. */
function FrontMatter({ rows }: { rows: [string, string][] }) {
  return (
    <div className="bg-muted/30 mb-6 rounded-lg border px-3.5 py-3">
      <div className="text-muted-foreground mb-2 font-mono text-[10.5px] tracking-[0.14em] uppercase">Front matter</div>
      <dl className="grid grid-cols-[minmax(7rem,auto)_1fr] gap-x-4 gap-y-1.5 text-[12.5px]">
        {rows.map(([k, v]) => (
          <div key={k} className="contents">
            <dt className="text-muted-foreground font-mono text-[11.5px] leading-5">{k}</dt>
            <dd className="min-w-0 font-mono text-[12px] leading-5 break-words">
              <FrontValue v={v} />
            </dd>
          </div>
        ))}
      </dl>
    </div>
  );
}

/** The outside images a "Show image" was pressed for, for the page's life: drawn again on a redraw. */
const shown = new Set<string>();

/** `el`, an image placeholder (markdown-render.ts `imageHtml`), replaced by the image at `src`. If it fails to
 *  load, the placeholder comes back. */
function draw(el: HTMLElement, src: string, outside: boolean) {
  const img = document.createElement("img");
  img.className = "md-img";
  img.alt = el.dataset.alt ?? "";
  img.loading = "lazy";
  img.decoding = "async";
  if (outside) img.referrerPolicy = "no-referrer";
  if (el.dataset.w) img.width = Number(el.dataset.w);
  if (el.dataset.h) img.height = Number(el.dataset.h);
  img.onerror = () => img.replaceWith(el);
  img.src = src;
  el.replaceWith(img);
}

/** Draws the images a render left as placeholders in `box`: each file of `repo` from /raw at `ref`, and each
 *  outside one already shown on this page. Runs again whenever the HTML is set anew. */
function useImages(box: { current: HTMLElement | null }, html: string, repo?: string, ref?: string) {
  useEffect(() => {
    const root = box.current;
    if (!root) return;
    let live = true;
    const drops: (() => void)[] = [];
    for (const el of root.querySelectorAll<HTMLElement>("[data-repo-image]")) {
      if (!repo || !ref) break;
      const path = el.dataset.repoImage!;
      void commitOf(repo, ref)
        .then((c) => getFile(repo, c, path))
        .then((f) => (f.rawUrl ? rawSource(f.rawUrl) : null))
        .then((s) => {
          if (!s) return;
          if (!live || !el.isConnected) return s.drop();
          drops.push(s.drop);
          draw(el, s.src, false);
        })
        .catch(() => undefined);
    }
    for (const el of root.querySelectorAll<HTMLElement>("[data-outside-image]")) if (shown.has(el.dataset.outsideImage!)) draw(el, el.dataset.outsideImage!, true);
    return () => {
      live = false;
      drops.forEach((d) => d());
    };
  }, [box, html, repo, ref]);
}

/** Copy buttons on code, "Show image" on an outside image, and #anchors that scroll inside the article (ahto's
 *  routes live in the hash). */
function onArticleClick(e: MouseEvent<HTMLElement>) {
  const t = e.target as HTMLElement;
  const show = t.closest<HTMLButtonElement>("button[data-show-image]");
  if (show) {
    // The button may sit in a link (`<a><img></a>`): it shows the image and does not follow the link.
    e.preventDefault();
    e.stopPropagation();
    const el = show.closest<HTMLElement>("[data-outside-image]");
    if (el) {
      shown.add(el.dataset.outsideImage!);
      draw(el, el.dataset.outsideImage!, true);
    }
    return;
  }
  const copy = t.closest<HTMLButtonElement>("button[data-copy]");
  if (copy) {
    const code = copy.closest(".md-code")?.querySelector("pre")?.textContent ?? "";
    void navigator.clipboard?.writeText(code).catch(() => undefined);
    copy.textContent = "Copied";
    window.setTimeout(() => (copy.textContent = "Copy"), 1500);
    return;
  }
  // "#name" is a heading in this file; "#/page" is a route of the app and goes through as a link.
  const a = t.closest<HTMLAnchorElement>("a[href^='#']:not([href^='#/'])");
  if (a) {
    e.preventDefault();
    const id = decodeURIComponent(a.getAttribute("href")!.slice(1));
    // An id written in the file's own HTML is prefixed (markdown-render.ts `Raw`), as on GitHub.
    const box = e.currentTarget;
    (box.querySelector(`[id="${CSS.escape(id)}"]`) ?? box.querySelector(`[id="user-content-${CSS.escape(id)}"]`))?.scrollIntoView({ behavior: "smooth", block: "start" });
  }
}

/** A file's place in a repository, so its relative links open in the code browser at the same ref. */
export type MarkdownAt = { repo: string; ref: string; path: string };

/**
 * A Markdown file in InOrbit's prose style. `front` "hide" drops the front matter block. `line` (a `#L` of the
 * file, as the Outline links) scrolls to the heading that starts the section holding that line. `breaks` keeps each
 * line break, for text written on GitHub (a security advisory). `link` says where a relative link leads when the
 * text is not a file of a repository (`at`): the docs pass `docLink`.
 */
export function Markdown({ text, front = "facts", className, at, line, breaks, link }: { text: string; front?: "facts" | "hide"; className?: string; at?: MarkdownAt; line?: number; breaks?: boolean; link?: LinkTo }) {
  // Code draws plain first; each language its blocks use (a fence, an indented block, a `<pre>`) loads and
  // redraws the file coloured. `loaded` is a dependency only to redraw once one is in.
  const [loaded, setLoaded] = useState(0);
  const { repo, ref, path } = at ?? {};
  const r = useMemo(
    () =>
      renderMarkdown(text, repo && ref ? repoLinkOf(repo, ref, path ?? "") : link, {
        breaks,
        images: repo && ref ? (src) => repoPathOf(path ?? "", src)?.path || null : undefined,
      }),
    [text, loaded, repo, ref, path, breaks, link],
  );
  const want = r.langs.filter((l) => !languageReady(l)).join(",");
  useEffect(() => {
    let live = true;
    for (const l of want ? (want.split(",") as typeof r.langs) : []) void loadLanguage(l).then(() => live && setLoaded((n) => n + 1));
    return () => {
      live = false;
    };
  }, [want]);
  const box = useRef<HTMLDivElement>(null);
  useImages(box, r.html, repo, ref);
  const target = line ? r.toc.filter((t) => t.line <= line).pop()?.id : undefined;
  useEffect(() => {
    if (target) box.current?.querySelector(`[id="${CSS.escape(target)}"]`)?.scrollIntoView({ block: "start" });
  }, [target, line]);
  return (
    <article onClick={onArticleClick} className={cn("min-w-0", className)}>
      {front === "facts" && r.front.length ? <FrontMatter rows={r.front} /> : null}
      {/* ahto-scan: reviewed markdown-render.ts sanitises repository text by allowlist; see study 0062 */}
      <div ref={box} className="md-prose" dangerouslySetInnerHTML={{ __html: r.html }} />
    </article>
  );
}
