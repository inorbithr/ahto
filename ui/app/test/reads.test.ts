// The reads-in-flight count in src/api.ts and Play's speeds in src/workbench-data.ts: the time bar holds each
// stop until the view there has drawn, then for the speed's time. Written for the owner's "1x 2x 5x etc... to
// speed and fast forward" on 2026-11-24.
import assert from "node:assert/strict";
import { test } from "node:test";
import { readsInFlight, readsSettled, trackRead } from "../src/api.ts";
import { PLAY_SPEEDS, PLAY_STEP_MS, playSpeedOf, playStepMs } from "../src/workbench-data.ts";

const later = (ms: number) => new Promise((r) => setTimeout(r, ms));

/** A read the test ends: `end()` resolves it, `fail()` rejects it. */
function read() {
  let end!: () => void;
  let fail!: () => void;
  const p = new Promise<void>((res, rej) => ((end = res), (fail = () => rej(new Error("no")))));
  return { p: trackRead(p).catch(() => {}), end, fail };
}

test("trackRead counts a read until it settles, failed or not", async () => {
  const a = read();
  const b = read();
  assert.equal(readsInFlight(), 2);
  a.end();
  await a.p;
  assert.equal(readsInFlight(), 1);
  b.fail();
  await b.p;
  assert.equal(readsInFlight(), 0);
});

test("readsSettled waits for every read and a quiet spell, so a read that starts the next is not a pause", async () => {
  const t0 = Date.now();
  const first = read();
  let settled = false;
  const s = readsSettled(60, 5_000).then(() => (settled = true));
  await later(20);
  assert.equal(settled, false, "a read is in flight");
  first.end();
  await first.p;
  // The next read starts within the quiet spell (a tree, then its stats).
  await later(20);
  const second = read();
  await later(100);
  assert.equal(settled, false, "the second read holds it");
  second.end();
  await s;
  assert.ok(Date.now() - t0 >= 60 + 140, "settled only a quiet spell after the last read");
});

test("readsSettled resolves at once-ish when nothing reads, at its cap, and on abort", async () => {
  let t = Date.now();
  await readsSettled(30, 5_000);
  assert.ok(Date.now() - t < 500);
  const stuck = read();
  t = Date.now();
  await readsSettled(30, 120);
  assert.ok(Date.now() - t >= 110, "the cap ends a wait on a read that never ends");
  const ctl = new AbortController();
  const s = readsSettled(30, 5_000, ctl.signal);
  ctl.abort();
  await s;
  const gone = new AbortController();
  gone.abort();
  await readsSettled(30, 5_000, gone.signal);
  stuck.end();
  await stuck.p;
});

test("Play's speeds: 1× is the old step, faster ones divide it, anything stored that is not a speed is 1×", () => {
  assert.deepEqual([...PLAY_SPEEDS], ["1", "2", "5", "10"]);
  assert.equal(playStepMs("1"), PLAY_STEP_MS);
  assert.equal(playStepMs("2"), 750);
  assert.equal(playStepMs("5"), 300);
  assert.equal(playStepMs("10"), 150);
  assert.equal(playSpeedOf("5"), "5");
  for (const v of [null, undefined, "", "3", "1x", "10 "]) assert.equal(playSpeedOf(v), "1");
});
