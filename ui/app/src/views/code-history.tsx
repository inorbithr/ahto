// History and commit pages of the code browser (atlas/prd/0002-ahto-ui-code-browser.md), loaded on first
// visit so the main chunk stays small.
//
// #/code/<repo>/commits/<ref>/<path>: the commits that changed a path, newest first, from
// GET /v1/source/history, a page at a time ("Load more" sends the answer's next_page_token).
// #/code/<repo>/commit/<id>: one commit from GET /v1/source/commit: message, author, committer, parents,
// its tree and the files it changed.
//
// A ref is resolved again after a reload or a new snapshot (useSourceLoad); a page of history at a commit
// is kept, except an empty one, which the lake may fill later.
import { timestampMs } from "@bufbuild/protobuf/wkt";
import { cn } from "@inorbithr/ui/frame/cn";
import {
  ChevronDown,
  ChevronRight,
  ChevronsDownUp,
  ChevronsUpDown,
  ExternalLink,
  FileMinus,
  FilePen,
  FilePlus,
  Files,
  FileText,
  FolderTree,
  GitCommitHorizontal,
  GitPullRequest,
  History,
  MessageSquare,
  MessagesSquare,
} from "lucide-react";
import { useEffect, useMemo, useRef, useState, type ReactNode, type RefObject } from "react";
import { useLoad } from "../api.ts";
import { formatCode, isCommitId, withQuery } from "../code-route.ts";
import { EMAIL_HIDDEN, linkRefs, parseCommitMessage, pullRequestUrl, reviewedOn } from "../commit-message.ts";
import { Markdown } from "../markdown.tsx";
import type { GetCommitResponse, Review, ReviewComment, Signature } from "../gen/ahto/source/v1/source_pb.ts";
import { monthRuns, whenText, whenTitle } from "../format.ts";
import { useNow } from "../pages.tsx";
import { useMore } from "../paging.ts";
import { FilterBox, ListGap, useTyped } from "../row-list.tsx";
import { rowsMatching } from "../debug-lite.ts";
import { FLAT, useRowList } from "../row-window.ts";
import { Avatar, Card, CommitRow, CopyButton, Facts, MoreFooter, Note, outlineButton, PageHead, PersonName, Pill, ReadFailed, TabNav, useHashQuery, useMedia, WIDE } from "../parts.tsx";
import { commentThreads, readMessage, reviewerRows, reviewName, UNNAMED, type Entry } from "../review.ts";
import { commitOf, getCommit, getReview, HISTORY_PAGE, landedMs, listHistory, resolve, type CommitSummary, type FileChange } from "../source.ts";
import { BTN, DiffBody, readSide, TONE, useLineDiff, type Notes } from "./code-file.tsx";
import { CodeHead, useSourceLoad } from "./code.tsx";

const link = "hover:underline underline-offset-2";
const short = (id: string) => id.slice(0, 8);

/** The commits that changed `path` at `rev`, newest first, a page at a time. */
export function HistoryView({ repo, rev, path }: { repo: string; rev: string; path: string }) {
  const at = rev || "HEAD";
  const now = useNow();
  const load = useSourceLoad(
    async () => {
      const [commit, kind] = await Promise.all([commitOf(repo, at), resolve(repo, at, path).then((r) => r.kind, () => "")]);
      return { commit, kind, first: await listHistory(repo, commit, path) };
    },
    `history\u0000${repo}\u0000${at}\u0000${path}`,
  );
  // Pages after the first, for the commit the first page was read at; a new first page drops them.
  const d = load.data;
  const m = useMore(
    `${repo}\u0000${d?.commit ?? ""}\u0000${path}`,
    d?.first.commits,
    d?.first.nextPageToken ?? "",
    (t) => listHistory(repo, d?.commit ?? "", path, t).then((r) => ({ rows: r.commits, next: r.nextPageToken })),
    (c) => c.commit,
  );
  const commits = d ? m.rows : null;
  // Rows are dated by when they landed (landedMs), the order the history follows; the author time can be months
  // older on a reviewed change, and would split a month in two. Days with more than one commit show the minute too,
  // so their order reads as newest first.
  const busyDays = useMemo(() => {
    const seen = new Set<string>(), busy = new Set<string>();
    for (const c of commits ?? []) {
      const ms = landedMs(c);
      const day = ms ? new Date(ms).toISOString().slice(0, 10) : "";
      if (day && seen.has(day)) busy.add(day);
      seen.add(day);
    }
    return busy;
  }, [commits]);
  // tree, file, exec, symlink or gitlink (Resolve); a path gone at this ref has no browse link.
  const browse = d?.kind === "tree" || (d && !path) ? "tree" : d?.kind === "file" || d?.kind === "exec" || d?.kind === "symlink" ? "blob" : null;
  return (
    <div className="flex flex-col gap-4">
      <CodeHead repo={repo} rev={rev} path={path} view="commits" commit={d?.commit} />
      <Card
        title={path ? <span className="font-mono">{path}</span> : "Every commit"}
        description={commits ? `${commits.length.toLocaleString("en")}${m.next ? "+" : ""} ${commits.length === 1 ? "commit" : "commits"}, newest first` : undefined}
        aside={
          browse ? (
            <a href={formatCode({ view: browse, repo, ref: at, path })} className={outlineButton}>
              {browse === "blob" ? "View the file" : "Browse the folder"}
            </a>
          ) : null
        }
        bodyClass="px-3 pb-3 sm:px-4 sm:pb-4"
      >
        {load.error ? (
          <ReadFailed title="Could not read the history" error={load.error} retry={load.reload} />
        ) : !commits ? (
          <HistorySkeleton />
        ) : !commits.length ? (
          <Note>No history in the lake for this path yet. The crawler records which commits changed which files; it appears here once it has.</Note>
        ) : (
          <HistoryList repo={repo} commits={commits} now={now} busyDays={busyDays} />
        )}
        {commits?.length ? <MoreFooter m={m} size={HISTORY_PAGE} /> : null}
      </Card>
    </div>
  );
}

/** What the history draws, one item a row: a month's heading or a commit. A month is its heading and the commits
 *  after it, so the list is flat and can be drawn as a window (row-window.ts) like the probe list. */
type HistoryItem = { head: string; count: number; first: boolean } | { c: CommitSummary; after: boolean };

const historyItems = (commits: CommitSummary[]): HistoryItem[] => {
  const items: HistoryItem[] = [];
  monthRuns(commits, (c) => landedMs(c) || undefined).forEach((run, i) => {
    items.push({ head: run.month, count: run.rows.length, first: i === 0 });
    run.rows.forEach((c, k) => items.push({ c, after: k === 0 }));
  });
  return items;
};

/** A commit row is two lines (the subject, the author and day) and its padding, a month heading one line, until a
 *  drawn row is measured. */
const COMMIT_ROW_PX = 66;

function HistoryList({ repo, commits, now, busyDays }: { repo: string; commits: CommitSummary[]; now: number; busyDays: Set<string> }) {
  // Past FLAT commits a box narrows the list by subject, author or id, over every loaded commit (the browser's find in
  // page sees only the drawn rows).
  const { typed, applied, set: setTyped } = useTyped();
  const found = useMemo(() => rowsMatching(commits, applied, (c) => `${c.subject}\n${c.author}\n${c.commit}`), [commits, applied]);
  const items = useMemo(() => historyItems(found), [found]);
  const n = items.length;
  const { body, px, runs, windowed, focusIn } = useRowList<HTMLOListElement>({ n, row: COMMIT_ROW_PX, shownAt: -1 });
  let end = 0;
  // Rows left out of the page say their place in the list, so a screen reader reads "37 of 1,200", not "37 of 60".
  const place = (i: number) => (windowed ? { "aria-setsize": n, "aria-posinset": i + 1 } : {});
  return (
    <>
    {commits.length > FLAT ? (
      <div className="mb-2 flex">
        <FilterBox value={typed} set={setTyped} label="Filter commits" placeholder="Filter commits by subject, author or id" count={applied.trim() ? `${found.length} of ${commits.length}` : ""} />
      </div>
    ) : null}
    {!found.length ? <Note>No commit has &ldquo;{applied.trim()}&rdquo; in its row. Escape clears the box.</Note> : null}
    <ol ref={body} onFocus={focusIn} className="overflow-hidden rounded-lg border">
      {runs.flatMap(([a, z]) => {
        const gap = <ListGap key={`gap${a}`} rows={a - 1 - end} px={px} />;
        end = z;
        return [
          gap,
          ...items.slice(a - 1, z).map((it, k) => {
            const i = a - 1 + k;
            if ("head" in it)
              return (
                <li key={`h${it.head}\u0000${i}`} data-i={i} {...place(i)} className={cn("bg-muted/40 text-muted-foreground border-b", !it.first && "border-t")}>
                  <h3 className="flex items-center gap-2 px-3 py-1.5 text-[12px] font-medium">
                    <GitCommitHorizontal className="size-3.5" aria-hidden />
                    {it.head}
                    <span className="tabular-nums opacity-70">· {it.count.toLocaleString("en")}</span>
                  </h3>
                </li>
              );
            const c = it.c;
            const href = formatCode({ view: "commit", repo, id: c.commit });
            const ms = landedMs(c);
            const written = c.authorTime ? timestampMs(c.authorTime) : ms;
            return (
              <CommitRow
                key={c.commit}
                data-i={i}
                data-k={c.commit}
                {...place(i)}
                href={href}
                subject={c.subject || <span className="text-muted-foreground font-normal">(no subject)</span>}
                author={c.author || "?"}
                size={28}
                title={c.subject}
                className={cn("hover:bg-muted/40 min-w-0 items-center gap-3 px-3 py-2.5 transition-colors", !it.after && "border-t")}
                subjectClassName={`block text-[13.5px] font-medium break-words max-sm:line-clamp-2 sm:truncate ${link}`}
                metaClassName="items-center gap-1.5 text-[12px]"
                meta={
                  <>
                    <PersonName name={c.author} profile={c.profile} at={repo} className="truncate" />
                    {ms ? (
                      <>
                        <span aria-hidden>·</span>
                        <span className="shrink-0 tabular-nums" title={whenTitle(ms, written)}>
                          {whenText(ms, now, busyDays.has(new Date(ms).toISOString().slice(0, 10)))}
                        </span>
                      </>
                    ) : null}
                  </>
                }
                after={
                  <a
                    href={href}
                    className="hit text-muted-foreground hover:text-foreground hover:bg-muted shrink-0 rounded-md border px-1.5 font-mono text-[11.5px] transition-colors max-sm:hidden"
                    title={c.commit}
                  >
                    {short(c.commit)}
                  </a>
                }
              />
            );
          }),
        ];
      })}
      <ListGap rows={n - end} px={px} />
    </ol>
    </>
  );
}

/** Rows shaped like the history while it loads, so the page does not jump when it arrives. */
function HistorySkeleton() {
  return (
    <div role="status" aria-label="Reading the history" className="flex flex-col gap-2">
      <div className="bg-muted mb-0.5 ml-1 h-3 w-28 animate-pulse rounded" />
      <ol className="divide-y overflow-hidden rounded-lg border">
        {[72, 54, 64, 46, 58, 40].map((w, i) => (
          <li key={i} className="flex items-center gap-3 px-3 py-2.5">
            <span className="bg-muted size-7 shrink-0 animate-pulse rounded-full" />
            <div className="flex min-w-0 flex-1 flex-col gap-1.5">
              <span className="bg-muted h-3.5 animate-pulse rounded" style={{ width: `${w}%` }} />
              <span className="bg-muted h-3 w-32 animate-pulse rounded" />
            </div>
            <span className="bg-muted h-5 w-16 shrink-0 animate-pulse rounded-md" />
          </li>
        ))}
      </ol>
    </div>
  );
}

const STATUS: Record<string, { label: string; icon: ReactNode; tone: "live" | "bad" | "muted" }> = {
  A: { label: "added", icon: <FilePlus />, tone: "live" },
  D: { label: "deleted", icon: <FileMinus />, tone: "bad" },
  M: { label: "modified", icon: <FilePen />, tone: "muted" },
  T: { label: "type changed", icon: <FilePen />, tone: "muted" },
};

/** Files whose diffs open with the page: at most this many, and only while their lines add up to LINES_OPEN. */
const FILES_OPEN = 25;
const LINES_OPEN = 1500;
/** A file with more changed lines than this starts closed even when the budget has room. */
const FILE_LINES_OPEN = 600;

const REVIEW_STATE: Record<string, { text: string; tone: "live" | "bad" | "muted" | "info" }> = {
  open: { text: "Open", tone: "live" },
  merged: { text: "Merged", tone: "info" },
  closed: { text: "Closed", tone: "bad" },
  abandoned: { text: "Abandoned", tone: "muted" },
};
const VERDICT_TONE = { good: "live", bad: "bad", muted: "muted" } as const;

/** One commit as a forge shows a change: its title and people, then two tabs. Overview has the message with
 *  its references linked, the review that landed it (its reviewers, votes and conversation) and the details;
 *  Files changed (`?tab=files`) has every changed file's diff with the review's inline comments under their
 *  lines. Both stay mounted, so a tab switch keeps the diffs that were read and the files opened or closed. */
export function CommitView({ repo, id }: { repo: string; id: string }) {
  const now = useNow();
  // A full id is the commit itself; anything else (a branch, a tag) is resolved like a ref.
  const load = useSourceLoad(async () => getCommit(repo, isCommitId(id) ? id : await commitOf(repo, id)), `commit\u0000${repo}\u0000${id}`);
  const c = load.data;
  // The review is extra: a forge the lake has not read, or an engine without GetReview, leaves it out.
  const rv = useLoad(async () => (c ? getReview(repo, c.commit).catch(() => null) : null), `review\u0000${repo}\u0000${c?.commit ?? ""}`);
  const review = rv.data ?? null;
  const msg = useMemo(() => parseCommitMessage(c?.message ?? ""), [c?.message]);
  const { subject, body, squashed, trailers } = msg;
  const pr = msg.pr !== null ? { n: msg.pr, url: pullRequestUrl(repo, msg.pr) } : null;
  const gerrit = reviewedOn(msg);
  const text = useMemo(() => linkRefs(body, repo, gerrit ?? (review?.kind === "gerrit_change" ? review.url : null)), [body, repo, gerrit, review]);
  const reviewers = useMemo(() => reviewerRows(review?.reviewers ?? []), [review]);
  // Co-authored-by and the like, one row a key, by name only. The review's own rows say who reviewed and
  // where, so with a review Reviewed-by is not repeated; Reviewed-on and PR-URL are the head's link.
  // A Gerrit vote the submit wrote as a trailer (Auto-Submit, LUCI-TryBot-Result) is the Reviewers card's chip,
  // and a value that was only an address says nothing once the address is hidden.
  const votes = new Set(reviewers.flatMap((r) => r.verdicts.map((v) => v.label.toLowerCase())));
  const byKey = new Map<string, ReactNode[]>();
  for (const t of trailers) {
    if (/^(reviewed-on|pr-url)$/i.test(t.key) || (reviewers.length && /^reviewed-by$/i.test(t.key))) continue;
    if (votes.has(t.key.toLowerCase()) || !t.name.replace(EMAIL_HIDDEN, "").trim()) continue;
    const v = t.url ? (
      <a key={t.url} href={t.url} target="_blank" rel="noreferrer noopener" className={`break-all ${link}`}>
        {t.name}
      </a>
    ) : (
      t.name
    );
    byKey.set(t.key, [...(byKey.get(t.key) ?? []), v]);
  }
  const trailerRows = [...byKey].map(([k, vs]): [string, ReactNode] => [
    trailerLabel(k, vs.length),
    <span className="flex min-w-0 flex-wrap gap-x-1 [overflow-wrap:anywhere]">{vs.map((v, i) => <span key={i}>{v}{i < vs.length - 1 ? "," : ""}</span>)}</span>,
  ]);
  const reviewUrl = review?.url || gerrit || pr?.url || null;
  const reviewLabel = review ? reviewName(review) : gerrit ? "Code review" : pr ? `Pull request #${pr.n}` : "";
  const { hash, params } = useHashQuery();
  const tab = params.get("tab") === "files" ? "files" : "overview";
  const filesHref = withQuery(hash, { tab: "files" });
  return (
    <div className="flex flex-col gap-4">
      <PageHead
        eyebrow={`Code / ${repo} / Commit`}
        title={c ? <span className="text-pretty">{subject || "(no subject)"}</span> : <span className="font-mono">{short(id)}</span>}
        lede={c ? null : <span className="font-mono text-[12.5px] break-all">{id}</span>}
        aside={
          c ? (
            <>
              {reviewUrl ? (
                <a href={reviewUrl} target="_blank" rel="noreferrer noopener" className={outlineButton} title={`Open the review on ${/github\.com/.test(reviewUrl) ? "GitHub" : "its forge"}`}>
                  <GitPullRequest />
                  {reviewLabel}
                  <ExternalLink />
                </a>
              ) : null}
              <a href={formatCode({ view: "tree", repo, ref: c.commit, path: "" })} className={outlineButton} title={`The tree at this commit (${c.tree})`}>
                <FolderTree />
                Browse files
              </a>
              <a href={formatCode({ view: "commits", repo, ref: c.commit, path: "" })} className={outlineButton} title="The commits before and including this one">
                <History />
                History
              </a>
            </>
          ) : null
        }
      />
      {load.error ? (
        <ReadFailed title="Could not read this commit" error={load.error} retry={load.reload} />
      ) : !c ? (
        <Card>
          <Note>Reading the commit…</Note>
        </Card>
      ) : (
        <>
          <Byline repo={repo} c={c} now={now} review={review} />
          <TabNav
            label="Commit"
            current={tab}
            tabs={[
              { key: "overview", href: withQuery(hash, { tab: null }), text: "Overview", icon: <FileText className="size-3.5" aria-hidden /> },
              { key: "files", href: filesHref, text: "Files changed", icon: <Files className="size-3.5" aria-hidden />, count: c.changes.length },
            ]}
          />
          <div className={cn("grid min-w-0 gap-4 lg:grid-cols-[minmax(0,1fr)_20rem]", tab !== "overview" && "hidden")}>
            <div className="flex min-w-0 flex-col gap-4">
              {body ? (
                <Card title={pr ? `Pull request #${pr.n}` : "Message"} description={pr ? "The description, as GitHub wrote it into the merge" : undefined}>
                  <Markdown text={text} front="hide" at={{ repo, ref: c.commit, path: "" }} className="text-[14px]" />
                </Card>
              ) : null}
              {review ? (
                <Conversation review={review} now={now} filesHref={filesHref} />
              ) : rv.loading ? (
                <Card>
                  <Note>Asking the lake for the review…</Note>
                </Card>
              ) : null}
              {squashed.length ? <Squashed items={squashed} /> : null}
            </div>
            <div className="flex min-w-0 flex-col gap-4">
              {reviewers.length ? (
                <Card title="Reviewers" description={review?.kind === "gerrit_change" ? "Each person's latest vote per label" : undefined}>
                  <ul className="flex flex-col gap-2.5">
                    {reviewers.map((r) => (
                      <li key={r.name} className="flex min-w-0 flex-col gap-1">
                        <span className="flex min-w-0 items-center gap-2 text-[13px]">
                          <Avatar name={r.name} size={20} />
                          <Who name={r.name} repo={repo} />
                        </span>
                        {r.verdicts.length ? (
                          <span className="flex flex-wrap gap-1 pl-7">
                            {r.verdicts.map((v) => (
                              <Pill key={v.label} tone={VERDICT_TONE[v.tone]}>
                                {v.text}
                              </Pill>
                            ))}
                          </span>
                        ) : null}
                      </li>
                    ))}
                  </ul>
                </Card>
              ) : null}
              <Card title="Details">
                <Facts
                  sans
                  wrap
                  rows={[
                    [
                      "Commit",
                      <span className="flex min-w-0 items-center gap-1.5">
                        <span className="font-mono text-[12px]" title={c.commit}>
                          {short(c.commit)}
                        </span>
                        <CopyButton text={c.commit} />
                      </span>,
                    ],
                    [
                      c.parents.length === 1 ? "Parent" : "Parents",
                      c.parents.length ? (
                        <span className="flex flex-wrap gap-x-3 font-mono text-[12px]">
                          {c.parents.map((p) => (
                            <a key={p} href={formatCode({ view: "commit", repo, id: p })} className={link} title={p}>
                              <GitCommitHorizontal className="mr-1 inline size-3.5" />
                              {short(p)}
                            </a>
                          ))}
                        </span>
                      ) : (
                        <span className="text-muted-foreground">None: the first commit</span>
                      ),
                    ],
                    [
                      "Tree",
                      <a href={formatCode({ view: "tree", repo, ref: c.commit, path: "" })} className={`font-mono text-[12px] ${link}`} title={c.tree}>
                        {short(c.tree)}
                      </a>,
                    ],
                    ...trailerRows,
                  ]}
                />
              </Card>
            </div>
          </div>
          <section className={cn(tab !== "files" && "hidden")}>
            <FilesChanged repo={repo} commit={c.commit} parent={c.parents[0]} changes={c.changes} comments={review?.comments ?? []} now={now} />
          </section>
        </>
      )}
    </div>
  );
}

/** A person by name: the card (with `at`) for a named one, plain text for an account the forge did not name. */
function Who({ name, repo, className }: { name: string; repo: string; className?: string }) {
  return name === UNNAMED ? (
    <span className={cn("text-muted-foreground italic", className)}>{name}</span>
  ) : (
    <PersonName name={name} at={repo} className={cn("min-w-0 truncate font-medium", className)} />
  );
}

/** Who wrote the commit and when; who committed it when that is someone else; the review's state. */
function Byline({ repo, c, now, review }: { repo: string; c: GetCommitResponse; now: number; review: Review | null }) {
  const a = c.author;
  const k = c.committer;
  const at = (s: Signature | undefined) => (s?.time ? whenText(timestampMs(s.time), now) : "");
  const state = review ? REVIEW_STATE[review.state] : undefined;
  return (
    <div className="flex flex-wrap items-center gap-x-2 gap-y-1.5 text-[13px]">
      {state ? <Pill tone={state.tone}>{state.text}</Pill> : null}
      {a ? (
        <span className="flex min-w-0 items-center gap-1.5">
          <Avatar name={a.name || "?"} size={20} />
          <Who name={a.name} repo={repo} />
          <span className="text-muted-foreground">authored {at(a)}</span>
        </span>
      ) : null}
      {k && (k.name !== a?.name || at(k) !== at(a)) ? (
        <span className="text-muted-foreground flex min-w-0 items-center gap-1.5">
          ·
          {k.name !== a?.name ? (
            <>
              <span>committed by</span>
              <Who name={k.name} repo={repo} className="text-foreground" />
            </>
          ) : (
            <span>committed</span>
          )}
          <span>{at(k)}</span>
        </span>
      ) : null}
    </div>
  );
}

/** The review's conversation, oldest first, as the forge's page has it: an upload or a bare vote is one line,
 *  a message with words is a card with its Markdown. */
function Conversation({ review, now, filesHref }: { review: Review; now: number; filesHref: string }) {
  const entries = useMemo(() => review.messages.map(readMessage), [review]);
  const nComments = review.comments.length;
  return (
    <Card
      title={
        <span className="flex flex-wrap items-center gap-2">
          <MessagesSquare className="text-muted-foreground size-4" />
          {reviewName(review)}
        </span>
      }
      description={review.title ? <span className="text-foreground/80">{review.title}</span> : undefined}
      aside={
        review.url ? (
          <a href={review.url} target="_blank" rel="noreferrer noopener" className={outlineButton}>
            Open on {review.kind === "gerrit_change" ? "Gerrit" : "GitHub"}
            <ExternalLink />
          </a>
        ) : undefined
      }
    >
      {nComments ? (
        <p className="mb-3 text-[13px]">
          {nComments.toLocaleString("en")} inline {nComments === 1 ? "comment" : "comments"} on the code,{" "}
          <a href={filesHref} className={`text-primary ${link}`}>
            shown under their lines in Files changed
          </a>
          .
        </p>
      ) : null}
      {entries.length ? (
        <ol className="relative flex flex-col gap-2.5 before:absolute before:top-2 before:bottom-2 before:left-[10px] before:w-px before:bg-border">
          {entries.map((e, i) => (
            <li key={i} className="relative flex min-w-0 gap-2.5">
              <span className="bg-card relative z-[1] flex shrink-0 rounded-full">
                <Avatar name={e.author} size={21} />
              </span>
              {e.event ? (
                <div className="flex min-w-0 flex-1 flex-wrap items-center gap-x-1.5 gap-y-1 pt-px text-[13px]">
                  <Who name={e.author} repo="" />
                  {e.body ? <span className="text-muted-foreground min-w-0 [overflow-wrap:anywhere]">{lowerFirst(e.body)}</span> : null}
                  <Votes e={e} />
                  <When e={e} now={now} />
                </div>
              ) : (
                <div className="min-w-0 flex-1 rounded-lg border">
                  <div className="bg-muted/40 flex flex-wrap items-center gap-x-1.5 gap-y-1 border-b px-3 py-1.5 text-[13px]">
                    <Who name={e.author} repo="" />
                    <Votes e={e} />
                    <When e={e} now={now} />
                  </div>
                  <div className="px-3 py-2">
                    <Markdown text={e.body} front="hide" className="text-[13.5px]" />
                  </div>
                </div>
              )}
            </li>
          ))}
        </ol>
      ) : (
        <Note>No messages on this review.</Note>
      )}
    </Card>
  );
}

const lowerFirst = (s: string) => (/^[A-Z][a-z]/.test(s) ? s[0].toLowerCase() + s.slice(1) : s);

function Votes({ e }: { e: Entry }) {
  return (
    <>
      {e.patchSet ? <span className="text-muted-foreground font-mono text-[11.5px]">PS{e.patchSet}</span> : null}
      {e.votes.map((v, i) => (
        <Pill key={i} tone={VERDICT_TONE[v.tone]}>
          {v.text}
        </Pill>
      ))}
    </>
  );
}

function When({ e, now }: { e: { time?: { seconds: bigint; nanos: number } }; now: number }) {
  if (!e.time) return null;
  const ms = Number(e.time.seconds) * 1000 + Math.floor(e.time.nanos / 1e6);
  return (
    <time className="text-muted-foreground ml-auto shrink-0 text-[12px]" dateTime={new Date(ms).toISOString()} title={new Date(ms).toUTCString()}>
      {whenText(ms, now)}
    </time>
  );
}

/** Every changed file with its diff, as a forge's "Files changed": a summary, the layout and a row a file
 *  that opens its diff. The first files open with the page while their changed lines fit a budget; a diff
 *  reads its two sides only when it comes near the screen. */
function FilesChanged(p: { repo: string; commit: string; parent?: string; changes: FileChange[]; comments: ReviewComment[]; now: number }) {
  const { repo, commit, parent, changes } = p;
  const wide = useMedia(WIDE);
  const [split, setSplit] = useState(false);
  const threads = useMemo(() => commentThreads(p.comments), [p.comments]);
  const counted = changes.every((f) => f.additions !== undefined && f.deletions !== undefined);
  const added = counted ? changes.reduce((n, f) => n + (f.additions ?? 0), 0) : null;
  const removed = counted ? changes.reduce((n, f) => n + (f.deletions ?? 0), 0) : null;
  const most = counted ? Math.max(1, ...changes.map((f) => (f.additions ?? 0) + (f.deletions ?? 0))) : 1;
  // Which diffs start open: the first FILES_OPEN while their lines add up to LINES_OPEN, a big one closed.
  const start = useMemo(() => {
    const out = new Set<string>();
    let lines = 0;
    for (const f of changes.slice(0, FILES_OPEN)) {
      const n = f.binary ? 0 : counted ? (f.additions ?? 0) + (f.deletions ?? 0) : 100;
      if (n > FILE_LINES_OPEN || lines + n > LINES_OPEN) continue;
      lines += n;
      out.add(f.path);
    }
    return out;
  }, [changes, counted]);
  const [open, setOpen] = useState<Record<string, boolean>>({});
  const isOpen = (f: FileChange) => open[f.path] ?? start.has(f.path);
  const all = (v: boolean) => setOpen(Object.fromEntries(changes.map((f) => [f.path, v])));
  const anyOpen = changes.some(isOpen);
  return (
    <Card
      title="Files changed"
      description={
        changes.length ? (
          <span className="flex flex-wrap items-center gap-x-2">
            <span>
              {changes.length.toLocaleString("en")} {changes.length === 1 ? "file" : "files"}
            </span>
            {added !== null && removed !== null ? <PlusMinus added={added} removed={removed} /> : null}
            {threads.length ? <span>· {p.comments.length.toLocaleString("en")} review {p.comments.length === 1 ? "comment" : "comments"}</span> : null}
          </span>
        ) : undefined
      }
      aside={
        changes.length ? (
          <span className="flex flex-wrap items-center gap-2">
            {wide ? (
              <span role="group" aria-label="Layout" className="flex">
                {(["Unified", "Split"] as const).map((l, i) => (
                  <button
                    key={l}
                    type="button"
                    aria-pressed={split === !!i}
                    onClick={() => setSplit(!!i)}
                    className={cn(BTN, i ? "rounded-l-none border-l-0" : "rounded-r-none", split === !!i && "bg-accent text-foreground font-medium")}
                  >
                    {l}
                  </button>
                ))}
              </span>
            ) : null}
            <button type="button" className={BTN} onClick={() => all(!anyOpen)}>
              {anyOpen ? <ChevronsDownUp /> : <ChevronsUpDown />}
              {anyOpen ? "Collapse all" : "Expand all"}
            </button>
          </span>
        ) : undefined
      }
      bodyClass="flex flex-col gap-3 px-3 pb-3"
    >
      {changes.length ? (
        changes.map((f) => (
          <FileDiff
            key={`${f.status}\u0000${f.path}`}
            repo={repo}
            commit={commit}
            parent={parent}
            f={f}
            most={most}
            open={isOpen(f)}
            toggle={() => setOpen((o) => ({ ...o, [f.path]: !isOpen(f) }))}
            split={wide && split}
            threads={threads.filter((t) => t.path === f.path)}
            now={p.now}
          />
        ))
      ) : (
        <Note>The lake has not recorded this commit's changed files yet.</Note>
      )}
    </Card>
  );
}

function PlusMinus({ added, removed }: { added: number; removed: number }) {
  return (
    <span className="font-mono text-[12px] tabular-nums" aria-label={`${added} lines added, ${removed} removed`}>
      <span style={{ color: TONE.add }}>+{added.toLocaleString("en")}</span> <span style={{ color: TONE.del }}>−{removed.toLocaleString("en")}</span>
    </span>
  );
}

/** Five blocks for a file's share of added and removed lines, as GitHub draws it; scaled to the biggest file. */
function ChangeBar({ added, removed, most }: { added: number; removed: number; most: number }) {
  const n = added + removed;
  const filled = n ? Math.max(1, Math.round((5 * n) / Math.max(most, n))) : 0;
  const green = n ? Math.round((filled * added) / n) : 0;
  return (
    <span className="hidden gap-px sm:flex" aria-hidden>
      {Array.from({ length: 5 }, (_, i) => (
        <span
          key={i}
          className="size-2 rounded-[2px]"
          style={{ background: i < green ? TONE.add : i < filled ? TONE.del : "var(--color-muted)" }}
        />
      ))}
    </span>
  );
}

type Thread = { path: string; line: number; side: string; comments: ReviewComment[] };

/** One changed file: its row (status, path, counts) and, open, its diff with the review's comments. */
function FileDiff(p: {
  repo: string;
  commit: string;
  parent?: string;
  f: FileChange;
  most: number;
  open: boolean;
  toggle: () => void;
  split: boolean;
  threads: Thread[];
  now: number;
}) {
  const { repo, commit, parent, f } = p;
  const s = STATUS[f.status] ?? { label: f.status, icon: <FilePen />, tone: "muted" as const };
  const at = f.status === "D" ? parent : commit;
  const box = useRef<HTMLDivElement>(null);
  const near = useNear(box, p.open);
  const nComments = p.threads.reduce((n, t) => n + t.comments.length, 0);
  return (
    <div ref={box} className="min-w-0 rounded-lg border">
      <div className={cn("bg-card sticky top-0 z-[2] flex min-w-0 items-center gap-2 px-2.5 py-1.5 text-[13px]", p.open ? "rounded-t-lg border-b" : "rounded-lg")}>
        <button type="button" onClick={p.toggle} aria-expanded={p.open} aria-label={`${p.open ? "Hide" : "Show"} the changes to ${f.path}`} className="hover:bg-accent text-muted-foreground flex size-6 shrink-0 items-center justify-center rounded-md [&>svg]:size-4">
          {p.open ? <ChevronDown /> : <ChevronRight />}
        </button>
        <span className="text-muted-foreground flex size-4 shrink-0 items-center [&>svg]:size-4" title={s.label}>
          {s.icon}
        </span>
        {at ? (
          <a href={formatCode({ view: "blob", repo, ref: at, path: f.path })} className={`min-w-0 truncate font-mono text-[12.5px] ${link}`} title={`Open ${f.path} as it is ${f.status === "D" ? "before" : "at"} this commit`}>
            {f.path}
          </a>
        ) : (
          <span className="min-w-0 truncate font-mono text-[12.5px]">{f.path}</span>
        )}
        <span className="ml-auto flex shrink-0 items-center gap-2">
          {nComments ? (
            <span className="text-muted-foreground flex items-center gap-1 text-[12px]" title={`${nComments} review ${nComments === 1 ? "comment" : "comments"}`}>
              <MessageSquare className="size-3.5" />
              {nComments}
            </span>
          ) : null}
          {f.oldMode && f.newMode && f.oldMode !== f.newMode ? (
            <span className="text-muted-foreground hidden font-mono text-[11.5px] sm:inline">
              {f.oldMode} → {f.newMode}
            </span>
          ) : null}
          {f.binary ? (
            <span className="text-muted-foreground text-[12px]">binary</span>
          ) : f.additions !== undefined && f.deletions !== undefined ? (
            <>
              <PlusMinus added={f.additions} removed={f.deletions} />
              <ChangeBar added={f.additions} removed={f.deletions} most={p.most} />
            </>
          ) : null}
          <span className="hidden sm:inline-flex">
            <Pill tone={s.tone}>{s.label}</Pill>
          </span>
        </span>
      </div>
      {p.open ? (
        near ? (
          <ChangeDiff repo={repo} commit={commit} parent={parent} f={f} split={p.split} threads={p.threads} now={p.now} />
        ) : (
          <div className="h-24" />
        )
      ) : null}
    </div>
  );
}

/** True once the element has come within a screen or so of the view while `on`, and stays true. */
function useNear(ref: RefObject<HTMLElement | null>, on: boolean) {
  const [near, setNear] = useState(false);
  useEffect(() => {
    const el = ref.current;
    if (near || !on || !el) return;
    if (typeof IntersectionObserver === "undefined") return setNear(true);
    const io = new IntersectionObserver((es) => es.some((e) => e.isIntersecting) && setNear(true), { rootMargin: "800px 0px" });
    io.observe(el);
    return () => io.disconnect();
  }, [near, on]);
  return near;
}

/** A changed file's diff: its sides read at the commit and its first parent (not asked where the change says
 *  the file is not), shown as the file page shows changes, with the review's threads under their lines. A
 *  thread on the whole file, or on a line the sides do not have (an older patch set), heads the diff. */
function ChangeDiff(p: { repo: string; commit: string; parent?: string; f: FileChange; split: boolean; threads: Thread[]; now: number }) {
  const { repo, commit, parent, f } = p;
  const load = useLoad(
    async () => {
      const [before, after] = await Promise.all([
        f.status === "A" || !parent ? null : readSide(repo, parent, f.path),
        f.status === "D" ? null : readSide(repo, commit, f.path),
      ]);
      return { before, after };
    },
    `change\u0000${repo}\u0000${commit}\u0000${f.path}`,
  );
  const s = load.data ?? { before: null, after: null };
  const d = useLineDiff(s);
  const [full, setFull] = useState(false);
  const { notes, top } = useMemo(() => {
    const notes: Notes = { a: new Map(), b: new Map() };
    const top: Thread[] = [];
    for (const t of p.threads) {
      const old = t.side === "old";
      const max = old ? d.a.length : d.b.length;
      if (!d.diff || t.line < 1 || t.line > max) top.push(t);
      else (old ? notes.a : notes.b).set(t.line, <ThreadView key={`${t.side}${t.line}`} t={t} now={p.now} />);
    }
    return { notes, top };
  }, [p.threads, d, p.now]);
  if (load.error) return <ReadFailed title="Could not read the file" error={load.error} retry={load.reload} />;
  if (!load.data) return <Note>Reading the file…</Note>;
  return (
    <div className="min-w-0">
      {top.length ? (
        <div className="flex flex-col gap-2 border-b p-3">
          {top.map((t) => (
            <ThreadView key={`${t.side}${t.line}`} t={t} now={p.now} />
          ))}
        </div>
      ) : null}
      <div className="overflow-x-auto rounded-b-lg">
        <DiffBody
          repo={repo}
          at={commit}
          path={f.path}
          vs={`${commit}^`}
          s={s}
          d={d}
          split={p.split && !!s.before && !!s.after}
          full={full}
          showAll={() => setFull(true)}
          notes={p.threads.length ? notes : undefined}
        />
      </div>
    </div>
  );
}

/** A review's comments on one line, oldest first. */
function ThreadView({ t, now }: { t: Thread; now: number }) {
  const where = t.line ? `${t.side === "old" ? "Old" : "New"} line ${t.line}` : "The whole file";
  return (
    <div className="bg-card overflow-hidden rounded-lg border">
      <p className="text-muted-foreground bg-muted/40 border-b px-3 py-1 text-[11.5px]">{where}</p>
      <ol className="divide-y">
        {t.comments.map((c, i) => {
          const e = readMessage(c);
          return (
            <li key={i} className="flex min-w-0 gap-2 px-3 py-2">
              <Avatar name={e.author} size={20} />
              <div className="min-w-0 flex-1">
                <div className="flex flex-wrap items-center gap-x-1.5 text-[12.5px]">
                  <span className={cn("font-medium", e.author === UNNAMED && "text-muted-foreground italic font-normal")}>{e.author}</span>
                  <When e={e} now={now} />
                </div>
                <Markdown text={e.body} front="hide" className="text-[13px]" />
              </div>
            </li>
          );
        })}
      </ol>
    </div>
  );
}

/** A trailer key as a facts label: `Co-authored-by` → "Co-authors", `Signed-off-by` → "Signed off by". */
function trailerLabel(key: string, n: number): string {
  if (/^co-authored-by$/i.test(key)) return n === 1 ? "Co-author" : "Co-authors";
  const s = key.replace(/-/g, " ").toLowerCase();
  return s[0].toUpperCase() + s.slice(1);
}

const SQUASHED_SHOWN = 12;

/** The commits a squash merge folded in, oldest first: the first few, then all on request. */
function Squashed({ items }: { items: string[] }) {
  const [all, setAll] = useState(items.length <= SQUASHED_SHOWN + 3);
  const shown = all ? items : items.slice(0, SQUASHED_SHOWN);
  // One ordered list, so each line keeps its inline Markdown (`code`, links) and its number.
  const text = useMemo(() => shown.map((x, i) => `${i + 1}. ${x}`).join("\n"), [shown]);
  return (
    <Card title="Squashed commits" description={`${items.length.toLocaleString("en")} commits folded into this one, oldest first`}>
      <Markdown text={text} front="hide" className="md-squashed text-[13px]" />
      {all ? null : (
        <div className="pt-2">
          <button type="button" className={outlineButton} onClick={() => setAll(true)}>
            Show all {items.length.toLocaleString("en")}
          </button>
        </div>
      )}
    </Card>
  );
}
