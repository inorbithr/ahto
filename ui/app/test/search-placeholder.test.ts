// Home's search placeholder (#1478, item 10): the whole sentence on a wide screen, a short whole phrase on a phone.
import assert from "node:assert/strict";
import { test } from "node:test";
import { searchPlaceholder } from "../src/search.ts";

test("a wide screen keeps the full sentence", () => {
  assert.equal(searchPlaceholder(false), "Search files, people and repositories, or ask a question");
});

test("a phone gets a short phrase that fits a 390 px field whole", () => {
  const short = searchPlaceholder(true);
  assert.equal(short, "Search the lake");
  assert.ok(short.length <= 24, "short enough for the field at phone width");
});
