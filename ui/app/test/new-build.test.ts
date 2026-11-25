import assert from "node:assert/strict";
import { test } from "node:test";
import { isStaleBuild, reloadForNewBuild } from "../src/new-build.ts";

const store = () => {
  const m = new Map<string, string>();
  return { getItem: (k: string) => m.get(k) ?? null, setItem: (k: string, v: string) => void m.set(k, v) };
};

test("a missing page chunk after a deploy reads as a stale build, in Chrome, Safari and Firefox", () => {
  // The owner's error on demo.ahto.dev, 2026-11-25.
  assert.ok(isStaleBuild(new Error("Failed to fetch dynamically imported module: https://demo.ahto.dev/assets/code-history-CMQMA_38.js")));
  assert.ok(isStaleBuild(new Error("Importing a module script failed.")));
  assert.ok(isStaleBuild(new Error("error loading dynamically imported module")));
  assert.ok(!isStaleBuild(new Error("Cannot read properties of undefined (reading 'name')")));
});

test("it reloads once, then not again within a minute, so a server that is down does not loop", () => {
  const s = store();
  let reloads = 0;
  const r = () => void reloads++;
  assert.equal(reloadForNewBuild(s, 1_000_000, r), true);
  assert.equal(reloadForNewBuild(s, 1_030_000, r), false);
  assert.equal(reloads, 1);
  assert.equal(reloadForNewBuild(s, 1_061_000, r), true);
  assert.equal(reloads, 2);
});

test("with storage blocked it does not reload, and the page's own Reload card shows instead", () => {
  const blocked = { getItem: () => { throw new Error("SecurityError"); }, setItem: () => {} };
  let reloads = 0;
  assert.equal(reloadForNewBuild(blocked, 0, () => void reloads++), false);
  assert.equal(reloads, 0);
});
