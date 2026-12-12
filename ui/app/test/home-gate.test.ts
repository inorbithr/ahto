// Home's gate (lake-data.ts homeGate, listedLake) and the cap on repositories read at once (mapLimit): the search
// card shows once ListRepositories has answered, not after every repository's reads (issue #1260).
import assert from "node:assert/strict";
import { test } from "node:test";
import { homeGate, listedLake, mapLimit, REPOS_AT_ONCE } from "../src/lake-data.ts";

test("homeGate: loading until the list answers, early while the reads run, board when they are done", () => {
  assert.equal(homeGate({ failed: false, listed: null, read: null }), "loading");
  assert.equal(homeGate({ failed: false, listed: 7, read: null }), "early");
  assert.equal(homeGate({ failed: false, listed: 7, read: 7 }), "board");
  assert.equal(homeGate({ failed: false, listed: 0, read: null }), "loading");
  assert.equal(homeGate({ failed: false, listed: 0, read: 0 }), "welcome");
  assert.equal(homeGate({ failed: true, listed: 7, read: null }), "failed");
  assert.equal(homeGate({ failed: true, listed: null, read: null }), "failed");
});

test("listedLake names every repository and holds no read", () => {
  const l = listedLake([{ repo: "a/b", branch: "main" }, { repo: "c/d", branch: "master" }]);
  assert.deepEqual(l.map((r) => [r.repo, r.branch, r.commit, r.months.length, r.filesTotal]), [["a/b", "main", "", 0, 0], ["c/d", "master", "", 0, 0]]);
});

test("mapLimit runs at most `limit` at once and keeps the order", async () => {
  let live = 0;
  let peak = 0;
  const out = await mapLimit([5, 1, 4, 2, 3, 6, 7], 3, async (n) => {
    live++;
    peak = Math.max(peak, live);
    await new Promise((r) => setTimeout(r, n));
    live--;
    return n * 2;
  });
  assert.deepEqual(out, [10, 2, 8, 4, 6, 12, 14]);
  assert.equal(peak, 3);
  assert.ok(REPOS_AT_ONCE >= 1);
});

test("mapLimit: empty list, limit above the count, and a failure rejects", async () => {
  assert.deepEqual(await mapLimit([], 3, async (n: number) => n), []);
  assert.deepEqual(await mapLimit([1, 2], 9, async (n) => n + 1), [2, 3]);
  await assert.rejects(mapLimit([1, 2, 3], 2, async (n) => { if (n === 2) throw new Error("x"); return n; }), /x/);
});
