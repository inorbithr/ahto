// The lake level of ahto (atlas/prd/0002-ahto-ui-code-browser.md, "The lake pages"; design canvas boards
// Repositories and AddRepository): every page that is not at a repository, in the same window as the
// workbench (views/workbench.tsx `Shell`): the top bar with the "Local lake" picker and ⌘K, the icon rail
// (Home and Repositories, then the lenses, Settings at the foot) and the lake's status bar. Here too: the
// Repositories table with its inspector, the add dialog and the lenses opened from the lake.
// Written for ahto on 2026-11-24 (chunk 10), rebuilt the same day for the lake pages. Every number comes
// from the lake (lake-data.ts); controls the lake has no call for yet are shown disabled and say so.
import {
  ArrowRight,
  Building2,
  Check,
  ChevronDown,
  Circle,
  Database,
  FolderGit2,
  GitBranch,
  Layers,
  LoaderCircle,
  Pin,
  Plus,
  Search,
  Shapes,
  ShieldCheck,
  X,
} from "lucide-react";
import { cn } from "@inorbithr/ui/frame/cn";
import { timestampMs } from "@bufbuild/protobuf/wkt";
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
  type ReactNode,
} from "react";
import { RPC, READ_ONLY, serverText, useLoad } from "../api.ts";
import { keepOpen } from "../watch.ts";
import { togglePin, usePins } from "../pins.ts";
import { BrowseButton, FolderBrowser } from "./folders.tsx";
import { dayText, whenText } from "../format.ts";
import { useNow } from "../pages.tsx";
import {
  addRepository,
  connectSyncJobs,
  listSyncJobs,
  refreshSource,
  removeRepository,
  setSyncSchedule,
  syncRepository,
  type AddRequest,
  type SyncJob,
} from "../source.ts";
import {
  crawlCommand,
  foldJobs,
  intervalChoices,
  intervalText,
  jobActive,
  jobSeconds,
  jobTime,
  kindOf,
  refsFrom,
  resultText,
  spanText,
  STAGES,
  stageIndex,
  stageText,
  syncOf,
  syncRefusal,
  untilText,
  type RepoSync,
} from "../sync.ts";
import { formatCode, overviewOf, shortRef, type Lens } from "../code-route.ts";
import { bytesText, msText } from "../format.ts";
import { localStore } from "../local.ts";
import {
  busiest,
  commitsIn,
  hostOf,
  LakeLoad,
  loadRepoLake,
  repoDone,
  STEPS,
  timeLeft,
  type LakeLoadView,
  type RepoLoad,
  type Step,
  spanOf,
  totalsOf,
  troubleOf,
  type RepoLake,
  repoLineOf,
  type RepoLine,
  cardMonths,
  monthlyLine,
} from "../lake-data.ts";
import {
  listRepositoriesPage,
  type RepoQuery,
  type Repository,
} from "../source.ts";
import { useMore } from "../paging.ts";
import { ReadOnly, useAllowed, useNotifications } from "../notifications.tsx";
import {
  Avatar,
  CloseButton,
  InspectorHead,
  CopyButton,
  Dot,
  EYEBROW,
  MoreFooter,
  Note,
  ReadFailed,
  outlineButton,
  PersonName,
  primaryButton,
  Seg,
  Switch,
  useDebounced,
  useMedia,
  WIDE,
} from "../parts.tsx";
import {
  listRepositories,
  sourceGeneration,
  subscribeSource,
} from "../source.ts";
import { SearchDialog } from "./search.tsx";
import { useSourceLoad } from "./code.tsx";
import {
  Kv,
  LakeDot,
  RepoMenu,
  RightPanel,
  Sec,
  Shell,
  shortName,
  StatusFooter,
  TopBar,
  useWorkbenchKeys,
  type RailItem,
} from "./workbench.tsx";

/** The lake's repositories alone (one shared ListRepositories), for what needs no more than the list. */
export const useRepos = () => useSourceLoad(listRepositories, "repos");
export const plural = (n: number, one: string, many = `${one}s`) =>
  `${n.toLocaleString("en")} ${n === 1 ? one : many}`;
const monthText = (ms: number) =>
  new Date(ms).toLocaleDateString("en", {
    month: "long",
    year: "numeric",
    timeZone: "UTC",
  });

/** The design's buttons: `.btn`, and `.btn.pri` (white on the dark page). */
export const BTN = outlineButton;
export const BTN_PRI = primaryButton;
/** The design's chips: rounded, on #141414 with a #2e2e2e line. */
export const CHIP =
  "bg-muted/40 hover:border-foreground/25 aria-pressed:bg-accent aria-pressed:text-foreground text-muted-foreground inline-flex h-7 items-center gap-1.5 rounded-full border px-3 text-[12.5px] transition-colors";

// ── The lake, read once for every page ──────────────────────────────────────

let lakeCache: { gen: number; p: Promise<RepoLake[]>; load: LakeLoad } | null =
  null;

/** This browser's note of how long each repository, and the whole lake ("*"), took to read the last time: the
 *  preloader's estimate until the files stream gives a rate. */
export const TOOK_KEY = "ahto.lake.took";
function tookRead(): Record<string, number> {
  try {
    const v: unknown = JSON.parse(localStore()?.getItem(TOOK_KEY) ?? "{}");
    return v && typeof v === "object"
      ? Object.fromEntries(
          Object.entries(v).filter(([, n]) => typeof n === "number" && n > 0),
        )
      : {};
  } catch {
    return {};
  }
}
function tookWrite(name: string, ms: number) {
  try {
    localStore()?.setItem(
      TOOK_KEY,
      JSON.stringify({ ...tookRead(), [name]: Math.round(ms) }),
    );
  } catch {
    /* no room: the next load measures again */
  }
}

/** Every repository read at its default branch, shared by Home, Repositories and the status bar, and read
 *  again when the lake moves (`refreshSource` bumps the generation). A failed read is not kept. `load` follows
 *  it read by read for the preloader. */
function readLake(gen: number): Promise<RepoLake[]> {
  if (lakeCache?.gen !== gen) {
    const load = new LakeLoad(tookRead());
    const p = listRepositories().then((rs) => {
      load.listed(rs);
      return Promise.all(
        rs.map((r) =>
          loadRepoLake(r, Date.now(), load).then((x) => {
            const took = load.finish(x);
            if (!x.error) tookWrite(x.repo, took);
            return x;
          }),
        ),
      );
    });
    p.then(
      (rs) => {
        const took = load.end();
        if (rs.length && !rs.some((r) => r.error)) tookWrite("*", took);
      },
      (e: unknown) => {
        load.end(e instanceof Error ? e.message : String(e));
        if (lakeCache?.p === p) lakeCache = null;
      },
    );
    lakeCache = { gen, p, load };
  }
  return lakeCache.p;
}

export function useLake() {
  const gen = useSyncExternalStore(subscribeSource, sourceGeneration);
  return useLoad(() => readLake(gen), `lake\u0000${gen}`);
}

const still = () => () => {};
const none = () => null;
/** The lake's load as it goes, read by read; null when no load of this generation has started. */
export function useLakeLoad(): LakeLoadView | null {
  const gen = useSyncExternalStore(subscribeSource, sourceGeneration);
  const load = lakeCache?.gen === gen ? lakeCache.load : null;
  return useSyncExternalStore(
    load ? load.subscribe : still,
    load ? load.snapshot : none,
  );
}

// ── The preloader: the lake's load, read by read ────────────────────────────

// Short enough for five in a row at 720 px; the title says the whole read.
const STEP_TEXT: Record<Step, [string, string]> = {
  head: ["Head", "The default branch's head"],
  months: ["Months", "Changes by month"],
  people: ["People", "The people who made changes"],
  files: [
    "Files",
    "Its files, bytes, lines and folders added up, and the files changed most",
  ],
  latest: ["Latest", "The latest changes"],
};
const stepMs = (ms: number) => (ms < 100 ? "<0.1 s" : msText(ms));

/** A read's mark: waiting, running, done or failed. */
function StepMark({
  s,
}: {
  s: { start?: number; end?: number; failed?: boolean };
}) {
  if (s.failed)
    return (
      <X
        className="size-3.5 shrink-0 text-[var(--tone-red)]"
        aria-label="failed"
      />
    );
  if (s.end)
    return (
      <Check
        className="size-3.5 shrink-0 text-[var(--tone-green)]"
        aria-label="done"
      />
    );
  if (s.start)
    return (
      <LoaderCircle
        className="size-3.5 shrink-0 animate-spin text-[var(--tone-blue)]"
        aria-label="reading"
      />
    );
  return (
    <Circle
      className="text-muted-foreground/50 size-3.5 shrink-0"
      aria-label="waiting"
    />
  );
}

/** A thin bar, `value` 0 to 1. */
function LoadBar({ value, className }: { value: number; className?: string }) {
  return (
    <span
      className={cn(
        "bg-muted block h-1 overflow-hidden rounded-full",
        className,
      )}
    >
      <span
        className="block h-full rounded-full bg-[var(--tone-blue)] transition-[width] duration-300"
        style={{
          width: `${Math.round(Math.max(0, Math.min(1, value)) * 100)}%`,
        }}
      />
    </span>
  );
}

/** One repository as it loads: each read with its mark and time, and what the repository holds once it is read. */
function RepoLoadRow({ r, now }: { r: RepoLoad; now: number }) {
  const left = r.end
    ? null
    : timeLeft({ start: r.start, listed: r.start, repos: [r] }, now);
  return (
    <li className="flex flex-col gap-2.5 px-4 py-3.5">
      <div className="flex min-w-0 items-center gap-2">
        <FolderGit2 className="text-muted-foreground size-4 shrink-0" />
        <span className="truncate text-[14px] font-semibold">
          {shortName(r.repo)}
        </span>
        <span className="text-muted-foreground shrink-0 font-mono text-[11.5px]">
          {shortRef(r.branch)}
        </span>
        <span className="text-muted-foreground ml-auto shrink-0 font-mono text-[11.5px]">
          {r.done?.error ? (
            <span className="text-[var(--tone-red)]">could not be read</span>
          ) : r.end ? (
            <span className="text-foreground">
              read in {msText(r.end - r.start)}
            </span>
          ) : left !== null ? (
            `about ${msText(left)} left`
          ) : (
            `${msText(now - r.start)} so far`
          )}
        </span>
      </div>
      <LoadBar value={repoDone(r)} />
      <ul className="grid grid-cols-2 gap-x-4 gap-y-1.5 text-[12px] sm:grid-cols-5">
        {STEPS.map((s) => {
          const st = r.steps[s];
          return (
            <li
              key={s}
              title={STEP_TEXT[s][1]}
              className={cn(
                "flex min-w-0 items-center gap-1.5",
                !st.start && "text-muted-foreground",
              )}
            >
              <StepMark s={st} />
              <span className="truncate">{STEP_TEXT[s][0]}</span>
              <span className="text-muted-foreground ml-auto shrink-0 font-mono text-[11px] sm:ml-1">
                {st.end ? stepMs(st.end - (st.start ?? st.end)) : ""}
              </span>
            </li>
          );
        })}
      </ul>
      {r.done && !r.done.error ? (
        <p className="text-muted-foreground font-mono text-[11.5px]">
          {[
            plural(r.done.changes, "change"),
            r.done.people !== null
              ? plural(r.done.people, "person", "people")
              : "",
            plural(r.done.files, "file"),
          ]
            .filter(Boolean)
            .join(" · ")}
        </p>
      ) : null}
    </li>
  );
}

/** What a page shows while the lake loads: every repository and each of its reads as it starts and ends, and the
 *  time left from what was measured (what the last load took in this browser); it says it is measuring rather than
 *  guess. Home and Repositories show it. */
export function LakeLoading() {
  const v = useLakeLoad();
  const now = useNow(200);
  if (!v) return <Note>Reading the lake…</Note>;
  const left = timeLeft(v, now);
  const reads = v.repos.length * STEPS.length;
  const readsDone = v.repos.reduce(
    (n, r) => n + STEPS.filter((s) => r.steps[s].end).length,
    0,
  );
  const share = v.repos.length
    ? v.repos.reduce((n, r) => n + repoDone(r), 0) / v.repos.length
    : 0;
  return (
    <div
      role="status"
      aria-live="polite"
      aria-busy="true"
      className="mx-auto flex w-full max-w-3xl flex-col gap-4 px-4 py-8 sm:px-6 sm:py-12"
    >
      <div className="flex flex-wrap items-end justify-between gap-x-6 gap-y-2">
        <div className="min-w-0">
          <div className={EYEBROW}>Local lake</div>
          <h1 className="mt-1.5 flex items-center gap-2.5 text-[22px] font-semibold tracking-[-0.02em]">
            <LoaderCircle className="size-5 animate-spin text-[var(--tone-blue)]" />{" "}
            Reading the lake
          </h1>
          <p className="text-muted-foreground mt-1 text-[13px]">
            {!v.listed
              ? "Listing the repositories…"
              : [
                  plural(v.repos.length, "repository", "repositories"),
                  `${readsDone} of ${reads} reads done`,
                ].join(" · ")}
          </p>
        </div>
        <div className="text-right">
          <div className="font-mono text-[20px] font-semibold tabular-nums">
            {left !== null ? `~${msText(left)}` : msText(now - v.start)}
          </div>
          <div className="text-muted-foreground text-[12px]">
            {left !== null ? "left" : "so far, measuring the time left"}
            {v.took ? ` · last time ${msText(v.took)}` : ""}
          </div>
        </div>
      </div>
      <LoadBar value={v.listed ? share : 0} className="h-1.5" />
      <ul className="bg-card divide-y overflow-hidden rounded-xl border">
        {v.listed ? (
          v.repos.map((r) => <RepoLoadRow key={r.repo} r={r} now={now} />)
        ) : (
          <li className="text-muted-foreground flex items-center gap-2 px-4 py-3.5 text-[13px]">
            <LoaderCircle className="size-3.5 animate-spin text-[var(--tone-blue)]" />{" "}
            Asking the lake which repositories it holds
          </li>
        )}
      </ul>
      <p className="text-muted-foreground text-[12px] leading-normal">
        Each repository is read at its default branch: its head, its changes by
        month, its people, its files and its latest changes. The time left comes
        from how long the last read took in this browser.
      </p>
    </div>
  );
}

// ── The add and sync jobs, followed for every page ──────────────────────────

type Jobs = { jobs: SyncJob[] | null; error: string | null; ended: number };
let jobs: Jobs = { jobs: null, error: null, ended: 0 };
const jobListeners = new Set<() => void>();
let jobTimer: ReturnType<typeof setTimeout> | undefined;
let jobCtl: AbortController | null = null;
/** The open WatchSyncJobs, or null while polling (a gateway without the watch) or when no page shows jobs. */
let jobWatch: (() => void) | null = null;
/** Jobs seen waiting or running, and every job seen at all once the first list is in: a job that ends,
 *  or one that came and went between two looks, is told apart from the ones that had ended before. */
const wasActive = new Set<string>();
const known = new Set<string>();
let primed = false;

const setJobs = (next: Jobs) => {
  jobs = next;
  jobListeners.forEach((on) => on());
};

/** Notes the jobs in `seen` (all of them, or the ones that changed): how many ended since they were last
 *  seen, and whether one that ended wrote something new, which reads the lake again (`refreshSource`). */
function noteJobs(seen: SyncJob[]): number {
  let moved = false;
  let ended = 0;
  for (const j of seen) {
    const was = wasActive.has(j.id) || (primed && !known.has(j.id));
    known.add(j.id);
    if (jobActive(j)) {
      wasActive.add(j.id);
      continue;
    }
    wasActive.delete(j.id);
    if (!was) continue;
    ended++;
    if (j.state === "done" && j.result?.status !== "unchanged") moved = true;
  }
  primed = true;
  if (moved) refreshSource();
  return ended;
}

/** The jobs as WatchSyncJobs tells them: the whole list first, then each change as it happens. On a gateway
 *  without the watch, `pollJobs` instead. */
function watchJobs() {
  jobWatch?.();
  jobWatch = keepOpen(
    connectSyncJobs(""),
    (m) => {
      const ended = noteJobs(m.jobs);
      setJobs({
        jobs: foldJobs(jobs.jobs, m),
        error: null,
        ended: jobs.ended + ended,
      });
    },
    {
      onState: (s, e) =>
        s === "retrying" && setJobs({ ...jobs, error: serverText(e) }),
      onUnserved: () => {
        jobWatch = null;
        void pollJobs();
      },
    },
  );
}

/** Lists the jobs, then looks again in 1 s while one is waiting or running, else in 10 s: for a gateway
 *  without WatchSyncJobs. */
async function pollJobs() {
  clearTimeout(jobTimer);
  jobCtl?.abort();
  const ctl = (jobCtl = new AbortController());
  let next = jobs;
  try {
    const list = await listSyncJobs("", ctl.signal);
    next = { jobs: list, error: null, ended: jobs.ended + noteJobs(list) };
  } catch (e) {
    if (ctl.signal.aborted) return;
    next = { ...jobs, error: serverText(e) };
  }
  setJobs(next);
  if (jobListeners.size)
    jobTimer = setTimeout(pollJobs, next.jobs?.some(jobActive) ? 1000 : 10_000);
}

function subscribeJobs(on: () => void) {
  jobListeners.add(on);
  if (jobListeners.size === 1) watchJobs();
  return () => {
    jobListeners.delete(on);
    if (jobListeners.size) return;
    jobWatch?.();
    jobWatch = null;
    clearTimeout(jobTimer);
    jobCtl?.abort();
  };
}

/** The jobs the server remembers (its last 200), newest first, kept current while a page shows them. */
export const useJobs = () => useSyncExternalStore(subscribeJobs, () => jobs);

/** A job the server just queued: shown at once, and followed from here (the watch tells its changes; a
 *  polling list looks again now). */
export function followJob(j: SyncJob) {
  wasActive.add(j.id);
  known.add(j.id);
  setJobs({
    ...jobs,
    jobs: [j, ...(jobs.jobs ?? []).filter((o) => o.id !== j.id)],
  });
  if (!jobWatch) void pollJobs();
}

/** A repository's jobs, by its id, or by its name for an add whose crawl has started. */
const jobsOf = (all: SyncJob[] | null, repo: string, id = "") =>
  (all ?? []).filter((j) => (id && j.repo === id) || j.repoName === repo);

/** The job running for a repository: from the job list once it is in, else the one the lake listed with it. */
const activeJob = (
  all: Jobs,
  r: { repo: string; sync?: RepoSync },
): SyncJob | undefined =>
  all.jobs
    ? jobsOf(all.jobs, r.repo, r.sync?.id).find(jobActive)
    : jobActive(r.sync?.job)
      ? r.sync?.job
      : undefined;

/** Where a job is: its stage in words, the time it has run, and a bar over the steps while it runs. */
export function JobProgress({ job }: { job: SyncJob }) {
  const active = jobActive(job);
  const now = useNow(active ? 1000 : 0);
  const from = job.startTime ?? job.queueTime;
  const secs = active
    ? from
      ? (now - timestampMs(from)) / 1000
      : null
    : jobSeconds(job);
  const at = stageIndex(job);
  return (
    <div className="flex flex-col gap-1.5" role="status">
      <div className="flex items-center gap-2 text-[12.5px]">
        <Dot
          tone={active ? "running" : job.state === "failed" ? "bad" : "ok"}
          className="size-1.5"
        />
        <span className="font-medium">{stageText(job)}</span>
        {secs !== null && secs >= 1 ? (
          <span className="text-muted-foreground ml-auto font-mono text-[11.5px]">
            {spanText(secs)}
          </span>
        ) : null}
      </div>
      {active ? (
        <div className="flex gap-1" aria-hidden>
          {STAGES.map((s, i) => (
            <span
              key={s}
              className={cn(
                "h-1 flex-1 rounded-full",
                i < at
                  ? "bg-[var(--tone-blue)]"
                  : i === at
                    ? "animate-pulse bg-[var(--tone-blue)]"
                    : "bg-muted",
              )}
            />
          ))}
        </div>
      ) : null}
    </div>
  );
}

/** How often the server syncs a repository, as a select; `off` offers Off too. */
export function IntervalSelect({
  value,
  onChange,
  disabled,
  label,
  off = true,
}: {
  value: number;
  onChange: (s: number) => void;
  disabled?: boolean;
  label: string;
  off?: boolean;
}) {
  return (
    <label className="relative inline-flex items-center">
      <span className="sr-only">{label}</span>
      <select
        value={value}
        disabled={disabled}
        onChange={(e) => onChange(Number(e.target.value))}
        className="bg-background hover:border-foreground/25 h-8 appearance-none rounded-md border pr-7 pl-2.5 text-[12.5px] outline-none disabled:opacity-50"
      >
        {intervalChoices(value)
          .filter((s) => off || s > 0)
          .map((s) => (
            <option key={s} value={s}>
              {intervalText(s)}
            </option>
          ))}
      </select>
      <ChevronDown className="text-muted-foreground pointer-events-none absolute right-2 size-3.5" />
    </label>
  );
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

export const PLACEHOLDER = {
  url: "https://github.com/owner/repository.git",
  folder: "/Users/you/code/repository",
} as const;

/** Where the server reads a folder and signs in to Git: this Mac, or the machine it runs on. */
function useServerPlace() {
  const info = useNotifications().gateway.data?.info;
  const remote = info?.allow_remote === true;
  const machine = remote
    ? "the server's machine"
    : info?.os === "darwin"
      ? "this Mac"
      : "this machine";
  return {
    remote,
    machine,
    folder: remote
      ? "Folder on the server"
      : info?.os === "darwin"
        ? "Folder on this Mac"
        : "Folder on this machine",
  };
}

/** The design's AddRepository board: where the repository is, how much history, which branches and tags,
 *  and keeping it in sync. Adding queues a job on the server (AddRepository); the dialog follows it to
 *  the end, and the server keeps going when the dialog is closed. */
function AddRepositoryDialog({ start }: { start: string }) {
  const place = useServerPlace();
  const [picked, setPicked] = useState<"url" | "folder">(
    start ? kindOf(start) : "url",
  );
  const [source, setSource] = useState(start);
  const [history, setHistory] = useState<"all" | "recent">("all");
  const [depth, setDepth] = useState(500);
  const [branches, setBranches] = useState<"default" | "all" | "chosen">(
    "default",
  );
  const [branchText, setBranchText] = useState("");
  const [tagText, setTagText] = useState("");
  // On by default: since 185baa6 the server syncs a repository with no interval of its own on the lake's
  // default (lake.sync_interval, 5 minutes), so an add with 0 is not "off" any more.
  const [keep, setKeep] = useState(true);
  const [interval, setInterval_] = useState(300);
  const [sending, setSending] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [jobId, setJobId] = useState<string | null>(null);
  // The folder picker, for a folder on this machine; a server that accepts other machines lists none.
  const [browsing, setBrowsing] = useState(false);
  const sourceBox = useRef<HTMLInputElement>(null);
  const all = useJobs();
  const job = jobId ? all.jobs?.find((j) => j.id === jobId) : undefined;
  useEffect(() => {
    const esc = (e: KeyboardEvent) => e.key === "Escape" && closeAdd();
    addEventListener("keydown", esc);
    addEventListener("hashchange", closeAdd);
    return () => {
      removeEventListener("keydown", esc);
      removeEventListener("hashchange", closeAdd);
    };
  }, []);
  // The server tells a folder from a URL by its text, so what is typed decides; the switch only says
  // which one is about to be typed.
  const kind = source.trim() ? kindOf(source) : picked;
  const relative = /^\.\.?(\/|$)/.test(source.trim());
  const canBrowse = kind === "folder" && !place.remote;
  const req: AddRequest = {
    url: source.trim(),
    depth: history === "recent" ? depth : 0,
    branches: branches === "chosen" ? refsFrom(branchText) : [],
    tags: branches === "chosen" ? refsFrom(tagText) : [],
    allBranches: branches === "all",
    intervalSeconds: keep ? interval : 0,
  };
  const canAdd = useAllowed(RPC.addRepository);
  const blocked = !canAdd || !req.url || relative || (kind === "folder" && place.remote);
  const add = () => {
    if (blocked || sending) return;
    setSending(true);
    setError(null);
    addRepository(req)
      .then((j) => {
        followJob(j);
        setJobId(j.id);
      })
      .catch((e: unknown) => setError(syncRefusal(e)))
      .finally(() => setSending(false));
  };
  const again = () => {
    setJobId(null);
    setSource("");
    setError(null);
  };
  const name = job?.repoName || job?.input || req.url;
  return (
    <div
      className="fixed inset-0 z-50 flex items-start justify-center overflow-y-auto bg-black/50 px-4 pt-[10vh] pb-8"
      onPointerDown={(e) => e.target === e.currentTarget && closeAdd()}
    >
      <div
        role="dialog"
        aria-modal
        aria-label="Add a repository"
        className="bg-card w-full max-w-[560px] overflow-hidden rounded-[14px] border shadow-2xl"
      >
        <div className="flex items-center justify-between border-b px-5 py-3.5">
          <h2 className="text-[15px] font-semibold">Add a repository</h2>
          <CloseButton onClick={closeAdd} />
        </div>
        {jobId ? (
          <div className="flex flex-col gap-4 px-5 py-5">
            <div>
              <div
                className="truncate font-mono text-[13px] font-medium"
                title={name}
              >
                {name}
              </div>
              {job?.kind === "sync" ? (
                <p className="text-muted-foreground mt-1 text-[12.5px]">
                  The lake has this repository already, so the server is syncing
                  it instead.
                </p>
              ) : null}
            </div>
            {job ? (
              <JobProgress job={job} />
            ) : (
              <p className="text-muted-foreground text-[12.5px]">
                Asking the server how far it is…
              </p>
            )}
            {jobActive(job) ? (
              <p className="text-muted-foreground text-[12px] leading-5">
                You can close this: the server keeps going, and Repositories and
                the status bar show how far it is.
              </p>
            ) : job?.state === "done" ? (
              <div className="text-[12.5px] leading-5">
                <p>{resultText(job.result)}</p>
                {job.result?.warning ? (
                  <p className="text-muted-foreground mt-1">
                    {serverText(job.result.warning)}
                  </p>
                ) : null}
              </div>
            ) : job?.state === "failed" ? (
              <p className="text-destructive text-[12.5px] leading-5">
                {serverText(job.error)}
              </p>
            ) : null}
            {all.error ? (
              <p className="text-muted-foreground text-[12px]">
                The job list did not answer: {all.error}. Trying again.
              </p>
            ) : null}
          </div>
        ) : (
          <form
            id="add-repository"
            onSubmit={(e) => {
              e.preventDefault();
              add();
            }}
            className="flex flex-col gap-5 px-5 py-5"
          >
            <div className="flex flex-col gap-2">
              <span className="text-[13px] font-medium">Where is it?</span>
              <div className="flex flex-wrap gap-2">
                <Seg
                  label="Where is it?"
                  value={kind}
                  onChange={(k) => {
                    setPicked(k);
                    if (source.trim() && kindOf(source) !== k) setSource("");
                  }}
                  options={[
                    ["url", "Git URL"],
                    ["folder", place.folder],
                  ]}
                />
                <div className="flex min-w-0 flex-1 basis-60 gap-2">
                  <input
                    ref={sourceBox}
                    autoFocus
                    value={source}
                    onChange={(e) => setSource(e.target.value)}
                    placeholder={PLACEHOLDER[kind]}
                    aria-label={kind === "url" ? "Git URL" : place.folder}
                    spellCheck={false}
                    autoCapitalize="off"
                    autoCorrect="off"
                    className={cn(FIELD_LG, "flex-1 font-mono text-[12.5px]")}
                  />
                  {canBrowse ? (
                    <BrowseButton
                      open={browsing}
                      onToggle={() => setBrowsing((b) => !b)}
                      controls="add-folder-browser"
                    />
                  ) : null}
                </div>
              </div>
              {canBrowse && browsing ? (
                <FolderBrowser
                  id="add-folder-browser"
                  start={source}
                  need="repository"
                  onChoose={(p) => {
                    setSource(p);
                    setBrowsing(false);
                    sourceBox.current?.focus();
                  }}
                  onClose={() => {
                    setBrowsing(false);
                    sourceBox.current?.focus();
                  }}
                />
              ) : null}
              {kind === "folder" && place.remote ? (
                <p className="text-destructive text-[12px] leading-5">
                  This server accepts other machines, so it adds from Git URLs
                  only: a folder would be read on the server&apos;s disk.
                </p>
              ) : relative ? (
                <p className="text-destructive text-[12px] leading-5">
                  Write a folder from the root (/Users/…) or from your home
                  (~/…).
                </p>
              ) : (
                <p className="text-muted-foreground text-[12px] leading-5">
                  Public repositories need nothing else. For a private one, ahto
                  uses the Git sign-in {place.machine} already has.
                </p>
              )}
            </div>
            <div className="flex flex-col gap-2">
              <span className="text-[13px] font-medium">How much history</span>
              <div className="flex flex-wrap items-center gap-2">
                <Seg
                  label="How much history"
                  value={history}
                  onChange={setHistory}
                  options={[
                    ["all", "Everything"],
                    ["recent", "Recent commits"],
                  ]}
                />
                {history === "recent" ? (
                  <label className="text-muted-foreground flex items-center gap-2 text-[12.5px]">
                    the last
                    <input
                      type="number"
                      min={1}
                      value={depth}
                      onChange={(e) =>
                        setDepth(
                          Math.max(1, Math.floor(Number(e.target.value) || 1)),
                        )
                      }
                      className={cn(FIELD_LG, "h-8 w-24 font-mono")}
                      aria-label="Commits per branch"
                    />
                    commits of each branch
                  </label>
                ) : null}
              </div>
            </div>
            <div className="flex flex-col gap-2">
              <span className="text-[13px] font-medium">Branches and tags</span>
              <Seg
                label="Branches and tags"
                value={branches}
                onChange={setBranches}
                options={[
                  ["default", "Default branch"],
                  ["all", "All branches"],
                  ["chosen", "Choose"],
                ]}
              />
              {branches === "chosen" ? (
                <div className="grid gap-2 sm:grid-cols-2">
                  <label className="flex flex-col gap-1 text-[12px]">
                    <span className="text-muted-foreground">Branches</span>
                    <input
                      value={branchText}
                      onChange={(e) => setBranchText(e.target.value)}
                      placeholder="main, release/*"
                      spellCheck={false}
                      className={cn(FIELD_LG, "font-mono text-[12.5px]")}
                    />
                  </label>
                  <label className="flex flex-col gap-1 text-[12px]">
                    <span className="text-muted-foreground">Tags</span>
                    <input
                      value={tagText}
                      onChange={(e) => setTagText(e.target.value)}
                      placeholder="v1.*"
                      spellCheck={false}
                      className={cn(FIELD_LG, "font-mono text-[12.5px]")}
                    />
                  </label>
                  <p className="text-muted-foreground text-[12px] leading-5 sm:col-span-2">
                    Names or patterns, split by commas.{" "}
                    {req.branches.length || req.tags.length
                      ? ""
                      : "With none, the default branch is read."}
                  </p>
                </div>
              ) : null}
            </div>
            <div className="flex flex-wrap items-center justify-between gap-3">
              <span>
                <span className="block text-[13px] font-medium">
                  Keep it in sync
                </span>
                <span className="text-muted-foreground block text-[12px]">
                  {keep
                    ? "The server reads new commits on this schedule."
                    : "Sync is off: the server reads it once now, then only when you ask. Turn it on later in Settings."}
                </span>
              </span>
              <span className="flex items-center gap-2">
                {keep ? (
                  <IntervalSelect
                    label="How often"
                    value={interval}
                    onChange={setInterval_}
                    off={false}
                  />
                ) : null}
                <Switch on={keep} label="Keep it in sync" onChange={setKeep} />
              </span>
            </div>
            {error ? (
              <p
                role="alert"
                className="text-destructive text-[12.5px] leading-5"
              >
                {error}
              </p>
            ) : null}
            <details className="group text-[12px]">
              <summary className="text-muted-foreground hover:text-foreground cursor-pointer select-none">
                Or add it from a terminal on {place.machine}
              </summary>
              <div className="bg-background mt-2 flex items-center gap-2 rounded-lg border p-3">
                <code className="min-w-0 flex-1 overflow-x-auto font-mono text-[12px] whitespace-nowrap">
                  {crawlCommand(req)}
                </code>
                <CopyButton text={crawlCommand(req)} />
              </div>
              <p className="text-muted-foreground mt-1.5">
                It follows this form: the same history, branches, tags and sync
                schedule.
              </p>
            </details>
          </form>
        )}
        <div className="flex items-center justify-end gap-2 border-t px-5 py-3.5">
          {!jobId ? (
            <>
              {canAdd ? null : <span className="text-muted-foreground mr-auto text-[12px]">{READ_ONLY}</span>}
              <button type="button" onClick={closeAdd} className={BTN}>
                Cancel
              </button>
              <button
                type="submit"
                form="add-repository"
                disabled={blocked || sending}
                className={BTN_PRI}
              >
                {sending ? "Adding…" : "Add and read history"}
              </button>
            </>
          ) : job?.state === "failed" ? (
            <>
              <button type="button" onClick={closeAdd} className={BTN}>
                Close
              </button>
              <button
                type="button"
                onClick={() => setJobId(null)}
                className={BTN_PRI}
              >
                Back
              </button>
            </>
          ) : job?.state === "done" ? (
            <>
              <button type="button" onClick={again} className={BTN}>
                Add another
              </button>
              {job.repoName ? (
                <a href={overviewOf(job.repoName)} className={BTN_PRI}>
                  Open it
                </a>
              ) : null}
            </>
          ) : (
            <button type="button" onClick={closeAdd} className={BTN}>
              Close
            </button>
          )}
        </div>
      </div>
    </div>
  );
}

// ── Pieces Home and Repositories share ──────────────────────────────────────

/** The design's sparkline: commits per month as one line, scaled to the busiest month. `partial`: the last
 *  value is a month still running, so its step is drawn dashed, like the lens charts (wholeMonths). */
export function Spark({
  values,
  partial,
  className,
}: {
  values: number[];
  partial?: boolean;
  className?: string;
}) {
  const max = Math.max(1, ...values);
  const step = values.length > 1 ? 100 / (values.length - 1) : 100;
  const xy = values.map(
    (v, i) => `${(i * step).toFixed(2)},${(22 - (v / max) * 20).toFixed(2)}`,
  );
  const dashed = partial && xy.length > 1;
  const line = {
    fill: "none",
    stroke: "var(--tone-blue)",
    strokeWidth: 1.5,
    strokeLinejoin: "round" as const,
    vectorEffect: "non-scaling-stroke" as const,
  };
  return (
    <svg
      viewBox="0 0 100 24"
      preserveAspectRatio="none"
      className={cn("h-6 w-full", className)}
      role="img"
      aria-label={
        dashed
          ? "Commits per month, the last month so far"
          : "Commits per month"
      }
    >
      <polyline points={(dashed ? xy.slice(0, -1) : xy).join(" ")} {...line} />
      {dashed ? (
        <polyline
          points={xy.slice(-2).join(" ")}
          {...line}
          strokeDasharray="3 3"
          opacity={0.6}
        />
      ) : null}
    </svg>
  );
}

/** A few faces, overlapping, and how many people in all. */
export function Faces({
  names,
  total,
  size = 20,
}: {
  names: string[];
  total: number;
  size?: number;
}) {
  return (
    <span className="flex items-center gap-2">
      <span className="flex -space-x-1.5 [&>span]:ring-2 [&>span]:ring-[var(--card)]">
        {names.map((n) => (
          <Avatar key={n} name={n} size={size} />
        ))}
      </span>
      <span className="text-muted-foreground font-mono text-[12px]">
        {total.toLocaleString("en")}
      </span>
    </span>
  );
}

/** A repository's state: syncing now, not readable, its last sync failed, or read and in the lake. */
export function RepoState({
  r,
  job,
  stacked,
}: {
  r: Pick<RepoLake, "error" | "outdated" | "sync"> & {
    syncError?: string;
    unread?: boolean;
  };
  job?: SyncJob;
  /** In a table cell: the stage goes on a second, muted line that is cut to the cell's width, so a sync
   *  never widens its column (the table is auto layout; one long line would squeeze every other column). */
  stacked?: boolean;
}) {
  const trouble = troubleOf(r);
  return job && stacked ? (
    <span className="flex min-w-0 flex-col text-[12px]" role="status">
      <span className="flex items-center gap-1.5 whitespace-nowrap">
        <Dot tone="running" className="size-1.5" /> Syncing
      </span>
      <span
        className="text-muted-foreground w-0 min-w-full truncate pl-3 text-[11px]"
        title={stageText(job)}
      >
        {stageText(job)}
      </span>
    </span>
  ) : job ? (
    <span
      className="flex items-center gap-1.5 text-[12px] whitespace-nowrap"
      role="status"
    >
      <Dot tone="running" className="size-1.5" /> Syncing · {stageText(job)}
    </span>
  ) : trouble ? (
    <span
      className={cn(
        "flex items-center gap-1.5 text-[12px] whitespace-nowrap",
        trouble.tone === "warn" ? "text-warning" : "text-destructive",
      )}
      title={trouble.text}
    >
      <Dot tone={trouble.tone} className="size-1.5" /> {trouble.title}
    </span>
  ) : r.syncError || r.sync?.lastStatus === "failed" ? (
    <span
      className="text-warning flex items-center gap-1.5 text-[12px]"
      title={`${r.syncError ? r.syncError.replace(/\.?$/, ". ") : ""}The lake still holds what the last good sync read.`}
    >
      <Dot tone="warn" className="size-1.5" /> Last sync failed
    </span>
  ) : (
    <span className="flex items-center gap-1.5 text-[12px]">
      <Dot tone="ok" className="size-1.5" /> In sync
    </span>
  );
}

/** "github.com · master · 7f05d21". */
export const whereText = (r: Pick<RepoLake, "repo" | "branch" | "commit">) =>
  [
    hostOf(r.repo),
    shortRef(r.branch) || "no branch",
    r.commit ? r.commit.slice(0, 7) : "",
  ]
    .filter(Boolean)
    .join(" · ");

// ── #/code: the repositories ────────────────────────────────────────────────

type Filter = "all" | "ok" | "bad";
type Sort = "last" | "name" | "changes" | "size";
/** The board's sorts and filters as ListRepositories' order_by and state (ADR 0004): the server sorts and
 *  filters every repository, the board only shows pages of the answer. */
const SORTS: Record<Sort, [string, NonNullable<RepoQuery["orderBy"]>]> = {
  last: ["last change", "last_change"],
  name: ["name", "name"],
  changes: ["changes", "changes"],
  size: ["size", "size"],
};
const STATES: Record<Filter, NonNullable<RepoQuery["state"]>> = {
  all: "",
  ok: "ok",
  bad: "needs_attention",
};
/** Rows per page of the board. */
export const REPO_PAGE = 50;

/** The design's Repositories board: the lake's repositories as a table, read a page at a time with their
 *  stats (one ListRepositories call per page), searched, sorted and filtered by the server, with an
 *  inspector for the one picked. */
export function LakeRepos() {
  const canAdd = useAllowed(RPC.addRepository);
  const now = useNow(60_000);
  const [filter, setFilter] = useState<Filter>("all");
  const [sort, setSort] = useState<Sort>("last");
  const [picked, setPicked] = useState<string | null>(null);
  const [q, setQ] = useState("");
  const query = useDebounced(q.trim());
  const ask: RepoQuery = {
    query,
    orderBy: SORTS[sort][1],
    state: STATES[filter],
    stats: true,
    pageSize: REPO_PAGE,
  };
  const view = `${query}\u0000${filter}\u0000${sort}`;
  const first = useSourceLoad(
    (signal) => listRepositoriesPage(ask, signal),
    `repos\u0000${view}`,
  );
  const page = first.data;
  // The pages after the first; a new search, filter or sort starts again from its own first page.
  const m = useMore(
    view,
    page?.repositories,
    page?.nextPageToken ?? "",
    (t) =>
      listRepositoriesPage({ ...ask, pageToken: t }).then((r) => ({
        rows: r.repositories,
        next: r.nextPageToken,
      })),
    (r) => r.name,
  );
  const repos = page ? m.rows : null;
  const rows = useMemo(() => repos?.map(repoLineOf) ?? null, [repos]);
  // How many in each state, whatever the filter: the chips' counts. A lake older than the board sends
  // none, and its page is then every repository.
  const counted = !!page && page.okCount + page.needsAttentionCount > 0n;
  const ok = counted ? Number(page.okCount) : undefined;
  const bad = counted ? Number(page.needsAttentionCount) : undefined;
  const total = page ? Number(page.totalSize) || page.repositories.length : 0;
  // Nothing is selected until the person picks a row; picking it again, Escape or the inspector's X
  // closes it. The inspector reads the picked repository in full.
  const selected = picked
    ? repos?.find((r) => r.name === picked)
    : undefined;
  const close = useCallback(() => setPicked(null), []);
  const jobs = useJobs();
  // Sync now, the schedule and Remove live in the inspector; where the workbench hides it (below xl) it is
  // shown under the table instead, and picking a row brings it into view.
  const wide = useMedia(WIDE);
  const pick = (repo: string) => {
    const on = picked !== repo;
    setPicked(on ? repo : null);
    if (on && !wide)
      requestAnimationFrame(() =>
        document
          .getElementById("repo-inspector")
          ?.scrollIntoView({ block: "start", behavior: "smooth" }),
      );
  };
  const inspector = selected ? (
    <>
      <InspectorHead onClose={close} />
      <PickedRepo key={selected.name} r={selected} />
    </>
  ) : null;
  const empty = !!page && !counted && !total && !query && filter === "all";
  return (
    <div className="mx-auto flex w-full max-w-6xl flex-col gap-5 px-6 py-7">
      <div className="flex flex-wrap items-end justify-between gap-4">
        <div>
          <div className={EYEBROW}>Local lake</div>
          <h1 className="mt-1 text-[24px] font-semibold tracking-[-0.01em]">
            Repositories
          </h1>
          <p className="text-muted-foreground mt-1 text-[13.5px]">
            Every repository ahto keeps in this lake, with its whole history.
          </p>
        </div>
        <ReadOnly off={!canAdd}>
          <button type="button" disabled={!canAdd} onClick={() => openAdd()} className={BTN_PRI}>
            <Plus /> Add repository
          </button>
        </ReadOnly>
      </div>
      <div className="flex flex-wrap items-center gap-2">
        {(
          [
            ["all", "All", counted ? ok! + bad! : page ? total : undefined],
            ["ok", "In sync", ok],
            ["bad", "Needs attention", bad],
          ] as [Filter, string, number | undefined][]
        ).map(([id, text, n]) => (
          <button
            key={id}
            type="button"
            aria-pressed={filter === id}
            onClick={() => setFilter(id)}
            className={CHIP}
          >
            {text}
            {n !== undefined ? (
              <span className="font-mono text-[11px] opacity-70">
                {n.toLocaleString("en")}
              </span>
            ) : null}
          </button>
        ))}
        <label className="text-muted-foreground relative order-first flex w-full min-w-0 items-center text-[12.5px] sm:order-none sm:ml-auto sm:w-auto">
          <span className="sr-only">Find a repository by name</span>
          <Search className="pointer-events-none absolute left-2.5 size-3.5" />
          <input
            type="search"
            value={q}
            onChange={(e) => setQ(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Escape" && q) {
                e.preventDefault();
                setQ("");
              }
            }}
            placeholder="Find a repository"
            spellCheck={false}
            autoComplete="off"
            className="bg-background hover:border-foreground/25 focus:border-foreground/40 text-foreground h-8 w-full min-w-0 rounded-full sm:h-7 sm:w-52 border pr-3 pl-7 outline-none"
          />
        </label>
        <label className="text-muted-foreground relative flex items-center text-[12.5px]">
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
      {first.error && !page ? (
        <ReadFailed title="The lake did not answer" error={first.error} retry={first.reload} />
      ) : !rows ? (
        <Note>Reading the lake…</Note>
      ) : (
        <div
          className="bg-card overflow-x-auto rounded-xl border"
          aria-busy={first.loading}
        >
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
                <th className="w-[176px] pr-4!">State</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((r) => (
                <RepoRow
                  key={r.repo}
                  r={r}
                  job={activeJob(jobs, r)}
                  selected={r.repo === picked}
                  onPick={() => pick(r.repo)}
                  now={now}
                />
              ))}
              {!rows.length ? (
                <tr>
                  <td
                    colSpan={8}
                    className="text-muted-foreground px-4 py-6 text-center"
                  >
                    {empty
                      ? "The lake holds no repository yet."
                      : query
                        ? `No repository${filter === "all" ? "" : " in this state"} matches “${query}”.`
                        : "No repository is in this state."}
                  </td>
                </tr>
              ) : null}
              {canAdd ? <tr>
                <td colSpan={8} className="p-2">
                  <button
                    type="button"
                    onClick={() => openAdd()}
                    className="text-muted-foreground hover:border-foreground/25 hover:text-foreground flex w-full items-center justify-center gap-2 rounded-lg border border-dashed py-3 text-[13px] transition-colors"
                  >
                    <Plus className="size-3.5" /> Add another repository: a Git
                    URL or a folder
                  </button>
                </td>
              </tr> : null}
            </tbody>
          </table>
          <MoreFooter
            m={m}
            shown={rows.length}
            total={total}
            size={REPO_PAGE}
            unit="repositories"
          />
        </div>
      )}
      <p className="text-muted-foreground text-[12px]">
        A repository being added or synced shows how far it is in the State
        column, in its inspector and in the status bar; the lake reads it again
        when the sync ends.
      </p>
      {selected ? (
        wide ? (
          <RightPanel>{inspector}</RightPanel>
        ) : (
          <section
            id="repo-inspector"
            aria-label={`Selected: ${shortName(selected.name)}`}
            className="bg-card scroll-mt-20 overflow-hidden rounded-xl border"
          >
            {inspector}
          </section>
        )
      ) : null}
    </div>
  );
}

/** The picked repository read in full (its months, people, files and latest changes) for the inspector. */
function PickedRepo({ r }: { r: Repository }) {
  const lake = useSourceLoad(() => loadRepoLake(r), `repo\u0000${r.name}`);
  return lake.data ? (
    <RepoInspector r={lake.data} />
  ) : (
    <div className="text-muted-foreground p-4 text-[13px]" role="status">
      {lake.error ? `The lake did not answer: ${lake.error}` : "Reading the repository…"}
    </div>
  );
}

function RepoRow({
  r,
  job,
  selected,
  onPick,
  now,
}: {
  r: RepoLine;
  job?: SyncJob;
  selected: boolean;
  onPick: () => void;
  now: number;
}) {
  const read = !r.error;
  return (
    <tr
      onClick={onPick}
      aria-selected={selected}
      className="hover:bg-accent/50 aria-selected:bg-accent/70 cursor-pointer border-b last:border-b-0 [&>td]:px-3 [&>td]:py-3"
    >
      <td className="pl-4!">
        <div className="flex items-center gap-1">
          <a
            href={overviewOf(r.repo)}
            onClick={(e) => e.stopPropagation()}
            className="min-w-0 truncate font-semibold hover:underline"
          >
            {shortName(r.repo)}
          </a>
          <PinButton repo={r.repo} />
        </div>
        <div className="text-muted-foreground mt-0.5 font-mono text-[11px]">
          {whereText(r)}
        </div>
      </td>
      <td>{r.monthly.length ? <Spark {...monthlyLine(r.monthly, r.firstMonth, now)} /> : null}</td>
      <td className="text-right font-mono">
        {read ? r.changes.toLocaleString("en") : "–"}
      </td>
      <td>
        {read ? (
          <Faces names={r.topPeople} total={r.people} />
        ) : (
          <span className="text-muted-foreground">–</span>
        )}
      </td>
      <td className="text-right font-mono">
        {read ? r.files.toLocaleString("en") : "–"}
      </td>
      <td className="text-right font-mono">
        {read ? bytesText(r.bytes) : "–"}
      </td>
      <td>
        {r.last ? (
          <>
            <div>{dayText(r.last.time)}</div>
            <div className="text-muted-foreground text-[11.5px]">
              {r.last.author}
            </div>
          </>
        ) : (
          <span className="text-muted-foreground">–</span>
        )}
      </td>
      <td className="pr-4!">
        {/* A fixed box: every state (In sync, Syncing and its stage, a failure) takes the same width, so a
            sync starting or ending never moves the other columns. */}
        <div className="w-[148px]">
          <RepoState r={r} job={job} stacked />
        </div>
      </td>
    </tr>
  );
}

/** A sync's last status in words (the lake's last_sync_status, or how a job ended). */
const lastWord = (status: string) =>
  ({ published: "updated", unchanged: "nothing new", failed: "failed" })[
    status
  ] ?? status;
const jobWord = (j: SyncJob) =>
  j.state === "failed"
    ? "failed"
    : j.result?.status === "unchanged"
      ? "nothing new"
      : "updated";

/** The Repositories inspector: the selected repository with Sync now, its sync (schedule, last and next
 *  sync, the running job and the last few), its source, what the lake holds of it, who knows it best, and
 *  removing it. Its sync times are read again whenever a job ends. */
function RepoInspector({ r }: { r: RepoLake }) {
  const span = spanOf([r]);
  const peak = busiest(r.months);
  const people = r.people ?? [];
  const folder = hostOf(r.repo) === "this Mac";
  const all = useJobs();
  const mine = jobsOf(all.jobs, r.repo, r.sync?.id);
  const active = activeJob(all, r);
  const [sync, setSync] = useState<RepoSync | undefined>(r.sync);
  const fresh = useLoad(
    () => listRepositories(),
    `sync\u0000${r.repo}\u0000${all.ended}`,
  );
  useEffect(() => {
    const one = fresh.data?.find((x) => x.name === r.repo);
    if (one) setSync(syncOf(one));
  }, [fresh.data, r.repo]);
  const id = sync?.id || r.repo;
  const now = useNow(active ? 1000 : 30_000);

  const canSync = useAllowed(RPC.syncRepository);
  const canSchedule = useAllowed(RPC.setSyncSchedule);
  const canRemove = useAllowed(RPC.removeRepository);
  const [asking, setAsking] = useState(false);
  const [syncError, setSyncError] = useState<string | null>(null);
  const syncNow = () => {
    setAsking(true);
    setSyncError(null);
    syncRepository(id)
      .then(followJob)
      .catch((e: unknown) => setSyncError(syncRefusal(e)))
      .finally(() => setAsking(false));
  };

  const [saving, setSaving] = useState(false);
  const [scheduleError, setScheduleError] = useState<string | null>(null);
  const schedule = (seconds: number) => {
    setSaving(true);
    setScheduleError(null);
    setSyncSchedule(id, seconds)
      .then((x) => setSync(syncOf(x)))
      .catch((e: unknown) => setScheduleError(serverText(e)))
      .finally(() => setSaving(false));
  };

  const [removing, setRemoving] = useState<"ask" | "busy" | null>(null);
  const [removeError, setRemoveError] = useState<string | null>(null);
  const remove = () => {
    setRemoving("busy");
    setRemoveError(null);
    removeRepository(id)
      .then(() => refreshSource())
      .catch((e: unknown) => {
        setRemoveError(serverText(e));
        setRemoving("ask");
      });
  };

  const ended = mine.filter((j) => !jobActive(j));
  const lastJob = ended[0];
  const fromJob = !!lastJob && jobTime(lastJob) >= (sync?.last ?? 0);
  const lastAt = fromJob ? jobTime(lastJob) : sync?.last;
  const lastText = lastAt
    ? `${whenText(lastAt, now)} · ${fromJob ? jobWord(lastJob) : lastWord(sync?.lastStatus ?? "")}`
    : "Not since the lake started keeping times";
  const interval = sync?.interval ?? 0;
  const nextText = !interval
    ? "Off"
    : sync?.next
      ? untilText(sync.next, now)
      : active
        ? "after this sync ends"
        : "–";
  return (
    <>
      <Sec title="Selected">
        <div className="text-[15px] font-semibold break-all">
          {shortName(r.repo)}
        </div>
        <div className="mt-1.5">
          <RepoState r={r} job={active} />
        </div>
        <div className="mt-3 flex gap-2">
          <a href={overviewOf(r.repo)} className={BTN_PRI}>
            Open
          </a>
          <ReadOnly off={!canSync}>
            <button
              type="button"
              onClick={syncNow}
              disabled={!canSync || !!active || asking}
              className={BTN}
            >
              {active ? "Syncing…" : asking ? "Asking…" : "Sync now"}
            </button>
          </ReadOnly>
        </div>
        {syncError ? (
          <p
            role="alert"
            className="text-destructive mt-2 text-[12px] leading-5"
          >
            {syncError}
          </p>
        ) : null}
      </Sec>
      <Sec title="Sync">
        <div className="flex flex-col gap-3">
          {active ? <JobProgress job={active} /> : null}
          <Kv
            rows={[
              ["Last sync", lastText],
              [
                "Schedule",
                <IntervalSelect
                  key="schedule"
                  label="How often the server syncs it"
                  value={interval}
                  onChange={schedule}
                  disabled={!canSchedule || saving || !sync}
                />,
              ],
              ["Next sync", nextText],
            ]}
          />
          {scheduleError ? (
            <p role="alert" className="text-destructive text-[12px] leading-5">
              {scheduleError}
            </p>
          ) : null}
          {ended.length ? (
            <ul
              className="flex flex-col gap-1.5 border-t pt-3"
              aria-label="Recent syncs"
            >
              {ended.slice(0, 5).map((j) => {
                const said =
                  j.state === "failed"
                    ? serverText(j.error)
                    : resultText(j.result);
                return (
                  <li
                    key={j.id}
                    className="flex items-center gap-2 text-[12px]"
                  >
                    <Dot
                      tone={j.state === "failed" ? "bad" : "ok"}
                      className="size-1.5"
                    />
                    <span className="shrink-0">
                      {j.kind === "add"
                        ? "Added"
                        : j.trigger === "schedule"
                          ? "On schedule"
                          : "On request"}
                    </span>
                    <span
                      className="text-muted-foreground min-w-0 flex-1 truncate"
                      title={said}
                    >
                      {said}
                    </span>
                    <span className="text-muted-foreground shrink-0 font-mono text-[11px]">
                      {whenText(jobTime(j), now)}
                    </span>
                  </li>
                );
              })}
            </ul>
          ) : null}
        </div>
      </Sec>
      <Sec title="Source">
        <Kv
          rows={[
            [
              folder ? "Folder" : "Remote",
              <span title={r.repo}>{r.repo}</span>,
            ],
            ["Branch", shortRef(r.branch) || "none"],
            [
              "Head",
              r.commit ? (
                <span title={r.commit}>{r.commit.slice(0, 7)}</span>
              ) : (
                "–"
              ),
            ],
            [
              "Hashes",
              r.format === "sha256"
                ? "SHA-256"
                : r.format === "sha1"
                  ? "SHA-1"
                  : r.format || "–",
            ],
          ]}
        />
      </Sec>
      <Sec title="In the lake">
        {r.error ? (
          <TroubleNote r={r} />
        ) : (
          <Kv
            rows={[
              [
                "History",
                span.first && span.last
                  ? `${dayText(span.first)} to ${dayText(span.last)}`
                  : "–",
              ],
              [
                "Changes",
                `${commitsIn(r.months).toLocaleString("en")}${r.people ? ` by ${plural(people.length, "person", "people")}` : ""}`,
              ],
              [
                "Files",
                `${r.filesTotal.toLocaleString("en")} in ${plural(r.folders, "folder")} · ${bytesText(r.bytes)}`,
              ],
              [
                "Busiest",
                peak
                  ? `${monthText(peak.start)}, ${plural(peak.commits, "change")}`
                  : "–",
              ],
            ]}
          />
        )}
      </Sec>
      {people.length ? (
        <Sec title="Knows it best">
          <ul className="flex flex-col gap-2">
            {people.slice(0, 3).map((p) => (
              <li
                key={p.email || p.name}
                className="flex items-center gap-2.5 text-[12.5px]"
              >
                <Avatar name={p.name || p.profile?.login || "?"} />
                <PersonName name={p.name} names={p.names} profile={p.profile} commits={p.commits} first={p.first} last={p.last} at={r.repo} className="min-w-0 flex-1" />
                <span className="text-muted-foreground font-mono text-[11.5px]">
                  {plural(p.commits, "change")}
                </span>
              </li>
            ))}
          </ul>
        </Sec>
      ) : null}
      <Sec title="Manage">
        {removing ? (
          <div
            role="alertdialog"
            aria-label={`Remove ${shortName(r.repo)}`}
            className="border-destructive/40 flex flex-col gap-2.5 rounded-lg border p-3"
          >
            <p className="text-[12.5px] leading-5">
              Remove <span className="font-semibold">{shortName(r.repo)}</span>{" "}
              from the lake? Its pages and lenses go, and so does its schedule.
              What it read stays in the lake&apos;s files until{" "}
              <code className="font-mono text-[11.5px]">ahto storage gc</code>;
              adding it again reads it anew.
            </p>
            {removeError ? (
              <p
                role="alert"
                className="text-destructive text-[12px] leading-5"
              >
                {removeError}
              </p>
            ) : null}
            <div className="flex gap-2">
              <button
                type="button"
                onClick={() => setRemoving(null)}
                disabled={removing === "busy"}
                className={BTN}
              >
                Keep it
              </button>
              <button
                type="button"
                onClick={remove}
                disabled={removing === "busy"}
                className={cn(
                  BTN,
                  "border-destructive/50 text-destructive hover:bg-destructive/10",
                )}
              >
                {removing === "busy" ? "Removing…" : "Remove"}
              </button>
            </div>
          </div>
        ) : !canRemove ? (
          <p className="text-muted-foreground text-[12px] leading-5">{READ_ONLY}</p>
        ) : (
          <div className="flex flex-col gap-1.5">
            <button
              type="button"
              onClick={() => setRemoving("ask")}
              disabled={!!active}
              className={cn(BTN, "text-destructive justify-start")}
            >
              Remove from the lake
            </button>
            {active ? (
              <p className="text-muted-foreground text-[11.5px]">
                Wait for the sync to end to remove it.
              </p>
            ) : null}
          </div>
        )}
      </Sec>
    </>
  );
}

// ── A lens opened from the lake ─────────────────────────────────────────────

/** The address of a lens at a repository's default branch; History is its commits. */
export const lensAt = (lens: Lens | "history", repo: string) =>
  lens === "history"
    ? formatCode({ view: "commits", repo, ref: "HEAD", path: "" })
    : formatCode({ view: lens, repo, ref: "HEAD", path: "" });

/** The lenses besides the code, as Home's tiles and the picker show them: id, name, what it does, its icon. */
export const LENS_TILES: [Lens | "history", string, string, ReactNode][] = [
  [
    "history",
    "History",
    "Every change as a graph, with its diff.",
    <GitBranch className="size-4 text-[var(--tone-blue)]" />,
  ],
  [
    "query",
    "Query",
    "Ask the lake in SQL and see the rows.",
    <Database className="size-4 text-[var(--brand-amber)]" />,
  ],
  [
    "city",
    "City",
    "The code as a city you travel through time.",
    <Building2 className="size-4 text-[var(--tone-violet)]" />,
  ],
  [
    "security",
    "Security",
    "Known vulnerabilities and upkeep.",
    <ShieldCheck className="size-4 text-[var(--tone-green)]" />,
  ],
  [
    "canvas",
    "Canvas",
    "Pin files, people and commits on a board.",
    <Shapes className="size-4" />,
  ],
];

export const CARD = "bg-card rounded-xl border";
/** A full-height text field or select (h-9), as the Add dialogs and the Functions page use it. */
export const FIELD_LG = "bg-background h-9 w-full min-w-0 rounded-lg border px-3 text-[13px] outline-none focus-visible:border-foreground/40";
const monthShort = (ms: number) =>
  new Date(ms).toLocaleDateString("en", {
    month: "short",
    year: "numeric",
    timeZone: "UTC",
  });

/** What opening a card does, under it: the branch it opens at and the lens's name. */
function CardAction({ branch, action }: { branch: string; action: string }) {
  return (
    <span className="text-muted-foreground flex items-center gap-1.5 border-t pt-2.5 text-[12px]">
      <GitBranch className="size-3.5 shrink-0" />
      <span className="truncate font-mono text-[11.5px]">
        {shortRef(branch)}
      </span>
      <span className="text-foreground ml-auto flex shrink-0 items-center gap-1 font-medium">
        {action}
        <ArrowRight className="size-3.5 transition-transform group-hover:translate-x-0.5" />
      </span>
    </span>
  );
}

/** A repository as the design's card: its changes over the last 36 months, its people and what it holds. Home
 *  opens its overview; a lens's picker opens the lens there and says so under it (`action`). */
export function RepoCard({
  r,
  href = overviewOf(r.repo),
  action,
  pinnable,
}: {
  r: RepoLake;
  href?: string;
  action?: string;
  /** Home's cards: a pin in the corner keeps the repository on Home. */
  pinnable?: boolean;
}) {
  const now = useNow(60_000);
  const { months, partial } = cardMonths(r, now);
  const people = r.people ?? [];
  const card = (
    <a
      href={href}
      className={cn(
        CARD,
        "group hover:border-foreground/25 flex min-w-0 flex-col gap-2.5 px-4 py-3.5 transition-colors",
        pinnable && "h-full",
      )}
    >
      <span className={cn("flex items-center gap-2", pinnable && "pr-7")}>
        <span className="truncate text-[14px] font-semibold">
          {shortName(r.repo)}
        </span>
        <span className="text-muted-foreground ml-auto shrink-0 font-mono text-[11.5px]">
          {r.error ? "" : plural(commitsIn(r.months), "change")}
        </span>
      </span>
      {months.length ? (
        <>
          <Spark
            values={months.map((m) => m.commits)}
            partial={partial}
            className="h-8"
          />
          <span className="text-muted-foreground flex justify-between font-mono text-[11px]">
            <span>{monthShort(months[0].start)}</span>
            <span>last {months.length} months</span>
            <span>
              {monthShort(months[months.length - 1].start)}
              {partial ? " so far" : ""}
            </span>
          </span>
        </>
      ) : null}
      {r.error ? (
        <TroubleNote r={r} />
      ) : (
        <span className="flex flex-wrap items-center gap-x-2.5 gap-y-1 text-[12px]">
          {r.people ? (
            <Faces
              names={people.slice(0, 4).map((p) => p.name)}
              total={people.length}
            />
          ) : null}
          <span className="shrink-0 whitespace-nowrap">
            <RepoState r={r} />
          </span>
          <span className="text-muted-foreground ml-auto font-mono text-[11px] whitespace-nowrap">
            {`${plural(r.filesTotal, "file")} · ${bytesText(r.bytes)}`}
          </span>
        </span>
      )}
      {action ? <CardAction branch={r.branch} action={action} /> : null}
    </a>
  );
  // The pin sits beside the link, not in it: a button inside an <a> is not valid and would open the card.
  return pinnable ? (
    <div className="relative min-w-0">
      {card}
      <PinButton repo={r.repo} className="absolute top-2.5 right-2.5" />
    </div>
  ) : (
    card
  );
}

/** Pins a repository to Home, or lets it go. The pins are kept in this browser, so it works on a read-only
 *  ahto too. */
export function PinButton({ repo, className }: { repo: string; className?: string }) {
  const pinned = usePins().includes(repo);
  const name = shortName(repo);
  return (
    <button
      type="button"
      aria-pressed={pinned}
      aria-label={pinned ? `Unpin ${name} from Home` : `Pin ${name} to Home`}
      title={pinned ? "Unpin from Home" : "Pin to Home"}
      onClick={(e) => {
        e.preventDefault();
        e.stopPropagation();
        togglePin(repo);
      }}
      className={cn(
        "hover:bg-accent focus-visible:ring-ring grid size-7 shrink-0 place-items-center rounded-md transition-colors focus-visible:ring-2 focus-visible:outline-none",
        pinned ? "text-foreground" : "text-muted-foreground/70 hover:text-foreground",
        className,
      )}
    >
      <Pin className={cn("size-3.5", pinned && "fill-current")} />
    </button>
  );
}

/** Why a repository has no numbers, and what to do, inside its card or inspector. */
function TroubleNote({ r }: { r: RepoLake }) {
  const t = troubleOf(r);
  if (!t) return null;
  return (
    <span
      className={cn(
        "flex flex-col gap-1 rounded-lg border px-3 py-2.5 text-[12.5px] leading-normal",
        t.tone === "warn"
          ? "border-warning/30 bg-warning/[0.06]"
          : "border-destructive/30 bg-destructive/[0.06]",
      )}
    >
      <span
        className={cn(
          "flex items-center gap-1.5 font-medium",
          t.tone === "warn" ? "text-warning" : "text-destructive",
        )}
      >
        <Dot tone={t.tone} className="size-1.5" /> {t.title}
      </span>
      <span className="text-muted-foreground">{t.text}</span>
    </span>
  );
}

/** A repository's card while the lake is still read: its name and branch are known and it opens already; the
 *  numbers come when the lake is read (`reading`), or not at all when the lake could not be read. */
function RepoCardWaiting({
  name,
  branch,
  href,
  action,
  reading,
}: {
  name: string;
  branch: string;
  href: string;
  action: string;
  reading: boolean;
}) {
  return (
    <a
      href={href}
      className={cn(
        CARD,
        "group hover:border-foreground/25 flex min-w-0 flex-col gap-2.5 px-4 py-3.5 transition-colors",
      )}
    >
      <span className="truncate text-[14px] font-semibold">
        {shortName(name)}
      </span>
      {reading ? (
        <span aria-hidden className="flex flex-col gap-2.5">
          <span className="bg-muted/70 h-8 animate-pulse rounded-md" />
          <span className="bg-muted/70 h-3 w-2/3 animate-pulse rounded" />
        </span>
      ) : null}
      <CardAction branch={branch} action={action} />
    </a>
  );
}

/** A line over the picker while the lake is read: the cards open already, their numbers are on the way. */
function LakeReadingLine() {
  const v = useLakeLoad();
  const now = useNow(250);
  const left = v ? timeLeft(v, now) : null;
  return (
    <p
      role="status"
      className="text-muted-foreground flex items-center gap-2 text-[12.5px]"
    >
      <LoaderCircle className="size-3.5 shrink-0 animate-spin text-[var(--tone-blue)]" />
      <span>
        Reading each repository&apos;s numbers
        {v ? (
          <span className="font-mono text-[11.5px]">
            {" "}
            ·{" "}
            {left !== null && left > 0
              ? `~${msText(left)} left`
              : `${msText(now - v.start)} so far`}
          </span>
        ) : null}
        . The cards open already.
      </span>
    </p>
  );
}

/** History, Query, City, Security or Canvas from the lake's rail: with one repository it opens there; with
 *  more it asks which, each repository as Home's card. */
export function LensAtLake({
  lens,
  title,
}: {
  lens: Lens | "history";
  title: string;
}) {
  const canAdd = useAllowed(RPC.addRepository);
  const repos = useRepos();
  const lake = useLake();
  const list = repos.data;
  useEffect(() => {
    if (list?.length === 1) location.replace(lensAt(lens, list[0].name));
  }, [list, lens]);
  if (repos.error) return <ReadFailed title="The lake did not answer" error={repos.error} retry={repos.reload} />;
  if (!list || list.length === 1) return <Note>Opening {title}…</Note>;
  const tile = LENS_TILES.find(([id]) => id === lens);
  const action = `Open ${title}`;
  return (
    <div className="mx-auto flex w-full max-w-4xl flex-col gap-6 px-4 py-8 sm:px-6 sm:py-10">
      <header className="flex items-start gap-3.5">
        <span className="bg-muted/50 grid size-10 shrink-0 place-items-center rounded-lg border [&>svg]:size-5">
          {tile?.[3]}
        </span>
        <div className="min-w-0">
          <div className={EYEBROW}>{title}</div>
          <h1 className="mt-1 text-[22px] leading-tight font-semibold">
            {list.length ? "Which repository?" : "Add a repository first"}
          </h1>
          <p className="text-muted-foreground mt-1.5 text-[13.5px] leading-normal">
            {tile ? `${tile[2]} ` : ""}
            {list.length
              ? `${title} looks at one repository at a time, at its default branch; ${plural(list.length, "repository", "repositories")} are in the lake.`
              : `${title} reads a repository from the lake, and the lake is empty.`}
          </p>
        </div>
      </header>
      {list.length ? (
        <>
          {!lake.data && !lake.error ? <LakeReadingLine /> : null}
          <ul className="grid gap-3 sm:grid-cols-2">
            {list.map((r) => {
              const read = lake.data?.find((x) => x.repo === r.name);
              const href = lensAt(lens, r.name);
              return (
                <li key={r.id} className="flex min-w-0 flex-col [&>a]:flex-1">
                  {read ? (
                    <RepoCard r={read} href={href} action={action} />
                  ) : (
                    <RepoCardWaiting
                      name={r.name}
                      branch={shortRef(r.defaultBranch)}
                      href={href}
                      action={action}
                      reading={!lake.data && !lake.error}
                    />
                  )}
                </li>
              );
            })}
          </ul>
        </>
      ) : (
        <ReadOnly off={!canAdd}>
          <button
            type="button"
            disabled={!canAdd}
            onClick={() => openAdd()}
            className={cn(BTN_PRI, "self-start")}
          >
            <Plus /> Add repository
          </button>
        </ReadOnly>
      )}
      <nav
        aria-label="Other lenses"
        className="flex flex-wrap items-center gap-2 border-t pt-4 text-[12.5px]"
      >
        <span className="text-muted-foreground mr-1">Or look another way:</span>
        {LENS_TILES.filter(([id]) => id !== lens).map(
          ([id, name, text, icon]) => (
            <a
              key={id}
              href={`#/${id}`}
              title={text}
              className="hover:bg-accent flex items-center gap-1.5 rounded-full border px-2.5 py-1 transition-colors [&>svg]:size-3.5"
            >
              {icon}
              {name}
            </a>
          ),
        )}
      </nav>
    </div>
  );
}

// ── The shell ───────────────────────────────────────────────────────────────

const LakePicker = () => (
  <RepoMenu
    onAdd={useAllowed(RPC.addRepository) ? () => openAdd() : undefined}
    label={
      <>
        <Layers className="text-muted-foreground size-3.5 shrink-0" />
        <span className="truncate text-[13px] font-semibold">Local lake</span>
      </>
    }
  />
);

/** The lake's status bar, as the design writes it: its state and totals, and where the gateway listens. */
function LakeStatus() {
  const lake = useLake();
  const info = useNotifications().gateway.data?.info;
  const t = lake.data ? totalsOf(lake.data) : null;
  const bad = lake.data?.filter((r) => r.error).length ?? 0;
  const running = useJobs().jobs?.filter(jobActive) ?? [];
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
      {running.length ? (
        <a
          href="#/code"
          className="hover:text-foreground flex min-w-0 items-center gap-1.5"
          role="status"
        >
          <Dot tone="running" className="size-1.5" />
          <span className="truncate">
            Syncing {shortName(running[0].repoName || running[0].input)} ·{" "}
            {stageText(running[0]).toLowerCase()}
            {running.length > 1 ? ` · ${running.length - 1} more` : ""}
          </span>
        </a>
      ) : null}
      {t ? (
        <>
          <span>{plural(t.repos, "repository", "repositories")}</span>
          <span className="max-md:hidden">{plural(t.changes, "change")}</span>
          {t.people !== null ? (
            <span className="max-md:hidden">
              {plural(t.people, "person", "people")}
            </span>
          ) : null}
          <span className="max-lg:hidden">{plural(t.files, "file")}</span>
          <span className="max-lg:hidden">{bytesText(t.size)}</span>
        </>
      ) : null}
      <a
        href="#/settings?pane=about"
        className="hover:text-foreground ml-auto"
        title="Settings › About and system"
      >
        {info?.local
          ? `This Mac${info.listen ? ` · ${info.listen}` : ""}`
          : "Server"}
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
  const add = useAdding();
  const keys = useWorkbenchKeys(
    useCallback(
      (i: number) =>
        rail[i] && (location.hash = rail[i].href.replace(/^#/, "")),
      [rail],
    ),
    rail.length,
  );
  return (
    <Shell
      top={
        <TopBar
          picker={<LakePicker />}
          find="Search the lake"
          onFind={keys.open}
        />
      }
      rail={rail}
      railLabel="Pages"
      foot={foot}
      status={<LakeStatus />}
      overlay={
        add ? (
          <AddRepositoryDialog key={add.source} start={add.source} />
        ) : keys.finding ? (
          <SearchDialog
            scope={{ pages: [...rail, ...foot] }}
            onClose={keys.close}
          />
        ) : null
      }
      mainClass={mainClass}
    >
      {children}
    </Shell>
  );
}
