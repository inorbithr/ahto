// A read-only ahto: the writes GetInfo's denied_rpcs lists are off in the UI. The public demo denies
// adding, syncing and removing repositories, the sync schedule, and adding, removing and calling functions
// (owner, 2026-11-25). Written for ahto on 2026-11-25.
import assert from "node:assert/strict";
import { test } from "node:test";
import { allowedBy, RPC } from "../src/api.ts";

test("an older server without denied_rpcs allows every write", () => {
  assert.equal(allowedBy(undefined, RPC.addRepository), true);
  assert.equal(allowedBy({} as never, RPC.callFunction), true);
});

test("the demo's list turns off exactly the writes it names", () => {
  const info = { denied_rpcs: [RPC.addRepository, RPC.addFunction, RPC.callFunction] } as never;
  assert.equal(allowedBy(info, RPC.addRepository), false);
  assert.equal(allowedBy(info, RPC.addFunction), false);
  assert.equal(allowedBy(info, RPC.callFunction), false);
  assert.equal(allowedBy(info, RPC.syncRepository), true);
});

test("the names match the full proto method names the server lists", () => {
  for (const name of Object.values(RPC)) assert.match(name, /^ahto\.(source|function|agent|settings)\.v1\.\w+Service\.\w+$/);
});
