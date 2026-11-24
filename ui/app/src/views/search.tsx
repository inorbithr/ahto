// Search, as a person asks it (atlas/prd/0002-ahto-ui-code-browser.md, chunk 17): one field that finds files,
// people, repositories and pages by name, and turns the words into plain-language questions that answer in the
// Query lens with their SQL shown. SQL stays the advanced path: typed SQL is offered as "Run this SQL", and
// Home's box has a SQL side. The ⌘K dialog (at the lake and in a repository) and Home's box are all this.
// Written for ahto on 2026-11-24. Files come from FindFiles, people from ListAuthors (no email is ever shown),
// questions from search.ts. Symbols and text inside files come with the lake's Search call (asked of the backend).
import { cn } from "@inorbithr/ui/frame/cn";
import { CircleHelp, File, FolderGit2, Search, TerminalSquare } from "lucide-react";
import { type FormEvent, useEffect, useId, useMemo, useState } from "react";
import { formatCode, overviewOf, sqlHref } from "../code-route.ts";
import { useLoad } from "../api.ts";
import { hotSpotsOf, latestOf, mergePeople, peopleFrom, peopleOf, type Person, type RepoLake } from "../lake-data.ts";
import { Avatar } from "../parts.tsx";
import { aboutPerson, looksLikeSql, pathScore, questionsFor, score, splitPath, suggestions, type Question, type QuestionContext } from "../search.ts";
import { findFiles, listAuthors, listRepositories, unserved } from "../source.ts";
import { useSourceLoad } from "./code.tsx";
import { CHIP, Seg, plural, useLake } from "./lake.tsx";
import { Finder, Hits, dayText, shortName, useFind, useHitKeys, type At, type FinderItem, type RailItem } from "./workbench.tsx";

/** Where a search looks: the whole lake, or one repository at `here` (its files first). `pages` are the app's
 *  pages at the lake, the lenses in a repository. */
export type SearchScope = { here?: At; pages: RailItem[] };

/** What was typed, `ms` after the typing stops. */
function useDebounced(text: string, ms = 200) {
  const [v, setV] = useState(text);
  useEffect(() => {
    const t = setTimeout(() => setV(text), ms);
    return () => clearTimeout(t);
  }, [text, ms]);
  return v;
}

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
  href: sqlHref(at, aboutPerson(p.name)[0]!.sql),
  icon: <Avatar name={p.name} size={16} />,
  name: p.name,
  sub: `${plural(p.commits, "commit")}${p.last ? ` · last ${dayText(p.last)}` : ""}`,
  score: sc,
});

/** The hits for `text`, in groups: typed SQL alone; nothing typed, the questions to try, then the files (in a
 *  repository) and the places; else every group that matched, the best group first. */
export function useSearch(text: string, scope: SearchScope) {
  const t = text.trim();
  const q = useDebounced(t);
  const here = scope.here;
  const lake = useLake();
  const repos = useSourceLoad(listRepositories, "repos");
  // In a repository: its files (the first ones when nothing is typed) and its people.
  const repoFiles = useFind(here ?? { repo: "", ref: "", path: "", commit: "" }, here ? t : "", here ? 30 : 0);
  const repoPeople = useLoad(
    () =>
      here?.commit
        ? listAuthors(here.repo, here.commit).then((r) => mergePeople(peopleFrom(r)), (e: unknown) => (unserved(e) ? null : Promise.reject(e)))
        : Promise.resolve(null),
    `${here?.repo}\u0000${here?.commit}\u0000people`,
  );
  // At the lake: the files whose path holds the words, in every repository at its default branch.
  const heads = (lake.data ?? []).filter((r) => r.commit).map((r) => [r.repo, r.commit] as const);
  const lakeFiles = useLoad(
    () =>
      !here && q && !looksLikeSql(q)
        ? Promise.all(
            heads.map(([repo, commit]) =>
              findFiles(repo, commit, q, 8).then(
                (r) => ({ files: r.files.map((f) => ({ repo, path: f.path })), total: Number(r.total) }),
                () => ({ files: [], total: 0 }),
              ),
            ),
          )
        : Promise.resolve([]),
    `${here ? "" : heads.flat().join("\u0000")}\u0000${q}\u0000lake-files`,
  );

  return useMemo(() => {
    const ctxBase = lake.data ? lakeContext(lake.data) : { at: here?.repo ?? "", ctx: { year: new Date().getUTCFullYear() } };
    const at = here?.repo ?? ctxBase.at;
    const people = here ? repoPeople.data : lake.data ? peopleOf(lake.data) : null;
    const ctx: QuestionContext = here
      ? { year: new Date(Math.max(0, ...(people ?? []).map((p) => p.last ?? 0)) || Date.now()).getUTCFullYear() }
      : ctxBase.ctx;
    const many = (lake.data?.length ?? 0) > 1;
    const searching = here ? repoFiles.loading || (t !== q) : !!t && (lakeFiles.loading || t !== q || !lake.data);

    if (looksLikeSql(t)) {
      return {
        hits: [{ key: "sql", href: sqlHref(at, t), icon: <TerminalSquare />, name: "Run this SQL in Query", sub: t, end: "↵", group: "SQL" }] as FinderItem[],
        searching: false,
        total: 1,
        at,
        error: null as string | null,
      };
    }

    const files: { repo: string; path: string }[] = here
      ? (repoFiles.data?.files ?? []).map((f) => ({ repo: here.repo, path: f.path }))
      : (lakeFiles.data ?? []).flatMap((r) => r.files);
    const fileHits: Hit[] = files
      .map((f) => {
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
      .sort((a, b) => b.score - a.score)
      .slice(0, here ? (t ? 30 : 12) : 8);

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
          .map((p) => personHit(at, p, score(p.name, t)))
          .filter((h) => h.score > 0)
          .sort((a, b) => b.score - a.score)
          .slice(0, 5)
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
        { name: "People", hits: peopleHits },
        { name: here ? "Other repositories" : "Repositories", hits: repoHits.slice(0, 5) },
        { name: "Ask the lake", hits: questionHits },
        { name: here ? "Lenses" : "Pages", hits: pageHits.slice(0, 4) },
      ];
      const top = (g: Group) => Math.max(0, ...g.hits.map((h) => h.score));
      groups = order.map((g, i) => ({ g, i })).sort((a, b) => top(b.g) - top(a.g) || a.i - b.i).map((x) => x.g);
    }
    const hits: FinderItem[] = groups.flatMap((g) => g.hits.map(({ score: _s, ...h }) => ({ ...h, group: g.name })));
    const total = here ? Number(repoFiles.data?.total ?? 0) : (lakeFiles.data ?? []).reduce((n, r) => n + r.total, 0);
    const error = (here ? repoFiles.error : lake.error) ?? null;
    return { hits, searching, total, at, error };
  }, [t, q, here, scope.pages, lake.data, lake.error, repos.data, repoFiles.data, repoFiles.loading, repoFiles.error, repoPeople.data, lakeFiles.data, lakeFiles.loading]);
}

/** The line under the hits: what is still being read, how many files matched, the keys, and what is not here yet. */
function footerOf(text: string, s: ReturnType<typeof useSearch>, here?: At) {
  const t = text.trim();
  const parts = [
    s.error ?? "",
    s.searching ? "Searching…" : t && !s.hits.length ? "Nothing matches" : "",
    t && !looksLikeSql(t) && s.total > 0 ? `${plural(s.total, "file")} match${s.total === 1 ? "es" : ""}${here ? "" : " across the lake"}` : "",
    "↑↓ move · ↵ open · esc close",
    t && !looksLikeSql(t) ? "symbols and text inside files come with the lake's Search" : "",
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
 *  SELECT in Query. Results open under the field; the questions to try sit below it. */
export function LakeSearch({ lake, className }: { lake: RepoLake[]; className?: string }) {
  const [mode, setMode] = useState<"search" | "sql">("search");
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
    <form onSubmit={run} className={cn("bg-card flex flex-col gap-3 rounded-xl border px-[18px] py-4", className)} role="search">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="text-[14px] font-semibold">{mode === "search" ? "Search the lake" : "Ask the lake in SQL"}</span>
        <Seg
          value={mode}
          onChange={setMode}
          label="How to ask"
          options={[
            ["search", "Search"],
            ["sql", "SQL"],
          ]}
        />
      </div>
      {mode === "search" ? (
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
              placeholder="Search files, people and repositories, or ask a question"
              aria-label="Search the lake"
              role="combobox"
              aria-expanded={shown}
              aria-controls={id}
              aria-activedescendant={shown && s.hits[at] ? `${id}-${at}` : undefined}
              autoComplete="off"
              className="min-w-0 flex-1 bg-transparent text-[14.5px] outline-none"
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
            className="min-w-0 flex-1 bg-transparent font-mono text-[13px] outline-none"
          />
          <kbd className="text-muted-foreground rounded border px-1.5 font-mono text-[11px]">↵</kbd>
        </label>
      )}
      <div className="flex flex-wrap items-center gap-2">
        <span className="text-muted-foreground mr-0.5 text-[12px]">{mode === "search" ? "Try asking" : "Start from a question"}</span>
        {suggestions(ctx).map((x) => (
          <a key={x.key} href={sqlHref(repo, x.sql)} className={CHIP}>
            {x.label}
          </a>
        ))}
        {mode === "sql" ? (
          <a href={formatCode({ view: "query", repo, ref: "", path: "" })} className="text-muted-foreground hover:text-foreground ml-auto text-[12px]">
            The tables, in Query
          </a>
        ) : null}
      </div>
    </form>
  );
}
