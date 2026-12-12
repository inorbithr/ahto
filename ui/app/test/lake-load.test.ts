// The lake's preloader (lake-data.ts LakeLoad, repoDone, timeLeft; format.ts msText): it follows each read as it
// starts and ends, and says the time left only from what was measured (the last load's time), never a guess.
import assert from "node:assert/strict";
import { test } from "node:test";
import { msText } from "../src/format.ts";
import { LakeLoad, repoDone, STEPS, timeLeft, type RepoLake } from "../src/lake-data.ts";

/** A clock the test moves by hand. */
function clock(start = 1_000) {
  let t = start;
  return { now: () => t, go: (ms: number) => (t += ms) };
}
const repos = [
  { name: "go", defaultBranch: "refs/heads/master" },
  { name: "linux", defaultBranch: "refs/heads/master" },
];
const read = (x: string) => Promise.resolve(x);
const lakeOf = (repo: string, files: number): RepoLake => ({
  repo,
  branch: "master",
  format: "sha1",
  commit: "c",
  months: [{ start: 0, commits: 4, authors: 2 }],
  people: [{ name: "a", email: "", commits: 4 }],
  filesTotal: files,
  bytes: 0,
  lines: 0,
  folders: 0,
  top: [],
  latest: [],
});

test("LakeLoad follows each read: listed, started, ended, failed, finished", async () => {
  const c = clock();
  const load = new LakeLoad({}, c.now);
  const seen: number[] = [];
  load.subscribe(() => seen.push(c.now()));
  const first = load.snapshot();
  assert.equal(first.listed, undefined);
  assert.deepEqual(first.repos, []);

  c.go(500);
  load.listed(repos);
  assert.equal(load.snapshot().listed, 1_500);
  assert.deepEqual(load.snapshot().repos.map((r) => r.repo), ["go", "linux"]);
  assert.notEqual(load.snapshot(), first, "a new snapshot when something happened");
  const same = load.snapshot();
  assert.equal(load.snapshot(), same, "the same snapshot while nothing happens");

  c.go(200);
  const head = load.step("go", "head", () => read("abc"));
  assert.equal(load.snapshot().repos[0].steps.head.start, 1_700);
  c.go(100);
  assert.equal(await head, "abc");
  assert.equal(load.snapshot().repos[0].steps.head.end, 1_800);

  const failed = load.step("go", "people", () => Promise.reject(new Error("no")));
  await assert.rejects(failed, /no/);
  assert.equal(load.snapshot().repos[0].steps.people.failed, true);

  assert.equal(load.snapshot().repos[1].steps.people.failed, undefined, "the other repository is untouched");

  c.go(1_000);
  assert.equal(load.finish(lakeOf("go", 8_000)), 1_300, "finish gives what the repository took");
  assert.deepEqual(load.snapshot().repos[0].done, { changes: 4, people: 1, files: 8_000, error: undefined });
  assert.equal(load.end(), 1_800, "end gives what the whole lake took");
  assert.equal(seen.length, 0, "told once per frame, not per read");
  await new Promise((r) => setTimeout(r, 50));
  assert.equal(seen.length, 1);
});

test("repoDone counts the reads done; a running read counts nothing yet", async () => {
  const load = new LakeLoad({}, () => 0);
  load.listed(repos);
  const r = () => load.snapshot().repos[0];
  assert.equal(repoDone(r()), 0);
  void load.step("go", "files", () => new Promise(() => {}));
  assert.equal(repoDone(r()), 0, "started is not done");
  await load.step("go", "head", () => read("abc"));
  assert.equal(repoDone(r()), 1 / STEPS.length);
  load.finish(lakeOf("go", 1_000));
  assert.equal(repoDone(r()), 1);
});

test("timeLeft says it does not know without a last time, and a finished lake has nothing left", () => {
  const c = clock(0);
  const load = new LakeLoad({}, c.now);
  assert.equal(timeLeft(load.snapshot(), c.now()), null, "before the list, with no memory");
  load.listed(repos);
  c.go(1_000);
  assert.equal(timeLeft(load.snapshot(), c.now()), null, "listed, nothing measured before");
  load.finish(lakeOf("go", 4_000));
  load.finish(lakeOf("linux", 4_000));
  load.end();
  assert.equal(timeLeft(load.snapshot(), c.now()), 0);
});

test("timeLeft falls back to what the last load took in this browser, and stops trusting it once exceeded", () => {
  const c = clock(0);
  const load = new LakeLoad({ "*": 8_000, go: 3_000, linux: 7_000 }, c.now);
  c.go(1_000);
  assert.equal(timeLeft(load.snapshot(), c.now()), 7_000, "before the list: the whole lake's last time");
  assert.equal(load.snapshot().took, 8_000);
  load.listed(repos);
  c.go(1_000);
  assert.equal(timeLeft(load.snapshot(), c.now()), 6_000, "linux took 7 s last time, 1 s gone since the list");
  load.finish(lakeOf("go", 1));
  assert.equal(timeLeft(load.snapshot(), c.now()), 6_000, "a finished repository no longer counts");
  c.go(6_500);
  assert.equal(timeLeft(load.snapshot(), c.now()), null, "past last time: it does not guess");
});

test("msText: short durations as people read them", () => {
  assert.deepEqual([0, 420, 7_830, 9_960, 42_400, 60_000, 72_000, -5].map(msText), ["0.0 s", "0.4 s", "7.8 s", "10 s", "42 s", "1 min", "1 min 12 s", "0.0 s"]);
});

test("LakeLoad tells subscribers once per frame, with the last change", async () => {
  const load = new LakeLoad({}, () => 1);
  let calls = 0;
  let last: unknown;
  load.subscribe(() => (calls++, (last = load.snapshot())));
  load.listed(repos);
  for (let i = 0; i < 20; i++) await load.step("go", "head", () => read("x"));
  assert.equal(calls, 0, "nothing is told inside the frame");
  assert.equal(load.snapshot().repos.length, 2, "the snapshot is current at once");
  await new Promise((r) => setTimeout(r, 50));
  assert.equal(calls, 1);
  assert.equal(last, load.snapshot(), "the last change is the one delivered");
  load.listed([repos[0]]);
  await new Promise((r) => setTimeout(r, 50));
  assert.equal(calls, 2);
});
