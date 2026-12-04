// The stream client in src/api.ts: one multiplexed socket to the gateway's /ws, cancel on abort, close when
// idle, every open call failed when the socket drops, and the SSE fallback read with fetch. A fake socket
// and a stubbed fetch; no network. Written for the owner's streaming ask on 2026-11-24.
import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import { ApiError, binaryFrame, problemError, SOCKET_CALLS, sseEvents, StreamSocket, streamSSE, type SocketLike } from "../src/api.ts";

/** A socket the test drives: `open()` opens it, `frame()` delivers a server frame, `drop()` closes it. */
function fakeSocket() {
  const made: (SocketLike & { sent: Record<string, unknown>[]; closed: boolean })[] = [];
  const make = () => {
    const ws = {
      readyState: 0,
      sent: [] as Record<string, unknown>[],
      closed: false,
      onopen: null as ((e: unknown) => void) | null,
      onmessage: null as ((e: { data: unknown }) => void) | null,
      onerror: null as ((e: unknown) => void) | null,
      onclose: null as ((e: unknown) => void) | null,
      send(d: string) {
        this.sent.push(JSON.parse(d));
      },
      close() {
        this.closed = true;
        this.onclose?.({});
      },
    };
    made.push(ws);
    return ws;
  };
  const last = () => made[made.length - 1];
  return {
    made,
    make,
    open: () => last().onopen?.({}),
    frame: (f: Record<string, unknown>) => last().onmessage?.({ data: JSON.stringify(f) }),
    /** A binary frame for call `id`: [u16 id length][id][payload], as an ArrayBuffer like a browser gives it. */
    bin: (id: string, payload: number[]) => {
      const idb = new TextEncoder().encode(id);
      const u = new Uint8Array(2 + idb.length + payload.length);
      u[0] = idb.length >> 8;
      u[1] = idb.length & 0xff;
      u.set(idb, 2);
      u.set(payload, 2 + idb.length);
      last().onmessage?.({ data: u.buffer });
    },
    drop: () => last().onclose?.({}),
    fail: () => (last().onerror?.({}), last().onclose?.({})),
  };
}

const tick = () => new Promise((r) => setImmediate(r));
const SPEC = { rpc: "source_watch_snapshots", path: "/v1/source/snapshots/watch" };

test("two calls share one socket and each hears only its own frames", async () => {
  const f = fakeSocket();
  const s = new StreamSocket(f.make, 60_000);
  const a: unknown[] = [];
  const b: unknown[] = [];
  const pa = s.call(SPEC, (m) => a.push(m));
  const pb = s.call({ ...SPEC, rpc: "source_list_history", body: { repo: "r" } }, (m) => b.push(m));
  f.open();
  await tick();
  assert.equal(f.made.length, 1);
  const [ca, cb] = f.made[0].sent;
  assert.deepEqual(ca, { type: "call", id: ca.id, rpc: "source_watch_snapshots", body: {} });
  assert.deepEqual(cb.body, { repo: "r" });
  assert.notEqual(ca.id, cb.id);
  f.frame({ type: "data", id: ca.id, body: { n: 1 } });
  f.frame({ type: "data", id: cb.id, body: { n: 2 } });
  f.frame({ type: "data", id: ca.id, body: { n: 3 } });
  f.frame({ type: "end", id: ca.id });
  await pa;
  assert.deepEqual(a, [{ n: 1 }, { n: 3 }]);
  f.frame({ type: "error", id: cb.id, error: { code: "invalid_argument", message: "no such path" } });
  await assert.rejects(pb, (e: unknown) => e instanceof ApiError && e.code === "invalid_argument" && e.message === "no such path");
  assert.deepEqual(b, [{ n: 2 }]);
});

test("binaryFrame reads the call id and payload, and refuses a frame too short for its id", () => {
  const u = new Uint8Array([0, 2, 0x73, 0x31, 9, 8, 7]);
  const b = binaryFrame(u.buffer);
  assert.equal(b?.id, "s1");
  assert.deepEqual([...b!.payload], [9, 8, 7]);
  assert.deepEqual([...binaryFrame(u.subarray(0, 4))!.payload], []);
  assert.equal(binaryFrame(new Uint8Array([0, 5, 0x73])), null);
  assert.equal(binaryFrame(new Uint8Array([0])), null);
});

test("a call with a format sends it on the frame and hears its JSON and binary frames in order", async () => {
  const f = fakeSocket();
  const s = new StreamSocket(f.make, 60_000);
  const heard: unknown[] = [];
  const p = s.call({ ...SPEC, rpc: "source_stream_time_lapse", format: "arrow", body: { repo: "r" } }, (m) => heard.push(m), undefined, (b) => heard.push([...b]));
  const other: unknown[] = [];
  const q = s.call(SPEC, (m) => other.push(m));
  f.open();
  await tick();
  const [c, d] = f.made[0].sent;
  assert.deepEqual(c, { type: "call", id: c.id, rpc: "source_stream_time_lapse", format: "arrow", body: { repo: "r" } });
  assert.equal("format" in d, false);
  f.frame({ type: "data", id: c.id, body: { frame: 1 } });
  f.bin(c.id as string, [1, 2]);
  f.bin("s99", [5]); // a call that is not open: ignored
  f.frame({ type: "data", id: c.id, body: { frame: 2 } });
  f.bin(c.id as string, [3]);
  f.frame({ type: "end", id: c.id });
  await p;
  assert.deepEqual(heard, [{ frame: 1 }, [1, 2], { frame: 2 }, [3]]);
  // Bytes for a call that does not read them end it, and the server is told to stop.
  f.bin(d.id as string, [4]);
  await assert.rejects(q, (e: unknown) => e instanceof ApiError && e.code === "internal");
  assert.deepEqual(f.made[0].sent.at(-1), { type: "cancel", id: d.id });
  assert.deepEqual(other, []);
});

test("abort sends cancel, rejects as AbortError, and later frames for it are ignored", async () => {
  const f = fakeSocket();
  const s = new StreamSocket(f.make, 60_000);
  const ctl = new AbortController();
  const got: unknown[] = [];
  const p = s.call(SPEC, (m) => got.push(m), ctl.signal);
  f.open();
  await tick();
  const id = f.made[0].sent[0].id;
  f.frame({ type: "data", id, body: 1 });
  ctl.abort();
  await assert.rejects(p, (e: unknown) => e instanceof DOMException && e.name === "AbortError");
  assert.deepEqual(f.made[0].sent[1], { type: "cancel", id });
  f.frame({ type: "data", id, body: 2 });
  f.frame({ type: "error", id, error: { code: "canceled", message: "canceled" } });
  assert.deepEqual(got, [1]);
  // An already aborted signal never opens anything.
  const gone = new AbortController();
  gone.abort();
  await assert.rejects(s.call(SPEC, () => {}, gone.signal), { name: "AbortError" });
});

test("a dropped socket fails every open call; the next call opens a new socket", async () => {
  const f = fakeSocket();
  const s = new StreamSocket(f.make, 60_000);
  const p1 = s.call(SPEC, () => {});
  const p2 = s.call(SPEC, () => {});
  f.open();
  await tick();
  f.drop();
  for (const p of [p1, p2]) await assert.rejects(p, (e: unknown) => e instanceof ApiError && e.code === "unavailable");
  assert.ok(s.usable, "a socket that opened and later dropped is still worth trying");
  const p3 = s.call(SPEC, () => {});
  f.open();
  await tick();
  assert.equal(f.made.length, 2);
  f.frame({ type: "end", id: f.made[1].sent[0].id });
  await p3;
});

test("a socket that will not open marks the socket down for a while", async () => {
  let now = 1000;
  const f = fakeSocket();
  const s = new StreamSocket(f.make, 60_000, 30_000, () => now);
  const p = s.call(SPEC, () => {});
  f.fail();
  await assert.rejects(p, (e: unknown) => e instanceof ApiError && e.code === "unavailable");
  assert.equal(s.usable, false);
  now += 30_001;
  assert.equal(s.usable, true);
});

test("the socket closes once idle, and not while a call is open", async (t) => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const f = fakeSocket();
  const s = new StreamSocket(f.make, 30_000);
  const p = s.call(SPEC, () => {});
  f.open();
  await Promise.resolve();
  await Promise.resolve();
  t.mock.timers.tick(60_000);
  assert.equal(f.made[0].closed, false, "an open call keeps the socket");
  f.frame({ type: "end", id: f.made[0].sent[0].id });
  await p;
  t.mock.timers.tick(29_000);
  assert.equal(f.made[0].closed, false);
  t.mock.timers.tick(1_001);
  assert.equal(f.made[0].closed, true);
});

test("past the gateway's 64 open calls, a call waits for a slot; aborting while it waits stops it", async () => {
  const f = fakeSocket();
  const s = new StreamSocket(f.make, 60_000);
  const first = Array.from({ length: SOCKET_CALLS }, () => s.call(SPEC, () => {}));
  f.open();
  await tick();
  const ctl = new AbortController();
  const gone = s.call(SPEC, () => {}, ctl.signal);
  let late = false;
  const next = s.call(SPEC, () => {}).then(() => (late = true));
  await tick();
  assert.equal(f.made[0].sent.length, SOCKET_CALLS, "no 65th call frame is sent");
  ctl.abort();
  await assert.rejects(gone, { name: "AbortError" });
  f.frame({ type: "end", id: f.made[0].sent[0].id });
  await first[0];
  await tick();
  const sent = f.made[0].sent;
  assert.equal(sent.length, SOCKET_CALLS + 1, "the waiting call goes once a slot frees");
  f.frame({ type: "end", id: sent[SOCKET_CALLS].id });
  await next;
  assert.ok(late);
  f.drop();
  await Promise.allSettled(first);
});

test("sseEvents reads complete events, keeps the rest, joins data lines, takes CRLF", () => {
  const { events, rest } = sseEvents('event: message\ndata: {"a":1}\n\n: comment\r\nevent: end\r\ndata: {}\r\n\r\nevent: mess');
  assert.deepEqual(events, [
    { event: "message", data: '{"a":1}' },
    { event: "end", data: "{}" },
  ]);
  assert.equal(rest, "event: mess");
  assert.deepEqual(sseEvents("data: a\ndata: b\n\n").events, [{ event: "message", data: "a\nb" }]);
  assert.deepEqual(sseEvents("id: 3\n\n").events, [], "an event without data is not delivered");
});

test("problemError maps a gateway Problem and keeps a query fault", () => {
  const e = problemError({ code: "failed_precondition", message: "the lake moved" });
  assert.equal(e.code, "failed_precondition");
  assert.equal(e.message, "the lake moved");
  assert.equal(problemError(null).message, "the stream failed");
});

// ── The SSE fallback over a stubbed fetch ───────────────────────────────────
const realFetch = globalThis.fetch;
afterEach(() => (globalThis.fetch = realFetch));

/** A fetch answering with `chunks` as an event stream (split anywhere), or a JSON problem with `status`. */
function serve(chunks: string[], status = 200, seen: { url?: string; init?: RequestInit } = {}) {
  globalThis.fetch = (async (url: string, init?: RequestInit) => {
    seen.url = url;
    seen.init = init;
    if (status !== 200) return new Response(JSON.stringify({ code: "not_found", message: "no such repository" }), { status });
    const enc = new TextEncoder();
    return new Response(
      new ReadableStream({
        start(c) {
          for (const x of chunks) c.enqueue(enc.encode(x));
          c.close();
        },
      }),
      { headers: { "content-type": "text/event-stream" } },
    );
  }) as typeof fetch;
  return seen;
}

test("streamSSE delivers messages split across chunks and stops at end", async () => {
  const seen = serve(['event: message\ndata: {"n"', ':1}\n\nevent: message\ndata: {"n":2}\n', "\nevent: end\ndata: {}\n\n"]);
  const got: unknown[] = [];
  await streamSSE(SPEC, (m) => got.push(m));
  assert.deepEqual(got, [{ n: 1 }, { n: 2 }]);
  assert.equal(seen.url, "/api/v1/source/snapshots/watch");
  assert.equal((seen.init?.headers as Record<string, string>).accept, "text/event-stream");
});

test("streamSSE: an error event rejects with its problem; a stream without end is a drop; HTTP errors keep the line", async () => {
  serve(['event: message\ndata: 1\n\nevent: error\ndata: {"code":"internal","message":"the lake is closed"}\n\n']);
  await assert.rejects(streamSSE(SPEC, () => {}), (e: unknown) => e instanceof ApiError && e.code === "internal" && e.message === "the lake is closed");
  serve(["event: message\ndata: 1\n\n"]);
  await assert.rejects(streamSSE(SPEC, () => {}), (e: unknown) => e instanceof ApiError && e.code === "unavailable");
  serve([], 404);
  await assert.rejects(streamSSE(SPEC, () => {}), (e: unknown) => e instanceof ApiError && e.status === 404 && e.message === "no such repository");
});

test("streamSSE sends a POST body as JSON", async () => {
  const seen = serve(["event: end\ndata: {}\n\n"]);
  await streamSSE({ ...SPEC, method: "POST", body: { sql: "select 1" } }, () => {});
  assert.equal(seen.init?.method, "POST");
  assert.equal(seen.init?.body, '{"sql":"select 1"}');
});

test("the socket sends the write token as its first frame, and nothing without one", async () => {
  for (const [token, want] of [["tok", [{ type: "auth", token: "tok" }]], [undefined, []]] as const) {
    const fake = fakeSocket();
    const sock = new StreamSocket(fake.make, 30_000, 30_000, Date.now, () => token);
    const done = sock.call({ rpc: "base.Ping", path: "/x" }, () => {});
    fake.open();
    await new Promise((r) => setTimeout(r, 0));
    assert.deepEqual(fake.made[0].sent.slice(0, want.length), want);
    assert.equal(fake.made[0].sent[want.length]?.type, "call");
    fake.frame({ type: "end", id: String(fake.made[0].sent[want.length].id) });
    await done;
  }
});
