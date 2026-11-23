// The text helpers in src/format.ts. Written for ahto on 2026-11-23.
import assert from "node:assert/strict";
import { test } from "node:test";
import { agoText, initials } from "../src/format.ts";

test("initials: two words, one word, nothing", () => {
  assert.equal(initials("Nevio Vesic"), "NV");
  assert.equal(initials("ahto"), "A");
  assert.equal(initials("  "), "?");
});

test("agoText: just now, seconds, minutes, hours", () => {
  const now = 1_000_000_000;
  assert.equal(agoText(now - 2_000, now), "just now");
  assert.equal(agoText(now - 12_000, now), "12 s ago");
  assert.equal(agoText(now - 180_000, now), "3 min ago");
  assert.equal(agoText(now - 7_200_000, now), "2 h ago");
  assert.equal(agoText(now + 5_000, now), "just now");
});
