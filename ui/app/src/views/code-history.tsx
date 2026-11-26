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
import { FileMinus, FilePen, FilePlus, FolderTree, GitCommitHorizontal, GitPullRequest, History } from "lucide-react";
import { useMemo, useState, type ReactNode } from "react";
import { formatCode, isCommitId } from "../code-route.ts";
import { parseCommitMessage, pullRequestUrl } from "../commit-message.ts";
import { Markdown } from "../markdown.tsx";
import type { Signature } from "../gen/ahto/source/v1/source_pb.ts";
import { monthRuns, whenText } from "../format.ts";
import { useNow } from "../pages.tsx";
import { useMore } from "../paging.ts";
import { Avatar, Card, Facts, MoreFooter, Note, outlineButton, PageHead, PersonName, Pill } from "../parts.tsx";
import { commitOf, getCommit, HISTORY_PAGE, listHistory, resolve, type FileChange } from "../source.ts";
import { CodeHead, useCodeReload, useSourceLoad } from "./code.tsx";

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
  useCodeReload(repo);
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
          <Note>{load.error}</Note>
        ) : !commits ? (
          <HistorySkeleton />
        ) : !commits.length ? (
          <Note>No history in the lake for this path yet. The crawler records which commits changed which files; it appears here once it has.</Note>
        ) : (
          <div className="overflow-hidden rounded-lg border">
            {monthRuns(commits, (c) => (c.authorTime ? timestampMs(c.authorTime) : undefined)).map((run, i) => (
              <section key={`${i}\u0000${run.month}`} aria-label={run.month} className={i ? "border-t" : undefined}>
                <h3 className="bg-muted/40 text-muted-foreground flex items-center gap-2 border-b px-3 py-1.5 text-[12px] font-medium">
                  <GitCommitHorizontal className="size-3.5" aria-hidden />
                  {run.month}
                  <span className="tabular-nums opacity-70">· {run.rows.length.toLocaleString("en")}</span>
                </h3>
                <ol className="divide-y">
                  {run.rows.map((c) => {
                    const href = formatCode({ view: "commit", repo, id: c.commit });
                    const ms = c.authorTime ? timestampMs(c.authorTime) : 0;
                    return (
                      <li key={c.commit} className="hover:bg-muted/40 flex min-w-0 items-center gap-3 px-3 py-2.5 transition-colors">
                        <Avatar name={c.author || "?"} size={28} />
                        <div className="min-w-0 flex-1">
                          <a href={href} className={`block text-[13.5px] font-medium break-words max-sm:line-clamp-2 sm:truncate ${link}`} title={c.subject}>
                            {c.subject || <span className="text-muted-foreground font-normal">(no subject)</span>}
                          </a>
                          <div className="text-muted-foreground mt-0.5 flex min-w-0 items-center gap-1.5 text-[12px]">
                            <PersonName name={c.author} profile={c.profile} at={repo} className="truncate" />
                            {ms ? (
                              <>
                                <span aria-hidden>·</span>
                                <span className="shrink-0 tabular-nums" title={new Date(ms).toLocaleString()}>
                                  {whenText(ms, now)}
                                </span>
                              </>
                            ) : null}
                          </div>
                        </div>
                        <a
                          href={href}
                          className="text-muted-foreground hover:text-foreground hover:bg-muted shrink-0 rounded-md border px-1.5 py-0.5 font-mono text-[11.5px] transition-colors max-sm:hidden"
                          title={c.commit}
                        >
                          {short(c.commit)}
                        </a>
                      </li>
                    );
                  })}
                </ol>
              </section>
            ))}
          </div>
        )}
        {commits?.length ? <MoreFooter m={m} size={HISTORY_PAGE} /> : null}
      </Card>
    </div>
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

const STATUS: Record<string, { label: string; icon: ReactNode }> = {
  A: { label: "added", icon: <FilePlus /> },
  D: { label: "deleted", icon: <FileMinus /> },
  M: { label: "modified", icon: <FilePen /> },
  T: { label: "type changed", icon: <FilePen /> },
};

/** One commit: its message, who wrote and committed it and when, its parents, its tree and its changes. */
export function CommitView({ repo, id }: { repo: string; id: string }) {
  const now = useNow();
  // A full id is the commit itself; anything else (a branch, a tag) is resolved like a ref.
  const load = useSourceLoad(async () => getCommit(repo, isCommitId(id) ? id : await commitOf(repo, id)), `commit\u0000${repo}\u0000${id}`);
  useCodeReload(repo);
  const c = load.data;
  const msg = useMemo(() => parseCommitMessage(c?.message ?? ""), [c?.message]);
  const { subject, body, squashed, trailers } = msg;
  const pr = msg.pr !== null ? { n: msg.pr, url: pullRequestUrl(repo, msg.pr) } : null;
  // Co-authored-by and the like, one row a key, by name only.
  const byKey = new Map<string, string[]>();
  for (const t of trailers) byKey.set(t.key, [...(byKey.get(t.key) ?? []), t.name]);
  const trailerRows = [...byKey].map(([k, names]): [string, ReactNode] => [trailerLabel(k, names.length), names.join(", ")]);
  const who = (s: Signature | undefined) =>
    s ? (
      <span>
        {s.name || "unknown"}
        {s.time ? <span className="text-muted-foreground"> · {whenText(timestampMs(s.time), now)}</span> : null}
      </span>
    ) : (
      ""
    );
  return (
    <div className="flex flex-col gap-4">
      <PageHead
        eyebrow={`Code / ${repo} / Commit`}
        title={c ? subject || "(no subject)" : <span className="font-mono">{short(id)}</span>}
        lede={<span className="font-mono text-[12.5px] break-all">{c?.commit ?? id}</span>}
        aside={
          c ? (
            <>
              {pr?.url ? (
                <a href={pr.url} target="_blank" rel="noreferrer noopener" className={outlineButton} title="The pull request on GitHub">
                  <GitPullRequest />
                  Pull request #{pr.n}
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
        <Card>
          <Note>{load.error}</Note>
        </Card>
      ) : !c ? (
        <Card>
          <Note>Reading the commit…</Note>
        </Card>
      ) : (
        <>
          {body ? (
            <Card title={pr ? `Pull request #${pr.n}` : "Message"} description={pr ? "The description, as GitHub wrote it into the merge" : undefined}>
              <Markdown text={body} front="hide" at={{ repo, ref: c.commit, path: "" }} className="text-[14px]" />
            </Card>
          ) : null}
          <Card>
            <Facts
              sans
              rows={[
                ["Author", who(c.author)],
                ["Committer", who(c.committer)],
                ...trailerRows,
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
              ]}
            />
          </Card>
          {squashed.length ? <Squashed items={squashed} /> : null}
          <Card title="Changed files" description={c.changes.length ? `${c.changes.length.toLocaleString("en")} ${c.changes.length === 1 ? "file" : "files"}` : undefined} bodyClass="px-2 pb-2">
            {c.changes.length ? (
              <ul className="flex flex-col">
                {c.changes.map((f) => (
                  <Change key={`${f.status}\u0000${f.path}`} repo={repo} commit={c.commit} parent={c.parents[0]} f={f} />
                ))}
              </ul>
            ) : (
              <Note>The lake has not recorded this commit's changed files yet.</Note>
            )}
          </Card>
        </>
      )}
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

/** A changed file: a deleted one links to the file as it was in the first parent. */
function Change({ repo, commit, parent, f }: { repo: string; commit: string; parent?: string; f: FileChange }) {
  const s = STATUS[f.status] ?? { label: f.status, icon: <FilePen /> };
  const at = f.status === "D" ? parent : commit;
  return (
    <li className="hover:bg-muted/50 flex min-w-0 items-center gap-2 rounded-md px-2 py-1.5 text-[13px]">
      <span className="text-muted-foreground flex size-4 shrink-0 items-center [&>svg]:size-4" title={s.label}>
        {s.icon}
      </span>
      {at ? (
        <a href={formatCode({ view: "blob", repo, ref: at, path: f.path })} className={`min-w-0 flex-1 truncate font-mono text-[12.5px] ${link}`} title={f.path}>
          {f.path}
        </a>
      ) : (
        <span className="min-w-0 flex-1 truncate font-mono text-[12.5px]">{f.path}</span>
      )}
      {f.oldMode && f.newMode && f.oldMode !== f.newMode ? (
        <span className="text-muted-foreground font-mono text-[11.5px]">
          {f.oldMode} → {f.newMode}
        </span>
      ) : null}
      <Pill tone={f.status === "A" ? "live" : f.status === "D" ? "bad" : "muted"}>{s.label}</Pill>
    </li>
  );
}
