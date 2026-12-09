import { test } from "node:test";
import assert from "node:assert/strict";
import { askUsed, availabilityOf, modeOf } from "../src/agents.ts";

const agent = (ready: boolean) => ({ name: "a", enabled: ready, ready, reason: "" }) as never;
const base = { pub: false, info: true, loading: false, error: null, denied: false, name: "a" };

test("with an agent to ask, the card opens on Agent", () => {
  assert.equal(modeOf(true, "", ""), "agent");
});

test("with no agent to ask, the card opens on Search", () => {
  assert.equal(modeOf(false, "", ""), "search");
});

test("while it is still being read there is no default yet, so no wrong side is drawn", () => {
  assert.equal(modeOf(null, "", ""), null);
  assert.equal(modeOf(null, "agent", ""), null);
  assert.equal(modeOf(null, "", "agent"), null);
});

test("a side that does not depend on an agent shows at once", () => {
  assert.equal(modeOf(null, "sql", ""), "sql");
  assert.equal(modeOf(null, "", "search"), "search");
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

test("once the person has typed or focused, the answer of that moment is kept and the side is never swapped", () => {
  assert.equal(askUsed(undefined, null), null);
  assert.equal(askUsed(undefined, true), true);
  // focused while Search was shown (false): a later "an agent is ready" does not move them to Agent
  assert.equal(askUsed(false, true), false);
  assert.equal(modeOf(askUsed(false, true), "", ""), "search");
  // focused on Agent: the agent going off does not swap the side either
  assert.equal(modeOf(askUsed(true, false), "", ""), "agent");
});

test("one helper says whether an agent can be asked: null while unread, else ready and allowed", () => {
  assert.equal(availabilityOf({ ...base, pub: null, list: null }).canAsk, null);
  assert.equal(availabilityOf({ ...base, info: false, list: null }).canAsk, null);
  assert.equal(availabilityOf({ ...base, loading: true, list: null }).canAsk, null);
  assert.equal(availabilityOf({ ...base, pub: true, list: null }).canAsk, false);
  const on = availabilityOf({ ...base, list: { agents: [agent(true)], default_agent: "a" } as never });
  assert.equal(on.canAsk, true);
  assert.equal(on.ready.length, 1);
  assert.equal(availabilityOf({ ...base, list: { agents: [agent(false)], default_agent: "a" } as never }).canAsk, false);
  const denied = availabilityOf({ ...base, denied: true, list: { agents: [agent(true)], default_agent: "a" } as never });
  assert.equal(denied.canAsk, false);
  assert.match(denied.why, /does not let this browser/);
  assert.match(availabilityOf({ ...base, pub: true, list: null }).why, /public server/);
});
