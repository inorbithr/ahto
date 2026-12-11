// The code browser's file page (atlas/prd/0002-ahto-ui-code-browser.md, "A file page"), laid out as the
// design's File screen: a strip of the files opened in this repository, a row with where the file is and its
// size, then the text full height, highlighted read-only with the shared highlighter (code.tsx). Line numbers
// select `#L10` or `#L10-L20`. The file's facts, life and co-changes are in the workbench's Inspector, its
// outline in the left panel. Written for ahto on 2026-11-23.
//
// A binary file shows its size and a download link. A text over FLAT lines draws only the rows near the screen,
// and a text over READ_MAX is read a window of 2,000 lines at a time as it scrolls (file-windows.ts,
// atlas/studies/0027-large-file-streaming.md, 2026-11-30); the selected lines are always drawn.
//
// With `vs` in the address (chunk 21) the page shows the file's changes instead: from the file at `vs` (a
// commit, or `<id>^` for that commit's first parent) to the file at the page's ref, as a line diff (diff.ts)
// in one column or side by side, unchanged runs folded. A file that is not text on either side shows its
// before and after as cards. The time bar's months and Play travel with `vs` set, so stepping through time
// shows what each step changed.
import { timestampMs } from "@bufbuild/protobuf/wkt";
import { cn } from "@inorbithr/ui/frame/cn";
import { ChevronDown, ChevronUp, Crosshair, Download, History, Link2, X } from "lucide-react";
import { Fragment, useEffect, useMemo, useRef, useState, type MouseEvent, type ReactNode } from "react";
import { ApiError, RPC, unserved, useLoad } from "../api.ts";
import { blameLines, blameTime, heatTone, type BlameLine } from "../blame.ts";
import { useAllowed, useNotifications } from "../notifications.tsx";
import { buildsOf, createProbe, debuggerAt, debugOff, listTargets, PROBE_CAPTURE, PROBE_LIMITS, PROBE_SECRETS, probeProblem, probeSiteLines, RECORD_LIMITS, siteProblem, type Probe, type ProbeKind } from "../debug.ts";
import { codeLines, fileLang, type Piece } from "../code-highlight.ts";
import { formatCode, parentsOf, pickLines, shortRef, type Lines } from "../code-route.ts";
import { Pieces, useLanguage } from "../code.tsx";
import { codeBoxStyle, rowPx, useCodePrefs } from "../code-prefs.ts";
import { changesOf, diffLines, foldRows, pairRows, type Diff, type Part, type Row } from "../diff.ts";
import { bytesText, textLines, whenText } from "../format.ts";
import { Markdown } from "../markdown.tsx";
import { useNameCard } from "./name-card.tsx";
import { useSelectionBar } from "./selection-bar.tsx";
import { Facts, FIELD, InspectorHead, Note, outlineButton, primaryButton, ReadFailed, ScrollStrip, Seg, useMedia, WIDE } from "../parts.tsx";
import {
  commitOf,
  getCommit,
  getBlame,
  getFile,
  getFileLines,
  getText,
  listHistory,
  rawHref,
  type CommitSummary,
  type GetFileResponse,
} from "../source.ts";
import { langTone, languageOf, outlineOf } from "../workbench-data.ts";
import { linesText, useRepos, useSourceLoad } from "./code.tsx";
import { RightPanel, Sec } from "./workbench.tsx";
import { bandOf, rowRuns, WINDOW, Windows, windowOf, windowsIn } from "../file-windows.ts";

/** Above this the text is not fetched whole: it is read a window at a time. */
const READ_MAX = 4 << 20;
/** A longer diff shows this many lines until "Show all". */
const CUT_LINES = 2000;
/** The tab strip keeps this many files per repository. */
const TABS = 8;

/** `windowed` is a text too large to read whole (`text` is null): the page reads its lines a window at a time. */
export type Loaded = { commit: string; file: GetFileResponse; text: string | null; windowed?: boolean };

/** A file at a ref and its text when it is text and small enough. GetFile and the raw text are kept, so the
 *  page, the outline and the inspector share one read. */
export async function readFile(repo: string, at: string, path: string): Promise<Loaded> {
  const commit = await commitOf(repo, at);
  const file = await getFile(repo, commit, path);
  const e = file.entry;
  const isText = !!file.rawUrl && !e?.binary && e?.kind !== "gitlink";
  const whole = isText && Number(e?.size ?? 0) <= READ_MAX;
  return { commit, file, text: whole ? await getText(file.rawUrl) : null, windowed: isText && !whole };
}

/** A file's two sides for its changes: `before` at `base`, `after` at `head`, null where the path is not in
 *  that commit (added or deleted), and `base` null when `vs` names a root commit's parent. `last` is the newest
 *  commit that changed the path as of `head`, and `one` is true when the changes are exactly that commit's
 *  (then the header names it); `baseTime` is when `base` was made. */
export type Sides = {
  head: string;
  base: string | null;
  before: Loaded | null;
  after: Loaded | null;
  last: CommitSummary | null;
  one: boolean;
  baseTime: number | null;
};

/** The file at `commit`, or null when the path is not in it (GetFile answers 404). */
export async function readSide(repo: string, commit: string, path: string): Promise<Loaded | null> {
  try {
    return await readFile(repo, commit, path);
  } catch (e) {
    if (e instanceof ApiError && e.status === 404) return null;
    throw e;
  }
}

/** Both sides of the file between `vs` (a commit id, or `<id>^`) and `at`. Commits never change, so every
 *  read here is kept by the source cache. */
export async function readSides(repo: string, at: string, vs: string, path: string): Promise<Sides> {
  const head = await commitOf(repo, at);
  const parent = vs.endsWith("^");
  const child = parent ? await getCommit(repo, vs.slice(0, -1)) : null;
  const base = child ? (child.parents[0] ?? null) : vs;
  // A commit that added the file says so: no need to ask for it at the parent, where it is not.
  const added = !!child?.changes.some((c) => c.path === path && c.status === "A");
  const [before, after, hist, bc] = await Promise.all([
    base && !added ? readSide(repo, base, path) : null,
    readSide(repo, head, path),
    listHistory(repo, head, path, "", 2).catch(() => null),
    base ? getCommit(repo, base) : null,
  ]);
  const [last = null, prev] = hist?.commits ?? [];
  const one = !!last && (parent ? vs === `${last.commit}^` : base === prev?.commit);
  const t = bc?.author?.time ?? bc?.committer?.time;
  return { head, base, before, after, last, one, baseTime: t ? timestampMs(t) : null };
}

/** The design's small language mark on a tab. */
const BADGE: Record<string, string> = {
  markdown: "md", javascript: "js", typescript: "ts", python: "py", shell: "sh", makefile: "mk",
  gomod: "mod", gosum: "sum", text: "txt", yaml: "yml", gotmpl: "tmpl", html: "html", css: "css", go: "go",
};
export const langBadge = (lang: string) => BADGE[lang] ?? lang.slice(0, 4);

/** The files opened in each repository, in the order they were opened, for this tab's life. */
const opened = new Map<string, string[]>();

/** Whether Blame and Heat are on: they stay on from file to file for this tab's life. */
const helpers = { blame: false, heat: false };
export type Helpers = typeof helpers;
/** Turns Blame on for the next file opened, as the Debugger's Blame button does before it opens the file. */
export const blameOn = () => {
  helpers.blame = true;
};

export const BTN =
  "inline-flex h-7 items-center gap-1.5 rounded-md border px-2.5 text-[12.5px] whitespace-nowrap transition-colors hover:bg-accent disabled:cursor-not-allowed disabled:opacity-45 disabled:hover:bg-transparent [&>svg]:size-3.5";

/** A file at `rev`, or with `vs` its changes since `vs`. The view stays mounted while the ref, the lines or
 *  `vs` change (the time bar's Play steps through refs), keeping what it shows until the next read lands. */
export function FileView({ repo, rev, path, lines, vs }: { repo: string; rev: string; path: string; lines?: Lines; vs?: string }) {
  const at = rev || "HEAD";
  const load = useSourceLoad(
    async (): Promise<{ d: Loaded | null; s: Sides | null }> => {
      if (!vs) return { d: await readFile(repo, at, path), s: null };
      const s = await readSides(repo, at, vs, path);
      return { d: s.after ?? s.before, s };
    },
    `${repo}\u0000${at}\u0000${path}\u0000${vs ?? ""}`,
  );
  const { d = null, s = null } = load.data ?? {};
  const md = /\.(md|markdown|mdown)$/i.test(path);
  const [rendered, setRendered] = useState(true);
  const [on, setOn] = useState<Helpers>(() => ({ ...helpers }));
  const toggle = (k: keyof Helpers) => setOn((o) => (helpers[k] = !o[k], { ...o, [k]: helpers[k] }));
  // A probe is asked for on a Go file's selected line, shown as source; the form stays open as the line changes.
  const info = useNotifications().gateway.data?.info;
  const probes = !vs && !!info && !debugOff(info) && languageOf(path, d?.file.entry?.language) === "go" && (d?.text != null || !!d?.windowed);
  const [probing, setProbing] = useState(false);
  const pb = useProbeBuild(repo, path, probes);
  const line = probes && !(md && rendered) ? (lines?.from ?? 0) : 0;
  // The line toolbar's Add probe: the line becomes the address's, then the form opens on it.
  const probeAt = (n: number) => {
    if (lines?.from !== n || lines.to !== n) location.hash = formatCode({ view: "blob", repo, ref: at, path, lines: { from: n, to: n } });
    setProbing(true);
  };
  return (
    <div className="@container flex h-full min-h-0 flex-col">
      <Tabs repo={repo} at={at} path={path}>
        <Controls
          repo={repo}
          at={at}
          path={path}
          d={d}
          diff={!!vs}
          md={md && !vs && d?.text != null}
          rendered={rendered}
          flip={() => setRendered((r) => !r)}
          on={on}
          toggle={toggle}
          probe={probes ? { line, open: probing && line > 0, flip: () => setProbing((x) => !x), problem: siteProblem(pb.sites, line) } : null}
        />
      </Tabs>
      <Meta repo={repo} at={at} path={path} d={d} />
      {probing && line > 0 && d ? <ProbeForm repo={repo} commit={d.commit} path={path} line={line} pb={pb} close={() => setProbing(false)} /> : null}
      <div className="bg-background relative min-h-0 flex-1 overflow-auto" aria-busy={load.loading}>
        {load.error ? (
          <ReadFailed title="Could not read this file" error={load.error} retry={load.reload} className="m-4" />
        ) : !load.data ? (
          <Note>{vs ? "Reading the file's changes…" : "Reading the file…"}</Note>
        ) : s ? (
          <DiffView key={`${s.base}\u0000${s.head}`} repo={repo} at={at} path={path} vs={vs!} s={s} lines={lines} busy={load.loading} />
        ) : d ? (
          <Body repo={repo} at={at} path={path} d={d} lines={lines} rendered={md && rendered} on={on} probe={probes ? probeAt : undefined} sites={probes ? pb.sites : undefined} />
        ) : null}
      </div>
    </div>
  );
}

/** The files opened in this repository; × closes one and, if it is this file, opens its neighbour. */
function Tabs({ repo, at, path, children }: { repo: string; at: string; path: string; children: ReactNode }) {
  const [list, setList] = useState(() => {
    const l = opened.get(repo) ?? [];
    const n = l.includes(path) ? l : [...l, path].slice(-TABS);
    opened.set(repo, n);
    return n;
  });
  const href = (p: string) => formatCode({ view: "blob", repo, ref: at, path: p });
  const close = (p: string) => (ev: MouseEvent) => {
    ev.preventDefault();
    const n = list.filter((x) => x !== p);
    opened.set(repo, n);
    setList(n);
    if (p !== path) return;
    const next = n[Math.min(list.indexOf(p), n.length - 1)];
    location.hash = next ? href(next) : formatCode({ view: "tree", repo, ref: at, path: parentsOf(p).at(-1) ?? "" });
  };
  return (
    // On a phone the open files and the controls are two rows, each scrolling sideways, so neither pushes
    // the page wider than the screen; from sm they share one row as before.
    <div className="bg-card flex shrink-0 flex-col border-b sm:h-10 sm:flex-row sm:items-stretch">
      <ScrollStrip role="tablist" aria-label="Open files" keep='[aria-selected="true"]' active={path} className="flex h-10 min-w-0 items-stretch sm:h-auto sm:flex-1">
        {list.map((p) => {
          const on = p === path;
          const lang = languageOf(p);
          return (
            <a
              key={p}
              role="tab"
              aria-selected={on}
              href={href(p)}
              title={p}
              className={cn(
                "group relative flex shrink-0 items-center gap-2 border-r pr-2 pl-3.5 font-mono text-[12.5px]",
                on ? "bg-background text-foreground font-semibold" : "text-muted-foreground hover:text-foreground",
              )}
            >
              {on ? <span className="bg-foreground/80 absolute inset-x-0 top-0 h-[2px]" /> : null}
              <span className="text-[11px] font-semibold" style={{ color: langTone(lang) }}>
                {langBadge(lang)}
              </span>
              {p.split("/").pop()}
              <button
                type="button"
                onClick={close(p)}
                aria-label={`Close ${p}`}
                className={cn("hover:bg-accent flex size-5 items-center justify-center rounded", on ? "opacity-70" : "opacity-0 group-hover:opacity-70")}
              >
                <X className="size-3" />
              </button>
            </a>
          );
        })}
      </ScrollStrip>
      <ScrollStrip className="flex min-w-0 shrink-0 items-center gap-1.5 px-3 [scrollbar-width:none] max-sm:h-10 max-sm:border-t">{children}</ScrollStrip>
    </div>
  );
}

/** Blame, Heat, Show or Hide changes, History, Source or Rendered, Download. Blame and Heat are toggles that
 *  stay on from file to file; Show changes waits for the file's history, and shows its last change in place. */
function Controls(p: {
  repo: string;
  at: string;
  path: string;
  d?: Loaded | null;
  diff: boolean;
  md: boolean;
  rendered: boolean;
  flip: () => void;
  on: Helpers;
  toggle: (k: keyof Helpers) => void;
  /** Add probe, on a Go file when the Debugger is on: the selected line (0 for none) and the form's state. */
  probe: { line: number; open: boolean; flip: () => void; problem: string } | null;
}) {
  const { repo, at, path, d } = p;
  const h = useLoad(
    () => (d && !p.diff ? listHistory(repo, d.commit, path, "", 1) : Promise.resolve(null)),
    `${repo}\u0000${d?.commit ?? ""}\u0000${path}\u0000last\u0000${p.diff}`,
  );
  const last = h.data?.commits[0];
  const allowed = useAllowed(RPC.getBlame);
  // Why Blame and Heat are off here, or "" when they can be pressed.
  const off = !allowed
    ? "This gateway does not allow GetBlame"
    : p.diff
      ? "Blame shows on the file, not on its changes: press Hide changes"
      : p.md && p.rendered
        ? "Blame shows on the source: press Source"
        : d && d.text == null && !d.windowed
          ? "This file has no lines to blame"
          : "";
  const helper = (k: keyof Helpers, label: string, what: string) => (
    <button
      type="button"
      className={cn(BTN, "aria-pressed:bg-accent aria-pressed:text-foreground aria-pressed:border-foreground/25")}
      disabled={!!off}
      aria-pressed={!off && p.on[k]}
      title={off || (p.on[k] ? `Hide ${what}` : `Show ${what}`)}
      onClick={() => p.toggle(k)}
    >
      {label}
    </button>
  );
  const changes = p.diff ? (
    <a className={BTN} href={formatCode({ view: "blob", repo, ref: at, path })} aria-pressed title="Show the file as it is at this ref">
      Hide changes
    </a>
  ) : last ? (
    <a
      className={BTN}
      href={formatCode({ view: "blob", repo, ref: at, path, vs: `${last.commit}^` })}
      title={`What the last change to this file did: ${last.subject}`}
    >
      Show changes
    </a>
  ) : (
    <button type="button" className={BTN} disabled title={h.data ? "This file's history is not in the lake yet" : "Reading the history…"}>
      Show changes
    </button>
  );
  return (
    <>
      {helper("blame", "Blame", "who last changed each line")}
      {helper("heat", "Heat", "how recently each line changed")}
      {changes}
      <a className={BTN} href={formatCode({ view: "commits", repo, ref: at, path })} title="Every commit that changed this file">
        <History />
        History
      </a>
      {p.md ? (
        <button type="button" className={BTN} onClick={p.flip} aria-pressed={!p.rendered}>
          {p.rendered ? "Source" : "Rendered"}
        </button>
      ) : null}
      {p.probe ? (
        <button
          type="button"
          className={cn(BTN, "aria-pressed:bg-accent aria-pressed:text-foreground aria-pressed:border-foreground/25")}
          disabled={!p.probe.line || !!p.probe.problem}
          aria-pressed={p.probe.open}
          title={p.probe.problem || (p.probe.line ? `Capture line ${p.probe.line} in a running build, once a person approves it` : "Press a line number first")}
          onClick={p.probe.flip}
        >
          <Crosshair />
          Add probe
        </button>
      ) : null}
      {d?.file.rawUrl ? (
        <a className={BTN} href={rawHref(d.file.rawUrl)} download={d.file.entry?.name || undefined} title="Download the bytes from /raw" aria-label="Download">
          <Download />
        </a>
      ) : null}
    </>
  );
}

/**
 * The running builds of this repository, the one picked, and the lines of this file that build can probe
 * (GetProbeSites). `sites` is undefined until read, null when any line may be probed (the build sent no site
 * table, or the read failed: `siteError`), else the lines with a site. Read only on a Go file with the Debugger on.
 */
function useProbeBuild(repo: string, path: string, on: boolean) {
  const t = useLoad((s) => (on ? listTargets(s) : Promise.resolve(null)), `debug:targets:${on}`);
  // A build names its repository by the lake's id; the code address names it by name.
  const repos = useRepos();
  const id = repos.data?.find((r) => r.name === repo)?.id ?? repo;
  const builds = useMemo(() => (t.data ? buildsOf(t.data.targets).filter((b) => b.build.repository === id) : []), [t.data, id]);
  const [pick, setPick] = useState("");
  const keyOf = (b: (typeof builds)[number]) => `${b.service}\u0000${b.build.version}`;
  const row = builds.find((b) => keyOf(b) === pick) ?? builds[0];
  const at = row ? `${keyOf(row)}\u0000${path}` : "";
  const r = useLoad(
    (s) => (row ? probeSiteLines({ service: row.service, version: row.build.version }, path, s).then((lines) => ({ at, lines })) : Promise.resolve(null)),
    `debug:sites\u0000${at}`,
  );
  const mine = r.data?.at === at ? r.data : null;
  const sites = mine ? mine.lines : r.error && !r.loading ? null : undefined;
  return { t, builds, row, keyOf, setPick, sites, siteError: !mine && !!r.error && !r.loading };
}

/**
 * Ask for a probe on one line, as the Debugger canvas's Probe inspector: what it does (a snapshot or a
 * logpoint), where (the line and a running build of this repository), what a hit keeps, which names are
 * masked, and when it ends. Every limit shown is the gateway's or the Go SDK's (test/debug.test.ts reads
 * both). Nothing runs until a person approves it on the Debugger's Probes tab. In the inspector at xl;
 * above the file below it.
 */
function ProbeForm({ repo, commit, path, line, pb, close }: { repo: string; commit: string; path: string; line: number; pb: ReturnType<typeof useProbeBuild>; close: () => void }) {
  const wide = useMedia(WIDE);
  const { t, builds, row, keyOf, setPick } = pb;
  const [kind, setKind] = useState<ProbeKind>("snapshot");
  const [message, setMessage] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [made, setMade] = useState<Probe | null>(null);
  const ask = { service: row?.service ?? "", version: row?.build.version ?? "", file: path, line, kind, ...(kind === "logpoint" ? { message } : {}) };
  const problem = siteProblem(pb.sites, line) || probeProblem(ask);
  const send = () => {
    if (problem || busy) return;
    setBusy(true);
    setError("");
    createProbe(ask)
      .then(setMade, (err: unknown) => setError(err instanceof Error ? err.message : String(err)))
      .finally(() => setBusy(false));
  };
  const other = row && row.build.commit && row.build.commit !== commit ? row.build.commit : "";
  const link = "text-foreground underline underline-offset-2";
  let body: ReactNode;
  if (made) {
    body = (
      <p className="px-4 py-3.5 text-[13px]">
        Probe on line {made.line} sent for {made.service} {made.version}. It waits for a person to approve it.{" "}
        <a className={link} href={debuggerAt("probes", { service: made.service, probe: made.id })}>
          Open it in Probes
        </a>
      </p>
    );
  } else if (!t.data && t.loading) {
    body = <p className="text-muted-foreground px-4 py-3.5 text-[13px]">Reading the running builds…</p>;
  } else if (!t.data) {
    body = <ReadFailed title="Could not read the running builds" error={t.error ?? ""} retry={t.reload} className="m-4" />;
  } else if (!builds.length) {
    body = (
      <p className="text-muted-foreground px-4 py-3.5 text-[13px]">
        No running build of this repository has reported to this gateway. A build reports once it sends traces with its
        repository and commit.{" "}
        <a className={link} href={debuggerAt()}>
          Open the Debugger
        </a>
      </p>
    );
  } else {
    body = (
      <form
        className="flex flex-col"
        onSubmit={(e) => {
          e.preventDefault();
          send();
        }}
      >
        <Sec sentence title="What it does">
          <Seg
            label="What the probe does"
            value={kind}
            onChange={setKind}
            options={[
              ["snapshot", "Snapshot"],
              ["logpoint", "Logpoint"],
              ["record", "Record"],
            ]}
          />
          <p className="text-muted-foreground mt-2 text-[12.5px]">
            {kind === "snapshot"
              ? "Records the values the service passes at this line, each time it runs."
              : kind === "record"
                ? `When this line runs, follows that call: each probe site it runs, in this function or the ones it calls, is one step with its values, for up to ${RECORD_LIMITS.steps} steps or ${RECORD_LIMITS.seconds} s. Step through it afterwards.`
                : "Writes one log line each time this line runs, with {name} filled from the values the service passes."}
          </p>
          {kind === "logpoint" ? (
            <input
              className={cn(FIELD, "mt-2 h-8 w-full font-mono text-[12px]")}
              value={message}
              maxLength={PROBE_LIMITS.message}
              placeholder="total is {total} for {cart}"
              aria-label="Log message"
              onChange={(e) => setMessage(e.target.value)}
            />
          ) : null}
        </Sec>
        <Sec sentence title="Where">
          <p className="font-mono text-[12px] break-all">
            {path}:{line}
          </p>
          <label className="mt-2.5 flex flex-col gap-1 text-[12.5px]">
            <span className="text-muted-foreground">Running build</span>
            <select className={cn(FIELD, "h-8 w-full")} value={row ? keyOf(row) : ""} onChange={(e) => setPick(e.target.value)}>
              {builds.map((b) => (
                <option key={keyOf(b)} value={keyOf(b)}>
                  {b.service} {b.build.version}
                  {b.build.commit ? ` (${shortRef(b.build.commit)})` : ""}
                </option>
              ))}
            </select>
          </label>
          {other ? (
            <p className="text-warning mt-2 text-[12px]">
              This build runs commit {shortRef(other)}, not the one shown, so line {line} may hold other code.{" "}
              <a className="underline underline-offset-2" href={formatCode({ view: "blob", repo, ref: other, path, lines: { from: line, to: line } })}>
                See line {line} at {shortRef(other)}
              </a>
            </p>
          ) : row?.build.commit === commit ? (
            <p className="text-muted-foreground mt-2 text-[12px]">
              {row.build.modified
                ? `This build runs the commit shown with changes on top, so line ${line} may differ.`
                : `This build runs the commit shown, so the probe lands on line ${line} as you see it.`}
            </p>
          ) : null}
        </Sec>
        <Sec sentence title="Keep">
          <Facts
            sans
            rows={[
              ["Depth", `${PROBE_CAPTURE.depth} levels of nested values`],
              ["Size", `about ${PROBE_CAPTURE.bytes >> 10} KB a hit`],
              ["Strings", `up to ${PROBE_CAPTURE.string} bytes each`],
            ]}
          />
        </Sec>
        <Sec sentence title="Masked before it leaves the service">
          <ul className="flex flex-wrap gap-1" aria-label="Names that are masked">
            {PROBE_SECRETS.map((w) => (
              <li key={w} className="bg-muted text-muted-foreground rounded border px-1.5 py-px font-mono text-[11px]">
                {w}
              </li>
            ))}
          </ul>
          <p className="text-muted-foreground mt-2 text-[12px]">
            A value whose name holds one of these, in any case, is sent as [redacted]. The service names more with Redact in
            its probe config.
          </p>
        </Sec>
        <Sec sentence title="Ends after">
          <Facts
            sans
            rows={[
              kind === "record" ? ["Steps", `${RECORD_LIMITS.hits} over all its recordings`] : ["Hits", `${PROBE_LIMITS.hits}`],
              ["Time", `${PROBE_LIMITS.minutes} min after approval`],
              ["Approval", `waits up to ${PROBE_LIMITS.minutes} min`],
              ["Per build", `${PROBE_LIMITS.perBuild} probes at once`],
            ]}
          />
        </Sec>
        <div className="flex flex-col gap-2.5 px-4 py-3.5">
          {error ? (
            <div role="alert" className="text-destructive text-[12px]">
              {error}
            </div>
          ) : null}
          <div className="flex items-center justify-end gap-2">
            <button type="button" className={outlineButton} onClick={close}>
              Cancel
            </button>
            <button type="submit" className={primaryButton} disabled={!!problem || busy} title={problem || undefined}>
              {busy ? "Sending…" : "Ask for approval"}
            </button>
          </div>
          {pb.siteError ? <p className="text-muted-foreground text-right text-[12px]">The build's probe sites could not be read, so any line is asked for.</p> : null}
          {problem && problem !== "Pick a line." ? <p className="text-muted-foreground text-right text-[12px]">{problem}</p> : null}
          <p className="text-muted-foreground text-[12px]">
            Nothing runs until a person approves it in the browser. Asking, approving and removing are journaled. The service
            must mark this line with the Go probe SDK.
          </p>
        </div>
      </form>
    );
  }
  const head = <InspectorHead sentence title={`New probe · line ${line}`} onClose={close} />;
  return wide ? (
    <RightPanel open>
      <section aria-label={`Probe on line ${line}`}>
        {head}
        {body}
      </section>
    </RightPanel>
  ) : (
    <section aria-label={`Probe on line ${line}`} className="bg-card max-h-[60vh] shrink-0 overflow-auto border-b">
      {head}
      {body}
    </section>
  );
}

/** Where the file is (each folder a link), its lines, size and what it declares; who changed it most. */
function Meta({ repo, at, path, d }: { repo: string; at: string; path: string; d?: Loaded | null }) {
  const parts = path.split("/");
  const e = d?.file.entry;
  const lang = languageOf(path, e?.language);
  const pkg = useMemo(() => (d?.text != null && lang === "go" ? outlineOf(d.text.slice(0, 20000), "go").find((s) => s.kind === "pkg") : undefined), [d, lang]);
  const facts = [
    e?.lines !== undefined && !e.binary ? linesText(e.lines) : "",
    e?.size !== undefined ? bytesText(Number(e.size)) : "",
    pkg ? `package ${pkg.name}` : e?.language || "",
  ].filter(Boolean);
  const tree = (p: string) => formatCode({ view: "tree", repo, ref: at, path: p });
  const owners = d?.file.owners ?? [];
  // Where the pane is narrow (a phone, or the explorer and inspector open) the strip is two lines: the path, then the facts
  // and the people. The repository, the lines and the size stay whole; the path ends in an ellipsis and the people give
  // way: the first one only, its name cut with an ellipsis, and "+N" for the rest.
  return (
    <div className="bg-background flex h-9 shrink-0 items-center gap-4 border-b px-4 text-[12.5px] @max-2xl:h-auto @max-2xl:min-h-9 @max-2xl:flex-wrap @max-2xl:gap-x-3 @max-2xl:gap-y-0.5 @max-2xl:py-1.5">
      <nav aria-label="Path" className="flex min-w-0 items-center @max-2xl:basis-full">
        <a className="hit text-muted-foreground hover:text-foreground shrink-0" href={tree("")}>
          {repo.replace(/^github\.com\//, "")}
        </a>
        <span className="min-w-0 truncate">
          {parts.map((name, i) => (
            <Fragment key={i}>
              <span className="text-muted-foreground/50 mx-1.5">/</span>
              {i < parts.length - 1 ? (
                <a className="text-muted-foreground hover:text-foreground" href={tree(parts.slice(0, i + 1).join("/"))}>
                  {name}
                </a>
              ) : (
                <span className="font-mono font-semibold">{name}</span>
              )}
            </Fragment>
          ))}
        </span>
      </nav>
      {facts.length ? <span className="text-muted-foreground shrink-0">{facts.join(" · ")}</span> : null}
      {owners.length ? (
        <span className="ml-auto flex min-w-0 items-center gap-3 @max-2xl:flex-1 @max-2xl:justify-end">
          {/* Names only: an author's email is never shown on the site. */}
          {owners.slice(0, 2).map((o, i) => (
            <span key={i} className={cn("flex min-w-0 items-center gap-1.5", i > 0 && "@max-2xl:hidden")}>
              <span className="size-2 shrink-0 rounded-full" style={{ background: i ? "var(--tone-red)" : "var(--tone-teal)" }} />
              <span className="min-w-0 truncate">{o.name || "unknown"}</span>
              <span className="text-muted-foreground shrink-0">{Number(o.commits)} commits</span>
            </span>
          ))}
          {owners.length > 1 ? <span className="text-muted-foreground shrink-0 @2xl:hidden" title={`${owners.length - 1} more`}>+{owners.length - 1}</span> : null}
        </span>
      ) : null}
    </div>
  );
}

/** Why there is no text to draw, or the text: rendered Markdown, or the lines. */
function Body(p: { repo: string; at: string; path: string; d: Loaded; lines?: Lines; rendered: boolean; on: Helpers; probe?: (line: number) => void; sites?: Set<number> | null }) {
  const { repo, at, path, d, lines, rendered, on } = p;
  const e = d.file.entry;
  if (e?.kind === "gitlink") return <Note>A submodule at commit {e.oid}. Its files are not in this repository.</Note>;
  if (d.text == null && !d.windowed)
    return (
      <Note>
        {e?.binary ? "A binary file" : "A file that is not text"}
        {e?.size !== undefined ? `, ${bytesText(Number(e.size))}` : ""}.{" "}
        {d.file.rawUrl ? (
          <a className="underline underline-offset-2" href={rawHref(d.file.rawUrl)} download={e?.name || undefined}>
            Download it
          </a>
        ) : null}
      </Note>
    );
  if (rendered && d.text != null)
    return (
      <div className="mx-auto max-w-[860px] px-8 py-6">
        <Markdown text={d.text} at={{ repo, ref: at, path }} line={lines?.from} />
      </div>
    );
  return (
    <>
      {e?.kind === "symlink" && e.symlinkTarget ? (
        <p className="text-muted-foreground flex items-center gap-1.5 border-b px-4 py-2 text-[12.5px]">
          <Link2 className="size-3.5" />A symbolic link to <span className="font-mono">{e.symlinkTarget}</span>
        </p>
      ) : null}
      <Code
        key={d.commit}
        repo={repo}
        at={at}
        commit={d.commit}
        path={path}
        blob={e?.oid}
        lake={e?.language}
        text={d.text}
        total={Number(e?.lines ?? 0)}
        lines={lines}
        on={on}
        probe={p.probe}
        sites={p.sites}
      />
    </>
  );
}

/** A file of up to FLAT lines draws every row, so the browser's find sees all of it; a longer one draws the rows
 *  near the screen, with spacers of a row's height (rowPx) a line for the rest. */
const FLAT = 3000;
/** A chunk of a whole text is coloured with this many lines before it, so a comment or string opened just above
 *  it still reads as one. */
const LEAD = 200;
/** Coloured chunks kept per file. */
const CHUNKS = 12;

/** The nearest box above `el` that scrolls. */
function scrollerOf(el: HTMLElement | null): HTMLElement | null {
  for (let e = el?.parentElement; e; e = e.parentElement) if (/(auto|scroll)/.test(getComputedStyle(e).overflowY)) return e;
  return null;
}

/** The lines with their numbers. A number is a link to its `#L`; shift extends the selection. `text` is the whole
 *  file, or null for one too large to read whole, whose windows of WINDOW lines are read as they come near the
 *  screen. Lines are coloured a chunk of WINDOW at a time, only where they are drawn, so opening a generated
 *  file of 100,000 lines colours a few thousand. */
function Code(p: {
  repo: string;
  at: string;
  commit: string;
  path: string;
  blob?: string;
  lake?: string;
  text: string | null;
  total: number;
  lines?: Lines;
  on: Helpers;
  probe?: (line: number) => void;
  /** The lines with a probe site in the running build; null or undefined when any line may be probed. */
  sites?: Set<number> | null;
}) {
  const { repo, at, path, text, lines, on } = p;
  // The reader's code settings (Settings › Appearance): a row's height is the <pre>'s line height, which every row keeps
  // (the Blame gutter and the notes too). Wrapping needs rows of one height for the spacers, so only a file drawn whole wraps.
  const cp = useCodePrefs();
  const ROW = rowPx(cp);
  // A name in the code opens its card on hover (or a click), from explain_symbol. It reads the whole text, so a
  // windowed file has none.
  const nc = useNameCard({ repo, at, commit: p.commit, path, blob: text == null ? undefined : p.blob, text: text ?? "" });
  const want = on.blame || on.heat;
  const b = useLoad(
    () => (want ? getBlame(repo, p.commit, path) : Promise.resolve(null)),
    `${repo}\u0000${p.commit}\u0000${path}\u0000blame\u0000${want}`,
  );
  const blamed = useMemo(() => (b.data ? blameLines(b.data) : []), [b.data]);
  const gutter = on.blame && !!b.data;
  const all = useMemo(() => (text == null ? null : textLines(text)), [text]);
  const [, landed] = useState(0);
  const ws = useMemo(
    () =>
      text != null
        ? null
        : new Windows(
            (s, e) => getFileLines(repo, p.commit, path, s, e),
            () => landed((n) => n + 1),
            p.total,
          ),
    [repo, p.commit, path, text == null],
  );
  const total = all ? all.length : ws!.total;
  const lang = fileLang(path, p.lake);
  const ready = useLanguage(lang);
  // The coloured chunks, by first line, the last CHUNKS used.
  const chunks = useMemo(() => new Map<number, Piece[][]>(), [all, ws, lang, ready]);
  const chunk = (s: number): Piece[][] | undefined => {
    const c = chunks.get(s);
    if (c) return chunks.delete(s), chunks.set(s, c), c;
    let out: Piece[][];
    if (all) {
      const from = Math.max(1, s - LEAD);
      out = codeLines(all.slice(from - 1, s + WINDOW - 1).join("\n"), lang).slice(s - from);
    } else {
      const w = ws!.get(s);
      if (!w) return undefined;
      out = codeLines(w.lines.join("\n"), lang);
    }
    chunks.set(s, out);
    while (chunks.size > CHUNKS) chunks.delete(chunks.keys().next().value!);
    return out;
  };
  const box = useRef<HTMLDivElement>(null);
  const pre = useRef<HTMLPreElement>(null);
  // Select lines and a toolbar under them offers their blame, why, history, callers and a pinned link.
  const sb = useSelectionBar({ repo, at, commit: p.commit, path, blob: p.blob, lines, box, probe: p.probe, probeProblem: (n) => siteProblem(p.sites, n) });
  // The rows drawn of a long file: the screen's and BAND more each side, moved by the scroll.
  const flat = total <= FLAT;
  const wrap = cp.wrap && flat;
  const [band, setBand] = useState(() => bandOf(lines?.from ?? 1, (lines?.from ?? 1) + 60, Infinity));
  useEffect(() => {
    if (flat) return;
    const sc = scrollerOf(box.current);
    if (!sc) return;
    let raf = 0;
    const measure = () => {
      raf = 0;
      if (!pre.current) return;
      const top = pre.current.getBoundingClientRect().top - sc.getBoundingClientRect().top + sc.scrollTop;
      const first = Math.floor((sc.scrollTop - top) / ROW) + 1;
      const n = bandOf(first, first + Math.ceil(sc.clientHeight / ROW), Infinity);
      setBand((o) => (o.from === n.from && o.to === n.to ? o : n));
    };
    const moved = () => (raf ||= requestAnimationFrame(measure));
    sc.addEventListener("scroll", moved, { passive: true });
    addEventListener("resize", moved);
    measure();
    return () => {
      cancelAnimationFrame(raf);
      sc.removeEventListener("scroll", moved);
      removeEventListener("resize", moved);
    };
  }, [flat, ROW]);
  const runs = flat
    ? rowRuns([[1, total]], total)
    : rowRuns([[band.from, band.to], ...(lines ? ([[lines.from, lines.from], [lines.to, lines.to]] as [number, number][]) : [])], total);
  // A windowed file asks for the windows of the rows it draws; "Try again" asks again after a failed read.
  const [tries, retry] = useState(0);
  const key = runs.map((r) => r.join("-")).join(",");
  useEffect(() => {
    if (ws) ws.want(total ? runs.flatMap(([a, z]) => windowsIn(a, z, total)) : [1]);
  }, [ws, key, total, tries]);
  // A selection that came with the address (not from a click here) scrolls into view; its first row is always
  // drawn, at its place under the spacers.
  const clicked = useRef(false);
  useEffect(() => {
    if (!lines || !total) return;
    if (clicked.current) {
      clicked.current = false;
      return;
    }
    box.current?.querySelector(`[data-line="${lines.from}"]`)?.scrollIntoView({ block: "center" });
  }, [lines?.from, lines?.to, total > 0]);
  const pick = (n: number) => (ev: MouseEvent<HTMLAnchorElement>) => {
    if (ev.metaKey || ev.ctrlKey || ev.altKey) return;
    ev.preventDefault();
    clicked.current = true;
    location.hash = formatCode({ view: "blob", repo, ref: at, path, lines: pickLines(lines, n, ev.shiftKey) });
  };
  const width = `${String(total).length + 1}ch`;
  const row = (n: number) => {
    const sel = !!lines && n >= lines.from && n <= lines.to;
    const bl = blamed[n - 1];
    const s = windowOf(n);
    const line = chunk(s)?.[n - s];
    const long = !!ws?.long(n);
    const site = !!p.sites?.has(n);
    return (
      <div key={n} data-line={n} data-probeable={site ? "" : undefined} id={`L${n}`} className={cn("flex", sel ? "bg-accent" : "bg-background")}>
        {gutter ? <Gutter repo={repo} path={path} l={bl} /> : null}
        {cp.numbers ? (
        <a
          href={formatCode({ view: "blob", repo, ref: at, path, lines: { from: n, to: n } })}
          onClick={pick(n)}
          aria-label={`Line ${n}`}
          title={site ? "The running build can probe this line" : undefined}
          className={cn(
            "sticky shrink-0 bg-inherit pr-4 pl-4 text-right select-none hover:text-foreground",
            gutter ? "" : "left-0",
            sel ? "text-foreground" : "text-muted-foreground/55",
          )}
          style={{ minWidth: `calc(${width} + 2rem)`, left: gutter ? BLAME_W : undefined }}
        >
          {on.heat && bl ? <span aria-hidden className="absolute inset-y-0 left-0 w-[3px]" style={{ background: heatTone(bl.heat) }} /> : null}
          {site ? <span aria-hidden className="bg-primary absolute top-1/2 right-1.5 size-1 -translate-y-1/2 rounded-full" /> : null}
          {n}
        </a>
        ) : (
          <span aria-hidden className={cn("sticky shrink-0 bg-inherit pl-4", gutter ? "" : "left-0")} style={{ left: gutter ? BLAME_W : undefined }} />
        )}
        {long ? (
          <span data-code className="text-muted-foreground pr-6 font-sans text-[12.5px] whitespace-pre italic">
            This line is longer than 256 KiB. Download the file to read it.
          </span>
        ) : (
          <span data-code className={cn("pr-6", wrap ? "min-w-0 flex-1 whitespace-pre-wrap [overflow-wrap:anywhere]" : "whitespace-pre")}>
            {line ? <Pieces line={line} /> : null}
            {line?.length ? null : " "}
          </span>
        )}
      </div>
    );
  };
  const gap = (from: number, to: number) => (to >= from ? <div key={`gap${from}`} aria-hidden style={{ height: (to - from + 1) * ROW }} /> : null);
  const drawn: ReactNode[] = [];
  let next = 1;
  for (const [a, z] of runs) {
    drawn.push(gap(next, a - 1));
    for (let n = a; n <= z; n++) drawn.push(row(n));
    next = z + 1;
  }
  drawn.push(gap(next, total));
  return (
    <div ref={box} className="relative py-2.5">
      {want && (b.loading || b.error) && !b.data ? (
        <p role="status" className="text-muted-foreground border-b px-4 pb-2 text-[12.5px]">
          {b.error ? (unserved(b.error) ? "This gateway does not serve GetBlame." : `Blame failed: ${b.error}`) : "Reading the blame…"}
        </p>
      ) : null}
      {ws?.error ? (
        <p role="status" className="text-muted-foreground flex items-center gap-3 border-b px-4 pb-2 text-[12.5px]">
          Reading lines failed: {ws.error}
          <button type="button" className={BTN} onClick={() => retry((n) => n + 1)}>
            Try again
          </button>
        </p>
      ) : null}
      <pre
        ref={pre}
        className={cn("font-mono [--blame-w:4.75rem] sm:[--blame-w:16rem]", wrap ? "w-full" : "min-w-max")}
        style={codeBoxStyle(cp)}
        {...nc.on}
      >
        {drawn}
      </pre>
      {nc.card}
      {sb.bar}
    </div>
  );
}

/** The Blame gutter's width, set on the <pre>: 16rem from the sm breakpoint, and on a phone only the short id
 *  (the rest is in the title) so the code keeps the screen. The line numbers stick to its right edge. */
const BLAME_W = "var(--blame-w)";

/** One line's Blame cell. A hunk's first line names its commit (short id, author, when) under a hairline, its
 *  second line gives the subject, and the rest stay blank so the hunks read as blocks. Names only: an author's
 *  email is never shown. The id links to the commit; the title has the whole story. */
function Gutter({ repo, path, l }: { repo: string; path: string; l?: BlameLine }) {
  const base = "sticky left-0 z-[1] flex shrink-0 items-center gap-2 overflow-hidden bg-inherit pr-2 pl-3 font-sans text-[11.5px] select-none sm:pr-3 sm:pl-4";
  const style = { width: BLAME_W, boxShadow: `inset -1px 0 0 var(--border)${l?.first ? ", inset 0 1px 0 var(--border)" : ""}` };
  if (!l) return <span aria-hidden className={base} style={style} />;
  const c = l.c;
  const at = blameTime(c);
  const title = [
    `${c.commit.slice(0, 12)}  ${c.author || "unknown"}${at ? `, ${whenText(at)}` : ""}`,
    c.subject,
    l.path && l.path !== path ? `Line ${l.from} of ${l.path} in that commit` : "",
    c.boundary ? "A root commit: git gives it every line it found no older change for." : "",
  ]
    .filter(Boolean)
    .join("\n");
  if (l.first)
    return (
      <a href={formatCode({ view: "commit", repo, id: c.commit })} className={cn(base, "text-muted-foreground hover:text-foreground")} style={style} title={title}>
        <span className="font-mono text-[11px]">{c.commit.slice(0, 7)}</span>
        <span className="text-foreground/85 hidden min-w-0 truncate sm:inline">{c.author || "unknown"}</span>
        {at ? <span className="ml-auto hidden shrink-0 tabular-nums sm:inline">{whenText(at)}</span> : null}
      </a>
    );
  return (
    <span className={cn(base, "text-muted-foreground/80")} style={style} title={l.second ? title : undefined}>
      {l.second ? <span className="hidden min-w-0 truncate sm:inline">{c.subject}</span> : null}
    </span>
  );
}

/** A row's tint: green for an added line, red for a removed one, layered over the row's own background so
 *  the sticky line numbers stay opaque. */
export const tint = (kind: Row["kind"] | undefined) => {
  if (kind !== "add" && kind !== "del") return undefined;
  const c = `color-mix(in oklab, var(${kind === "add" ? "--tone-green" : "--tone-red"}) 16%, transparent)`;
  return `linear-gradient(${c}, ${c})`;
};
export const MARK = { same: " ", add: "+", del: "−" } as const;
export const TONE = { same: undefined, add: "var(--tone-green)", del: "var(--tone-red)" } as const;

/** Why a side has no text to compare (a submodule, a binary file, one too large to read); null when it is
 *  text or not there. */
const notText = (l: Loaded | null) =>
  !l || l.text != null ? null : l.file.entry?.kind === "gitlink" ? "submodule" : l.file.entry?.binary ? "binary" : "large";

/** The file's changes from `s.before` to `s.after`: a header that says which commits and how much changed,
 *  then the lines (one column, or side by side on a wide screen) with unchanged runs folded, or for a file
 *  that is not text the two sides as cards. */
function DiffView(p: { repo: string; at: string; path: string; vs: string; s: Sides; lines?: Lines; busy: boolean }) {
  const { repo, at, path, vs, s, lines } = p;
  const { a, b, diff, count } = useLineDiff(s);
  const wide = useMedia(WIDE);
  const [split, setSplit] = useState(false);
  const [cur, setCur] = useState(() => (lines ? 0 : count ? 1 : 0));
  const [full, setFull] = useState(false);
  const box = useRef<HTMLDivElement>(null);
  // A change picked here (or the first one as the view opens) scrolls into view; with none, the top.
  useEffect(() => {
    const el = box.current;
    if (!el || lines) return;
    const row = cur ? el.querySelector(`[data-change="${cur}"]`) : null;
    if (row) row.scrollIntoView({ block: "center" });
    else if (cur && !full) setFull(true);
    else if (!cur && el.parentElement) el.parentElement.scrollTop = 0;
  }, [cur, full]);
  const step = (by: number) => setCur((c) => (c + by < 1 ? count : c + by > count ? 1 : c + by));
  const both = s.before && s.after;
  const status = !s.before && !s.after ? null : !s.before ? "New file" : !s.after ? "Deleted" : null;
  return (
    <div ref={box} className="min-w-0">
      <div className="bg-card sticky top-0 left-0 z-10 flex flex-wrap items-center gap-x-3 gap-y-1.5 border-b px-4 py-2 text-[12.5px]">
        <DiffTitle repo={repo} s={s} />
        {status ? (
          <span className="rounded border px-1.5 py-px text-[11.5px] font-medium" style={{ color: TONE[s.before ? "del" : "add"] }}>
            {status}
          </span>
        ) : null}
        {p.busy ? <span className="text-muted-foreground">Reading…</span> : null}
        <span className="ml-auto flex flex-wrap items-center gap-2">
          {diff ? (
            <>
              <span className="font-mono tabular-nums" aria-label={`${diff.added} lines added, ${diff.removed} removed`}>
                <span style={{ color: TONE.add }}>+{diff.added.toLocaleString("en")}</span>{" "}
                <span style={{ color: TONE.del }}>−{diff.removed.toLocaleString("en")}</span>
              </span>
              {count ? (
                <>
                  <span className="text-muted-foreground tabular-nums" aria-live="polite">
                    {cur ? `${cur} of ${count}` : `${count} ${count === 1 ? "change" : "changes"}`}
                  </span>
                  <button type="button" className={cn(BTN, "px-1.5")} onClick={() => step(-1)} aria-label="Previous change" title="Previous change">
                    <ChevronUp />
                  </button>
                  <button type="button" className={cn(BTN, "px-1.5")} onClick={() => step(1)} aria-label="Next change" title="Next change">
                    <ChevronDown />
                  </button>
                </>
              ) : null}
              {wide && both && count ? (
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
            </>
          ) : null}
        </span>
      </div>
      <DiffBody
        repo={repo}
        at={at}
        path={path}
        vs={vs}
        s={s}
        d={{ a, b, diff, count }}
        lines={lines}
        split={wide && split && !!both}
        full={full}
        showAll={() => setFull(true)}
      />
    </div>
  );
}

/** Two sides' lines and their diff; `diff` is null when a side is not text (then SideCards shows them). */
export type LineDiff = { a: string[]; b: string[]; diff: Diff | null; count: number };
export function useLineDiff(s: { before: Loaded | null; after: Loaded | null }): LineDiff {
  const textual = !!(s.before || s.after) && !notText(s.before) && !notText(s.after);
  const a = useMemo(() => textLines(s.before?.text ?? ""), [s.before]);
  const b = useMemo(() => textLines(s.after?.text ?? ""), [s.after]);
  const diff = useMemo(() => (textual ? diffLines(a, b) : null), [a, b, textual]);
  const { count } = useMemo(() => changesOf(diff?.rows ?? []), [diff]);
  return { a, b, diff, count };
}

/** What a file's changes show under their header: a note when there is nothing to compare, the two sides as
 *  cards when one is not text, else the lines. The file page and the commit page share it. */
export function DiffBody(p: {
  repo: string;
  at: string;
  path: string;
  vs: string;
  s: { before: Loaded | null; after: Loaded | null };
  d: LineDiff;
  lines?: Lines;
  split: boolean;
  full: boolean;
  showAll: () => void;
  notes?: Notes;
}) {
  const { s, d } = p;
  if (!s.before && !s.after) return <Note>This file is not at either commit.</Note>;
  if (!d.diff) return <SideCards s={s} />;
  if (!d.count)
    return (
      <Note>
        {s.before?.text === s.after?.text ? "No change to this file between these commits." : "Only the line endings or the final newline changed."}
      </Note>
    );
  return (
    <>
      {d.diff.rough ? (
        <p className="text-muted-foreground border-b px-4 py-2 text-[12.5px]">
          Too many changes to line up one by one: the old text is shown removed and the new text added.
        </p>
      ) : null}
      <DiffRows
        repo={p.repo}
        at={p.at}
        path={p.path}
        lake={s.after?.file.entry?.language ?? s.before?.file.entry?.language}
        vs={p.vs}
        diff={d.diff}
        a={d.a}
        b={d.b}
        lines={p.lines}
        split={p.split}
        full={p.full}
        showAll={p.showAll}
        notes={p.notes}
      />
    </>
  );
}

/** What to show under a line of a diff (a review's comments): by old line number (`a`) and new (`b`). */
export type Notes = { a: Map<number, ReactNode>; b: Map<number, ReactNode> };

/** Which commits the changes are between: the one commit when they are exactly its change (its subject,
 *  author's name and when; never an email), otherwise from the base to the head. */
function DiffTitle({ repo, s }: { repo: string; s: Sides }) {
  const c = (id: string) => (
    <a className="font-mono font-medium underline-offset-2 hover:underline" href={formatCode({ view: "commit", repo, id })} title="Open the commit">
      {shortRef(id).slice(0, 10)}
    </a>
  );
  if (s.one && s.last) {
    const t = s.last.authorTime ? timestampMs(s.last.authorTime) : null;
    return (
      <span className="flex min-w-0 items-center gap-2">
        <span className="shrink-0">Changes in {c(s.last.commit)}</span>
        <span className="truncate font-medium" title={s.last.subject}>
          {s.last.subject}
        </span>
        <span className="text-muted-foreground shrink-0">
          {[s.last.author, t ? whenText(t) : ""].filter(Boolean).join(" · ")}
        </span>
      </span>
    );
  }
  return (
    <span className="flex min-w-0 flex-wrap items-center gap-x-1.5">
      Changes from {s.base ? c(s.base) : <span className="text-muted-foreground">the first commit</span>}
      {s.baseTime ? <span className="text-muted-foreground">({whenText(s.baseTime)})</span> : null} to {c(s.head)}
      {s.last?.authorTime ? <span className="text-muted-foreground">({whenText(timestampMs(s.last.authorTime))})</span> : null}
    </span>
  );
}

/** The diff's rows with unchanged runs folded. A number on the new side is a link to its line, keeping the
 *  changes shown; a fold that holds the selected line starts open. */
function DiffRows(p: {
  repo: string;
  at: string;
  path: string;
  lake?: string;
  vs: string;
  diff: Diff;
  a: string[];
  b: string[];
  lines?: Lines;
  split: boolean;
  full: boolean;
  showAll: () => void;
  notes?: Notes;
}) {
  const { repo, at, path, vs, diff, a, b, lines, notes } = p;
  const parts = useMemo(() => foldRows(diff.rows), [diff]);
  const first = useMemo(() => {
    const m = new Map<Row, number>();
    const { at: ch } = changesOf(diff.rows);
    diff.rows.forEach((r, i) => ch[i] && (i === 0 || ch[i - 1] !== ch[i]) && m.set(r, ch[i]));
    return m;
  }, [diff]);
  const size = Math.max(a.length, b.length);
  const cp = useCodePrefs();
  const lang = fileLang(path, p.lake);
  const ready = useLanguage(lang);
  const pa = useMemo(() => codeLines(a.join("\n"), lang), [a, lang, ready]);
  const pb = useMemo(() => codeLines(b.join("\n"), lang), [b, lang, ready]);
  const [open, setOpen] = useState<ReadonlySet<number>>(new Set());
  const box = useRef<HTMLDivElement>(null);
  const clicked = useRef(false);
  useEffect(() => {
    if (!lines) return;
    if (clicked.current) {
      clicked.current = false;
      return;
    }
    box.current?.querySelector(`[data-new="${lines.from}"]`)?.scrollIntoView({ block: "center" });
  }, [lines?.from, lines?.to]);
  const href = (n: number) => formatCode({ view: "blob", repo, ref: at, path, lines: { from: n, to: n }, vs });
  const pick = (n: number) => (ev: MouseEvent<HTMLAnchorElement>) => {
    if (ev.metaKey || ev.ctrlKey || ev.altKey) return;
    ev.preventDefault();
    clicked.current = true;
    location.hash = formatCode({ view: "blob", repo, ref: at, path, lines: pickLines(lines, n, ev.shiftKey), vs });
  };
  const selected = (r: Row | null) => !!lines && r?.b != null && r.b >= lines.from && r.b <= lines.to;
  const w = `calc(${String(size).length}ch + 1.25rem)`;
  /** The notes under a row: an old line's when the row has one (not an added line), then the new line's. */
  const noteOf = (r: Row | null, side?: "a" | "b") => {
    if (!notes || !r) return [];
    const out: ReactNode[] = [];
    if (side !== "b" && r.kind !== "add" && r.a != null && notes.a.has(r.a)) out.push(notes.a.get(r.a));
    if (side !== "a" && r.kind !== "del" && r.b != null && notes.b.has(r.b)) out.push(notes.b.get(r.b));
    return out;
  };
  // A note is read in the page's own type, kept in view as the lines scroll sideways: as wide as the
  // visible box (the outer div below is the size container), never the width of the longest line.
  const noteBox = (key: string, n: ReactNode[]) =>
    n.length ? (
      <div key={key} className="bg-background sticky left-0 border-y px-3 py-2 font-sans whitespace-normal" style={{ width: "min(100cqw, 52rem)" }}>
        {n}
      </div>
    ) : null;

  /** One side's number cell: the old number plain, the new one a link to its line. */
  const num = (r: Row | null, side: "a" | "b") => {
    const n = r?.[side] ?? null;
    const cls = "shrink-0 pr-2 pl-3 text-right select-none";
    if (side === "b" && n != null)
      return (
        <a href={href(n)} onClick={pick(n)} aria-label={`Line ${n}`} className={cn(cls, "hover:text-foreground")} style={{ minWidth: w }}>
          {n}
        </a>
      );
    return (
      <span className={cls} style={{ minWidth: w }}>
        {n ?? ""}
      </span>
    );
  };
  const text = (r: Row | null, side: "a" | "b", wrap: boolean) => {
    const n = r?.[side] ?? null;
    const line: Piece[] = n == null ? [] : ((side === "a" ? pa : pb)[n - 1] ?? []);
    return (
      <span className={cn("pr-6", wrap ? "min-w-0 flex-1 whitespace-pre-wrap [overflow-wrap:anywhere]" : "whitespace-pre")}>
        <Pieces line={line} />
        {line.length ? null : " "}
      </span>
    );
  };
  const mark = (r: Row | null) => (
    <span className="w-4 shrink-0 text-center select-none" style={{ color: r ? TONE[r.kind] : undefined }} aria-hidden>
      {r ? MARK[r.kind] : ""}
    </span>
  );

  let budget = p.full ? Infinity : CUT_LINES;
  let shown = 0;
  const out: ReactNode[] = [];
  parts.forEach((part: Part, pi) => {
    if (budget <= 0) return;
    const isOpen = part.kind === "rows" || open.has(pi) || part.rows.some((r) => selected(r) || noteOf(r).length > 0);
    if (!isOpen) {
      out.push(
        <button
          key={`g${pi}`}
          type="button"
          onClick={() => setOpen((o) => new Set(o).add(pi))}
          className="bg-muted/50 text-muted-foreground hover:text-foreground sticky left-0 flex w-full items-center gap-2 border-y px-4 py-1 font-sans text-[12px]"
        >
          <ChevronDown className="size-3.5" />
          Show {part.rows.length.toLocaleString("en")} unchanged {part.rows.length === 1 ? "line" : "lines"}
        </button>,
      );
      return;
    }
    const rows = part.rows.slice(0, budget);
    budget -= rows.length;
    shown += rows.length;
    if (!p.split) {
      for (const r of rows) {
        const on = selected(r);
        out.push(
          <div
            key={`${r.a}:${r.b}`}
            data-new={r.b ?? undefined}
            data-change={first.get(r)}
            className={cn("flex", on ? "bg-accent" : "bg-background")}
            style={{ backgroundImage: tint(r.kind) }}
          >
            <span
              className={cn("sticky left-0 flex shrink-0 bg-inherit", on ? "text-foreground" : "text-muted-foreground/60")}
              style={{ backgroundImage: tint(r.kind) }}
            >
              {num(r, "a")}
              {num(r, "b")}
              {mark(r)}
            </span>
            {text(r, r.kind === "del" ? "a" : "b", cp.wrap)}
          </div>,
        );
        const n = noteOf(r);
        if (n.length) out.push(noteBox(`n${r.a}:${r.b}`, n));
      }
      return;
    }
    for (const { left, right } of pairRows(rows)) {
      const on = selected(right);
      out.push(
        <div key={`${left?.a}:${right?.b}`} data-new={right?.b ?? undefined} data-change={first.get(left ?? right!) ?? (right ? first.get(right) : undefined)} className="grid grid-cols-2">
          {([left, right] as const).map((r, i) => (
            <div
              key={i}
              className={cn("flex min-w-0", i ? "border-l" : "", i && on ? "bg-accent" : "bg-background", !r && "bg-muted/40")}
              style={{ backgroundImage: r && r.kind !== "same" ? tint(r.kind) : undefined }}
            >
              <span className={cn("flex shrink-0", i && on ? "text-foreground" : "text-muted-foreground/60")}>
                {r ? num(r, i ? "b" : "a") : <span style={{ minWidth: w }} />}
                {mark(r && r.kind !== "same" ? r : null)}
              </span>
              {r ? text(r, i ? "b" : "a", true) : null}
            </div>
          ))}
        </div>,
      );
      const n = [...noteOf(left, "a"), ...noteOf(right, "b")];
      if (n.length) out.push(noteBox(`n${left?.a}:${right?.b}`, n));
    }
  });
  const total = parts.reduce(
    (n, part, pi) => n + (part.kind === "rows" || open.has(pi) || part.rows.some((r) => selected(r) || noteOf(r).length > 0) ? part.rows.length : 0),
    0,
  );
  return (
    <div ref={box} className="@container py-1.5">
      <pre className={cn("font-mono", p.split || cp.wrap ? "w-full" : "min-w-max")} style={codeBoxStyle(cp)}>
        {out}
      </pre>
      {shown < total ? (
        <div className="flex items-center justify-between gap-3 border-t px-4 pt-2.5 text-[12.5px]">
          <span className="text-muted-foreground">
            Showing {shown.toLocaleString("en")} of {total.toLocaleString("en")} lines.
          </span>
          <button type="button" className={BTN} onClick={p.showAll}>
            Show all
          </button>
        </div>
      ) : null}
    </div>
  );
}

const IMAGE = /\.(png|jpe?g|gif|webp|avif|bmp|ico|svg)$/i;

/** A file that is not text on one side or both: what it was and what it is, each with its size, a preview
 *  for an image, and a download link. */
function SideCards({ s }: { s: { before: Loaded | null; after: Loaded | null } }) {
  const { before, after } = s;
  const same = !!before && !!after && before.file.entry?.oid === after.file.entry?.oid && !!after.file.entry?.oid;
  const sizeOf = (l: Loaded | null) => (l?.file.entry?.size !== undefined ? Number(l.file.entry.size) : null);
  const delta = sizeOf(before) != null && sizeOf(after) != null ? sizeOf(after)! - sizeOf(before)! : null;
  const card = (label: string, l: Loaded | null) => {
    const e = l?.file.entry;
    const why = notText(l);
    const what = !l
      ? "Not in this commit"
      : why === "submodule"
        ? `A submodule at commit ${shortRef(e?.oid ?? "").slice(0, 10)}`
        : why === "binary"
          ? "A binary file"
          : why === "large"
            ? "A text file too large to compare here"
            : `Text, ${linesText(BigInt(textLines(l.text ?? "").length))}`;
    const size = sizeOf(l);
    return (
      <section className="bg-card flex min-w-0 flex-1 flex-col gap-2 rounded-lg border p-4" aria-label={label}>
        <h3 className="text-muted-foreground text-[11.5px] font-semibold tracking-wide uppercase">{label}</h3>
        <p className="text-[13px]">
          {what}
          {l && why !== "submodule" && size != null ? <span className="text-muted-foreground">, {bytesText(size)}</span> : null}
        </p>
        {l?.file.rawUrl && IMAGE.test(l.file.entry?.name ?? "") ? (
          <img
            src={rawHref(l.file.rawUrl)}
            alt={`${label}: ${l.file.entry?.name ?? ""}`}
            className="max-h-[320px] max-w-full self-start rounded border bg-[repeating-conic-gradient(var(--color-muted)_0_25%,transparent_0_50%)] bg-[length:16px_16px] object-contain"
          />
        ) : null}
        {l?.file.rawUrl ? (
          <a className={cn(BTN, "self-start")} href={rawHref(l.file.rawUrl)} download={l.file.entry?.name || undefined}>
            <Download />
            Download
          </a>
        ) : null}
      </section>
    );
  };
  return (
    <div className="flex flex-col gap-3 p-4">
      <p className="text-[13px]">
        {same
          ? "No change to this file between these commits."
          : delta != null && delta !== 0
            ? `The file changed and its size went ${delta > 0 ? "up" : "down"} by ${bytesText(Math.abs(delta))}.`
            : before && after
              ? "The file changed; its size stayed the same."
              : after
                ? "The file was added."
                : "The file was deleted."}
      </p>
      <div className="flex flex-col gap-3 sm:flex-row">
        {card("Before", before)}
        {card("After", after)}
      </div>
    </div>
  );
}
