// Reading a large text file a window of lines at a time (src/file-windows.ts). Written for ahto on 2026-11-30
// (atlas/studies/0027-large-file-streaming.md).
import assert from "node:assert/strict";
import { test } from "node:test";
import { type Answer, bandOf, readWindow, rowRuns, splitLines, WINDOW, Windows, windowOf, windowsIn } from "../src/file-windows.ts";

/** A GetFile with content over `file`: whole lines from `start` to `end`, at most `maxLines` lines and `maxBytes`
 *  bytes, cut where the next line would not fit, as src/source/raw.go answers. A first line over `maxBytes`
 *  answers no text and `nextStartLine` equal to `start`, as the server does today. */
function server(file: string[], maxLines = 2000, maxBytes = 256 << 10) {
  const asked: [number, number][] = [];
  const read = async (start: number, end: number): Promise<Answer> => {
    asked.push([start, end]);
    const total = file.length;
    const last = Math.min(end, total, start + maxLines - 1);
    let text = "";
    let n = start;
    for (; n <= last; n++) {
      const l = file[n - 1] + (n < total ? "\n" : "");
      if (text.length + l.length > maxBytes) break;
      text += l;
    }
    const truncated = n <= Math.min(end, total);
    return { text, totalLines: total, truncated, nextStartLine: truncated ? n : 0 };
  };
  return { read, asked };
}

const lines = (n: number, of = (i: number) => `line ${i}`) => Array.from({ length: n }, (_, i) => of(i + 1));

test("windowOf and windowsIn align windows on WINDOW lines from line 1", () => {
  assert.equal(windowOf(1), 1);
  assert.equal(windowOf(WINDOW), 1);
  assert.equal(windowOf(WINDOW + 1), WINDOW + 1);
  assert.equal(windowOf(0), 1);
  assert.deepEqual(windowsIn(1, 10, 5), [1]);
  assert.deepEqual(windowsIn(1990, 2010, 133_394), [1, 2001]);
  assert.deepEqual(windowsIn(5000, 9000, 6000), [4001]);
  assert.deepEqual(windowsIn(10, 20, 0), []);
});

test("bandOf draws 200 rows past the screen each side, moving in steps of 100", () => {
  assert.deepEqual(bandOf(1, 40, 100_000), { from: 1, to: 300 });
  assert.deepEqual(bandOf(50_000, 50_040, 100_000), { from: 49_701, to: 50_300 });
  assert.deepEqual(bandOf(50_010, 50_050, 100_000), bandOf(50_001, 50_041, 100_000), "a few rows of scroll draw nothing new");
  assert.deepEqual(bandOf(99_990, 100_030, 100_000), { from: 99_701, to: 100_000 });
  assert.deepEqual(bandOf(1, 40, 0).to, 0);
});

test("rowRuns sorts, clamps and merges the ranges to draw", () => {
  assert.deepEqual(rowRuns([[1, 300]], 100), [[1, 100]]);
  assert.deepEqual(rowRuns([[49_701, 50_300], [50_000, 50_000], [50_020, 50_020]], 133_394), [[49_701, 50_300]]);
  assert.deepEqual(rowRuns([[1, 300], [301, 301], [9000, 9000]], 133_394), [[1, 301], [9000, 9000]]);
  assert.deepEqual(rowRuns([[9000, 9000], [1, 300]], 133_394), [[1, 300], [9000, 9000]]);
  assert.deepEqual(rowRuns([[1, 300]], 0), []);
});

test("splitLines keeps `count` lines and drops a \\r that ends one", () => {
  assert.deepEqual(splitLines("a\nb\r\nc\n", 3), ["a", "b", "c"]);
  assert.deepEqual(splitLines("a\n\nb", 3), ["a", "", "b"]);
  assert.deepEqual(splitLines("a\nb\n", 1), ["a"]);
});

test("readWindow reads a short file in one answer, its last window short", async () => {
  const s = server(lines(2500));
  const first = await readWindow(s.read, 1);
  assert.equal(first.lines.length, WINDOW);
  assert.equal(first.lines[0], "line 1");
  assert.equal(first.lines[WINDOW - 1], `line ${WINDOW}`);
  assert.equal(first.total, 2500);
  const last = await readWindow(s.read, WINDOW + 1);
  assert.equal(last.lines.length, 500);
  assert.equal(last.lines.at(-1), "line 2500");
  assert.deepEqual(s.asked, [
    [1, WINDOW],
    [WINDOW + 1, 2 * WINDOW],
  ]);
});

test("readWindow joins answers cut at 256 KiB into one window", async () => {
  const s = server(lines(WINDOW, (i) => `${i}:`.padEnd(299, "x")), 2000, 256 << 10);
  const w = await readWindow(s.read, 1);
  assert.equal(w.lines.length, WINDOW);
  assert.ok(w.lines.every((l, i) => l.startsWith(`${i + 1}:`) && l.length === 299));
  assert.ok(s.asked.length > 1, "a 600 KB window takes more than one answer");
  assert.deepEqual(w.long, []);
});

test("readWindow marks a line over the cap long and reads on past it", async () => {
  const file = lines(10);
  file[3] = "y".repeat(300);
  const s = server(file, 2000, 100);
  const w = await readWindow(s.read, 1);
  assert.deepEqual(w.long, [4]);
  assert.equal(w.lines.length, 10);
  assert.equal(w.lines[3], "");
  assert.equal(w.lines[4], "line 5");
  assert.equal(w.lines[9], "line 10");
});

test("readWindow keeps a file's last line without a newline, and an empty file has no lines", async () => {
  const w = await readWindow(server(["a", "b"]).read, 1);
  assert.deepEqual(w.lines, ["a", "b"]);
  const none = await readWindow(server([]).read, 1);
  assert.deepEqual(none.lines, []);
  assert.equal(none.total, 0);
});

test("Windows asks a window once, keeps the last KEEP looked at, and says when one lands", async () => {
  const s = server(lines(30_000));
  let changed = 0;
  const ws = new Windows(s.read, () => changed++, 30_000, 2);
  ws.want([1, 1]);
  ws.want([1]);
  assert.equal(ws.line(1), undefined);
  await new Promise((r) => setTimeout(r, 0));
  assert.equal(s.asked.length, 1);
  assert.equal(changed, 1);
  assert.equal(ws.line(1), "line 1");
  ws.want([2001]);
  await new Promise((r) => setTimeout(r, 0));
  ws.get(1);
  ws.want([4001]);
  await new Promise((r) => setTimeout(r, 0));
  assert.equal(ws.line(2001), undefined, "the window looked at longest ago goes first");
  assert.equal(ws.line(1), "line 1");
  assert.equal(ws.line(4001), "line 4001");
  assert.equal(ws.total, 30_000);
});

test("Windows keeps a read's error and asks again later", async () => {
  let fail = true;
  const s = server(lines(10));
  const read = (a: number, b: number) => (fail ? Promise.reject(new Error("offline")) : s.read(a, b));
  const ws = new Windows(read, () => {});
  ws.want([1]);
  await new Promise((r) => setTimeout(r, 0));
  assert.equal(ws.error, "offline");
  fail = false;
  ws.want([1]);
  await new Promise((r) => setTimeout(r, 0));
  assert.equal(ws.error, "");
  assert.equal(ws.line(10), "line 10");
});
