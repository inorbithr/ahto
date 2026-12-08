import { test } from "node:test";
import assert from "node:assert/strict";
import { modeOf } from "../src/agents.ts";

test("with an agent to ask, the card opens on Agent", () => {
  assert.equal(modeOf(true, "", ""), "agent");
});

test("with no agent to ask, the card opens on Search", () => {
  assert.equal(modeOf(false, "", ""), "search");
});

test("the address wins over the last used side, which wins over the default", () => {
  assert.equal(modeOf(true, "sql", "search"), "sql");
  assert.equal(modeOf(true, "", "search"), "search");
  assert.equal(modeOf(false, "", "sql"), "sql");
});

test("Agent is never chosen where it cannot be asked, and a bad value is ignored", () => {
  assert.equal(modeOf(false, "agent", ""), "search");
  assert.equal(modeOf(false, "", "agent"), "search");
  assert.equal(modeOf(true, "nope", "also"), "agent");
});
