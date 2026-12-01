// Home's three tabs and how each person arranges them (atlas/studies/0033-a-home-page-built-on-what-ahto-has.md).
// Each tab is a board of boxes with stable ids: "ask" for the ask bar, "k:<tile>" for a stat tile and
// "p:<panel>" for a panel. A person can reorder the boxes, hide some, set a panel's width on wide screens
// and pick the tab Home opens on; all of it is kept in this browser (local.ts), one value per tab, like the
// pins. Pure, so test/home-layout.test.ts runs it against a fake store.
import { writeSafe, type Store } from "./local.ts";

export const VIEWS = [
  { id: "command", label: "Command center", hash: "#command" },
  { id: "fleet", label: "Fleet", hash: "#fleet" },
  { id: "health", label: "Security and health", hash: "#health" },
] as const;
export type View = (typeof VIEWS)[number]["id"];

/** The tab Home opens on when the person has not picked one. */
export const FIRST_VIEW: View = "command";

/** A panel's width on wide screens, in columns of twelve. */
export const SPANS = [4, 5, 6, 7, 8, 12] as const;
export type Span = (typeof SPANS)[number];
export const SPAN_SHORT: Record<Span, string> = { 4: "⅓", 5: "5/12", 6: "½", 7: "7/12", 8: "⅔", 12: "Full" };
export const SPAN_NAME: Record<Span, string> = { 4: "A third", 5: "5 of 12", 6: "Half", 7: "7 of 12", 8: "Two thirds", 12: "Full width" };

/** A tab's board as shipped: every box id in order, and each panel's width. */
export type Board = { ids: readonly string[]; spans: Readonly<Record<string, Span>> };

/** A tab as the person arranged it. */
export type Layout = { order: string[]; hidden: string[]; span: Record<string, Span> };

export const layoutKey = (v: View) => `ahto.home.layout.${v}`;
export const DEFAULT_VIEW_KEY = "ahto.home.default";
/** Every key this file writes, for Settings' Reset layout. */
export const HOME_KEYS = [DEFAULT_VIEW_KEY, ...VIEWS.map((v) => layoutKey(v.id))];

export const isView = (v: unknown): v is View => VIEWS.some((x) => x.id === v);
export const isSpan = (n: unknown): n is Span => SPANS.includes(n as Span);

function readJson(st: Store | null, key: string): unknown {
  try {
    const t = st?.getItem(key);
    return t ? JSON.parse(t) : null;
  } catch {
    return null;
  }
}

const write = (st: Store | null, key: string, text: string) => (st ? writeSafe(st, key, text) : false);

/** The ids of `x` that `board` has, once each; anything else is none. */
function known(x: unknown, board: Board): string[] {
  if (!Array.isArray(x)) return [];
  return [...new Set(x.filter((i): i is string => typeof i === "string" && board.ids.includes(i)))];
}

/** A tab's layout over its board: ids the board no longer has are dropped, new ones appended in the board's
 *  order, widths outside SPANS ignored, and an unreadable value reads as the board as shipped. */
export function layoutOf(value: unknown, board: Board): Layout {
  const o = value && typeof value === "object" ? (value as Record<string, unknown>) : {};
  const order = known(o.order, board);
  for (const id of board.ids) if (!order.includes(id)) order.push(id);
  const span: Record<string, Span> = {};
  if (o.span && typeof o.span === "object") {
    for (const [id, n] of Object.entries(o.span as Record<string, unknown>)) {
      if (id.startsWith("p:") && board.ids.includes(id) && isSpan(n)) span[id] = n;
    }
  }
  return { order, hidden: known(o.hidden, board), span };
}

export const readLayout = (st: Store | null, v: View, board: Board) => layoutOf(readJson(st, layoutKey(v)), board);

export const writeLayout = (st: Store | null, v: View, l: Layout) => write(st, layoutKey(v), JSON.stringify({ order: l.order, hidden: l.hidden, span: l.span }));

/** Whether the person changed this tab from the board as shipped. */
export const isCustom = (st: Store | null, v: View) => readJson(st, layoutKey(v)) !== null;

/** Back to the board as shipped. */
export function resetLayout(st: Store | null, v: View) {
  try {
    st?.removeItem(layoutKey(v));
    st?.removeItem(`${layoutKey(v)}.prev`);
  } catch {
    /* blocked storage: nothing was kept either */
  }
}

/** A panel's width: the person's, else the board's, else full. */
export const spanOf = (l: Layout, board: Board, id: string): Span => l.span[id] ?? board.spans[id] ?? 12;

/** The tab Home opens on with no hash: the person's pick, else Command center. */
export function readDefaultView(st: Store | null): View {
  try {
    const v = st?.getItem(DEFAULT_VIEW_KEY);
    return isView(v) ? v : FIRST_VIEW;
  } catch {
    return FIRST_VIEW;
  }
}

export const writeDefaultView = (st: Store | null, v: View) => write(st, DEFAULT_VIEW_KEY, v);

/** The tab a hash names ("#fleet", "fleet", "#/fleet"), or null. */
export function viewOfHash(hash: string): View | null {
  const h = hash.replace(/^#\/?/, "").split(/[?/]/)[0];
  return isView(h) ? h : null;
}

/** The tab to show: a valid hash wins, else the person's default. */
export const viewToShow = (hash: string, st: Store | null): View => viewOfHash(hash) ?? readDefaultView(st);

// ── Changes ─────────────────────────────────────────────────────────────────────────────────────────────

/** `order` with `id` moved to index `to` (clamped). */
export function moved(order: readonly string[], id: string, to: number): string[] {
  const rest = order.filter((x) => x !== id);
  if (rest.length === order.length) return [...order];
  const i = Math.max(0, Math.min(rest.length, to));
  return [...rest.slice(0, i), id, ...rest.slice(i)];
}

/** `order` with `id` one place up (dir -1) or down (+1) among the boxes that show, skipping hidden ones, as
 *  the arrows on a box's grip move it. At either end it stays. */
export function stepped(order: readonly string[], hidden: readonly string[], id: string, dir: -1 | 1): string[] {
  const shown = order.filter((x) => !hidden.includes(x));
  const i = shown.indexOf(id);
  const j = i + dir;
  if (i < 0 || j < 0 || j >= shown.length) return [...order];
  // Up: take the neighbour's place. Down: the neighbour's index in `order` is where it lands once `id` is
  // lifted out, which puts `id` just after it.
  return moved(order, id, order.indexOf(shown[j]));
}

export const toggledHidden = (l: Layout, id: string): Layout => ({
  ...l,
  hidden: l.hidden.includes(id) ? l.hidden.filter((x) => x !== id) : [...l.hidden, id],
});

export const withSpan = (l: Layout, id: string, n: Span): Layout => ({ ...l, span: { ...l.span, [id]: n } });

/** `order` with only the ids of one group (the ask bar, the tiles or the panels) rearranged by `change`, which
 *  gets them in order; they go back into the places that group had, so a box never leaves its group. */
export function withinGroup(order: readonly string[], inGroup: (id: string) => boolean, change: (group: string[]) => string[]): string[] {
  const next = change(order.filter(inGroup));
  let i = 0;
  return order.map((x) => (inGroup(x) ? (next[i++] ?? x) : x));
}
