import assert from "node:assert/strict";
import { test } from "node:test";
import { changesOf, diffLines, foldRows, hunkNear, pairRows, type Row } from "../src/diff.ts";

/** The old and new texts a diff's rows rebuild: proof that the script is a correct one. */
function rebuild(rows: Row[], a: string[], b: string[]) {
  const old: string[] = [];
  const now: string[] = [];
  for (const r of rows) {
    if (r.kind !== "add") old.push(a[r.a! - 1]);
    if (r.kind !== "del") now.push(b[r.b! - 1]);
    if (r.kind === "same") assert.equal(a[r.a! - 1], b[r.b! - 1]);
  }
  assert.deepEqual(old, a);
  assert.deepEqual(now, b);
}

const L = (s: string) => (s ? s.split("") : []);

test("diffLines: equal, empty, added and removed texts", () => {
  const same = diffLines(L("abc"), L("abc"));
  assert.equal(same.added + same.removed, 0);
  assert.equal(same.rows.length, 3);
  const add = diffLines([], L("ab"));
  assert.deepEqual(add.rows.map((r) => r.kind), ["add", "add"]);
  assert.equal(add.added, 2);
  const del = diffLines(L("ab"), []);
  assert.deepEqual(del.rows.map((r) => r.kind), ["del", "del"]);
  assert.equal(diffLines([], []).rows.length, 0);
});

test("diffLines finds the shortest script (Myers' example: ABCABBA to CBABAC is 5 edits)", () => {
  const a = L("ABCABBA");
  const b = L("CBABAC");
  const d = diffLines(a, b);
  assert.equal(d.added + d.removed, 5);
  assert.equal(d.rough, false);
  rebuild(d.rows, a, b);
});

test("diffLines numbers lines from 1 on both sides and puts removals before additions", () => {
  const a = ["package x", "", "func A() {}", "func B() {}", "// end"];
  const b = ["package x", "", "func A() { return }", "func C() {}", "func B() {}", "// end"];
  const d = diffLines(a, b);
  rebuild(d.rows, a, b);
  assert.deepEqual(
    d.rows.map((r) => `${r.kind}:${r.a ?? "-"}:${r.b ?? "-"}`),
    ["same:1:1", "same:2:2", "del:3:-", "add:-:3", "add:-:4", "same:4:5", "same:5:6"],
  );
  assert.equal(d.added, 2);
  assert.equal(d.removed, 1);
});

test("diffLines is a correct script on random texts", () => {
  let seed = 7;
  const rand = () => ((seed = (seed * 1103515245 + 12345) & 0x7fffffff), seed / 0x7fffffff);
  for (let t = 0; t < 200; t++) {
    const a = Array.from({ length: Math.floor(rand() * 30) }, () => "abcde"[Math.floor(rand() * 5)]);
    const b = a.flatMap((x) => (rand() < 0.2 ? [] : rand() < 0.2 ? [x, "fghij"[Math.floor(rand() * 5)]] : [x]));
    const d = diffLines(a, b);
    rebuild(d.rows, a, b);
    // Never longer than deleting everything and adding everything.
    assert.ok(d.added + d.removed <= a.length + b.length);
  }
});

test("diffLines past the edit budget gives one removal and one addition, marked rough", () => {
  const a = Array.from({ length: 50 }, (_, i) => `a${i}`);
  const b = Array.from({ length: 50 }, (_, i) => `b${i}`);
  const d = diffLines(["head", ...a, "tail"], ["head", ...b, "tail"], 10);
  assert.equal(d.rough, true);
  assert.equal(d.removed, 50);
  assert.equal(d.added, 50);
  rebuild(d.rows, ["head", ...a, "tail"], ["head", ...b, "tail"]);
  assert.deepEqual([d.rows[0].kind, d.rows.at(-1)!.kind], ["same", "same"]);
});

test("diffLines on a large file with one change does near-linear work", () => {
  // Counts the work (line comparisons and diagonals), not seconds: a clock bound fails on a loaded runner.
  const lines = (n: number) => Array.from({ length: n }, (_, i) => `line ${i}`);
  const run = (n: number) => {
    const a = lines(n);
    const b = [...a];
    b[n >> 1] = "changed";
    const work = { steps: 0 };
    const d = diffLines(a, b, undefined, work);
    assert.equal(d.added, 1);
    assert.equal(d.removed, 1);
    return work.steps;
  };
  const small = run(20_000);
  const large = run(200_000);
  // Linear in the file (a few passes over it), far under the n*n a quadratic diff would take.
  assert.ok(large <= 3.5 * 200_000, `${large} steps for 200000 lines`);
  // Ten times the lines costs about ten times the steps, not a hundred times.
  assert.ok(large <= 12 * small, `${small} steps for 20000 lines, ${large} for 200000`);
});

test("diffLines work grows with the edits, not with the square of the file", () => {
  // Same file, many changes spread through it: the work follows D (the edit count), which the budget caps.
  const a = Array.from({ length: 5000 }, (_, i) => `line ${i}`);
  const b = [...a];
  for (let i = 100; i < 5000; i += 100) b[i] = `changed ${i}`;
  const work = { steps: 0 };
  const d = diffLines(a, b, undefined, work);
  assert.equal(d.rough, false);
  assert.equal(d.added, 49);
  assert.ok(work.steps < 5000 * 20, `${work.steps} steps`);
});

test("foldRows keeps three lines around each change and folds the rest", () => {
  const a = Array.from({ length: 30 }, (_, i) => `l${i}`);
  const b = [...a];
  b[15] = "x";
  const parts = foldRows(diffLines(a, b).rows);
  assert.deepEqual(parts.map((p) => `${p.kind}:${p.rows.length}`), ["gap:12", "rows:8", "gap:11"]);
  // Nothing changed: one gap.
  assert.deepEqual(foldRows(diffLines(a, a).rows).map((p) => p.kind), ["gap"]);
  // A short run between two changes stays shown.
  const c = [...a];
  c[10] = "y";
  c[16] = "z";
  assert.deepEqual(foldRows(diffLines(a, c).rows).map((p) => p.kind), ["gap", "rows", "gap"]);
  // Every row is in exactly one part, in order.
  const rows = diffLines(a, c).rows;
  assert.deepEqual(foldRows(rows).flatMap((p) => p.rows), rows);
});

test("pairRows sets each removal beside its addition", () => {
  const d = diffLines(["a", "b", "c", "d"], ["a", "B", "C", "X", "d"]);
  const p = pairRows(d.rows);
  assert.deepEqual(
    p.map((x) => `${x.left ? x.left.a : "-"}|${x.right ? x.right.b : "-"}`),
    ["1|1", "2|2", "3|3", "-|4", "4|5"],
  );
});

test("changesOf numbers each run of changed lines", () => {
  const d = diffLines(L("abcdefgh"), L("aXcdeYYh"));
  const c = changesOf(d.rows);
  assert.equal(c.count, 2);
  assert.equal(c.at[0], 0);
  assert.ok(c.at.includes(1) && c.at.includes(2));
});

test("hunkNear: the change nearest the line, with its context; null with no change", () => {
  const a = Array.from({ length: 40 }, (_, i) => `l${i + 1}`);
  const b = [...a];
  b[4] = "x5"; // change near the top
  b.splice(30, 0, "new31", "new32"); // an addition lower down
  const { rows } = diffLines(a, b);
  const near = (line: number) => hunkNear(rows, line, 1)!.filter((r) => r.kind !== "same").map((r) => r.kind + (r.b ?? r.a));
  assert.deepEqual(near(3), ["del5", "add5"]);
  assert.deepEqual(near(32), ["add31", "add32"]);
  assert.deepEqual(near(25), ["add31", "add32"]);
  assert.equal(hunkNear(diffLines(a, a).rows, 3), null);
  const gone = diffLines(["a", "b", "c"], ["a", "c"]).rows;
  assert.deepEqual(hunkNear(gone, 9, 0)!.map((r) => r.kind), ["same", "del", "same"]);
});
