// Copied from eye (ui/app/src/markdown.tsx, 2026-11-23) for the ahto code browser: the renderer and
// Markdown only; Mermaid, the table of contents and the editor are left out.
// Markdown as eye shows it. `Markdown` renders a file in InOrbit's prose style, its front matter as facts.
//
// The renderer is iohr-mac src/lib/lab-markdown.ts (itself core's console LabMarkdown) ported on 2026-11-11
// without the Decisions parts (mentions, redactions). The text may come from a repository, so nothing in it
// may run or load anything:
//
// - raw HTML is shown as text and an HTML comment is dropped, never parsed;
// - an image is its description and is never fetched;
// - a link survives only for http(s) or an anchor in the page (#id); any other scheme, a relative link
//   included, is its text;
// - every heading gets a unique anchor;
// - a fence is coloured in its named language, or in the one `guessLang` reads from the code when it has none;
//   a Mermaid fence is shown as code.

import { useEffect, useMemo, useState, type MouseEvent } from "react";
import { cn } from "@inorbithr/ui/frame/cn";
import { codeLines, fenceLang, fenceLangs, languageReady, loadLanguage, pieceCss, type Lang } from "./code-highlight.ts";
import "./markdown.css";

export type TocEntry = { level: number; id: string; title: string };
export type Rendered = { html: string; toc: TocEntry[]; front: [string, string][] };

// ── Renderer ────────────────────────────────────────────────────────────────

const esc = (s: string) => s.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;").replace(/'/g, "&#39;");
const unesc = (s: string) => s.replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&quot;/g, '"').replace(/&#39;/g, "'").replace(/&amp;/g, "&");
const slugify = (text: string) => text.toLowerCase().replace(/[`[\]]/g, "").replace(/[^a-z0-9\s-]/g, "").trim().replace(/\s+/g, "-");

const FRONT = /^---\n([\s\S]*?)\n---[ \t]*(?:\n|$)/;

/** A file's front matter as key and value pairs (one level of `key: value`; a `- item` line joins the key above). */
function frontOf(text: string): { front: [string, string][]; body: string } {
  const t = text.replace(/\r\n?/g, "\n");
  const m = FRONT.exec(t);
  if (!m) return { front: [], body: t };
  const front: [string, string][] = [];
  for (const line of m[1].split("\n")) {
    const kv = /^([A-Za-z0-9_.-]+):\s*(.*)$/.exec(line);
    if (kv) front.push([kv[1], kv[2].replace(/^(["'])(.*)\1$/, "$2")]);
    else if (/^\s+-\s+/.test(line) && front.length) {
      const last = front[front.length - 1];
      last[1] = last[1] ? `${last[1].replace(/^\[|\]$/g, "")}, ${line.replace(/^\s+-\s+/, "")}` : line.replace(/^\s+-\s+/, "");
    }
  }
  return { front, body: t.slice(m[0].length) };
}

type Ctx = { toc: TocEntry[]; seen: Map<string, number> };

const INLINE = new RegExp(
  [
    "(`+)([\\s\\S]*?[^`])\\1(?!`)", // 1,2 code
    "!\\[([^\\]]*)\\]\\([^)]*\\)", // 3 image
    '\\[([^\\]]+)\\]\\(\\s*([^)\\s]+)(?:\\s+"([^"]*)")?\\s*\\)', // 4 text, 5 href, 6 title
    "\\*\\*([\\s\\S]+?)\\*\\*", // 7
    "__([\\s\\S]+?)__", // 8
    "~~([\\s\\S]+?)~~", // 9
    "\\*([^*\\s][^*]*?)\\*", // 10
    "\\b_([^_\\s][^_]*?)_\\b", // 11
    "<(kbd)>([^<]{1,24})</kbd>", // 12, 13: a key, the one tag kept (as text, re-escaped)
    "(https?:\\/\\/[^\\s<>()\"']+[^\\s<>()\"'.,;:!?])", // 14 a bare link
    "\\\\([\\\\`*_\\[\\]#>~|!-])", // 15 a backslash escape: the character as written
  ].join("|"),
  "g",
);

const external = (href: string, inner: string, title = "") => `<a href="${esc(href)}"${title} target="_blank" data-external="1" rel="noopener noreferrer nofollow">${inner}</a>`;

function inline(s: string, inLink = false): string {
  let out = "";
  let last = 0;
  // A regex per call: the recursion below would reset a shared one's position.
  const re = new RegExp(INLINE.source, "g");
  // A badge, [![alt](image)](href), reads as a link named by the image's description (images are never fetched).
  s = s.replace(/\[!\[([^\]]*)\]\([^)]*\)\]\(/g, (_, alt: string) => `[${alt || "image"}](`);
  for (let m = re.exec(s); m; m = re.exec(s)) {
    out += esc(s.slice(last, m.index));
    last = m.index + m[0].length;
    if (m[1]) out += `<code>${esc(m[2].replace(/^ (.*) $/, "$1"))}</code>`;
    else if (m[3] !== undefined) out += `<span class="md-image">${esc(m[3] ? `[image: ${m[3]}]` : "[image]")}</span>`;
    else if (m[4] !== undefined) {
      const inner = inline(m[4], true);
      const t = m[6] ? ` title="${esc(m[6])}"` : "";
      if (/^#(\/[A-Za-z0-9\-_.\/]*(\?[A-Za-z0-9\-_.=&]*)?|[A-Za-z0-9\-_.]*)$/.test(m[5])) out += `<a href="${esc(m[5])}"${t}>${inner}</a>`;
      else if (/^https?:\/\//i.test(m[5])) out += external(m[5], inner, t);
      else out += inner;
    } else if (m[7] !== undefined || m[8] !== undefined) out += `<strong>${inline(m[7] ?? m[8], inLink)}</strong>`;
    else if (m[9] !== undefined) out += `<del>${inline(m[9], inLink)}</del>`;
    else if (m[10] !== undefined || m[11] !== undefined) out += `<em>${inline(m[10] ?? m[11], inLink)}</em>`;
    else if (m[12] !== undefined) out += `<kbd>${esc(m[13])}</kbd>`;
    else if (m[15] !== undefined) out += esc(m[15]);
    else out += inLink ? esc(m[14]) : external(m[14], esc(m[14]));
  }
  return out + esc(s.slice(last));
}

const FENCE = /^ {0,3}(`{3,}|~{3,})\s*(.*)$/;
const HEADING = /^ {0,3}(#{1,6})\s+(.*?)(?:\s+#+)?\s*$/;
const RULE = /^ {0,3}([-*_])(?:\s*\1){2,}\s*$/;
const ITEM = /^(\s*)([-*+]|\d+[.)])\s+(.*)$/;
const TABLE_SEP = /^\s*\|?\s*:?-{2,}:?\s*(\|\s*:?-{2,}:?\s*)*\|?\s*$/;
const COMMENT = /^\s*<!--[\s\S]*?-->\s*$/;
const CALLOUT = /^\s*(?:\[!(note|tip|important|warning|caution)\]|\*\*(note|tip|important|warning)\*\*:?|(note|tip|important|warning):)\s*/i;

const cells = (line: string) =>
  line
    .trim()
    .replace(/^\|/, "")
    .replace(/\|$/, "")
    .split(/(?<!\\)\|/)
    .map((x) => x.trim().replace(/\\\|/g, "|"));

const startsBlock = (l: string) => FENCE.test(l) || HEADING.test(l) || RULE.test(l) || /^\s*>/.test(l) || ITEM.test(l) || COMMENT.test(l);

/** A paragraph line; "Source: url" under a role line is a quiet mono note. */
const paraLine = (l: string) => (/^Sources?:\s/.test(l) ? `<span class="md-source">${inline(l)}</span>` : inline(l));

function blocks(lines: string[], c: Ctx): string[] {
  const out: string[] = [];
  let i = 0;
  while (i < lines.length) {
    const line = lines[i];
    if (!line.trim()) {
      i++;
      continue;
    }
    const f = FENCE.exec(line);
    if (f) {
      const body: string[] = [];
      i++;
      while (i < lines.length && !new RegExp(`^ {0,3}${f[1][0]}{${f[1].length},}\\s*$`).test(lines[i])) body.push(lines[i++]);
      i++;
      const info = f[2].trim().split(/\s+/)[0] ?? "", text = body.join("\n");
      out.push(fence(info, text));
      continue;
    }
    const h = HEADING.exec(line);
    if (h) {
      const depth = h[1].length;
      const inner = inline(h[2]);
      const title = unesc(inner.replace(/<[^>]+>/g, "")).trim();
      let id = slugify(title) || "section";
      const n = c.seen.get(id) ?? 0;
      c.seen.set(id, n + 1);
      if (n) id = `${id}-${n}`;
      if (depth <= 4) c.toc.push({ level: depth, id, title });
      out.push(`<h${depth} id="${esc(id)}"><a class="md-anchor" href="#${esc(id)}" aria-hidden="true" tabindex="-1">#</a>${inner}</h${depth}>`);
      i++;
      continue;
    }
    if (COMMENT.test(line)) {
      i++;
      continue;
    }
    if (/^\s*<!--/.test(line)) {
      while (i < lines.length && !/-->/.test(lines[i])) i++;
      i++;
      continue;
    }
    if (RULE.test(line)) {
      out.push("<hr>");
      i++;
      continue;
    }
    if (/^\s*>/.test(line)) {
      const q: string[] = [];
      while (i < lines.length && /^\s*>/.test(lines[i])) q.push(lines[i++].replace(/^\s*> ?/, ""));
      const k = CALLOUT.exec(q[0]);
      if (k) {
        const kind = (k[1] ?? k[2] ?? k[3]).toLowerCase();
        q[0] = q[0].slice(k[0].length);
        if (!q[0].trim()) q.shift();
        const tone = kind === "warning" || kind === "caution" ? "warning" : "note";
        out.push(`<div class="md-callout" role="note" data-kind="${tone}"><span class="md-callout-head">${esc(kind)}</span>${blocks(q, c).join("")}</div>`);
      } else out.push(`<blockquote>${blocks(q, c).join("")}</blockquote>`);
      continue;
    }
    if (line.includes("|") && i + 1 < lines.length && TABLE_SEP.test(lines[i + 1]) && lines[i + 1].includes("-")) {
      const head = cells(line);
      i += 2;
      const rows: string[][] = [];
      while (i < lines.length && lines[i].trim() && lines[i].includes("|")) rows.push(cells(lines[i++]));
      out.push(
        `<div class="md-table"><table><thead><tr>${head.map((x) => `<th>${inline(x)}</th>`).join("")}</tr></thead><tbody>${rows
          .map((r) => `<tr>${head.map((_, k) => `<td>${inline(r[k] ?? "")}</td>`).join("")}</tr>`)
          .join("")}</tbody></table></div>`,
      );
      continue;
    }
    if (ITEM.test(line)) {
      const [html, next] = list(lines, i, c);
      out.push(html);
      i = next;
      continue;
    }
    const para: string[] = [];
    // A table header row may interrupt a paragraph (GFM).
    while (i < lines.length && lines[i].trim() && !startsBlock(lines[i]) && !(para.length > 0 && lines[i].includes("|") && i + 1 < lines.length && TABLE_SEP.test(lines[i + 1]))) para.push(lines[i++]);
    if (!para.length) para.push(lines[i++]);
    out.push(`<p>${para.map((l) => paraLine(l.trim())).join("\n")}</p>`);
  }
  return out;
}

function list(lines: string[], from: number, c: Ctx): [string, number] {
  const first = ITEM.exec(lines[from])!;
  const base = first[1].length;
  const ordered = /\d/.test(first[2]);
  const items: string[] = [];
  let i = from;
  while (i < lines.length) {
    const m = ITEM.exec(lines[i]);
    if (!m || m[1].length !== base) break;
    const body: string[] = [m[3]];
    i++;
    while (i < lines.length) {
      const l = lines[i];
      if (!l.trim()) {
        // A blank line stays in the item only when an indented line follows.
        if (i + 1 < lines.length && /^\s+\S/.test(lines[i + 1]) && lines[i + 1].search(/\S/) > base) {
          body.push("");
          i++;
          continue;
        }
        break;
      }
      const ind = l.search(/\S/);
      if (ind <= base) break;
      body.push(l.slice(Math.min(ind, base + 2)));
      i++;
    }
    const task = /^\[( |x|X)\]\s+/.exec(body[0]);
    if (task) body[0] = body[0].slice(task[0].length);
    const inner = blocks(body, c).join("").replace(/^<p>([\s\S]*?)<\/p>/, "$1");
    items.push(`<li>${task ? `<input type="checkbox" disabled${task[1] === " " ? "" : " checked"}> ` : ""}${inner}</li>`);
  }
  const tag = ordered ? "ol" : "ul";
  const start = ordered ? parseInt(first[2], 10) : 1;
  return [`<${tag}${start !== 1 ? ` start="${start}"` : ""}>${items.join("")}</${tag}>`, i];
}

/** A fenced block, coloured in its language once that has loaded (code-highlight.ts; `Markdown` loads them). */
const coloured = (lang: Lang | null, text: string) =>
  codeLines(text, lang)
    .map((line) => line.map((p) => (p.rule ? `<span style="${pieceCss(p)}">${esc(p.s)}</span>` : esc(p.s))).join(""))
    .join("\n");
const codeBlock = (label: string, cls: string, body: string, extra = "") =>
  `<div class="md-code"><div class="md-code-head"><span>${esc(label)}</span>${extra}<button type="button" data-copy="1" aria-label="Copy code">Copy</button></div><pre><code${cls ? ` class="language-${esc(cls)}"` : ""}>${body}</code></pre></div>`;
/** A fence: code in its named or guessed language (a Mermaid fence too, as code). */
const fence = (info: string, text: string) => {
  const lang = fenceLang(info, text);
  return codeBlock(info || lang || "text", info || lang || "", coloured(lang, text));
};

/** A Markdown file as safe HTML, its contents and its front matter. See the module comment for the rules. */
export function renderMarkdown(text: string): Rendered {
  const { front, body } = frontOf(text);
  const c: Ctx = { toc: [], seen: new Map() };
  return { html: blocks(body.split("\n"), c).join("\n"), toc: c.toc, front };
}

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

/** Copy buttons on code, and #anchors that scroll inside the article (ahto's routes live in the hash). */
function onArticleClick(e: MouseEvent<HTMLElement>) {
  const t = e.target as HTMLElement;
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
    e.currentTarget.querySelector(`[id="${CSS.escape(id)}"]`)?.scrollIntoView({ behavior: "smooth", block: "start" });
  }
}

/** A Markdown file in InOrbit's prose style. `front` "hide" drops the front matter block. */
export function Markdown({ text, front = "facts", className }: { text: string; front?: "facts" | "hide"; className?: string }) {
  // Fences draw plain first; each language that loads redraws the file coloured.
  const langs = useMemo(() => fenceLangs(text), [text]);
  const [loaded, setLoaded] = useState(0);
  useEffect(() => {
    let live = true;
    for (const l of langs.filter((l) => !languageReady(l))) void loadLanguage(l).then(() => live && setLoaded((n) => n + 1));
    return () => {
      live = false;
    };
  }, [langs]);
  // `loaded` is a dependency only to redraw once a fence language is in.
  const r = useMemo(() => renderMarkdown(text), [text, loaded]);
  return (
    <article onClick={onArticleClick} className={cn("min-w-0", className)}>
      {front === "facts" && r.front.length ? <FrontMatter rows={r.front} /> : null}
      <div className="md-prose" dangerouslySetInnerHTML={{ __html: r.html }} />
    </article>
  );
}
