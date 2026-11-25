// A path's commits in a window in one call (src/source.ts historyBetween): StreamHistory over SSE (the socket is
// off here, as in a browser where it will not open) with the window as since and until, kept, so a second ask is
// free, and not kept when empty; ListHistory paged 1000 at a time when the lake does not serve the stream. A fake
// fetch; no network. Written for the owner's real-time ask on 2026-11-25 (atlas/prd/0002, chunk 45).
import assert from "node:assert/strict";
import { beforeEach, test } from "node:test";
import { clearSourceCache, historyBetween } from "../src/source.ts";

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
