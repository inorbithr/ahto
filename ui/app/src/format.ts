// Text helpers. `initials` and `bytesText` are the plain helpers (2026-11-23); `agoText` and `whenText` are ahto's own.

/** "Ada Lovelace" is "AL"; nothing is "?". */
export const initials = (name: string) =>
  name
    .split(/\s+/)
    .filter(Boolean)
    .slice(0, 2)
    .map((w) => w[0]?.toUpperCase())
    .join("") || "?";

/** A count with thousands separators: "65,304". */
export const num = (n: number) => n.toLocaleString("en");

/** "1 / 4" for a count of a total; "–" while the total is not loaded (not a number) or is 0 with a count above 0 (the count
 *  arrived before its total), so a fraction never reads "1 / 0". 0 of 0 stays "0 / 0". */
export const fractionText = (n: number, of: number | undefined | null): string =>
  of === undefined || of === null || Number.isNaN(of) || (of <= 0 && n > 0) ? "–" : `${num(n)} / ${num(of)}`;

/** A count and its noun: "1 change", "2 repositories". */
export const plural = (n: number, one: string, many = `${one}s`) => `${num(n)} ${n === 1 ? one : many}`;

/** "just now", "12 s ago", "3 min ago", "2 h ago" from epoch milliseconds. */
export function agoText(at: number, now = Date.now()): string {
  const s = Math.max(0, Math.round((now - at) / 1000));
  if (s < 5) return "just now";
  if (s < 60) return `${s} s ago`;
  if (s < 3600) return `${Math.floor(s / 60)} min ago`;
  return `${Math.floor(s / 3600)} h ago`;
}

/** "512 B", "3.4 KB", "48 KB", "1.2 MB". */
export function bytesText(n: number): string {
  if (n < 1024) return `${n} B`;
  if (n < 1 << 20) return `${(n / 1024).toFixed(n < 10_240 ? 1 : 0)} KB`;
  if (n >= 1 << 30) return `${(n / (1 << 30)).toFixed(1).replace(/\.0$/, "")} GB`;
  return `${(n / (1 << 20)).toFixed(1).replace(/\.0$/, "")} MB`;
}

/** A short duration: "0.4 s", "7.8 s", "42 s", "1 min 12 s". */
export function msText(ms: number): string {
  const s = Math.max(0, ms) / 1000;
  if (s < 9.95) return `${s.toFixed(1)} s`;
  if (s < 59.5) return `${Math.round(s)} s`;
  const m = Math.floor(Math.round(s) / 60);
  const r = Math.round(s) % 60;
  return r ? `${m} min ${r} s` : `${m} min`;
}

/** 1971-01-01 UTC in ms. A commit dated at the epoch (torvalds/linux has one at 1970-01-01T00:00:01Z) is a
 *  clock that was never set, not a date; the gateway's `MinPlausibleTS` (src/query/graph.go) is the same floor, tied by TestPlausibleFloorMatchesUI. */
const MIN_PLAUSIBLE_MS = Date.UTC(1971, 0, 1);

/** `ms` when it is a date a commit can have, else undefined: a missing, zero or epoch-day time is unknown,
 *  and the page leaves it out rather than print "Jan 1, 1970". */
export const plausibleMs = (ms: number | null | undefined): number | undefined =>
  ms !== null && ms !== undefined && Number.isFinite(ms) && ms >= MIN_PLAUSIBLE_MS ? ms : undefined;

/**
 * The p-th percentile of values by the nearest-rank method: sort ascending and take the value at rank ceil(p/100 * n), so the
 * result is always one of the values, never an interpolation. NaN for no values.
 */
export function percentile(values: readonly number[], p: number): number {
  if (!values.length) return NaN;
  const sorted = [...values].sort((a, b) => a - b);
  return sorted[Math.min(sorted.length, Math.max(1, Math.ceil((p / 100) * sorted.length))) - 1];
}

/** A date as the design writes it: Jul 28, 2023. */
export const dayText = (ms: number) =>
  new Date(ms).toLocaleDateString("en", { month: "short", day: "numeric", year: "numeric", timeZone: "UTC" });

/** `agoText` within two days, the day (2026-11-23, UTC) before that; with `clock`, the day and the minute
 *  (2026-11-23 20:13, UTC), for rows that share a day and would otherwise read as if in no order. */
export const whenText = (at: number, now = Date.now(), clock = false) =>
  now - at < 48 * 3600_000 ? agoText(at, now) : new Date(at).toISOString().slice(0, clock ? 16 : 10).replace("T", " ");

/** The hover text of a history row's time: when it landed, and when it was written if that was a minute or more
 *  before (or after), as on a reviewed change that waited; local time, as the browser shows it. */
export const whenTitle = (landed: number, written = landed) =>
  Math.abs(landed - written) < 60_000
    ? new Date(landed).toLocaleString()
    : `Landed ${new Date(landed).toLocaleString()} · written ${new Date(written).toLocaleString()}`;

/** Rows in runs of one month ("November 2026", UTC), in the order given: a list that is not strictly by
 *  date (history follows the graph, not the clock) starts a new run when the month changes, so no row
 *  moves. A row without a time joins the run before it ("Undated" when it comes first). */
export function monthRuns<T>(rows: readonly T[], at: (row: T) => number | undefined): { month: string; rows: T[] }[] {
  const runs: { month: string; rows: T[] }[] = [];
  for (const row of rows) {
    const ms = at(row);
    const month = ms === undefined ? runs.at(-1)?.month ?? "Undated" : new Date(ms).toLocaleDateString("en", { month: "long", year: "numeric", timeZone: "UTC" });
    const last = runs.at(-1);
    if (last?.month === month) last.rows.push(row);
    else runs.push({ month, rows: [row] });
  }
  return runs;
}

const FORGE_HOSTS: Record<string, string> = { github: "https://github.com/", gitlab: "https://gitlab.com/" };

/** A person's page on their forge, only when the lake knew the account (a noreply email, never a guess
 *  from a name) and the address is that forge's own; anything else is no link. */
export function profileUrl(p: { forge: string; login: string; url: string } | undefined): string | undefined {
  const host = p && FORGE_HOSTS[p.forge];
  return host && p.login && p.url.startsWith(host) && !p.url.slice(host.length).includes("?") ? p.url : undefined;
}

/** One piece of a written shortcut: keys drawn as keycaps, a mouse or trackpad gesture, or a joining word. */
export type HintPart = { keys: string } | { mouse: string } | { word: string };
const JOINERS = new Set(["or", "to", "and", "then", "·"]);

/**
 * A shortcut as written in a key list, in pieces: "⇧⌘Z" is keys, "⌘ click" is the keys ⌘ and the gesture
 * "click", "mouse back or swipe" is two gestures joined by "or", "⌥1 to ⌥9" two keys joined by "to". A gesture
 * is lowercase words (one may run over several words); anything else is keys (letters, glyphs, "Space", "Esc").
 * Shared by the canvas's key sheet and Settings' help, which draw the keys with `Keys` from context-menu.tsx (the Mac's caps).
 */
export function hintParts(combo: string): HintPart[] {
  const out: HintPart[] = [];
  for (const t of combo.trim().split(/\s+/).filter(Boolean)) {
    const last = out.at(-1);
    if (JOINERS.has(t)) out.push({ word: t });
    else if (/^[a-z][a-z-]+$/.test(t)) {
      if (last && "mouse" in last) last.mouse += ` ${t}`;
      else out.push({ mouse: t });
    } else out.push({ keys: t });
  }
  return out;
}

// The keys a typed character is on, on a Mac US keyboard, where that is not the character itself. "+" is the = key
// alone: the canvas (and most apps) zoom on = without ⇧.
const ON_KEY: Record<string, string[]> = { "+": ["="], "−": ["-"], _: ["⇧", "-"], "?": ["⇧", "/"], "⌦": ["fn", "⌫"] };

/**
 * The physical keys a written shortcut uses, named as their caps on the keyboard drawing ("⇧", "⌘", "Z", "=",
 * "Space", "↩", "←"), each once: "⇧⌘Z" is ⇧ ⌘ Z, "+ · − · 0" is = - 0, "⌘ click" is ⌘, "?" is ⇧ /.
 * Gestures and joining words use no key. Leading modifiers each are a key, as the SDK's `caps` splits them.
 */
export function boardKeys(combo: string): string[] {
  const out = new Set<string>();
  for (const p of hintParts(combo)) {
    if (!("keys" in p)) continue;
    const chars = [...p.keys];
    let i = 0;
    while (i < chars.length && /[⌃⌥⇧⌘]/.test(chars[i])) out.add(chars[i++]);
    const rest = chars.slice(i).join("");
    if (!rest) continue;
    for (const k of ON_KEY[rest] ?? [rest.length === 1 ? rest.toUpperCase() : rest]) out.add(k);
  }
  return [...out];
}

/** A text on one line: every run of white space one space, none at the ends. */
export const oneLine = (s: string) => s.replace(/\s+/g, " ").trim();

/** Text that a RegExp matches as it is: every character a pattern gives a meaning to is escaped. */
export const escapeRe = (s: string) => s.replace(/[.*+?^${}()|[\]\\/]/g, "\\$&");

/** A text's lines; a final newline does not make an empty last line. "" is no lines. */
export function textLines(text: string): string[] {
  if (!text) return [];
  const lines = text.split(/\r?\n/);
  if (lines.at(-1) === "") lines.pop();
  return lines;
}
