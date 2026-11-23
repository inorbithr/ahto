// The text helpers in src/format.ts. Written for ahto on 2026-11-23.
import assert from "node:assert/strict";
import { test } from "node:test";
import { agoText, bytesText, initials, textLines, whenText } from "../src/format.ts";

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

test("bytesText: bytes, kilobytes with one decimal under 10 KB, megabytes", () => {
  assert.equal(bytesText(1425), "1.4 KB");
  assert.equal(bytesText(44), "44 B");
  assert.equal(bytesText(49_152), "48 KB");
  assert.equal(bytesText(1 << 20), "1 MB");
});

test("whenText: ago within two days, the day after", () => {
  const now = Date.UTC(2026, 10, 23, 12);
  assert.equal(whenText(now - 3 * 3600_000, now), "3 h ago");
  assert.equal(whenText(Date.UTC(2026, 9, 1), now), "2026-10-01");
});

test("textLines: a final newline makes no empty line; CRLF is split too", () => {
  assert.deepEqual(textLines(""), []);
  assert.deepEqual(textLines("a\nb\n"), ["a", "b"]);
  assert.deepEqual(textLines("a\r\nb"), ["a", "b"]);
  assert.deepEqual(textLines("\n"), [""]);
});
