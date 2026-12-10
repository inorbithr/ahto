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

// The pages that wrap a failed read: each composes one sentence, in the short internal case and the actionable one.
import { compareNote, gatewayDownImpact, READ_FAILED, type Update } from "../src/api.ts";
import { tapNote } from "../src/agent-tap.ts";
import { tablesNote } from "../src/query-data.ts";

const oneSentence = (s: string) => {
  assert.ok(!s.includes(".."), s);
  assert.equal((s.match(/ahto could not/gi) ?? []).length, 1, s);
  assert.ok(s.endsWith("."), s);
};

test("agent tap: the three notes read as one sentence; a permission error keeps its refusal", () => {
  const refusal = "This gateway does not allow reading agent traffic.";
  for (const [what, short] of [
    ["read agent traffic", "ahto could not read agent traffic right now."],
    ["read agent efficiency", "ahto could not read agent efficiency right now."],
    ["read this turn", "ahto could not read this turn right now."],
  ]) {
    const out = tapNote(READ_FAILED, what, refusal)!;
    assert.equal(out, short);
    oneSentence(out);
  }
  assert.equal(tapNote("bad filter.", "read this turn", refusal), "ahto could not read this turn: bad filter.");
  assert.equal(tapNote("permission denied", "read this turn", refusal), refusal);
  assert.equal(tapNote(null, "read this turn", refusal), null);
});

test("about: the update check names one sentence for each way it fails", () => {
  const u = (p: Partial<Update>): Update => ({ current: "abc", latest: "", latest_time: "", update_available: false, known: false, install: "", checked_time: "", error: "", ...p });
  assert.equal(compareNote(u({ error: READ_FAILED }))!, "ahto could not compare versions right now. Press Check for updates to try again.");
  assert.equal(compareNote(u({ error: "github said 403." }))!, "ahto could not compare versions: github said 403. Press Check for updates to try again.");
  assert.equal(compareNote(u({ current: "dev" }))!, "ahto could not compare versions: this is a development build with no commit stamped in.");
  assert.equal(compareNote(u({}))!, "ahto could not compare versions: the running commit is not known.");
  assert.equal(compareNote(u({ known: true })), null);
  oneSentence(couldNot("check for updates", READ_FAILED));
  assert.equal(couldNot("check for updates", "the update check is off"), "ahto could not check for updates: the update check is off.");
});

test("query: the lake's tables note is one sentence", () => {
  assert.equal(tablesNote(READ_FAILED), "ahto could not read the lake's tables right now.");
  oneSentence(tablesNote(READ_FAILED));
  assert.equal(tablesNote("no such lake."), "ahto could not read the lake's tables: no such lake.");
});

test("notifications: the gateway-down impact is two sentences with no doubled 'could not'", () => {
  const tail = " It is tried again by itself; if it stays down, check that ahto is running.";
  assert.equal(gatewayDownImpact(READ_FAILED), `ahto could not reach the gateway right now.${tail}`);
  assert.equal(gatewayDownImpact("connection refused."), `ahto could not reach the gateway: connection refused.${tail}`);
  assert.ok(!gatewayDownImpact(READ_FAILED).includes(".."));
});
