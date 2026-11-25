// The Query view's rows as they arrive (src/source.ts askQuery, foldQuery): StreamQuery over SSE (the socket
// is off here, as in a browser where it will not open), RunQuery when the lake does not serve the stream, and a
// refused query failing with where DuckDB points. A fake fetch; no network. Written for the owner's real-time
// ask on 2026-11-25 (atlas/prd/0002, chunk 42).
import { create } from "@bufbuild/protobuf";
import assert from "node:assert/strict";
import { beforeEach, test } from "node:test";
import { ApiError } from "../src/api.ts";
import { StreamQueryResponseSchema } from "../src/gen/ahto/source/v1/source_pb.ts";
import { askQuery, foldQuery, type QueryAnswer } from "../src/source.ts";

(globalThis as { WebSocket?: unknown }).WebSocket = undefined;

const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { "content-type": "application/json" } });
const sse = (events: [string, unknown][]) =>
  new Response(events.map(([e, d]) => `event: ${e}\ndata: ${JSON.stringify(d)}\n\n`).join(""), { status: 200, headers: { "content-type": "text/event-stream" } });

let asked: string[] = [];
let answer: (url: string) => Response = () => json(500, {});
beforeEach(() => {
  asked = [];
  globalThis.fetch = (async (input: string | URL | Request) => {
    const url = String(input);
    asked.push(url.replace(/^.*\/v1\/source\//, ""));
    return answer(url);
  }) as typeof fetch;
});

test("foldQuery: the columns come first, rows add up in order, the last message says done and truncated", () => {
  let a = foldQuery(null, create(StreamQueryResponseSchema, { columns: ["path", "n"], sent: 0n }));
  assert.deepEqual(a, { columns: ["path", "n"], rows: [], truncated: false, done: false });
  a = foldQuery(a, create(StreamQueryResponseSchema, { rows: [{ values: [{ kind: { case: "stringValue", value: "a.go" } }, { kind: { case: "numberValue", value: 3 } }] }], sent: 1n }));
  a = foldQuery(a, create(StreamQueryResponseSchema, { rows: [{ values: [{ kind: { case: "stringValue", value: "b.go" } }, { kind: { case: "nullValue", value: 0 } }] }], sent: 2n, truncated: true, done: true }));
  assert.deepEqual(a, { columns: ["path", "n"], rows: [["a.go", 3], ["b.go", null]], truncated: true, done: true });
});

test("askQuery: StreamQuery's messages are heard as they come, the SQL goes in the route's query, the whole answer resolves", async () => {
  answer = () =>
    sse([
      ["message", { columns: ["path"], rows: [["a.go"], ["b.go"]], sent: "2" }],
      ["message", { rows: [["c.go"]], sent: "3", done: true }],
      ["end", {}],
    ]);
  const heard: number[] = [];
  const a = await askQuery("SELECT path FROM files", 1000, (p) => heard.push(p.rows.length), new AbortController().signal);
  assert.deepEqual(heard, [2, 3]);
  assert.deepEqual(a, { columns: ["path"], rows: [["a.go"], ["b.go"], ["c.go"]], truncated: false, done: true });
  assert.deepEqual(asked, ["query/stream?sql=SELECT+path+FROM+files&limit=1000"]);
});

test("askQuery: a refused query fails with where DuckDB points, and is not asked again through RunQuery", async () => {
  answer = () =>
    json(400, {
      code: "invalid_argument",
      message: "Binder Error: column nope not found",
      details: [{ "@type": "type.googleapis.com/ahto.source.v1.QueryError", kind: "binder", message: "column nope not found", position: 7, length: 4 }],
    });
  await assert.rejects(askQuery("SELECT nope FROM files", 1000, () => {}, new AbortController().signal), (e: unknown) => {
    assert.ok(e instanceof ApiError);
    assert.deepEqual(e.query, { kind: "binder", message: "column nope not found", position: 7, length: 4 });
    return true;
  });
  assert.deepEqual(asked, ["query/stream?sql=SELECT+nope+FROM+files&limit=1000"]);
});

test("askQuery: a lake without StreamQuery answers through RunQuery, and is not asked for the stream again at once", async () => {
  answer = (url) =>
    url.includes("/query/stream") ? json(404, { code: "not_found", message: "no route matches the path" }) : json(200, { columns: ["n"], rows: [[42]], truncated: false });
  const heard: QueryAnswer[] = [];
  const a = await askQuery("SELECT 42 AS n", 10, (p) => heard.push(p), new AbortController().signal);
  assert.deepEqual(a, { columns: ["n"], rows: [[42]], truncated: false, done: true });
  assert.deepEqual(heard, [a]);
  await askQuery("SELECT 42 AS n", 10, () => {}, new AbortController().signal);
  assert.deepEqual(asked, ["query/stream?sql=SELECT+42+AS+n&limit=10", "query", "query"]);
});
