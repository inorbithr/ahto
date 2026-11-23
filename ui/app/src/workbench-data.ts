// The workbench's numbers, derived on the client from what the lake answers today (GetActivity, GetTree
// walked folder by folder). Pure, so test/workbench-data.test.ts checks them. Written for ahto on 2026-11-23
// (atlas/prd/0002-ahto-ui-code-browser.md, "Developer workbench"). When the backend's ListFileStats, ListAuthors
// and GetUpkeep land (asked 2026-11-23), these become fallbacks.
import { codeLang } from "./code-highlight.ts";

/** One month of activity; `start` is the month's first day, UTC, in ms. */
export type Month = { start: number; commits: number; authors: number };

const monthStart = (ms: number) => {
  const d = new Date(ms);
  return Date.UTC(d.getUTCFullYear(), d.getUTCMonth(), 1);
};
const nextMonth = (ms: number) => {
  const d = new Date(ms);
  return Date.UTC(d.getUTCFullYear(), d.getUTCMonth() + 1, 1);
};

/** Monthly buckets as the lake gives them (only months with commits) made continuous, with empty months
 *  as zeros, from the first month to `until` (default: the last month with commits). */
export function fillMonths(buckets: { start: number; commits: number; authors: number }[], until?: number): Month[] {
  if (!buckets.length) return [];
  const by = new Map(buckets.map((b) => [monthStart(b.start), b]));
  const first = Math.min(...by.keys());
  const last = Math.max(until === undefined ? 0 : monthStart(until), ...by.keys());
  const out: Month[] = [];
  for (let m = first; m <= last; m = nextMonth(m)) {
    const b = by.get(m);
    out.push({ start: m, commits: b?.commits ?? 0, authors: b?.authors ?? 0 });
  }
  return out;
}

/** Whole months from `from` to `to`. */
export function monthsBetween(from: number, to: number): number {
  const a = new Date(from);
  const b = new Date(to);
  return Math.max(0, (b.getUTCFullYear() - a.getUTCFullYear()) * 12 + b.getUTCMonth() - a.getUTCMonth());
}

export type UpkeepState = "active" | "slowing" | "unmaintained" | "unknown";

/** Is it looked after? From the months since its last commit and the commits in the last 12 months.
 *  Active: a commit in the last 6 months. Slowing: the last one 6 to 18 months ago. Not maintained: none in
 *  18 months. The thresholds are the PRD's first cut, not a standard. */
export function upkeep(months: Month[], now: number): { state: UpkeepState; idle: number; lastYear: number; last?: number } {
  const active = months.filter((m) => m.commits > 0);
  if (!active.length) return { state: "unknown", idle: 0, lastYear: 0 };
  const last = active[active.length - 1].start;
  const idle = monthsBetween(last, now);
  const lastYear = months.filter((m) => monthsBetween(m.start, now) < 12).reduce((n, m) => n + m.commits, 0);
  return { state: idle < 6 ? "active" : idle < 18 ? "slowing" : "unmaintained", idle, lastYear, last };
}

export const UPKEEP_TEXT: Record<UpkeepState, string> = {
  active: "Maintained",
  slowing: "Slowing down",
  unmaintained: "Not maintained",
  unknown: "No history yet",
};

/** A file as the workbench counts it. From ListFileStats it carries the lake's language (go-enry) and its
 *  history counts; from the GetTree walk those are empty and 0. */
export type FileStat = { path: string; size: number; lines: number; language?: string; commits?: number; authors?: number; last?: number };

/** The file's language for counting: the lake's when it has one, else the highlighter's name, else the
 *  extension, else the file name. */
export function languageOf(path: string, lake = ""): string {
  if (lake) return lake.toLowerCase();
  const name = path.split("/").pop() ?? path;
  const lang = codeLang(name);
  if (lang) return lang;
  const dot = name.lastIndexOf(".");
  return dot > 0 ? name.slice(dot + 1).toLowerCase() : name;
}

/** The part of `path` right under `base` ("" is the root): its top folder, or the file itself. */
export function childOf(path: string, base: string): { name: string; folder: boolean } | null {
  const pre = base ? `${base}/` : "";
  if (pre && !path.startsWith(pre)) return null;
  const rest = path.slice(pre.length);
  const cut = rest.indexOf("/");
  return cut < 0 ? { name: rest, folder: false } : { name: rest.slice(0, cut), folder: true };
}

export type Group = { name: string; folder: boolean; files: number; lines: number; size: number };

/** The files under `base` summed per child folder (and each file at that level on its own), largest first. */
export function groupUnder(files: FileStat[], base: string): Group[] {
  const by = new Map<string, Group>();
  for (const f of files) {
    const c = childOf(f.path, base);
    if (!c) continue;
    const key = `${c.folder ? "d" : "f"}${c.name}`;
    const g = by.get(key) ?? { name: c.name, folder: c.folder, files: 0, lines: 0, size: 0 };
    g.files++;
    g.lines += f.lines;
    g.size += f.size;
    by.set(key, g);
  }
  return [...by.values()].sort((a, b) => b.lines - a.lines || b.size - a.size || a.name.localeCompare(b.name));
}

/** Files and lines per language, most lines first. */
export function languageMix(files: FileStat[]): { lang: string; files: number; lines: number }[] {
  const by = new Map<string, { lang: string; files: number; lines: number }>();
  for (const f of files) {
    const lang = languageOf(f.path, f.language);
    const g = by.get(lang) ?? { lang, files: 0, lines: 0 };
    g.files++;
    g.lines += f.lines;
    by.set(lang, g);
  }
  return [...by.values()].sort((a, b) => b.lines - a.lines || b.files - a.files);
}
