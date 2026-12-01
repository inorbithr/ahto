import { test } from "node:test";
import assert from "node:assert/strict";
import { listKey } from "../src/listbox.ts";

test("arrows wrap around the list", () => {
  assert.deepEqual(listKey("ArrowDown", 0, 3), { kind: "move", to: 1 });
  assert.deepEqual(listKey("ArrowDown", 2, 3), { kind: "move", to: 0 });
  assert.deepEqual(listKey("ArrowUp", 0, 3), { kind: "move", to: 2 });
  assert.deepEqual(listKey("ArrowUp", 2, 3), { kind: "move", to: 1 });
  // Nothing lit yet: Down lights the first row, Up the last.
  assert.deepEqual(listKey("ArrowDown", -1, 3), { kind: "move", to: 0 });
  assert.deepEqual(listKey("ArrowUp", -1, 3), { kind: "move", to: 2 });
});

test("Home and End jump to the ends", () => {
  assert.deepEqual(listKey("Home", 2, 4), { kind: "move", to: 0 });
  assert.deepEqual(listKey("End", 0, 4), { kind: "move", to: 3 });
});

test("Enter and Space pick the lit row, and nothing when none is lit", () => {
  assert.deepEqual(listKey("Enter", 1, 3), { kind: "pick", index: 1 });
  assert.deepEqual(listKey(" ", 2, 3), { kind: "pick", index: 2 });
  assert.deepEqual(listKey("Enter", -1, 3), { kind: "none" });
  assert.deepEqual(listKey("Enter", 7, 3), { kind: "none" });
});

test("Esc closes and refocuses the button, Tab closes and lets focus go", () => {
  assert.deepEqual(listKey("Escape", 1, 3), { kind: "close", refocus: true });
  assert.deepEqual(listKey("Tab", 1, 3), { kind: "close", refocus: false });
  assert.deepEqual(listKey("Escape", -1, 0), { kind: "close", refocus: true });
  assert.deepEqual(listKey("ArrowDown", -1, 0), { kind: "none" });
  assert.deepEqual(listKey("a", 1, 3), { kind: "none" });
});
