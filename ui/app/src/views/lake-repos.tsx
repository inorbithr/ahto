// The Repositories page (`#/code`): every repository in the lake, with its card, sync and add. It loads with that
// route, not with the entry: the lake shell (views/lake.tsx) holds what every page needs (study 0073, follow-up 2026-12-14).
import { BTN, BTN_PRI, CHIP, Faces, IntervalSelect, JobProgress, PinButton, RepoState, TroubleNote, activeJob, followJob, jobsOf, openAdd, useJobs, whereText } from "./lake.tsx";
import { ChevronDown, Plus, Search } from "lucide-react";
import { cn } from "@inorbithr/ui/frame/cn";

import { useCallback, useEffect, useMemo, useState } from "react";
import { RPC, READ_ONLY, serverText, useLoad } from "../api.ts";

import { dayText, plural, whenText } from "../format.ts";
import { useNow } from "../pages.tsx";
import { Trend } from "../charts.tsx";
import { refreshSource, removeRepository, setSyncSchedule, syncRepository, type SyncJob } from "../source.ts";
import { jobActive, jobTime, resultText, syncOf, syncRefusal, untilText, type RepoSync } from "../sync.ts";
import { overviewOf, shortRef } from "../code-route.ts";
import { bytesText } from "../format.ts";

import { busiest, commitsIn, hostOf, loadRepoLake, peopleTotalOf, spanOf, type RepoLake, repoLineOf, type RepoLine, monthlyLine } from "../lake-data.ts";
import { listRepositoriesPage, type RepoQuery, type Repository } from "../source.ts";
import { useMore } from "../paging.ts";
import { ReadOnly, useAllowed } from "../notifications.tsx";
import { Avatar, InspectorHead, Dot, EYEBROW, MoreFooter, Note, ReadFailed, PersonName, useDebounced, useMedia, WIDE } from "../parts.tsx";
import { listRepositories } from "../source.ts";
import { useSourceLoad } from "./code.tsx";
import { Kv, RightPanel, Sec, shortName } from "./shell.tsx";

const monthText = (ms: number) =>
  new Date(ms).toLocaleDateString("en", {
    month: "long",
    year: "numeric",
    timeZone: "UTC",
  });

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
        <ReadFailed title="Could not read the lake" error={first.error} retry={first.reload} />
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
      {lake.error ? `Could not read the repository: ${serverText(lake.error)}` : "Reading the repository…"}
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
            className="hit min-w-0 truncate font-semibold hover:underline"
          >
            {shortName(r.repo)}
          </a>
          <PinButton repo={r.repo} />
        </div>
        <div className="text-muted-foreground mt-0.5 font-mono text-[11px]">
          {whereText(r)}
        </div>
      </td>
      <td>{r.monthly.length ? <Trend bare height={24} what="Commits" {...monthlyLine(r.monthly, r.firstMonth, now)} /> : null}</td>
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
      .catch((e: unknown) => setSyncError(syncRefusal(e, folder)))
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
                `${commitsIn(r.months).toLocaleString("en")}${r.people ? ` by ${plural(peopleTotalOf(r) ?? 0, "person", "people")}` : ""}`,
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

/** Rows per page of the board. */
export const REPO_PAGE = 50;
