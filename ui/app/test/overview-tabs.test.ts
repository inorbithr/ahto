// The Overview's tab click (study 0073, PR 12): people are merged once per answer however many windows and
// panels read it, and a row that comes back into a drawn band has its height read again. Written for ahto on
// 2026-12-13.
import assert from "node:assert/strict";
import { test } from "node:test";
import { mergedAuthors, peopleFrom } from "../src/lake-data.ts";
import { entered, meanHeight, newHeights, noteHeight } from "../src/row-window.ts";
import type { AuthorsAnswer } from "../src/source.ts";

const answer = (n: number): AuthorsAnswer => ({
  authors: Array.from({ length: n }, (_, i) => ({ name: `Person ${i % 40}`, email: `p${i % 40}@example.test`, commits: i + 1 })),
  total: n,
});

test("one ListAuthors answer is merged once however many readers ask for it", () => {
  const a = answer(300);
  const first = mergedAuthors(a);
  assert.equal(first.length, 40, "rows with one email and name are one person");
  // The Overview's window, the inspector and the search all hold the kept answer: the same merge comes back.
  assert.equal(mergedAuthors(a), first);
  assert.equal(mergedAuthors(a), first);
  // The merge is the one peopleFrom + mergePeople made before: same people, same order, same commit sums.
  const other = answer(300);
  assert.deepEqual(mergedAuthors(other), first);
  assert.notEqual(mergedAuthors(other), first, "another answer is merged on its own");
  assert.equal(
    first.reduce((n, p) => n + p.commits, 0),
    peopleFrom(a).reduce((n, p) => n + p.commits, 0),
    "no commit is lost in the merge",
  );
});

test("a row entering the band is read; a row that stays in it is not", () => {
  const prev = { from: 11, to: 40 }; // rows 11..40 drawn, data-i 10..39
  assert.equal(entered(null, 12), true, "nothing drawn before: every row is new");
  assert.equal(entered(prev, 10), false);
  assert.equal(entered(prev, 39), false);
  assert.equal(entered(prev, 9), true, "above the old band");
  assert.equal(entered(prev, 40), true, "below the old band");
});

test("a seen row that left the band and came back with another height is replaced", () => {
  const h = newHeights();
  const rows = ["k0", "k1", "k2"];
  rows.forEach((k) => noteHeight(h, k, 60));
  assert.equal(meanHeight(h), 60);
  // The band moved on and back; k1 wrapped to three lines meanwhile. The effect no longer skips a seen key,
  // so noteHeight sees it, and replaces it (it differs by more than 1 px).
  const prev = { from: 100, to: 130 };
  for (const [i, k] of rows.entries()) if (entered(prev, i)) noteHeight(h, k, k === "k1" ? 90 : 60.4);
  assert.equal(h.at.get("k1"), 90);
  assert.equal(h.at.get("k0"), 60, "within a pixel: kept");
  assert.equal(h.sum, 60 + 90 + 60);
});
