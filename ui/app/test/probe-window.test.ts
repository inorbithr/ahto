// The Debugger's probe list drawn as a window of its rows (src/row-window.ts, ProbeTable in src/views/debugger.tsx).
// Written for ahto on 2026-12-12 (atlas/studies/0073, follow-up "a windowed probe list"). Node cannot load .tsx, so
// the table's arithmetic lives in row-window.ts and is tested here; the browser run is in the pull request.
import assert from "node:assert/strict";
import { test } from "node:test";
import { bandOf } from "../src/file-windows.ts";
import { ariaRowCount, ariaRowIndex, drawnRuns, FLAT, OVER, OVER_STEP, pageOf, rowKey } from "../src/row-window.ts";

const first = bandOf(1, 61, Infinity, OVER, OVER_STEP);
const size = (runs: [number, number][]) => runs.reduce((t, [a, z]) => t + z - a + 1, 0);

test("500 probes draw a window of rows, not all of them", () => {
  const runs = drawnRuns(500, first, 0, -1);
  assert.deepEqual(runs, [[1, 75]]);
  assert.ok(size(runs) < 120);
});

test("the lit row and the open row far from the screen are drawn too, with gaps between", () => {
  assert.deepEqual(drawnRuns(500, first, 299, 399), [[1, 75], [300, 300], [400, 400]]);
});

test("a list of FLAT rows or fewer is drawn whole and carries no row counts", () => {
  assert.deepEqual(drawnRuns(FLAT, first, 0, -1), [[1, FLAT]]);
  assert.equal(ariaRowCount(FLAT), undefined);
  assert.equal(ariaRowIndex(3, FLAT), undefined);
});

test("aria-rowcount is all the rows, the header included, and aria-rowindex a row's place in them", () => {
  assert.equal(ariaRowCount(500), 501);
  assert.equal(ariaRowIndex(0, 500), 2);
  assert.equal(ariaRowIndex(499, 500), 501);
});

test("the keys reach every row: Page Down steps to row 500, End jumps there, the ends do not wrap", () => {
  const page = pageOf(844, 53);
  let at = 0;
  let presses = 0;
  while (at < 499) {
    at = rowKey("PageDown", at, 500, page)!;
    presses++;
  }
  assert.equal(at, 499);
  assert.ok(presses <= Math.ceil(500 / page));
  assert.equal(rowKey("End", 0, 500, page), 499);
  assert.equal(rowKey("Home", 499, 500, page), 0);
  assert.equal(rowKey("ArrowDown", 499, 500, page), 499);
  assert.equal(rowKey("ArrowUp", 0, 500, page), 0);
  assert.equal(rowKey("a", 3, 500, page), null);
  assert.equal(rowKey("End", 0, 0, page), null);
  // The lit row is always drawn, so the row a key lands on can take focus.
  assert.ok(drawnRuns(500, first, 499, -1).some(([a, z]) => a <= 500 && 500 <= z));
});
