// A long list drawn as a window of its rows (atlas/studies/0073, follow-up "a windowed list"). The rows the
// screen shows, a few more each side, are drawn; spacers of the rows' height stand for the rest, so the scroll bar
// and the scroll position are those of the whole list. The file page draws its lines this way (views/code-file.tsx);
// the Debugger's probe list does too. The arithmetic is file-windows.ts's `bandOf` and `rowRuns`.
import { useEffect, useRef, useState, type KeyboardEvent, type RefObject } from "react";
import { bandOf, rowRuns } from "./file-windows.ts";
import { perFrame } from "./frame.ts";

/** A list of this many rows or fewer is drawn whole: a window saves nothing there, and the page stays as it was. */
export const FLAT = 60;
/** Rows drawn above and below the screen, and the step the drawn band moves by. */
export const OVER = 10;
export const OVER_STEP = 5;

/** The nearest ancestor that scrolls vertically, or null when the page itself scrolls. A box that only scrolls
 *  sideways (overflow-x: auto makes overflow-y auto too) grows with its rows and does not count. */
export function scrollerOf(el: HTMLElement | null): HTMLElement | null {
  for (let e = el?.parentElement; e; e = e.parentElement)
    if (
      /(auto|scroll)/.test(getComputedStyle(e).overflowY) &&
      e.scrollHeight > e.clientHeight + 1
    )
      return e;
  return null;
}

/** The row a key moves the lit row to (0 is the first), over all `count` rows, or null when the key is not one of
 *  the list's. A page is `page` rows. Unlike a popover's list (listbox.ts) the ends do not wrap. */
export function rowKey(
  key: string,
  at: number,
  count: number,
  page: number,
): number | null {
  if (count <= 0) return null;
  const to =
    key === "ArrowDown"
      ? at + 1
      : key === "ArrowUp"
        ? at - 1
        : key === "PageDown"
          ? at + page
          : key === "PageUp"
            ? at - page
            : key === "Home"
              ? 0
              : key === "End"
                ? count - 1
                : null;
  return to === null ? null : Math.max(0, Math.min(count - 1, to));
}

/** Rows that fit on a screen of `px` tall, and so the step of Page keys: one less than a screen, never under 1. */
export const pageOf = (px: number, row: number) =>
  Math.max(1, Math.floor(px / Math.max(1, row)) - 1);

/**
 * The band of rows (from 1) to draw while the scroll holds the rows of `target` on screen. `box` is any element in
 * the list: its nearest scrolling ancestor (or the page) is the one watched. `row` is a row's height in px.
 * `above(first)` is the px of extra height drawn above row `first` that a plain row would not have (an open row's
 * detail). Disabled, it draws from row 1 (`first`) and watches nothing.
 */
export function useBand(o: {
  box: RefObject<HTMLElement | null>;
  target: RefObject<HTMLElement | null>;
  row: number;
  enabled: boolean;
  first?: number;
  band?: number;
  step?: number;
  above?: (first: number) => number;
}): { from: number; to: number } {
  const { box, target, row, enabled, band = 200, step = 100 } = o;
  const above = useRef(o.above);
  above.current = o.above;
  const held = useRef<{ from: number; to: number } | null>(null);
  const [b, setB] = useState(() =>
    bandOf(o.first ?? 1, (o.first ?? 1) + 60, Infinity, band, step),
  );
  useEffect(() => {
    if (!enabled) return;
    held.current = null;
    const sc = scrollerOf(box.current) ?? document.scrollingElement;
    if (!sc) return;
    const edge: HTMLElement | Window =
      sc === document.scrollingElement ? window : (sc as HTMLElement);
    const top = () =>
      sc === document.scrollingElement ? 0 : sc.getBoundingClientRect().top;
    const measure = () => {
      if (!target.current) return;
      const at =
        target.current.getBoundingClientRect().top - top() + sc.scrollTop;
      const y = sc.scrollTop - at;
      const guess = Math.floor(y / row) + 1;
      const first = above.current
        ? Math.floor((y - above.current(guess)) / row) + 1
        : guess;
      const last = first + Math.ceil(sc.clientHeight / row);
      // Inside the drawn band nothing changes: no state, no render. Leaving it draws a new band with about a
      // screen of rows each side, so a fling re-renders once per screen of rows, not once per step.
      const h = held.current;
      if (h && (first >= h.from || h.from === 1) && last <= h.to) return;
      const n = bandOf(first, last, Infinity, Math.max(band, last - first), step);
      held.current = n;
      setB((p) => (p.from === n.from && p.to === n.to ? p : n));
    };
    const frame = perFrame<void>(measure);
    const moved = () => frame.push();
    edge.addEventListener("scroll", moved, { passive: true });
    addEventListener("resize", moved);
    measure();
    return () => {
      frame.cancel();
      edge.removeEventListener("scroll", moved);
      removeEventListener("resize", moved);
    };
  }, [enabled, row, band, step]);
  return b;
}

/** The runs of rows (from 1) to draw of `n`: the whole list when it is short (FLAT or fewer), else the `band`, the
 *  lit row (0 is the first) and the open row (`shownAt`, 0 is the first, -1 for none). */
export function drawnRuns(n: number, band: { from: number; to: number }, lit: number, shownAt: number): [number, number][] {
  if (n <= FLAT) return rowRuns([[1, n]], n);
  const keep: [number, number][] = [[band.from, band.to], [lit + 1, lit + 1]];
  if (shownAt >= 0) keep.push([shownAt + 1, shownAt + 1]);
  return rowRuns(keep, n);
}

/** aria-rowcount of a table of `n` body rows and a header row: set only when rows are left out of the page, so a
 *  screen reader says "row 400 of 501" for a row whose neighbours are not drawn. */
export const ariaRowCount = (n: number) => (n > FLAT ? n + 1 : undefined);
/** aria-rowindex of body row `i` (0 is the first), counting the header row as row 1. */
export const ariaRowIndex = (i: number, n: number) => (n > FLAT ? i + 2 : undefined);

/**
 * The state of a table or list of `n` rows drawn as a window (the probe list, the hit list and the history; the people table and the folder
 * listing were measured and stay whole; `body` goes on the <tbody>, <ol> or <ul>, and the rows are its direct children): the band, the runs to draw, the
 * lit row (the one tab stop, a roving tabindex) and the keys that move it over all `n` rows. `row` is a row's height
 * in px until the drawn rows are measured; `shownAt` is the open or picked row (0 is the first, -1 for none), kept
 * drawn. Rows carry `data-i` and `tabIndex={i === lit ? 0 : -1}`.
 */
export function useRowList<E extends HTMLElement = HTMLTableSectionElement>(o: { n: number; row: number; shownAt: number; above?: (first: number, body: HTMLElement | null) => number }) {
  const { n, shownAt } = o;
  const windowed = n > FLAT;
  const body = useRef<E>(null);
  const [px, setPx] = useState(o.row);
  const [active, setActive] = useState(0);
  const lit = Math.max(0, Math.min(active, n - 1));
  const band = useBand({
    box: body,
    target: body,
    row: px,
    enabled: windowed,
    band: OVER,
    step: OVER_STEP,
    above: o.above && ((first) => o.above!(first, body.current)),
  });
  const runs = drawnRuns(n, band, lit, shownAt);
  // A key moved the lit row: focus it once drawn. A click or a poll does not move focus.
  const focusing = useRef(false);
  useEffect(() => {
    if (!focusing.current) return;
    focusing.current = false;
    body.current?.querySelector<HTMLElement>(`[data-i="${lit}"]`)?.focus();
  }, [lit]);
  // The mean height of the rows seen stands for the rest, so the spacers and the scroll bar follow the real rows. A
  // row's height is read once, when it first enters the band (a cache by row index, kept while the list and the
  // width stay as they are): the effect runs when the band moves, not on every render, and reads no layout in the
  // scroll handler. Reading every drawn row on every render cost a forced layout per scroll step (study 0073, round 3).
  const heights = useRef({ n: -1, w: 0, at: new Map<string, number>(), sum: 0 });
  useEffect(() => {
    if (!windowed || !body.current) return;
    const h = heights.current;
    const w = window.innerWidth;
    if (h.n !== n || h.w !== w) {
      h.n = n;
      h.w = w;
      h.at.clear();
      h.sum = 0;
    }
    body.current.querySelectorAll<HTMLElement>(":scope > [data-i]").forEach((t) => {
      const i = t.dataset.i!;
      if (h.at.has(i)) return;
      const px = t.getBoundingClientRect().height;
      h.at.set(i, px);
      h.sum += px;
    });
    if (!h.at.size) return;
    const mean = h.sum / h.at.size;
    if (mean > 8 && Math.abs(mean - px) > 0.75) setPx(mean);
  }, [windowed, n, band.from, band.to]);
  /** A row's key handler: Enter and Space call `activate`, the movement keys light another row. */
  const keys = (e: KeyboardEvent<HTMLElement>, i: number, activate: () => void) => {
    if (e.target !== e.currentTarget || e.altKey || e.ctrlKey || e.metaKey) return;
    if (e.key === "Enter" || e.key === " ") {
      e.preventDefault();
      activate();
      return;
    }
    const to = rowKey(e.key, i, n, pageOf(window.innerHeight, px));
    if (to === null) return;
    e.preventDefault();
    focusing.current = true;
    setActive(to);
  };
  return { body, windowed, px, lit, setActive, runs, keys };
}
