// The code view's selection toolbar (study 0025, step 3): select lines (with the mouse, or by their numbers) and
// a bar under them offers Blame (who wrote these lines), Why (the newest of those commits, its message and its
// pull request), History (symbol_history of the definition that encloses them), Callers & tests (its name card)
// and Copy link (the lines' address pinned to the commit), and on a Go file's single line Add probe (the
// Debugger's probe form). The logic without React is `../selection-bar.ts`.
// Names only, never an email.
// Written for ahto on 2026-11-29.
import { Check, Crosshair, Link2 } from "lucide-react";
import { useEffect, useMemo, useState, type MouseEvent, type RefObject } from "react";
import { RPC, unserved, useLoad } from "../api.ts";
import { blameLines, blameRange, blameTime } from "../blame.ts";
import { formatCode, type Lines } from "../code-route.ts";
import { parseCommitMessage } from "../commit-message.ts";
import { dayText } from "../format.ts";
import { loadCard, type Target } from "../name-card.ts";
import { useAllowed } from "../notifications.tsx";
import { EYEBROW, HOVER_PANEL, useHoverPanel } from "../parts.tsx";
import { reviewName } from "../review.ts";
import { enclosing, loadHistory, loadSpans, pinnedLink, selectedLines, changeText, type Span } from "../selection-bar.ts";
import { getBlame, getCommit, getReview } from "../source.ts";
import { LINK, NameCard } from "./name-card.tsx";

const MUTED = "text-muted-foreground text-[12px]";

/** Who last changed the selected lines, newest first: one row per commit, with how many of the lines it wrote.
 *  Names only, never an email. */
export function LineBlame({ repo, commit, path, lines }: { repo: string; commit: string; path: string; lines: Lines }) {
  const allowed = useAllowed(RPC.getBlame);
  const b = useLoad(
    () => (allowed ? getBlame(repo, commit, path) : Promise.resolve(null)),
    `${repo}\u0000${commit}\u0000${path}\u0000blame\u0000${allowed}`,
  );
  const who = useMemo(() => (b.data ? blameRange(blameLines(b.data), lines.from, lines.to) : []), [b.data, lines.from, lines.to]);
  if (!allowed) return <p className={MUTED}>This gateway does not allow GetBlame.</p>;
  if (b.error) return <p className={MUTED}>{unserved(b.error) ? "This gateway does not serve GetBlame." : `Blame failed: ${b.error}`}</p>;
  if (!b.data) return <p className={MUTED}>Reading the blame…</p>;
  if (!who.length) return <p className={MUTED}>No blame for these lines.</p>;
  const span = lines.to - lines.from + 1;
  return (
    <ol className="flex flex-col gap-3">
      {who.map(({ c, lines: n }, i) => (
        <li key={c.commit} className="grid grid-cols-[14px_1fr] gap-x-1.5">
          <span className="mt-[5px] size-2 rounded-full" style={{ background: i ? "var(--muted-foreground)" : "var(--brand-amber)" }} />
          <a href={formatCode({ view: "commit", repo, id: c.commit })} className="min-w-0 hover:underline" title={c.subject}>
            <span className="block truncate text-[13px] font-medium">{c.subject || c.commit.slice(0, 12)}</span>
            <span className="text-muted-foreground block truncate text-[11.5px]">
              {c.author || "unknown"}
              {blameTime(c) ? ` · ${dayText(blameTime(c))}` : ""} · <span className="font-mono">{c.commit.slice(0, 7)}</span>
              {span > 1 ? ` · ${n} of ${span} lines` : ""}
            </span>
          </a>
        </li>
      ))}
    </ol>
  );
}

/** The line a selection's end point is on. A point between rows (the selection ends at the start of the next
 *  row, as a triple click leaves it) counts as the row before it when it is the end. */
function pointLine(node: Node, offset: number, end: boolean): number | null {
  const el = node instanceof Element ? node : node.parentElement;
  const row = el?.closest("[data-line]");
  if (row) {
    const n = Number(row.getAttribute("data-line"));
    if (!end || n <= 1) return n;
    // At the very start of the row's code (or in its number or blame), the selection does not take this row.
    const code = row.querySelector("[data-code]");
    if (!code?.contains(node)) return n - 1;
    const before = document.createRange();
    before.setStart(code, 0);
    before.setEnd(node, offset);
    return before.toString() === "" ? n - 1 : n;
  }
  // A point on the <pre> between two rows: the row after it starts, the row before it ends.
  const next = node instanceof Element ? node.childNodes[offset] : null;
  const at = next instanceof Element ? Number(next.getAttribute("data-line")) : NaN;
  if (Number.isFinite(at)) return end ? at - 1 : at;
  return null;
}

/** The lines the page's selection covers inside `box`, or null when it is empty or not in the code. */
function selectionIn(box: HTMLElement | null): Lines | null {
  const s = document.getSelection();
  if (!box || !s || s.isCollapsed || !s.rangeCount) return null;
  const r = s.getRangeAt(0);
  if (!box.contains(r.startContainer) || !box.contains(r.endContainer)) return null;
  const l = selectedLines(pointLine(r.startContainer, r.startOffset, false), pointLine(r.endContainer, r.endOffset, true));
  return l && l.to >= l.from ? l : null;
}

type Act = "blame" | "why" | "history" | "callers";
const TITLE: Record<Act, string> = { blame: "Blame", why: "Why", history: "History", callers: "Callers & tests" };
const BAR_BTN =
  "hover:bg-accent hover:text-accent-foreground ring-ring inline-flex h-7 items-center gap-1 rounded-md px-2 text-[12.5px] font-medium whitespace-nowrap outline-none focus-visible:ring-2 disabled:pointer-events-none disabled:opacity-50 [&>svg]:size-3.5";

export type SelectionWhere = {
  repo: string;
  at: string;
  commit: string;
  path: string;
  blob?: string;
  lines?: Lines;
  box: RefObject<HTMLDivElement | null>;
  /** Opens the Debugger's probe form on one line; given only where a probe can be asked for (a Go file, a
   *  gateway that is not public). The bar offers it for a single line. */
  probe?: (line: number) => void;
  /** Why a line cannot be probed in the running build (its probe sites), "" when it can. */
  probeProblem?: (line: number) => string;
};

/**
 * The toolbar for the code in `box`: shown under the selected lines (the page's selection, else the address's
 * `#L`), absolutely placed inside `box`, which must be `relative`. A button opens its panel (fixed, as the name
 * card's); the panel keeps its lines when the selection goes, and closes on a press outside, Escape or a scroll.
 */
export function useSelectionBar(w: SelectionWhere) {
  const { repo, commit, path, blob, box } = w;
  const blame = useAllowed(RPC.getBlame);
  const calls = useAllowed(RPC.callFunction);
  const queries = useAllowed(RPC.runQuery);
  const symbols = calls && queries && !!blob;
  const [sel, setSel] = useState<Lines | null>(null);
  const [open, setOpen] = useState<{ act: Act; lines: Lines } | null>(null);
  const [spans, setSpans] = useState<Span[] | null>(null);
  const [spansErr, setSpansErr] = useState<string | null>(null);
  const [copied, setCopied] = useState(false);
  const [place, setPlace] = useState<{ top: number; left: number } | null>(null);
  const panel = useHoverPanel(360, 420);

  // The page's selection, while it is in this file's code.
  useEffect(() => {
    const change = () => setSel(selectionIn(box.current));
    document.addEventListener("selectionchange", change);
    return () => document.removeEventListener("selectionchange", change);
  }, [box]);
  useEffect(() => {
    setSel(null);
    setOpen(null);
    setSpans(null);
    setSpansErr(null);
    panel.close();
  }, [repo, commit, path]);

  const held = panel.open && open ? open.lines : null;
  const lines = held ?? sel ?? w.lines ?? null;
  const key = lines ? `${lines.from}-${lines.to}` : "";

  // The definitions of the file, asked for once the bar is first shown. A failed read is said in the panel, which
  // offers to read again (loadSpans keeps no failure).
  useEffect(() => {
    if (!lines || !symbols || !blob || spans) return;
    let live = true;
    loadSpans(blob).then(
      (s) => live && setSpans(s),
      (e: unknown) => {
        if (!live) return;
        setSpans([]);
        setSpansErr(e instanceof Error ? e.message : String(e));
      },
    );
    return () => {
      live = false;
    };
  }, [key, symbols, blob, spans]);
  // While a panel is open the lines are its own, so this is the panel's definition too.
  const span = useMemo(() => (lines && spans ? enclosing(spans, lines) : null), [key, spans]);

  // Under the last selected line, at the start of its code.
  useEffect(() => {
    const b = box.current;
    if (!b || !lines) return setPlace(null);
    const at = () => {
      const row = b.querySelector(`[data-line="${lines.to}"]`);
      const code = row?.querySelector("[data-code]");
      if (!row || !code) return setPlace(null);
      const o = b.getBoundingClientRect();
      setPlace({ top: row.getBoundingClientRect().bottom - o.top + 2, left: code.getBoundingClientRect().left - o.left });
    };
    at();
    const ro = new ResizeObserver(at);
    ro.observe(b);
    return () => ro.disconnect();
  }, [key, box]);

  useEffect(() => {
    if (!copied) return;
    const t = setTimeout(() => setCopied(false), 1500);
    return () => clearTimeout(t);
  }, [copied]);

  if (!lines || !place) return { bar: null };
  const act = (a: Act) => (e: MouseEvent<HTMLButtonElement>) => {
    if (panel.open && open?.act === a) return panel.close();
    setOpen({ act: a, lines });
    panel.show("pinned", e.currentTarget);
  };
  const button = (a: Act) => (
    <button
      type="button"
      className={BAR_BTN}
      aria-expanded={!!panel.open && open?.act === a}
      aria-pressed={!!panel.open && open?.act === a}
      onClick={act(a)}
    >
      {TITLE[a]}
    </button>
  );
  // History and Callers name the definition around the lines, so they show while the file's definitions are read
  // (their panel says so), when one covers the lines, after a failed read (the panel offers to read again), and while
  // their own panel is open.
  const named = (a: Act) => symbols && (!spans || !!span || !!spansErr || (!!panel.open && open?.act === a));
  const what = lines.from === lines.to ? `line ${lines.from}` : `lines ${lines.from}–${lines.to}`;
  const bar = (
    <div ref={panel.box} className="absolute z-20" style={{ top: place.top, left: place.left }}>
      <div
        role="toolbar"
        aria-label={`Selected ${what}`}
        data-selection-bar
        // A press on the bar keeps the page's selection.
        onMouseDown={(e) => e.preventDefault()}
        className="bg-background flex max-w-[calc(100vw-5rem)] flex-wrap items-center gap-0.5 rounded-lg border p-0.5 font-sans shadow-md"
      >
        {blame ? button("blame") : null}
        {blame ? button("why") : null}
        {named("history") ? button("history") : null}
        {named("callers") ? button("callers") : null}
        <button
          type="button"
          className={BAR_BTN}
          title={`Copy a link to ${what} at ${commit.slice(0, 7)}`}
          onClick={() => {
            void navigator.clipboard?.writeText(pinnedLink(location.origin + location.pathname, repo, commit, path, lines)).catch(() => undefined);
            setCopied(true);
          }}
        >
          {copied ? <Check /> : <Link2 />}
          {copied ? "Copied" : "Copy link"}
        </button>
        {w.probe && lines.from === lines.to ? (
          <>
            <span aria-hidden className="bg-border mx-0.5 h-4 w-px" />
            <button
              type="button"
              className={BAR_BTN}
              disabled={!!w.probeProblem?.(lines.from)}
              title={w.probeProblem?.(lines.from) || `Ask for a probe on line ${lines.from} of a running build`}
              onClick={() => {
                panel.close();
                w.probe!(lines.from);
              }}
            >
              <Crosshair />
              Add probe
            </button>
          </>
        ) : null}
      </div>
      {panel.open && open ? (
        <div role="dialog" aria-label={TITLE[open.act]} className={HOVER_PANEL} style={panel.style}>
          <p className={`${EYEBROW} mb-2`}>
            {TITLE[open.act]} · {open.lines.from === open.lines.to ? `line ${open.lines.from}` : `lines ${open.lines.from}–${open.lines.to}`}
          </p>
          {open.act === "blame" ? <LineBlame repo={repo} commit={commit} path={path} lines={open.lines} /> : null}
          {open.act === "why" ? <Why repo={repo} commit={commit} path={path} lines={open.lines} /> : null}
          {(open.act === "history" || open.act === "callers") && !span ? (
            spansErr ? (
              <p className={MUTED}>
                Couldn't read this file's definitions: {spansErr}.{" "}
                <button
                  type="button"
                  className={`${LINK} text-foreground`}
                  onClick={() => {
                    setSpansErr(null);
                    setSpans(null);
                  }}
                >
                  Try again
                </button>
              </p>
            ) : (
              <p className={MUTED}>{spans ? "No function or type covers these lines." : "Reading this file's definitions…"}</p>
            )
          ) : null}
          {open.act === "history" && span ? <History repo={repo} commit={commit} path={path} s={span} /> : null}
          {open.act === "callers" && span ? <Callers w={w} s={span} /> : null}
        </div>
      ) : null}
    </div>
  );
  return { bar };
}

/** The first paragraph of a commit body, cut to about three lines. */
const firstParagraph = (body: string) => {
  const p = body.split(/\n\s*\n/).find((x) => x.trim()) ?? "";
  const t = p.replace(/\s+/g, " ").trim();
  return t.length > 320 ? `${t.slice(0, 317)}…` : t;
};

/** Why these lines are as they are: the newest commit that wrote any of them, its message and its review. */
export function Why({ repo, commit, path, lines }: { repo: string; commit: string; path: string; lines: Lines }) {
  const r = useLoad(async () => {
    const who = blameRange(blameLines(await getBlame(repo, commit, path)), lines.from, lines.to);
    const newest = who.reduce<(typeof who)[number] | undefined>((a, x) => (!a || blameTime(x.c) > blameTime(a.c) ? x : a), undefined)?.c;
    if (!newest) return null;
    const [m, review] = await Promise.all([getCommit(repo, newest.commit), getReview(repo, newest.commit).catch(() => null)]);
    return { c: newest, msg: parseCommitMessage(m.message), review };
  }, `${repo}\u0000${commit}\u0000${path}\u0000why\u0000${lines.from}-${lines.to}`);
  if (r.error) return <p className={MUTED}>{unserved(r.error) ? "This gateway does not serve GetBlame." : `Why failed: ${r.error}`}</p>;
  if (r.loading && !r.data) return <p className={MUTED}>Reading the newest change…</p>;
  if (!r.data) return <p className={MUTED}>No commit wrote these lines.</p>;
  const { c, msg, review } = r.data;
  const body = firstParagraph(msg.body);
  return (
    <div className="space-y-2 text-[12.5px]">
      <a href={formatCode({ view: "commit", repo, id: c.commit })} className="block hover:underline">
        <span className="block text-[13px] font-medium">{msg.subject || c.subject || c.commit.slice(0, 12)}</span>
        <span className="text-muted-foreground block text-[11.5px]">
          {c.author || "unknown"}
          {blameTime(c) ? ` · ${dayText(blameTime(c))}` : ""} · <span className="font-mono">{c.commit.slice(0, 7)}</span>
        </span>
      </a>
      {body ? <p className="text-muted-foreground leading-snug">{body}</p> : null}
      <div className="border-t pt-2">
        {review ? (
          <>
            <p className={EYEBROW}>{reviewName(review)}</p>
            <p className="mt-0.5">{review.title}</p>
            {review.url.startsWith("https://") ? (
              <a href={review.url} target="_blank" rel="noreferrer noopener" className={`${LINK} text-muted-foreground mt-1 inline-block`}>
                Open on {review.kind === "gerrit_change" ? "Gerrit" : "GitHub"} ↗
              </a>
            ) : null}
          </>
        ) : (
          <p className={MUTED}>{msg.pr ? `Pull request #${msg.pr}, named in the message; the lake has no review for it.` : "No pull request in the lake for this commit."}</p>
        )}
      </div>
    </div>
  );
}

/** The changes to the enclosing definition, newest first (symbol_history). */
function History({ repo, commit, path, s }: { repo: string; commit: string; path: string; s: Span }) {
  const h = useLoad((signal) => loadHistory(repo, commit, path, s, 20, signal), `${repo}\u0000${commit}\u0000${path}\u0000history\u0000${s.container}.${s.name}`);
  const who = s.container ? `${s.container}.${s.name}` : s.name;
  return (
    <div className="space-y-2 text-[12.5px]">
      <p>
        <span className="font-mono font-medium">{who}</span> <span className="text-muted-foreground">· {s.kind}, lines {s.from}–{s.to}</span>
      </p>
      {h.error ? (
        <p className={MUTED}>{unserved(h.error) ? "This gateway does not serve symbol_history." : `History failed: ${h.error}`}</p>
      ) : !h.data ? (
        <p className={MUTED}>Reading the history…</p>
      ) : !h.data.length ? (
        <p className={MUTED}>No recorded changes; the lake may not have read this commit's history yet.</p>
      ) : (
        <ol className="flex flex-col gap-2.5 border-t pt-2">
          {h.data.map((c, i) => (
            <li key={`${c.commit}-${i}`}>
              <a href={formatCode({ view: "commit", repo, id: c.commit })} className="block min-w-0 hover:underline" title={c.subject}>
                <span className="block truncate font-medium">
                  {changeText(c.change)} <span className="text-muted-foreground font-normal">· {c.subject || c.commit.slice(0, 12)}</span>
                </span>
                <span className="text-muted-foreground block truncate text-[11.5px]">
                  {c.author || "unknown"}
                  {c.time ? ` · ${dayText(c.time)}` : ""} · <span className="font-mono">{c.commit.slice(0, 7)}</span>
                  {c.path && c.path !== path ? ` · ${c.path}` : ""}
                </span>
              </a>
            </li>
          ))}
        </ol>
      )}
    </div>
  );
}

/** The name card of the definition that encloses `lines` of the file at blob `blob`: who calls it and its tests.
 *  For a page outside the code view, such as the Debugger's crash, which has the lines but no selection bar. */
export function LineCallers({ repo, at, commit, path, blob, lines }: { repo: string; at: string; commit: string; path: string; blob: string; lines: Lines }) {
  const calls = useAllowed(RPC.callFunction);
  const queries = useAllowed(RPC.runQuery);
  const allowed = calls && queries;
  const s = useLoad(() => (allowed && blob ? loadSpans(blob) : Promise.resolve(null)), `${blob}\u0000spans\u0000${allowed}`);
  const span = useMemo(() => (s.data ? enclosing(s.data, lines) : null), [s.data, lines.from, lines.to]);
  if (!allowed) return <p className={MUTED}>This gateway does not allow explain_symbol.</p>;
  if (!blob) return <p className={MUTED}>The lake has no copy of this file at this commit.</p>;
  if (s.error) return <p className={MUTED}>{`Reading the definitions failed: ${s.error}`}</p>;
  if (!s.data) return <p className={MUTED}>Reading the definitions…</p>;
  if (!span) return <p className={MUTED}>No function or type encloses these lines.</p>;
  return <Callers w={{ repo, at, commit, path, blob, box: { current: null } }} s={span} />;
}

/** The enclosing definition's name card: who calls it and its tests (explain_symbol). */
function Callers({ w, s }: { w: SelectionWhere; s: Span }) {
  const t: Target = { what: "def", name: s.name, line: s.from, from: 0, to: 0, kind: s.kind, container: s.container, path: w.path, from_import: "", resolution: "" };
  const c = useLoad((signal) => loadCard(w.repo, w.commit, w.path, t, signal), `${w.repo}\u0000${w.commit}\u0000${w.path}\u0000callers\u0000${s.container}.${s.name}`);
  if (c.error) return <p className={MUTED}>{unserved(c.error) ? "This gateway does not serve explain_symbol." : `Callers failed: ${c.error}`}</p>;
  if (!c.data) return <p className={MUTED}>Reading the callers…</p>;
  return <NameCard w={{ repo: w.repo, at: w.at, commit: w.commit, path: w.path, blob: w.blob, text: "" }} card={c.data} t={t} />;
}
