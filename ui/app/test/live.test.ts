// Live updates in src/source.ts: WatchSnapshots kept open with backoff, and a move of the lake
// refreshing only the mutable lookups. A fake stream and a fake clock; no EventSource. Written for
// ahto on 2026-11-23.
import { create } from "@bufbuild/protobuf";
import assert from "node:assert/strict";
import { beforeEach, test } from "node:test";
import { WatchSnapshotsResponseSchema, type WatchSnapshotsResponse } from "../src/gen/ahto/source/v1/source_pb.ts";
import { backoffMs, clearSourceCache, commitOf, followLake, getTree, lakeMoved, sourceGeneration, subscribeSource, watchSnapshots, type Connect } from "../src/source.ts";

const REPO = "github.com/golang/example";
const C = "7f05d217867b2af52b0a28c6d1c91df97e1b5b39";
const ID = "01a208de-36ca-7b94-ab0f-c29bf892a857";
const man = (seq: number, snapshot = "480ac9"): WatchSnapshotsResponse =>
  create(WatchSnapshotsResponseSchema, { manifestSeq: BigInt(seq), repositories: [{ repo: ID, snapshot }] });

/** A stream the test drives: `send` delivers a manifest, `drop` fails it. */
function fakeStream() {
  const s = {
    opened: 0,
    closed: 0,
    send: (_: WatchSnapshotsResponse) => {},
    drop: () => {},
    connect: ((on, fail) => {
      s.opened++;
      s.send = on;
      s.drop = fail;
      return () => void s.closed++;
    }) as Connect,
  };
  return s;
}

/** A clock the test runs by hand: `waits` are the delays asked for, `fire` runs the next one. */
function fakeClock() {
  const c = {
    waits: [] as number[],
    pending: [] as (() => void)[],
    cancelled: 0,
    wait: (ms: number, then: () => void) => {
      c.waits.push(ms);
      c.pending.push(then);
      return () => {
        c.cancelled++;
        c.pending = c.pending.filter((p) => p !== then);
      };
    },
    fire: () => c.pending.shift()?.(),
  };
  return c;
}

let asked: string[] = [];
beforeEach(() => {
  asked = [];
  clearSourceCache();
  globalThis.fetch = (async (input: string | URL | Request) => {
    const url = String(input);
    asked.push(url);
    const body = url.includes("/resolve")
      ? { repo: ID, commit: C, object: "941d9c", kind: "tree", mode: "040000", path: "", snapshot: "480ac9" }
      : { commit: C, path: "", tree: "313131", entries: [] };
    return new Response(JSON.stringify(body), { status: 200, headers: { "content-type": "application/json" } });
  }) as typeof fetch;
});

test("lakeMoved: the first manifest is where the tab starts; a new seq or a new snapshot is a move", () => {
  assert.equal(lakeMoved(undefined, man(5)), false);
  assert.equal(lakeMoved(man(5), man(5)), false);
  assert.equal(lakeMoved(man(5), man(6)), true);
  assert.equal(lakeMoved(man(5), man(5, "beef")), true);
});

test("watchSnapshots: a drop reconnects after 1 s, 2 s, 4 s …; a manifest starts the backoff over; stop closes and cancels", () => {
  assert.deepEqual([0, 1, 2, 5, 9].map(backoffMs), [1000, 2000, 4000, 30_000, 30_000]);
  const s = fakeStream();
  const clock = fakeClock();
  const states: string[] = [];
  const seen: bigint[] = [];
  const stop = watchSnapshots((w) => seen.push(w.manifestSeq), { connect: s.connect, wait: clock.wait, onState: (x) => states.push(x) });
  assert.equal(s.opened, 1);
  s.send(man(5));
  s.drop();
  clock.fire();
  s.drop();
  clock.fire();
  s.drop();
  assert.deepEqual(clock.waits, [1000, 2000, 4000]);
  clock.fire();
  s.send(man(6));
  s.drop();
  assert.equal(clock.waits.at(-1), 1000, "a manifest arrived, so the next wait is 1 s again");
  assert.deepEqual(seen, [5n, 6n]);
  assert.deepEqual(states.slice(0, 2), ["live", "retrying"]);
  stop();
  assert.equal(clock.cancelled, 1, "stop cancels the pending reconnect");
  clock.fire();
  assert.equal(s.opened, 4, "nothing opens after stop");
});

test("followLake: a move forgets the refs and bumps the generation; immutable answers are kept", async () => {
  const s = fakeStream();
  const clock = fakeClock();
  let told = 0;
  const unsub = subscribeSource(() => told++);
  const moves: bigint[] = [];
  const stop = followLake((w) => moves.push(w.manifestSeq), { connect: s.connect, wait: clock.wait });
  await commitOf(REPO, "HEAD");
  await getTree(REPO, C, "");
  assert.equal(asked.length, 2);
  const gen = sourceGeneration();
  s.send(man(5));
  s.send(man(5));
  assert.equal(sourceGeneration(), gen, "the first manifest and a repeat are not moves");
  s.send(man(6));
  assert.equal(sourceGeneration(), gen + 1);
  assert.equal(told, 1);
  assert.deepEqual(moves, [6n]);
  await commitOf(REPO, "HEAD");
  await getTree(REPO, C, "");
  assert.equal(asked.length, 3, "HEAD is asked again; the tree at a commit is not");
  assert.match(asked[2], /\/resolve/);
  s.drop();
  clock.fire();
  s.send(man(6));
  assert.equal(sourceGeneration(), gen + 1, "a reconnect that finds the same manifest is not a move");
  s.send(man(7, "beef"));
  assert.equal(sourceGeneration(), gen + 2);
  stop();
  unsub();
});
