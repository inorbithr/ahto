// The docs the app serves at /docs (atlas/prd/0003-in-app-docs-guides-and-api-explorer-at-docs.md): the
// repository's README.md and docs/*.md, cut into pages at build time by the Vite plugin in vite.config.ts.
// Pure, so node tests load it and the plugin runs it in node.
//
// - A block between `<!-- private:start -->` and `<!-- private:end -->` never leaves the repository: it is
//   dropped here, and an unclosed or stray marker fails the build rather than ship half a block.
// - The README's intro is the overview (/docs); each `## Section` is a page (/docs/<slug>), with its
//   headings raised one level. "Contents" and "More" are left out: the sidebar does their job.
// - Each docs/<name>.md is one page (/docs/<name>).
// - LAYOUT below puts every page in a group, by task, and fixes the order: it is the one table the sidebar, the
//   overview, the prerendered pages and llms.txt read. A page it does not name goes at the end of "use".
// - Links between the files are rewritten to the page that holds the target heading; a link to any other
//   file of the repository keeps only its text, since the repository is private.
import { slugify } from "./slug.ts";

export type DocSource = { file: string; text: string };
export type DocGroup = "start" | "api" | "use" | "config" | "operate" | "project";
export type DocPage = {
  /** "" for the overview, else the last part of its address. */
  slug: string;
  title: string;
  group: DocGroup;
  /** The first sentence of the page, for the sidebar, the cards, search and llms.txt. */
  summary: string;
  /** Markdown, private blocks dropped and links rewritten. */
  text: string;
  /** The repository file it came from. */
  source: string;
};

const README = "README.md";
/** README sections the docs leave out: the sidebar lists the pages and the files. */
const SKIP = new Set(["contents", "more", "quick-start"]);
/** Each group's name in the sidebar (views/docs.tsx) and in the prerendered pages (seo.ts). */
export const GROUP_NAMES: Record<DocGroup, string> = {
  start: "Start",
  api: "MCP and APIs",
  use: "Core features",
  config: "Configuration",
  operate: "Operations",
  project: "Development",
};
/** One line per group, for the overview's cards. */
export const GROUP_BLURBS: Record<DocGroup, string> = {
  start: "Install ahto, add a repository, connect an agent and ask a first question.",
  api: "The MCP server for coding agents, and the REST, gRPC and other APIs on the same port.",
  use: "Query the lake, read the parsed code, check security, and run agents and checks.",
  config: "Settings, sign-in, and logins for private repositories.",
  operate: "Closed networks of your own machines, storage adapters, the debugger and monitors.",
  project: "Build and test ahto, check its protocol specs, and its licence.",
};
/** The groups in sidebar order, each with its pages' slugs in reading order. The README's sections and the
 *  docs/*.md files both use these slugs; the group a page is in never changes its address. */
export const LAYOUT: [DocGroup, string[]][] = [
  ["start", ["", "getting-started", "what-you-get", "how-to"]],
  ["api", ["mcp", "gateway", "the-api"]],
  ["use", ["querying", "parsing", "languages", "lake", "security", "agents", "artifacts", "checks", "commands"]],
  ["config", ["configuration", "identity", "grants", "private-repositories"]],
  ["operate", ["networking", "p2p", "adapters", "debugger", "monitors"]],
  ["project", ["development", "design-tokens", "specs", "bench-baseline", "licence"]],
];
export const GROUP_ORDER: DocGroup[] = LAYOUT.map(([g]) => g);
const PLACE = new Map<string, [DocGroup, number]>(LAYOUT.flatMap(([g, slugs]) => slugs.map((s, i): [string, [DocGroup, number]] => [s, [g, i]])));
/** The group of a page, "use" when LAYOUT does not name it. */
export const groupOf = (slug: string): DocGroup => PLACE.get(slug)?.[0] ?? "use";
/** The place of a page in the sidebar: its group's position, then its own; unnamed pages come last in "use". */
const rankOf = (slug: string) => {
  const [g, i] = PLACE.get(slug) ?? (["use", 1e6] as [DocGroup, number]);
  return GROUP_ORDER.indexOf(g) * 1e7 + i;
};
/** Where a link in a page's text leads: `splitDocs` already rewrote each one to a page of the site, so as written. */
export const docLink = (href: string) => href;
/** A docs page's tab title, in the app (views/docs.tsx) and in the prerendered page (seo.ts). */
export const docTitle = (page: Pick<DocPage, "slug" | "title">) => (page.slug ? `${page.title} · ahto docs` : "ahto docs: code intelligence and Git history as SQL");

/** Where a page lives in the app. */
export const docUrl = (slug: string) => (slug ? `/docs/${slug}` : "/docs");
/** Where its Markdown lives, for agents (llms.txt links here). */
export const docMdUrl = (slug: string) => `/docs/${slug || "index"}.md`;

// ── Private blocks ──────────────────────────────────────────────────────────

const MARKER = /^\s*<!--\s*private:(start|end)\s*-->\s*$/;
/** What must never reach the public docs (.claude/skills/ahto-public-safety): the private repository (inorbithr/ahto,
 *  and 0x19/ahto, its old name that GitHub still redirects) and its preview host. */
const NEVER_PUBLIC = /inorbithr\/ahto|0x19\/|\.pages\.dev/i;

/** `text` without its private blocks. Throws on a marker that is not on its own line, nested or unclosed, and on a
 *  kept line that names the private repository, so a line someone forgot to mark fails the build instead of shipping. */
export function stripPrivate(text: string, file = "text"): string {
  const out: string[] = [];
  let open = 0;
  text.split("\n").forEach((line, i) => {
    const m = line.match(MARKER);
    if (!m) {
      if (/private:(start|end)/.test(line)) throw new Error(`${file}:${i + 1}: a private marker must be a line of its own`);
      if (open) return;
      if (NEVER_PUBLIC.test(line)) throw new Error(`${file}:${i + 1}: names the private repository; put it in a private block`);
      out.push(line);
      return;
    }
    if (m[1] === "start") {
      if (open) throw new Error(`${file}:${i + 1}: private block inside the one opened on line ${open}`);
      open = i + 1;
    } else {
      if (!open) throw new Error(`${file}:${i + 1}: private:end with no private:start`);
      open = 0;
    }
  });
  if (open) throw new Error(`${file}:${open}: private block is not closed`);
  return out.join("\n");
}

// ── Lines and headings ──────────────────────────────────────────────────────

type Line = { text: string; fenced: boolean };

/** Each line, marked when it is inside a code fence (the fence lines included). */
function scan(text: string): Line[] {
  let fence = "";
  return text.split("\n").map((t) => {
    const f = t.match(/^\s{0,3}(`{3,}|~{3,})/)?.[1];
    if (fence) {
      if (f && f[0] === fence[0] && f.length >= fence.length && t.trim() === f) fence = "";
      return { text: t, fenced: true };
    }
    if (f) {
      fence = f;
      return { text: t, fenced: true };
    }
    return { text: t, fenced: false };
  });
}

const HEADING = /^(#{1,6})\s+(.*?)\s*#*\s*$/;
/** A heading's text as the renderer shows it: links read as their text. */
const plain = (s: string) => s.replace(/!?\[([^\]]*)\]\([^)]*\)/g, "$1");

/** The anchors of a text's headings in order, as markdown-render.ts gives them (duplicates get -1, -2). */
function anchors(text: string): string[] {
  const seen = new Map<string, number>();
  const ids: string[] = [];
  for (const l of scan(text)) {
    const m = !l.fenced && l.text.match(HEADING);
    if (!m) continue;
    let id = slugify(plain(m[2])) || "section";
    const n = seen.get(id) ?? 0;
    seen.set(id, n + 1);
    if (n) id = `${id}-${n}`;
    ids.push(id);
  }
  return ids;
}

// ── Pages ───────────────────────────────────────────────────────────────────

type Draft = Omit<DocPage, "summary">;
/** A heading of a source file (by its anchor in that file) and where it ended up. */
type Target = { slug: string; id: string; first: boolean };

/** The pages of `sources`, in sidebar order: overview, the README's guides, then the reference. */
export function splitDocs(sources: DocSource[]): DocPage[] {
  const drafts: Draft[] = [];
  const index = new Map<string, Target>(); // `${file}#${anchor}` → target; `${file}#` → its first page
  const place = (file: string, fileIds: string[], page: Draft) => {
    const ids = anchors(page.text);
    if (fileIds.length !== ids.length) throw new Error(`${file}: heading count changed in ${page.slug || "overview"}`);
    fileIds.forEach((fid, i) => index.set(`${file}#${fid}`, { slug: page.slug, id: ids[i], first: i === 0 }));
    if (!index.has(`${file}#`)) index.set(`${file}#`, { slug: page.slug, id: "", first: true });
    drafts.push(page);
  };

  const clean = sources.map((s) => ({ file: s.file, text: stripPrivate(s.text, s.file) }));
  const readme = clean.find((s) => s.file === README);
  if (readme) {
    const lines = scan(readme.text);
    const fileIds = anchors(readme.text);
    // Cut at each `## ` outside a fence; count the file's headings per part to map their anchors.
    const parts: { lines: Line[]; ids: string[] }[] = [{ lines: [], ids: [] }];
    let h = 0;
    for (const l of lines) {
      const m = !l.fenced && l.text.match(HEADING);
      if (m && m[1].length === 2) parts.push({ lines: [], ids: [] });
      const part = parts[parts.length - 1];
      part.lines.push(l);
      if (m) part.ids.push(fileIds[h++]);
    }
    const [intro, ...sections] = parts;
    const introText = intro.lines.map((l) => l.text).join("\n").trim();
    const title = introText.match(/^#\s+(.+)$/m)?.[1].trim() ?? "Overview";
    place(README, intro.ids, { slug: "", title, group: groupOf(""), text: introText, source: README });
    for (const part of sections) {
      const name = part.lines[0].text.replace(/^##\s+/, "").trim();
      const slug = slugify(plain(name));
      if (SKIP.has(slug)) {
        part.ids.forEach((fid) => index.set(`${README}#${fid}`, { slug: "", id: "", first: true }));
        continue;
      }
      const text = part.lines
        .map((l) => (!l.fenced && /^#{2,6}\s/.test(l.text) ? l.text.slice(1) : l.text))
        .join("\n")
        .trim();
      place(README, part.ids, { slug, title: plain(name), group: groupOf(slug), text, source: README });
    }
  }

  const refs = clean
    .filter((s) => s.file !== README)
    .map((s) => ({ ...s, slug: slugify(s.file.replace(/^.*\//, "").replace(/\.md$/, "")) }))
    .sort((a, b) => a.slug.localeCompare(b.slug));
  for (const s of refs) {
    const text = s.text.trim();
    const title = text.match(/^#\s+(.+)$/m)?.[1].trim() ?? s.slug;
    place(s.file, anchors(text), { slug: s.slug, title: plain(title), group: groupOf(s.slug), text, source: s.file });
  }
  // Pages read in the sidebar's order, so a page's previous and next match it.
  drafts.sort((a, b) => rankOf(a.slug) - rankOf(b.slug));

  const slugs = new Set<string>();
  for (const d of drafts) {
    if (slugs.has(d.slug) || d.slug === "api") throw new Error(`two docs pages would live at ${docUrl(d.slug)}`);
    slugs.add(d.slug);
  }
  const files = new Set(clean.map((s) => s.file));
  return drafts.map((d) => {
    const text = rewriteLinks(d.text, (href) => resolve(href, d, files, index));
    return { ...d, text, summary: summaryOf(text) };
  });
}

// ── Links ───────────────────────────────────────────────────────────────────

/** `path` relative to the directory of `from`, both repository paths. */
function join(from: string, path: string): string {
  const out = from.split("/").slice(0, -1);
  for (const p of path.split("/")) {
    if (p === "..") out.pop();
    else if (p && p !== ".") out.push(p);
  }
  return out.join("/");
}

/** Where `href`, written in `page`'s source, leads on the site; null keeps only the link's text. */
function resolve(href: string, page: Draft, files: Set<string>, index: Map<string, Target>): string | null {
  if (/^https?:\/\//i.test(href)) return href;
  if (/^[A-Za-z][A-Za-z0-9+.-]*:/.test(href) || href.startsWith("//")) return null;
  const hash = href.indexOf("#");
  const path = hash < 0 ? href : href.slice(0, hash);
  const anchor = hash < 0 ? "" : href.slice(hash + 1);
  const file = path ? join(page.source, path) : page.source;
  if (!files.has(file)) return null;
  const t = index.get(`${file}#${anchor}`);
  if (!t) return null;
  if (t.slug === page.slug) return t.first ? "#" : `#${t.id}`;
  return t.first ? docUrl(t.slug) : `${docUrl(t.slug)}#${t.id}`;
}

const LINK = /(!?)\[((?:[^[\]]|\[[^\]]*\])*)\]\(\s*([^)\s]+)(?:\s+"[^"]*")?\s*\)/g;

/** `text` with each link outside code given its new target (`to` returns null to keep only the text). */
export function rewriteLinks(text: string, to: (href: string) => string | null): string {
  return scan(text)
    .map((l) => {
      if (l.fenced) return l.text;
      // Inline code keeps its brackets: only the parts between backtick runs are links.
      return l.text
        .split(/(`+[^`]*`+)/)
        .map((part, i) =>
          i % 2
            ? part
            : part.replace(LINK, (_all, bang: string, label: string, href: string) => {
                const next = to(href);
                if (bang) return next ? `![${label}](${next})` : label;
                return next ? `[${label}](${next})` : label;
              }),
        )
        .join("");
    })
    .join("\n");
}

// ── Summaries ───────────────────────────────────────────────────────────────

/** The first sentence of the paragraph right under a page's title, as plain text; "" when the page opens
 *  with code, a list or a table (a sentence from further down would not say what the page is). */
export function summaryOf(text: string): string {
  const para: string[] = [];
  let titled = false;
  for (const l of scan(text)) {
    const t = l.text.trim();
    if (!titled) {
      if (!l.fenced && /^#\s/.test(t)) titled = true;
      continue;
    }
    if (!t && !para.length) continue;
    const prose = !l.fenced && t && !/^(#|\||[-*+>]\s|\d+[.)]\s|<|!\[)/.test(t);
    if (!prose) break;
    para.push(t);
  }
  const flat = para
    .join(" ")
    .replace(/!?\[([^\]]*)\]\([^)]*\)/g, "$1")
    .replace(/`|\*\*|__/g, "")
    .replace(/\s+/g, " ")
    .trim();
  const first = flat.match(/^.*?[.!?:](?=\s|$)/)?.[0] ?? flat;
  return first.replace(/:$/, ".");
}

// ── For agents ──────────────────────────────────────────────────────────────

/** llms.txt (https://llmstxt.org): what ahto is and where each page's Markdown is. */
export function llmsTxt(pages: DocPage[]): string {
  const overview = pages.find((p) => p.slug === "");
  const list = (group: DocGroup) =>
    pages
      .filter((p) => p.group === group)
      .map((p) => `- [${p.slug ? p.title : "Overview"}](${docMdUrl(p.slug)})${p.summary ? `: ${p.summary}` : ""}`)
      .join("\n");
  const extra: Partial<Record<DocGroup, string[]>> = {
    api: [
      "- [OpenAPI description](/api/openapi.json): every REST route of this gateway, made from its rpcs at run time, with the rpc behind each one (`x-rpc`).",
      "- [API explorer](/docs/api): each route with its parameters and a form that sends a request from the browser.",
      "- [Calls](/api/llms.txt): the gateway's own guide, one line per call, built from its live catalog; [/api/llms-full.txt](/api/llms-full.txt) adds each call's fields, and [/api/agent](/api/agent) is the same as HTML with no JavaScript.",
    ],
  };
  return [
    `# ${overview?.title ?? "ahto"}`,
    "",
    `> ${overview?.summary ?? ""}`,
    "",
    "These are the docs this ahto serves. Each link is the page's Markdown; the address without `.md` opens the same page in the app. Everything in one file: [/llms-full.txt](/llms-full.txt).",
    "",
    ...GROUP_ORDER.flatMap((g) => {
      const body = [list(g), ...(extra[g] ?? [])].filter(Boolean).join("\n");
      return body ? [`## ${GROUP_NAMES[g]}`, "", body, ""] : [];
    }),
  ].join("\n");
}

/** Every page in one Markdown file, in sidebar order. */
export function llmsFull(pages: DocPage[]): string {
  return pages.map((p) => `${p.text}\n\n(From ${docUrl(p.slug)})`).join("\n\n---\n\n") + "\n";
}
