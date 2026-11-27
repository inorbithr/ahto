// A path's commits in a window in one call (src/source.ts historyBetween): StreamHistory over SSE (the socket is
// off here, as in a browser where it will not open) with the window as since and until, kept, so a second ask is
// free, and not kept when empty; ListHistory paged 1000 at a time when the lake does not serve the stream. A fake
// fetch; no network. Written for the owner's real-time ask on 2026-11-25 (atlas/prd/0002, chunk 45).
import assert from "node:assert/strict";
import { beforeEach, test } from "node:test";
import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { monthRuns } from "../src/format.ts";
import { CommitSummarySchema } from "../src/gen/ahto/source/v1/source_pb.ts";
import { changesBetween, clearSourceCache, historyBetween, landedMs } from "../src/source.ts";

(globalThis as { WebSocket?: unknown }).WebSocket = undefined;

const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { "content-type": "application/json" } });
const sse = (events: [string, unknown][]) =>
  new Response(events.map(([e, d]) => `event: ${e}\ndata: ${JSON.stringify(d)}\n\n`).join(""), { status: 200, headers: { "content-type": "text/event-stream" } });
const summary = (i: number, day: number) => ({ commit: String(i).padStart(40, "0"), author_time: new Date(Date.UTC(2024, 2, day)).toISOString(), author: "A", subject: `s${i}` });
const hc = (i: number, day: number) => ({ commit: summary(i, day), changed: "2", added: "1", deleted: "0" });
const unservedRoute = () => json(404, { code: "not_found", message: "no route matches the path" });

const C = "c".repeat(40);
const MAR = Date.UTC(2024, 2, 1);
const APR = Date.UTC(2024, 3, 1);
let asked: string[] = [];
let answer: (url: string) => Response = () => json(500, {});
beforeEach(() => {
  clearSourceCache();
  asked = [];
  globalThis.fetch = (async (input: string | URL | Request) => {
    const url = String(input);
    asked.push(decodeURIComponent(url.replace(/^.*\/v1\/source\//, "").replace(/repo=[^&]*&commit=[^&]*&?/, "").replace(/\?$/, "")));
    return answer(url);
  }) as typeof fetch;
});

test("historyBetween: one StreamHistory with the window, every message's commits newest first, kept so a second ask is free", async () => {
  answer = () =>
    sse([
      ["message", { commits: [hc(3, 30), hc(2, 20)], sent: "2" }],
      ["message", { commits: [hc(1, 2)], sent: "3", done: true }],
      ["end", {}],
    ]);
  const heard: number[] = [];
  const cs = await historyBetween("github.com/x/y", C, "src/", MAR, APR, (n) => heard.push(n));
  assert.deepEqual(cs.map((c) => c.subject), ["s3", "s2", "s1"]);
  assert.deepEqual(heard, [2, 3, 3]);
  await historyBetween("github.com/x/y", C, "src/", MAR, APR);
  assert.deepEqual(asked, ["history/stream?path=src&since=2024-03-01T00:00:00.000Z&until=2024-04-01T00:00:00.000Z"]);
});

test("historyBetween: an open window leaves since and until out, the root is '.', and an empty answer is asked again", async () => {
  answer = () => sse([["message", { sent: "0", done: true }], ["end", {}]]);
  assert.deepEqual(await historyBetween("github.com/x/y", C, "", 0, Infinity), []);
  await historyBetween("github.com/x/y", C, "", 0, Infinity);
  assert.deepEqual(asked, ["history/stream?path=.", "history/stream?path=."]);
});

test("historyBetween: a stream that ends before its last message fails and is not kept", async () => {
  answer = () => sse([["message", { commits: [hc(1, 2)], sent: "1" }], ["end", {}]]);
  await assert.rejects(historyBetween("github.com/x/y", C, "a", MAR, APR), /ended after 1 commits/);
  answer = () => sse([["message", { commits: [hc(1, 2)], sent: "1", done: true }], ["end", {}]]);
  assert.equal((await historyBetween("github.com/x/y", C, "a", MAR, APR)).length, 1);
  assert.equal(asked.length, 2);
});

test("historyBetween: a lake without StreamHistory pages ListHistory, and is not asked for the stream again at once", async () => {
  answer = (url) =>
    url.includes("/history/stream")
      ? unservedRoute()
      : url.includes("page_token=p2")
        ? json(200, { commits: [summary(2, 10), { ...summary(1, 1), author_time: "2024-02-28T00:00:00Z" }] })
        : json(200, { commits: [{ ...summary(4, 1), author_time: "2024-04-02T00:00:00Z" }, summary(3, 20)], next_page_token: "p2" });
  const cs = await historyBetween("github.com/x/y", C, "", MAR, APR);
  assert.deepEqual(cs.map((c) => c.subject), ["s3", "s2"]);
  assert.deepEqual(asked, [
    "history/stream?path=.&since=2024-03-01T00:00:00.000Z&until=2024-04-01T00:00:00.000Z",
    "history?path=.&limit=1000",
    "history?path=.&page_token=p2&limit=1000",
  ]);
  asked = [];
  await historyBetween("github.com/x/y", C, "b", MAR, APR);
  assert.deepEqual(asked, ["history?path=b&limit=1000", "history?path=b&page_token=p2&limit=1000"]);
});

// Each commit's files in the same read (changesBetween, chunk 46): StreamHistory asking for paths, read until `max`,
// and null when the lake cannot say the paths, so the views read them commit by commit as before.
const pathed = (i: number, day: number, paths: string[], cut = false) => ({ ...hc(i, day), paths, paths_cut: cut });

test("changesBetween: one StreamHistory with paths=true gives every commit with its files, kept apart from the plain read", async () => {
  answer = () =>
    sse([
      ["message", { commits: [pathed(2, 20, ["src/a.go", "src/b.go"]), pathed(1, 2, ["src/a.go"], true)], sent: "2", done: true }],
      ["end", {}],
    ]);
  const got = await changesBetween("github.com/x/y", C, "src", MAR, APR);
  assert.deepEqual(got, {
    cut: false,
    changes: [
      { commit: "0".repeat(39) + "2", author: "A", time: Date.UTC(2024, 2, 20), subject: "s2", paths: ["src/a.go", "src/b.go"] },
      { commit: "0".repeat(39) + "1", author: "A", time: Date.UTC(2024, 2, 2), subject: "s1", paths: ["src/a.go"] },
    ],
  });
  await changesBetween("github.com/x/y", C, "src", MAR, APR);
  await historyBetween("github.com/x/y", C, "src", MAR, APR);
  assert.deepEqual(asked, [
    "history/stream?path=src&since=2024-03-01T00:00:00.000Z&until=2024-04-01T00:00:00.000Z&paths=true",
    "history/stream?path=src&since=2024-03-01T00:00:00.000Z&until=2024-04-01T00:00:00.000Z",
  ]);
});

test("changesBetween: `max` stops the read once that many commits are in, and says older ones exist", async () => {
  answer = () =>
    sse([
      ["message", { commits: [pathed(3, 30, ["a"]), pathed(2, 20, ["b"])], sent: "2" }],
      ["message", { commits: [pathed(1, 2, ["c"])], sent: "3", done: true }],
      ["end", {}],
    ]);
  const got = await changesBetween("github.com/x/y", C, "", 0, Infinity, 2);
  assert.equal(got?.cut, true);
  assert.deepEqual(got?.changes.map((c) => c.subject), ["s3", "s2"]);
  const all = await changesBetween("github.com/x/y", C, "", 0, Infinity);
  assert.deepEqual([all?.cut, all?.changes.length], [false, 3]);
});

test("changesBetween: null on a gateway older than paths, and on a lake without the stream", async () => {
  answer = () => sse([["message", { commits: [hc(2, 20), { ...hc(1, 2), changed: "0" }], sent: "2", done: true }], ["end", {}]]);
  assert.equal(await changesBetween("github.com/x/y", C, "", MAR, APR), null);
  answer = () => sse([["message", { commits: [{ ...hc(1, 2), changed: "0" }], sent: "1", done: true }], ["end", {}]]);
  assert.deepEqual((await changesBetween("github.com/x/y", C, "e", MAR, APR))?.changes.map((c) => c.paths), [[]]);
  answer = () => unservedRoute();
  assert.equal(await changesBetween("github.com/x/y", C, "d", MAR, APR), null);
});

// The owner's report of 2026-11-27 on golang/go: months read November, October, November. History follows the time
// each commit landed (commit_time); a reviewed change keeps its older author time, so the rows go by landedMs.
test("landedMs: the commit time, the author time on a gateway without it, so each month is one run", () => {
  const row = (author: string, landed?: string) =>
    create(CommitSummarySchema, { authorTime: timestampFromMs(Date.parse(author)), ...(landed ? { commitTime: timestampFromMs(Date.parse(landed)) } : {}) });
  const rows = [
    row("2026-11-27T09:00:00Z", "2026-11-27T10:09:00Z"),
    row("2026-11-24T12:00:00Z", "2026-11-26T19:58:00Z"),
    row("2026-10-27T08:00:00Z", "2026-11-26T08:00:00Z"),
    row("2026-11-25T20:00:00Z", "2026-11-25T22:49:00Z"),
  ];
  assert.equal(landedMs(rows[2]!), Date.parse("2026-11-26T08:00:00Z"));
  assert.deepEqual(monthRuns(rows, (c) => landedMs(c) || undefined).map((r) => `${r.month} · ${r.rows.length}`), ["November 2026 · 4"]);
  assert.equal(landedMs(row("2026-10-27T08:00:00Z")), Date.parse("2026-10-27T08:00:00Z"));
  assert.equal(landedMs(create(CommitSummarySchema)), 0);
});

test("historyBetween: paging ListHistory stops on the landed time, so a page ending on an old author time reads on", async () => {
  answer = (url) =>
    url.includes("/history/stream")
      ? unservedRoute()
      : url.includes("page_token=p2")
        ? json(200, { commits: [summary(2, 10), { ...summary(1, 1), author_time: "2024-02-28T00:00:00Z" }] })
        : json(200, { commits: [summary(4, 25), { ...summary(3, 1), author_time: "2023-12-01T00:00:00Z", commit_time: "2024-03-21T00:00:00Z" }], next_page_token: "p2" });
  const cs = await historyBetween("github.com/x/y", C, "", MAR, APR);
  assert.deepEqual(cs.map((c) => c.subject), ["s4", "s2"]);
  assert.equal(asked.filter((a) => a.startsWith("history?")).length, 2);
});
