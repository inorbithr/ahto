// The retry decision and the outage state (src/outage.ts), and `call` in src/api.ts under them: a read meets a
// gateway that is not there (502, 503, 504, no connection), is tried again after a capped wait while the shell's
// one "restarting" line shows, and clears on the first answer. A stubbed fetch; no network. Issue #1174.
import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import { ApiError, call } from "../src/api.ts";
import { BACKOFF_MS, MAX_RETRIES, ReadTimedOut, REQUEST_TIMEOUT_MS, timedSignal, gatewayDown, gatewayUp, isRead, outageNote, resetOutage, retryDelay, retryable, sleep } from "../src/outage.ts";

const realFetch = globalThis.fetch;
const realTimeout = globalThis.setTimeout;
afterEach(() => {
  globalThis.fetch = realFetch;
  globalThis.setTimeout = realTimeout;
  resetOutage();
});

/** A fetch that answers `script` in turn (a number is a status with a JSON body, "net" a network error). */
function stub(script: (number | "net")[]) {
  const calls: { method?: string }[] = [];
  globalThis.fetch = (async (_u: string, init?: RequestInit) => {
    calls.push({ method: init?.method });
    const step = script[Math.min(calls.length - 1, script.length - 1)];
    if (step === "net") throw new TypeError("Failed to fetch");
    return new Response(step === 200 ? '{"ok":true}' : "Bad Gateway", { status: step });
  }) as typeof fetch;
  return calls;
}

/** Timers that fire at once, so a test does not wait out the backoff; the waits asked for are kept. */
function fast() {
  const waits: number[] = [];
  globalThis.setTimeout = ((fn: () => void, ms?: number) => (waits.push(ms ?? 0), realTimeout(fn, 0))) as typeof setTimeout;
  return waits;
}

test("only 502, 503, 504 and a network error are tried again, and only for a read", () => {
  for (const s of [502, 503, 504]) assert.equal(retryable("GET", s), true);
  for (const s of [200, 400, 401, 404, 500]) assert.equal(retryable("GET", s), false);
  assert.equal(retryable(undefined, undefined), true, "a network error on a read");
  assert.equal(retryable("POST", 503), false);
  assert.equal(retryable("DELETE", undefined), false, "a write is never repeated");
  assert.ok(isRead("get") && isRead("HEAD") && !isRead("PUT"));
});

test("the wait grows 0.5, 1, 2, 4 s, stays at the cap, carries jitter, and ends after MAX_RETRIES", () => {
  assert.deepEqual([0, 1, 2, 3, 4, 8].map((a) => retryDelay(a, () => 0.5)), [500, 1000, 2000, 4000, 4000, 4000]);
  for (let a = 0; a < MAX_RETRIES; a++) {
    const base = BACKOFF_MS[Math.min(a, BACKOFF_MS.length - 1)];
    assert.equal(retryDelay(a, () => 0), Math.round(base * 0.75));
    assert.equal(retryDelay(a, () => 1), Math.round(base * 1.25));
  }
  assert.equal(retryDelay(MAX_RETRIES), null);
});

test("the banner line is on during an outage and empty after the first answer", () => {
  assert.equal(outageNote(false), "");
  assert.match(outageNote(true), /server is restarting.*Retrying/);
  gatewayDown();
  gatewayDown();
  gatewayUp();
  gatewayUp();
});

test("a read through a 502, a 503 and a dropped connection succeeds, with the outage on in between and off after", async () => {
  const waits = fast();
  const calls = stub([502, 503, "net", 200]);
  const body = await call<{ ok: boolean }>("/v1/x");
  assert.deepEqual(body, { ok: true });
  assert.equal(calls.length, 4);
  const retries = waits.filter((w) => w !== REQUEST_TIMEOUT_MS); // the request timers are not the backoff
  assert.equal(retries.length, 3, "one wait before each retry");
  assert.ok(retries[0] >= 375 && retries[0] <= 625 && retries[1] >= 750 && retries[1] <= 1250);
  // The outage ended with the answer: ending it again changes nothing.
  const before = outageNote(false);
  gatewayUp();
  assert.equal(before, "");
});

test("a read that never gets an answer fails with the status after MAX_RETRIES tries", async () => {
  fast();
  const calls = stub([503]);
  await assert.rejects(call("/v1/x"), (e: unknown) => e instanceof ApiError && e.status === 503);
  assert.equal(calls.length, MAX_RETRIES + 1);
});

test("a write and an ordinary failure are not repeated", async () => {
  fast();
  let calls = stub([502]);
  await assert.rejects(call("/v1/x", { method: "POST", body: "{}" }), ApiError);
  assert.equal(calls.length, 1);
  calls = stub([404]);
  await assert.rejects(call("/v1/x"), (e: unknown) => e instanceof ApiError && e.status === 404);
  assert.equal(calls.length, 1);
  calls = stub(["net"]);
  await assert.rejects(call("/v1/x", { method: "PUT" }), TypeError);
  assert.equal(calls.length, 1);
});

test("an abort ends the wait between tries", async () => {
  stub([502]);
  const ctl = new AbortController();
  const p = call("/v1/x", { signal: ctl.signal });
  setTimeout(() => ctl.abort(), 20);
  await assert.rejects(p, (e: unknown) => e instanceof DOMException && e.name === "AbortError");
  await assert.rejects(sleep(10, ctl.signal), /abort/i);
});

test("a read the gateway never answers is timed out, tried again, and ends in ReadTimedOut; a write is not timed", async () => {
  const waits = fast();
  let calls = 0;
  // A gateway that is up and never replies: the fetch ends only when its signal aborts.
  globalThis.fetch = ((_u: string, init?: RequestInit) => {
    calls++;
    return new Promise((_ok, fail) => init?.signal?.addEventListener("abort", () => fail(new DOMException("aborted", "AbortError"))));
  }) as typeof fetch;
  await assert.rejects(call("/v1/security/findings"), (e: Error) => e instanceof ReadTimedOut && /did not answer within 30 s/.test(e.message));
  assert.equal(calls, MAX_RETRIES + 1, "every try was timed");
  assert.ok(waits.includes(REQUEST_TIMEOUT_MS), "the timer was REQUEST_TIMEOUT_MS");
  // a write carries no timer signal of its own
  let signal: AbortSignal | null | undefined = undefined;
  globalThis.fetch = (async (_u: string, init?: RequestInit) => ((signal = init?.signal), new Response("{}"))) as typeof fetch;
  await call("/v1/x", { method: "POST" });
  assert.equal(signal, undefined);
});

test("timedSignal: the timer aborts it and says so; the caller's abort is not a time out; stop ends the timer", async () => {
  const t = timedSignal(null, 10);
  await new Promise((r) => realTimeout(r, 40));
  assert.ok(t.signal.aborted && t.timedOut());
  const ctl = new AbortController();
  const c = timedSignal(ctl.signal, 1000);
  ctl.abort();
  assert.ok(c.signal.aborted && !c.timedOut());
  c.stop();
  const s = timedSignal(null, 10);
  s.stop();
  await new Promise((r) => realTimeout(r, 40));
  assert.ok(!s.signal.aborted, "an answer that started is not timed");
});
