// The one scroll cue's rule (#1478): which edges of a sideways scroller have more past them.
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { cueName, cueSides } from "../src/scroll-cue.ts";

test("a row that fits shows no cue", () => {
  assert.deepEqual(cueSides(0, 300, 300), { left: false, right: false });
  assert.deepEqual(cueSides(0, 301, 300), { left: false, right: false }, "one pixel is rounding");
  assert.equal(cueName(cueSides(0, 0, 0)), "");
});

test("at the start only the end side has more; in the middle both; at the end only the start side", () => {
  assert.deepEqual(cueSides(0, 730, 390), { left: false, right: true });
  assert.deepEqual(cueSides(100, 730, 390), { left: true, right: true });
  assert.deepEqual(cueSides(340, 730, 390), { left: true, right: false });
  assert.deepEqual(cueSides(339.5, 730, 390), { left: true, right: false }, "a fractional end counts as the end");
});

test("a right to left row counts from the right: scrollLeft is 0 there, then negative", () => {
  assert.deepEqual(cueSides(0, 730, 390, true), { left: true, right: false });
  assert.deepEqual(cueSides(-100, 730, 390, true), { left: true, right: true });
  assert.deepEqual(cueSides(-340, 730, 390, true), { left: false, right: true });
});

test("the attribute names the sides", () => {
  assert.equal(cueName({ left: true, right: true }), "both");
  assert.equal(cueName({ left: true, right: false }), "left");
  assert.equal(cueName({ left: false, right: true }), "right");
  assert.equal(cueName({ left: false, right: false }), "");
});

test("the tab bars, the Settings switcher and the Advisories table go through ScrollStrip", () => {
  const read = (f: string) => readFileSync(new URL(`../src/${f}`, import.meta.url), "utf8");
  assert.match(read("parts.tsx"), /<ScrollStrip as="nav" aria-label=\{label\}/);
  assert.match(read("views/settings.tsx"), /<ScrollStrip as="ul" keep=/);
  assert.match(read("views/security-advisories.tsx"), /<ScrollStrip /);
  assert.match(read("styles.css"), /\.scroll-cue\[data-cue\]/);
});
