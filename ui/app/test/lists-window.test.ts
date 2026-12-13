// The history list drawn as a window and the people table with its filter box (src/row-window.ts), and the query editor's
// `latest` callback held still (atlas/studies/0073, section D). Node cannot load .tsx, so the arithmetic is tested
// through row-window.ts and rows-matching, and the views are read as sources, as test/lazy-routes.test.ts does.
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { rowsMatching } from "../src/debug.ts";
import { bandOf } from "../src/file-windows.ts";
import { drawnRuns, FLAT, holdsBand, meanHeight, newHeights, noteHeight, OVER, OVER_STEP, syncHeights } from "../src/row-window.ts";

const read = (f: string) => readFileSync(new URL(`../src/${f}`, import.meta.url), "utf8");
const first = bandOf(1, 61, Infinity, OVER, OVER_STEP);
const size = (runs: [number, number][]) => runs.reduce((t, [a, z]) => t + z - a + 1, 0);

test("history rows draw a window of any long length, a short one draws whole", () => {
  for (const n of [FLAT + 1, 500, 1500, 20000]) assert.ok(size(drawnRuns(n, first, 0, -1)) < 90, String(n));
  assert.deepEqual(drawnRuns(FLAT, first, 0, -1), [[1, FLAT]]);
});

test("a row that has focus stays drawn when the band is elsewhere", () => {
  const far = bandOf(900, 940, Infinity, OVER, OVER_STEP);
  const runs = drawnRuns(1500, far, 4, -1); // the lit row (0 is the first) is row 5
  assert.ok(runs.some(([a, z]) => a <= 5 && 5 <= z));
  assert.ok(runs.some(([a, z]) => a <= far.from && far.to <= z));
});

test("a typed word finds a name with an accent, and the other way", () => {
  const names = ["José Álvarez", "Ann Lee", "ann  lée"];
  assert.deepEqual(rowsMatching(names, "jose", (n) => n), ["José Álvarez"]);
  assert.deepEqual(rowsMatching(names, "ÁLVAREZ", (n) => n), ["José Álvarez"]);
  assert.deepEqual(rowsMatching(names, "ann lee", (n) => n), ["Ann Lee", "ann  lée"]);
});

test("the band is held while the screen is inside it, and drawn anew on leaving", () => {
  const held = { from: 41, to: 140 };
  assert.equal(holdsBand(held, 60, 90), true);
  assert.equal(holdsBand(held, 41, 140), true);
  assert.equal(holdsBand(held, 40, 90), false); // left above
  assert.equal(holdsBand(held, 100, 141), false); // left below
  assert.equal(holdsBand(null, 1, 20), false); // none held yet, or a resize cleared it
  assert.equal(holdsBand({ from: 1, to: 100 }, -5, 20), true); // the top of the list is always inside from above
});

test("the height cache clears when the row count or the width changes, and keeps otherwise", () => {
  const h = newHeights();
  assert.equal(syncHeights(h, 100, 390), true); // first call sets up
  noteHeight(h, "a", 60);
  noteHeight(h, "b", 70);
  assert.equal(meanHeight(h), 65);
  assert.equal(syncHeights(h, 100, 390), false);
  assert.equal(h.at.size, 2);
  assert.equal(syncHeights(h, 100, 320), true); // narrower: rows wrap, every height is stale
  assert.equal(h.at.size, 0);
  assert.equal(meanHeight(h), 0);
  noteHeight(h, "a", 66);
  assert.equal(syncHeights(h, 101, 320), true); // a row came or went
  assert.equal(h.sum, 0);
});

test("a height is kept by its row key; a late change of more than 1 px replaces it", () => {
  const h = newHeights();
  noteHeight(h, "c1", 66);
  noteHeight(h, "c1", 66.8); // within a pixel: kept
  assert.equal(h.sum, 66);
  noteHeight(h, "c1", 0); // measured hidden as 0, then
  noteHeight(h, "c1", 90); // wrapped to three lines
  assert.equal(h.at.size, 1);
  assert.equal(meanHeight(h), 90);
  assert.equal(h.sum, 90);
});

test("the people filter narrows the whole list by name or account, any case", () => {
  const people = Array.from({ length: 500 }, (_, i) => ({ name: `Person ${i}`, login: i === 450 ? "octo-cat" : "" }));
  const text = (p: { name: string; login: string }) => `${p.name}\n${p.login}`;
  assert.equal(rowsMatching(people, "", text).length, 500);
  assert.equal(rowsMatching(people, " OCTO", text).length, 1);
  assert.equal(rowsMatching(people, "person 49", text).length, 11);
});

test("the windowed lists use the one window hook and the one blank row; the people table and the folder listing stay whole", () => {
  assert.doesNotMatch(read("views/lenses.tsx"), /useRowList/);
  assert.match(read("views/code-history.tsx"), /useRowList<HTMLOListElement>\(\{ n, row: COMMIT_ROW_PX/);
  assert.doesNotMatch(read("views/code.tsx"), /useRowList/);
  for (const f of ["views/debugger.tsx", "views/lenses.tsx"]) assert.doesNotMatch(read(f), /function (FilterBox|Gap)\(/, f);
  assert.match(read("row-list.tsx"), /export function FilterBox/);
});

test("the query editor gets one `latest` function, not a new one each render", () => {
  const q = read("views/query.tsx");
  assert.match(q, /const latest = useCallback\(\(\) => text\.current, \[\]\)/);
  assert.match(q, /latest=\{latest\}/);
  assert.doesNotMatch(q, /latest=\{\(\) =>/);
});

test("the hook reads a row when it enters the band, not while it stays, and rereads on a resize", () => {
  const src = read("row-window.ts");
  assert.doesNotMatch(src, /if \(h\.at\.has\(k\)\) return;/, "a seen row that re-enters the band reaches noteHeight");
  assert.match(src, /if \(!unread\(h, prev, Number\(t\.dataset\.i\), key\)\) return;/);
  assert.match(src, /\[windowed, n, width, band\.from, band\.to\]/);
  assert.match(src, /held\.current = null;\n\s+frame\.push\(\)/);
});

test("the filter follows once a frame; the lists share the one box hook", () => {
  for (const f of ["views/lenses.tsx", "views/code-history.tsx", "views/debugger.tsx"]) assert.match(read(f), /useTyped\(\)/, f);
  assert.match(read("row-list.tsx"), /useFrame<string>\(setApplied\)/);
});

test("history rows say their place when rows are left out", () => {
  const h = read("views/code-history.tsx");
  assert.match(h, /aria-setsize/);
  assert.match(h, /aria-posinset/);
  assert.match(h, /onFocus=\{focusIn\}/);
});

// Note (query.tsx): a builder change that sets text.current to the text the page already holds, while the editor holds
// other, not yet heard text, writes the same `value`, so the editor's sync effect does not run. It needs a keystroke
// frame that lands between two builder changes, and is a follow-up (PR #1638).
