// The Blame helpers in src/blame.ts and getBlame's paging in src/source.ts, against a fake fetch. The body's
// shape is the live gateway's GetBlame answer on 2026-11-28 (ahto's own ui/app/src/views/workbench.tsx), cut to
// three commits and made up of invented ids, names and subjects.
// Written for ahto on 2026-11-28.
import assert from "node:assert/strict";
import { beforeEach, test } from "node:test";
import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { blameLines, blameRange, heatOf, heatTone } from "../src/blame.ts";
import { BlameCommitSchema, GetBlameResponseSchema } from "../src/gen/ahto/source/v1/source_pb.ts";
import { clearSourceCache, getBlame } from "../src/source.ts";

const id = (ch: string) => ch.repeat(40);
const commit = (ch: string, day: number, extra: object = {}) => ({
  commit: id(ch),
  author: `Author ${ch}`,
  email: "",
  author_time: `2026-11-${String(day).padStart(2, "0")}T10:00:00Z`,
  subject: `change ${ch}`,
  boundary: false,
  ...extra,
});

// Six lines: a (oldest) wrote 1-2, c (newest) wrote 3, b wrote 4-6 (line 4 as line 9 of old.ts).
const hunks = [
  { commit: id("a"), path: "f.ts", original_line: 1, line: 1, lines: 2 },
  { commit: id("c"), path: "f.ts", original_line: 3, line: 3, lines: 1 },
  { commit: id("b"), path: "old.ts", original_line: 9, line: 4, lines: 3 },
];
const commits = [commit("a", 1, { boundary: true }), commit("c", 20), commit("b", 10)];
const whole = create(GetBlameResponseSchema, {
  hunks: hunks.map((h) => ({ commit: h.commit, path: h.path, originalLine: h.original_line, line: h.line, lines: h.lines })),
  commits: commits.map((c) => ({ commit: c.commit, author: c.author, subject: c.subject, boundary: c.boundary, authorTime: timestampFromMs(Date.parse(c.author_time)) })),
  totalLines: 6,
});

test("blameLines lays the hunks out per line: who, where the hunk starts, where the line was", () => {
  const l = blameLines(whole);
  assert.equal(l.length, 6);
  assert.deepEqual(
    l.map((x) => x?.c.author),
    ["Author a", "Author a", "Author c", "Author b", "Author b", "Author b"],
  );
  assert.deepEqual(l.map((x) => x?.first), [true, false, true, true, false, false]);
  assert.deepEqual(l.map((x) => x?.second), [false, true, false, false, true, false]);
  assert.deepEqual([l[3]?.from, l[3]?.path, l[5]?.from], [9, "old.ts", 11]);
  assert.equal(l[0]?.c.boundary, true);
});

test("a line no hunk covers is left empty, and a hunk naming an unknown commit is skipped", () => {
  const cut = create(GetBlameResponseSchema, { ...whole, hunks: [whole.hunks[0], { ...whole.hunks[1], commit: id("z") }], totalLines: 6 });
  const l = blameLines(cut);
  assert.equal(l.length, 6);
  assert.equal(l[0]?.c.author, "Author a");
  assert.equal(l[2], undefined);
  assert.equal(l[5], undefined);
});

test("heat ranks the commits by time, 0 for the oldest and 1 for the newest; one commit is 1", () => {
  const h = heatOf(whole.commits);
  assert.deepEqual([h.get(id("a")), h.get(id("b")), h.get(id("c"))], [0, 0.5, 1]);
  assert.deepEqual([...heatOf([create(BlameCommitSchema, { commit: id("d") })]).values()], [1]);
  assert.match(heatTone(0), /var\(--brand-amber\) 12%/);
  assert.match(heatTone(1), /var\(--brand-amber\) 88%/);
});

test("blameRange lists the commits of a selection newest first, with how many of its lines each wrote", () => {
  const l = blameLines(whole);
  assert.deepEqual(
    blameRange(l, 2, 5).map((r) => [r.c.author, r.lines]),
    [
      ["Author c", 1],
      ["Author b", 2],
      ["Author a", 1],
    ],
  );
  assert.deepEqual(
    blameRange(l, 4, 4).map((r) => [r.c.author, r.lines]),
    [["Author b", 1]],
  );
  assert.deepEqual(blameRange(l, 7, 9), []);
});

let asked: string[] = [];
beforeEach(() => {
  asked = [];
  clearSourceCache();
  // A gateway that cuts the answer after line 3 and reads on from start_line=4.
  globalThis.fetch = (async (input: string | URL | Request) => {
    const url = String(input);
    asked.push(url);
    const q = new URL(url, "http://x").searchParams;
    const rest = q.get("start_line") === "4";
    const body = rest
      ? { hunks: [hunks[2]], commits: [commits[2]], total_lines: 6, truncated: false, next_start_line: 0 }
      : { hunks: hunks.slice(0, 2), commits: commits.slice(0, 2), total_lines: 6, truncated: true, next_start_line: 4 };
    return new Response(JSON.stringify(body), { status: 200, headers: { "content-type": "application/json" } });
  }) as typeof fetch;
});

test("getBlame reads a cut answer to the end, names each commit once, and asks once per file", async () => {
  const b = await getBlame("ahto", id("f"), "src/f.ts");
  assert.equal(asked.length, 2);
  assert.match(asked[0], /^\/api\/v1\/source\/blame\?/);
  assert.doesNotMatch(asked[0], /start_line/);
  assert.match(asked[1], /start_line=4/);
  assert.equal(b.hunks.length, 3);
  assert.deepEqual(
    b.commits.map((c) => c.author),
    ["Author a", "Author c", "Author b"],
  );
  assert.equal(b.truncated, false);
  assert.equal(blameLines(b)[5]?.c.author, "Author b");
  await getBlame("ahto", id("f"), "src/f.ts");
  assert.equal(asked.length, 2, "the second read comes from the cache");
});
