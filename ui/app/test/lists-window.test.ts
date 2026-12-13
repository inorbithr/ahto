// The history list drawn as a window and the people table with its filter box (src/row-window.ts), and the query editor's
// `latest` callback held still (atlas/studies/0073, section D). Node cannot load .tsx, so the arithmetic is tested
// through row-window.ts and rows-matching, and the views are read as sources, as test/lazy-routes.test.ts does.
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { rowsMatching } from "../src/debug.ts";
import { bandOf } from "../src/file-windows.ts";
import { drawnRuns, FLAT, OVER, OVER_STEP } from "../src/row-window.ts";

const read = (f: string) => readFileSync(new URL(`../src/${f}`, import.meta.url), "utf8");
const first = bandOf(1, 61, Infinity, OVER, OVER_STEP);
const size = (runs: [number, number][]) => runs.reduce((t, [a, z]) => t + z - a + 1, 0);

test("1,500 history rows draw a window, a short one draws whole", () => {
  for (const n of [1500]) assert.ok(size(drawnRuns(n, first, 0, -1)) < 90, String(n));
  assert.deepEqual(drawnRuns(FLAT, first, 0, -1), [[1, FLAT]]);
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

test("a row's height is read once, when it first enters the band, not on every render", () => {
  const src = read("row-window.ts");
  assert.match(src, /if \(h\.at\.has\(i\)\) return;/);
  assert.match(src, /\[windowed, n, band\.from, band\.to\]/);
});

test("the band is held while the viewport is inside it", () => {
  const src = read("row-window.ts");
  assert.match(src, /held\.current/);
  assert.match(src, /last <= h\.to/);
});
