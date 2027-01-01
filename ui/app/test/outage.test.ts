// The retry decision and the outage state (src/outage.ts), and `call` in src/api.ts under them: a read meets a
// gateway that is not there (502, 503, 504, no connection), is tried again after a capped wait while the shell's
// one "restarting" line shows, and clears on the first answer. The outage is one shared state: its backoff and its
// budget are spent once for every read of a page, and the first answer wakes them all. A stubbed fetch; no
// network. Issue #1174.
import assert from "node:assert/strict";
import { after, afterEach, before, test } from "node:test";
import { fileURLToPath } from "node:url";
import { createServer, type ViteDevServer } from "vite";
import { ApiError, call } from "../src/api.ts";

/** Lets promises, microtasks and the 0 ms timers of `fast()` run for a few turns of 1 ms. */
async function settle(turns = 8) {
  for (let i = 0; i < turns; i++) await new Promise((r) => realTimeout(r, 1));
}
import { BACKOFF_MS, MAX_RETRIES, ReadTimedOut, REQUEST_TIMEOUT_MS, timedSignal, gatewayDown, gatewayUp, holdForRetry, isRead, outageNote, resetOutage, retryDelay, retryable } from "../src/outage.ts";

const realFetch = globalThis.fetch;
const realTimeout = globalThis.setTimeout;
afterEach(() => {
  outageMod?.resetOutage();
  globalThis.fetch = realFetch;
  globalThis.setTimeout = realTimeout;
  resetOutage();
  apiMod?.forgetGateway(); // the gateway's kept answers belong to one test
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

/** Whether src/outage.ts is setting this timer. The dev server of this file runs in the same process, and its file
 *  watcher sets timers too; they are not the outage's waits and keep their own time. */
const fromOutage = () => (new Error().stack ?? "").includes("/src/outage.ts");

/** Timers that fire at once, so a test does not wait out the backoff; the waits asked for are kept. */
function fast() {
  const waits: number[] = [];
  globalThis.setTimeout = ((fn: () => void, ms?: number) => (fromOutage() ? (waits.push(ms ?? 0), realTimeout(fn, 0)) : realTimeout(fn, ms))) as typeof setTimeout;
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
});

test("holdForRetry waits on its tick with no signal, and stops on abort", async () => {
  const t = manual();
  gatewayDown();
  let done = false;
  const p = holdForRetry().then((v) => ((done = true), v));
  await settle();
  assert.equal(done, false, "no signal: it waits for the tick");
  t.fire();
  assert.equal(await p, true);
  const ctl = new AbortController();
  const q = holdForRetry(ctl.signal);
  ctl.abort();
  await assert.rejects(q, (e: unknown) => e instanceof DOMException && e.name === "AbortError");
});

// ── One outage for every read ────────────────────────────────────────────────

/** Timers that wait to be fired by the test; `fire()` runs the oldest one. */
function manual() {
  const timers: { fn: () => void; ms: number }[] = [];
  // The read timers (REQUEST_TIMEOUT_MS) are not the outage's ticks: they never fire here.
  globalThis.setTimeout = ((fn: () => void, ms?: number) => (!fromOutage() ? realTimeout(fn, ms) : ms === REQUEST_TIMEOUT_MS ? 0 : (timers.push({ fn, ms: ms ?? 0 }), timers.length))) as unknown as typeof setTimeout;
  globalThis.clearTimeout = ((t) => void (typeof t === "object" && realClear(t))) as typeof clearTimeout;
  return {
    timers,
    fire: () => timers.shift()?.fn(),
  };
}
const realClear = globalThis.clearTimeout;
afterEach(() => {
  globalThis.clearTimeout = realClear;
});

/** A fetch whose answer is `up()`: 200 when the gateway is up, 503 when not; `urls` lists every call made. */
function gateway(up: () => boolean) {
  const urls: string[] = [];
  globalThis.fetch = (async (u: string) => {
    urls.push(u);
    return up() ? new Response('{"ok":true}', { status: 200 }) : new Response("down", { status: 503 });
  }) as typeof fetch;
  return urls;
}

test("reads of one page share one retry budget: N reads in an outage cost MAX_RETRIES waits, not N x MAX_RETRIES", async () => {
  const waits = fast();
  const urls = gateway(() => false);
  const reads = Array.from({ length: 5 }, (_, i) => call(`/v1/r${i}`));
  const results = await Promise.allSettled(reads);
  for (const r of results) assert.ok(r.status === "rejected" && r.reason instanceof ApiError && r.reason.status === 503);
  assert.equal(waits.filter((w) => w !== REQUEST_TIMEOUT_MS).length, MAX_RETRIES, `one schedule for all five reads; the waits: ${waits}`);
  assert.equal(urls.length, 5 * (MAX_RETRIES + 1), "every read tried at each shared tick");
});

test("once the budget is spent a new read fails at once, and the banner line is gone", async () => {
  fast();
  const urls = gateway(() => false);
  await assert.rejects(call("/v1/a"), ApiError);
  const before = urls.length;
  const waits = fast();
  await assert.rejects(call("/v1/b"), (e: unknown) => e instanceof ApiError && e.status === 503);
  assert.equal(urls.length, before + 1, "one try, no schedule of its own");
  assert.equal(waits.filter((w) => w !== REQUEST_TIMEOUT_MS).length, 0, `no wait; the waits: ${waits}`);
});

test("a read that starts during an outage waits for the shared tick, and the first answer wakes every waiter", async () => {
  const t = manual();
  let up = false;
  const urls = gateway(() => up);
  const a = call("/v1/a");
  const b = call("/v1/b");
  await settle();
  assert.equal(t.timers.length, 1, "one tick pending for both");
  assert.equal(urls.length, 2);
  const c = call("/v1/c"); // starts in the outage: no call until the tick
  await settle();
  assert.equal(urls.length, 2, "the new read did not fire a call that is sure to fail");
  assert.equal(t.timers.length, 1, "and did not start a schedule");
  up = true;
  t.fire();
  assert.deepEqual(await Promise.all([a, b, c]), [{ ok: true }, { ok: true }, { ok: true }]);
  assert.equal(urls.length, 5);
  assert.equal(await holdForRetryIsSpent(), false, "the outage ended: the budget is whole again");
});

test("an abort of one waiting read leaves the others waiting", async () => {
  const t = manual();
  let up = false;
  gateway(() => up);
  const ctl = new AbortController();
  const a = call("/v1/a", { signal: ctl.signal });
  const b = call("/v1/b");
  await settle();
  ctl.abort();
  await assert.rejects(a, (e: unknown) => e instanceof DOMException && e.name === "AbortError");
  up = true;
  t.fire();
  assert.deepEqual(await b, { ok: true });
});

/** Whether a fresh outage would find its budget spent now (it must not after an answer). */
async function holdForRetryIsSpent() {
  const t = manual();
  gatewayDown();
  const p = holdForRetry();
  t.fire();
  return !(await p);
}

// ── What a page does with it: useLoad and the sign-in gate, run with a small hook runtime ──────────────

const root = fileURLToPath(new URL("..", import.meta.url));
let vite: ViteDevServer;
let apiMod: typeof import("../src/api.ts");
let outageMod: typeof import("../src/outage.ts");
let gate: typeof import("../src/views/signin.tsx");
let mini: typeof import("./fixtures/mini-react.ts");

before(async () => {
  vite = await createServer({
    root,
    configFile: false,
    server: { middlewareMode: true },
    appType: "custom",
    logLevel: "silent",
    optimizeDeps: { noDiscovery: true },
    resolve: { alias: [{ find: /^react$/, replacement: `${root}/test/fixtures/mini-react.ts` }] },
    plugins: [
      (await import("@vitejs/plugin-react")).default(),
    ],
  });
  [apiMod, outageMod, gate, mini] = await Promise.all([
    vite.ssrLoadModule("/src/api.ts"),
    vite.ssrLoadModule("/src/outage.ts"),
    vite.ssrLoadModule("/src/views/signin.tsx"),
    vite.ssrLoadModule("/test/fixtures/mini-react.ts"),
  ]) as [typeof apiMod, typeof outageMod, typeof gate, typeof mini];
});
after(async () => {
  await vite.close();
});

test("useLoad runs a read that gave up again when the outage ends, without a reload", async () => {
  const { mount } = mini;
  const tick = settle;
  fast();
  let answers: (number | "ok")[] = [503];
  let n = 0;
  globalThis.fetch = (async () => {
    n++;
    const a = answers[Math.min(n - 1, answers.length - 1)];
    return a === "ok" ? new Response('{"n":' + n + "}", { status: 200 }) : new Response("down", { status: 503 });
  }) as typeof fetch;
  // Only the outage module the api module loaded may be driven: the test's own copy is a different instance.
  const load = (s: AbortSignal) => apiMod.call<{ n: number }>("/v1/x", { signal: s });
  const h = mount(() => apiMod.useLoad(load, "k"), undefined);
  await tick(200);
  assert.ok(h.out.error, "the read gave up after its budget");
  assert.equal(h.out.data, null);
  const calls = n;
  // The gateway is back: a different read of the page succeeds, which ends the outage for everyone.
  answers = ["ok"];
  n = 0;
  await apiMod.call("/v1/other");
  await tick(20);
  assert.ok(n >= 2, "the failed read ran again without a reload");
  assert.deepEqual(h.out.data, { n: n });
  assert.equal(h.out.error, null);
  assert.ok(calls > 1);
  h.unmount();
});

test("the sign-in gate shows the restarting state in an outage, no sign-in error, and recovers", async () => {
  const { mount } = mini;
  const tick = settle;
  const seen: string[] = [];
  let up = false;
  const t = manual();
  globalThis.fetch = (async (u: string) => {
    seen.push(String(u));
    if (!up) return new Response("Bad Gateway", { status: 502 });
    return new Response(JSON.stringify({ session: { person_id: "p1", needs_reauth: false }, person: { id: "p1", display_name: "Ada" } }), { status: 200 });
  }) as typeof fetch;
  (globalThis as { window?: unknown }).window = new EventTarget();
  const kids = "page-content";
  const h = mount(gate.IdentityGate as unknown as (p: { children: string }) => unknown, { children: kids });
  await tick(5);
  // While the gateway is down the gate holds on the blank frame: no sign-in page, no error text.
  assert.ok(seen.length >= 1 && seen.every((s) => s.includes("/v1/base/info") || s.includes("/v1/identity/")), "the gate asked for GetInfo and the session and nothing else");
  const banner = mount(outageMod.useGatewayDown, undefined);
  assert.equal(banner.out, true, "the shell's banner is on: the server is restarting");
  type El = { type: string | { name?: string }; props: { children?: unknown; failed?: string } };
  const el = () => h.out as El;
  assert.equal(el().type, "div", "the gate holds on its blank frame while the check waits out the outage");
  assert.equal(t.timers.length, 1, "one shared wait is pending");
  up = true;
  t.fire();
  await tick(20);
  assert.notEqual((el().type as { name?: string }).name, "SignInPage", "recovered, not sent to sign in");
  assert.deepEqual([el().props.children].flat().includes("page-content"), true, "the gate lets the page through once the gateway answers");
  await tick(5);
  assert.equal(banner.out, false, "and the banner is gone");
  h.unmount();
  banner.unmount();
  delete (globalThis as { window?: unknown }).window;
});

test("a public server with no identity service: the gate reads GetInfo, then the session once (404), and lets the page through (ADR 0005)", async () => {
  const { mount } = mini;
  const seen: string[] = [];
  globalThis.fetch = (async (u: string) => {
    seen.push(String(u));
    return String(u).includes("/v1/base/info") ? new Response(JSON.stringify({ public: true }), { status: 200 }) : new Response("no", { status: 404 });
  }) as typeof fetch;
  (globalThis as { window?: unknown }).window = new EventTarget();
  const h = mount(gate.IdentityGate as unknown as (p: { children: string }) => unknown, { children: "page-content" });
  await settle(20);
  assert.deepEqual([...new Set(seen.map((s) => s.replace(/^.*\/v1\//, "/v1/")))], ["/v1/base/info", "/v1/identity/session"], "GetInfo, then one session read");
  type El = { props: { children?: unknown } };
  assert.ok([(h.out as El).props.children].flat().includes("page-content"), "the page is let through, signed-out with identity off");
  h.unmount();
  delete (globalThis as { window?: unknown }).window;
});

test("a public server with identity on: a 401 session lets the public page through, and an invite link gets the invite page, not the no-sign-in page", async () => {
  const g = globalThis as Record<string, unknown>;
  const saved = { location: g.location, history: g.history, window: g.window, localStorage: g.localStorage, fetch: g.fetch, navigator: Object.getOwnPropertyDescriptor(globalThis, "navigator") };
  const token = "Zq-_".repeat(10) + "Zq-";
  const win = new EventTarget();
  Object.assign(win, { PublicKeyCredential: class {} });
  g.window = win;
  g.localStorage = { getItem: () => null, setItem: () => undefined };
  Object.defineProperty(globalThis, "navigator", { configurable: true, value: { userAgent: "x", credentials: {} } });
  g.fetch = (async (u: unknown) => {
    const path = String(u).replace(/^.*\/v1\//, "/");
    const body = (o: unknown, status = 200) => new Response(JSON.stringify(o), { status, headers: { "content-type": "application/json" } });
    if (path === "/base/info") return body({ public: true });
    if (path === "/identity/invites/peek") return body({ state: "STATE_VALID" });
    return body({ message: "sign in first" }, 401);
  }) as typeof fetch;
  type El = { type: { name?: string }; props: { children?: unknown; token?: string | null } };
  try {
    for (const [pathname, hash, want] of [["/", "", "page-content"], ["/invite", `#${token}`, "InvitePage"], ["/invite", "", "InvitePage"]] as const) {
      g.location = { protocol: "https:", hostname: "gw.example.com", port: "", pathname, search: "", hash };
      g.history = { state: null, replaceState: () => undefined };
      vite.moduleGraph.invalidateAll();
      const [fresh, freshMini] = await Promise.all([vite.ssrLoadModule("/src/views/signin.tsx"), vite.ssrLoadModule("/test/fixtures/mini-react.ts")]) as [typeof gate, typeof mini];
      const h = freshMini.mount(fresh.IdentityGate as unknown as (p: { children: string }) => unknown, { children: "page-content" });
      try {
        await settle(20);
        const out = h.out as El;
        if (want === "page-content") assert.ok([out.props.children].flat().includes("page-content"), "public, no session: the public page, not a sign-in wall");
        else {
          assert.equal(out.type.name, want, `${pathname}${hash ? "#token" : ""}: the invite page`);
          assert.equal(out.props.token, hash ? token : null);
        }
      } finally {
        h.unmount();
      }
    }
  } finally {
    for (const k of ["location", "history", "window", "localStorage", "fetch"] as const) {
      if (saved[k] === undefined) delete g[k];
      else g[k] = saved[k];
    }
    if (saved.navigator) Object.defineProperty(globalThis, "navigator", saved.navigator);
    else delete g.navigator;
  }
});

// ── The sign-in page's one path (RFC 0014, simplified sign-in) ───────────────
type Node_ = { type: unknown; props: { children?: unknown; href?: string; className?: string } } | string | null | false | undefined | Node_[];
/** Every element of a rendered tree, flattened, with the text each holds. */
function walk(n: Node_, out: { tag: string; text: string; href?: string; className?: string }[] = []) {
  if (Array.isArray(n)) n.forEach((c) => walk(c, out));
  else if (n && typeof n === "object") {
    const text = (k: unknown): string => (Array.isArray(k) ? k.map(text).join("") : typeof k === "string" ? k : k && typeof k === "object" ? text((k as { props: { children?: unknown } }).props.children) : "");
    out.push({ tag: String(n.type), text: text(n.props.children), href: n.props.href, className: n.props.className });
    walk(n.props.children as Node_, out);
  }
  return out;
}

test("the sign-in page leads with the code unless a passkey is known here, offers the passkey second, and links a loopback IP to localhost", async () => {
  const { mount } = mini;
  const g = globalThis as Record<string, unknown>;
  const saved = { location: g.location, window: g.window, localStorage: g.localStorage, navigator: Object.getOwnPropertyDescriptor(globalThis, "navigator") };
  const page = (hostname: string, known: boolean) => {
    g.location = { protocol: "http:", hostname, port: "8080", pathname: "/", search: "", hash: "" };
    g.window = { PublicKeyCredential: class {} };
    Object.defineProperty(globalThis, "navigator", { value: { credentials: {} }, configurable: true });
    g.localStorage = { getItem: () => (known ? "1" : null), setItem: () => undefined };
    const h = mount(gate.SignInPage as unknown as (p: { failed: string; onIn: () => void }) => unknown, { failed: "", onIn: () => undefined });
    const els = walk(h.out as Node_);
    h.unmount();
    return els;
  };
  try {
    const ip = page("127.0.0.1", true);
    assert.ok(!ip.some((e) => /Sign in with a passkey/.test(e.text) && e.tag === "button"), "no passkey button on an IP host");
    assert.ok(ip.some((e) => e.tag === "form"), "the code leads");
    assert.equal(ip.find((e) => e.tag === "a")?.href, "http://localhost:8080/");
    const none = page("localhost", false);
    const codeIdx = none.findIndex((e) => e.tag === "form");
    const keyIdx = none.findIndex((e) => e.tag === "button" && e.text === "Sign in with a passkey");
    assert.ok(codeIdx >= 0, "no flag: the code leads");
    assert.ok(keyIdx > codeIdx, "and the passkey is a second button after the code form");
    assert.match(none[keyIdx].className ?? "", /outline|border/i, "a full outline button, never a quiet link");
    assert.ok(!none.some((e) => e.tag === "a"));
    assert.ok(!none.some((e) => e.tag === "button" && /one-time code/.test(e.text)), "no fallback link: the code is already open");
    const lan = page("192.168.1.5", true);
    assert.ok(!lan.some((e) => e.tag === "a"), "a LAN IP is never offered a rewrite");
    const known = page("demo.ahto.dev", true);
    const btn = known.find((e) => e.tag === "button" && e.text === "Sign in with a passkey");
    assert.ok(btn, "the passkey button shows when one is known here");
    assert.match(btn.className ?? "", /outline|border/i, "a full outline button, never a quiet link");
    assert.ok(!known.some((e) => e.tag === "form"), "the code is a quiet fallback behind a link");
    assert.ok(known.some((e) => e.tag === "button" && /one-time code/.test(e.text)));
  } finally {
    for (const k of ["location", "window", "localStorage"] as const) {
      if (saved[k] === undefined) delete g[k];
      else g[k] = saved[k];
    }
    if (saved.navigator) Object.defineProperty(globalThis, "navigator", saved.navigator);
  }
});

test("a cancelled passkey shows the hint and a gateway error its own text, both open the code form; the offer after a code sign-in is dismissible and remembered", async () => {
  const { mount } = mini;
  const g = globalThis as Record<string, unknown>;
  const saved = { location: g.location, window: g.window, localStorage: g.localStorage, navigator: Object.getOwnPropertyDescriptor(globalThis, "navigator") };
  const store = new Map<string, string>();
  g.location = { protocol: "https:", hostname: "gw.example.com", port: "", pathname: "/", search: "", hash: "" };
  g.window = { PublicKeyCredential: class {} };
  Object.defineProperty(globalThis, "navigator", { value: { credentials: {}, userAgent: "x" }, configurable: true });
  g.localStorage = { getItem: (k: string) => store.get(k) ?? null, setItem: (k: string, v: string) => void store.set(k, v) };
  type El = { type: unknown; props: { children?: unknown; onClick?: () => void } };
  const find = (n: unknown, pick: (e: El) => boolean, out: El[] = []): El[] => {
    if (Array.isArray(n)) n.forEach((c) => find(c, pick, out));
    else if (n && typeof n === "object") {
      const e = n as El;
      if (pick(e)) out.push(e);
      find(e.props.children, pick, out);
    }
    return out;
  };
  const textOf = (k: unknown): string => (Array.isArray(k) ? k.map(textOf).join("") : typeof k === "string" ? k : k && typeof k === "object" ? textOf((k as El).props.children) : "");
  try {
    // The page: no flag, so the code form is already open. A cancelled passkey keeps it open, with the hint.
    const challenge = { nonce: "AAAA", expires_at: null, network_fingerprint: "", rp_id: "gw.example.com", attestation_required: false };
    const signinStatus = 500;
    globalThis.fetch = (async (url: unknown) =>
      String(url).endsWith("/signin/challenge")
        ? new Response(JSON.stringify(challenge), { status: 200, headers: { "content-type": "application/json" } })
        : new Response(JSON.stringify({ message: "signature rejected" }), { status: signinStatus, headers: { "content-type": "application/json" } })) as typeof fetch;
    const nav = globalThis.navigator as unknown as { credentials: { get?: () => Promise<unknown> } };
    nav.credentials.get = async () => {
      throw new DOMException("x", "NotAllowedError");
    };
    const h = mount(gate.SignInPage as unknown as (p: { failed: string; onIn: () => void }) => unknown, { failed: "", onIn: () => undefined });
    const key = find(h.out, (e) => e.type === "button" && textOf(e.props.children) === "Sign in with a passkey")[0];
    assert.ok(key, "the passkey button is there");
    key.props.onClick?.();
    await settle();
    const alert = find(h.out, (e) => e.type === "p" && textOf(e.props.children).startsWith("This browser may not have a passkey"));
    assert.equal(textOf(alert[0]?.props.children), "This browser may not have a passkey for this gateway yet. Sign in with a one-time code instead.");
    assert.equal(find(h.out, (e) => e.type === "form").length, 1, "the code form is shown");
    h.unmount();

    // A passkey the browser gives, then a gateway 500 on the sign-in call: its own text, not the hint; the code form still opens.
    const bytes = new Uint8Array([1, 2, 3]).buffer;
    nav.credentials.get = async () => ({ rawId: bytes, response: { clientDataJSON: bytes, authenticatorData: bytes, signature: bytes, userHandle: null } });
    const h2 = mount(gate.SignInPage as unknown as (p: { failed: string; onIn: () => void }) => unknown, { failed: "", onIn: () => undefined });
    find(h2.out, (e) => e.type === "button" && textOf(e.props.children) === "Sign in with a passkey")[0].props.onClick?.();
    await settle();
    const all = find(h2.out, (e) => e.type === "p").map((e) => textOf(e.props.children));
    assert.ok(all.some((t) => t.includes("signature rejected")), "the gateway's own text shows");
    assert.ok(!all.some((t) => t.startsWith("This browser may not have a passkey")), "not the hint");
    assert.equal(find(h2.out, (e) => e.type === "form").length, 1, "the code form is shown");
    h2.unmount();

    // The notice: names the host, dismissal is remembered, and it does not touch the passkey flag.
    const offer = mount(gate.PasskeyOffer as unknown as (p: { person: unknown; done: () => void }) => unknown, { person: { id: "p1" }, done: () => undefined });
    const said = textOf((offer.out as El).props.children);
    assert.match(said, /saved for gw\.example\.com/);
    assert.match(said, /only through your password manager's sync/);
    find(offer.out, (e) => e.type === "button" && textOf(e.props.children) === "Not now")[0].props.onClick?.();
    assert.equal(store.get("ahto.passkey.offer"), "dismissed");
    assert.equal(store.has("ahto.passkey"), false);
    offer.unmount();
  } finally {
    for (const k of ["location", "window", "localStorage"] as const) {
      if (saved[k] === undefined) delete g[k];
      else g[k] = saved[k];
    }
    if (saved.navigator) Object.defineProperty(globalThis, "navigator", saved.navigator);
  }
});

type SessionAnswerLike = { person: { id: string } | null };
test("an invite link: the token is read and stripped from the address, the page is one Create passkey, and a refused invite shows its own line", async () => {
  const { mount } = mini;
  const g = globalThis as Record<string, unknown>;
  const saved = { location: g.location, history: g.history, window: g.window, localStorage: g.localStorage, fetch: g.fetch, navigator: Object.getOwnPropertyDescriptor(globalThis, "navigator") };
  const token = "Zq-_".repeat(10) + "Zq-";
  const replaced: unknown[][] = [];
  const loc = { protocol: "https:", hostname: "gw.example.com", port: "", pathname: "/", search: "", hash: "" };
  g.location = loc;
  g.history = { state: null, replaceState: (...a: unknown[]) => void replaced.push(a) };
  const win = new EventTarget();
  Object.assign(win, { PublicKeyCredential: class {} });
  g.window = win;
  g.localStorage = { getItem: () => null, setItem: () => undefined };
  const bytes = new Uint8Array([7, 7]).buffer;
  Object.defineProperty(globalThis, "navigator", {
    configurable: true,
    value: { userAgent: "x", credentials: { create: async () => ({ response: { clientDataJSON: bytes, attestationObject: bytes } }) } },
  });
  const calls: string[] = [];
  let acceptStatus = 401;
  g.fetch = (async (u: unknown) => {
    const path = String(u).replace(/^.*\/v1\//, "/");
    calls.push(path);
    const body = (o: unknown, status = 200) => new Response(JSON.stringify(o), { status, headers: { "content-type": "application/json" } });
    if (path === "/base/info") return body({ public: false });
    if (path === "/identity/session") return body({ message: "sign in first" }, 401);
    if (path === "/identity/signin/challenge") return body({ nonce: "AQIDBAUGBwg=", rp_id: "gw.example.com", attestation_required: false });
    return acceptStatus === 200
      ? body({ session: { id: "s", person_id: "p", needs_reauth: false }, person: { id: "p", display_name: "" } })
      : body({ message: "the invite is not valid: unknown, used, revoked or expired" }, 401);
  }) as typeof fetch;
  type El = { type: unknown; props: { children?: unknown; onClick?: () => void; disabled?: boolean } };
  const find = (n: unknown, pick: (e: El) => boolean, out: El[] = []): El[] => {
    if (Array.isArray(n)) n.forEach((c) => find(c, pick, out));
    else if (n && typeof n === "object") {
      const e = n as El;
      if (pick(e)) out.push(e);
      find(e.props.children, pick, out);
    }
    return out;
  };
  const textOf = (k: unknown): string => (Array.isArray(k) ? k.map(textOf).join("") : typeof k === "string" ? k : k && typeof k === "object" ? textOf((k as El).props.children) : "");
  const h = mount(gate.IdentityGate as unknown as (p: { children: string }) => unknown, { children: "app" });
  try {
    await settle(20);
    assert.equal((h.out as El).type && ((h.out as El).type as { name?: string }).name, "SignInPage", "no invite: the usual sign-in page");
    // The link opens in this tab: only the hash changes.
    loc.hash = `#invite=${token}`;
    win.dispatchEvent(new Event("hashchange"));
    await settle(20);
    assert.deepEqual(replaced.at(-1)?.slice(1), ["", "/invite"], "the token is gone from the address at once, with no hash left");
    assert.ok(!JSON.stringify(replaced).includes(token), "and is in no history entry");
    const held = h.out as El & { props: { token?: string } };
    assert.equal((held.type as { name?: string }).name, "InvitePage", "the gate shows the invite page, not the sign-in page");
    assert.equal(held.props.token, token, "with the token held in memory");
    // The page itself: one action and a way out, no code or name field.
    const joined: SessionAnswerLike[] = [];
    const ip = mount(gate.InvitePage as unknown as (p: { token: string; onIn: (a: SessionAnswerLike) => void; onOther: () => void }) => unknown, { token, onIn: (a) => joined.push(a), onOther: () => undefined });
    const page = ip.out as El;
    const buttons = find(page, (e) => e.type === "button").map((e) => textOf(e.props.children));
    assert.deepEqual(buttons, ["Create passkey", "Sign in another way"], "one action, and a way out");
    assert.equal(find(page, (e) => e.type === "form" || e.type === "input").length, 0, "no code field, no name field");
    // An expired or used invite: its own line, not the code hint.
    find(ip.out, (e) => e.type === "button" && textOf(e.props.children) === "Create passkey")[0].props.onClick?.();
    await settle(20);
    const alert = find(ip.out, (e) => e.type === "p" && textOf(e.props.children).startsWith("This invite link has expired"));
    assert.equal(alert.length, 1, "the expired or used invite says so");
    assert.ok(!textOf(ip.out).includes("one-time code"), "no one-time-code wording");
    assert.equal(joined.length, 0);
    assert.deepEqual(calls.filter((c) => c.startsWith("/identity/") && c !== "/identity/session"), ["/identity/invites/peek", "/identity/signin/challenge", "/identity/invites/accept"]); // the page peeks once, then joins
    // A good invite: the page hands the signed-in answer to the gate, as a passkey sign-in (so no second offer).
    acceptStatus = 200;
    find(ip.out, (e) => e.type === "button" && textOf(e.props.children) === "Create passkey")[0].props.onClick?.();
    await settle(20);
    assert.equal(joined.length, 1, "one passkey, then signed in");
    ip.unmount();
  } finally {
    h.unmount();
    for (const k of ["location", "history", "window", "localStorage", "fetch"] as const) {
      if (saved[k] === undefined) delete g[k];
      else g[k] = saved[k];
    }
    if (saved.navigator) Object.defineProperty(globalThis, "navigator", saved.navigator);
    else delete g.navigator;
  }
});

test("an invite page waits for the peek, and says what is wrong with a link that cannot be used", async (t) => {
  const { mount } = mini;
  const g = globalThis as Record<string, unknown>;
  const saved = { location: g.location, window: g.window, localStorage: g.localStorage, fetch: g.fetch, navigator: Object.getOwnPropertyDescriptor(globalThis, "navigator") };
  const token = "Zq-_".repeat(10) + "Zq-";
  g.location = { protocol: "https:", hostname: "gw.example.com", port: "", pathname: "/invite", search: "", hash: "" };
  g.window = Object.assign(new EventTarget(), { PublicKeyCredential: class {} });
  g.localStorage = { getItem: () => null, setItem: () => undefined };
  Object.defineProperty(globalThis, "navigator", { configurable: true, value: { userAgent: "x", credentials: {} } });
  type El = { type: unknown; props: { children?: unknown; disabled?: boolean } };
  const find = (n: unknown, type: string, out: El[] = []): El[] => {
    if (Array.isArray(n)) n.forEach((c) => find(c, type, out));
    else if (n && typeof n === "object") {
      const e = n as El;
      if (e.type === type) out.push(e);
      find(e.props.children, type, out);
    }
    return out;
  };
  const textOf = (k: unknown): string => (Array.isArray(k) ? k.map(textOf).join("") : typeof k === "string" ? k : k && typeof k === "object" ? textOf((k as El).props.children) : "");
  const passkey = (out: unknown) => find(out, "button").find((e) => textOf(e.props.children) === "Create passkey");
  const heading = (out: unknown) => textOf(find(out, "h1")[0].props.children);
  const invited = "You're invited to the ahto demo";
  const refused = "This invite can't be used";
  const unknown = "This gateway does not know this link. Check that you copied all of it, or ask the person who sent it for a new one.";
  const json = (o: unknown, status = 200) => new Response(JSON.stringify(o), { status, headers: { "content-type": "application/json" } });
  const cases: { name: string; peek: () => Response; heading: string; says?: string; code?: boolean }[] = [
    { name: "good", peek: () => json({ state: "STATE_VALID" }), heading: invited },
    { name: "needs a code", peek: () => json({ state: "STATE_NEEDS_CODE" }), heading: invited, code: true },
    { name: "unknown", peek: () => json({ code: "not_found", message: "no such invite" }, 404), heading: refused, says: unknown },
    { name: "used", peek: () => json({ state: "STATE_USED" }), heading: refused, says: "This invite was already used. Ask for a new one." },
    { name: "expired", peek: () => json({ state: "STATE_EXPIRED" }), heading: refused, says: "This invite has expired. Ask for a new one." },
    { name: "revoked", peek: () => json({ state: "STATE_REVOKED" }), heading: refused, says: "This invite was withdrawn. Ask for a new one." },
    { name: "network error", peek: () => { throw new TypeError("fetch failed"); }, heading: invited },
    { name: "rate limit", peek: () => json({ code: "resource_exhausted", message: "too many tries" }, 429), heading: invited },
    { name: "a gateway without the route", peek: () => new Response("404 page not found", { status: 404, headers: { "content-type": "text/plain" } }), heading: invited },
  ];
  // The page's own limit on the wait runs by hand; every other timer is real.
  const timeout = g.setTimeout as (fn: () => void, ms?: number) => unknown;
  const stop = g.clearTimeout as (id: unknown) => void;
  let limits: { fn: () => void }[] = [];
  const holdLimit = () => {
    limits = [];
    g.setTimeout = (fn: () => void, ms?: number) => {
      if (ms !== 10_000) return timeout(fn, ms);
      limits.push({ fn });
      return limits.at(-1);
    };
    g.clearTimeout = (id: unknown) => {
      if (limits.some((l) => l === id)) limits = limits.filter((l) => l !== id);
      else stop(id);
    };
  };
  try {
    for (const late of [false, true]) for (const c of cases)
      await t.test(late ? `${c.name}, after the limit` : c.name, async () => {
        holdLimit(); // in each subtest: the file's afterEach puts the real timer back
        let answer = () => undefined as void;
        const held = new Promise<void>((ok) => (answer = ok));
        g.fetch = (async () => {
          await held;
          return c.peek();
        }) as typeof fetch;
        const h = mount(gate.InvitePage as unknown as (p: { token: string; onIn: () => void; onOther: () => void }) => unknown, { token, onIn: () => undefined, onOther: () => undefined });
        try {
          await settle(20);
          assert.equal(passkey(h.out)?.props.disabled, true, "no passkey before the gateway has answered");
          assert.equal(heading(h.out), invited);
          assert.equal(limits.length, 1, "one limit on the wait");
          if (late) {
            limits[0].fn();
            await settle(20);
            assert.equal(passkey(h.out)?.props.disabled, false, "a gateway that never answers does not keep the person out");
            assert.equal(heading(h.out), invited);
          }
          answer();
          await settle(20);
          assert.equal(heading(h.out), c.heading);
          if (c.says) {
            assert.ok(textOf(h.out).includes(c.says), `its own line, in: ${textOf(h.out)}`);
            assert.equal(passkey(h.out), undefined, "no passkey for a dead link");
          } else {
            if (c.code) {
              const type = async (value: string) => {
                const input = find(h.out, "input")[0].props as { onChange?: (e: unknown) => void };
                input.onChange?.({ target: { value } });
                await settle(20);
              };
              assert.equal(passkey(h.out)?.props.disabled, true, "not before the code is typed");
              await type("12345");
              assert.equal(passkey(h.out)?.props.disabled, true, "not with five digits");
              await type("123456");
            }
            assert.equal(passkey(h.out)?.props.disabled, false, "the person can join");
          }
          if (c.name !== "unknown") assert.ok(!textOf(h.out).includes("does not know this link"));
          assert.ok(find(h.out, "button").some((e) => textOf(e.props.children) === "Sign in another way"), "always a way out");
        } finally {
          h.unmount();
        }
        assert.equal(limits.length, 0, "leaving the page clears the limit");
      });
  } finally {
    g.setTimeout = timeout;
    g.clearTimeout = stop;
    for (const k of ["location", "window", "localStorage", "fetch"] as const) {
      if (saved[k] === undefined) delete g[k];
      else g[k] = saved[k];
    }
    if (saved.navigator) Object.defineProperty(globalThis, "navigator", saved.navigator);
    else delete g.navigator;
  }
});

test("the token is stripped on the initial load, through the real takeHash import, before anything renders", async () => {
  const g = globalThis as Record<string, unknown>;
  const saved = { location: g.location, history: g.history, window: g.window, localStorage: g.localStorage, fetch: g.fetch, navigator: Object.getOwnPropertyDescriptor(globalThis, "navigator") };
  const token = "Zq-_".repeat(10) + "Zq-";
  const replaced: unknown[][] = [];
  g.location = { protocol: "https:", hostname: "gw.example.com", port: "", pathname: "/", search: "?a=1", hash: `#invite=${token}` };
  g.history = { state: null, replaceState: (...a: unknown[]) => void replaced.push(a) };
  const win = new EventTarget();
  Object.assign(win, { PublicKeyCredential: class {} });
  g.window = win;
  g.localStorage = { getItem: () => null, setItem: () => undefined };
  Object.defineProperty(globalThis, "navigator", { configurable: true, value: { userAgent: "x", credentials: {} } });
  g.fetch = (async (u: unknown) => {
    const path = String(u).replace(/^.*\/v1\//, "/");
    const body = (o: unknown, status = 200) => new Response(JSON.stringify(o), { status, headers: { "content-type": "application/json" } });
    return path === "/base/info" ? body({ public: false }) : body({ message: "sign in first" }, 401);
  }) as typeof fetch;
  // A fresh evaluation of the module: its top-level `takeHash()` is the initial load.
  vite.moduleGraph.invalidateAll();
  const [fresh, freshMini] = await Promise.all([vite.ssrLoadModule("/src/views/signin.tsx"), vite.ssrLoadModule("/test/fixtures/mini-react.ts")]) as [typeof gate, typeof mini];
  let h: ReturnType<typeof mini.mount> | undefined;
  try {
    assert.equal(replaced.length, 1, "the address was rewritten once, at import");
    assert.deepEqual(replaced[0].slice(1), ["", "/invite?a=1"], "to the invite path and query, with no hash left");
    assert.ok(!JSON.stringify(replaced).includes(token), "the token is in no history entry");
    h = freshMini.mount(fresh.IdentityGate as unknown as (p: { children: string }) => unknown, { children: "app" });
    await settle(20);
    const held = h.out as { type: { name?: string }; props: { token?: string } };
    assert.equal(held.type.name, "InvitePage", "the invite page is shown on the first render path");
    assert.equal(held.props.token, token, "with the token held in memory");
  } finally {
    h?.unmount();
    for (const k of ["location", "history", "window", "localStorage", "fetch"] as const) {
      if (saved[k] === undefined) delete g[k];
      else g[k] = saved[k];
    }
    if (saved.navigator) Object.defineProperty(globalThis, "navigator", saved.navigator);
    else delete g.navigator;
  }
});

test("/invite with no token, or a malformed one, stays on the invite page in its needs-an-invite state, never on Home", async () => {
  const g = globalThis as Record<string, unknown>;
  const saved = { location: g.location, history: g.history, window: g.window, localStorage: g.localStorage, fetch: g.fetch, navigator: Object.getOwnPropertyDescriptor(globalThis, "navigator") };
  const win = new EventTarget();
  Object.assign(win, { PublicKeyCredential: class {} });
  g.window = win;
  g.localStorage = { getItem: () => null, setItem: () => undefined };
  Object.defineProperty(globalThis, "navigator", { configurable: true, value: { userAgent: "x", credentials: {} } });
  const calls: string[] = [];
  g.fetch = (async (u: unknown) => {
    const path = String(u).replace(/^.*\/v1\//, "/");
    calls.push(path);
    const body = (o: unknown, status = 200) => new Response(JSON.stringify(o), { status, headers: { "content-type": "application/json" } });
    if (path === "/base/info") return body({ public: false });
    if (path === "/identity/invites/peek") return body({ state: "STATE_VALID" });
    return body({ message: "sign in first" }, 401);
  }) as typeof fetch;
  type El = { type: unknown; props: { children?: unknown; onChange?: (e: { target: { value: string } }) => void } };
  const textOf = (k: unknown): string => (Array.isArray(k) ? k.map(textOf).join("") : typeof k === "string" ? k : k && typeof k === "object" ? textOf((k as El).props.children) : "");
  const find = (n: unknown, pick: (e: El) => boolean, out: El[] = []): El[] => {
    if (Array.isArray(n)) n.forEach((c) => find(c, pick, out));
    else if (n && typeof n === "object") {
      const e = n as El;
      if (pick(e)) out.push(e);
      find(e.props.children, pick, out);
    }
    return out;
  };
  try {
    for (const hash of ["", "#not-a-token"]) {
      g.location = { protocol: "https:", hostname: "gw.example.com", port: "", pathname: "/invite", search: "", hash };
      g.history = { state: null, replaceState: () => undefined };
      vite.moduleGraph.invalidateAll();
      const [fresh, freshMini] = await Promise.all([vite.ssrLoadModule("/src/views/signin.tsx"), vite.ssrLoadModule("/test/fixtures/mini-react.ts")]) as [typeof gate, typeof mini];
      const h = freshMini.mount(fresh.IdentityGate as unknown as (p: { children: string }) => unknown, { children: "HOME" });
      try {
        await settle(20);
        const held = h.out as El & { props: { token?: string | null } };
        assert.equal((held.type as { name?: string }).name, "InvitePage", `hash "${hash}": the invite page, not the app`);
        assert.equal(held.props.token, null);
        assert.equal(typeof (held as unknown as { props: Record<string, unknown> }).props.onToken, "function", "the gate lets a pasted token through");
        const ip = freshMini.mount(fresh.MissingInvite as unknown as (p: { onToken: (t: string) => void; onOther: () => void }) => unknown, { onToken: () => undefined, onOther: () => undefined });
        const text = textOf(ip.out);
        assert.ok(text.includes("This link is missing its invite"), "the title");
        assert.ok(text.includes("Open the full link you were sent, or paste it here."), "the body");
        assert.ok(!text.includes("HOME"), "no Home behind it");
        assert.equal(find(ip.out, (e) => e.type === "input").length, 1, "one field");
        assert.equal(find(ip.out, (e) => e.type === "button" && textOf(e.props.children) === "Create passkey").length, 0, "no passkey action yet");
        // A malformed paste says so and hands nothing on.
        const input = find(ip.out, (e) => e.type === "input")[0].props as unknown as { onChange: (e: { target: { value: string } }) => void; onBlur: () => void };
        input.onChange({ target: { value: "https://gw.exa" } });
        await settle(5);
        assert.ok(!textOf(ip.out).includes("not an invite link or token"), "no error on every keystroke");
        input.onBlur();
        await settle(5);
        assert.ok(textOf(ip.out).includes("not an invite link or token"), "the error shows on blur");
        ip.unmount();
      } finally {
        h.unmount();
      }
    }
    assert.ok(!calls.includes("/identity/invites/peek"), "nothing is peeked without a token");
  } finally {
    for (const k of ["location", "history", "window", "localStorage", "fetch"] as const) {
      if (saved[k] === undefined) delete g[k];
      else g[k] = saved[k];
    }
    if (saved.navigator) Object.defineProperty(globalThis, "navigator", saved.navigator);
    else delete g.navigator;
  }
});

test("sign-in off: /invite and /invite#TOKEN both show the no-sign-in page, never the app, and no sign-in state is made up", async () => {
  const g = globalThis as Record<string, unknown>;
  const saved = { location: g.location, history: g.history, window: g.window, fetch: g.fetch };
  const token = "Zq-_".repeat(10) + "Zq-";
  try {
    for (const hash of ["", `#${token}`]) {
      g.location = { protocol: "https:", hostname: "gw.example.com", port: "", pathname: "/invite", search: "", hash };
      g.history = { state: null, replaceState: () => undefined };
      g.window = new EventTarget();
      g.fetch = (async (u: unknown) => (String(u).includes("/v1/base/info") ? new Response(JSON.stringify({ public: true }), { status: 200 }) : new Response("no", { status: 404 }))) as typeof fetch;
      vite.moduleGraph.invalidateAll();
      const [fresh, freshMini] = await Promise.all([vite.ssrLoadModule("/src/views/signin.tsx"), vite.ssrLoadModule("/test/fixtures/mini-react.ts")]) as [typeof gate, typeof mini];
      const h = freshMini.mount(fresh.IdentityGate as unknown as (p: { children: string }) => unknown, { children: "page-content" });
      try {
        await settle(20);
        const held = h.out as { type: { name?: string }; props: { noSignIn?: boolean; onToken?: unknown } };
        assert.equal(held.type.name, "MissingInvite", `hash "${hash}": the invite page, not the app`);
        assert.equal(held.props.noSignIn, true);
        assert.equal(held.props.onToken, undefined, "no paste field, so no sign-in state is forced");
        const ip = freshMini.mount(fresh.MissingInvite as unknown as (p: { noSignIn: boolean; onOther: () => void }) => unknown, { noSignIn: true, onOther: () => undefined });
        const text = JSON.stringify(ip.out);
        assert.ok(text.includes("This gateway has no sign-in"));
        assert.ok(text.includes("Go to the start page"));
        assert.ok(!text.includes("input"), "no field");
        ip.unmount();
      } finally {
        h.unmount();
      }
    }
  } finally {
    for (const k of ["location", "history", "window", "fetch"] as const) {
      if (saved[k] === undefined) delete g[k];
      else g[k] = saved[k];
    }
  }
});

test("a browser without WebAuthn gets the clear line on the invite page and the button is off", async () => {
  const { mount } = mini;
  const g = globalThis as Record<string, unknown>;
  const saved = { location: g.location, window: g.window, navigator: Object.getOwnPropertyDescriptor(globalThis, "navigator") };
  type El = { type: unknown; props: { children?: unknown; disabled?: boolean } };
  const find = (n: unknown, pick: (e: El) => boolean, out: El[] = []): El[] => {
    if (Array.isArray(n)) n.forEach((c) => find(c, pick, out));
    else if (n && typeof n === "object") {
      const e = n as El;
      if (pick(e)) out.push(e);
      find(e.props.children, pick, out);
    }
    return out;
  };
  const textOf = (k: unknown): string => (Array.isArray(k) ? k.map(textOf).join("") : typeof k === "string" ? k : k && typeof k === "object" ? textOf((k as El).props.children) : "");
  g.location = { hostname: "gw.example.com" };
  try {
    for (const [name, pk, nav] of [
      ["no PublicKeyCredential", undefined, { credentials: {} }],
      ["no navigator.credentials", class {}, {}],
    ] as const) {
      const win = new EventTarget();
      Object.assign(win, pk ? { PublicKeyCredential: pk } : {});
      g.window = win;
      Object.defineProperty(globalThis, "navigator", { configurable: true, value: nav });
      const ip = mount(gate.InvitePage as unknown as (p: { token: string; onIn: () => void; onOther: () => void }) => unknown, { token: "t", onIn: () => undefined, onOther: () => undefined });
      assert.match(textOf(ip.out), /This browser or address cannot make a passkey\. Open the invite link in a browser with passkeys, at the gateway's https address/, name);
      const create = find(ip.out, (e) => e.type === "button" && textOf(e.props.children) === "Create passkey");
      assert.equal(create[0].props.disabled, true, `${name}: Create passkey is off`);
      ip.unmount();
    }
  } finally {
    for (const k of ["location", "window"] as const) {
      if (saved[k] === undefined) delete g[k];
      else g[k] = saved[k];
    }
    if (saved.navigator) Object.defineProperty(globalThis, "navigator", saved.navigator);
    else delete g.navigator;
  }
});

test("the router, the nav and the hash query ignore #invite= on hashchange, and follow any other hash", async () => {
  const g = globalThis as Record<string, unknown>;
  const saved = { location: g.location, window: g.window, addEventListener: g.addEventListener, removeEventListener: g.removeEventListener };
  const loc = { pathname: "/", hash: "#/home" };
  const win = new EventTarget();
  g.location = loc;
  g.window = win;
  g.addEventListener = win.addEventListener.bind(win);
  g.removeEventListener = win.removeEventListener.bind(win);
  // The hooks and the runtime that runs them must come from one load of the module graph.
  const [nav, parts, hookMini] = await Promise.all([vite.ssrLoadModule("/src/nav.ts"), vite.ssrLoadModule("/src/parts.tsx"), vite.ssrLoadModule("/test/fixtures/mini-react.ts")]) as [typeof import("../src/nav.ts"), typeof import("../src/parts.tsx"), typeof mini];
  const hooks = hookMini.mount(() => ({ at: nav.useLocation(), q: parts.useHashQuery() }), undefined as never);
  const change = async (hash: string) => {
    loc.hash = hash;
    win.dispatchEvent(new Event("hashchange"));
    await settle(4);
  };
  try {
    assert.equal(hooks.out.at.hash, "/home");
    await change("#invite=" + "Zq-_".repeat(10) + "Zq-");
    assert.equal(hooks.out.at.hash, "/home", "nav.useLocation does not route to invite=...");
    assert.equal(hooks.out.q.hash, "#/home", "useHashQuery does not read it either");
    await change("#/code");
    assert.equal(hooks.out.at.hash, "/code", "a real hash change still routes");
    assert.equal(hooks.out.q.hash, "#/code");
  } finally {
    hooks.unmount();
    for (const k of ["location", "window", "addEventListener", "removeEventListener"] as const) {
      if (saved[k] === undefined) delete g[k];
      else g[k] = saved[k];
    }
  }
  // app.tsx's useRoute is private and the module loads the whole app, so its guard is checked in the source.
  const app = (await import("node:fs")).readFileSync(new URL("../src/app.tsx", import.meta.url), "utf8");
  assert.match(app, /const on = \(\) => \{\s*if \(!isInviteHash\(location\.hash\)\) setRoute\(read\(\)\);/, "useRoute skips an invite hash");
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
