// Every file of a folder in one call (src/source.ts fileRows): StreamFileStats over SSE (the socket is off here, as in
// a browser where it will not open), kept, so a second ask is free; ListFileStats when the lake does not serve the
// stream, then the GetTree walk when it serves neither. A fake fetch; no network. Written for the owner's real-time
// ask on 2026-11-25 (atlas/prd/0002, chunk 44).
import assert from "node:assert/strict";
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
beforeEach(() => {
  clearSourceCache();
  asked = [];
  globalThis.fetch = (async (input: string | URL | Request) => {
    const url = String(input);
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
