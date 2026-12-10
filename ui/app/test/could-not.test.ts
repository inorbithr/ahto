// The sentence a page builds around a failed read (couldNot, api.ts): one sentence, one full stop, no doubled "ahto could not".

import assert from "node:assert/strict";
import { test } from "node:test";
import { couldNot, readError } from "../src/api.ts";

test("the short internal line reads as one sentence, with no doubled 'ahto could not' and no '..'", () => {
  const out = couldNot("check this commit", readError(new Error("boom")));
  assert.equal(out, "ahto could not check this commit right now.");
  assert.equal((out.match(/ahto could not/g) ?? []).length, 1);
  assert.ok(!`${out} What the tree shows is below.`.includes(".."));
});

test("an actionable server line is kept, with exactly one full stop at the end", () => {
  const out = couldNot("check this commit", "you may not read this repository");
  assert.equal(out, "ahto could not check this commit: you may not read this repository.");
  assert.equal((out.match(/\./g) ?? []).length, 1);
});

test("a message that already ends in a full stop does not get a second one", () => {
  assert.equal(couldNot("list its feeds", "permission denied."), "ahto could not list its feeds: permission denied.");
  assert.equal(couldNot("list its feeds", "permission denied..  "), "ahto could not list its feeds: permission denied.");
});
