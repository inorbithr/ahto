// Search, as a person asks it (atlas/prd/0002-ahto-ui-code-browser.md, chunk 17): one field that finds files,
// people, repositories and pages by name, and turns the words into plain-language questions that answer in the
// Query lens with their SQL shown. SQL stays the advanced path: typed SQL is offered as "Run this SQL", and
// Home's box has a SQL side. The ⌘K dialog (at the lake and in a repository) and Home's box are all this.
// Written for ahto on 2026-11-24. Symbols, commits, lines of code and (at the lake) files come from the lake's
// Search; a repository's files from FindFiles, people from ListAuthors (no email is ever shown), questions from
// search.ts. While a lake does not serve Search yet, files come from FindFiles in every repository instead.
import { cn } from "@inorbithr/ui/frame/cn";
import { BookOpen, Braces, CircleHelp, File, FolderGit2, GitCommitHorizontal, Hash, Search, TerminalSquare, TextSearch } from "lucide-react";
import { type FormEvent, useId, useMemo, useRef, useState } from "react";
import { formatCode, overviewOf, sqlHref } from "../code-route.ts";
import { call, useLoad } from "../api.ts";
import type { Spec } from "../openapi.ts";
import { hotSpotsOf, latestOf, mergePeople, peopleFrom, peopleOf, type Person, type RepoLake } from "../lake-data.ts";
import { Avatar, KeyHint, Seg, useDebounced, useHashQuery, useMedia } from "../parts.tsx";
import { aboutPerson, countsText, lineAround, looksLikeSql, pathScore, questionsFor, score, searchPlaceholder, splitPath, suggestions, type Count, type Question, type QuestionContext } from "../search.ts";
import { SearchKind, findFiles, listAuthors, search, unserved, type SearchGroup, type SearchHit, type SearchResponse } from "../source.ts";
import { useRepos } from "./code.tsx";
import { CHIP, useLake } from "./lake.tsx";
import { dayText, plural } from "../format.ts";
import { AgentAsk, useAgentAvailability } from "./agent-picker.tsx";
import { type AskMode, askUsed, modeOf, readMode, writeMode } from "../agents.ts";
import { Finder, Hits, shortName, useFind, useHitKeys, type At, type FinderItem, type RailItem } from "./workbench.tsx";

/** Where a search looks: the whole lake, or one repository at `here` (its files first). `pages` are the app's
 *  pages at the lake, the lenses in a repository. */
export type SearchScope = { here?: At; pages: RailItem[] };

/** The questions' context and the repository Query opens at, from the lake: the repository changed last, the
 *  year of its last change and its busiest file. */
export function lakeContext(lake: RepoLake[]): { at: string; ctx: QuestionContext } {
  const last = latestOf(lake, 1)[0];
  const hot = hotSpotsOf(lake, 1)[0];
  return {
    at: last?.repo ?? lake[0]?.repo ?? "",
    ctx: { year: new Date(last?.time || Date.now()).getUTCFullYear(), hot: hot ? { repo: hot.repo, path: hot.path } : undefined },
  };
}

type Hit = FinderItem & { score: number };
type Group = { name: string; hits: Hit[] };

/** What Search is asked: in a repository its files come from FindFiles (at the commit shown, the first ones
 *  when nothing is typed), so it is asked for the rest. People come from ListAuthors with their history. */
const LAKE_KINDS = [SearchKind.FILE, SearchKind.SYMBOL, SearchKind.COMMIT, SearchKind.CODE];
const REPO_KINDS = [SearchKind.SYMBOL, SearchKind.COMMIT, SearchKind.CODE];

/** Search's hits as the finder's, with a score that ranks the group among the others: a symbol by how its name
 *  matches, a commit high when its id starts with the text, a line of code below a name that matches. `refOf`
 *  says how to address the hit's commit (the default branch is "HEAD"). */
function searchHits(group: SearchGroup | undefined, t: string, many: boolean, refOf: (h: SearchHit) => string): Hit[] {
  return (group?.hits ?? []).flatMap((h, i): Hit[] => {
    const end = many ? shortName(h.repo) : undefined;
    const v = h.hit;
    if (v.case === "file") {
      const { name, folder } = splitPath(v.value.path);
      return [{ key: `file:${h.repo}:${v.value.path}`, href: formatCode({ view: "blob", repo: h.repo, ref: refOf(h), path: v.value.path }), icon: <File />, name, sub: folder, end, score: pathScore(v.value.path, t) || 1 }];
    }
    if (v.case === "symbol") {
      const s = v.value;
      const name = s.container ? `${s.container}.${s.name}` : s.name;
      const line = s.startLine > 0 ? { from: s.startLine, to: s.startLine } : undefined;
      return [{
        key: `symbol:${h.repo}:${s.path}:${s.startLine}:${name}`,
        href: formatCode({ view: "blob", repo: h.repo, ref: refOf(h), path: s.path, lines: line }),
        icon: <Braces />,
        name,
        sub: `${s.kind ? `${s.kind} · ` : ""}${s.path}${line ? `:${line.from}` : ""}`,
        end,
        score: Math.max(score(s.name, t), score(name, t) - 5, 30) - i * 0.01,
      }];
    }
    if (v.case === "commitHit") {
      const c = v.value;
      const time = c.authorTime ? Number(c.authorTime.seconds) * 1000 : 0;
      return [{
        key: `commit:${h.repo}:${c.oid}`,
        href: formatCode({ view: "commit", repo: h.repo, id: c.oid }),
        icon: <GitCommitHorizontal />,
        name: c.subject || c.oid.slice(0, 7),
        sub: [c.oid.slice(0, 7), c.authorName, time ? dayText(time) : ""].filter(Boolean).join(" · "),
        end,
        score: (c.oid.startsWith(t.toLowerCase()) && t.length >= 4 ? 90 : 35) - i * 0.01,
      }];
    }
    if (v.case === "code") {
      const c = v.value;
      return [{
        key: `code:${h.repo}:${c.path}:${c.line}`,
        href: formatCode({ view: "blob", repo: h.repo, ref: refOf(h), path: c.path, lines: { from: c.line, to: c.line } }),
        icon: <TextSearch />,
        name: lineAround(c.text, c.ranges[0]?.start),
        mono: true,
        end: `${many ? `${shortName(h.repo)} · ` : ""}${splitPath(c.path).name}:${c.line}`,
        score: 25 - i * 0.01,
      }];
    }
    return [];
  });
}

const questionHit = (at: string, q: Question): Hit => ({
  key: `q:${q.key}`,
  href: sqlHref(at, q.sql),
  icon: <CircleHelp />,
  name: q.label,
  end: "Query",
  score: q.score,
});

const personHit = (at: string, p: Person, sc: number): Hit => ({
  key: `person:${p.name}`,
  href: sqlHref(p.repo ?? at, aboutPerson(p.name, p.names)[0]!.sql),
  icon: <Avatar name={p.name} size={16} />,
  name: p.name,
  sub: `${p.profile ? `${p.profile.login} · ` : ""}${plural(p.commits, "commit")}${p.last ? ` · last ${dayText(p.last)}` : ""}`,
  score: sc,
});

/** The hits for `text`, in groups: typed SQL alone; nothing typed, the questions to try, then the files (in a
 *  repository) and the places; else every group that matched, the best group first. */
export function useSearch(text: string, scope: SearchScope) {
  const t = text.trim();
  const q = useDebounced(t);
  const here = scope.here;
  const lake = useLake();
  const repos = useRepos();
  // In a repository: its files (the first ones when nothing is typed) and its people.
  const repoFiles = useFind(here ?? { repo: "", ref: "", path: "", commit: "" }, here ? t : "", here ? 30 : 0);
  const repoPeople = useLoad(
    () =>
      here?.commit
        ? listAuthors(here.repo, here.commit).then((r) => mergePeople(peopleFrom(r)), (e: unknown) => (unserved(e) ? null : Promise.reject(e)))
        : Promise.resolve(null),
    `${here?.repo}\u0000${here?.commit}\u0000people`,
  );
  // Search: symbols, commits and lines of code (and the files, at the lake). Null while there are no words,
  // "unserved" while the lake does not serve it yet.
  const searched = useLoad(
    (signal): Promise<SearchResponse | "unserved" | null> =>
      q && !looksLikeSql(q)
        ? search(q, here?.repo ?? "", here ? REPO_KINDS : LAKE_KINDS, 8, signal).catch((e: unknown) => (unserved(e) ? ("unserved" as const) : Promise.reject(e)))
        : Promise.resolve(null),
    `${here?.repo ?? ""}\u0000${q}\u0000search`,
  );
  // The last answer stays up while the next words are asked, so the hits do not blink as one types.
  const answer = searched.data && searched.data !== "unserved" ? searched.data : null;
  // At the lake without Search: the files whose path holds the words, in every repository at its default branch.
  const heads = (lake.data ?? []).filter((r) => r.commit).map((r) => [r.repo, r.commit] as const);
  const fallback = !here && searched.data === "unserved";
  const lakeFiles = useLoad(
    () =>
      fallback && q && !looksLikeSql(q)
        ? Promise.all(
            heads.map(([repo, commit]) =>
              findFiles(repo, commit, q, 8).then(
                (r) => ({ files: r.files.map((f) => ({ repo, path: f.path })), total: Number(r.total) }),
                () => ({ files: [], total: 0 }),
              ),
            ),
          )
        : Promise.resolve([]),
    `${fallback ? heads.flat().join("\u0000") : ""}\u0000${q}\u0000lake-files`,
  );
  // The docs' pages, headings and API operations (docs-index.ts), loaded once words are first typed: the pages
  // and the index come with the docs' own code, the operations from this gateway's OpenAPI document.
  const asked = useRef(false);
  if (t && !looksLikeSql(t)) asked.current = true;
  const docs = useLoad(
    (signal) =>
      asked.current
        ? Promise.all([
            import("virtual:ahto-docs"),
            import("../docs-index.ts"),
            call<Spec>("/openapi.json", { signal }).catch(() => null),
          ]).then(([v, m, spec]) => ({ index: m.docsIndex(v.pages, spec), find: m.findDocs }))
        : Promise.resolve(null),
    asked.current ? "docs-index" : "",
  );

  return useMemo(() => {
    const ctxBase = lake.data ? lakeContext(lake.data) : { at: here?.repo ?? "", ctx: { year: new Date().getUTCFullYear() } };
    const at = here?.repo ?? ctxBase.at;
    const people = here ? repoPeople.data : lake.data ? peopleOf(lake.data) : null;
    const ctx: QuestionContext = here
      ? { year: new Date(Math.max(0, ...(people ?? []).map((p) => p.last ?? 0)) || Date.now()).getUTCFullYear() }
      : ctxBase.ctx;
    const many = (lake.data?.length ?? 0) > 1;
    const searching = !!t && (t !== q || searched.loading || (here ? repoFiles.loading : fallback && (lakeFiles.loading || !lake.data)));

    if (looksLikeSql(t)) {
      return {
        hits: [{ key: "sql", href: sqlHref(at, t), icon: <TerminalSquare />, name: "Run this SQL in Query", sub: t, end: "↵", group: "SQL" }] as FinderItem[],
        searching: false,
        counts: [] as Count[],
        at,
        error: null as string | null,
      };
    }

    // A hit at a repository's default branch opens at HEAD; one at the commit shown, at its ref.
    const headOf = new Map((lake.data ?? []).map((r) => [r.repo, r.commit]));
    const refOf = (h: SearchHit) => (here?.repo === h.repo && here.commit === h.commit ? here.ref || "HEAD" : headOf.get(h.repo) === h.commit || !h.commit ? "HEAD" : h.commit);
    const groupOf = (k: SearchKind) => answer?.groups.find((g) => g.kind === k);
    const countOf = (k: SearchKind, one: string, many?: string): Count => ({ n: Number(groupOf(k)?.total ?? 0), more: !!groupOf(k)?.more, one, many });

    const files: { repo: string; path: string }[] = here
      ? (repoFiles.data?.files ?? []).map((f) => ({ repo: here.repo, path: f.path }))
      : (lakeFiles.data ?? []).flatMap((r) => r.files);
    const fileHits: Hit[] = (
      !here && answer
        ? searchHits(groupOf(SearchKind.FILE), t, many, refOf)
        : files.map((f) => {
            const { name, folder } = splitPath(f.path);
            return {
              key: `file:${f.repo}:${f.path}`,
              href: formatCode({ view: "blob", repo: f.repo, ref: (here?.repo === f.repo && here.ref) || "HEAD", path: f.path }),
              icon: <File />,
              name,
              sub: folder,
              end: !here && many ? shortName(f.repo) : undefined,
              score: t ? pathScore(f.path, t) || 1 : 1,
            };
          })
    )
      .sort((a, b) => b.score - a.score)
      .slice(0, here ? (t ? 30 : 12) : 8);
    const symbolHits = t ? searchHits(groupOf(SearchKind.SYMBOL), t, !here && many, refOf) : [];
    const commitHits = t ? searchHits(groupOf(SearchKind.COMMIT), t, !here && many, refOf) : [];
    const codeHits = t ? searchHits(groupOf(SearchKind.CODE), t, !here && many, refOf) : [];

    const allRepos = repos.data ?? [];
    const repoHits: Hit[] = allRepos
      .filter((r) => r.name !== here?.repo)
      .map((r) => ({
        key: `repo:${r.name}`,
        href: overviewOf(r.name),
        icon: <FolderGit2 />,
        name: shortName(r.name),
        sub: "repository",
        score: t ? Math.max(score(shortName(r.name), t), score(r.name, t) - 10, 0) : 1,
      }))
      .filter((h) => h.score > 0)
      .sort((a, b) => b.score - a.score);

    const pageHits: Hit[] = scope.pages
      .map((p) => ({
        key: `page:${p.href}`,
        href: p.href,
        icon: p.icon,
        name: p.label,
        sub: here ? "lens" : "page",
        score: t ? score(p.label, t) : 1,
      }))
      .filter((h) => h.score > 0);

    const peopleHits: Hit[] = t
      ? (people ?? [])
          .filter((p) => p.name.trim())
          .map((p) => personHit(at, p, Math.max(score(p.name, t), p.profile ? score(p.profile.login, t) : 0)))
          .filter((h) => h.score > 0)
          .sort((a, b) => b.score - a.score)
          .slice(0, 5)
      : [];

    const docHits: Hit[] =
      t && docs.data
        ? docs.data.find(docs.data.index, t).map((d) => ({
            key: `doc:${d.href}`,
            href: d.href,
            icon: d.kind === "op" ? <Braces /> : d.kind === "heading" ? <Hash /> : <BookOpen />,
            name: d.title,
            sub: d.where,
            end: d.kind === "op" ? "API" : d.kind === "heading" ? "section" : "guide",
            score: d.score,
          }))
        : [];

    const asked = t
      ? questionsFor(t, {
          ...ctx,
          people: peopleHits.map((h) => h.name),
          files: fileHits.filter((h) => h.score >= 60).map((h) => ({ repo: h.key.split(":")[1]!, path: h.key.slice(h.key.indexOf(":", 5) + 1) })),
        })
      : suggestions(ctx, here ? 3 : 4);
    const questionHits = asked.slice(0, t ? 5 : 4).map((x) => questionHit(at, x));

    let groups: Group[];
    if (!t)
      groups = here
        ? [
            { name: `Files in ${shortName(here.repo)}`, hits: fileHits },
            { name: "Ask the lake", hits: questionHits },
            { name: "Lenses", hits: pageHits },
            { name: "Other repositories", hits: repoHits },
          ]
        : [
            { name: "Ask the lake", hits: questionHits },
            { name: "Repositories", hits: repoHits },
            { name: "Pages", hits: pageHits },
          ];
    else {
      const order = [
        { name: here ? `Files in ${shortName(here.repo)}` : "Files", hits: fileHits },
        { name: "Symbols", hits: symbolHits },
        { name: "People", hits: peopleHits },
        { name: "Commits", hits: commitHits },
        { name: "Code", hits: codeHits },
        { name: here ? "Other repositories" : "Repositories", hits: repoHits.slice(0, 5) },
        { name: "Ask the lake", hits: questionHits },
        { name: here ? "Lenses" : "Pages", hits: pageHits.slice(0, 4) },
        { name: "Docs", hits: docHits },
      ];
      const top = (g: Group) => Math.max(0, ...g.hits.map((h) => h.score));
      groups = order.map((g, i) => ({ g, i })).sort((a, b) => top(b.g) - top(a.g) || a.i - b.i).map((x) => x.g);
    }
    const hits: FinderItem[] = groups.flatMap((g) => g.hits.map(({ score: _s, ...h }) => ({ ...h, group: g.name })));
    const files$: Count = here
      ? { n: Number(repoFiles.data?.total ?? 0), more: false, one: "file" }
      : answer
        ? countOf(SearchKind.FILE, "file")
        : { n: (lakeFiles.data ?? []).reduce((n, r) => n + r.total, 0), more: false, one: "file" };
    const counts: Count[] = t
      ? [files$, countOf(SearchKind.SYMBOL, "symbol"), countOf(SearchKind.COMMIT, "commit"), countOf(SearchKind.CODE, "line")].filter((c) => c.n > 0)
      : [];
    const error = (here ? repoFiles.error : lake.error) ?? searched.error ?? null;
    return { hits, searching, counts, at, error };
  }, [t, q, here, scope.pages, lake.data, lake.error, repos.data, repoFiles.data, repoFiles.loading, repoFiles.error, repoPeople.data, lakeFiles.data, lakeFiles.loading, fallback, answer, docs.data, searched.loading, searched.error]);
}

/** The line under the hits: what is still being read, how many of each kind matched, and the keys. */
function footerOf(text: string, s: ReturnType<typeof useSearch>, here?: At) {
  const t = text.trim();
  const counted = countsText(s.counts);
  const parts = [
    s.error ?? "",
    s.searching ? "Searching…" : t && !s.hits.length ? "Nothing matches" : "",
    t && !looksLikeSql(t) && counted ? `${counted}${here ? "" : " across the lake"}` : "",
    "↑↓ move · ↵ open · esc close",
  ];
  return parts.filter(Boolean).join(" · ");
}

/** ⌘K: search the lake, or the repository at `scope.here`. */
export function SearchDialog({ scope, onClose }: { scope: SearchScope; onClose: () => void }) {
  const [text, setText] = useState("");
  const s = useSearch(text, scope);
  return (
    <Finder
      label="Search"
      placeholder={scope.here ? `Search ${shortName(scope.here.repo)}: files, people, or ask a question` : "Search files, people and repositories, or ask a question"}
      text={text}
      setText={setText}
      items={s.hits}
      onClose={onClose}
      footer={footerOf(text, s, scope.here)}
    />
  );
}

const NO_PAGES: RailItem[] = [];
const FIELD = "bg-background focus-within:border-foreground/40 focus-within:ring-ring/30 flex h-[48px] items-center gap-2.5 rounded-lg border px-3.5 focus-within:ring-3";

/** Home's search box: plain words find files, people and repositories and become questions; the SQL side runs a
 *  SELECT in Query; with `ask`, a third side asks a coding agent (Home's ask bar). Results open under the field;
 *  the questions to try sit below it. */
export function LakeSearch({ lake, className }: { lake: RepoLake[]; className?: string }) {
  const { canAsk } = useAgentAvailability();
  const narrow = useMedia("(max-width: 39.99rem)");
  // Until a person focuses or types in the card, the sides follow what is known; after that the answer of that
  // moment is kept, so the card never swaps sides under their hands.
  const [frozen, setFrozen] = useState<boolean>();
  const askNow = askUsed(frozen, canAsk);
  const { params, set } = useHashQuery();
  // The address (`?mode=` in the hash, so Back and Forward step through the sides), then the last used side, then
  // Agent when it can be asked. null while that is still being read: the card draws its frame and no side.
  const mode = modeOf(askNow, params.get("mode") ?? "", readMode());
  const ask = askNow === true;
  const setMode = (m: AskMode) => {
    writeMode(m);
    set({ mode: m }, true);
  };
  const [seed, setSeed] = useState({ text: "", n: 0 });
  const [text, setText] = useState("");
  const [sql, setSql] = useState("");
  const [open, setOpen] = useState(false);
  const id = useId();
  const scope = useMemo(() => ({ pages: NO_PAGES }), []);
  const s = useSearch(mode === "search" ? text : "", scope);
  const shown = open && mode === "search" && !!text.trim();
  const { at, setAt, onKey } = useHitKeys(shown ? s.hits : []);
  const { at: repo, ctx } = lakeContext(lake);
  const run = (e: FormEvent) => {
    e.preventDefault();
    if (mode === "sql" && sql.trim()) location.hash = sqlHref(repo, sql.trim()).replace(/^#/, "");
  };
  return (
    <form onSubmit={run} onFocusCapture={() => frozen === undefined && setFrozen(canAsk ?? false)} className={cn("bg-card flex flex-col gap-3 rounded-xl border px-[18px] py-4", className)} role="search">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="text-[14px] font-semibold">{mode === null ? "Ask the lake" : mode === "search" ? "Search the lake" : mode === "sql" ? "Ask the lake in SQL" : "Ask a coding agent"}</span>
        {mode === null ? null : <Seg
          value={mode}
          onChange={setMode}
          label="How to ask"
          options={[
            ...(ask ? [["agent", "Agent"] as [AskMode, string]] : []),
            ["search", "Search"],
            ["sql", "SQL"],
          ]}
        />}
      </div>
      {mode === null ? (
        <div className={cn(FIELD, "opacity-60")} aria-busy="true" aria-label="Loading" />
      ) : mode === "agent" ? (
        <AgentAsk seed={seed} />
      ) : mode === "search" ? (
        <div className="relative">
          <label className={FIELD}>
            <Search className="text-muted-foreground size-[18px] shrink-0" />
            <input
              value={text}
              onChange={(e) => {
                setText(e.target.value);
                setOpen(true);
              }}
              onFocus={() => setOpen(true)}
              onBlur={() => setOpen(false)}
              onKeyDown={(e) => {
                if (e.key === "Escape") {
                  if (text) setText("");
                  else (e.target as HTMLInputElement).blur();
                } else onKey(e);
              }}
              placeholder={searchPlaceholder(narrow)}
              aria-label="Search the lake"
              role="combobox"
              aria-expanded={shown}
              aria-controls={id}
              aria-activedescendant={shown && s.hits[at] ? `${id}-${at}` : undefined}
              autoComplete="off"
              className="min-w-0 flex-1 self-stretch bg-transparent text-[14.5px] outline-none"
            />
            {s.searching && shown ? <span className="text-muted-foreground shrink-0 font-mono text-[10.5px]">searching…</span> : null}
          </label>
          {shown ? (
            // Pressing in the list keeps the field focused, so the click lands on the link.
            <div className="bg-background absolute inset-x-0 top-[calc(100%+6px)] z-30 overflow-hidden rounded-xl border shadow-lg" onPointerDown={(e) => e.preventDefault()}>
              {s.hits.length ? (
                <Hits id={id} hits={s.hits} at={at} setAt={setAt} q={text} className="max-h-[min(60vh,440px)]" />
              ) : (
                <p className="text-muted-foreground px-3 py-3 text-[13px]">{s.searching ? "Searching…" : `Nothing in the lake matches “${text.trim()}”.`}</p>
              )}
              <p className="text-muted-foreground border-t px-3 py-1.5 font-mono text-[10.5px]">{footerOf(text, s)}</p>
            </div>
          ) : null}
        </div>
      ) : (
        <label className={FIELD}>
          <TerminalSquare className="size-[18px] shrink-0 text-[var(--brand-amber)]" />
          <input
            value={sql}
            onChange={(e) => setSql(e.target.value)}
            placeholder="SELECT author_name, count(*) FROM commits GROUP BY 1 ORDER BY 2 DESC"
            aria-label="Ask the lake in SQL"
            autoComplete="off"
            spellCheck={false}
            className="min-w-0 flex-1 self-stretch bg-transparent font-mono text-[13px] outline-none"
          />
          <KeyHint combo="↩" />
        </label>
      )}
      <div className={cn("flex flex-wrap items-center gap-2", mode === null && "invisible")} aria-hidden={mode === null}>
        <span className="text-muted-foreground mr-0.5 text-[12px]">{mode === "sql" ? "Start from a question" : "Try asking"}</span>
        {suggestions(ctx).map((x) =>
          mode === "agent" ? (
            <button key={x.key} type="button" title={x.label} onClick={() => setSeed((s) => ({ text: x.label, n: s.n + 1 }))} className={cn(CHIP, "max-w-full min-w-0")}>
              <span className="truncate">{x.label}</span>
            </button>
          ) : (
            <a key={x.key} href={sqlHref(repo, x.sql)} title={x.label} className={cn(CHIP, "max-w-full min-w-0")}>
              <span className="truncate">{x.label}</span>
            </a>
          ),
        )}
        {mode === "sql" ? (
          <a href={formatCode({ view: "query", repo, ref: "", path: "" })} className="text-muted-foreground hover:text-foreground ml-auto text-[12px]">
            The tables, in Query
          </a>
        ) : null}
      </div>
    </form>
  );
}
