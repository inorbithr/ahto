// A text file too large to read whole, read a window of lines at a time (atlas/studies/0027-large-file-streaming.md).
// GetFile with content answers whole lines, at most 2000 or 256 KiB per answer; a window is WINDOW lines from
// a line aligned on WINDOW, joined from as many answers as it takes. The file page keeps the last KEEP windows
// of a file, so scrolling back is instant and a 100 MB file never sits in the tab. Written for ahto on 2026-11-30.

/** Lines in a window: GetFile's own cap, so a window of short lines is one answer. */
export const WINDOW = 2000;
/** Windows kept per file. */
export const KEEP = 8;

/** The first line of the window that holds `line` (lines from 1). */
export const windowOf = (line: number) => Math.floor((Math.max(1, line) - 1) / WINDOW) * WINDOW + 1;

/** The windows that hold lines `from` to `to`, of a file of `total` lines. */
export function windowsIn(from: number, to: number, total: number): number[] {
  const out: number[] = [];
  for (let s = windowOf(from), last = Math.min(to, total); s <= last; s += WINDOW) out.push(s);
  return out;
}

/** Rows drawn above and below the screen, and the step the drawn band moves by, so scrolling draws again only
 *  every STEP rows. */
export const BAND = 200;
export const STEP = 100;

/** The lines to draw while lines `first` to `last` are on the screen: `band` more each side (BAND), on `step`
 *  lines (STEP). A short list of tall rows asks for a smaller band and step (row-window.ts). */
export function bandOf(first: number, last: number, total: number, band = BAND, step = STEP): { from: number; to: number } {
  return {
    from: Math.max(1, Math.floor((first - band - 1) / step) * step + 1),
    to: Math.min(total, Math.ceil((last + band) / step) * step),
  };
}

/** Line ranges, inside 1 to `total`, sorted and merged where they touch: the runs of rows to draw, with spacers
 *  between them. */
export function rowRuns(ranges: [number, number][], total: number): [number, number][] {
  const out: [number, number][] = [];
  const sorted = ranges
    .map(([a, b]): [number, number] => [Math.max(1, a), Math.min(total, b)])
    .filter(([a, b]) => a <= b)
    .sort((x, y) => x[0] - y[0]);
  for (const [a, b] of sorted) {
    const last = out.at(-1);
    if (last && a <= last[1] + 1) last[1] = Math.max(last[1], b);
    else out.push([a, b]);
  }
  return out;
}

/** What GetFile with content answers, the fields a window needs. */
export type Answer = { text: string; totalLines: number; truncated: boolean; nextStartLine: number };
/** Reads lines `start` to `end` (inclusive) of one file. */
export type Read = (start: number, end: number) => Promise<Answer>;
/** Lines `start` on of a file of `total` lines. `long` lists the lines one answer cannot hold (a single line over
 *  256 KiB, as a minified bundle has): they are "" in `lines`, and only the download has them. */
export type Window = { start: number; lines: string[]; long: number[]; total: number };

/** The first `count` lines of an answer's text: each line but the file's last ends with "\n", and "\r\n" ends
 *  a line as textLines (format.ts) reads it. */
export function splitLines(text: string, count: number): string[] {
  return text
    .split("\n")
    .slice(0, count)
    .map((l) => (l.endsWith("\r") ? l.slice(0, -1) : l));
}

/** The window from line `start`, read on from each cut answer's `nextStartLine`. An answer that stops before its
 *  first line (that line alone is over the cap) marks the line long and reads on from the next. */
export async function readWindow(read: Read, start: number): Promise<Window> {
  const lines: string[] = [];
  const long: number[] = [];
  const end = start + WINDOW - 1;
  let total = 0;
  // Every answer moves `at` on by a line at least, so this ends within WINDOW answers.
  for (let at = start; at <= end; ) {
    const r = await read(at, end);
    total = r.totalLines;
    const stop = Math.min(end, total);
    if (at > stop) break;
    if (!r.truncated) {
      lines.push(...splitLines(r.text, stop - at + 1));
      break;
    }
    if (r.nextStartLine <= at) {
      long.push(at);
      lines.push("");
      at++;
    } else {
      lines.push(...splitLines(r.text, r.nextStartLine - at));
      at = r.nextStartLine;
    }
    if (at > stop) break;
  }
  return { start, lines, long, total };
}

/** One file's windows: the last KEEP read, each asked once while it is on its way. `changed` runs when a window
 *  lands or a read fails, for the page to draw again. `total` starts as the lake's count of the file's lines and
 *  becomes GetFile's once a window lands. */
export class Windows {
  total: number;
  error = "";
  private kept = new Map<number, Window>();
  private asked = new Set<number>();
  private read: Read;
  private changed: () => void;
  private keep: number;

  constructor(read: Read, changed: () => void, total = 0, keep = KEEP) {
    this.read = read;
    this.changed = changed;
    this.total = total;
    this.keep = keep;
  }

  /** The window from `start` when it is here; looking at it keeps it longest. */
  get(start: number): Window | undefined {
    const w = this.kept.get(start);
    if (w) this.kept.delete(start), this.kept.set(start, w);
    return w;
  }

  /** Line `n`, or undefined while its window is on its way. */
  line(n: number): string | undefined {
    const w = this.kept.get(windowOf(n));
    return w?.lines[n - w.start];
  }

  /** Whether line `n` is too long for one answer. */
  long(n: number): boolean {
    return !!this.kept.get(windowOf(n))?.long.includes(n);
  }

  /** Ask for the windows from `starts` not here or on their way; the ones here are kept longest. */
  want(starts: number[]) {
    for (const s of starts) {
      if (this.get(s) || this.asked.has(s)) continue;
      this.asked.add(s);
      readWindow(this.read, s).then(
        (w) => {
          this.asked.delete(s);
          this.kept.set(s, w);
          this.total = w.total;
          this.error = "";
          while (this.kept.size > this.keep) this.kept.delete(this.kept.keys().next().value!);
          this.changed();
        },
        (e: unknown) => {
          this.asked.delete(s);
          this.error = e instanceof Error ? e.message : String(e);
          this.changed();
        },
      );
    }
  }
}
