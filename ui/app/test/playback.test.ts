import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import assert from "node:assert/strict";
import { test } from "node:test";
import { StreamTimeLapseResponseSchema, TimeLapseChangeSchema, type StreamTimeLapseResponse } from "../src/gen/ahto/source/v1/source_pb.ts";
import { entriesAt, filesAfter, forgetFeeds, LapseBuffer, lapseFeed, nextStep, playingAt, filesUnder, type LapseConnect } from "../src/playback.ts";

const JAN = Date.UTC(2024, 0, 1);
const FEB = Date.UTC(2024, 1, 1);
const MAR = Date.UTC(2024, 2, 1);

type Ch = [path: string, status: string, size?: number, lines?: number];
const msg = (frame: number, frames: number, start: number, commit: string, changes: Ch[], o: { frameEnd?: boolean; done?: boolean } = {}) =>
  create(StreamTimeLapseResponseSchema, {
    start: timestampFromMs(start),
    commit,
    commits: 1n,
    authors: 1n,
    frame: BigInt(frame),
    frames: BigInt(frames),
    frameEnd: o.frameEnd ?? true,
    done: o.done ?? false,
    changes: changes.map(([path, status, size, lines]) =>
      create(TimeLapseChangeSchema, {
        path,
        status,
        size: size === undefined ? undefined : BigInt(size),
        lines: lines === undefined ? undefined : BigInt(lines),
        language: path.endsWith(".go") ? "Go" : "",
      }),
    ),
  });

/** Jan adds two files, Feb changes one under docs/, Mar deletes main.go, the done message closes. */
const sample = (): StreamTimeLapseResponse[] => [
  msg(1, 3, JAN, "c1", [["main.go", "A", 100, 10], ["src/a.go", "A", 50, 5]]),
  msg(2, 3, FEB, "c2", [["docs/x.md", "A", 20, 2]]),
  msg(3, 3, MAR, "c3", [["main.go", "D"]]),
  create(StreamTimeLapseResponseSchema, { frame: 0n, frames: 3n, done: true }),
];

const buffered = (ms = sample()) => {
  const b = new LapseBuffer();
  for (const m of ms) b.add(m);
  return b;
};

test("LapseBuffer keeps whole frames, joins a bucket sent in parts, ignores repeats and the frame-0 done", () => {
  const b = new LapseBuffer();
  assert.equal(b.add(msg(1, 2, JAN, "c1", [["a", "A", 1, 1]], { frameEnd: false })), false);
  assert.equal(b.frames.length, 0, "half a bucket is never shown");
  assert.equal(b.add(msg(1, 2, JAN, "c1", [["b", "A", 2, 2]])), true);
  assert.deepEqual(
    b.frames[0].changes.map((c) => c.path),
    ["a", "b"],
  );
  assert.equal(b.add(msg(1, 2, JAN, "c1", [["c", "A"]])), false, "a frame already whole is not taken again");
  assert.equal(b.frames[0].changes.length, 2);
  b.add(msg(2, 2, FEB, "c2", [["a", "D"]]));
  assert.equal(b.done, false);
  assert.equal(b.add(create(StreamTimeLapseResponseSchema, { frame: 0n, frames: 2n, done: true })), false);
  assert.equal(b.done, true);
  assert.equal(b.total, 2);
  assert.deepEqual(
    b.frames.map((f) => [f.index, f.start, f.commit]),
    [
      [0, JAN, "c1"],
      [1, FEB, "c2"],
    ],
  );
});

test("filesAfter applies frames in order, deletes on D, and carries on from an earlier result without changing it", () => {
  const b = buffered();
  const f0 = filesAfter(b.frames, 0);
  assert.deepEqual([...f0.keys()].sort(), ["main.go", "src/a.go"]);
  assert.deepEqual(f0.get("main.go"), { path: "main.go", size: 100, lines: 10, language: "Go", role: undefined });
  assert.equal(f0.get("main.go")?.commits, undefined, "no history counts are made up");
  const f2 = filesAfter(b.frames, 2, { index: 0, files: f0 });
  assert.deepEqual([...f2.keys()].sort(), ["docs/x.md", "src/a.go"]);
  assert.equal(f0.size, 2, "the earlier frame's files are left as they were");
  assert.deepEqual([...filesAfter(b.frames, 1, { index: 2, files: f2 }).keys()].sort(), ["docs/x.md", "main.go", "src/a.go"], "going back rebuilds");
});

test("entriesAt lists a folder's folders and files as GetTree would, and null for a folder with nothing under it", () => {
  const files = filesAfter(buffered().frames, 1);
  const root = entriesAt(files, "")!;
  assert.deepEqual(
    root.map((e) => [e.kind, e.name, e.path]).sort(),
    [
      ["file", "main.go", "main.go"],
      ["tree", "docs", "docs"],
      ["tree", "src", "src"],
    ],
  );
  const a = entriesAt(files, "src")![0];
  assert.deepEqual([a.kind, a.name, a.path, a.size, a.lines, a.language], ["file", "a.go", "src/a.go", 50n, 5n, "Go"]);
  assert.equal(entriesAt(files, "src"), entriesAt(files, "src"), "made once per frame");
  assert.equal(entriesAt(files, "vendor"), null);
  assert.equal(entriesAt(filesAfter(buffered().frames, 2), "")!.some((e) => e.name === "main.go"), false);
});

test("nextStep stops only at frames that touch the path, after a time, inside a range; waits for frames still coming", () => {
  const b = buffered();
  assert.equal(nextStep(b, 0, ""), 0);
  assert.equal(nextStep(b, 1, "docs"), 1);
  assert.equal(nextStep(b, 2, "docs"), "end");
  assert.equal(nextStep(b, 0, "src"), 0);
  assert.equal(nextStep(b, 1, "src"), "end");
  assert.equal(nextStep(b, 0, "", { after: JAN }), 1, "the bucket already shown is not shown again");
  assert.equal(nextStep(b, 0, "", { range: { from: FEB, to: MAR } }), 1);
  assert.equal(nextStep(b, 2, "", { range: { from: FEB, to: MAR } }), "end", "a frame past the range ends it");
  const coming = buffered(sample().slice(0, 2));
  assert.equal(nextStep(coming, 2, ""), "wait");
  assert.equal(nextStep(coming, 1, "src"), "wait", "not the end until the stream says so");
});

test("playingAt says the frame's commit, bucket and files; filesUnder narrows them to a folder", () => {
  const b = buffered();
  const files = filesAfter(b.frames, 1);
  const p = playingAt(b, 1, "month", files);
  assert.deepEqual([p.commit, p.start, p.end, p.index, p.frames], ["c2", FEB, MAR, 1, 3]);
  assert.deepEqual(
    filesUnder(p, "src").map((f) => f.path),
    ["src/a.go"],
  );
  assert.equal(filesUnder(p, "").length, 3);
});

test("lapseFeed reads once per key, keeps the last two, and drops a failed or short one so the next Play reads again", async () => {
  forgetFeeds();
  let reads = 0;
  const ok: LapseConnect = async (lapse, tell) => {
    reads++;
    for (const m of sample()) if (lapse.add(m)) tell();
  };
  const a = lapseFeed("a", ok);
  await new Promise((r) => setTimeout(r, 0));
  assert.equal(a.lapse.frames.length, 3);
  assert.equal(a.lapse.done, true);
  assert.equal(a.error, null);
  assert.equal(lapseFeed("a", ok), a);
  assert.equal(reads, 1);

  let heard = 0;
  const short: LapseConnect = async (lapse, tell) => {
    reads++;
    if (lapse.add(sample()[0])) tell();
  };
  const s = lapseFeed("s", short);
  s.listen(() => heard++);
  await new Promise((r) => setTimeout(r, 0));
  assert.match(s.error ?? "", /ended before its last frame/);
  assert.ok(heard >= 1, "a listener hears the failure");
  assert.notEqual(lapseFeed("s", ok), s, "a failed TimeLapse is read again");

  let aborted = false;
  const hang: LapseConnect = (_lapse, _tell, signal) => new Promise((r) => signal.addEventListener("abort", () => ((aborted = true), r()), { once: true }));
  lapseFeed("h", hang); // kept: s, h (a, the oldest used, is dropped)
  lapseFeed("x", ok); // kept: h, x
  assert.equal(aborted, false);
  lapseFeed("y", ok); // kept: x, y
  assert.equal(aborted, true, "the oldest kept stream is stopped");
  forgetFeeds();
});
