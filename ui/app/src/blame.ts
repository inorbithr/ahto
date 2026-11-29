// What GetBlame answers, laid out per line for the code view's Blame gutter and Heat bar, and for the File
// inspector's "Line n" section. Pure: no fetch, so the tests read it directly.
import { timestampMs } from "@bufbuild/protobuf/wkt";
import type { BlameCommit, GetBlameResponse } from "./gen/ahto/source/v1/source_pb.ts";

/** One line's blame: the commit that last changed it, whether the line starts its hunk (the gutter names the
 *  commit there) or is the hunk's second line (the gutter writes the subject there), and the line's number in
 *  that commit (`from`, with `path` when the file had another name then). `heat` is 0 for the file's oldest
 *  change and 1 for its newest. */
export type BlameLine = { c: BlameCommit; first: boolean; second: boolean; from: number; path: string; heat: number };

/** When a commit was written, in epoch ms; 0 when the answer has no time. */
export const blameTime = (c: BlameCommit) => (c.authorTime ? timestampMs(c.authorTime) : 0);

/** Each commit's heat: its rank by author time among the file's commits, 0 (oldest) to 1 (newest). A rank, not
 *  the time itself, so one very old line does not wash every other line out to the same colour. */
export function heatOf(commits: BlameCommit[]): Map<string, number> {
  const times = [...new Set(commits.map(blameTime))].sort((a, b) => a - b);
  const rank = new Map(times.map((t, i) => [t, times.length > 1 ? i / (times.length - 1) : 1]));
  return new Map(commits.map((c) => [c.commit, rank.get(blameTime(c)) ?? 0]));
}

/** The blame per line: index `n - 1` holds line n. A line no hunk covers (an answer cut short) is undefined. */
export function blameLines(b: GetBlameResponse): (BlameLine | undefined)[] {
  const by = new Map(b.commits.map((c) => [c.commit, c]));
  const heat = heatOf(b.commits);
  const out: (BlameLine | undefined)[] = new Array(Math.max(0, b.totalLines));
  for (const h of b.hunks) {
    const c = by.get(h.commit);
    if (!c) continue;
    for (let i = 0; i < h.lines; i++)
      out[h.line - 1 + i] = { c, first: i === 0, second: i === 1, from: h.originalLine + i, path: h.path, heat: heat.get(c.commit) ?? 0 };
  }
  return out;
}

/** The distinct commits that last changed lines `from`..`to`, newest first, with how many of those lines each
 *  changed: the File inspector's "Who last changed these lines". */
export function blameRange(lines: (BlameLine | undefined)[], from: number, to: number): { c: BlameCommit; lines: number }[] {
  const seen = new Map<string, { c: BlameCommit; lines: number }>();
  for (let n = from; n <= to; n++) {
    const l = lines[n - 1];
    if (!l) continue;
    const s = seen.get(l.c.commit);
    if (s) s.lines++;
    else seen.set(l.c.commit, { c: l.c, lines: 1 });
  }
  return [...seen.values()].sort((a, b) => blameTime(b.c) - blameTime(a.c));
}

/** The Heat bar's colour for `heat`: one hue, faint for the oldest change and strong for the newest. The hue is
 *  the frame's `--brand-amber`, which is set for light and dark; there is no `--tone-amber` token. */
export const heatTone = (heat: number) => `color-mix(in oklab, var(--brand-amber) ${Math.round(12 + heat * 76)}%, transparent)`;
