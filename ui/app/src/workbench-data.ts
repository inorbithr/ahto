// The workbench's numbers, derived on the client from what the lake answers today (GetActivity, GetTree
// walked folder by folder). Pure, so test/workbench-data.test.ts checks them. Written for ahto on 2026-11-23
// (atlas/prd/0002-ahto-ui-code-browser.md, "Developer workbench"). When the backend's ListFileStats, ListAuthors
// and GetUpkeep land (asked 2026-11-23), these become fallbacks.
import { codeLang } from "./code-highlight.ts";
import { renderMarkdown } from "./markdown-render.ts";

/** One bucket of activity (a year, month, day or hour); `start` is its first moment, UTC, in ms. */
export type Bucket = { start: number; commits: number; authors: number; stop?: Stop | null };
/** One month of activity; `start` is the month's first day, UTC, in ms. */
export type Month = Bucket;

/** The time bar's scales, coarsest first. All are UTC. */
export const SCALES = ["year", "month", "day", "hour"] as const;
export type Scale = (typeof SCALES)[number];

const HOUR = 3_600_000;
const DAY = 24 * HOUR;

/** The start of the `scale` bucket that holds `ms`. */
export function startOf(ms: number, scale: Scale): number {
  const d = new Date(ms);
  if (scale === "year") return Date.UTC(d.getUTCFullYear(), 0, 1);
  if (scale === "month") return Date.UTC(d.getUTCFullYear(), d.getUTCMonth(), 1);
  if (scale === "day") return Math.floor(ms / DAY) * DAY;
  return Math.floor(ms / HOUR) * HOUR;
}

/** The start of the bucket `k` buckets after the one holding `ms` (before it when `k` is negative). */
export function add(ms: number, scale: Scale, k: number): number {
  const s = startOf(ms, scale);
  const d = new Date(s);
  if (scale === "year") return Date.UTC(d.getUTCFullYear() + k, 0, 1);
  if (scale === "month") return Date.UTC(d.getUTCFullYear(), d.getUTCMonth() + k, 1);
  return s + k * (scale === "day" ? DAY : HOUR);
}

/** How many buckets the one holding `b` is after the one holding `a` (0 for the same bucket). */
export function stepsBetween(a: number, b: number, scale: Scale): number {
  const x = new Date(startOf(a, scale));
  const y = new Date(startOf(b, scale));
  if (scale === "year") return y.getUTCFullYear() - x.getUTCFullYear();
  if (scale === "month") return (y.getUTCFullYear() - x.getUTCFullYear()) * 12 + y.getUTCMonth() - x.getUTCMonth();
  return Math.round((y.getTime() - x.getTime()) / (scale === "day" ? DAY : HOUR));
}

/** A bucket's name: `2024`, `2024-03`, `2024-03-05` or `2024-03-05 14:00`, UTC. */
export function bucketText(ms: number, scale: Scale): string {
  const iso = new Date(startOf(ms, scale)).toISOString();
  if (scale === "year") return iso.slice(0, 4);
  if (scale === "month") return iso.slice(0, 7);
  if (scale === "day") return iso.slice(0, 10);
  return `${iso.slice(0, 10)} ${iso.slice(11, 16)}`;
}

/** The scale the time bar groups `scale`'s buckets by under the bars (years under months, months under days,
 *  days under hours); years group by decade. */
export const groupScale = (scale: Scale): Scale => (scale === "hour" ? "day" : scale === "day" ? "month" : "year");

/** A time range on the time bar, `from` included and `to` not, in ms. */
export type Range = { from: number; to: number };

/** The range from the bucket holding `a` to the one holding `b`, both included, in either order. */
export function rangeOf(a: number, b: number, scale: Scale): Range {
  const lo = Math.min(a, b);
  const hi = Math.max(a, b);
  return { from: startOf(lo, scale), to: add(hi, scale, 1) };
}

/** `r` widened to whole `scale` buckets (a range of days seen by the year is the years that hold them). */
export const snap = (r: Range, scale: Scale): Range => ({
  from: startOf(r.from, scale),
  to: add(r.to - 1, scale, 1),
});

/** `range` as words: `2024-03 → 2024-07`, or one bucket's name when it holds one. */
export function rangeText(range: Range, scale: Scale): string {
  const a = bucketText(range.from, scale);
  const b = bucketText(range.to - 1, scale);
  return a === b ? a : `${a} → ${b}`;
}

/** The finest scale at which `range` fits in `cap` bars, of those `scales` offers; the coarsest when none does. */
export function fitScale(range: Range, cap: number, scales: readonly Scale[] = SCALES): Scale {
  const fits = scales.filter((s) => stepsBetween(range.from, range.to - 1, s) + 1 <= cap);
  return fits.at(-1) ?? scales[0];
}

/** The time bar's axis: every `scale` bucket from the first with commits (`first`) to `last` (now, or the
 *  newest commit), one slot each, except that each long run of buckets with no commits (`gaps`, `from`
 *  included, `to` not) takes one slot. So golang/go's 1972 and 1988 commits do not leave 35 years of empty bars. */
export type Axis = { scale: Scale; first: number; last: number; gaps: Range[] };

/** How many empty buckets in a row fold into one slot on the time bar, by scale. */
export const FOLD_AT: Record<Scale, number> = { year: 3, month: 12, day: 30, hour: 48 };

/** The axis of the lake's `buckets` (only those with commits count) up to `last`, folding runs of at least
 *  `fold` empty buckets, the run up to `last` too. */
export function axisOf(buckets: Bucket[], scale: Scale, last: number, fold = FOLD_AT[scale]): Axis {
  const busy = [...new Set(buckets.filter((b) => b.commits > 0).map((b) => startOf(b.start, scale)))].sort((a, b) => a - b);
  const end = Math.max(startOf(last, scale), busy.at(-1) ?? -Infinity);
  if (!busy.length) return { scale, first: end, last: end, gaps: [] };
  const marks = busy.at(-1)! < end ? [...busy, end] : busy;
  const gaps: Range[] = [];
  for (let i = 1; i < marks.length; i++)
    if (stepsBetween(marks[i - 1], marks[i], scale) - 1 >= fold) gaps.push({ from: add(marks[i - 1], scale, 1), to: marks[i] });
  return { scale, first: busy[0], last: end, gaps };
}

/** The slot of the bucket holding `t` on `axis` (0 is `first`; negative before it); a time inside a gap is
 *  that gap's slot. */
export function slotOf(axis: Axis, t: number): number {
  const { scale } = axis;
  const s = startOf(t, scale);
  let k = stepsBetween(axis.first, s, scale);
  for (const g of axis.gaps) {
    if (s < g.from) break;
    if (s < g.to) return k - stepsBetween(g.from, s, scale);
    k -= stepsBetween(g.from, g.to, scale) - 1;
  }
  return k;
}

/** Where slot `i` of `axis` starts (a gap's slot starts at the gap); slot `i + 1`'s start is where `i` ends. */
export function slotStart(axis: Axis, i: number): number {
  const { scale } = axis;
  let t = axis.first;
  let k = 0;
  for (const g of axis.gaps) {
    const before = stepsBetween(t, g.from, scale);
    if (i < k + before) break;
    if (i === k + before) return g.from;
    k += before + 1;
    t = g.to;
  }
  return add(t, scale, i - k);
}

/** How many slots `axis` has. */
export const slotCount = (axis: Axis) => slotOf(axis, axis.last) + 1;

/** The window the bars show, as its first slot's start and how many slots: the whole axis when it fits in
 *  `cap` bars; else `cap` bars around `range` (from its start when it is wider), else ending at `anchor` (the
 *  bucket you are at, or now). Never before the axis's first slot or past its last. */
export function windowOf(o: { axis: Axis; cap: number; range?: Range | null; anchor?: number }): { from: number; n: number } {
  const { axis } = o;
  const cap = Math.max(1, Math.floor(o.cap));
  const total = slotCount(axis);
  if (total <= cap) return { from: axis.first, n: total };
  let k: number;
  if (o.range) {
    const a = slotOf(axis, o.range.from);
    const wide = slotOf(axis, o.range.to - 1) - a + 1;
    k = wide >= cap ? a : a - Math.floor((cap - wide) / 2);
  } else k = slotOf(axis, o.anchor ?? axis.last) - (cap - 1);
  return { from: slotStart(axis, Math.max(0, Math.min(total - cap, k))), n: cap };
}

/** A window that starts at the slot holding `from`, moved so that its `n` slots stay on `axis`. */
export function clampFrom(axis: Axis, from: number, n: number): number {
  return slotStart(axis, Math.max(0, Math.min(slotCount(axis) - n, slotOf(axis, from))));
}

/** A bar on the time bar: a bucket, or a run of empty buckets folded into one (`gap`). */
export type Slot = Bucket & { gap?: Range };

/** The lake's buckets (only those with commits) as `n` slots of `scale` from `from`, empty buckets as zeros
 *  and each of `gaps` as one empty slot. */
export function fillBuckets(buckets: Bucket[], scale: Scale, from: number, n: number, gaps: readonly Range[] = []): Slot[] {
  const by = new Map<number, Bucket>();
  for (const b of buckets) by.set(startOf(b.start, scale), b);
  const out: Slot[] = [];
  for (let t = startOf(from, scale); out.length < n; ) {
    const g = gaps.find((g) => t >= g.from && t < g.to);
    if (g) {
      out.push({ start: g.from, commits: 0, authors: 0, gap: g });
      t = g.to;
      continue;
    }
    const b = by.get(t);
    out.push({ start: t, commits: b?.commits ?? 0, authors: b?.authors ?? 0 });
    t = add(t, scale, 1);
  }
  return out;
}

/** A stop when playing a path through time: the newest commit of one bucket it changed in (`commit`, made at
 *  `time`), and that bucket's oldest (`first`, made at `since`); `start` is the bucket's start. */
export type Stop = { start: number; commit: string; time: number; first: string; since: number };

/** The stops of a path's history (`commits`, any order, author time in ms): one per `scale` bucket it changed
 *  in, that bucket's newest and oldest commits, oldest first. Author times need not follow the history's
 *  order (a rebase, a clock), so each bucket keeps its latest time, the first seen among equals, and its
 *  earliest, the last seen among equals (a history is read newest first). */
export function stopsOf(commits: { commit: string; time: number }[], scale: Scale = "month"): Stop[] {
  const by = new Map<number, Stop>();
  for (const c of commits) {
    if (!c.time) continue;
    const start = startOf(c.time, scale);
    const had = by.get(start);
    if (!had) by.set(start, { start, commit: c.commit, time: c.time, first: c.commit, since: c.time });
    else {
      if (c.time > had.time) Object.assign(had, { commit: c.commit, time: c.time });
      if (c.time <= had.since) Object.assign(had, { first: c.commit, since: c.time });
    }
  }
  return [...by.values()].sort((a, b) => a.start - b.start);
}

/** What stop `s`'s changes are shown against (a file page's `vs`): `prev`, the stop before it, so a bucket shows
 *  all it changed; for the first stop (or when that bucket read nothing), the parent of its oldest commit. */
export const baseFor = (prev: Stop | null | undefined, s: Stop): string => (prev ? prev.commit : `${s.first}^`);

/** A bucket's own stop, when GetActivity names its newest commit (`commit`, made at `time`) and its oldest
 *  (`first`), so a bar click or a Play step opens it with no history read; null from a gateway that does not
 *  name them (the stop is then read from the bucket's window). */
export const bucketStop = (start: number, b: { commit: string; time: number; first: string }): Stop | null =>
  b.commit ? { start, commit: b.commit, time: b.time || start, first: b.first || b.commit, since: start } : null;

/** The buckets a path changed in (GetActivity's, those with commits), as their starts, oldest first: the stops
 *  Play steps through, each read on its own when it is needed (`stopIn`), not the whole history up front. */
export const stopStarts = (buckets: readonly { start: number; commits: number }[]): number[] =>
  buckets.filter((b) => b.commits > 0).map((b) => b.start).sort((a, b) => a - b);

/** The stop to show at `start` (a bar picked on the City), as an index into `starts` (stopStarts'): that bucket,
 *  else the latest before it (the path as it stood then), else the first; -1 when there is none. */
export function startAt(starts: readonly number[], start: number): number {
  let k = -1;
  for (let i = 0; i < starts.length && starts[i] <= start; i++) k = i;
  return starts.length ? Math.max(k, 0) : -1;
}

/** The first of `starts` after `time`, as an index (`starts.length` when none is). */
export function startAfter(starts: readonly number[], time: number): number {
  const i = starts.findIndex((s) => s > time);
  return i < 0 ? starts.length : i;
}

/** Where Play goes next among `stops`, as an index (`stops.length` when it is done): within `range` when one
 *  is set, from its first stop or, when you are at one of its stops (`at`, an index), the one after it. */
export function nextStop(stops: readonly { start: number }[], at: number, range?: Range | null): number {
  if (!range) return at + 1;
  const inside = (i: number) => stops[i].start >= range.from && stops[i].start < range.to;
  if (at >= 0 && at < stops.length && inside(at)) {
    const i = at + 1;
    return i < stops.length && inside(i) ? i : stops.length;
  }
  const i = stops.findIndex((_, k) => inside(k));
  return i < 0 ? stops.length : i;
}

/** Play's speeds (the owner's "1x 2x 5x etc... to speed and fast forward", 2026-11-24). */
export const PLAY_SPEEDS = ["1", "2", "5", "10"] as const;
export type PlaySpeed = (typeof PLAY_SPEEDS)[number];
/** How long Play shows each stop at 1×, once the view there has drawn. */
export const PLAY_STEP_MS = 1500;
/** How long Play shows each stop at `speed`, after the view there has drawn. */
export const playStepMs = (speed: PlaySpeed): number => Math.round(PLAY_STEP_MS / Number(speed));
/** A speed read back from storage; anything else is 1×. */
export const playSpeedOf = (v: string | null | undefined): PlaySpeed => (PLAY_SPEEDS as readonly string[]).includes(v ?? "") ? (v as PlaySpeed) : "1";

/** Monthly buckets as the lake gives them (only months with commits) made continuous, with empty months
 *  as zeros, from the first month to `until` (default: the last month with commits). */
export function fillMonths(buckets: Bucket[], until?: number): Month[] {
  if (!buckets.length) return [];
  const starts = buckets.map((b) => startOf(b.start, "month"));
  const first = Math.min(...starts);
  const last = Math.max(until === undefined ? 0 : startOf(until, "month"), ...starts);
  return fillBuckets(buckets, "month", first, stepsBetween(first, last, "month") + 1);
}

/** The months a line chart plots: those before `asOf`'s month. The running month holds only its days so far,
 *  so a line through it dives at the right end (owner, 2026-12-01). With fewer than two whole months the
 *  running one stays and `partial` says its point is a month still running (drawn dashed, read "so far").
 *  Every per-month line goes through here: the lens charts, the repository cards and the Repositories rows. */
export function wholeMonths<T extends { start: number }>(months: T[], asOf: number): { months: T[]; partial: boolean } {
  const running = startOf(asOf, "month");
  const whole = months.filter((m) => m.start < running);
  return whole.length > 1 ? { months: whole, partial: false } : { months, partial: months.length > whole.length };
}

/** A path's months up to `asOf`, and `asOf` itself. While Play runs that is its frame: the history so far,
 *  nothing after it, judged at the frame's moment, so golang/go in 2010 reads as maintained when 2010 had
 *  commits rather than as idle since then (owner, 2026-11-25). Otherwise it is now. */
export function monthsAsOf(buckets: Bucket[], now: number, play?: { start: number; end: number } | null): { months: Month[]; asOf: number } {
  if (!play) return { months: fillMonths(buckets, now), asOf: now };
  return { months: fillMonths(buckets.filter((b) => b.start < play.end), play.start), asOf: play.start };
}

/** A heatmap row: a year, or a run of years with no commits folded into one line. */
export type YearRow = { year: number } | { from: number; to: number };

/** The heatmap's rows, oldest first: one per year that has months, with every run of `fold` or more years
 *  without a single commit folded into one row. golang/go has commits dated 1972, 1974 and 1988 (its
 *  history starts with the "hello, world" programs it came from), so without this the map is 30 empty rows. */
export function yearRows(months: Month[], fold = 2): YearRow[] {
  const busy = new Map<number, number>();
  for (const m of months) {
    const y = new Date(m.start).getUTCFullYear();
    busy.set(y, (busy.get(y) ?? 0) + m.commits);
  }
  const ys = [...busy.keys()].sort((a, b) => a - b);
  if (!ys.length) return [];
  const rows: YearRow[] = [];
  let run: number[] = [];
  const flush = () => {
    if (run.length >= fold) rows.push({ from: run[0], to: run[run.length - 1] });
    else for (const y of run) rows.push({ year: y });
    run = [];
  };
  for (let y = ys[0]; y <= ys[ys.length - 1]; y++) {
    if (busy.get(y)) {
      flush();
      rows.push({ year: y });
    } else run.push(y);
  }
  flush();
  return rows;
}

/** Whole months from `from` to `to`. */
export function monthsBetween(from: number, to: number): number {
  const a = new Date(from);
  const b = new Date(to);
  return Math.max(0, (b.getUTCFullYear() - a.getUTCFullYear()) * 12 + b.getUTCMonth() - a.getUTCMonth());
}

/** The months a trend chart draws and what it leaves out: everything before the latest run of `fold` or more
 *  empty months, when what came before it is a stray `share` (1%) of the commits or less. golang/go has 4
 *  commits dated 1972 to 1988 and 65,000 since 2008; drawn as they are, 36 flat years squash the real trend
 *  into the last third of the chart. A project that really slept keeps its whole history. `months` is
 *  continuous, as fillMonths gives it. */
export function liveMonths(
  months: Month[],
  fold = 12,
  share = 0.01,
): { months: Month[]; before: { commits: number; from: number; to: number } | null } {
  const total = months.reduce((n, m) => n + m.commits, 0);
  let cut = 0;
  let run = 0;
  let sum = 0;
  for (let i = 0; i < months.length; i++) {
    if (months[i].commits) {
      if (run >= fold && sum <= total * share) cut = i;
      run = 0;
    } else run++;
    sum += months[i].commits;
  }
  if (!cut) return { months, before: null };
  const busy = months.slice(0, cut).filter((m) => m.commits);
  return {
    months: months.slice(cut),
    before: { commits: busy.reduce((n, m) => n + m.commits, 0), from: busy[0].start, to: busy[busy.length - 1].start },
  };
}

/** Commits in the months that start in [from, to). */
export const commitsIn = (months: Month[], from: number, to: number) =>
  months.reduce((n, m) => (m.start >= from && m.start < to ? n + m.commits : n), 0);

/** Two windows of whole months to compare, `from` included and `to` not, and how to say the second. */
export type Periods = { cur: [number, number]; prev: [number, number]; label: string };

const MONTH_SHORT = (ms: number) => new Date(ms).toLocaleDateString("en", { month: "short", timeZone: "UTC" });

/** What the Overview's numbers compare against, in whole months only (a month still running would always
 *  read as a drop): all time is the last 12 complete months against the 12 before; a past year against the
 *  year before; the running year its complete months against the same months a year earlier; a past month
 *  against the month before. Null when there is nothing whole to compare (January of the running year, the
 *  running month, the future). */
export function periodsOf(year: number | null, month: number | null, now: number): Periods | null {
  const thisMonth = startOf(now, "month");
  if (month !== null) {
    const m = startOf(month, "month");
    if (m >= thisMonth) return null;
    const p = add(m, "month", -1);
    return { cur: [m, add(m, "month", 1)], prev: [p, m], label: `vs ${MONTH_SHORT(p)} ${new Date(p).getUTCFullYear()}` };
  }
  if (year === null) {
    const from = add(thisMonth, "month", -12);
    return { cur: [from, thisMonth], prev: [add(thisMonth, "month", -24), from], label: "last 12 months vs the 12 before" };
  }
  const jan = Date.UTC(year, 0, 1);
  const next = Date.UTC(year + 1, 0, 1);
  const before = Date.UTC(year - 1, 0, 1);
  if (next <= thisMonth) return { cur: [jan, next], prev: [before, jan], label: `vs ${year - 1}` };
  if (thisMonth <= jan) return null;
  const end = add(thisMonth, "month", -1);
  const span = `${MONTH_SHORT(jan)}${end > jan ? `–${MONTH_SHORT(end)}` : ""}`;
  return { cur: [jan, thisMonth], prev: [before, add(thisMonth, "month", -12)], label: `${span} vs ${span} ${year - 1}` };
}

/** "↑ 12%", "↓ 4%", "no change", "new" (from none) or "" when there is nothing to compare. */
export function deltaText(cur: number, prev: number): string {
  if (!prev) return cur ? "new" : "";
  const p = Math.round(((cur - prev) / prev) * 100);
  return p > 0 ? `↑ ${p}%` : p < 0 ? `↓ ${-p}%` : "no change";
}

export type UpkeepState = "active" | "slowing" | "unmaintained" | "unknown";

/** Months without a commit at which a path reads as slowing, and as not maintained. PRD 0002's first cut,
 *  not a standard; the upkeep pill's explanation quotes these. */
export const UPKEEP_MONTHS = { slowing: 6, unmaintained: 18 } as const;

/** Is it looked after? From the months since its last commit and the commits in the last 12 months.
 *  Active: a commit in the last 6 months. Slowing: the last one 6 to 18 months ago. Not maintained: none in
 *  18 months (UPKEEP_MONTHS). */
export function upkeep(
  months: Month[],
  now: number,
): { state: UpkeepState; idle: number; lastYear: number; total: number; last?: number } {
  const total = months.reduce((n, m) => n + m.commits, 0);
  const active = months.filter((m) => m.commits > 0);
  if (!active.length) return { state: "unknown", idle: 0, lastYear: 0, total };
  const last = active[active.length - 1].start;
  const idle = monthsBetween(last, now);
  const lastYear = months.filter((m) => monthsBetween(m.start, now) < 12).reduce((n, m) => n + m.commits, 0);
  return { state: upkeepState(idle), idle, lastYear, total, last };
}

/** The verdict for whole months without a change (UPKEEP_MONTHS); the one rule for the months counted here
 *  and for GetUpkeep's months_idle (the server counts calendar months the same way). */
export const upkeepState = (idle: number): Exclude<UpkeepState, "unknown"> =>
  idle < UPKEEP_MONTHS.slowing ? "active" : idle < UPKEEP_MONTHS.unmaintained ? "slowing" : "unmaintained";

export const UPKEEP_TEXT: Record<UpkeepState, string> = {
  active: "Maintained",
  slowing: "Slowing down",
  unmaintained: "Not maintained",
  unknown: "No history yet",
};

/** A file as the workbench counts it. From ListFileStats it carries the lake's language (go-enry) and its
 *  history counts; from the GetTree walk those are empty and 0. `role` is what the file is for, as the crawl
 *  tagged it (code, test, docs, config, build, ci, deploy, data, asset, generated, vendor, other); it is
 *  undefined from a gateway older than ahto's e9b5868. */
export type FileStat = { path: string; size: number; lines: number; language?: string; commits?: number; authors?: number; last?: number; role?: string };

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

/** Language tones, shared by City and the file tabs: Go in the design's blue, the rest set apart from it. */
const LANG_TONE: Record<string, string> = {
  go: "#3b82f6",
  gomod: "#3b82f6",
  gosum: "#3b82f6",
  markdown: "#64748b",
  html: "#0891b2",
  gotmpl: "#0891b2",
  css: "#6366f1",
  javascript: "#7c86a8",
  typescript: "#38bdf8",
  python: "#4f7fbf",
  shell: "#5b6b8c",
  yaml: "#6d6aa8",
};
export const langTone = (lang: string) => LANG_TONE[lang] ?? "#4b5563";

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

/** One commit as the Overview counts it: who, when, what it says and the paths it changed. */
export type Change = { commit: string; author: string; time: number; subject: string; paths: string[] };

/** `path` is `base` or lies under it ("" is the root). */
export const under = (path: string, base: string) => !base || path === base || path.startsWith(`${base}/`);

/** The commit changed something under `base`. Every commit is in the root, also one whose changed paths the
 *  lake has not filled yet. */
export const touches = (c: Change, base: string) => !base || c.paths.some((p) => under(p, base));

/** The file roles the crawl tags (ahto e9b5868), in the order the City offers them. */
export const ROLES = ["code", "test", "docs", "config", "build", "ci", "deploy", "data", "asset", "generated", "vendor", "other"] as const;
const ROLE_LABEL: Record<string, string> = { test: "tests", ci: "CI", asset: "assets", vendor: "vendored" };
export const roleLabel = (role: string) => ROLE_LABEL[role] ?? role;

/** The roles the files carry, each with its file count, in ROLES order (a role the UI does not know yet
 *  comes last). Empty when no file has a role: a gateway older than the roles. */
export function roleCounts(files: readonly FileStat[]): { role: string; files: number }[] {
  const n = new Map<string, number>();
  for (const f of files) if (f.role) n.set(f.role, (n.get(f.role) ?? 0) + 1);
  const rank = (r: string) => {
    const i = (ROLES as readonly string[]).indexOf(r);
    return i < 0 ? ROLES.length : i;
  };
  return [...n].map(([role, files]) => ({ role, files })).sort((a, b) => rank(a.role) - rank(b.role) || a.role.localeCompare(b.role));
}

export type FileChurn = { path: string; changes: number; last: number; owner: string };
export type AuthorChurn = { name: string; changes: number; last: number; files: number };

/** From the commits: per file under `base` its changes, last change and who changed it most (the latest
 *  of them on a tie); per person their changes there. Both most changes first. */
export function churn(changes: Change[], base = ""): { files: FileChurn[]; authors: AuthorChurn[]; commits: number } {
  const files = new Map<string, { path: string; changes: number; last: number; by: Map<string, number> }>();
  const authors = new Map<string, AuthorChurn & { touched: Set<string> }>();
  let commits = 0;
  for (const c of changes) {
    if (!touches(c, base)) continue;
    const paths = c.paths.filter((p) => under(p, base));
    commits++;
    const a = authors.get(c.author) ?? { name: c.author, changes: 0, last: 0, files: 0, touched: new Set<string>() };
    a.changes++;
    a.last = Math.max(a.last, c.time);
    for (const p of paths) {
      a.touched.add(p);
      const f = files.get(p) ?? { path: p, changes: 0, last: 0, by: new Map<string, number>() };
      f.changes++;
      f.last = Math.max(f.last, c.time);
      f.by.set(c.author, (f.by.get(c.author) ?? 0) + 1);
      files.set(p, f);
    }
    authors.set(c.author, a);
  }
  return {
    commits,
    files: [...files.values()]
      .map((f) => ({ path: f.path, changes: f.changes, last: f.last, owner: [...f.by].reduce((b, x) => (x[1] > b[1] ? x : b))[0] }))
      .sort((a, b) => b.changes - a.changes || b.last - a.last || a.path.localeCompare(b.path)),
    authors: [...authors.values()]
      .map(({ touched, ...a }) => ({ ...a, files: touched.size }))
      .sort((a, b) => b.changes - a.changes || b.last - a.last),
  };
}

/** Commits and distinct authors per month, as GetActivity gives them, from the commits under `base`. */
export function monthBuckets(changes: Change[], base = ""): { start: number; commits: number; authors: number }[] {
  const by = new Map<number, { commits: number; who: Set<string> }>();
  for (const c of changes) {
    if (!touches(c, base)) continue;
    const m = startOf(c.time, "month");
    const b = by.get(m) ?? { commits: 0, who: new Set<string>() };
    b.commits++;
    b.who.add(c.author);
    by.set(m, b);
  }
  return [...by].map(([start, b]) => ({ start, commits: b.commits, authors: b.who.size })).sort((a, b) => a.start - b.start);
}

/** One rectangle of a treemap, in the units of the box. */
export type Tile<T> = { x: number; y: number; w: number; h: number; item: T };

/** A squarified treemap (Bruls, Huizing, van Wijk 2000): the items, largest first, laid in rows along the
 *  box's shorter side, each row grown while it keeps the tiles closer to square. */
export function treemap<T>(items: { value: number; item: T }[], box: { w: number; h: number }): Tile<T>[] {
  const rest = items.filter((i) => i.value > 0).sort((a, b) => b.value - a.value);
  const total = rest.reduce((n, i) => n + i.value, 0);
  const out: Tile<T>[] = [];
  if (!total) return out;
  let { w, h } = box;
  let x = 0;
  let y = 0;
  const scale = (w * h) / total;
  const worst = (row: typeof rest, side: number) => {
    const s = row.reduce((n, i) => n + i.value, 0) * scale;
    const max = row[0].value * scale;
    const min = row[row.length - 1].value * scale;
    return Math.max((side * side * max) / (s * s), (s * s) / (side * side * min));
  };
  while (rest.length) {
    const side = Math.min(w, h);
    let n = 1;
    while (n < rest.length && worst(rest.slice(0, n + 1), side) <= worst(rest.slice(0, n), side)) n++;
    const row = rest.splice(0, n);
    const area = row.reduce((s, i) => s + i.value, 0) * scale;
    if (w >= h) {
      const cw = area / h;
      let cy = y;
      for (const i of row) {
        const ch = (i.value * scale) / cw;
        out.push({ x, y: cy, w: cw, h: ch, item: i.item });
        cy += ch;
      }
      x += cw;
      w -= cw;
    } else {
      const rh = area / w;
      let cx = x;
      for (const i of row) {
        const cw = (i.value * scale) / rh;
        out.push({ x: cx, y, w: cw, h: rh, item: i.item });
        cx += cw;
      }
      y += rh;
      h -= rh;
    }
  }
  return out;
}

/** One entry of a file's outline: what it is (pkg, func, type, var, const, class, h1…), its name and line. */
export type Symbol = { kind: string; name: string; line: number };

/** A file's outline from its text, by a few lines of patterns per language (no parser, so it stays cheap on
 *  every file): Go declarations, JS/TS and Python definitions, Makefile targets. Markdown headings (h1 to h4)
 *  are the renderer's own contents, so the Outline lists exactly the headings the page shows. A language
 *  without patterns has no outline. */
export function outlineOf(text: string, lang: string): Symbol[] {
  if (lang === "markdown") return renderMarkdown(text).toc.map((t) => ({ kind: `h${t.level}`, name: t.title, line: t.line }));
  const out: Symbol[] = [];
  const lines = text.split("\n");
  let block = ""; // Go: inside `var (`, `const (` or `type (`
  lines.forEach((raw, i) => {
    const l = raw.replace(/\r$/, "");
    const line = i + 1;
    const add = (kind: string, name: string) => out.push({ kind, name, line });
    let m: RegExpMatchArray | null;
    switch (lang) {
      case "go":
        if (block) {
          if (/^\)/.test(l)) block = "";
          else if ((m = l.match(/^\t(\w+)/)) && m[1] !== "_") add(block, m[1]);
        } else if ((m = l.match(/^package (\w+)/))) add("pkg", m[1]);
        else if ((m = l.match(/^func (?:\(\s*\w*\s*\*?(\w+)(?:\[[^\]]*\])?\s*\)\s*)?(\w+)/))) add("func", m[1] ? `${m[1]}.${m[2]}()` : `${m[2]}()`);
        else if ((m = l.match(/^(var|const|type) \($/))) block = m[1];
        else if ((m = l.match(/^(var|const|type) (\w+)/)) && m[2] !== "_") add(m[1], m[2]);
        break;
      case "javascript":
      case "typescript":
      case "jsx":
      case "tsx":
        if ((m = l.match(/^(?:export\s+)?(?:default\s+)?(?:async\s+)?function\*?\s+(\w+)/))) add("func", `${m[1]}()`);
        else if ((m = l.match(/^(?:export\s+)?(?:default\s+)?(?:abstract\s+)?class\s+(\w+)/))) add("class", m[1]);
        else if ((m = l.match(/^(?:export\s+)?(?:interface|type)\s+(\w+)/))) add("type", m[1]);
        else if ((m = l.match(/^(?:export\s+)?(?:const|let|var)\s+(\w+)/))) add("const", m[1]);
        break;
      case "python":
        if ((m = l.match(/^(\s*)(?:async\s+)?def\s+(\w+)/))) add(m[1] ? "method" : "func", `${m[2]}()`);
        else if ((m = l.match(/^class\s+(\w+)/))) add("class", m[1]);
        break;
      case "makefile":
        if ((m = l.match(/^([\w.%/-]+)\s*::?(?!=)/)) && !m[1].startsWith(".")) add("target", m[1]);
        break;
    }
  });
  return out;
}
