// Watches kept open (src/watch.ts) and what WatchSyncJobs and WatchRuns messages make of the lists
// (src/sync.ts foldJobs, src/functions.ts foldRuns). A fake stream and a fake clock; no network. Written for
// the owner's real-time ask on 2026-11-25 (atlas/prd/0002, chunk 41).
import { create } from "@bufbuild/protobuf";
import assert from "node:assert/strict";
import { test } from "node:test";
import { foldRuns, RUNS_KEPT, type FunctionRun } from "../src/functions.ts";
import { FunctionRunSchema, WatchRunsResponseSchema } from "../src/gen/ahto/function/v1/service_pb.ts";
import { SyncJobSchema, WatchSyncJobsResponseSchema, type SyncJob } from "../src/gen/ahto/source/v1/source_pb.ts";
import { foldJobs } from "../src/sync.ts";
import { keepOpen, type Connect } from "../src/watch.ts";

/** A stream the test drives: `send` delivers a message, `drop` fails it with `e`. */
function fakeStream<T>() {
  const s = {
    opened: 0,
    send: (_: T) => {},
    drop: (_?: unknown) => {},
    connect: ((on, fail) => {
      s.opened++;
      s.send = on;
      s.drop = fail;
      return () => {};
    }) as Connect<T>,
  };
  return s;
}

/** A clock the test drives: `wait` records the wait, `fire` runs what waits. */
function fakeClock() {
  let pending: (() => void) | null = null;
  const waits: number[] = [];
  return {
    waits,
    fire: () => {
      const p = pending;
      pending = null;
      p?.();
    },
    wait: (ms: number, then: () => void) => {
      waits.push(ms);
      pending = then;
      return () => void (pending = null);
    },
  };
}

test("keepOpen: a gateway without the watch (over HTTP or /ws) stops it and says so once; another drop retries with why", () => {
  for (const line of ["no route matches the path", 'no rpc has the name "source_watch_sync_jobs"']) {
    const s = fakeStream<number>();
    const clock = fakeClock();
    const states: string[] = [];
    let unserved = 0;
    keepOpen(s.connect, () => {}, { wait: clock.wait, onState: (x, e) => states.push(`${x} ${e instanceof Error ? e.message : ""}`), onUnserved: () => unserved++ });
    s.drop(new Error(line));
    assert.equal(unserved, 1);
    assert.deepEqual(clock.waits, [], "no reconnect is planned");
    assert.deepEqual(states, []);
    s.drop(new Error(line));
    assert.equal(unserved, 1, "a stopped watch hears nothing more");
  }
  const s = fakeStream<number>();
  const clock = fakeClock();
  const states: string[] = [];
  let unserved = 0;
  keepOpen(s.connect, () => {}, { wait: clock.wait, onState: (x, e) => states.push(`${x} ${e instanceof Error ? e.message : ""}`), onUnserved: () => unserved++ });
  s.drop(new Error("the stream ended"));
  assert.equal(unserved, 0);
  assert.deepEqual(clock.waits, [1000]);
  assert.deepEqual(states, ["retrying the stream ended"]);
  clock.fire();
  assert.equal(s.opened, 2);
});

test("keepOpen: without onUnserved an unserved watch keeps retrying (WatchSnapshots has no other way)", () => {
  const s = fakeStream<number>();
  const clock = fakeClock();
  keepOpen(s.connect, () => {}, { wait: clock.wait });
  s.drop(new Error("no route matches the path"));
  assert.deepEqual(clock.waits, [1000]);
});

test("keepOpen: a message after stop is not delivered", () => {
  const s = fakeStream<number>();
  const got: number[] = [];
  const stop = keepOpen(s.connect, (m) => got.push(m));
  s.send(1);
  stop();
  s.send(2);
  assert.deepEqual(got, [1]);
});

const job = (id: string, state = "running", status = ""): SyncJob =>
  create(SyncJobSchema, { id, state, result: status ? { status } : undefined });
const jobsMsg = (m: { reset?: boolean; jobs?: SyncJob[]; removed?: string[] }) => create(WatchSyncJobsResponseSchema, m);

test("foldJobs: reset replaces; a change is put in place, a new job goes first, removed ids go", () => {
  let list = foldJobs(null, jobsMsg({ reset: true, jobs: [job("b"), job("a", "done", "updated")] }));
  assert.deepEqual(list.map((j) => j.id), ["b", "a"]);
  list = foldJobs(list, jobsMsg({ jobs: [job("b", "done", "unchanged"), job("c", "queued")] }));
  assert.deepEqual(list.map((j) => `${j.id}:${j.state}`), ["c:queued", "b:done", "a:done"]);
  list = foldJobs(list, jobsMsg({ removed: ["a"] }));
  assert.deepEqual(list.map((j) => j.id), ["c", "b"]);
  list = foldJobs(list, jobsMsg({ reset: true, jobs: [job("d")] }));
  assert.deepEqual(list.map((j) => j.id), ["d"], "a reset after a reconnect is the whole list again");
  assert.deepEqual(foldJobs(null, jobsMsg({ jobs: [job("e")] })).map((j) => j.id), ["e"]);
});

const run = (id: string): FunctionRun => create(FunctionRunSchema, { id });
const runsMsg = (m: { reset?: boolean; runs?: FunctionRun[] }) => create(WatchRunsResponseSchema, m);

test("foldRuns: reset replaces (a replace starts over); a new run goes first, once, and at most RUNS_KEPT are kept", () => {
  let runs = foldRuns(null, runsMsg({ reset: true, runs: [run("2"), run("1")] }));
  runs = foldRuns(runs, runsMsg({ runs: [run("3")] }));
  assert.deepEqual(runs.map((r) => r.id), ["3", "2", "1"]);
  runs = foldRuns(runs, runsMsg({ runs: [run("3")] }));
  assert.deepEqual(runs.map((r) => r.id), ["3", "2", "1"], "a run told twice shows once");
  runs = foldRuns(runs, runsMsg({ reset: true, runs: [] }));
  assert.deepEqual(runs, []);
  for (let i = 1; i <= RUNS_KEPT + 5; i++) runs = foldRuns(runs, runsMsg({ runs: [run(String(i))] }));
  assert.equal(runs.length, RUNS_KEPT);
  assert.equal(runs[0].id, String(RUNS_KEPT + 5));
});
