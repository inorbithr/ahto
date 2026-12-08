// The Markdown renderer behind `Markdown` (markdown.tsx): text in, safe HTML, its table of contents and
// front matter out. Split from markdown.tsx on 2026-11-24 so node tests can load it; the safety rules are in
// the module comment of markdown.tsx.
import { codeLang, codeLines, fenceLang, isMermaid, pieceCss, type Lang } from "./code-highlight.ts";
import { DiagramError, mermaidFigure } from "./diagram.ts";
import { slugify } from "./slug.ts";

/** A heading in the contents: `line` is its 1-based line in the file (the Outline links to it). */
export type TocEntry = { level: number; id: string; title: string; line: number };
/** `langs`: the languages its code blocks are coloured in, to load before it is drawn again (`Markdown`).
 *  `undrawn`: why each Mermaid fence stayed code (a diagram outside diagram.ts's subset, or a broken one); the
 *  docs build refuses a page that has any (seo.ts). */
export type Rendered = { html: string; toc: TocEntry[]; front: [string, string][]; langs: Lang[]; undrawn: string[] };
/** Where a relative link in the file leads: an address of the app (`#/…`), a page of this site (`/docs/…`), or
 *  null to keep only its text. */
export type LinkTo = (href: string) => string | null;
/** Where an image's `src` is in the repository the file belongs to (a path), or null when it is not one of its
 *  files. */
export type ImageAt = (src: string) => string | null;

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

const ATTRS_SRC = `(?:\\s+[A-Za-z_:][\\w.:-]*(?:\\s*=\\s*(?:"[^"]*"|'[^']*'|[^\\s"'=<>\`]+))?)*`;
/** An HTML tag, open or close, as CommonMark reads one (6.6). */
const TAG_SRC = `<\\/?[A-Za-z][A-Za-z0-9-]*${ATTRS_SRC}\\s*\\/?>`;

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
    "((?:https?:\\/\\/|(?<![\\w@.\\/-])www\\.)[^\\s<>()\"']+[^\\s<>()\"'.,;:!?])", // 14 a bare link, or `www.` as GFM reads it
    "\\\\([\\\\`*_\\[\\]#>~|!-])", // 15 a backslash escape: the character as written
    ENTITY.source, // 16 an entity (&mdash; &#8212;): kept as written, the browser shows its character
    "\\[([^\\]]+)\\](?:\\[([^\\]]*)\\])?", // 17 text, 18 label: a reference link, [text][label], [text][] or [text]
    "<(https?:\\/\\/[^\\s<>]+)>", // 19 an autolink
    "(<!--[\\s\\S]*?-->)", // 20 an HTML comment: dropped
    `(${TAG_SRC})`, // 21 an HTML tag: the safe subset (Raw below)
  ].join("|"),
  "g",
);

type Ref = { href: string; title: string };
/** The current file's link reference definitions, set by `renderMarkdown` for the one synchronous render. */
let refs = new Map<string, Ref>();
/** The languages the current render coloured code in, set by `renderMarkdown` like `refs`. */
let used = new Set<Lang>();
/** Where the current file's images sit in its repository, set by `renderMarkdown` like `refs`. */
let images: ImageAt | undefined;

/** The image files a browser draws, by name, as the file view shows them (code-file.tsx `IMAGE`). */
const IMAGE_FILE = /\.(png|jpe?g|gif|webp|avif|bmp|ico|svg)$/i;

/** An image as a placeholder the page fills (markdown.tsx `useImages`); the render itself fetches nothing.
 *  A file of the repository is marked `data-repo-image` (drawn from the gateway's own /raw); an http(s) one is
 *  marked `data-outside-image` with a button, and is drawn only when that is pressed; anything else is its
 *  description. `w` and `h` are an `<img>`'s width and height, in pixels. */
function imageHtml(src: string, alt: string, w = "", h = ""): string {
  const text = esc(alt ? `[image: ${alt}]` : "[image]");
  const size = `${/^\d{1,4}$/.test(w) ? ` data-w="${w}"` : ""}${/^\d{1,4}$/.test(h) ? ` data-h="${h}"` : ""}`;
  const at = src && images ? images(src) : null;
  if (at && IMAGE_FILE.test(at)) return `<span class="md-image" data-repo-image="${esc(at)}" data-alt="${esc(alt)}"${size}>${text}</span>`;
  const url = /^https?:\/\//i.test(src) ? src : /^\/\/[^/\s]/.test(src) ? `https:${src}` : null;
  let host = "";
  try {
    host = url ? new URL(url).host : "";
  } catch {
    host = "";
  }
  if (!url || !host) return `<span class="md-image">${text}</span>`;
  return `<span class="md-image" data-outside-image="${esc(url)}" data-alt="${esc(alt)}"${size}>${text} <button type="button" class="md-image-show" data-show-image title="${esc(`Load ${url}`)}">Show image from ${esc(host)}</button></span>`;
}

const outward = (href: string, attrs = "") => `<a href="${esc(href)}"${attrs} target="_blank" data-external="1" rel="noopener noreferrer nofollow">`;
const external = (href: string, inner: string) => `${outward(href)}${inner}</a>`;

/** A link's opening tag, or null where it may lead nowhere: an anchor or app route as written, http(s) (and
 *  `//host`, as https) outside the app, a relative path wherever `link` resolves it (an app route), anything
 *  else nowhere. `attrs` is more of the tag, already safe (a title). */
function anchor(href: string, attrs: string, link: LinkTo | undefined): string | null {
  if (/^#(\/[A-Za-z0-9\-_.\/]*(\?[A-Za-z0-9\-_.=&]*)?|[A-Za-z0-9\-_.]*)$/.test(href)) return `<a href="${esc(href)}"${attrs}>`;
  if (/^https?:\/\//i.test(href)) return outward(href, attrs);
  if (/^\/\/[^/\s]/.test(href)) return outward(`https:${href}`, attrs);
  const to = href && !/^[A-Za-z][A-Za-z0-9+.-]*:/.test(href) ? link?.(href) : null;
  return to && /^(#\/|\/(?!\/)[A-Za-z0-9\-_.\/#]*$)/.test(to) ? `<a href="${esc(to)}"${attrs}>` : null;
}

/** A link, or only its text where `anchor` says it may lead nowhere. */
function linkHtml(href: string, inner: string, title: string, link: LinkTo | undefined): string {
  const a = anchor(href, title, link);
  return a ? `${a}${inner}</a>` : inner;
}

// ── Raw HTML ────────────────────────────────────────────────────────────────
// GitHub's subset (its html-pipeline sanitizer): what a README writes to centre a logo, fold a section, mark a
// key or a footnote, kept as HTML; anything that could run, load, style or ask for something dropped.

/** Tags kept, with the attributes `Raw.tag` lets through. */
const ALLOWED = new Set(
  "a abbr b bdi bdo blockquote br caption center cite code dd del details dfn div dl dt em figcaption figure h1 h2 h3 h4 h5 h6 hr i ins kbd li mark ol p q rp rt ruby s samp small span strike strong sub summary sup table tbody td tfoot th thead time tr tt u ul var wbr".split(" "),
);
const VOID = new Set(["br", "hr", "wbr"]);
/** Formatting tags the browser would carry on past a paragraph when left open: each run of text closes its own. */
const FORMATTING = new Set(["a", "b", "code", "em", "i", "s", "small", "strike", "strong", "tt", "u"]);
/** Dropped with all they hold: code, styles, frames, forms and media that would run, load or ask for something. */
const DROPPED = new Set("script style textarea title template iframe frame frameset noscript noembed noframes xmp plaintext svg math object applet select head".split(" "));
/** Dropped, what they hold kept: a wrapper, or a void tag that would load or ask for something. */
const UNWRAPPED = new Set(
  "picture source font big nobr section article header footer main nav aside html body label form button fieldset legend input embed meta link base col colgroup param track area audio video canvas map dialog address search menu dir".split(" "),
);

const TAG = new RegExp(`^<(\\/?)([A-Za-z][A-Za-z0-9-]*)(${ATTRS_SRC})\\s*\\/?>$`);
const ATTR = /([A-Za-z_:][\w.:-]*)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>`]+)))?/g;
/** Text between tags: entities kept as written, any other `&`, `<` and `>` escaped. */
const escText = (s: string) => s.replace(/&(?!#[0-9]{1,7};|#[xX][0-9a-fA-F]{1,6};|[A-Za-z][A-Za-z0-9]{1,31};)/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;");

/** A tag's attributes, names in lower case, values as text (the first of a name wins). */
function attrsOf(s: string): Map<string, string> {
  const out = new Map<string, string>();
  for (const m of s.matchAll(ATTR)) {
    const k = m[1].toLowerCase();
    if (!out.has(k)) out.set(k, decode(m[2] ?? m[3] ?? m[4] ?? ""));
  }
  return out;
}

/** Where `</name>` starts and ends in `s` from `from`, or the end of `s`. */
function closeOf(s: string, name: string, from: number): [number, number] {
  const re = new RegExp(`</${name}\\s*>`, "gi");
  re.lastIndex = from;
  const m = re.exec(s);
  return m ? [m.index, m.index + m[0].length] : [s.length, s.length];
}

/** A `<pre>` as a code block like a fence: coloured in the language its class names (`language-go`, `lang-go`,
 *  `go`), or the one read from the code. */
function preBlock(attrs: string, body: string): string {
  const cls = `${attrsOf(attrs).get("class") ?? ""} ${attrsOf(/^\s*<code\b([^>]*)>/i.exec(body)?.[1] ?? "").get("class") ?? ""}`;
  const info = cls.split(/\s+/).map((k) => k.replace(/^lang(?:uage)?-/, "")).find((k) => codeLang(k)) ?? "";
  return fence(info, decode(body.replace(/<[^>]*>/g, "")).replace(/^\n/, "").replace(/\n\s*$/, ""));
}

/** Raw HTML in a run of text (a paragraph, an HTML block) as the safe subset: allowed tags with safe attributes,
 *  an image as its description, a link through `anchor`'s rules, any other tag as text. A formatting tag left
 *  open closes where the run ends. */
class Raw {
  private open: string[] = [];
  private link: LinkTo | undefined;
  private inLink: boolean;
  constructor(link: LinkTo | undefined, inLink = false) {
    this.link = link;
    this.inLink = inLink;
  }

  /** The tag `tag` found at `at` in `s`, and where reading goes on: past it, or past what a dropped tag holds. */
  tag(s: string, at: number, tag: string): [string, number] {
    const m = TAG.exec(tag);
    const next = at + tag.length;
    if (!m) return [esc(tag), next];
    const close = !!m[1];
    const name = m[2].toLowerCase();
    if (DROPPED.has(name)) return ["", close ? next : closeOf(s, name, next)[1]];
    if (name === "pre") {
      if (close) return ["", next];
      const [start, end] = closeOf(s, "pre", next);
      return [preBlock(m[3], s.slice(next, start)), end];
    }
    if (name === "img") {
      if (close) return ["", next];
      const a = attrsOf(m[3]);
      return [imageHtml((a.get("src") ?? "").trim(), (a.get("alt") ?? "").trim(), a.get("width")?.trim(), a.get("height")?.trim()), next];
    }
    if (UNWRAPPED.has(name) || (name === "a" && this.inLink)) return ["", next];
    if (!ALLOWED.has(name)) return [esc(tag), next];
    if (close) {
      if (VOID.has(name)) return ["", next];
      if (FORMATTING.has(name)) {
        const k = this.open.lastIndexOf(name);
        if (k < 0) return ["", next];
        this.open.splice(k, 1);
      }
      return [`</${name}>`, next];
    }
    const a = attrsOf(m[3]);
    let attrs = "";
    const add = (k: string, v: string | undefined, ok: RegExp) => {
      if (v !== undefined && ok.test(v)) attrs += ` ${k}="${esc(v)}"`;
    };
    // An id or a name is prefixed as GitHub does, so a file cannot take the page's own ids; `#name` finds it.
    add("id", (a.get("id") ?? (name === "a" ? a.get("name") : undefined))?.replace(/^(?!user-content-)/, "user-content-"), /^[\w.:-]{1,100}$/);
    add("title", a.get("title"), /^/);
    add("align", a.get("align")?.toLowerCase(), /^(left|center|right|justify)$/);
    add("dir", a.get("dir")?.toLowerCase(), /^(ltr|rtl|auto)$/);
    if (name === "td" || name === "th") {
      add("colspan", a.get("colspan"), /^\d{1,3}$/);
      add("rowspan", a.get("rowspan"), /^\d{1,3}$/);
    }
    if (name === "ol") {
      add("start", a.get("start"), /^\d{1,9}$/);
      add("type", a.get("type"), /^[1aAiI]$/);
    }
    if (name === "li") add("value", a.get("value"), /^\d{1,9}$/);
    if (name === "details" && a.has("open")) attrs += " open";
    if (FORMATTING.has(name)) this.open.push(name);
    if (name === "a") return [(a.has("href") ? anchor(a.get("href")!.trim(), attrs, this.link) : null) ?? `<a${attrs}>`, next];
    return [`<${name}${attrs}>`, next];
  }

  /** Closes the formatting tags left open. */
  end(): string {
    const out = this.open.reverse().map((n) => `</${n}>`).join("");
    this.open = [];
    return out;
  }
}

/** An HTML block (CommonMark 4.6) as the safe subset; its text is text, not Markdown. */
function htmlBlock(text: string, link: LinkTo | undefined): string {
  const raw = new Raw(link);
  const re = new RegExp(`(<!--[\\s\\S]*?(?:-->|$))|(${TAG_SRC})`, "g");
  let out = "";
  let last = 0;
  for (let m = re.exec(text); m; m = re.exec(text)) {
    out += escText(text.slice(last, m.index));
    last = re.lastIndex;
    if (m[2]) {
      const [html, next] = raw.tag(text, m.index, m[2]);
      out += html;
      last = re.lastIndex = next;
    }
  }
  return out + escText(text.slice(last)) + raw.end();
}

function inline(s: string, link: LinkTo | undefined, inLink = false): string {
  let out = "";
  let last = 0;
  const raw = new Raw(link, inLink);
  // A regex per call: the recursion below would reset a shared one's position.
  const re = new RegExp(INLINE.source, "g");
  // A badge, [![alt](image)](href), reads as a link named by the image's description: badges are drawn by
  // outside services, and a row of "Show image" buttons would only be noise.
  s = s.replace(/\[!\[([^\]]*)\]\([^)]*\)\]\(/g, (_, alt: string) => `[${alt || "image"}](`);
  for (let m = re.exec(s); m; m = re.exec(s)) {
    const before = last;
    out += esc(s.slice(last, m.index));
    last = m.index + m[0].length;
    // A code span may run over a line break; the break reads as a space (CommonMark 6.1).
    if (m[1]) out += `<code>${esc(m[2].replace(/\n/g, " ").replace(/^ (.*) $/, "$1"))}</code>`;
    else if (m[3] !== undefined) out += imageHtml(/^!\[[^\]]*\]\(\s*<?([^\s)>]*)/.exec(m[0])?.[1] ?? "", m[3]);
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
      // `![alt][ref]`: an image whose address is a definition; its "!" went out as text just before.
      if (s[m.index - 1] === "!" && before < m.index && ref && !inLink) out = out.slice(0, -1) + imageHtml(ref.href, m[17]);
      else if (s[m.index - 1] === "!") out += esc(m[0]);
      else if (ref && !inLink) out += linkHtml(ref.href, inline(m[17], link, true), ref.title ? ` title="${esc(ref.title)}"` : "", link);
      else {
        out += "[";
        last = re.lastIndex = m.index + 1;
      }
    } else if (m[14] !== undefined) out += inLink ? esc(m[14]) : external(m[14].startsWith("www.") ? `https://${m[14]}` : m[14], esc(m[14]));
    else if (m[19] !== undefined) out += inLink ? esc(m[19]) : external(m[19], esc(m[19]));
    else if (m[21] !== undefined) {
      const [html, next] = raw.tag(s, m.index, m[21]);
      out += html;
      last = re.lastIndex = next;
    } // m[20], a comment: dropped
  }
  return out + esc(s.slice(last)) + raw.end();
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

// HTML blocks (CommonMark 4.6). Kind 1: a `<pre>`, `<script>`, `<style>` or `<textarea>`, to its closing tag.
const HTML_RAW = /^ {0,3}<(pre|script|style|textarea)(?=[\s>]|$)/i;
// Kind 6: a block-level tag, open or close, at the line's start; it ends at a blank line.
const HTML_BLOCK =
  /^ {0,3}<\/?(address|article|aside|base|basefont|blockquote|body|caption|center|col|colgroup|dd|details|dialog|dir|div|dl|dt|fieldset|figcaption|figure|footer|form|frame|frameset|h[1-6]|head|header|hr|html|iframe|legend|li|link|main|menu|menuitem|nav|noframes|ol|optgroup|option|p|param|search|section|summary|table|tbody|td|tfoot|th|thead|title|tr|track|ul)(?=[\s/>]|$)/i;
// Kind 7: any other whole tag alone on its line (`<img …>`, `<a …>`, `<picture>`); it does not interrupt a paragraph.
const HTML_LINE = new RegExp(`^ {0,3}${TAG_SRC}\\s*$`);

const startsBlock = (l: string) => FENCE.test(l) || !!atx(l) || RULE.test(l) || /^\s*>/.test(l) || ITEM.test(l) || COMMENT.test(l) || HTML_RAW.test(l) || HTML_BLOCK.test(l);

/** A heading's plain title, as the contents and the Outline show it. */
const titleOf = (inner: string) => decode(inner.replace(/<[^>]+>/g, "")).trim();

/** A heading with a unique anchor, listed in the contents (h1 to h4) at file line `at` + 1 of the body. */
function heading(depth: number, text: string, c: Ctx, at: number): string {
  // `## Title {#id}` (Pandoc, kramdown, Hugo; Go's release notes): the id named, the braces not shown.
  const attrs = /\s*\{([#.][^{}]*)\}\s*$/.exec(text);
  if (attrs && attrs.index > 0) text = text.slice(0, attrs.index);
  const inner = inline(text, c.link);
  const title = titleOf(inner);
  let id = slugify(/#([\w-]+)/.exec(attrs?.[1] ?? "")?.[1] ?? title) || "section";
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
    const raw = HTML_RAW.exec(line);
    if (raw) {
      // To the line holding its closing tag: a `<pre>` is a code block, the others are dropped.
      const start = i;
      const close = new RegExp(`</${raw[1]}\\s*>`, "i");
      while (i < lines.length && !close.test(lines[i])) i++;
      const text = lines.slice(start, ++i).join("\n");
      if (raw[1].toLowerCase() === "pre") out.push(htmlBlock(text, c.link));
      continue;
    }
    if (HTML_BLOCK.test(line) || HTML_LINE.test(line)) {
      const start = i;
      while (i < lines.length && lines[i].trim()) i++;
      // A block of only dropped tags (an `<iframe>`) leaves nothing, not an empty line.
      const h = htmlBlock(lines.slice(start, i).join("\n"), c.link).trim();
      if (h) out.push(h);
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
/** Why each Mermaid fence of the current render stayed code, set by `renderMarkdown` like `refs`. */
let undrawn: string[] = [];
/** A fence: a Mermaid sequence diagram as an inline SVG figure (diagram.ts); any other, or one that cannot be
 *  drawn, as code in its named or guessed language. */
const fence = (info: string, text: string) => {
  if (isMermaid(info, text)) {
    try {
      const figure = mermaidFigure(text);
      if (figure) return figure;
      undrawn.push(`not a sequence diagram: ${text.trim().split("\n")[0].slice(0, 40)}`);
    } catch (e) {
      if (!(e instanceof DiagramError)) throw e;
      undrawn.push(e.message);
    }
  }
  const lang = fenceLang(info, text);
  if (lang) used.add(lang);
  return codeBlock(info || lang || "text", info || lang || "", coloured(lang, text));
};

/** A Markdown file as safe HTML, its contents and its front matter. See the module comment for the rules.
 *  `breaks` keeps each line break inside a paragraph, as GitHub shows comments and advisories. */
export function renderMarkdown(text: string, link?: LinkTo, opts: { breaks?: boolean; images?: ImageAt } = {}): Rendered {
  const { front, body, lines } = frontOf(text);
  const c: Ctx = { toc: [], seen: new Map(), line0: lines, link, breaks: opts.breaks };
  const [rest, defs] = definitionsOf(body.split("\n"));
  const [outer, outerUsed, outerImages, outerUndrawn] = [refs, used, images, undrawn];
  refs = defs;
  used = new Set();
  undrawn = [];
  images = opts.images;
  try {
    const html = blocks(rest, c).join("\n");
    return { html, toc: c.toc, front, langs: [...used], undrawn };
  } finally {
    [refs, used, images, undrawn] = [outer, outerUsed, outerImages, outerUndrawn];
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
