// The lake level of ahto (atlas/prd/0002-ahto-ui-code-browser.md, chunk 10; design canvas d-Main): every page
// that is not at a repository (Home, the repositories, Services, Settings and the rest) in the same window as
// the workbench (views/workbench.tsx `Shell`): the top bar with the "Local lake" picker and ⌘K, the icon rail
// of the app's pages with Settings at its foot, the Repositories panel on the left and the lake's status bar.
// Written for ahto on 2026-11-24. Every number comes from the lake: commits per month from GetActivity,
// files from FindFiles; nothing is shown that the lake does not hold.
import { ChevronDown, FolderGit2, Layers, Plus } from "lucide-react";
import { useCallback, useState, type ReactNode } from "react";
import { useLoad } from "../api.ts";
import { formatCode, shortRef } from "../code-route.ts";
import { whenText } from "../format.ts";
import { Dot, EYEBROW, Note, Pill } from "../parts.tsx";
import { commitOf, findFiles, listRepositories, type Repository } from "../source.ts";
import { upkeep } from "../workbench-data.ts";
import { useCodeReload, useSourceLoad } from "./code.tsx";
import {
  Bars,
  Finder,
  LakeDot,
  PICKER,
  Shell,
  shortName,
  StatusFooter,
  TopBar,
  UpkeepPill,
  useMonths,
  useWorkbenchKeys,
  type At,
  type FinderItem,
  type RailItem,
} from "./workbench.tsx";

const useRepos = () => useSourceLoad(listRepositories, "repos");
const overviewOf = (repo: string) => formatCode({ view: "overview", repo, ref: "", path: "" });
const plural = (n: number, one: string, many = `${one}s`) => `${n.toLocaleString("en")} ${n === 1 ? one : many}`;

/** A repository at its default branch: the commit it is at, its files and its commits per month. */
function useRepoFacts(repo: Repository) {
  const head = useSourceLoad(() => commitOf(repo.name, "HEAD"), `${repo.name}\u0000HEAD`);
  const commit = head.data ?? "";
  const here: At = { repo: repo.name, ref: "", path: "", commit };
  const files = useLoad(
    () => (commit ? findFiles(repo.name, commit, "", 1) : Promise.resolve(null)),
    `${repo.name}\u0000${commit}\u0000count`,
  );
  return { here, head, files: files.data ? Number(files.data.total) : null };
}

/** The months of a repository once its commit is known (useMonths needs one). */
function RepoMonths({ here, children }: { here: At; children: (m: ReturnType<typeof useMonths>) => ReactNode }) {
  return <>{children(useMonths(here, ""))}</>;
}

const commitsOf = (months: { commits: number }[]) => months.reduce((n, m) => n + m.commits, 0);

// ── The left panel ──────────────────────────────────────────────────────────

/** d-Main's left panel: the repositories with their commits and a sparkline, and how to add one. */
function LakePanel() {
  const repos = useRepos();
  const list = repos.data;
  return (
    <>
      <div className="flex h-10 shrink-0 items-center justify-between pr-2 pl-3.5">
        <span className={EYEBROW}>Repositories</span>
        <a
          href="#/code"
          title="Add a repository: ahto crawl <url or path>"
          aria-label="Add a repository"
          className="text-muted-foreground hover:bg-accent hover:text-foreground flex size-7 items-center justify-center rounded-md transition-colors"
        >
          <Plus className="size-4" />
        </a>
      </div>
      <div className="min-h-0 flex-1 overflow-auto px-2 pb-3">
        {repos.error ? (
          <Note>The lake did not answer: {repos.error}</Note>
        ) : !list ? (
          <Note>Reading the lake…</Note>
        ) : (
          list.map((r) => <PanelRepo key={r.id} repo={r} />)
        )}
      </div>
      <AddRepository className="mx-3 mb-3 shrink-0" />
    </>
  );
}

function PanelRepo({ repo }: { repo: Repository }) {
  const { here, head, files } = useRepoFacts(repo);
  const now = location.hash.startsWith(`#/code/${encodeURIComponent(repo.name)}`);
  return (
    <a
      href={overviewOf(repo.name)}
      aria-current={now ? "page" : undefined}
      className="hover:bg-accent block rounded-lg px-2.5 py-2 transition-colors aria-[current=page]:bg-accent"
    >
      {here.commit ? (
        <RepoMonths here={here}>
          {({ months }) => (
            <>
              <div className="flex items-center gap-2">
                <Dot tone={head.error ? "bad" : "ok"} className="size-1.5" />
                <span className="min-w-0 flex-1 truncate text-[13px] font-semibold">{shortName(repo.name)}</span>
                {months ? (
                  <span className="text-muted-foreground font-mono text-[11px]" title="Commits on the default branch">
                    {commitsOf(months).toLocaleString("en")}
                  </span>
                ) : null}
              </div>
              {months ? <Spark values={months.slice(-36).map((m) => m.commits)} /> : <div className="h-6" />}
            </>
          )}
        </RepoMonths>
      ) : (
        <div className="flex items-center gap-2">
          <Dot tone={head.error ? "bad" : "idle"} className="size-1.5" />
          <span className="min-w-0 flex-1 truncate text-[13px] font-semibold">{shortName(repo.name)}</span>
        </div>
      )}
      <div className="text-muted-foreground mt-0.5 truncate font-mono text-[11px]">
        {shortRef(repo.defaultBranch) || "no branch"}
        {here.commit ? ` · ${here.commit.slice(0, 7)}` : ""}
        {files !== null ? ` · ${plural(files, "file")}` : ""}
      </div>
    </a>
  );
}

/** d-Main's sparkline: the last three years of commits per month as one line, scaled to the busiest month. */
function Spark({ values }: { values: number[] }) {
  const max = Math.max(1, ...values);
  const step = values.length > 1 ? 100 / (values.length - 1) : 100;
  const points = values.map((v, i) => `${(i * step).toFixed(2)},${(22 - (v / max) * 20).toFixed(2)}`).join(" ");
  return (
    <svg viewBox="0 0 100 24" preserveAspectRatio="none" className="mt-1 h-6 w-full" role="img" aria-label="Commits per month, last three years">
      <polyline
        points={points}
        fill="none"
        stroke="var(--tone-blue)"
        strokeWidth={1.5}
        strokeLinejoin="round"
        vectorEffect="non-scaling-stroke"
      />
    </svg>
  );
}

/** How a repository gets into the lake: the crawler, from the command line (there is no add RPC yet). */
function AddRepository({ className }: { className?: string }) {
  return (
    <div className={`bg-background/60 rounded-lg border border-dashed p-3 text-[12px] leading-5 ${className ?? ""}`}>
      <p className="text-muted-foreground">Add a Git repository and ahto keeps its whole history in the lake, live.</p>
      <code className="bg-muted mt-2 block rounded px-2 py-1 font-mono text-[11px]">ahto crawl &lt;url or path&gt;</code>
    </div>
  );
}

// ── #/code: the repositories ────────────────────────────────────────────────

/** The lake's repositories as cards: where each is, its size, its pulse and its upkeep. */
export function LakeRepos() {
  const repos = useRepos();
  useCodeReload();
  const list = repos.data;
  return (
    <div className="mx-auto flex w-full max-w-6xl flex-col gap-5 px-6 py-6">
      <div className="flex items-end justify-between gap-4">
        <div>
          <div className={EYEBROW}>Local lake</div>
          <h1 className="mt-1 text-[22px] font-semibold tracking-[-0.01em]">Repositories</h1>
          <p className="text-muted-foreground mt-1 text-[13px]">
            Each repository in the lake at its default branch, with its commits per month.
          </p>
        </div>
        {list ? <Pill>{plural(list.length, "repository", "repositories")}</Pill> : null}
      </div>
      {repos.error ? (
        <Note>The lake did not answer: {repos.error}</Note>
      ) : !list ? (
        <Note>Reading the lake…</Note>
      ) : (
        <div className="grid gap-4 md:grid-cols-2">
          {list.map((r) => (
            <RepoCard key={r.id} repo={r} />
          ))}
          <AddRepository />
        </div>
      )}
    </div>
  );
}

function RepoCard({ repo }: { repo: Repository }) {
  const { here, head, files } = useRepoFacts(repo);
  return (
    <a
      href={overviewOf(repo.name)}
      className="bg-card hover:border-foreground/20 flex min-w-0 flex-col gap-3 rounded-xl border p-4 transition-colors"
    >
      <div className="flex items-center gap-2">
        <FolderGit2 className="text-muted-foreground size-4 shrink-0" />
        <span className="min-w-0 flex-1 truncate text-[14px] font-semibold">{shortName(repo.name)}</span>
        <span className="text-muted-foreground font-mono text-[11px]">{repo.objectFormat}</span>
      </div>
      <div className="text-muted-foreground font-mono text-[11.5px]">
        {shortRef(repo.defaultBranch) || "no branch"}
        {here.commit ? ` · ${here.commit.slice(0, 7)}` : head.error ? ` · ${head.error}` : ""}
        {files !== null ? ` · ${plural(files, "file")}` : ""}
        {repo.lastSnapshot ? ` · snapshot ${repo.lastSnapshot.slice(0, 8)}` : ""}
      </div>
      {here.commit ? (
        <RepoMonths here={here}>
          {({ months, error, now }) =>
            months ? (
              <>
                <Bars months={months} height={40} />
                <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-[12px]">
                  <span>{plural(commitsOf(months), "commit")}</span>
                  <UpkeepPill months={months} now={now} />
                  {upkeep(months, now).last ? (
                    <span className="text-muted-foreground">
                      last active {whenText(upkeep(months, now).last!, now)}
                    </span>
                  ) : null}
                </div>
              </>
            ) : (
              <span className="text-muted-foreground text-[12px]">{error ?? "Reading its months…"}</span>
            )
          }
        </RepoMonths>
      ) : null}
    </a>
  );
}

// ── The shell ───────────────────────────────────────────────────────────────

function LakePicker() {
  return (
    <a href="#/code" title="The repositories in this lake" className={PICKER}>
      <Layers className="text-muted-foreground size-3.5 shrink-0" />
      <span className="truncate text-[13px] font-semibold">Local lake</span>
      <ChevronDown className="text-muted-foreground size-3.5 shrink-0" />
    </a>
  );
}

/** ⌘K at the lake: a repository (to its Overview) or a page of the app. */
function GoToPlace({ pages, repos, onClose }: { pages: RailItem[]; repos: Repository[]; onClose: () => void }) {
  const [text, setText] = useState("");
  const q = text.trim().toLowerCase();
  const items: FinderItem[] = [
    ...repos.map((r) => ({
      key: `repo:${r.name}`,
      href: overviewOf(r.name),
      icon: <FolderGit2 />,
      name: shortName(r.name),
      sub: `repository · ${shortRef(r.defaultBranch)}`,
    })),
    ...pages.map((p) => ({ key: `page:${p.href}`, href: p.href, icon: p.icon, name: p.label, sub: "page" })),
  ].filter((i) => !q || `${i.name} ${i.sub}`.toLowerCase().includes(q));
  return (
    <Finder
      label="Go to"
      placeholder="Go to a repository or a page"
      text={text}
      setText={setText}
      items={items}
      onClose={onClose}
      footer={`${plural(items.length, "place")} · ↑↓ to move · Enter to open · Esc to close`}
    />
  );
}

/** Every page outside a repository, in the workbench's window (app.tsx). `rail` is the app's pages in order
 *  (⌥1… goes to them), `foot` sits at the rail's bottom (Settings). */
export function LakeShell({
  title,
  rail,
  foot,
  mainClass,
  children,
}: {
  title: string;
  rail: RailItem[];
  foot: RailItem[];
  mainClass?: string;
  children: ReactNode;
}) {
  const repos = useRepos();
  const list = repos.data ?? [];
  const keys = useWorkbenchKeys(
    useCallback((i: number) => rail[i] && (location.hash = rail[i].href.replace(/^#/, "")), [rail]),
    rail.length,
  );
  const latest = list
    .map((r) => r.lastSnapshot)
    .filter(Boolean)
    .sort()
    .at(-1);
  return (
    <Shell
      top={<TopBar picker={<LakePicker />} find="Go to a repository or a page" onFind={keys.open} />}
      rail={rail}
      railLabel="Pages"
      foot={foot}
      left={<LakePanel />}
      status={
        <StatusFooter>
          <LakeDot error={repos.error} ok={!!repos.data}>
            {repos.data ? "lake in sync" : "lake"}
          </LakeDot>
          {repos.data ? <span>{plural(list.length, "repository", "repositories")}</span> : null}
          {latest ? <span title={`The newest snapshot is ${latest}`}>snapshot {latest.slice(0, 8)}</span> : null}
          <span className="ml-auto">⌘K go to a repository or page · ⌥1–{rail.length} pages</span>
          <span>{title}</span>
        </StatusFooter>
      }
      overlay={keys.finding ? <GoToPlace pages={[...rail, ...foot]} repos={list} onClose={keys.close} /> : null}
      mainClass={mainClass}
    >
      {children}
    </Shell>
  );
}
