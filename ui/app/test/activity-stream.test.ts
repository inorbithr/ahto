// Many paths' activity in one call (src/source.ts streamActivity): StreamActivity over SSE (the socket is off here,
// as in a browser where it will not open), each answer kept as GetActivity's own, a kept path not streamed again,
// and GetActivity path by path when the lake does not serve the stream. A fake fetch; no network. Written for the
// owner's real-time ask on 2026-11-25 (atlas/prd/0002, chunk 43). The lake without the stream comes last: the
// module remembers it for a minute.
import assert from "node:assert/strict";
import { beforeEach, test } from "node:test";
import { clearSourceCache, getActivity, streamActivity } from "../src/source.ts";

(globalThis as { WebSocket?: unknown }).WebSocket = undefined;

const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { "content-type": "application/json" } });
const sse = (events: [string, unknown][]) =>
  new Response(events.map(([e, d]) => `event: ${e}\ndata: ${JSON.stringify(d)}\n\n`).join(""), { status: 200, headers: { "content-type": "text/event-stream" } });
const bucket = (month: string, commits: number) => ({ start: `${month}-01T00:00:00Z`, commits: String(commits), authors: "1" });
const commitsOf = (bs: { commits: bigint }[][]) => bs.map((b) => b.map((x) => Number(x.commits)));

const C = "b".repeat(40);
let asked: string[] = [];
let answer: (url: string) => Response = () => json(500, {});
beforeEach(() => {
  clearSourceCache();
  asked = [];
  globalThis.fetch = (async (input: string | URL | Request) => {
    const url = String(input);
    asked.push(decodeURIComponent(url.replace(/^.*\/v1\/source\//, "").replace(/repo=[^&]*&commit=[^&]*&?/, "")));
    return answer(url);
  }) as typeof fetch;
});

test("streamActivity: every path in one StreamActivity, answers in the order asked, the root as an empty path, a later GetActivity of a streamed path free", async () => {
  answer = () =>
    sse([
      ["message", { path: "", buckets: [bucket("2023-06", 31)], sent: "1", total: "3" }],
      ["message", { path: "ast", buckets: [bucket("2023-07", 7), bucket("2023-08", 14)], sent: "2", total: "3" }],
      ["message", { path: "nope", buckets: [], sent: "3", total: "3", done: true }],
      ["end", {}],
    ]);
  const got = await streamActivity("github.com/x/y", C, ["nope", "/ast/", "."], "month", new AbortController().signal);
  assert.deepEqual(commitsOf(got), [[], [7, 14], [31]]);
  assert.deepEqual(asked, ["activity/stream?paths=nope&paths=ast&paths=&bucket=month"]);
  assert.deepEqual((await getActivity("github.com/x/y", C, "ast", "month")).map((b) => Number(b.commits)), [7, 14]);
  assert.equal(asked.length, 1, "a streamed path is kept as GetActivity's answer");
});

test("streamActivity: a path already kept is not streamed; an empty answer is not kept", async () => {
  answer = (url) =>
    url.includes("/activity/stream")
      ? sse([["message", { path: "b", buckets: [], sent: "1", total: "1", done: true }], ["end", {}]])
      : json(200, { buckets: [bucket("2024-01", 2)] });
  await getActivity("github.com/x/y", C, "a", "month");
  const got = await streamActivity("github.com/x/y", C, ["a", "b"], "month", new AbortController().signal);
  assert.deepEqual(commitsOf(got), [[2], []]);
  assert.deepEqual(asked, ["activity?path=a&bucket=month", "activity/stream?paths=b&bucket=month"]);
});

test("streamActivity: a stream that fails after its first message fails, and is not read again path by path", async () => {
  answer = () => sse([["message", { path: "a", buckets: [bucket("2024-01", 2)], sent: "1", total: "2" }], ["error", { code: "internal", message: "the lake went away" }]]);
  await assert.rejects(streamActivity("github.com/x/y", C, ["a", "b"], "month", new AbortController().signal), /the lake went away/);
  assert.deepEqual(asked, ["activity/stream?paths=a&paths=b&bucket=month"]);
});

test("streamActivity: a lake without StreamActivity answers through GetActivity per path, and is not asked for the stream again at once", async () => {
  answer = (url) =>
    url.includes("/activity/stream")
      ? json(404, { code: "not_found", message: "no route matches the path" })
      : url.includes("path=b")
        ? json(500, { code: "internal", message: "boom" })
        : json(200, { buckets: [bucket("2024-01", 5)] });
  const got = await streamActivity("github.com/x/y", C, ["a", "b"], "month", new AbortController().signal);
  assert.deepEqual(commitsOf(got), [[5], []]);
  assert.deepEqual(asked, ["activity/stream?paths=a&paths=b&bucket=month", "activity?path=a&bucket=month", "activity?path=b&bucket=month"]);
  asked = [];
  await streamActivity("github.com/x/y", C, ["c"], "month", new AbortController().signal);
  assert.deepEqual(asked, ["activity?path=c&bucket=month"]);
});
