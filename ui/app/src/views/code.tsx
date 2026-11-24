// The code browser (atlas/prd/0002-ahto-ui-code-browser.md): the repositories, a folder with its README,
// and a file, at the addresses in code-route.ts, read from the lake through source.ts. Written for ahto on
// 2026-11-23 from the shell's pieces (PageHead, Card, Pill, Note, Facts) and eye's Markdown and highlighter.
//
// The API has no list of refs, so the ref is typed (HEAD, a branch, a tag or a full commit id) and
// Resolve says whether it exists. Reload, and a new snapshot from WatchSnapshots (`LakeLive`), forget the
// resolved refs and the repositories; a folder or a file at a commit never changes, so it is not asked
// again. History and a commit (views/code-history.tsx) are loaded on first visit, to keep the main chunk small.
import { timestampMs } from "@bufbuild/protobuf/wkt";
import { BookOpen, CornerLeftUp, File, FileCode, Folder, FolderGit2, GitBranch, History, Link2, SquareTerminal } from "lucide-react";
import { lazy, Suspense, useEffect, useMemo, useState, useSyncExternalStore, type FormEvent, type ReactNode } from "react";
import { useLoad } from "../api.ts";
import { formatCode, parentsOf, parseCode, shortRef } from "../code-route.ts";
import { bytesText, whenText } from "../format.ts";
import { Markdown } from "../markdown.tsx";
import { useNow, useReload } from "../pages.tsx";
import { Card, EYEBROW, Note, outlineButton, PageHead, Pill } from "../parts.tsx";
import {
  commitOf,
  followLake,
  getFile,
  getText,
  getTree,
  listRepositories,
  readmeOf,
  refreshSource,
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
export function CodePage({ rest }: { rest: string }) {
  const route = parseCode(rest);
  if (!route)
    return (
      <Note>
        This is not a code address. <a className="underline underline-offset-2" href="#/code">See the repositories</a>.
      </Note>
    );
  switch (route.view) {
    case "repos":
      return <Repositories />;
    case "tree":
      return <FolderView key={formatCode(route)} repo={route.repo} rev={route.ref} path={route.path} />;
    case "blob":
      return <FileView key={formatCode({ ...route, lines: undefined })} repo={route.repo} rev={route.ref} path={route.path} lines={route.lines} />;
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
 *  `refreshSource` (Reload, or the lake moved). Kept answers make the second read of an immutable part free. */
export function useSourceLoad<T>(load: (signal: AbortSignal) => Promise<T>, key: string) {
  const gen = useSyncExternalStore(subscribeSource, sourceGeneration);
  return useLoad(load, `${key}\u0000${gen}`);
}

/** Reload on a code page: forget the refs (of `repo`, or all) and the repositories, then read again. */
export const useCodeReload = (repo?: string) => useReload(() => refreshSource(repo), "Ask the lake again: a branch may have moved; a commit never changes");

/** How long "updated" shows after the lake moved. */
const UPDATED_MS = 6000;

/** Follows WatchSnapshots while mounted (the app's top bar): when the lake moves, the mutable lookups
 *  are read again (`followLake`) and a small "updated" shows for a few seconds. A dropped stream is
 *  opened again with backoff. */
export function LakeLive() {
  const [moved, setMoved] = useState<{ at: number; seq: bigint } | null>(null);
  useEffect(() => followLake((w) => setMoved({ at: Date.now(), seq: w.manifestSeq })), []);
  useEffect(() => {
    if (!moved) return;
    const t = setTimeout(() => setMoved(null), UPDATED_MS);
    return () => clearTimeout(t);
  }, [moved]);
  return (
    <span role="status" aria-live="polite" className="contents">
      {moved ? (
        <span
          title={`The lake published manifest ${moved.seq} at ${new Date(moved.at).toLocaleTimeString()}; branches and the repositories were read again`}
          className="text-muted-foreground flex h-7 items-center gap-1.5 rounded-full border border-[color-mix(in_oklab,var(--brand-amber)_40%,transparent)] px-2.5 font-mono text-[10.5px] tracking-[0.12em] uppercase motion-safe:animate-in motion-safe:fade-in"
        >
          <span className="size-1.5 rounded-full bg-[var(--brand-amber)]" />
          updated
        </span>
      ) : null}
    </span>
  );
}

const link = "hover:underline underline-offset-2";

// ── Repositories ────────────────────────────────────────────────────────────

function Repositories() {
  const repos = useSourceLoad(listRepositories, "repos");
  useCodeReload();
  const list = repos.data;
  return (
    <div className="flex flex-col gap-5">
      <PageHead
        eyebrow="Code"
        title="Repositories"
        lede="Each repository in the lake, at its default branch, read through GET /v1/source/repositories."
        aside={list ? <Pill>{list.length === 1 ? "1 repository" : `${list.length} repositories`}</Pill> : null}
      />
      <Card bodyClass="px-4 pb-1">
        {repos.error ? (
          <Note>The lake did not answer: {repos.error}</Note>
        ) : !list ? (
          <Note>Reading the lake…</Note>
        ) : !list.length ? (
          <Note>The lake holds no repository yet.</Note>
        ) : (
          <div className="overflow-x-auto">
            <table className="w-full text-left text-[13px]">
              <thead>
                <tr className={EYEBROW}>
                  <th className="py-2 pr-4 font-normal">Repository</th>
                  <th className="py-2 pr-4 font-normal">Default branch</th>
                  <th className="py-2 pr-4 font-normal">Last snapshot</th>
                  <th className="py-2 font-normal">Format</th>
                </tr>
              </thead>
              <tbody className="divide-y">
                {list.map((r) => (
                  <tr key={r.id}>
                    <td className="py-2 pr-4">
                      <a href={formatCode({ view: "overview", repo: r.name, ref: "", path: "" })} className={`flex items-center gap-2 font-medium ${link}`}>
                        <FolderGit2 className="text-muted-foreground size-4 shrink-0" />
                        {r.name}
                      </a>
                    </td>
                    <td className="py-2 pr-4 font-mono text-[12px]">{shortRef(r.defaultBranch) || "none"}</td>
                    <td className="text-muted-foreground py-2 pr-4 font-mono text-[12px]" title={r.lastSnapshot}>
                      {r.lastSnapshot ? r.lastSnapshot.slice(0, 12) : "none"}
                    </td>
                    <td className="text-muted-foreground py-2 font-mono text-[12px]">{r.objectFormat}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </Card>
    </div>
  );
}

/** Home's summary of the lake: how many repositories, the first few, and the way into the browser. */
export function LakeCard() {
  const repos = useSourceLoad(listRepositories, "repos");
  const list = repos.data;
  return (
    <Card
      title="Lake"
      description="GET /v1/source/repositories"
      aside={
        <a href="#/code" className={outlineButton}>
          <FolderGit2 />
          Browse code
        </a>
      }
    >
      {repos.error ? (
        <p className="text-muted-foreground text-[13px]">The lake did not answer: {repos.error}</p>
      ) : !list ? (
        <p className="text-muted-foreground text-[13px]">Reading the lake…</p>
      ) : (
        <>
          <p className="text-[20px] font-semibold">{list.length === 1 ? "1 repository" : `${list.length} repositories`}</p>
          <ul className="mt-1.5 flex flex-col gap-1 text-[13px]">
            {list.slice(0, 5).map((r) => (
              <li key={r.id} className="flex min-w-0 flex-wrap items-baseline gap-x-2">
                <a href={formatCode({ view: "overview", repo: r.name, ref: "", path: "" })} className={`font-medium ${link}`}>
                  {r.name}
                </a>
                <span className="text-muted-foreground font-mono text-[11.5px]" title={r.lastSnapshot}>
                  {shortRef(r.defaultBranch)}, snapshot {r.lastSnapshot.slice(0, 12) || "none"}
                </span>
              </li>
            ))}
            {list.length > 5 ? <li className="text-muted-foreground">and {list.length - 5} more</li> : null}
          </ul>
        </>
      )}
    </Card>
  );
}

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
  const repos = useSourceLoad(listRepositories, "repos");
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
  useCodeReload(repo);
  const d = load.data;
  const entries = useMemo(() => (d ? sortEntries(d.tree.entries) : []), [d]);
  const readme = readmeOf(entries);
  return (
    <div className="flex flex-col gap-4">
      <CodeHead repo={repo} rev={rev} path={path} view="tree" commit={d?.commit} />
      <Card bodyClass="px-2 py-1">
        {load.error ? (
          <Note>{load.error}</Note>
        ) : !d ? (
          <Note>Reading the folder…</Note>
        ) : (
          <Listing repo={repo} rev={at} path={path} entries={entries} />
        )}
      </Card>
      {d && readme ? <Readme key={readme.path} repo={repo} commit={d.commit} entry={readme} /> : null}
    </div>
  );
}

function Listing({ repo, rev, path, entries }: { repo: string; rev: string; path: string; entries: TreeEntry[] }) {
  const now = useNow();
  const row = "hover:bg-muted/50 rounded-md";
  return (
    <table className="w-full table-fixed text-left text-[13px]">
      <colgroup>
        <col />
        <col className="w-[38%] max-md:hidden" />
        <col className="w-20" />
        <col className="w-24 max-sm:hidden" />
      </colgroup>
      <tbody>
        {path ? (
          <tr className={row}>
            <td className="py-1.5 pl-2" colSpan={4}>
              <a href={formatCode({ view: "tree", repo, ref: rev, path: parentsOf(path).at(-1) ?? "" })} className={`text-muted-foreground flex items-center gap-2 ${link}`}>
                <CornerLeftUp className="size-4" />
                ..
              </a>
            </td>
          </tr>
        ) : null}
        {!entries.length ? (
          <tr>
            <td colSpan={4}>
              <Note>This folder is empty.</Note>
            </td>
          </tr>
        ) : null}
        {entries.map((e) => {
          const href =
            e.kind === "tree"
              ? formatCode({ view: "tree", repo, ref: rev, path: e.path })
              : e.kind === "gitlink"
                ? null
                : formatCode({ view: "blob", repo, ref: rev, path: e.path });
          const when = e.lastChange?.authorTime ? whenText(timestampMs(e.lastChange.authorTime), now) : "";
          return (
            <tr key={e.path} className={row}>
              <td className="py-1.5 pl-2">
                <span className="flex min-w-0 items-center gap-2">
                  <span className="text-muted-foreground flex size-4 shrink-0 items-center justify-center [&>svg]:size-4">{iconOf(e)}</span>
                  {href ? (
                    <a href={href} className={`truncate ${link}`} title={e.path}>
                      {e.name}
                    </a>
                  ) : (
                    <span className="truncate" title={`A submodule at ${e.oid}`}>
                      {e.name}
                    </span>
                  )}
                  {e.kind === "symlink" && e.symlinkTarget ? <span className="text-muted-foreground truncate font-mono text-[11.5px]">→ {e.symlinkTarget}</span> : null}
                  {e.generated ? <Pill>generated</Pill> : null}
                  {e.vendored ? <Pill>vendored</Pill> : null}
                </span>
              </td>
              <td className="text-muted-foreground truncate py-1.5 pr-3 text-[12.5px] max-md:hidden" title={e.lastChange ? `${e.lastChange.subject}, ${e.lastChange.author}` : undefined}>
                {e.lastChange ? (
                  <>
                    {e.lastChange.subject} <span className="text-muted-foreground/70">{when}</span>
                  </>
                ) : null}
              </td>
              <td className="text-muted-foreground py-1.5 pr-3 text-right font-mono text-[11.5px] tabular-nums">{e.size !== undefined ? bytesText(Number(e.size)) : ""}</td>
              <td className="text-muted-foreground py-1.5 pr-2 text-right font-mono text-[11.5px] tabular-nums max-sm:hidden">{e.binary ? "binary" : linesText(e.lines)}</td>
            </tr>
          );
        })}
      </tbody>
    </table>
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
      bodyClass="px-5 pb-5"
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
        <Note>{load.error}</Note>
      ) : load.data == null ? (
        <Note>Reading {entry.name}…</Note>
      ) : md ? (
        <Markdown text={load.data} front="hide" />
      ) : (
        <pre className="font-mono text-[12px] leading-relaxed whitespace-pre-wrap">{load.data}</pre>
      )}
    </Card>
  );
}
