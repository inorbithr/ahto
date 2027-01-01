// The second part of a page's session secret: kept from the answer that opens the session, sent as a header of
// every call and as a subprotocol of a socket, never in an address, and gone after the sign-out. A signed-in page
// shows a file of /raw as a copy with the media type the gateway gave it.
import assert from "node:assert/strict";
import { beforeEach, test } from "node:test";
import { callBlob } from "../src/api.ts";
import { getSession, signInWithCode, signOut } from "../src/identity.ts";
import { holdsPagePart, keepPagePart, PAGE_HEADER, pageProtocols, withPagePart } from "../src/page-part.ts";

const PART = "ef".repeat(32);
const g = globalThis as Record<string, unknown>;
const seen: { url: string; header: string | null }[] = [];
let answer: () => Response = () => Response.json({});
beforeEach(() => {
  const m = new Map<string, string>();
  g.localStorage = { getItem: (k: string) => m.get(k) ?? null, setItem: (k: string, v: string) => m.set(k, v), removeItem: (k: string) => m.delete(k) };
  seen.length = 0;
  g.fetch = async (url: string, init?: RequestInit) => {
    seen.push({ url: String(url), header: new Headers(init?.headers).get(PAGE_HEADER) });
    return answer();
  };
});

test("a sign-in keeps the second part and hands it to nobody; calls and sockets carry it; a sign-out drops it", async () => {
  answer = () => Response.json({ session: { id: "s", page_secret: PART }, person: { id: "p" } });
  const a = await signInWithCode("ABCD2345");
  assert.equal(seen[0].header, "new");
  assert.ok(!JSON.stringify(a).includes(PART));
  assert.ok(holdsPagePart());
  answer = () => Response.json({ session: { id: "s" }, person: { id: "p" } });
  await getSession();
  assert.equal(seen[1].header, PART);
  assert.deepEqual(pageProtocols("ahto"), ["ahto", `ahto-page.${PART}`]);
  await signOut();
  assert.equal(seen[2].header, PART);
  assert.ok(!holdsPagePart());
  assert.deepEqual(pageProtocols("mqtt"), ["mqtt"]);
  assert.ok(!seen.some((s) => s.url.includes(PART)));
});

test("the headers a caller set stay; storage that throws keeps the part for the page's life", () => {
  g.localStorage = { getItem: () => { throw new Error("blocked"); }, setItem: () => { throw new Error("blocked"); }, removeItem: () => { throw new Error("blocked"); } };
  keepPagePart(PART);
  const h = new Headers(withPagePart({ headers: { accept: "text/plain" } }).headers);
  assert.equal(h.get("accept"), "text/plain");
  assert.equal(h.get(PAGE_HEADER), PART);
  keepPagePart("");
  assert.ok(!holdsPagePart());
});

test("a copy of a /raw file has the media type of the answer, whatever the file is", async () => {
  for (const [path, body] of [["/raw/a/page.html", "<script>alert(1)</script>"], ["/raw/a/logo.svg", "<svg onload='alert(1)'/>"]]) {
    answer = () => new Response(body, { headers: { "content-type": "text/plain; charset=utf-8" } });
    assert.match((await callBlob(path)).type, /^text\/plain/);
  }
});
