// The Markdown renderer behind `Markdown` (markdown.tsx): text in, safe HTML, its table of contents and
// front matter out. Split from markdown.tsx on 2026-11-24 so node tests can load it; the safety rules are in
// the module comment of markdown.tsx.
import { codeLines, fenceLang, pieceCss, type Lang } from "./code-highlight.ts";

/** A heading in the contents: `line` is its 1-based line in the file (the Outline links to it). */
export type TocEntry = { level: number; id: string; title: string; line: number };
export type Rendered = { html: string; toc: TocEntry[]; front: [string, string][] };
/** Where a relative link in the file leads: an address of the app (`#/…`), or null to keep only its text. */
export type LinkTo = (href: string) => string | null;

// ── Renderer ────────────────────────────────────────────────────────────────

const esc = (s: string) => s.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;").replace(/'/g, "&#39;");
/** The named entities prose uses; any other name stays as written (the browser shows it as text too). */
const NAMED: Record<string, string> = {
  amp: "&", lt: "<", gt: ">", quot: '"', apos: "'", nbsp: " ", mdash: "—", ndash: "–", hellip: "…",
  copy: "©", reg: "®", trade: "™", laquo: "«", raquo: "»", ldquo: "“", rdquo: "”",
  lsquo: "‘", rsquo: "’", middot: "·", bull: "•", times: "×", deg: "°", rarr: "→", larr: "←",
};
const ENTITY = /&(#[0-9]{1,7}|#[xX][0-9a-fA-F]{1,6}|[A-Za-z][A-Za-z0-9]{1,31});/g;
/** HTML text to plain text, in one pass (so `&amp;lt;` reads `&lt;`). */
const decode = (s: string) =>
  s.replace(ENTITY, (all, e: string) => {
    if (e[0] !== "#") return NAMED[e] ?? all;
    const n = e[1] === "x" || e[1] === "X" ? parseInt(e.slice(2), 16) : parseInt(e.slice(1), 10);
    return n > 0 && n <= 0x10ffff ? String.fromCodePoint(n) : "�";
  });
const slugify = (text: string) => text.toLowerCase().replace(/[`[\]]/g, "").replace(/[^a-z0-9\s-]/g, "").trim().replace(/\s+/g, "-");

const FRONT = /^---\n([\s\S]*?)\n---[ \t]*(?:\n|$)/;

/** A file's front matter as key and value pairs (one level of `key: value`; a `- item` line joins the key above),
 *  and how many lines it took. */
function frontOf(text: string): { front: [string, string][]; body: string; lines: number } {
  const t = text.replace(/\r\n?/g, "\n");
  const m = FRONT.exec(t);
  if (!m) return { front: [], body: t, lines: 0 };
  const front: [string, string][] = [];
  for (const line of m[1].split("\n")) {
    const kv = /^([A-Za-z0-9_.-]+):\s*(.*)$/.exec(line);
    if (kv) front.push([kv[1], kv[2].replace(/^(["'])(.*)\1$/, "$2")]);
    else if (/^\s+-\s+/.test(line) && front.length) {
      const last = front[front.length - 1];
      last[1] = last[1] ? `${last[1].replace(/^\[|\]$/g, "")}, ${line.replace(/^\s+-\s+/, "")}` : line.replace(/^\s+-\s+/, "");
    }
  }
  return { front, body: t.slice(m[0].length), lines: m[0].replace(/\n$/, "").split("\n").length };
}

/** `line0`: the file line before the body (front matter); `link`: where a relative link leads. */
type Ctx = { toc: TocEntry[]; seen: Map<string, number>; line0: number; link?: LinkTo; breaks?: boolean };

const INLINE = new RegExp(
  [
    "(`+)([\\s\\S]*?[^`])\\1(?!`)", // 1,2 code
    "!\\[([^\\]]*)\\]\\([^)]*\\)", // 3 image
    // 4 text, 5 href (may be empty; balanced parentheses kept, as in `wiki/Go_(programming_language)`), 6 title
    '\\[([^\\]]+)\\]\\(\\s*((?:[^()\\s]|\\([^()\\s]*\\))*)(?:\\s+"([^"]*)")?\\s*\\)',
    "\\*\\*([\\s\\S]+?)\\*\\*", // 7
    "__([\\s\\S]+?)__", // 8
    "~~([\\s\\S]+?)~~", // 9
    "\\*([^*\\s][^*]*?)\\*", // 10
    "\\b_([^_\\s][^_]*?)_\\b", // 11
    "<(kbd)>([^<]{1,24})</kbd>", // 12, 13: a key, the one tag kept (as text, re-escaped)
    "(https?:\\/\\/[^\\s<>()\"']+[^\\s<>()\"'.,;:!?])", // 14 a bare link
    "\\\\([\\\\`*_\\[\\]#>~|!-])", // 15 a backslash escape: the character as written
    ENTITY.source, // 16 an entity (&mdash; &#8212;): kept as written, the browser shows its character
    "\\[([^\\]]+)\\](?:\\[([^\\]]*)\\])?", // 17 text, 18 label: a reference link, [text][label], [text][] or [text]
  ].join("|"),
  "g",
);

type Ref = { href: string; title: string };
/** The current file's link reference definitions, set by `renderMarkdown` for the one synchronous render. */
let refs = new Map<string, Ref>();

const external = (href: string, inner: string, title = "") => `<a href="${esc(href)}"${title} target="_blank" data-external="1" rel="noopener noreferrer nofollow">${inner}</a>`;

/** A link's target: an anchor or app route as written, http(s) (and `//host`, as https) outside the app, a
 *  relative path wherever `link` resolves it (an app route), anything else nowhere (its text only). */
function linkHtml(href: string, inner: string, title: string, link: LinkTo | undefined): string {
  if (/^#(\/[A-Za-z0-9\-_.\/]*(\?[A-Za-z0-9\-_.=&]*)?|[A-Za-z0-9\-_.]*)$/.test(href)) return `<a href="${esc(href)}"${title}>${inner}</a>`;
  if (/^https?:\/\//i.test(href)) return external(href, inner, title);
  if (/^\/\/[^/\s]/.test(href)) return external(`https:${href}`, inner, title);
  const to = href && !/^[A-Za-z][A-Za-z0-9+.-]*:/.test(href) ? link?.(href) : null;
  return to && to.startsWith("#/") ? `<a href="${esc(to)}"${title}>${inner}</a>` : inner;
}

function inline(s: string, link: LinkTo | undefined, inLink = false): string {
  let out = "";
  let last = 0;
  // A regex per call: the recursion below would reset a shared one's position.
  const re = new RegExp(INLINE.source, "g");
  // A badge, [![alt](image)](href), reads as a link named by the image's description (images are never fetched).
  s = s.replace(/\[!\[([^\]]*)\]\([^)]*\)\]\(/g, (_, alt: string) => `[${alt || "image"}](`);
  for (let m = re.exec(s); m; m = re.exec(s)) {
    out += esc(s.slice(last, m.index));
    last = m.index + m[0].length;
    // A code span may run over a line break; the break reads as a space (CommonMark 6.1).
    if (m[1]) out += `<code>${esc(m[2].replace(/\n/g, " ").replace(/^ (.*) $/, "$1"))}</code>`;
    else if (m[3] !== undefined) out += `<span class="md-image">${esc(m[3] ? `[image: ${m[3]}]` : "[image]")}</span>`;
    else if (m[4] !== undefined) out += linkHtml(m[5], inline(m[4], link, true), m[6] ? ` title="${esc(m[6])}"` : "", inLink ? undefined : link);
    else if (m[7] !== undefined || m[8] !== undefined) out += `<strong>${inline(m[7] ?? m[8], link, inLink)}</strong>`;
    else if (m[9] !== undefined) out += `<del>${inline(m[9], link, inLink)}</del>`;
    else if (m[10] !== undefined || m[11] !== undefined) out += `<em>${inline(m[10] ?? m[11], link, inLink)}</em>`;
    else if (m[12] !== undefined) out += `<kbd>${esc(m[13])}</kbd>`;
    else if (m[15] !== undefined) out += esc(m[15]);
    else if (m[16] !== undefined) out += m[0];
    else if (m[17] !== undefined) {
      // A reference to a definition the file holds; anything else ([x], [ ], a bracket in prose, an image's
      // `![alt][ref]`, a link inside a link) is its text, read on from just after the "[".
      const ref = refs.get(refLabel(m[18] || m[17]));
      if (s[m.index - 1] === "!") out += esc(m[0]); // images are never fetched; its text, whole
      else if (ref && !inLink) out += linkHtml(ref.href, inline(m[17], link, true), ref.title ? ` title="${esc(ref.title)}"` : "", link);
      else {
        out += "[";
        last = re.lastIndex = m.index + 1;
      }
    } else out += inLink ? esc(m[14]) : external(m[14], esc(m[14]));
  }
  return out + esc(s.slice(last));
}

const FENCE = /^ {0,3}(`{3,}|~{3,})\s*(.*)$/;
/** One tab, or 4 spaces (up to 3 spaces then a tab counts too): the indent an indented code block strips. */
const INDENTED = /^(?: {4}| {0,3}\t)/;
const HEADING = /^ {0,3}(#{1,6})\s+(.*?)(?:\s+#+)?\s*$/;
/** `###Title` with no space: CommonMark makes it text, but READMEs written for GitHub before 2017 use it for
 *  headings (0x19/goesl), so a letter right after the hashes is read as the author meant it. `#1` stays text. */
const TIGHT_HEADING = /^ {0,3}(#{1,6})(\p{L}.*?)(?:\s+#+)?\s*$/u;
const atx = (l: string) => HEADING.exec(l) ?? TIGHT_HEADING.exec(l);
/** A setext underline: under paragraph text, `===` makes it an h1 and `---` an h2 (CommonMark 4.3). */
const SETEXT = /^ {0,3}(=+|-+)[ \t]*$/;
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

const startsBlock = (l: string) => FENCE.test(l) || !!atx(l) || RULE.test(l) || /^\s*>/.test(l) || ITEM.test(l) || COMMENT.test(l);

/** A heading's plain title, as the contents and the Outline show it. */
const titleOf = (inner: string) => decode(inner.replace(/<[^>]+>/g, "")).trim();

/** A heading with a unique anchor, listed in the contents (h1 to h4) at file line `at` + 1 of the body. */
function heading(depth: number, text: string, c: Ctx, at: number): string {
  const inner = inline(text, c.link);
  const title = titleOf(inner);
  let id = slugify(title) || "section";
  const n = c.seen.get(id) ?? 0;
  c.seen.set(id, n + 1);
  if (n) id = `${id}-${n}`;
  if (depth <= 4) c.toc.push({ level: depth, id, title, line: c.line0 + at + 1 });
  return `<h${depth} id="${esc(id)}"><a class="md-anchor" href="#${esc(id)}" aria-hidden="true" tabindex="-1">#</a>${inner}</h${depth}>`;
}

/** A paragraph: its lines read as one run, so a link or code span may wrap; a line ending in two spaces or
 *  a backslash breaks (CommonMark 6.7), and with `breaks` every line does (GitHub's comment and advisory text);
 *  "Source: url" under a role line is a quiet mono note. */
function paragraph(lines: string[], c: Ctx): string {
  const parts: string[] = [];
  let run: string[] = [];
  const flush = () => {
    if (run.length) parts.push(inline(run.join("\n"), c.link));
    run = [];
  };
  lines.forEach((raw, k) => {
    const l = raw.trim();
    if (/^Sources?:\s/.test(l)) {
      flush();
      parts.push(`<span class="md-source">${inline(l, c.link)}</span>`);
      return;
    }
    const brk = k < lines.length - 1 && (c.breaks || /(?: {2,}|\\)$/.test(raw));
    run.push(brk ? l.replace(/\\$/, "") : l);
    if (brk) {
      flush();
      parts.push("<br>");
    }
  });
  flush();
  return `<p>${parts.join("\n")}</p>`;
}

/** `lines` start at body line `base` (0-based), so each heading knows its line in the file. */
function blocks(lines: string[], c: Ctx, base = 0): string[] {
  const out: string[] = [];
  let i = 0;
  while (i < lines.length) {
    const line = lines[i];
    if (!line.trim()) {
      i++;
      continue;
    }
    // An indented code block (CommonMark): lines under one tab or 4+ spaces. It never interrupts a
    // paragraph (the paragraph loop takes such lines first), so it starts after a blank line, a heading
    // or a block; in a list item the item's own indent is gone before its body gets here.
    if (INDENTED.test(line)) {
      const body: string[] = [];
      for (; i < lines.length && (INDENTED.test(lines[i]) || !lines[i].trim()); i++) body.push(lines[i].trim() ? lines[i].replace(INDENTED, "") : "");
      while (body.length && !body[body.length - 1].trim()) body.pop();
      out.push(fence("", body.join("\n")));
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
    const h = atx(line);
    if (h) {
      out.push(heading(h[1].length, h[2], c, base + i));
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
      const at = base + i;
      while (i < lines.length && /^\s*>/.test(lines[i])) q.push(lines[i++].replace(/^\s*> ?/, ""));
      const k = CALLOUT.exec(q[0]);
      if (k) {
        const kind = (k[1] ?? k[2] ?? k[3]).toLowerCase();
        q[0] = q[0].slice(k[0].length);
        const shifted = !q[0].trim();
        if (shifted) q.shift();
        const tone = kind === "warning" || kind === "caution" ? "warning" : "note";
        out.push(`<div class="md-callout" role="note" data-kind="${tone}"><span class="md-callout-head">${esc(kind)}</span>${blocks(q, c, at + (shifted ? 1 : 0)).join("")}</div>`);
      } else out.push(`<blockquote>${blocks(q, c, at).join("")}</blockquote>`);
      continue;
    }
    if (line.includes("|") && i + 1 < lines.length && TABLE_SEP.test(lines[i + 1]) && lines[i + 1].includes("-")) {
      const head = cells(line);
      i += 2;
      const rows: string[][] = [];
      while (i < lines.length && lines[i].trim() && lines[i].includes("|")) rows.push(cells(lines[i++]));
      out.push(
        `<div class="md-table"><table><thead><tr>${head.map((x) => `<th>${inline(x, c.link)}</th>`).join("")}</tr></thead><tbody>${rows
          .map((r) => `<tr>${head.map((_, k) => `<td>${inline(r[k] ?? "", c.link)}</td>`).join("")}</tr>`)
          .join("")}</tbody></table></div>`,
      );
      continue;
    }
    if (ITEM.test(line)) {
      const [html, next] = list(lines, i, c, base);
      out.push(html);
      i = next;
      continue;
    }
    const para: string[] = [];
    const at = base + i;
    let setext = 0;
    while (i < lines.length && lines[i].trim()) {
      // An underline under paragraph text makes it a heading; checked first, as `---` is also a rule.
      const u = para.length ? SETEXT.exec(lines[i]) : null;
      if (u) {
        setext = u[1][0] === "=" ? 1 : 2;
        i++;
        break;
      }
      // A table header row may interrupt a paragraph (GFM).
      if (startsBlock(lines[i]) || (para.length > 0 && lines[i].includes("|") && i + 1 < lines.length && TABLE_SEP.test(lines[i + 1]))) break;
      para.push(lines[i++]);
    }
    if (!para.length) para.push(lines[i++]);
    out.push(setext ? heading(setext, para.map((l) => l.trim()).join(" "), c, at) : paragraph(para, c));
  }
  return out;
}

function list(lines: string[], from: number, c: Ctx, at: number): [string, number] {
  const first = ITEM.exec(lines[from])!;
  const base = first[1].length;
  const ordered = /\d/.test(first[2]);
  const items: string[] = [];
  let i = from;
  while (i < lines.length) {
    const m = ITEM.exec(lines[i]);
    if (!m || m[1].length !== base) break;
    const body: string[] = [m[3]];
    const start = at + i;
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
    const inner = blocks(body, c, start).join("").replace(/^<p>([\s\S]*?)<\/p>/, "$1");
    items.push(`<li>${task ? `<input type="checkbox" disabled${task[1] === " " ? "" : " checked"}> ` : ""}${inner}</li>`);
    // Blank lines between items keep one list (CommonMark's loose list, as a squash merge's "* a\n\n* b"),
    // when the next item has the same indent and the same kind of marker.
    let j = i;
    while (j < lines.length && !lines[j].trim()) j++;
    const next = j > i && j < lines.length ? ITEM.exec(lines[j]) : null;
    if (next && next[1].length === base && /\d/.test(next[2]) === ordered && (ordered || next[2] === first[2])) i = j;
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

/** A Markdown file as safe HTML, its contents and its front matter. See the module comment for the rules.
 *  `breaks` keeps each line break inside a paragraph, as GitHub shows comments and advisories. */
export function renderMarkdown(text: string, link?: LinkTo, opts: { breaks?: boolean } = {}): Rendered {
  const { front, body, lines } = frontOf(text);
  const c: Ctx = { toc: [], seen: new Map(), line0: lines, link, breaks: opts.breaks };
  const [rest, defs] = definitionsOf(body.split("\n"));
  const outer = refs;
  refs = defs;
  try {
    return { html: blocks(rest, c).join("\n"), toc: c.toc, front };
  } finally {
    refs = outer;
  }
}

/** A link reference definition, `[label]: href "title"` (CommonMark 4.7; the title in "", '' or ()). */
const DEFINITION = /^ {0,3}\[([^\]]+)\]:\s*<?([^\s>]*)>?(?:\s+(?:"([^"]*)"|'([^']*)'|\(([^)]*)\)))?\s*$/;
const refLabel = (s: string) => s.trim().replace(/\s+/g, " ").toLowerCase();

/** The definitions out of the lines, each made an empty line so every other line keeps its number (the
 *  contents link headings by line). Lines in fenced code are not read. The first definition of a label wins. */
function definitionsOf(lines: string[]): [string[], Map<string, Ref>] {
  const defs = new Map<string, Ref>();
  let fence = "";
  const rest = lines.map((l) => {
    const f = FENCE.exec(l);
    if (fence) {
      if (f && f[1][0] === fence[0] && f[1].length >= fence.length && !f[2].trim()) fence = "";
      return l;
    }
    if (f) {
      fence = f[1];
      return l;
    }
    const d = DEFINITION.exec(l);
    if (!d || /^\^/.test(d[1])) return l; // `[^1]: …` is a footnote, not a link
    const label = refLabel(d[1]);
    if (!defs.has(label)) defs.set(label, { href: d[2], title: d[3] ?? d[4] ?? d[5] ?? "" });
    return "";
  });
  return [rest, defs];
}
