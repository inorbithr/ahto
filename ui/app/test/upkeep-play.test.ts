// Upkeep while Play runs: judged at the frame, not at today. The owner saw golang/go read "Not maintained"
// while Play was in its past (2026-11-25). Written for ahto on 2026-11-25.
import assert from "node:assert/strict";
import { test } from "node:test";
import { monthsAsOf, upkeep } from "../src/workbench-data.ts";

const at = (s: string) => Date.parse(s);
// A busy history from January 2009 to November 2026, one bucket a month.
const buckets = Array.from({ length: 17 * 12 + 11 },(_, i) => ({ start: Date.UTC(2009, i, 1), commits: 40, authors: 6 }));
const now = at("2026-11-25T12:00:00Z");

test("a frame in the past is judged at the frame: maintained when it had commits", () => {
  const { months, asOf } = monthsAsOf(buckets, now, { start: Date.UTC(2012, 2, 1), end: Date.UTC(2012, 3, 1) });
  assert.equal(asOf, Date.UTC(2012, 2, 1));
  assert.equal(months.at(-1)?.start, Date.UTC(2012, 2, 1), "nothing after the frame");
  const u = upkeep(months, asOf);
  assert.equal(u.state, "active");
  assert.equal(u.idle, 0);
  assert.equal(u.lastYear, 12 * 40);
  // The bug: the same months judged at today read as idle since 2012.
  assert.equal(upkeep(months, now).state, "unmaintained");
});

test("a year frame counts its whole year and is judged at its start", () => {
  const { months, asOf } = monthsAsOf(buckets, now, { start: Date.UTC(2015, 0, 1), end: Date.UTC(2016, 0, 1) });
  assert.equal(months.at(-1)?.start, Date.UTC(2015, 11, 1));
  assert.equal(upkeep(months, asOf).state, "active");
});

test("a frame after a long quiet spell still reads as not maintained", () => {
  const quiet = [{ start: Date.UTC(2010, 0, 1), commits: 3, authors: 1 }];
  const { months, asOf } = monthsAsOf(quiet, now, { start: Date.UTC(2013, 0, 1), end: Date.UTC(2013, 1, 1) });
  assert.equal(upkeep(months, asOf).state, "unmaintained");
});

test("without Play the months run to now and are judged now", () => {
  const { months, asOf } = monthsAsOf(buckets, now, null);
  assert.equal(asOf, now);
  assert.equal(months.at(-1)?.start, Date.UTC(2026, 10, 1), "filled to this month");
  assert.equal(upkeep(months, asOf).state, "active");
});
