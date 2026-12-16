// The code browser's routes under `#/code` (atlas/prd/0002-ahto-ui-code-browser.md, "URL scheme").
// Written for ahto on 2026-11-23. Pure, so test/code-route.test.ts checks them on their own.
//
//   #/code                               the repositories
//   #/code/<repo>                        the repository's overview at the default branch
//   #/code/<repo>/<lens>/<ref>/<path>    a workbench lens: overview, city, security, query, canvas
//   #/code/<repo>/tree/<ref>/<path>      a folder
//   #/code/<repo>/blob/<ref>/<path>#L10  a file, lines 10 or 10-20 selected
//   #/code/<repo>/commits/<ref>/<path>   the history of a path
//   #/code/<repo>/commit/<id>            one commit
//
// <repo> and <ref> are one URI-encoded segment each (github.com%2Fgolang%2Fexample, feature%2Fx), so a
// slash in either never reads as part of the path. Each path segment is encoded on its own.

/** Selected lines, 1-based and inclusive; `from` is never after `to`. */
export type Lines = { from: number; to: number };

/** The workbench lenses that are not the code browser's own views (atlas/prd/0002, "Developer workbench"). */
export const LENSES = ["overview", "city", "security", "query", "canvas"] as const;
export type Lens = (typeof LENSES)[number];

/** A file's route may carry `vs`, the commit its changes are shown against (`?vs=<id>`, or `<id>^` for that
 *  commit's first parent): the file page then shows the before and after (chunk 21). */
export type CodeRoute =
  | { view: "repos" }
  | { view: "tree" | "blob" | "commits" | Lens; repo: string; ref: string; path: string; lines?: Lines; vs?: string }
  | { view: "commit"; repo: string; id: string };

/** A `vs` the file page can read: a full commit id, or one followed by `^` (its first parent). */
export const isBase = (s: string) => isCommitId(s.endsWith("^") ? s.slice(0, -1) : s);

/** A route at a repository, with a ref and a path. */
export type AtRoute = Extract<CodeRoute, { ref: string }>;

const VIEWS = new Set<string>(["tree", "blob", "commits", "commit", ...LENSES]);

function decode(s: string): string | null {
  try {
    return decodeURIComponent(s);
  } catch {
    return null;
  }
}

/** `L10` or `L10-L20` (also `L10-20`); anything else is no selection. */
export function parseLines(s: string): Lines | undefined {
  const m = /^L(\d+)(?:-L?(\d+))?$/.exec(s);
  if (!m) return undefined;
  const a = Number(m[1]);
  const b = m[2] ? Number(m[2]) : a;
  if (a < 1 || b < 1) return undefined;
  return { from: Math.min(a, b), to: Math.max(a, b) };
}

export const formatLines = (l: Lines) => (l.from === l.to ? `L${l.from}` : `L${l.from}-L${l.to}`);

/** What follows `#/code/` in the address (the query already cut off, and given as `query`); null when it is
 *  not a code route. */
export function parseCode(rest: string, query = ""): CodeRoute | null {
  const [main, anchor = ""] = rest.split("#", 2);
  const segs = main.split("/").filter((s) => s !== "");
  if (!segs.length) return { view: "repos" };
  const parts = segs.map(decode);
  if (parts.some((p) => p == null)) return null;
  const [repo, view, ref, ...path] = parts as string[];
  if (!repo) return null;
  if (view == null) return { view: "overview", repo, ref: "", path: "" };
  if (!VIEWS.has(view) || ref == null) return null;
  if (view === "commit") return path.length ? null : { view, repo, id: ref };
  const r = { view: view as AtRoute["view"], repo, ref, path: path.join("/") };
  if (view === "blob" && !r.path) return null;
  if (view !== "blob") return r;
  const lines = parseLines(anchor);
  const vs = new URLSearchParams(query).get("vs") ?? "";
  return { ...r, ...(lines && { lines }), ...(isBase(vs) && { vs }) };
}

const enc = encodeURIComponent;
const encPath = (p: string) => p.split("/").filter(Boolean).map(enc).join("/");

/** The `#/code/...` address of a route. The overview at the default branch's root is just `#/code/<repo>`. */
export function formatCode(r: CodeRoute): string {
  if (r.view === "repos") return "#/code";
  if (r.view === "commit") return `#/code/${enc(r.repo)}/commit/${enc(r.id)}`;
  if (r.view === "overview" && !r.ref && !r.path) return `#/code/${enc(r.repo)}`;
  const path = encPath(r.path);
  const lines = r.view === "blob" && r.lines ? `#${formatLines(r.lines)}` : "";
  const vs = r.view === "blob" && r.vs ? `?vs=${enc(r.vs)}` : "";
  return `#/code/${enc(r.repo)}/${r.view}/${enc(r.ref || "HEAD")}${path ? `/${path}` : ""}${vs}${lines}`;
}

/** A repository's Overview at its default branch: where a repository name leads. */
export const overviewOf = (repo: string) => formatCode({ view: "overview", repo, ref: "", path: "" });

/** Where the repository picker leads from the page at `hash` when `repo` is picked: the same lens (and its
 *  tab) in that repository at its default branch, so a switch on Security stays on Security. A folder or a
 *  file opens the new repository's root folder, a commit or a history its history; the path, the ref and
 *  the lens's filters and open record belong to the old repository and are dropped. Anywhere else, the
 *  Overview. */
export function switchRepoHref(hash: string, repo: string): string {
  const m = /^#\/code\/([^?]*)(?:\?(.*))?$/.exec(hash);
  const r = m ? parseCode(m[1], m[2] ?? "") : null;
  if (!r || r.view === "repos" || r.view === "overview") return overviewOf(repo);
  const view = r.view === "commit" ? "commits" : r.view === "blob" ? "tree" : r.view;
  const href = formatCode({ view, repo, ref: "", path: "" });
  const tab = (LENSES as readonly string[]).includes(view) ? queryOf(hash, "tab") : null;
  return tab ? withQuery(href, { tab }) : href;
}

/** The page at `r` with the repository named `repo` instead, the query `query` kept (a lens's tab, filters and
 *  open record) beside what the address itself holds (a file's `vs` and lines). For a link that names the
 *  repository by its id, sent on to the name the lake shows. */
export function renamedHref(r: CodeRoute, repo: string, query: string): string {
  const href = r.view === "repos" ? "#/code" : formatCode({ ...r, repo });
  const cut = href.indexOf("#", 1);
  const [page, lines] = cut < 0 ? [href, ""] : [href.slice(0, cut), href.slice(cut)];
  const own = new URLSearchParams(page.split("?")[1] ?? "");
  const kept = [...new URLSearchParams(query)].filter(([k]) => !own.has(k));
  return withQuery(page, Object.fromEntries(kept)) + lines;
}

/** Where a relative href in the repository file `file` points, as forges read it: from the file's folder, or
 *  from the root with a leading `/`. `dir` when it names a folder (a trailing `/`, or the root); `frag` is what
 *  follows `#`. Null for anything else: a scheme, `//host`, `#anchor`, an empty href, bad escapes, or a path
 *  above the root. */
export function repoPathOf(file: string, href: string): { path: string; dir: boolean; frag: string } | null {
  if (!href || /^[a-z][a-z0-9+.-]*:|^\/\/|^#/i.test(href)) return null;
  const [, raw = "", frag = ""] = /^([^?#]*)(?:\?[^#]*)?(?:#(.*))?$/.exec(href) ?? [];
  const rel = decode(raw);
  if (!rel) return null;
  const segs = rel.startsWith("/") ? [] : file.split("/").slice(0, -1);
  for (const s of rel.split("/")) {
    if (s === "..") {
      if (!segs.length) return null;
      segs.pop();
    } else if (s && s !== ".") segs.push(s);
  }
  const path = segs.join("/");
  return { path, dir: !path || /\/$|(^|\/)\.{1,2}$/.test(rel), frag };
}

/** A relative link in a repository's Markdown file (`hello/`, `../go.mod`, `/LICENSE#L3`) as the code browser
 *  address it means, at the same ref (`repoPathOf`); a folder opens as a tree, a file as a blob. */
export function repoLinkOf(repo: string, ref: string, file: string) {
  return (href: string): string | null => {
    const at = repoPathOf(file, href);
    if (!at) return null;
    return at.dir ? formatCode({ view: "tree", repo, ref, path: at.path }) : formatCode({ view: "blob", repo, ref, path: at.path, lines: parseLines(at.frag) });
  };
}

/** The Query lens with `sql` in its box, run as it opens (Home's example questions). */
export const sqlHref =(repo: string, sql: string) =>
  `${formatCode({ view: "query", repo, ref: "", path: "" })}?sql=${encodeURIComponent(sql)}`;

/** The SQL a `sqlHref` carries, from a hash such as `#/code/r/query/HEAD?sql=…`. */
export const sqlOf = (hash: string) => new URLSearchParams(hash.split("?")[1] ?? "").get("sql");

/** The Overview of `path` with one month picked (`?month=2024-03`, the UTC month that starts at `month`),
 *  or with none when `month` is null. Where a month in "When the work happened" or the time bar leads. */
export const monthHref = (repo: string, ref: string, path: string, month: number | null) =>
  withMonth(formatCode({ view: "overview", repo, ref: path && !ref ? "HEAD" : ref, path }), month);

/** `hash` with its query replaced by `?month=YYYY-MM` (UTC), or by nothing when `month` is null. */
export const withMonth = (hash: string, month: number | null) =>
  `${hash.split("?")[0]}${month === null ? "" : `?month=${new Date(month).toISOString().slice(0, 7)}`}`;

/** The month a `monthHref` carries, as the UTC time it starts; null when there is none or it is not a month. */
export function monthOf(hash: string): number | null {
  const m = /^(\d{4})-(\d{2})$/.exec(new URLSearchParams(hash.split("?")[1] ?? "").get("month") ?? "");
  return m && +m[2] >= 1 && +m[2] <= 12 ? Date.UTC(+m[1], +m[2] - 1, 1) : null;
}

/** One value from a hash's query (`#/code/r/security/HEAD?tab=advisories&id=GO-2025-1` → `queryOf(h, "tab")`). */
export const queryOf = (hash: string, key: string) => new URLSearchParams(hash.split("?")[1] ?? "").get(key);

/** `hash` with these query values set (null or "" removes one), the others kept in their order. Where a lens's
 *  tab, filters and open record live, so a link or a reload lands on the same view. */
export function withQuery(hash: string, patch: Record<string, string | null | undefined>): string {
  const [path, query = ""] = hash.split("?");
  const q = new URLSearchParams(query);
  for (const [k, v] of Object.entries(patch)) if (v === null || v === undefined || v === "") q.delete(k);
  else q.set(k, v);
  const s = q.toString();
  return s ? `${path}?${s}` : path;
}

/** The repository overview's tabs, each its own address (`?tab=`): Overview is no parameter, the others a slug. The
 *  same `?tab=` the Security lens uses for its own tabs, read with `withQuery`; no second scheme. */
export const OVERVIEW_TABS = ["Overview", "Activity", "Hot spots", "People", "Security"] as const;
export type OverviewTab = (typeof OVERVIEW_TABS)[number];
const OVERVIEW_SLUG: Record<OverviewTab, string | null> = { Overview: null, Activity: "activity", "Hot spots": "hotspots", People: "people", Security: "security" };

/** The overview tab the address at `hash` names (Overview for none or an unknown one). */
export function overviewTabAt(hash: string): OverviewTab {
  const t = new URLSearchParams(hash.split("?")[1] ?? "").get("tab");
  return OVERVIEW_TABS.find((k) => OVERVIEW_SLUG[k] === t && t !== null) ?? "Overview";
}

/** The address of `hash` with the overview tab `tab` (the other query values stay). */
export const overviewTabHref = (hash: string, tab: OverviewTab) => withQuery(hash, { tab: OVERVIEW_SLUG[tab] });

/** `refs/heads/main` is `main`, `refs/tags/v1` is `v1`; a full commit id is cut to 12. */
export function shortRef(ref: string): string {
  if (isCommitId(ref)) return ref.slice(0, 12);
  return ref.replace(/^refs\/(heads|tags)\//, "");
}

/** A full SHA-1 (40) or SHA-256 (64) object id, which needs no Resolve. */
export const isCommitId = (s: string) => /^[0-9a-f]{40}$|^[0-9a-f]{64}$/.test(s);

/** `text` cut into its words and its full commit ids (`id` is set on those): an error that names a commit can show
 *  it as `shortRef` (12 characters) with the whole id in a title. */
export function splitCommitIds(text: string): { text: string; id?: string }[] {
  return text
    .split(/\b([0-9a-f]{64}|[0-9a-f]{40})\b/)
    .map((t, i) => (i % 2 ? { text: shortRef(t), id: t } : { text: t }))
    .filter((p) => p.text);
}

/** The folders above a path, root first: "a/b/c" gives ["", "a", "a/b"]. */
export function parentsOf(path: string): string[] {
  const segs = path.split("/").filter(Boolean);
  return ["", ...segs.slice(0, -1).map((_, i) => segs.slice(0, i + 1).join("/"))];
}

/** A click on line `n`: that line alone, or with `extend` (shift) the range from the current selection's
 *  start to `n`, as forges do. */
export function pickLines(cur: Lines | undefined, n: number, extend: boolean): Lines {
  if (!extend || !cur) return { from: n, to: n };
  return { from: Math.min(cur.from, n), to: Math.max(cur.from, n) };
}
