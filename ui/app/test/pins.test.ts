import { test } from "node:test";
import assert from "node:assert/strict";
import { homeRepos, pinsOf, toggled } from "../src/pins.ts";

test("pinsOf reads a JSON list of names and nothing else", () => {
  assert.deepEqual(pinsOf(null), []);
  assert.deepEqual(pinsOf(""), []);
  assert.deepEqual(pinsOf("not json"), []);
  assert.deepEqual(pinsOf('{"a":1}'), []);
  assert.deepEqual(pinsOf('["a", 2, "", "b", "a"]'), ["a", "b"]);
});

test("toggled pins last and lets go", () => {
  assert.deepEqual(toggled([], "a"), ["a"]);
  assert.deepEqual(toggled(["a"], "b"), ["a", "b"]);
  assert.deepEqual(toggled(["a", "b"], "a"), ["b"]);
});

test("homeRepos puts the pins first, in pin order, then fills", () => {
  const all = ["r1", "r2", "r3", "r4", "r5"].map((repo) => ({ repo }));
  const names = (xs: { repo: string }[]) => xs.map((x) => x.repo);
  assert.deepEqual(names(homeRepos(all, [], 3)), ["r1", "r2", "r3"]);
  assert.deepEqual(names(homeRepos(all, ["r5"], 3)), ["r5", "r1", "r2"]);
  assert.deepEqual(names(homeRepos(all, ["r4", "r2"], 3)), ["r4", "r2", "r1"]);
  // A pin of a repository that is gone is left out; more pins than the fill all show.
  assert.deepEqual(names(homeRepos(all, ["gone", "r3"], 3)), ["r3", "r1", "r2"]);
  assert.deepEqual(names(homeRepos(all, ["r5", "r4", "r3", "r2"], 3)), ["r5", "r4", "r3", "r2"]);
});
