// Play through time without reloading the page: the repository's TimeLapse (StreamTimeLapse, read once over
// the tab's stream) gives, per bucket, every path that changed and its size, lines, language and role after
// it. Applying the frames in order gives the files at each bucket's newest commit, so the tree, the folder
// listing, the City and the Overview redraw from it in place: the address and `here` stay put and nothing
// is read again per stop. Written for the owner's "when I hit play … I am not seeing PAGE RELOADING but
// actually using ws sse … to stream" on 2026-11-24 (atlas/prd/0002, chunk 40).
import { create } from "@bufbuild/protobuf";
import { timestampMs } from "@bufbuild/protobuf/wkt";
import { createContext, useContext } from "react";
import { TreeEntrySchema, type StreamTimeLapseResponse, type TimeLapseChange, type TreeEntry } from "./gen/ahto/source/v1/source_pb.ts";
import { add, under, type FileStat, type Range, type Scale } from "./workbench-data.ts";
import { ArrowStreamReader } from "./arrow-ipc.ts";
import { readError } from "./api.ts";

/** One path a frame changed: A added, D deleted by the bucket's end, anything else modified. */
export type LapseChange = { path: string; status: string; size: number; lines: number; language: string; role: string };
/** One bucket with changes: `index` from 0, `start` its start (ms), `commit` its newest commit. */
export type LapseFrame = { index: number; start: number; commit: string; commits: number; authors: number; changes: LapseChange[] };

const changeOf = (c: TimeLapseChange): LapseChange => ({
  path: c.path,
  status: c.status,
  size: c.size === undefined ? 0 : Number(c.size),
  lines: c.lines === undefined ? 0 : Number(c.lines),
  language: c.language,
  role: c.role,
});

/** The frames as they arrive. A bucket with many changes comes in parts (`frameEnd` on its last); a frame is
 *  kept once it is whole, so a reader never sees half a bucket. */
export class LapseBuffer {
  frames: LapseFrame[] = [];
  /** How many frames the stream will send (0 before the first). */
  total = 0;
  done = false;
  private part: LapseFrame | null = null;

  /** Takes one message; true when it completed a frame. */
  add(m: StreamTimeLapseResponse): boolean {
    if (m.done) this.done = true;
    const index = Number(m.frame) - 1;
    if (index < 0) return false;
    this.total = Math.max(this.total, Number(m.frames));
    if (index < this.frames.length) return false; // a frame already whole
    if (!this.part || this.part.index !== index)
      this.part = {
        index,
        start: m.start ? timestampMs(m.start) : 0,
        commit: m.commit,
        commits: Number(m.commits),
        authors: Number(m.authors),
        changes: [],
      };
    for (const c of m.changes) this.part.changes.push(changeOf(c));
    if (!m.frameEnd) return false;
    const f = this.part;
    this.part = null;
    return this.put(f);
  }

  /** Takes one whole frame (the Arrow form assembles them); true when it was the next one. */
  put(f: LapseFrame, total = 0): boolean {
    this.total = Math.max(this.total, total);
    if (f.index !== this.frames.length) return false; // a repeat
    this.frames.push(f);
    return true;
  }
}

/** The time-lapse in the Arrow form (StreamTimeLapse with "format":"arrow" on /ws, ahto d82f3b9): a JSON
 *  message per bucket with its counts and no changes, then binary frames that together are one Arrow IPC
 *  stream with a row per change (columns bucket, path, status, size, lines, language, role). Every bucket's
 *  message comes before the batch that holds its rows, and batches end at bucket ends, so when a batch has
 *  been read every bucket up to its last is whole. Solgo by month: 168 KB against 486 KB of JSON. */
export class ArrowLapse {
  private reader = new ArrowStreamReader();
  private pending = new Map<number, LapseFrame>();
  private total = 0;
  private heard = false;
  private to: LapseBuffer;
  constructor(to: LapseBuffer) {
    this.to = to;
  }

  /** A bucket's message; its rows come in a later batch. True when frames were completed. A message in the JSON
   *  form (changes in it, a part, or the last) goes straight to the buffer after the buckets before it: a
   *  gateway that does not know the format answers that way. */
  bucket(m: StreamTimeLapseResponse): boolean {
    if (m.changes.length || !m.frameEnd || m.done) {
      const told = this.flush();
      return this.to.add(m) || told;
    }
    const n = Number(m.frame);
    if (n < 1) return false;
    this.total = Math.max(this.total, Number(m.frames));
    this.pending.set(n, { index: n - 1, start: m.start ? timestampMs(m.start) : 0, commit: m.commit, commits: Number(m.commits), authors: Number(m.authors), changes: [] });
    return false;
  }

  /** The next bytes of the Arrow stream. True when they completed frames. */
  bytes(b: Uint8Array): boolean {
    this.heard = true;
    const batches = this.reader.push(b);
    if (!batches.length) return false;
    let upto = 0;
    for (const { length, columns: c } of batches) {
      const { bucket, path, status, size, lines, language, role } = c;
      if (!bucket || !path || !status) throw new Error("The time-lapse's Arrow rows have no bucket, path or status column.");
      for (let i = 0; i < length; i++) {
        const f = this.pending.get(bucket[i] as number);
        if (!f) throw new Error(`The time-lapse sent rows for bucket ${bucket[i]} before that bucket.`);
        upto = Math.max(upto, f.index + 1);
        f.changes.push({
          path: path[i] as string,
          status: status[i] as string,
          size: (size?.[i] as number | null) ?? 0,
          lines: (lines?.[i] as number | null) ?? 0,
          language: (language?.[i] as string | null) ?? "",
          role: (role?.[i] as string | null) ?? "",
        });
      }
    }
    return this.flush(upto);
  }

  /** The stream's end: the buckets left had no rows. */
  end(): boolean {
    if (this.heard && !this.reader.ended) throw new Error("The time-lapse's Arrow stream ended before its end-of-stream marker.");
    const told = this.flush();
    this.to.done = true;
    return told;
  }

  /** Puts the pending buckets up to number `upto` (all by default) in order: a batch holds the rows of whole
   *  buckets in order, so the buckets up to its last are whole, the ones with no rows among them too. */
  private flush(upto = Infinity): boolean {
    let told = false;
    for (const n of [...this.pending.keys()].sort((a, b) => a - b)) {
      if (n > upto) break;
      told = this.to.put(this.pending.get(n)!, this.total) || told;
      this.pending.delete(n);
    }
    return told;
  }
}

/** The files at a frame, by path. The history counts (commits, authors, last) are not in the stream, so they
 *  stay undefined rather than made up. */
export type PlayFiles = Map<string, FileStat>;

/** Applies one frame to `files` in place. */
export function applyFrame(files: PlayFiles, f: LapseFrame) {
  for (const c of f.changes)
    if (c.status === "D") files.delete(c.path);
    else files.set(c.path, { path: c.path, size: c.size, lines: c.lines, language: c.language || undefined, role: c.role || undefined });
}

/** The files after frame `upto`, carried on from `from` (the files after frame `from.index`) when that is not
 *  past it; `from` is never changed. */
export function filesAfter(frames: LapseFrame[], upto: number, from?: { index: number; files: PlayFiles } | null): PlayFiles {
  const start = from && from.index <= upto ? from : null;
  const files: PlayFiles = new Map(start?.files);
  for (let i = start ? start.index + 1 : 0; i <= upto && i < frames.length; i++) applyFrame(files, frames[i]);
  return files;
}

type Folder = { folders: Set<string>; files: FileStat[]; entries?: TreeEntry[] };
const folderIndex = new WeakMap<PlayFiles, Map<string, Folder>>();

/** A folder's entries at a frame as GetTree gives them (folders "tree", files "file"), unsorted; null when no
 *  file lies under it then. The folders of a frame are indexed once, its entries made when first asked. */
export function entriesAt(files: PlayFiles, dir: string): TreeEntry[] | null {
  let index = folderIndex.get(files);
  if (!index) {
    index = new Map();
    const folder = (p: string) => {
      let f = index!.get(p);
      if (!f) index!.set(p, (f = { folders: new Set(), files: [] }));
      return f;
    };
    folder("");
    for (const f of files.values()) {
      const parts = f.path.split("/");
      let parent = "";
      for (let i = 0; i < parts.length - 1; i++) {
        folder(parent).folders.add(parts[i]);
        parent = parent ? `${parent}/${parts[i]}` : parts[i];
      }
      folder(parent).files.push(f);
    }
    folderIndex.set(files, index);
  }
  const f = index.get(dir);
  if (!f) return null;
  f.entries ??= [
    ...[...f.folders].map((name) => create(TreeEntrySchema, { name, path: dir ? `${dir}/${name}` : name, kind: "tree" })),
    ...f.files.map((x) =>
      create(TreeEntrySchema, {
        name: x.path.slice(x.path.lastIndexOf("/") + 1),
        path: x.path,
        kind: "file",
        size: BigInt(x.size),
        lines: BigInt(x.lines),
        language: x.language ?? "",
        role: x.role ?? "",
      }),
    ),
  ];
  return f.entries;
}

/** The next frame Play stops at, from frame `from` on: one that changed something under `path`, starting after
 *  `after` (ms) when given, and inside `range` when given. "wait" while the frames that would say have not
 *  arrived yet; "end" when there is none. */
export function nextStep(
  lapse: { frames: LapseFrame[]; done: boolean },
  from: number,
  path: string,
  o: { range?: Range | null; after?: number | null } = {},
): number | "wait" | "end" {
  for (let i = Math.max(0, from); i < lapse.frames.length; i++) {
    const f = lapse.frames[i];
    if (o.range && f.start >= o.range.to) return "end";
    if (o.range && f.start < o.range.from) continue;
    if (o.after != null && f.start <= o.after) continue;
    if (!path || f.changes.some((c) => under(c.path, path))) return i;
  }
  return lapse.done ? "end" : "wait";
}

/** What Play shows now: the frame's commit and bucket, and the whole repository's files after it. */
export type Playing = { commit: string; start: number; end: number; scale: Scale; index: number; frames: number; files: PlayFiles };

export function playingAt(lapse: { frames: LapseFrame[]; total: number }, index: number, scale: Scale, files: PlayFiles): Playing {
  const f = lapse.frames[index];
  return { commit: f.commit, start: f.start, end: add(f.start, scale, 1), scale, index, frames: lapse.total, files };
}

/** The files under `path` at the frame Play shows, as the lenses count them. */
export const filesUnder = (p: Playing, path: string): FileStat[] => [...p.files.values()].filter((f) => under(f.path, path));

/** Play's frame for the views under the workbench; null when not playing (the views read the lake). */
export const PlayContext = createContext<Playing | null>(null);
export const usePlay = () => useContext(PlayContext);

// ── The stream, read once per repository, commit and scale ──────────────────

/** Reads a TimeLapse: calls `on` per message, settles when it ends. */
export type LapseConnect = (lapse: LapseBuffer, tell: () => void, signal: AbortSignal) => Promise<void>;

/** A TimeLapse being read: its frames so far, its error, and a way to hear about new frames. */
export type LapseFeed = { lapse: LapseBuffer; error: string | null; listen: (on: () => void) => () => void };

type Feed = LapseFeed & { ctl: AbortController };
const feeds = new Map<string, Feed>();
/** The TimeLapses kept: Play again, or at the scale just left, starts at once. */
export const FEEDS_KEPT = 2;

/** The TimeLapse for `key`, read once with `connect` and kept (the last FEEDS_KEPT); a failed one is dropped so
 *  the next Play reads it again. */
export function lapseFeed(key: string, connect: LapseConnect): LapseFeed {
  const had = feeds.get(key);
  if (had) {
    feeds.delete(key);
    feeds.set(key, had); // the newest used is the last dropped
    return had;
  }
  const listeners = new Set<() => void>();
  const ctl = new AbortController();
  const feed: Feed = {
    lapse: new LapseBuffer(),
    error: null,
    ctl,
    listen: (on) => {
      listeners.add(on);
      return () => listeners.delete(on);
    },
  };
  // A copy: a listener that listens again while told (Play waiting for the next frame) is told next time.
  const tell = () => [...listeners].forEach((on) => on());
  const fail = (why: string) => {
    if (ctl.signal.aborted) return;
    feed.error = why;
    if (feeds.get(key) === feed) feeds.delete(key);
    tell();
  };
  connect(feed.lapse, tell, ctl.signal).then(
    () => (feed.lapse.done ? tell() : fail("The time-lapse stream ended before its last frame.")),
    (e: unknown) => fail(readError(e)),
  );
  feeds.set(key, feed);
  while (feeds.size > FEEDS_KEPT) {
    const [oldest, f] = feeds.entries().next().value!;
    f.ctl.abort();
    feeds.delete(oldest);
  }
  return feed;
}

/** Drops every kept TimeLapse (the lake moved, or a test). */
export function forgetFeeds() {
  for (const f of feeds.values()) f.ctl.abort();
  feeds.clear();
}
