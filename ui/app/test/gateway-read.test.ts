// The gateway's info, services and health are one shared read each (study 0073, fix 4): callers at the same
// moment get the same request, an answer is reused for its time, a failed read is not kept, and forgetGateway
// (sign-in, sign-out) makes the next read ask again. Also the one `cached` helper's time. A stubbed fetch.
import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import { cached, forgetGateway, getGateway, getHealth, getInfo, getServices, sharedRead } from "../src/api.ts";

const realFetch = globalThis.fetch;
const realNow = Date.now;
afterEach(() => {
  globalThis.fetch = realFetch;
  Date.now = realNow;
  forgetGateway();
});

/** A fetch that answers each path with its JSON, or with 500 while `down` is set; the paths asked are kept. */
function stub() {
  const asked: string[] = [];
  const s = { asked, down: false };
  globalThis.fetch = (async (u: string) => {
    asked.push(String(u).replace(/^\/api/, ""));
    if (s.down) return new Response('{"error":"boom"}', { status: 500 });
    const body = u.endsWith("/healthz") ? { status: "ok" } : u.endsWith("/info") ? { version: "v", public: false } : { backends: [] };
    return new Response(JSON.stringify(body), { status: 200 });
  }) as typeof fetch;
  return s;
}

test("concurrent getInfo callers cause one fetch, and the answer is reused", async () => {
  const s = stub();
  const all = await Promise.all(Array.from({ length: 8 }, () => getInfo()));
  assert.equal(s.asked.length, 1);
  assert.ok(all.every((i) => i === all[0]));
  await getInfo();
  assert.equal(s.asked.length, 1, "a later call inside the time reuses the answer");
});

test("a failed read is not kept: the next call asks again", async () => {
  const s = stub();
  s.down = true;
  await assert.rejects(getInfo());
  s.down = false;
  assert.equal((await getInfo()).version, "v");
  assert.equal(s.asked.length, 2);
});

test("forgetGateway makes the next read ask again; an aborted caller does not cancel the others", async () => {
  const s = stub();
  const ac = new AbortController();
  const gone = getServices(ac.signal);
  const stays = getServices();
  ac.abort();
  await assert.rejects(gone);
  await stays;
  assert.equal(s.asked.length, 1);
  forgetGateway();
  await getServices();
  assert.equal(s.asked.length, 2);
});

test("a poll reads health only; a failed health read forgets info and services", async () => {
  const s = stub();
  const t0 = realNow();
  for (const at of [0, 10_000, 20_000]) {
    Date.now = () => t0 + at; // the poll's own 10 s
    await getGateway();
  }
  assert.deepEqual(s.asked.filter((p) => p !== "/healthz").sort(), ["/v1/base/info", "/v1/base/services"]);
  assert.equal(s.asked.filter((p) => p === "/healthz").length, 3, "health is read on every poll");
  // health reused only inside its own short time
  const now = t0 + 20_000;
  Date.now = () => now + 4_000;
  await getHealth();
  assert.equal(s.asked.filter((p) => p === "/healthz").length, 3);
  Date.now = () => now + 10_000;
  s.down = true;
  await assert.rejects(getGateway());
  s.down = false;
  Date.now = () => now + 20_000;
  await getGateway();
  assert.equal(s.asked.filter((p) => p === "/v1/base/info").length, 2);
});

test("sharedRead with a time reads again once the answer is old; cached is that, for a minute", async () => {
  const cache = new Map<string, Promise<number>>();
  let n = 0;
  const load = () => Promise.resolve(++n);
  const t = realNow();
  await sharedRead(cache, "k", load, { ttl: 1000 });
  await sharedRead(cache, "k", load, { ttl: 1000 });
  assert.equal(n, 1);
  Date.now = () => t + 1500;
  await sharedRead(cache, "k", load, { ttl: 1000 });
  assert.equal(n, 2);
  let c = 0;
  const key = `test:${t}`;
  Date.now = () => t;
  await cached(key, async () => ++c);
  Date.now = () => t + 59_000;
  await cached(key, async () => ++c);
  assert.equal(c, 1);
  Date.now = () => t + 61_000;
  await cached(key, async () => ++c);
  assert.equal(c, 2);
});
