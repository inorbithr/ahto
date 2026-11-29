// The code view's name card (study 0025, step 2): rest the pointer on a name for about 300 ms and a card says
// what it is, where it is defined, who calls it, its tests, its last change and its owners. A click or a tap
// pins the card. The names come from the lake's symbol tables and the card from explain_symbol
// (`../name-card.ts`), so a gateway that refuses RunQuery or function calls shows no card. The public demo
// allows both, so it shows the card.
// Written for ahto on 2026-11-28.
import { useEffect, useRef, useState, type MouseEvent as RMouseEvent, type PointerEvent as RPointerEvent, type ReactNode } from "react";
import { RPC } from "../api.ts";
import { formatCode } from "../code-route.ts";
import { loadCard, loadTargets, targetAt, type Card, type CardLine, type Target } from "../name-card.ts";
import { useAllowed } from "../notifications.tsx";
import { EYEBROW, HOVER_PANEL, useHoverPanel } from "../parts.tsx";

const WAIT_MS = 300;
const HIGHLIGHT = "ahto-name";

export type Where = { repo: string; at: string; commit: string; path: string; blob?: string; text: string };

/** The text range of columns [from, to) of the code span `code`. */
function rangeOf(code: Element, from: number, to: number): Range | null {
  const walk = document.createTreeWalker(code, NodeFilter.SHOW_TEXT);
  const r = document.createRange();
  let seen = 0;
  let started = false;
  for (let n = walk.nextNode(); n; n = walk.nextNode()) {
    const len = n.textContent?.length ?? 0;
    if (!started && from < seen + len) {
      r.setStart(n, from - seen);
      started = true;
    }
    if (started && to <= seen + len) {
      r.setEnd(n, to - seen);
      return r;
    }
    seen += len;
  }
  return null;
}

/** The column of the caret at (x, y) inside the code span `code`, or -1. */
function columnAt(code: Element, x: number, y: number): number {
  let node: Node | null = null;
  let offset = 0;
  if (document.caretPositionFromPoint) {
    const p = document.caretPositionFromPoint(x, y);
    if (p) [node, offset] = [p.offsetNode, p.offset];
  } else if (document.caretRangeFromPoint) {
    const r = document.caretRangeFromPoint(x, y);
    if (r) [node, offset] = [r.startContainer, r.startOffset];
  }
  if (!node || node.nodeType !== Node.TEXT_NODE || !code.contains(node)) return -1;
  const walk = document.createTreeWalker(code, NodeFilter.SHOW_TEXT);
  let seen = 0;
  for (let n = walk.nextNode(); n; n = walk.nextNode()) {
    if (n === node) return seen + offset;
    seen += n.textContent?.length ?? 0;
  }
  return -1;
}

const inside = (r: Range, x: number, y: number) => [...r.getClientRects()].some((b) => x >= b.left && x <= b.right && y >= b.top && y <= b.bottom);

function mark(r: Range | null) {
  if (typeof CSS === "undefined" || !("highlights" in CSS)) return;
  if (r) CSS.highlights.set(HIGHLIGHT, new Highlight(r));
  else CSS.highlights.delete(HIGHLIGHT);
}

/**
 * The hover and the card for one file's code. Hand `on` to the `<pre>` that holds the lines (each row a
 * `[data-line]` whose code is `span[data-code]`), and draw `card`. The names load on the first move over the
 * code, not before, and only on a gateway that serves both RunQuery and functions.
 */
export function useNameCard(w: Where) {
  const functions = useAllowed(RPC.callFunction);
  const queries = useAllowed(RPC.runQuery);
  const allowed = functions && queries && !!w.blob;
  const panel = useHoverPanel(360, 420);
  const [targets, setTargets] = useState<Map<number, Target[]> | null>(null);
  const [shown, setShown] = useState<{ t: Target; card: Card } | null>(null);
  const asked = useRef<Promise<Map<number, Target[]>> | null>(null);
  const current = useRef<{ key: string; ctl: AbortController; timer?: ReturnType<typeof setTimeout> } | null>(null);
  const file = `${w.blob}\n${w.path}`;
  const drop = () => {
    clearTimeout(current.current?.timer);
    current.current?.ctl.abort();
    current.current = null;
  };
  useEffect(() => {
    asked.current = null;
    setTargets(null);
    setShown(null);
    drop();
    mark(null);
  }, [file]);
  /** The names, asked for once per file on the first move or press over the code. */
  const names = () => {
    if (!asked.current && w.blob) {
      const p = loadTargets(w.blob, w.path, w.text);
      asked.current = p;
      // Only for the file still shown. A cold lake can miss its deadline: forget the failure so the next move asks again.
      p.then(
        (ts) => asked.current === p && setTargets(ts),
        () => {
          if (asked.current === p) asked.current = null;
        },
      );
    }
    return asked.current;
  };
  useEffect(() => drop, []);
  // The highlight follows the open card, and goes when it closes.
  useEffect(() => {
    if (!panel.open) {
      mark(null);
      drop();
    }
  }, [panel.open]);

  const findAt = (e: { clientX: number; clientY: number; target: EventTarget }, ts = targets) => {
    const row = (e.target as Element).closest?.("[data-line]");
    const code = row?.querySelector("[data-code]");
    if (!row || !code || !ts) return null;
    const line = Number(row.getAttribute("data-line"));
    const col = columnAt(code, e.clientX, e.clientY);
    if (col < 0) return null;
    for (const c of [col, col - 1]) {
      const t = targetAt(ts, line, c);
      const r = t ? rangeOf(code, t.from, t.to) : null;
      if (t && r && inside(r, e.clientX, e.clientY)) return { t, r };
    }
    return null;
  };
  // Where the mouse rests over the code, so names that arrive after it stopped still open its card.
  const rest = useRef<{ clientX: number; clientY: number; target: EventTarget } | null>(null);
  useEffect(() => {
    const at = rest.current;
    if (!targets || !at || panel.open) return;
    const hit = findAt(at, targets);
    if (hit) open(hit.t, hit.r, "hover");
  }, [targets]);
  const keyOf = (t: Target) => `${t.line}:${t.from}`;
  const open = (t: Target, r: Range, how: "hover" | "pinned") => {
    const key = keyOf(t);
    if (current.current?.key === key) {
      if (how === "pinned") panel.show("pinned", r);
      return;
    }
    drop();
    const ctl = new AbortController();
    const now = { key, ctl } as NonNullable<typeof current.current>;
    current.current = now;
    mark(r);
    const go = () =>
      loadCard(w.repo, w.commit, w.path, t, ctl.signal).then(
        (card) => {
          if (current.current !== now) return;
          setShown({ t, card });
          panel.show(how, r);
        },
        () => {
          // A card that fails stays quiet: the code is still there to read.
          if (current.current === now) mark(null);
        },
      );
    if (how === "pinned") go();
    else now.timer = setTimeout(go, WAIT_MS);
  };

  const on = allowed
    ? {
        onPointerMove: (e: RPointerEvent) => {
          names();
          if (e.pointerType !== "mouse" || panel.open === "pinned") return;
          rest.current = { clientX: e.clientX, clientY: e.clientY, target: e.target };
          const hit = findAt(e);
          if (hit) {
            // Back on a name while the card is open: keep it (enter cancels the close).
            if (panel.open) panel.enter(e);
            open(hit.t, hit.r, "hover");
          } else if (current.current) {
            if (!panel.open) {
              drop();
              mark(null);
            }
            panel.leave(e);
          }
        },
        onPointerDown: () => void names(),
        onPointerLeave: (e: RPointerEvent) => {
          rest.current = null;
          if (!panel.open) {
            drop();
            mark(null);
          }
          panel.leave(e);
        },
        onClick: (e: RMouseEvent) => {
          if (e.defaultPrevented || !getSelection()?.isCollapsed) return;
          const at = { clientX: e.clientX, clientY: e.clientY, target: e.target };
          const pin = (ts: Map<number, Target[]> | null) => {
            const hit = findAt(at, ts);
            if (hit) open(hit.t, hit.r, "pinned");
          };
          // A first tap on a phone comes before the names have loaded: wait for them.
          if (targets) pin(targets);
          else names()?.then(pin, () => {});
        },
      }
    : {};

  const card =
    allowed && panel.open && shown ? (
      <div
        ref={panel.box}
        role="dialog"
        aria-label={`About ${shown.card.name}`}
        className={HOVER_PANEL}
        style={panel.style}
        onPointerEnter={(e) => panel.enter(e)}
        onPointerLeave={panel.leave}
      >
        <NameCard w={w} card={shown.card} t={shown.t} />
      </div>
    ) : null;
  return { on, card };
}

export const LINK = "hover:text-foreground underline-offset-2 hover:underline";

export function NameCard({ w, card, t }: { w: Where; card: Card; t: Target }) {
  const line = (l: CardLine) => formatCode({ view: "blob", repo: w.repo, ref: w.at, path: l.path, lines: { from: l.line, to: l.line } });
  const place = (l: CardLine) => `${l.path}:${l.line}`;
  if (card.external) {
    const go = w.path.endsWith(".go");
    return (
      <div className="space-y-1.5 text-[12.5px]">
        <p className="font-mono text-[13.5px] font-medium">{card.name}</p>
        <p className="text-muted-foreground">
          Not defined in this repository · From <span className="font-mono">{card.external}</span>
        </p>
        {go ? (
          <a className={`${LINK} text-muted-foreground`} href={`https://pkg.go.dev/${card.external}#${card.name}`} target="_blank" rel="noreferrer">
            Read it on pkg.go.dev
          </a>
        ) : null}
      </div>
    );
  }
  if (!card.found)
    return (
      <div className="space-y-1 text-[12.5px]">
        <p className="font-mono text-[13.5px] font-medium">{card.name}</p>
        <p className="text-muted-foreground">The lake has no definition of this name at this commit.</p>
      </div>
    );
  const shownCallers = card.callers.slice(0, 5);
  const moreCallers = card.callers.length - shownCallers.length + card.moreCallers;
  return (
    <div className="space-y-2 text-[12.5px]">
      <p className={`${EYEBROW} flex items-center justify-between gap-3`}>
        <span>{card.kind || t.kind || "name"}</span>
        {card.at ? (
          <a className={`${LINK} truncate normal-case tracking-normal`} href={line(card.at)} title={place(card.at)}>
            {place(card.at)}
          </a>
        ) : null}
      </p>
      <p className="font-mono text-[13.5px] font-medium break-all">{card.name}</p>
      {card.signature ? <p className="text-muted-foreground font-mono text-[12px] break-words">{card.signature}</p> : null}
      {card.doc ? <p className="line-clamp-3 whitespace-pre-line">{card.doc}</p> : null}
      {shownCallers.length ? (
        <Section title="Callers">
          {shownCallers.map((c) => (
            <li key={`${c.path}:${c.line}:${c.name}`} className="flex min-w-0 items-baseline gap-2">
              <a className={`${LINK} min-w-0 truncate font-mono`} href={line(c)} title={place(c)}>
                {c.name}
              </a>
              <span className="text-muted-foreground min-w-0 truncate">{place(c)}</span>
              {c.byName ? (
                <span className="text-muted-foreground ml-auto shrink-0 rounded border px-1 text-[10.5px]" title="Matched by name only; it may call another function of this name.">
                  by name
                </span>
              ) : null}
            </li>
          ))}
          {moreCallers > 0 ? <li className="text-muted-foreground">+{moreCallers} more</li> : null}
        </Section>
      ) : null}
      {card.tests.length ? (
        <Section title="Tests">
          {card.tests.slice(0, 3).map((x) => (
            <li key={`${x.path}:${x.line}:${x.name}`} className="flex min-w-0 items-baseline gap-2">
              <a className={`${LINK} min-w-0 truncate font-mono`} href={line(x)} title={place(x)}>
                {x.name}
              </a>
              <span className="text-muted-foreground min-w-0 truncate">{place(x)}</span>
            </li>
          ))}
        </Section>
      ) : null}
      {card.last ? (
        <Section title="Last change">
          <li className="min-w-0">
            <a className={`${LINK} font-mono`} href={formatCode({ view: "commit", repo: w.repo, id: card.last.commit })}>
              {card.last.commit.slice(0, 7)}
            </a>{" "}
            <span className="text-muted-foreground">
              {card.last.author}, {card.last.date.slice(0, 10)}
            </span>
            <p className="truncate" title={card.last.subject}>
              {card.last.subject}
            </p>
          </li>
        </Section>
      ) : null}
      {card.owners.length ? (
        <p className="text-muted-foreground truncate">
          Owners: {card.owners.slice(0, 3).map((o) => (o.changes ? `${o.name} (${o.changes})` : o.name)).join(", ")}
        </p>
      ) : null}
      {card.definitions > 1 ? <p className="text-muted-foreground">{card.definitions} definitions have this name; this is the first.</p> : null}
      {card.byNameOnly ? <p className="text-muted-foreground">Matched by name only; it may be another {card.name}.</p> : null}
    </div>
  );
}

export function Section({ title, children }: { title: string; children: ReactNode }) {
  return (
    <div className="space-y-1 border-t pt-2">
      <p className={EYEBROW}>{title}</p>
      <ul className="space-y-0.5">{children}</ul>
    </div>
  );
}
