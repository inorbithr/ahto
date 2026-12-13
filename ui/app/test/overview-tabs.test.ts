// The Overview's tab click (study 0073, PR 12): people are merged once per answer however many windows and
// panels read it, and a row that comes back into a drawn band has its height read again. Written for ahto on
// 2026-12-13.
import assert from "node:assert/strict";
import { test } from "node:test";
import { mergedAuthors, mergePeople, peopleFrom } from "../src/lake-data.ts";
import { panelCache } from "../src/overview-panels.ts";
import { entered, newHeights, noteHeight, unread } from "../src/row-window.ts";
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
  assert.deepEqual(mergedAuthors(a), mergePeople(peopleFrom(a)));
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

test("a re-sorted list reads the rows at the same indices: their keys are new", () => {
  const h = newHeights();
  ["k0", "k1", "k2"].forEach((k) => noteHeight(h, k, 60));
  const prev = { from: 1, to: 3 }; // the band did not move: rows 1..3 are drawn before and after
  // A sort or a filter that keeps the length: the same indices carry other keys, with other heights.
  const after = ["n0", "n1", "n2"];
  // The filter before the fix (`if (!entered(prev, i)) return;`) skipped all three: nothing entered the band.
  after.forEach((_, i) => assert.equal(entered(prev, i), false));
  after.forEach((k, i) => assert.equal(unread(h, prev, i, k), true, `${k} has no height yet`));
  for (const [i, k] of after.entries()) if (unread(h, prev, i, k)) noteHeight(h, k, 90);
  assert.equal(h.at.get("n1"), 90);
  // A key already read that stays in the band is not read again.
  assert.equal(unread(h, prev, 1, "k1"), false);
  // A seen key that left the band and came back is read, and noteHeight replaces a height that moved over 1 px.
  assert.equal(unread(h, { from: 100, to: 130 }, 1, "k1"), true);
  noteHeight(h, "k1", 75);
  assert.equal(h.at.get("k1"), 75);
});

test("a tab switch builds the tab shown and not the hidden ones; a panel is kept while its data is the same", () => {
  const panel = panelCache();
  const calls: Record<string, number> = { Overview: 0, Activity: 0, People: 0 };
  const data = { hot: [1], months: [2], people: [3] };
  const build = {
    Overview: (d: typeof data) => panel("Overview", () => (calls.Overview++, { tab: "Overview" }), [d.hot]),
    Activity: (d: typeof data) => panel("Activity", () => (calls.Activity++, { tab: "Activity" }), [d.months]),
    People: (d: typeof data) => panel("People", () => (calls.People++, { tab: "People" }), [d.people]),
  };
  const show = (tab: keyof typeof build, d = data) => build[tab](d);
  show("Overview");
  assert.deepEqual(calls, { Overview: 1, Activity: 0, People: 0 }, "hidden tabs are not built");
  show("People");
  assert.deepEqual(calls, { Overview: 1, Activity: 0, People: 1 });
  const again = show("Overview");
  assert.equal(calls.Overview, 1, "back on a tab whose data did not change: the kept panel");
  assert.equal(again, show("Overview"));
  show("Overview", { ...data, hot: [9] });
  assert.equal(calls.Overview, 2, "its data changed: built again");
  assert.equal(calls.Activity, 0, "the tab never shown was never built");
});
