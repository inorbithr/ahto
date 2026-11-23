// The sidebar's order: which page sits in which section, in what order, and what is hidden. Pure, so it is
// tested on its own (test/nav-layout.test.ts). Copied from eye (ui/app/src/nav-layout.ts, 2026-11-23),
// whose model is the Mac app's sidebar-layout (iohr-mac src/lib/sidebar-layout.ts: placeAt, moveBy, pin
// and unpin). Changed for ahto: the section names, the storage key, and writeSafe from ./local.ts. On
// 2026-11-23 (atlas/prd/0002) a Code section for the code browser, and moveBy skips every empty section, not
// only More, since the sidebar draws no empty section.
import { writeSafe, type Store } from "./local.ts";

export type SectionId = "pinned" | "code" | "gateway" | "examples" | "more";
/** Top to bottom. More holds what was unpinned and has no section of its own; it shows only when not empty. */
export const SECTIONS: SectionId[] = ["pinned", "code", "gateway", "examples", "more"];
export const SECTION_NAMES: Record<SectionId, string> = { pinned: "Pinned", code: "Code", gateway: "Gateway", examples: "Examples", more: "More" };

export type NavSpec = {
  /** Every page the sidebar can show. */
  ids: readonly string[];
  /** Where a page goes when it is not pinned. */
  home: Record<string, Exclude<SectionId, "pinned">>;
  /** Pinned on a fresh install, in this order. */
  pinned: readonly string[];
};

export type Nav = { v: 1; order: Record<SectionId, string[]>; hidden: string[] };

export const NAV_KEY = "ahto.nav.v1";

const empty = (): Record<SectionId, string[]> => ({ pinned: [], code: [], gateway: [], examples: [], more: [] });
const sameNav = (a: Nav, b: Nav) => JSON.stringify(a) === JSON.stringify(b);
/** The same object back when nothing changed, so a no-op never lands on the undo stack. */
const keep = (was: Nav, next: Nav) => (sameNav(was, next) ? was : next);

/** Where a page lives on a fresh install. */
export const defaultSection = (spec: NavSpec, id: string): SectionId => (spec.pinned.includes(id) ? "pinned" : (spec.home[id] ?? "more"));

export function defaultNav(spec: NavSpec): Nav {
  const order = empty();
  for (const id of spec.pinned) if (spec.ids.includes(id)) order.pinned.push(id);
  for (const id of spec.ids) if (!spec.pinned.includes(id)) order[defaultSection(spec, id)].push(id);
  return { v: 1, order, hidden: [] };
}

/** Any stored value made safe: unknown pages and repeats dropped, pages added since go to their default place. */
export function parseNav(raw: unknown, spec: NavSpec): Nav {
  const r = raw as Partial<Nav> | null;
  if (!r || typeof r !== "object" || r.v !== 1 || !r.order || typeof r.order !== "object") return defaultNav(spec);
  const seen = new Set<string>();
  const ok = (x: unknown): x is string => typeof x === "string" && spec.ids.includes(x) && !seen.has(x) && !!seen.add(x);
  const order = empty();
  for (const s of SECTIONS) {
    const list = (r.order as Record<string, unknown>)[s];
    if (Array.isArray(list)) order[s] = list.filter(ok);
  }
  const hidden = Array.isArray(r.hidden) ? r.hidden.filter(ok) : [];
  for (const id of spec.ids) if (!seen.has(id)) order[defaultSection(spec, id)].push(id);
  return { v: 1, order, hidden };
}

export const sectionOf = (n: Nav, id: string): SectionId | null => SECTIONS.find((s) => n.order[s].includes(id)) ?? null;

/** Takes `id` out of wherever it is and puts it in `section` before `before` (last when null or not there). */
export function placeAt(n: Nav, id: string, section: SectionId, before: string | null): Nav {
  if (before === id) return n;
  const order = empty();
  for (const s of SECTIONS) order[s] = n.order[s].filter((x) => x !== id);
  const at = before == null ? -1 : order[section].indexOf(before);
  order[section].splice(at < 0 ? order[section].length : at, 0, id);
  return keep(n, { v: 1, order, hidden: n.hidden.filter((x) => x !== id) });
}

export const pin = (n: Nav, id: string) => (sectionOf(n, id) === "pinned" ? n : placeAt(n, id, "pinned", null));

/** Back to its own section, at the end; a page with none goes to More. */
export const unpin = (n: Nav, id: string, spec: NavSpec) => (sectionOf(n, id) !== "pinned" ? n : placeAt(n, id, spec.home[id] ?? "more", null));

/** ⌥↑ and ⌥↓: one step within the section; at its end, into the next or previous section. Never into or out of Pinned. */
export function moveBy(n: Nav, id: string, delta: -1 | 1): Nav {
  const s = sectionOf(n, id);
  if (!s) return n;
  const list = n.order[s];
  const i = list.indexOf(id);
  const j = i + delta;
  if (j >= 0 && j < list.length) {
    const next = [...list];
    [next[i], next[j]] = [next[j], next[i]];
    return { ...n, order: { ...n.order, [s]: next } };
  }
  if (s === "pinned") return n;
  // A section shows only when it holds something: stepping into an empty one would make it appear from nowhere.
  const others = SECTIONS.filter((x) => x !== "pinned" && (x === s || n.order[x].length));
  const to = others[others.indexOf(s) + delta];
  if (!to) return n;
  return placeAt(n, id, to, delta > 0 ? (n.order[to][0] ?? null) : null);
}

/** Out of the sidebar; Show brings it back. */
export function hide(n: Nav, id: string): Nav {
  if (n.hidden.includes(id) || !sectionOf(n, id)) return n;
  const order = empty();
  for (const s of SECTIONS) order[s] = n.order[s].filter((x) => x !== id);
  return { v: 1, order, hidden: [...n.hidden, id] };
}

/** Back in its default place, at the end. */
export const show = (n: Nav, id: string, spec: NavSpec) => (n.hidden.includes(id) ? placeAt(n, id, defaultSection(spec, id), null) : n);

export const isDefault = (n: Nav, spec: NavSpec) => sameNav(n, defaultNav(spec));

/** Every shown page in order, for the rail. */
export const flatOrder = (n: Nav) => SECTIONS.flatMap((s) => n.order[s]);

export function loadNav(st: Store | null, spec: NavSpec): Nav {
  try {
    return parseNav(JSON.parse(st?.getItem(NAV_KEY) ?? "null"), spec);
  } catch {
    return defaultNav(spec);
  }
}

export const saveNav = (st: Store | null, n: Nav) => (st ? writeSafe(st, NAV_KEY, JSON.stringify(n)) : false);
