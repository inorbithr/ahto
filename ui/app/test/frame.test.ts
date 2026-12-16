// The frame coalescer in src/frame.ts. Written for ahto on 2026-12-13.
import assert from "node:assert/strict";
import { test } from "node:test";
import v8 from "node:v8";
import vm from "node:vm";
import { perFrame } from "../src/frame.ts";

function clock() {
  let next = 1;
  const q = new Map<number, () => void>();
  return {
    request: (f: () => void) => (q.set(next, f), next++),
    cancel: (id: number) => void q.delete(id),
    tick: () => {
      const fs = [...q.values()];
      q.clear();
      fs.forEach((f) => f());
    },
    pending: () => q.size,
  };
}

test("perFrame: a burst applies once, with the last value, on the next frame", () => {
  const c = clock();
  const got: number[] = [];
  const f = perFrame((v: number) => got.push(v), c);
  f.push(1);
  f.push(2);
  f.push(3);
  assert.deepEqual(got, []);
  assert.equal(c.pending(), 1);
  c.tick();
  assert.deepEqual(got, [3]);
  c.tick();
  assert.deepEqual(got, [3]);
  f.push(4);
  c.tick();
  assert.deepEqual(got, [3, 4]);
});

test("perFrame: flush applies at once and leaves nothing for the frame; cancel drops the value", () => {
  const c = clock();
  const got: string[] = [];
  const f = perFrame((v: string) => got.push(v), c);
  f.push("a");
  f.flush();
  assert.deepEqual(got, ["a"]);
  assert.equal(c.pending(), 0);
  c.tick();
  assert.deepEqual(got, ["a"]);
  f.flush();
  assert.deepEqual(got, ["a"]);
  f.push("b");
  f.cancel();
  c.tick();
  assert.deepEqual(got, ["a"]);
  f.push("c");
  c.tick();
  assert.deepEqual(got, ["a", "c"]);
});

test("perFrame: a null is a value, so a leave after an enter wins", () => {
  const c = clock();
  const got: (string | null)[] = [];
  const f = perFrame((v: string | null) => got.push(v), c);
  f.push("in");
  f.push(null);
  c.tick();
  assert.deepEqual(got, [null]);
});

// Collect garbage on demand: the flag is switched on at run time, so the test needs no command-line option.
async function collect() {
  v8.setFlagsFromString("--expose-gc");
  const gc = vm.runInNewContext("gc") as () => void;
  for (let i = 0; i < 3; i++) {
    await new Promise((r) => setTimeout(r, 0));
    gc();
  }
}

test("perFrame: once applied or cancelled, the frame does not keep the value alive (a detached element would stay)", async () => {
  const c = clock();
  const f = perFrame((v: { el: object }) => void v, c);
  // Each value is made in a function of its own, so no local of this test keeps it alive.
  const push = (): WeakRef<object> => {
    const el = {};
    f.push({ el });
    return new WeakRef(el);
  };
  const applied = push();
  c.tick();
  const dropped = push();
  f.cancel();
  await collect();
  assert.equal(applied.deref(), undefined, "applied value is released");
  assert.equal(dropped.deref(), undefined, "cancelled value is released");
});

test("without requestAnimationFrame the default clock is a timer, and cancel stops it", async () => {
  assert.equal(typeof requestAnimationFrame, "undefined");
  const got: number[] = [];
  const f = perFrame((v: number) => got.push(v));
  f.push(1);
  f.push(2);
  await new Promise((r) => setTimeout(r, 40));
  assert.deepEqual(got, [2]);
  f.push(3);
  f.cancel();
  await new Promise((r) => setTimeout(r, 40));
  assert.deepEqual(got, [2]);
});
