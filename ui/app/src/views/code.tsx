// The code browser (atlas/prd/0002-ahto-ui-code-browser.md): the repositories, a folder with its README,
// and a file, at the addresses in code-route.ts, read from the lake through source.ts. Written for ahto on
// 2026-11-23 from the shell's pieces (PageHead, Card, Pill, Note, Facts) and the shared Markdown and highlighter.
//
// The API has no list of refs, so the ref is typed (HEAD, a branch, a tag or a full commit id) and
// Resolve says whether it exists. Reload, and a new snapshot from WatchSnapshots (`useLakeMoved`), forget the
// resolved refs and the repositories; a folder or a file at a commit never changes, so it is not asked
// again. History and a commit (views/code-history.tsx) are loaded on first visit, to keep the main chunk small.
import { timestampMs } from "@bufbuild/protobuf/wkt";
import { BookOpen, CornerLeftUp, File, FileCode, Folder, FolderGit2, GitBranch, History, Link2, SquareTerminal } from "lucide-react";
import { lazy, Suspense, useEffect, useMemo, useState, useSyncExternalStore, type FormEvent, type ReactNode } from "react";
import { ListGap } from "../row-list.tsx";
import { useRowList } from "../row-window.ts";
import { useLoad } from "../api.ts";
import { entriesAt, usePlay } from "../playback.ts";
import { formatCode, parentsOf, parseCode, renamedHref, shortRef } from "../code-route.ts";
import { bytesText, whenText } from "../format.ts";
import { Markdown } from "../markdown.tsx";
import { useNow } from "../pages.tsx";
import { Avatar, Card, EYEBROW, Note, outlineButton, PersonName, Pill, ReadFailed } from "../parts.tsx";
import {
  commitOf,
  followLake,
  getFile,
  getText,
  getTree,
  listRepositories,
  readmeOf,
  sortEntries,
  sourceGeneration,
  subscribeSource,
  type TreeEntry,
} from "../source.ts";
import { FileView } from "./code-file.tsx";

const HistoryView = lazy(() => import("./code-history.tsx").then((m) => ({ default: m.HistoryView })));
const CommitView = lazy(() => import("./code-history.tsx").then((m) => ({ default: m.CommitView })));

/** `#/code/...`: what follows `#/code/` picks the view. Each address mounts its view afresh, except that a
 *  file keeps its view while only the selected lines change. */
export function CodePage({ rest, query = "" }: { rest: string; query?: string }) {
  const route = parseCode(rest, query);
  // Builds and frames name a repository by its id (the Debugger's links into the code); the address
  // takes the name the lake shows, so the header, the branch and the links read as from the lake.
  const repos = useRepos();
  const named = route && route.view !== "repos" ? repos.data?.find((r) => r.id === route.repo && r.name !== r.id)?.name : undefined;
  useEffect(() => {
    if (named && route && route.view !== "repos") location.replace(renamedHref(route, named, query));
  }, [named]); // eslint-disable-line react-hooks/exhaustive-deps
  if (!route)
    return (
      <Note>
        This is not a code address. <a className="underline underline-offset-2" href="#/code">See the repositories</a>.
      </Note>
    );
  switch (route.view) {
    case "repos":
      // The repositories are the lake's page (views/lake.tsx `LakeRepos`); WorkbenchPage sends #/code there.
      return (
        <Note>
          <a className="underline underline-offset-2" href="#/code">See the repositories</a>.
        </Note>
      );
    case "tree":
      return <FolderView key={formatCode(route)} repo={route.repo} rev={route.ref} path={route.path} />;
    case "blob":
      // One file stays mounted across refs and `vs`, so the time bar's Play steps from change to change
      // without the page going blank: the old view stays up while the next one is read.
      return (
        <FileView
          key={`${route.repo}\u0000${route.path}`}
          repo={route.repo}
          rev={route.ref}
          path={route.path}
          lines={route.lines}
          vs={route.vs}
        />
      );
    case "commits":
      return (
        <Suspense fallback={<Note>Loading the history page…</Note>}>
          <HistoryView key={formatCode(route)} repo={route.repo} rev={route.ref} path={route.path} />
        </Suspense>
      );
    case "commit":
      return (
        <Suspense fallback={<Note>Loading the commit page…</Note>}>
          <CommitView key={formatCode(route)} repo={route.repo} id={route.id} />
        </Suspense>
      );
  }
}

/** useLoad for a read that resolves a ref or lists the repositories: it reads again after every
 *  `refreshSource` (the lake moved). Kept answers make the second read of an immutable part free. */
export function useSourceLoad<T>(load: (signal: AbortSignal) => Promise<T>, key: string) {
  const gen = useSyncExternalStore(subscribeSource, sourceGeneration);
  return useLoad(load, `${key}\u0000${gen}`);
}

/** The lake's repositories alone (one shared ListRepositories), for what needs no more than the list. */
export const useRepos = () => useSourceLoad(listRepositories, "repos");

/** How long "updated" shows after the lake moved. */
const UPDATED_MS = 6000;

/** Follows WatchSnapshots while mounted (the top bar's menu, top-menu.tsx): when the lake moves, the
 *  mutable lookups are read again (`followLake`). Gives the last move for a few seconds, then null, so
 *  the menu can say "updated". A dropped stream is opened again with backoff. */
export function useLakeMoved(): { at: number; seq: bigint } | null {
  const [moved, setMoved] = useState<{ at: number; seq: bigint } | null>(null);
  useEffect(() => followLake((w) => setMoved({ at: Date.now(), seq: w.manifestSeq })), []);
  useEffect(() => {
    if (!moved) return;
    const t = setTimeout(() => setMoved(null), UPDATED_MS);
    return () => clearTimeout(t);
  }, [moved]);
  return moved;
}

const link = "hover:underline underline-offset-2";

// ── The head of a folder or a file ──────────────────────────────────────────

/** The path as links, the repository first; the last part is where you are. On a history page the
 *  folders above link to their history. */
function Crumbs({ repo, rev, path, view }: { repo: string; rev: string; path: string; view: CodeView }) {
  const here = path.split("/").filter(Boolean).pop();
  const to = view === "commits" ? "commits" : "tree";
  return (
    <nav aria-label="Path" className="flex min-w-0 flex-wrap items-baseline gap-x-1 text-[20px] leading-tight font-semibold tracking-[-0.01em]">
      {(here ? parentsOf(path) : []).map((p) => (
        <span key={p} className="flex items-baseline gap-x-1">
          <a href={formatCode({ view: to, repo, ref: p || to === "commits" ? rev || "HEAD" : rev, path: p })} className={p ? link : `${link} text-muted-foreground`}>
            {p ? p.split("/").pop() : repo}
          </a>
          <span className="text-muted-foreground/60 font-normal">/</span>
        </span>
      ))}
      <span aria-current="page" className="break-all">
        {here ?? repo}
      </span>
    </nav>
  );
}

/** The typed ref: Enter goes to the same path at that ref. There is no list of refs, so HEAD and the
 *  default branch are offered and anything else is typed. */
function RefForm({ repo, rev, path, view, commit }: { repo: string; rev: string; path: string; view: CodeView; commit?: string }) {
  const [value, setValue] = useState(rev || "HEAD");
  const repos = useRepos();
  const branch = repos.data?.find((r) => r.name === repo)?.defaultBranch;
  const offered = ["HEAD", ...(branch ? [shortRef(branch)] : [])];
  const go = (e: FormEvent) => {
    e.preventDefault();
    const ref = value.trim();
    location.hash = formatCode({ view, repo, ref: ref === "HEAD" && !path && view === "tree" ? "" : ref, path });
  };
  return (
    <form
      onSubmit={go}
      className="bg-background/70 focus-within:ring-ring/50 flex h-8 items-stretch overflow-hidden rounded-md border text-[12px] shadow-xs focus-within:ring-[3px]"
      title="HEAD, a branch, a tag or a full commit id"
    >
      <GitBranch className="text-muted-foreground ml-2.5 size-3.5 shrink-0 self-center" />
      <input
        aria-label="Ref"
        list="code-refs"
        value={value}
        onChange={(e) => setValue(e.target.value)}
        placeholder="HEAD, a branch, a tag or a commit"
        spellCheck={false}
        className="w-40 min-w-0 bg-transparent px-2 font-mono outline-none"
      />
      <datalist id="code-refs">
        {offered.map((r) => (
          <option key={r} value={r} />
        ))}
      </datalist>
      {commit ? (
        <a
          href={formatCode({ view: "commit", repo, id: commit })}
          className="text-muted-foreground hover:bg-accent hover:text-foreground flex items-center border-l px-2 font-mono transition-colors"
          title={`Commit ${commit}: open it`}
        >
          {commit.slice(0, 7)}
        </a>
      ) : null}
      <button type="submit" className="hover:bg-accent border-l px-3 text-[13px] font-medium transition-colors">
        Go
      </button>
    </form>
  );
}

/** The views with a ref and a path. */
type CodeView = "tree" | "blob" | "commits";

/** Where you are: the path, the ref box, the way to the path's history, and the commit the ref names
 *  (a link to that commit's page). */
export function CodeHead({ repo, rev, path, view, commit }: { repo: string; rev: string; path: string; view: CodeView; commit?: string }) {
  return (
    <div className="flex flex-wrap items-end justify-between gap-x-6 gap-y-3">
      <div className="min-w-[min(100%,14rem)] flex-1">
        <p className={EYEBROW}>
          <a href="#/code" className={link}>
            Code
          </a>{" "}
          / {repo}
          {view === "commits" ? " / History" : ""}
        </p>
        <div className="mt-1">
          <Crumbs repo={repo} rev={rev} path={path} view={view} />
        </div>
      </div>
      <div className="flex flex-wrap items-center gap-2">
        <RefForm repo={repo} rev={rev} path={path} view={view} commit={commit} />
        {view !== "commits" ? (
          <a href={formatCode({ view: "commits", repo, ref: rev || "HEAD", path })} className={outlineButton} title={`The commits that changed ${path || "the repository"}`}>
            <History />
            History
          </a>
        ) : null}
      </div>
    </div>
  );
}

// ── A folder ────────────────────────────────────────────────────────────────

const KIND_ICON: Record<string, ReactNode> = {
  tree: <Folder className="text-[var(--tone-blue)]" />,
  exec: <SquareTerminal />,
  symlink: <Link2 />,
  gitlink: <FolderGit2 />,
};
const iconOf = (e: TreeEntry) => KIND_ICON[e.kind] ?? (e.language ? <FileCode /> : <File />);

export const linesText = (n: bigint | undefined) => (n === undefined ? "" : `${Number(n).toLocaleString("en")} ${n === 1n ? "line" : "lines"}`);

function FolderView({ repo, rev, path }: { repo: string; rev: string; path: string }) {
  const at = rev || "HEAD";
  const load = useSourceLoad(
    async () => {
      const commit = await commitOf(repo, at);
      return { commit, tree: await getTree(repo, commit, path) };
    },
    `${repo}\u0000${at}\u0000${path}`,
  );
  const d = load.data;
  const base = useMemo(() => (d ? sortEntries(d.tree.entries) : []), [d]);
  // While the time bar's Play runs the listing is the frame's (the address stays put); the README stays the one
  // read here, since the stream carries sizes, not texts.
  const play = usePlay();
  const entries = useMemo(() => (play ? sortEntries(entriesAt(play.files, path) ?? []) : base), [play, path, base]);
  const readme = readmeOf(base);
  // With a README the files and the README stand side by side when the page's own pane is wide (68rem, a
  // container query: the explorer and inspector take room the window's width does not show), the README
  // held in view while the files scroll; narrower, the README follows the files.
  return (
    <div className="@container flex flex-col gap-4">
      <CodeHead repo={repo} rev={rev} path={path} view="tree" commit={play?.commit ?? d?.commit} />
      <div className={d && readme ? "grid grid-cols-1 items-start gap-4 @min-[68rem]:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]" : "contents"}>
        <section className="bg-card text-card-foreground overflow-hidden rounded-xl border shadow-xs">
          {load.error ? (
            <ReadFailed title="Could not read this folder" error={load.error} retry={load.reload} className="rounded-none border-0" />
          ) : !d ? (
            <ListingSkeleton />
          ) : (
            <Listing repo={repo} rev={play?.commit ?? at} path={path} entries={entries} />
          )}
        </section>
        {d && readme ? <Readme key={readme.path} repo={repo} commit={d.commit} entry={readme} /> : null}
      </div>
    </div>
  );
}

/** The newest of the entries' last changes: the last commit that changed this folder. */
const newestChange = (entries: TreeEntry[]) =>
  entries.reduce<TreeEntry["lastChange"]>((best, e) => {
    const c = e.lastChange;
    return c?.authorTime && (!best?.authorTime || timestampMs(c.authorTime) > timestampMs(best.authorTime)) ? c : best;
  }, undefined);

const countText = (n: number, one: string, many: string) => `${n.toLocaleString("en")} ${n === 1 ? one : many}`;

/** The folder: a head with its last commit and its counts, then one row a name, with dividers. Each row
 *  shows the name and the subject of the commit that last changed it, and on the right when, the size and
 *  the lines. */
/** An entry row is the name, the last commit's subject and the padding, until a drawn row is measured. */
const ENTRY_ROW_PX = 66;

function Listing({ repo, rev, path, entries }: { repo: string; rev: string; path: string; entries: TreeEntry[] }) {
  const now = useNow();
  const last = newestChange(entries);
  const folders = entries.filter((e) => e.kind === "tree").length;
  const row = "hover:bg-muted/40 flex min-w-0 items-center gap-3 px-4 py-2.5 transition-colors";
  // A folder of more than FLAT entries is drawn as a window (row-window.ts); the rows are the <ol>'s own children.
  const n = entries.length;
  const { body, px, runs } = useRowList<HTMLOListElement>({ n, row: ENTRY_ROW_PX, shownAt: -1 });
  let end = 0;
  return (
    <div className="text-[13px]">
      <div className="bg-muted/40 flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1 border-b px-4 py-2.5">
        {last ? (
          <span className="flex min-w-0 flex-1 basis-64 items-center gap-2.5">
            <Avatar name={last.author || last.profile?.login || "?"} size={22} />
            <PersonName name={last.author} profile={last.profile} at={repo} className="shrink-0 font-medium" />
            <a href={formatCode({ view: "commit", repo, id: last.commit })} className={`hit text-muted-foreground min-w-0 truncate ${link}`} title={last.subject}>
              {last.subject}
            </a>
          </span>
        ) : (
          <span className="flex-1" />
        )}
        <span className="text-muted-foreground flex shrink-0 items-center gap-2 text-[12px]">
          {last ? (
            <>
              <a href={formatCode({ view: "commit", repo, id: last.commit })} className="hover:text-foreground font-mono" title={`Commit ${last.commit}`}>
                {last.commit.slice(0, 7)}
              </a>
              {last.authorTime ? <span>· {whenText(timestampMs(last.authorTime), now)}</span> : null}
              <span>·</span>
            </>
          ) : null}
          <span>
            {countText(folders, "folder", "folders")}, {countText(entries.length - folders, "file", "files")}
          </span>
        </span>
      </div>
      <ol ref={body} className="divide-y">
        {path ? (
          <li>
            <a href={formatCode({ view: "tree", repo, ref: rev, path: parentsOf(path).at(-1) ?? "" })} className={`${row} text-muted-foreground`} title="The folder above">
              <CornerLeftUp className="size-4 shrink-0" />
              ..
            </a>
          </li>
        ) : null}
        {!entries.length ? (
          <li className="p-4">
            <Note>This folder is empty.</Note>
          </li>
        ) : null}
        {runs.flatMap(([a, z]) => {
          const gap = <ListGap key={`gap${a}`} rows={a - 1 - end} px={px} />;
          end = z;
          return [gap, ...entries.slice(a - 1, z).map((e, k) => {
          const i = a - 1 + k;
          const href =
            e.kind === "tree"
              ? formatCode({ view: "tree", repo, ref: rev, path: e.path })
              : e.kind === "gitlink"
                ? null
                : formatCode({ view: "blob", repo, ref: rev, path: e.path });
          const c = e.lastChange;
          const when = c?.authorTime ? whenText(timestampMs(c.authorTime), now) : "";
          const lines = e.binary ? "binary" : linesText(e.lines);
          return (
            <li key={e.path} data-i={i} className={row}>
              <span className="text-muted-foreground flex size-4 shrink-0 items-center justify-center [&>svg]:size-4">{iconOf(e)}</span>
              <span className="min-w-0 flex-1">
                <span className="flex min-w-0 items-center gap-2">
                  {href ? (
                    <a href={href} className={`hit truncate font-medium ${link}`} title={e.path}>
                      {e.name}
                    </a>
                  ) : (
                    <span className="truncate font-medium" title={`A submodule at ${e.oid}`}>
                      {e.name}
                    </span>
                  )}
                  {e.kind === "symlink" && e.symlinkTarget ? <span className="text-muted-foreground truncate font-mono text-[11.5px]">→ {e.symlinkTarget}</span> : null}
                  {e.generated ? <Pill>generated</Pill> : null}
                  {e.vendored ? <Pill>vendored</Pill> : null}
                </span>
                {c ? (
                  <span className="mt-2 flex">
                    <a
                      href={formatCode({ view: "commit", repo, id: c.commit })}
                      className="hit text-muted-foreground hover:text-foreground min-w-0 truncate text-[12px]"
                      title={`${c.subject}, ${c.author}`}
                    >
                      {c.subject}
                      <span className="sm:hidden"> · {when}</span>
                    </a>
                  </span>
                ) : null}
              </span>
              <span className="text-muted-foreground w-20 shrink-0 text-right text-[12px] max-sm:hidden">{when}</span>
              <span className="text-muted-foreground w-20 shrink-0 text-right font-mono text-[11.5px] leading-tight tabular-nums">
                {e.size !== undefined ? bytesText(Number(e.size)) : ""}
                {lines ? <span className="text-muted-foreground/70 mt-0.5 block max-sm:hidden">{lines}</span> : null}
              </span>
            </li>
          );
        })];
        })}
        <ListGap rows={n - end} px={px} />
      </ol>
    </div>
  );
}

/** Rows of the listing's shape while the folder is read, so the page does not jump. */
function ListingSkeleton() {
  return (
    <div role="status" aria-label="Reading the folder" className="divide-y">
      <div className="bg-muted/40 flex items-center gap-2.5 px-4 py-3">
        <span className="bg-muted size-[22px] animate-pulse rounded-full" />
        <span className="bg-muted h-3 w-56 animate-pulse rounded" />
      </div>
      {Array.from({ length: 8 }, (_, i) => (
        <div key={i} className="flex items-center gap-3 px-4 py-3">
          <span className="bg-muted size-4 animate-pulse rounded" />
          <span className="flex-1 space-y-1.5">
            <span className="bg-muted block h-3 animate-pulse rounded" style={{ width: `${20 + ((i * 37) % 30)}%` }} />
            <span className="bg-muted/70 block h-2.5 animate-pulse rounded" style={{ width: `${35 + ((i * 53) % 35)}%` }} />
          </span>
          <span className="bg-muted h-3 w-14 animate-pulse rounded" />
        </div>
      ))}
    </div>
  );
}

/** Past this a README is not drawn under the folder; its own page still shows it. */
const README_MAX = 512 * 1024;

function Readme({ repo, commit, entry }: { repo: string; commit: string; entry: TreeEntry }) {
  const big = entry.binary || Number(entry.size ?? 0) > README_MAX;
  const load = useLoad(async () => (big ? "" : getText((await getFile(repo, commit, entry.path)).rawUrl)), `${commit}\u0000${entry.path}`);
  const md = /\.(md|markdown|mdown)$/i.test(entry.name);
  return (
    <Card
      title={
        <span className="flex items-center gap-2">
          <BookOpen className="text-muted-foreground size-3.5" />
          {entry.name}
        </span>
      }
      bodyClass="px-5 pb-5 sm:px-6 sm:pb-6"
      className="@min-[68rem]:sticky @min-[68rem]:top-4 @min-[68rem]:max-h-[calc(100dvh-2rem)] @min-[68rem]:overflow-auto"
    >
      {big ? (
        <Note>
          {entry.name} is too large to show here.{" "}
          <a className="underline underline-offset-2" href={formatCode({ view: "blob", repo, ref: commit, path: entry.path })}>
            Open it
          </a>
          .
        </Note>
      ) : load.error ? (
        <ReadFailed title={`Could not read ${entry.name}`} error={load.error} retry={load.reload} className="border-0 bg-transparent p-0" />
      ) : load.data == null ? (
        <Note>Reading {entry.name}…</Note>
      ) : md ? (
        <Markdown text={load.data} front="hide" at={{ repo, ref: commit, path: entry.path }} />
      ) : (
        <pre className="font-mono text-[12px] leading-relaxed whitespace-pre-wrap">{load.data}</pre>
      )}
    </Card>
  );
}
