import assert from "node:assert/strict";
import { test } from "node:test";
import { timeButtonName, timeNote, timeTitle } from "../src/time-fold.ts";

test("the folded bar's title is the panel's own", () => {
  assert.equal(timeTitle("overview", false, "month"), "Commits per month");
  assert.equal(timeTitle("overview", false, "day"), "Commits per day");
  assert.equal(timeTitle("history", true, "month"), "This file in time");
  assert.equal(timeTitle("city", false, "month"), "Rebuild the city at");
});

test("a selected month is named, none says nothing", () => {
  assert.equal(timeNote(null), "");
  assert.equal(timeNote(Date.UTC(2026, 10, 1)), "Nov 2026 selected");
  assert.equal(timeNote(Date.UTC(2025, 0, 1)), "Jan 2025 selected");
});

test("the button is named for what it does and carries the selection", () => {
  assert.equal(timeButtonName(false, "Commits per month", ""), "Show commits per month");
  assert.equal(timeButtonName(true, "Commits per month", ""), "Hide commits per month");
  assert.equal(timeButtonName(false, "Commits per month", "Nov 2026 selected"), "Show commits per month, Nov 2026 selected");
});
