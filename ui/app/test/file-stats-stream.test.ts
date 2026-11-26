// Every file of a folder in one call (src/source.ts fileRows): the Arrow stats first (/arrow/v1/<repo>/stats, one
// immutable, cacheable body read as it arrives), then StreamFileStats over SSE (the socket is off here, as in a browser
// where it will not open), kept, so a second ask is free; ListFileStats when the lake does not serve the stream, then
// the GetTree walk when it serves neither. A fake fetch; no network. Written for the owner's real-time ask on
// 2026-11-25 (atlas/prd/0002, chunk 44); the Arrow step for the slow City and Query ask on 2026-11-26 (chunk 69).
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { beforeEach, test } from "node:test";
import { clearSourceCache, fileRows } from "../src/source.ts";

(globalThis as { WebSocket?: unknown }).WebSocket = undefined;

const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { "content-type": "application/json" } });
const sse = (events: [string, unknown][]) =>
  new Response(events.map(([e, d]) => `event: ${e}\ndata: ${JSON.stringify(d)}\n\n`).join(""), { status: 200, headers: { "content-type": "text/event-stream" } });
const file = (path: string, commits = 1) => ({ path, kind: "file", size: "10", lines: "2", language: "Go", commits: String(commits), authors: "1", last_time: "2024-01-02T00:00:00Z", role: "code" });
const unservedRoute = () => json(404, { code: "not_found", message: "no route matches the path" });

const C = "c".repeat(40);
let asked: string[] = [];
let answer: (url: string) => Response = () => json(500, {});
/** The Arrow stats' answer; unserved unless a test sets it, as on a lake from before the route. */
let arrow: (url: string) => Response = unservedRoute;
let arrowAsked: string[] = [];
beforeEach(() => {
  clearSourceCache();
  asked = [];
  arrowAsked = [];
  arrow = unservedRoute;
  globalThis.fetch = (async (input: string | URL | Request) => {
    const url = String(input);
    if (url.includes("/arrow/v1/")) {
      arrowAsked.push(decodeURIComponent(url.replace(/^.*\/arrow\/v1\//, "")));
      return arrow(url);
    }
    asked.push(decodeURIComponent(url.replace(/^.*\/v1\/source\//, "").replace(/repo=[^&]*&commit=[^&]*&?/, "").replace(/\?$/, "")));
    return answer(url);
  }) as typeof fetch;
});

test("fileRows: every file in one StreamFileStats, past ListFileStats' 1000, kept so a second ask is free", async () => {
  const first = Array.from({ length: 1000 }, (_, i) => file(`a/${String(i).padStart(4, "0")}.go`));
  answer = () =>
    sse([
      ["message", { files: first, sent: "1000", total: "1200" }],
      ["message", { files: Array.from({ length: 200 }, (_, i) => file(`b/${i}.go`, 3)), sent: "1200", total: "1200", done: true }],
      ["end", {}],
    ]);
  const r = await fileRows("github.com/x/y", C, "");
  assert.equal(r.files.length, 1200);
  assert.deepEqual([r.total, r.cut, r.from], [1200, false, "stats"]);
  assert.deepEqual(r.files[1100], { path: "b/100.go", size: 10, lines: 2, language: "Go", commits: 3, authors: 1, last: Date.UTC(2024, 0, 2), role: "code" });
  await fileRows("github.com/x/y", C, "");
  assert.deepEqual(asked, ["files/stats/stream"]);
});

test("fileRows: a stream that ends before its last message fails and is not kept", async () => {
  answer = () => sse([["message", { files: [file("a.go")], sent: "1", total: "2" }], ["end", {}]]);
  await assert.rejects(fileRows("github.com/x/y", C, "src"), /ended after 1 files/);
  answer = () => sse([["message", { files: [file("src/a.go"), file("src/b.go")], sent: "2", total: "2", done: true }], ["end", {}]]);
  assert.equal((await fileRows("github.com/x/y", C, "src")).files.length, 2);
  assert.deepEqual(asked, ["files/stats/stream?path=src", "files/stats/stream?path=src"]);
});

test("fileRows: a lake without StreamFileStats answers through ListFileStats, and is not asked for the stream again at once", async () => {
  answer = (url) => (url.includes("/files/stats/stream") ? unservedRoute() : json(200, { files: [file("a.go", 4)], total: "1500" }));
  const r = await fileRows("github.com/x/y", C, "");
  assert.deepEqual([r.files.length, r.total, r.cut, r.from, r.files[0].commits], [1, 1500, true, "stats", 4]);
  assert.deepEqual(asked, ["files/stats/stream", "files/stats?limit=1000"]);
  asked = [];
  await fileRows("github.com/x/y", C, "src");
  assert.deepEqual(asked, ["files/stats?path=src&limit=1000"]);
});

test("fileRows: a lake that serves neither walks the tree", async () => {
  answer = (url) =>
    url.includes("/files/stats")
      ? unservedRoute()
      : json(200, { entries: [{ path: "a.go", name: "a.go", kind: "file", size: "7", lines: "1" }] });
  const r = await fileRows("github.com/x/y", C, "");
  assert.deepEqual([r.files, r.from, r.cut], [[{ path: "a.go", size: 7, lines: 1 }], "walk", false]);
  assert.deepEqual(asked, ["files/stats/stream", "files/stats?limit=1000", "tree"]);
});

// A real answer of the demo lake (golang/go at f9d574dc, folder lib/time) in both forms: the Arrow stats must give
// exactly the files ListFileStats gives.
const ARROW = new Uint8Array(readFileSync(new URL("./fixtures/file-stats-lib-time.arrow", import.meta.url)));
const LISTED = JSON.parse(readFileSync(new URL("./fixtures/file-stats-lib-time.json", import.meta.url), "utf8"));
const GO = "github.com/golang/go";
const GO_C = "f9d574dc8740640da3f7a5654a47ea0b371b43b0";
const ARROW_TYPE = { "content-type": "application/vnd.apache.arrow.stream" };
/** `b` as a body that arrives in pieces of `n` bytes, as a slow link delivers it. */
const trickle = (b: Uint8Array, n: number) =>
  new ReadableStream<Uint8Array>({
    start(c) {
      for (let i = 0; i < b.length; i += n) c.enqueue(b.slice(i, i + n));
      c.close();
    },
  });

test("fileRows: the Arrow stats give the same files as ListFileStats, read in pieces, kept, and nothing else is asked", async () => {
  answer = (url) => (url.includes("/files/stats/stream") ? unservedRoute() : json(200, LISTED));
  const listed = await fileRows(GO, GO_C, "lib/time");
  assert.deepEqual(arrowAsked, [`${GO}/stats?commit=${GO_C}&path=lib/time`]);
  assert.equal(listed.files.length, 4);

  clearSourceCache();
  asked = [];
  arrowAsked = [];
  arrow = () => new Response(trickle(ARROW, 7), { status: 200, headers: ARROW_TYPE });
  const r = await fileRows(GO, GO_C, "lib/time");
  assert.deepEqual([r.total, r.cut, r.from], [4, false, "stats"]);
  assert.deepEqual(r.files, listed.files);
  // Seconds on the wire, milliseconds here; an unknown language stays empty, as in the JSON form.
  assert.deepEqual(r.files[0], { path: "lib/time/README", size: 390, lines: 10, language: "", commits: 6, authors: 3, last: Date.UTC(2021, 7, 15, 1, 57, 33), role: "docs" });
  await fileRows(GO, GO_C, "lib/time");
  assert.deepEqual([arrowAsked.length, asked], [1, []]);
});

test("fileRows: an Arrow stream cut before its end-of-stream marker fails and is not kept", async () => {
  arrow = () => new Response(ARROW.slice(0, ARROW.length - 8), { status: 200, headers: ARROW_TYPE });
  await assert.rejects(fileRows(GO, GO_C, "lib/time"), /before its end-of-stream marker/);
  arrow = () => new Response(ARROW, { status: 200, headers: ARROW_TYPE });
  assert.equal((await fileRows(GO, GO_C, "lib/time")).files.length, 4);
  assert.deepEqual([arrowAsked.length, asked], [2, []]);
});

test("fileRows: a host that answers the Arrow path with something else (a page's fallback) counts as not serving it", async () => {
  arrow = () => new Response("<!doctype html><title>app</title>", { status: 200, headers: { "content-type": "text/html" } });
  answer = () => sse([["message", { files: [file("a.go")], sent: "1", total: "1", done: true }], ["end", {}]]);
  assert.equal((await fileRows("github.com/x/y", C, "")).files.length, 1);
  await fileRows("github.com/x/y", C, "src");
  assert.deepEqual([arrowAsked.length, asked], [1, ["files/stats/stream", "files/stats/stream?path=src"]]);
});
