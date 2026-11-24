// The lake level of ahto (atlas/prd/0002-ahto-ui-code-browser.md, "The lake pages"; design canvas boards
// Repositories and AddRepository): every page that is not at a repository, in the same window as the
// workbench (views/workbench.tsx `Shell`): the top bar with the "Local lake" picker and ⌘K, the icon rail
// (Home and Repositories, then the lenses, Settings at the foot) and the lake's status bar. Here too: the
// Repositories table with its inspector, the add dialog and the lenses opened from the lake.
// Written for ahto on 2026-11-24 (chunk 10), rebuilt the same day for the lake pages. Every number comes
// from the lake (lake-data.ts); controls the lake has no call for yet are shown disabled and say so.
import { Check, ChevronDown, Copy, FolderGit2, Layers, Plus, X } from "lucide-react";
import { cn } from "@inorbithr/ui/frame/cn";
import { useCallback, useEffect, useMemo, useState, useSyncExternalStore, type ReactNode } from "react";
import { useLoad } from "../api.ts";
import { formatCode, shortRef, type Lens } from "../code-route.ts";
import { bytesText } from "../format.ts";
import {
  busiest,
  commitsIn,
  foldersOf,
  hostOf,
  loadRepoLake,
  sizeOf,
  spanOf,
  totalsOf,
  type RepoLake,
} from "../lake-data.ts";
import { useNotifications } from "../notifications.tsx";
import { Avatar, Dot, EYEBROW, Note, outlineButton, Switch } from "../parts.tsx";
import { listRepositories, sourceGeneration, subscribeSource, type Repository } from "../source.ts";
import { useCodeReload, useSourceLoad } from "./code.tsx";
import {
  dayText,
  Finder,
  Kv,
  LakeDot,
  PICKER,
  RightPanel,
  Sec,
  Shell,
  shortName,
  StatusFooter,
  TopBar,
  useWorkbenchKeys,
  type FinderItem,
  type RailItem,
} from "./workbench.tsx";

const useRepos = () => useSourceLoad(listRepositories, "repos");
export const overviewOf = (repo: string) => formatCode({ view: "overview", repo, ref: "", path: "" });
export const plural = (n: number, one: string, many = `${one}s`) => `${n.toLocaleString("en")} ${n === 1 ? one : many}`;
const monthText = (ms: number) => new Date(ms).toLocaleDateString("en", { month: "long", year: "numeric", timeZone: "UTC" });

/** The design's buttons: `.btn`, and `.btn.pri` (white on the dark page). */
export const BTN = outlineButton;
export const BTN_PRI =
  "bg-foreground text-background hover:bg-foreground/90 inline-flex h-8 items-center justify-center gap-1.5 whitespace-nowrap rounded-md px-3 text-[13px] font-medium shadow-xs transition-colors disabled:pointer-events-none disabled:opacity-50 [&>svg]:size-3.5";
/** The design's chips: rounded, on #141414 with a #2e2e2e line. */
export const CHIP =
  "bg-muted/40 hover:border-foreground/25 aria-pressed:bg-accent aria-pressed:text-foreground text-muted-foreground inline-flex h-7 items-center gap-1.5 rounded-full border px-3 text-[12.5px] transition-colors";

/** Why a control is greyed out: the lake has no call for it yet (asked of the backend on 2026-11-24). */
export const NO_RPC = "Not available yet: the lake has no call for this. It is asked of the backend.";

// ── The lake, read once for every page ──────────────────────────────────────

let lakeCache: { gen: number; p: Promise<RepoLake[]> } | null = null;

/** Every repository read at its default branch, shared by Home, Repositories and the status bar, and read
 *  again when the lake moves (`refreshSource` bumps the generation). A failed read is not kept. */
function readLake(gen: number): Promise<RepoLake[]> {
  if (lakeCache?.gen !== gen) {
    const p = listRepositories().then((rs) => Promise.all(rs.map((r) => loadRepoLake(r))));
    p.catch(() => {
      if (lakeCache?.p === p) lakeCache = null;
    });
    lakeCache = { gen, p };
  }
  return lakeCache.p;
}

export function useLake() {
  const gen = useSyncExternalStore(subscribeSource, sourceGeneration);
  return useLoad(() => readLake(gen), `lake\u0000${gen}`);
}

// ── Adding a repository ─────────────────────────────────────────────────────

let adding: { source: string } | null = null;
const addListeners = new Set<() => void>();
const setAdding = (v: typeof adding) => {
  adding = v;
  addListeners.forEach((on) => on());
};
/** Opens the add dialog, with `source` (a Git URL or a folder) typed in when given. */
export const openAdd = (source = "") => setAdding({ source });
const closeAdd = () => setAdding(null);
const useAdding = () =>
  useSyncExternalStore(
    (on) => {
      addListeners.add(on);
      return () => addListeners.delete(on);
    },
    () => adding,
  );

/** A word for the shell, quoted when it holds anything a shell would read. */
const shellWord = (s: string) => (/^[\w@%+=:,./~-]+$/.test(s) ? s : `'${s.replace(/'/g, `'\\''`)}'`);

/** The crawl that adds a repository as the dialog is set: `ahto crawl` takes `--all-branches` and
 *  `--depth N` (cli/crawl.go); it has no "since a date", so recent history is a number of commits. */
export function crawlCommand(o: { source: string; allBranches: boolean; depth: number }): string {
  const words = ["ahto", "crawl"];
  if (o.allBranches) words.push("--all-branches");
  if (o.depth > 0) words.push("--depth", String(o.depth));
  words.push(o.source.trim() ? shellWord(o.source.trim()) : "<url or folder>");
  return words.join(" ");
}

/** A segmented control: the design's `.seg`. */
export function Seg<T extends string>({ value, options, onChange, label }: { value: T; options: [T, string][]; onChange: (v: T) => void; label: string }) {
  return (
    <div role="radiogroup" aria-label={label} className="bg-muted/40 inline-flex shrink-0 rounded-lg border p-0.5">
      {options.map(([v, text]) => (
        <button
          key={v}
          type="button"
          role="radio"
          aria-checked={value === v}
          onClick={() => onChange(v)}
          className={cn(
            "h-7 rounded-md px-3 text-[12.5px] whitespace-nowrap transition-colors",
            value === v ? "bg-background text-foreground shadow-xs" : "text-muted-foreground hover:text-foreground",
          )}
        >
          {text}
        </button>
      ))}
    </div>
  );
}

export const kindOf = (source: string): "url" | "folder" => (/^(\/|~|\.)/.test(source.trim()) ? "folder" : "url");
export const PLACEHOLDER = { url: "https://github.com/owner/repository.git", folder: "/Users/you/code/repository" } as const;

function CopyButton({ text }: { text: string }) {
  const [done, setDone] = useState(false);
  useEffect(() => {
    if (!done) return;
    const t = setTimeout(() => setDone(false), 1500);
    return () => clearTimeout(t);
  }, [done]);
  return (
    <button
      type="button"
      onClick={() => {
        void navigator.clipboard?.writeText(text).catch(() => undefined);
        setDone(true);
      }}
      className={BTN}
    >
      {done ? <Check /> : <Copy />}
      {done ? "Copied" : "Copy"}
    </button>
  );
}

/** The design's AddRepository board: where the repository is, how much history, which branches, and
 *  keeping it in sync. The lake has no add call yet, so the dialog gives the crawl that does it. */
function AddRepositoryDialog({ start }: { start: string }) {
  const [kind, setKind] = useState<"url" | "folder">(start ? kindOf(start) : "url");
  const [source, setSource] = useState(start);
  const [history, setHistory] = useState<"all" | "recent">("all");
  const [depth, setDepth] = useState(500);
  const [branches, setBranches] = useState<"default" | "all">("default");
  useEffect(() => {
    const esc = (e: KeyboardEvent) => e.key === "Escape" && closeAdd();
    addEventListener("keydown", esc);
    addEventListener("hashchange", closeAdd);
    return () => {
      removeEventListener("keydown", esc);
      removeEventListener("hashchange", closeAdd);
    };
  }, []);
  const cmd = crawlCommand({ source, allBranches: branches === "all", depth: history === "recent" ? depth : 0 });
  const field = "bg-background h-9 w-full min-w-0 rounded-lg border px-3 text-[13px] outline-none focus-visible:border-foreground/40";
  return (
    <div
      className="fixed inset-0 z-50 flex items-start justify-center overflow-y-auto bg-black/50 px-4 pt-[10vh] pb-8"
      onPointerDown={(e) => e.target === e.currentTarget && closeAdd()}
    >
      <div role="dialog" aria-modal aria-label="Add a repository" className="bg-card w-full max-w-[560px] overflow-hidden rounded-[14px] border shadow-2xl">
        <div className="flex items-center justify-between border-b px-5 py-3.5">
          <h2 className="text-[15px] font-semibold">Add a repository</h2>
          <button type="button" onClick={closeAdd} aria-label="Close" className="text-muted-foreground hover:bg-accent hover:text-foreground flex size-7 items-center justify-center rounded-md">
            <X className="size-4" />
          </button>
        </div>
        <div className="flex flex-col gap-5 px-5 py-5">
          <div className="flex flex-col gap-2">
            <span className="text-[13px] font-medium">Where is it?</span>
            <div className="flex flex-wrap gap-2">
              <Seg label="Where is it?" value={kind} onChange={setKind} options={[["url", "Git URL"], ["folder", "Folder on this Mac"]]} />
              <input
                autoFocus
                value={source}
                onChange={(e) => setSource(e.target.value)}
                placeholder={PLACEHOLDER[kind]}
                aria-label={kind === "url" ? "Git URL" : "Folder on this Mac"}
                spellCheck={false}
                className={cn(field, "flex-1 basis-60 font-mono text-[12.5px]")}
              />
            </div>
            <p className="text-muted-foreground text-[12px] leading-5">
              Public repositories need nothing else. For a private one, ahto uses the Git sign-in this Mac already has.
            </p>
          </div>
          <div className="flex flex-col gap-2">
            <span className="text-[13px] font-medium">How much history</span>
            <div className="flex flex-wrap items-center gap-2">
              <Seg label="How much history" value={history} onChange={setHistory} options={[["all", "Everything"], ["recent", "Recent commits"]]} />
              {history === "recent" ? (
                <label className="text-muted-foreground flex items-center gap-2 text-[12.5px]">
                  the last
                  <input
                    type="number"
                    min={1}
                    value={depth}
                    onChange={(e) => setDepth(Math.max(1, Math.floor(Number(e.target.value) || 1)))}
                    className={cn(field, "h-8 w-24 font-mono")}
                    aria-label="Commits per branch"
                  />
                  commits of each branch
                </label>
              ) : null}
            </div>
          </div>
          <div className="flex flex-col gap-2">
            <span className="text-[13px] font-medium">Branches</span>
            <Seg label="Branches" value={branches} onChange={setBranches} options={[["default", "Default branch"], ["all", "All branches"]]} />
          </div>
          <div className="flex items-center justify-between gap-4" title={NO_RPC}>
            <span>
              <span className="block text-[13px] font-medium">Keep it in sync</span>
              <span className="text-muted-foreground block text-[12px]">Read new commits as people push. Not available yet.</span>
            </span>
            <span className="opacity-50">
              <Switch on={false} label="Keep it in sync" />
            </span>
          </div>
          <div className="bg-background rounded-lg border p-3">
            <div className="text-muted-foreground mb-2 text-[12px]">
              Adding from here comes with the lake&apos;s add call. Until then, run this in a terminal on this Mac:
            </div>
            <div className="flex items-center gap-2">
              <code className="min-w-0 flex-1 overflow-x-auto font-mono text-[12px] whitespace-nowrap">{cmd}</code>
              <CopyButton text={cmd} />
            </div>
          </div>
        </div>
        <div className="flex items-center justify-end gap-2 border-t px-5 py-3.5">
          <button type="button" onClick={closeAdd} className={BTN}>
            Cancel
          </button>
          <button type="button" disabled title={NO_RPC} className={BTN_PRI}>
            Add and read history
          </button>
        </div>
      </div>
    </div>
  );
}

// ── Pieces Home and Repositories share ──────────────────────────────────────

/** The design's sparkline: commits per month as one line, scaled to the busiest month. */
export function Spark({ values, className }: { values: number[]; className?: string }) {
  const max = Math.max(1, ...values);
  const step = values.length > 1 ? 100 / (values.length - 1) : 100;
  const points = values.map((v, i) => `${(i * step).toFixed(2)},${(22 - (v / max) * 20).toFixed(2)}`).join(" ");
  return (
    <svg viewBox="0 0 100 24" preserveAspectRatio="none" className={cn("h-6 w-full", className)} role="img" aria-label="Commits per month">
      <polyline points={points} fill="none" stroke="var(--tone-blue)" strokeWidth={1.5} strokeLinejoin="round" vectorEffect="non-scaling-stroke" />
    </svg>
  );
}

/** A few faces, overlapping, and how many people in all. */
export function Faces({ names, total, size = 20 }: { names: string[]; total: number; size?: number }) {
  return (
    <span className="flex items-center gap-2">
      <span className="flex -space-x-1.5 [&>span]:ring-2 [&>span]:ring-[var(--card)]">
        {names.map((n) => (
          <Avatar key={n} name={n} size={size} />
        ))}
      </span>
      <span className="text-muted-foreground font-mono text-[12px]">{total.toLocaleString("en")}</span>
    </span>
  );
}

/** A repository's state: read and in the lake, or not readable. */
export function RepoState({ r }: { r: RepoLake }) {
  return r.error ? (
    <span className="text-destructive flex items-center gap-1.5 text-[12px]" title={r.error}>
      <Dot tone="bad" className="size-1.5" /> Needs attention
    </span>
  ) : (
    <span className="flex items-center gap-1.5 text-[12px]">
      <Dot tone="ok" className="size-1.5" /> In sync
    </span>
  );
}

/** "github.com · master · 7f05d21". */
export const whereText = (r: RepoLake) =>
  [hostOf(r.repo), shortRef(r.branch) || "no branch", r.commit ? r.commit.slice(0, 7) : ""].filter(Boolean).join(" · ");

// ── #/code: the repositories ────────────────────────────────────────────────

type Filter = "all" | "ok" | "bad";
type Sort = "last" | "name" | "changes" | "size";
const SORTS: Record<Sort, [string, (a: RepoLake, b: RepoLake) => number]> = {
  last: ["last change", (a, b) => (b.latest[0]?.time ?? 0) - (a.latest[0]?.time ?? 0)],
  name: ["name", (a, b) => shortName(a.repo).localeCompare(shortName(b.repo))],
  changes: ["changes", (a, b) => commitsIn(b.months) - commitsIn(a.months)],
  size: ["size", (a, b) => sizeOf(b.files) - sizeOf(a.files)],
};

/** The design's Repositories board: every repository in the lake as a table, with an inspector. */
export function LakeRepos() {
  const lake = useLake();
  useCodeReload();
  const [filter, setFilter] = useState<Filter>("all");
  const [sort, setSort] = useState<Sort>("last");
  const [picked, setPicked] = useState<string | null>(null);
  const all = lake.data;
  const rows = useMemo(
    () => (all ?? []).filter((r) => filter === "all" || (filter === "bad") === !!r.error).sort(SORTS[sort][1]),
    [all, filter, sort],
  );
  const selected = rows.find((r) => r.repo === picked) ?? rows[0];
  const bad = all?.filter((r) => r.error).length ?? 0;
  return (
    <div className="mx-auto flex w-full max-w-6xl flex-col gap-5 px-6 py-7">
      <div className="flex flex-wrap items-end justify-between gap-4">
        <div>
          <div className={EYEBROW}>Local lake</div>
          <h1 className="mt-1 text-[24px] font-semibold tracking-[-0.01em]">Repositories</h1>
          <p className="text-muted-foreground mt-1 text-[13.5px]">Every repository ahto keeps in this lake, with its whole history.</p>
        </div>
        <button type="button" onClick={() => openAdd()} className={BTN_PRI}>
          <Plus /> Add repository
        </button>
      </div>
      <div className="flex flex-wrap items-center gap-2">
        {(
          [
            ["all", "All", all?.length],
            ["ok", "In sync", all ? all.length - bad : undefined],
            ["bad", "Needs attention", bad],
          ] as [Filter, string, number | undefined][]
        ).map(([id, text, n]) => (
          <button key={id} type="button" aria-pressed={filter === id} onClick={() => setFilter(id)} className={CHIP}>
            {text}
            {n !== undefined ? <span className="font-mono text-[11px] opacity-70">{n}</span> : null}
          </button>
        ))}
        <label className="text-muted-foreground relative ml-auto flex items-center text-[12.5px]">
          <span className="sr-only">Sort by</span>
          <select
            value={sort}
            onChange={(e) => setSort(e.target.value as Sort)}
            className="bg-background hover:border-foreground/25 h-7 appearance-none rounded-full border pr-7 pl-3 outline-none"
          >
            {Object.entries(SORTS).map(([id, [text]]) => (
              <option key={id} value={id}>
                Sort by {text}
              </option>
            ))}
          </select>
          <ChevronDown className="pointer-events-none absolute right-2.5 size-3.5" />
        </label>
      </div>
      {lake.error ? (
        <Note>The lake did not answer: {lake.error}</Note>
      ) : !all ? (
        <Note>Reading the lake…</Note>
      ) : (
        <div className="bg-card overflow-x-auto rounded-xl border">
          <table className="w-full min-w-[860px] text-left text-[13px]">
            <thead className="text-muted-foreground border-b text-[11.5px]">
              <tr className="[&>th]:px-3 [&>th]:py-2.5 [&>th]:font-medium">
                <th className="pl-4!">Repository</th>
                <th className="w-[130px]">Last 36 months</th>
                <th className="text-right">Changes</th>
                <th>People</th>
                <th className="text-right">Files</th>
                <th className="text-right">Size</th>
                <th>Last change</th>
                <th className="pr-4!">State</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((r) => (
                <RepoRow key={r.repo} r={r} selected={r === selected} onPick={() => setPicked(r.repo)} />
              ))}
              {!rows.length ? (
                <tr>
                  <td colSpan={8} className="text-muted-foreground px-4 py-6 text-center">
                    {all.length ? "No repository is in this state." : "The lake holds no repository yet."}
                  </td>
                </tr>
              ) : null}
              <tr>
                <td colSpan={8} className="p-2">
                  <button
                    type="button"
                    onClick={() => openAdd()}
                    className="text-muted-foreground hover:border-foreground/25 hover:text-foreground flex w-full items-center justify-center gap-2 rounded-lg border border-dashed py-3 text-[13px] transition-colors"
                  >
                    <Plus className="size-3.5" /> Add another repository: a Git URL or a folder on this Mac
                  </button>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      )}
      <p className="text-muted-foreground text-[12px]">
        A repository being read shows its progress in the State column and in the bell; the lenses can open it as soon as its commits are in.
      </p>
      {selected ? (
        <RightPanel>
          <RepoInspector r={selected} />
        </RightPanel>
      ) : null}
    </div>
  );
}

function RepoRow({ r, selected, onPick }: { r: RepoLake; selected: boolean; onPick: () => void }) {
  const last = r.latest[0];
  const people = r.people ?? [];
  return (
    <tr
      onClick={onPick}
      aria-selected={selected}
      className="hover:bg-accent/50 aria-selected:bg-accent/70 cursor-pointer border-b last:border-b-0 [&>td]:px-3 [&>td]:py-3"
    >
      <td className="pl-4!">
        <a href={overviewOf(r.repo)} onClick={(e) => e.stopPropagation()} className="font-semibold hover:underline">
          {shortName(r.repo)}
        </a>
        <div className="text-muted-foreground mt-0.5 font-mono text-[11px]">{whereText(r)}</div>
      </td>
      <td>{r.months.length ? <Spark values={r.months.slice(-36).map((m) => m.commits)} /> : null}</td>
      <td className="text-right font-mono">{r.error ? "–" : commitsIn(r.months).toLocaleString("en")}</td>
      <td>{r.people ? <Faces names={people.slice(0, 3).map((p) => p.name)} total={people.length} /> : <span className="text-muted-foreground">–</span>}</td>
      <td className="text-right font-mono">{r.error ? "–" : r.filesTotal.toLocaleString("en")}</td>
      <td className="text-right font-mono" title={r.cut ? "At least: more files than the lake listed" : undefined}>
        {r.error ? "–" : `${r.cut ? "≥ " : ""}${bytesText(sizeOf(r.files))}`}
      </td>
      <td>
        {last ? (
          <>
            <div>{dayText(last.time)}</div>
            <div className="text-muted-foreground text-[11.5px]">{last.author}</div>
          </>
        ) : (
          <span className="text-muted-foreground">–</span>
        )}
      </td>
      <td className="pr-4!">
        <RepoState r={r} />
      </td>
    </tr>
  );
}

/** The Repositories inspector: the selected repository's source, what the lake holds of it, who knows it
 *  best, and the managing that waits on the lake's calls. */
function RepoInspector({ r }: { r: RepoLake }) {
  const span = spanOf([r]);
  const peak = busiest(r.months);
  const people = r.people ?? [];
  const folder = hostOf(r.repo) === "this Mac";
  return (
    <>
      <Sec title="Selected">
        <div className="text-[15px] font-semibold">{shortName(r.repo)}</div>
        <div className="mt-1.5">
          <RepoState r={r} />
        </div>
        <div className="mt-3 flex gap-2">
          <a href={overviewOf(r.repo)} className={BTN_PRI}>
            Open
          </a>
          <button type="button" disabled title={NO_RPC} className={BTN}>
            Sync now
          </button>
        </div>
      </Sec>
      <Sec title="Source">
        <Kv
          rows={[
            [folder ? "Folder" : "Remote", <span title={r.repo}>{r.repo}</span>],
            ["Branch", shortRef(r.branch) || "none"],
            ["Head", r.commit ? <span title={r.commit}>{r.commit.slice(0, 7)}</span> : "–"],
            ["Hashes", r.format === "sha256" ? "SHA-256" : r.format === "sha1" ? "SHA-1" : r.format || "–"],
          ]}
        />
      </Sec>
      <Sec title="In the lake">
        {r.error ? (
          <p className="text-destructive text-[12.5px]">{r.error}</p>
        ) : (
          <Kv
            rows={[
              ["History", span.first && span.last ? `${dayText(span.first)} to ${dayText(span.last)}` : "–"],
              ["Changes", `${commitsIn(r.months).toLocaleString("en")}${r.people ? ` by ${plural(people.length, "person", "people")}` : ""}`],
              ["Files", `${r.filesTotal.toLocaleString("en")} in ${plural(foldersOf(r.files), "folder")} · ${r.cut ? "≥ " : ""}${bytesText(sizeOf(r.files))}`],
              ["Busiest", peak ? `${monthText(peak.start)}, ${plural(peak.commits, "change")}` : "–"],
            ]}
          />
        )}
      </Sec>
      {people.length ? (
        <Sec title="Knows it best">
          <ul className="flex flex-col gap-2">
            {people.slice(0, 3).map((p) => (
              <li key={p.email || p.name} className="flex items-center gap-2.5 text-[12.5px]">
                <Avatar name={p.name} />
                <span className="min-w-0 flex-1 truncate">{p.name}</span>
                <span className="text-muted-foreground font-mono text-[11.5px]">{plural(p.commits, "change")}</span>
              </li>
            ))}
          </ul>
        </Sec>
      ) : null}
      <Sec title="Manage">
        <div className="flex flex-col gap-1.5" title={NO_RPC}>
          {["Sync settings for this repository", "Read the history again from the start", "Remove from the lake"].map((t) => (
            <button key={t} type="button" disabled className={cn(BTN, "justify-start", t.startsWith("Remove") && "text-destructive")}>
              {t}
            </button>
          ))}
          <p className="text-muted-foreground mt-1 text-[11.5px]">Not available yet: the lake has no calls for these.</p>
        </div>
      </Sec>
    </>
  );
}

// ── A lens opened from the lake ─────────────────────────────────────────────

/** The address of a lens at a repository's default branch; History is its commits. */
export const lensAt = (lens: Lens | "history", repo: string) =>
  lens === "history" ? formatCode({ view: "commits", repo, ref: "HEAD", path: "" }) : formatCode({ view: lens, repo, ref: "HEAD", path: "" });

/** History, Query, City, Security or Canvas from the lake's rail: with one repository it opens there; with
 *  more it asks which. */
export function LensAtLake({ lens, title }: { lens: Lens | "history"; title: string }) {
  const repos = useRepos();
  const list = repos.data;
  useEffect(() => {
    if (list?.length === 1) location.replace(lensAt(lens, list[0].name));
  }, [list, lens]);
  if (repos.error) return <Note>The lake did not answer: {repos.error}</Note>;
  if (!list || list.length === 1) return <Note>Opening {title}…</Note>;
  return (
    <div className="mx-auto flex w-full max-w-3xl flex-col gap-4 px-6 py-10">
      <div>
        <div className={EYEBROW}>{title}</div>
        <h1 className="mt-1 text-[22px] font-semibold">{list.length ? "Which repository?" : "Add a repository first"}</h1>
        <p className="text-muted-foreground mt-1 text-[13.5px]">
          {list.length ? `${title} looks at one repository at a time.` : `${title} reads a repository from the lake, and the lake is empty.`}
        </p>
      </div>
      {list.length ? (
        <ul className="bg-card divide-y overflow-hidden rounded-xl border">
          {list.map((r) => (
            <li key={r.id}>
              <a href={lensAt(lens, r.name)} className="hover:bg-accent flex items-center gap-3 px-4 py-3 transition-colors">
                <FolderGit2 className="text-muted-foreground size-4" />
                <span className="font-semibold">{shortName(r.name)}</span>
                <span className="text-muted-foreground ml-auto font-mono text-[11.5px]">{shortRef(r.defaultBranch)}</span>
              </a>
            </li>
          ))}
        </ul>
      ) : (
        <button type="button" onClick={() => openAdd()} className={cn(BTN_PRI, "self-start")}>
          <Plus /> Add repository
        </button>
      )}
    </div>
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

/** The lake's status bar, as the design writes it: its state and totals, and where the gateway listens. */
function LakeStatus() {
  const lake = useLake();
  const listen = useNotifications().gateway.data?.info.listen;
  const t = lake.data ? totalsOf(lake.data) : null;
  const bad = lake.data?.filter((r) => r.error).length ?? 0;
  return (
    <StatusFooter>
      <LakeDot error={lake.error} ok={!!lake.data?.length && !bad}>
        {!lake.data
          ? "reading the lake"
          : !lake.data.length
            ? "lake is empty"
            : bad
              ? `${plural(bad, "repository", "repositories")} need attention`
              : "lake in sync"}
      </LakeDot>
      {t ? (
        <>
          <span>{plural(t.repos, "repository", "repositories")}</span>
          <span className="max-md:hidden">{plural(t.changes, "change")}</span>
          {t.people !== null ? <span className="max-md:hidden">{plural(t.people, "person", "people")}</span> : null}
          <span className="max-lg:hidden">{plural(t.files, "file")}</span>
          <span className="max-lg:hidden">{bytesText(t.size)}</span>
        </>
      ) : null}
      <a href="#/settings?pane=about" className="hover:text-foreground ml-auto" title="Settings › About and system">
        This Mac{listen ? ` · ${listen}` : ""}
      </a>
    </StatusFooter>
  );
}

/** Every page outside a repository, in the workbench's window (app.tsx). `rail` is the app's pages in order
 *  (⌥1… goes to them), `foot` sits at the rail's bottom (Settings). */
export function LakeShell({
  rail,
  foot,
  mainClass,
  children,
}: {
  rail: RailItem[];
  foot: RailItem[];
  mainClass?: string;
  children: ReactNode;
}) {
  const repos = useRepos();
  const add = useAdding();
  const keys = useWorkbenchKeys(
    useCallback((i: number) => rail[i] && (location.hash = rail[i].href.replace(/^#/, "")), [rail]),
    rail.length,
  );
  return (
    <Shell
      top={<TopBar picker={<LakePicker />} find="Go to a repository or a page" onFind={keys.open} />}
      rail={rail}
      railLabel="Pages"
      foot={foot}
      status={<LakeStatus />}
      overlay={
        add ? (
          <AddRepositoryDialog key={add.source} start={add.source} />
        ) : keys.finding ? (
          <GoToPlace pages={[...rail, ...foot]} repos={repos.data ?? []} onClose={keys.close} />
        ) : null
      }
      mainClass={mainClass}
    >
      {children}
    </Shell>
  );
}
