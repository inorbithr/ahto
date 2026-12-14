// The write token a browser tab holds (issue 1488; ADR 0071): its one module, where it is sent (the Ahto-Write
// header of a write, the socket's auth frame), what a refused token does, the words of the refusals, when the page
// offers the entry, and every place the value must never reach. A fake storage, fetch and socket; the page's own
// components are rendered to HTML through Vite's SSR loader. The headless-browser proof is in the pull request.
// Written for ahto on 2026-12-14.
import assert from "node:assert/strict";
import { after, afterEach, before, beforeEach, test } from "node:test";
import react from "@vitejs/plugin-react";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { createServer, type ViteDevServer } from "vite";
import { ApiError, call, errorReason, needsWriteToken, refusalReason, StreamSocket, userError, WRITE_HEADER, WRITE_TOKEN_EVENT, writesNeedToken, type Info, type SocketLike } from "../src/api.ts";
import { makeWriteToken, writeToken } from "../src/write-token.ts";
import { yamlOf } from "../src/settings-data.ts";
import { writeHeader } from "../src/openapi.ts";

const TOKEN = "this-tab-holds-a-test-token";
const g = globalThis as Record<string, unknown>;

/** A Storage stand-in that records every key written. */
function fakeStore(throws = false) {
  const m = new Map<string, string>();
  const wrote: string[] = [];
  return {
    m,
    wrote,
    getItem: (k: string) => {
      if (throws) throw new Error("blocked");
      return m.get(k) ?? null;
    },
    setItem: (k: string, v: string) => {
      if (throws) throw new Error("blocked");
      wrote.push(k);
      m.set(k, v);
    },
    removeItem: (k: string) => {
      if (throws) throw new Error("blocked");
      m.delete(k);
    },
  };
}

const info = (o: Partial<Info>): Info => ({ allow_remote: false, ...o }) as Info;
const refused = (reason: string) =>
  new Response(JSON.stringify({ code: "permission_denied", message: "no", details: [{ "@type": "type.googleapis.com/google.rpc.ErrorInfo", domain: "ahto", reason }] }), {
    status: 403,
    headers: { "content-type": "application/json" },
  });

let realFetch: typeof fetch;
let local: ReturnType<typeof fakeStore>;
let session: ReturnType<typeof fakeStore>;
let seen: { url: string; init?: RequestInit }[];
let events: CustomEvent[];
let logged: string[];
const realConsole = { ...console };

beforeEach(() => {
  realFetch = globalThis.fetch;
  local = fakeStore();
  session = fakeStore();
  g.localStorage = local;
  g.sessionStorage = session;
  seen = [];
  events = [];
  const target = new EventTarget();
  g.window = Object.assign(target, { dispatchEvent: (e: Event) => (events.push(e as CustomEvent), true) });
  logged = [];
  for (const k of ["log", "debug", "info", "warn", "error"] as const) console[k] = (...a: unknown[]) => void logged.push(a.map(String).join(" "));
  delete g.ahtoWriteToken;
  writeToken.clear();
});
afterEach(() => {
  globalThis.fetch = realFetch;
  Object.assign(console, realConsole);
  delete g.window;
  delete g.sessionStorage;
  delete g.localStorage;
  delete g.ahtoWriteToken;
});

const answering = (res: () => Response) => {
  globalThis.fetch = (async (url: string, init?: RequestInit) => {
    seen.push({ url: String(url), init });
    return res();
  }) as typeof fetch;
};
const ok = () => new Response("{}", { status: 200, headers: { "content-type": "application/json" } });
const headerOf = (i: number) => new Headers(seen[i].init?.headers).get(WRITE_HEADER);

// ------------------------------------------------------------------ the module

test("set, get and clear; the value is in sessionStorage under one key and nowhere else", () => {
  assert.equal(writeToken.get(), undefined);
  writeToken.set(`  ${TOKEN} `);
  assert.equal(writeToken.get(), TOKEN);
  assert.deepEqual([...session.m.keys()], ["ahto:write-token"]);
  assert.equal(session.m.get("ahto:write-token"), TOKEN);
  assert.deepEqual(local.wrote, []);
  assert.equal(writeToken.held(), true);
  writeToken.clear();
  assert.equal(writeToken.get(), undefined);
  assert.equal(session.m.size, 0);
  writeToken.set("   ");
  assert.equal(writeToken.held(), false);
});

test("a reload keeps it (a new holder over the same tab's storage); another tab's storage does not have it", () => {
  const tab = fakeStore();
  makeWriteToken(() => tab).set(TOKEN);
  assert.equal(makeWriteToken(() => tab).get(), TOKEN);
  assert.equal(makeWriteToken(() => fakeStore()).get(), undefined);
});

test("a storage that throws falls back to memory", () => {
  const w = makeWriteToken(() => fakeStore(true));
  assert.equal(w.get(), undefined);
  w.set(TOKEN);
  assert.equal(w.get(), TOKEN);
  w.clear();
  assert.equal(w.get(), undefined);
  const blocked = makeWriteToken(() => {
    throw new Error("no storage");
  });
  blocked.set(TOKEN);
  assert.equal(blocked.get(), TOKEN);
});

test("listeners hear a change, and only the fact of one", () => {
  const w = makeWriteToken(() => fakeStore());
  let n = 0;
  const off = w.subscribe(() => n++);
  w.set(TOKEN);
  w.clear();
  off();
  w.set(TOKEN);
  assert.equal(n, 2);
});

// ------------------------------------------------------------------ where it is sent

test("one header name, and the API explorer's samples read it", () => {
  assert.equal(WRITE_HEADER, "Ahto-Write");
  assert.equal(writeHeader, `"${WRITE_HEADER}: $AHTO_WRITE_TOKEN"`);
});

test("a write with a held token carries Ahto-Write; no token, no header; a read has none", async () => {
  answering(ok);
  await call("/v1/x", { method: "POST", body: "{}" });
  assert.equal(headerOf(0), null);
  writeToken.set(TOKEN);
  await call("/v1/x", { method: "POST", body: "{}" });
  assert.equal(headerOf(1), TOKEN);
  await call("/v1/x");
  assert.equal(seen[2].init?.headers && new Headers(seen[2].init.headers).has(WRITE_HEADER), false);
  assert.equal(String(seen[1].url).includes(TOKEN), false);
});

test("a header the caller set wins", async () => {
  answering(ok);
  writeToken.set(TOKEN);
  await call("/v1/x", { method: "POST", headers: { [WRITE_HEADER]: "theirs" } });
  assert.equal(headerOf(0), "theirs");
});

test("the socket's auth frame: the held token, then the injected one, then none", async () => {
  const made: (SocketLike & { sent: Record<string, unknown>[] })[] = [];
  const open = async () => {
    const ws = { readyState: 0, sent: [] as Record<string, unknown>[], onopen: null as SocketLike["onopen"], onmessage: null, onerror: null, onclose: null, send(d: string) { this.sent.push(JSON.parse(d)); }, close() {} };
    made.push(ws as never);
    const s = new StreamSocket(() => ws as never, 60_000);
    const p = s.call({ rpc: "r", path: "/p" }, () => {}).catch(() => {});
    await new Promise((r) => setImmediate(r));
    ws.onopen?.({});
    await new Promise((r) => setImmediate(r));
    void p;
    return ws.sent.find((f) => f.type === "auth");
  };
  writeToken.set(TOKEN);
  g.ahtoWriteToken = "injected";
  assert.deepEqual(await open(), { type: "auth", token: TOKEN });
  writeToken.clear();
  assert.deepEqual(await open(), { type: "auth", token: "injected" });
  delete g.ahtoWriteToken;
  assert.equal(await open(), undefined);
});

// ------------------------------------------------------------------ a refused token

for (const reason of ["remote_write", "write_token_required", "write_token_invalid"]) {
  test(`a sent token refused as ${reason} is forgotten; nothing says its value`, async () => {
    answering(() => refused(reason));
    writeToken.set(TOKEN);
    const e = await call("/v1/x", { method: "POST", body: "{}" }).then(() => null, (x: unknown) => x);
    assert.ok(e instanceof ApiError);
    assert.equal(errorReason(e), reason);
    assert.equal(writeToken.get(), undefined);
    assert.equal(session.m.size, 0);
    const words = refusalReason(e);
    assert.match(words, /ahto write-token/);
    assert.match(words, /forgotten/);
    const u = userError(e);
    for (const s of [words, e.message, JSON.stringify(e.details), u.text, u.detail, String(e.stack), logged.join("\n"), events.map((x) => String(x.detail)).join("\n")]) assert.equal(s.includes(TOKEN), false);
    assert.equal(events[0]?.type, WRITE_TOKEN_EVENT);
  });
}

test("a refusal with no token sent keeps its own words and opens the prompt", async () => {
  answering(() => refused("remote_write"));
  const e = await call("/v1/x", { method: "POST", body: "{}" }).then(() => null, (x: unknown) => x);
  assert.match(refusalReason(e), /accepts remote clients and sign-in is off/);
  assert.equal((e as ApiError).tokenForgotten, false);
  assert.equal(events.length, 1);
  assert.equal(events[0].detail, refusalReason(e));
});

test("the refusal texts name `ahto write-token` and the entry; other reasons and domains offer no prompt", () => {
  const e = (reason: string, domain = "ahto") => new ApiError("x", 403, "permission_denied", undefined, [{ "@type": "type.googleapis.com/google.rpc.ErrorInfo", domain, reason }]);
  for (const r of ["remote_write", "write_token_required", "write_token_invalid"]) {
    assert.match(refusalReason(e(r)), /`ahto write-token`/);
    assert.match(refusalReason(e(r)), /enter it/);
    assert.equal(needsWriteToken(e(r)), true);
  }
  assert.match(refusalReason(e("remote_write")), /Or turn sign-in on\.$/);
  assert.match(refusalReason(e("write_token_invalid")), /did not accept this write token\. It has been forgotten here/);
  assert.equal(needsWriteToken(e("folder_on_remote")), false);
  assert.equal(needsWriteToken(e("remote_write", "other")), false);
  assert.equal(needsWriteToken(new ApiError("x", 403, "permission_denied")), false);
  assert.equal(needsWriteToken(new Error("x")), false);
  assert.match(refusalReason(e("folder_on_remote")), /Git URL/);
});

test("a 401 to a write that sent the token forgets it; a 401 to a write that sent none clears nothing", async () => {
  const unauth = () => new Response(JSON.stringify({ code: "unauthenticated", message: "sign in first" }), { status: 401, headers: { "content-type": "application/json" } });
  answering(unauth);
  writeToken.set(TOKEN);
  const e = (await call("/v1/x", { method: "POST", body: "{}" }).then(() => null, (x: unknown) => x)) as ApiError;
  assert.equal((seen[0].init!.headers as Headers).get("Ahto-Write"), TOKEN, "the token was sent");
  assert.equal(e.status, 401);
  assert.equal(writeToken.get(), undefined);
  assert.equal(session.m.size, 0);
  assert.equal(e.tokenForgotten, true);
  for (const s of [refusalReason(e), e.message, String(e.stack), logged.join("\n"), events.map((x) => String(x.detail)).join("\n")]) assert.equal(s.includes(TOKEN), false);
  // a 401 to a write that sent no token (a read, or a caller that set its own header) leaves a held token alone
  writeToken.set(TOKEN);
  await call("/v1/x", { method: "GET" }).catch(() => {});
  assert.equal(writeToken.get(), TOKEN);
  await call("/v1/x", { method: "POST", body: "{}", headers: { "Ahto-Write": "other" } }).catch(() => {});
  assert.equal(writeToken.get(), TOKEN);
});

test("a refusal that is not about the token leaves a held token alone", async () => {
  answering(() => refused("folder_on_remote"));
  writeToken.set(TOKEN);
  await call("/v1/x", { method: "POST", body: "{}" }).catch(() => {});
  assert.equal(writeToken.get(), TOKEN);
  assert.equal(events.length, 0);
});

// ------------------------------------------------------------------ when the entry is offered

test("writesNeedToken: the flag wins; without it the guess; public has no entry", () => {
  assert.equal(writesNeedToken(info({ writes_need_token: true, allow_remote: false, local: true })), true);
  assert.equal(writesNeedToken(info({ writes_need_token: false, allow_remote: true, local: false })), false);
  assert.equal(writesNeedToken(info({ allow_remote: true, local: false })), true);
  assert.equal(writesNeedToken(info({ allow_remote: true, local: true })), false);
  assert.equal(writesNeedToken(info({ allow_remote: false })), false);
  assert.equal(writesNeedToken(info({ public: true, writes_need_token: true })), false);
  assert.equal(writesNeedToken(info({ public: true, allow_remote: true })), false);
});

// ------------------------------------------------------------------ the page's own parts, and where the value must never reach

let vite: ViteDevServer;
before(async () => {
  vite = await createServer({ configFile: false, plugins: [react()], server: { middlewareMode: true }, appType: "custom", logLevel: "silent", optimizeDeps: { noDiscovery: true } });
});
after(async () => {
  await vite.close();
});

test("the field: a labelled password input, off autocomplete, empty, no show toggle, nothing of the token in the markup", async () => {
  const { WriteTokenField } = (await vite.ssrLoadModule("/src/write-token-ui.tsx")) as typeof import("../src/write-token-ui.tsx");
  // The page's components load through Vite's own module graph, which holds its own copy of the module.
  const { writeToken: held } = (await vite.ssrLoadModule("/src/write-token.ts")) as typeof import("../src/write-token.ts");
  held.set(TOKEN);
  const html = renderToStaticMarkup(createElement(WriteTokenField));
  assert.match(html, /<label[^>]*for="[^"]+"[^>]*>Write token<\/label>/);
  const input = /<input[^>]*>/.exec(html)![0];
  assert.match(input, /type="password"/);
  assert.match(input, /autoComplete="off"|autocomplete="off"/i);
  assert.match(input, /spellcheck="false"/i);
  assert.match(input, /value=""/);
  assert.match(html, /Held for this tab/);
  assert.match(html, />Forget</);
  assert.match(html, /Kept for this tab only\. Closing the tab forgets it\./);
  assert.equal(html.includes(TOKEN), false);
  held.clear();
  const none = renderToStaticMarkup(createElement(WriteTokenField));
  assert.match(none, /None held/);
  assert.equal(/>Forget</.test(none), false);
});

test("yamlOf never lists a tab's token", () => {
  writeToken.set(TOKEN);
  const out = yamlOf([{ key: "protocol.listen", value: "127.0.0.1:8080", source: "default", secret: false, locked_reason: "" }, { key: "protocol.write_token", value: "sha256:abcdef012345", source: "file", secret: true, locked_reason: "" }] as never);
  assert.equal(out.includes(TOKEN), false);
});

test("the bug-report text and an ErrorCard's details never contain it, also after a refused write", async () => {
  g.__UI_VERSION__ = "test";
  g.__UI_BUILT_AT__ = "now";
  const about = (await vite.ssrLoadModule("/src/views/about.tsx")) as typeof import("../src/views/about.tsx");
  const { ErrorCard } = (await vite.ssrLoadModule("/src/parts.tsx")) as typeof import("../src/parts.tsx");
  answering(() => refused("write_token_invalid"));
  writeToken.set(TOKEN);
  const e = await call("/v1/x", { method: "POST", body: "{}" }).then(() => null, (x: unknown) => x);
  assert.equal(about.detailsOf(null).includes(TOKEN), false);
  assert.equal(about.detailsOf({ info: info({ listen: "x", surfaces: [] }), services: { backends: [] } } as never).includes(TOKEN), false);
  const u = userError(e);
  const html = renderToStaticMarkup(createElement(ErrorCard, { title: "Refused", text: refusalReason(e), detail: `${u.text}\n${u.detail}\n${String((e as Error).stack)}` }));
  assert.equal(html.includes(TOKEN), false);
  writeToken.set(TOKEN);
  assert.equal(renderToStaticMarkup(createElement(ErrorCard, { title: "Refused", text: "x", detail: "y" })).includes(TOKEN), false);
});

test("the token reaches no URL, no hash, no localStorage and no log", async () => {
  const pushed: string[] = [];
  g.location = { href: "http://gateway/#/home", hash: "#/home", pathname: "/", search: "" };
  g.history = { pushState: (...a: unknown[]) => void pushed.push(String(a[2])), replaceState: (...a: unknown[]) => void pushed.push(String(a[2])) };
  try {
    answering(() => refused("remote_write"));
    writeToken.set(TOKEN);
    await call("/v1/x", { method: "POST", body: "{}" }).catch(() => {});
    writeToken.set(TOKEN);
    answering(ok);
    await call("/v1/y", { method: "POST", body: "{}" });
    assert.equal(seen.some((s) => s.url.includes(TOKEN)), false);
    assert.deepEqual(pushed, []);
    assert.equal((g.location as { href: string }).href.includes(TOKEN), false);
    assert.deepEqual(local.wrote, []);
    assert.equal(logged.join("\n").includes(TOKEN), false);
  } finally {
    delete g.location;
    delete g.history;
  }
});
