// Tests for the sign-in helpers in src/identity.ts: base64 for WebAuthn, the one-time code in the address
// and in the field, where the UI stands from GetSession, names, roles, the lease line, client names and the
// error lines. No network. Written for ahto on 2026-11-30 (atlas/prd/0005, chunk 2).
import assert from "node:assert/strict";
import { test } from "node:test";
import { ApiError } from "../src/api.ts";
import {
  b64,
  b64url,
  bytesOf,
  clientText,
  codeFromHash,
  codeInput,
  identityState,
  inviteFromHash,
  inviteFromPaste,
  isInviteHash,
  durationDays,
  joinCommand,
  ForeignOriginError,
  joinPersonId,
  joinWithInvite,
  leaseText,
  localhostUrl,
  canUsePasskey,
  dismissPasskeyOffer,
  NO_PASSKEY_HINT,
  passkeyOfferDismissed,
  passkeySignInError,
  shouldOfferPasskey,
  passkeyHost,
  passkeyKnown,
  rememberPasskey,
  signInOffer,
  personName,
  roleOf,
  type Session,
  showSignInOff,
  signInError,
} from "../src/identity.ts";

const session: Session = {
  id: "s1",
  person_id: "p1",
  credential_id: "c1",
  created_at: "2026-11-30T10:00:00Z",
  last_used_at: null,
  idle_expires_at: null,
  expires_at: null,
  needs_reauth: false,
  current: true,
  client: "",
};

test("base64 both ways, in both alphabets", () => {
  const bytes = new Uint8Array([0, 1, 250, 251, 252, 253, 254, 255]);
  assert.equal(b64(bytes), "AAH6+/z9/v8=");
  assert.equal(b64url(bytes), "AAH6-_z9_v8");
  assert.deepEqual([...bytesOf("AAH6+/z9/v8=")], [...bytes]);
  assert.deepEqual([...bytesOf("AAH6-_z9_v8")], [...bytes]);
  assert.deepEqual([...bytesOf("")], []);
});

test("the code in the address: eight letters and digits 2 to 7, nothing else", () => {
  assert.equal(codeFromHash("#ABCD2345"), "ABCD2345");
  assert.equal(codeFromHash("#abcd2345"), "ABCD2345");
  assert.equal(codeFromHash("#ABCD1345"), null, "1 is not in the alphabet");
  assert.equal(codeFromHash("#ABCD234"), null);
  assert.equal(codeFromHash("#/lake"), null, "a route is not a code");
  assert.equal(codeFromHash(""), null);
});

test("the code field keeps what a code can hold", () => {
  assert.equal(codeInput("abcd-2345"), "ABCD2345");
  assert.equal(codeInput(" ab cd 23 45 67"), "ABCD2345");
  assert.equal(codeInput("0189"), "");
});

test("where the UI stands from GetSession", () => {
  assert.deepEqual(identityState(null, new ApiError("not found", 404)), { kind: "off" });
  assert.deepEqual(identityState(null, new ApiError("x", 501, "unimplemented")), { kind: "off" });
  assert.deepEqual(identityState(null, new Error("no route matches GET /v1/identity/session")), { kind: "off" });
  assert.deepEqual(identityState(null, new ApiError("sign in first", 401, "unauthenticated")), { kind: "signin", why: "" });
  assert.deepEqual(identityState(null, new ApiError("rpc error: code = Internal desc = boom", 500, "internal")), { kind: "error", message: "boom" });
  assert.deepEqual(identityState({ session: null, person: null }, null), { kind: "signin", why: "" });
  const person = { id: "p1", display_name: "Ada", owner: true, grants: [], state: "", created_at: null };
  assert.deepEqual(identityState({ session, person }, null), { kind: "in", session, person });
  const bare = identityState({ session, person: null }, null);
  assert.equal(bare.kind === "in" && bare.person.id, "p1", "falls back to the session's person id");
});

test("names and roles", () => {
  assert.equal(personName({ id: "p1", display_name: "  Ada " }), "Ada");
  assert.equal(personName({ id: "p1", display_name: "" }), "p1");
  assert.equal(personName(null), "");
  assert.equal(roleOf({ owner: true, grants: [] }), "Owner");
  assert.equal(roleOf({ owner: false, grants: [{ id: "g", principal_id: "p", role: "ROLE_ADMIN", resource: "" }] }), "Admin");
  assert.equal(roleOf({ owner: false, grants: [{ id: "g", principal_id: "p", role: "ROLE_MEMBER", resource: "" }] }), "Member");
  assert.equal(roleOf({ owner: false, grants: [] }), "");
});

test("the lease line", () => {
  const now = Date.parse("2026-11-30T10:00:00Z");
  assert.equal(leaseText({ lease_state: "LEASE_STATE_OK", serve_last_verified_until: null }, now), null);
  assert.equal(leaseText(null, now), null);
  assert.equal(leaseText({ lease_state: "LEASE_STATE_RECONNECTING", serve_last_verified_until: null }, now)?.tone, "warn");
  const last = leaseText({ lease_state: "LEASE_STATE_SERVING_LAST_VERIFIED", serve_last_verified_until: "2026-11-30T11:30:00Z" }, now);
  assert.match(last?.text ?? "", /last verified list for 1 h 30 min\.$/);
  const past = leaseText({ lease_state: "LEASE_STATE_SERVING_LAST_VERIFIED", serve_last_verified_until: "2026-11-30T09:00:00Z" }, now);
  assert.match(past?.text ?? "", /last verified list\.$/);
  assert.equal(leaseText({ lease_state: "LEASE_STATE_OFF", serve_last_verified_until: null }, now)?.tone, "bad");
  const nv = leaseText({ lease_state: "LEASE_STATE_NOT_VOTER", serve_last_verified_until: null }, now);
  assert.equal(nv?.tone, "warn");
  assert.match(nv?.text ?? "", /not one of the authority's voters/);
  assert.doesNotMatch(nv?.text ?? "", /econnect/);
});

test("client names", () => {
  assert.equal(clientText("Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36"), "Chrome on macOS");
  assert.equal(clientText("Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 Version/18.0 Mobile Safari/604.1"), "Safari on iOS");
  assert.equal(clientText("Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/131.0 Safari/537.36 Edg/131.0"), "Edge on Windows");
  assert.equal(clientText("Mozilla/5.0 (X11; Linux x86_64; rv:133.0) Gecko/20100101 Firefox/133.0"), "Firefox on Linux");
  assert.equal(clientText("ahto-cli/0.2"), "ahto-cli/0.2");
  assert.equal(clientText(""), "Unknown client");
});

test("passkeys need a host name", () => {
  assert.equal(passkeyHost("localhost"), true);
  assert.equal(passkeyHost("gw.example.com"), true);
  assert.equal(passkeyHost("127.0.0.1"), false);
  assert.equal(passkeyHost("::1"), false);
  assert.equal(passkeyHost("[::1]"), false);
  assert.equal(passkeyHost(""), false);
});

test("sign-in errors as people read them", () => {
  assert.match(signInError(new DOMException("x", "NotAllowedError")), /cancelled or timed out/);
  assert.match(signInError(new DOMException("x", "InvalidStateError")), /already holds a passkey/);
  assert.match(signInError(new DOMException("x", "SecurityError")), /need a host name/);
  assert.match(signInError(new ApiError("rpc error: code = Unauthenticated desc = one-time code is not valid", 401)), /run ahto ui for a new one/);
  assert.match(signInError(new ApiError("reauthenticate first", 403)), /needs a recent sign-in/);
  assert.equal(signInError(new ApiError("invalid: label is too long", 400)), "label is too long");
});

test("sign-in is off shows only on a private gateway without identity", () => {
  assert.equal(showSignInOff("off", { public: false }), true);
  assert.equal(showSignInOff("off", {}), true);
  assert.equal(showSignInOff("off", { public: true }), false);
  assert.equal(showSignInOff("off", null), false);
  assert.equal(showSignInOff("in", { public: false }), false);
  assert.equal(showSignInOff("error", { public: false }), false);
  assert.equal(showSignInOff(null, { public: false }), false);
});

const at = (hostname: string, port = "8080", hash = "") => ({ protocol: "http:", hostname, port, pathname: "/code/x", search: "?a=1", hash });

test("a loopback IP is sent to localhost, same port, path, query and hash; nothing else is rewritten", () => {
  assert.equal(localhostUrl(at("127.0.0.1")), "http://localhost:8080/code/x?a=1");
  assert.equal(localhostUrl(at("[::1]", "9090", "#ABCD2345")), "http://localhost:9090/code/x?a=1#ABCD2345");
  assert.equal(localhostUrl({ ...at("127.0.0.1", ""), protocol: "https:" }), "https://localhost/code/x?a=1");
  for (const h of ["localhost", "demo.ahto.dev", "192.168.1.5", "10.0.0.2", "127.0.0.2.example.com", ""]) assert.equal(localhostUrl(at(h)), null, h);
});

test("the passkey action shows wherever it can work, and leads only where one is known here", () => {
  assert.deepEqual(signInOffer(at("localhost"), true, true), { passkey: true, passkeyFirst: true, localhost: null });
  assert.deepEqual(signInOffer(at("demo.ahto.dev"), true, true), { passkey: true, passkeyFirst: true, localhost: null });
  assert.deepEqual(signInOffer(at("demo.ahto.dev"), true, false), { passkey: true, passkeyFirst: false, localhost: null }, "no flag: still offered, second to the code");
  assert.equal(signInOffer(at("localhost"), false, true).passkey, false, "no WebAuthn in this browser");
  assert.deepEqual(signInOffer(at("127.0.0.1"), true, true), { passkey: false, passkeyFirst: false, localhost: "http://localhost:8080/code/x?a=1" });
  assert.deepEqual(signInOffer(at("192.168.1.5"), true, true), { passkey: false, passkeyFirst: false, localhost: null }, "a LAN IP is never rewritten");
  assert.equal(signInOffer(at("127.0.0.1"), false, true).localhost, null, "no notice where passkeys cannot exist at all");
});

test("canUsePasskey: WebAuthn and a host name", () => {
  assert.equal(canUsePasskey(at("gw.example.com"), true), true);
  assert.equal(canUsePasskey(at("localhost"), true), true);
  assert.equal(canUsePasskey(at("gw.example.com"), false), false);
  assert.equal(canUsePasskey(at("127.0.0.1"), true), false);
  assert.equal(canUsePasskey(at("[::1]"), true), false);
});

test("a passkey is remembered on this browser once one worked, and storage that throws says no", () => {
  const store = new Map<string, string>();
  const g = globalThis as { localStorage?: unknown };
  g.localStorage = { getItem: (k: string) => store.get(k) ?? null, setItem: (k: string, v: string) => void store.set(k, v) };
  assert.equal(passkeyKnown(), false);
  rememberPasskey();
  assert.equal(passkeyKnown(), true);
  g.localStorage = {
    getItem: () => {
      throw new Error("denied");
    },
    setItem: () => {
      throw new Error("denied");
    },
  };
  assert.equal(passkeyKnown(), false);
  assert.doesNotThrow(rememberPasskey);
  delete g.localStorage;
});

test("only a cancelled or refused passkey leads to the code hint; every other failure keeps its own line", () => {
  assert.equal(NO_PASSKEY_HINT, "This browser may not have a passkey for this gateway yet. Sign in with a one-time code instead.");
  assert.equal(passkeySignInError(new DOMException("x", "NotAllowedError")), NO_PASSKEY_HINT);
  assert.equal(passkeySignInError(new DOMException("x", "AbortError")), NO_PASSKEY_HINT);
  assert.equal(passkeySignInError(new Error("No passkey was chosen.")), "No passkey was chosen.");
  assert.equal(passkeySignInError(new Error("rpc error: code = Internal desc = signature rejected")), "signature rejected");
  assert.equal(passkeySignInError(new TypeError("Failed to fetch")), "Failed to fetch");
  assert.equal(passkeySignInError(new DOMException("x", "InvalidStateError")), "This device already holds a passkey for you here.");
  assert.match(passkeySignInError(new DOMException("x", "SecurityError")), /host name, not an IP/);
});

test("a passkey is offered once after a code sign-in, only where one can be made, and a dismissal is remembered", () => {
  assert.equal(shouldOfferPasskey(at("localhost"), true, false, false), true);
  assert.equal(shouldOfferPasskey(at("localhost"), true, true, false), false, "a passkey is known here: no offer");
  assert.equal(shouldOfferPasskey(at("localhost"), true, false, true), false, "dismissed: no offer");
  assert.equal(shouldOfferPasskey(at("127.0.0.1"), true, false, false), false, "an IP host cannot hold one");
  assert.equal(shouldOfferPasskey(at("localhost"), false, false, false), false, "no WebAuthn");
  const store = new Map<string, string>();
  const g = globalThis as { localStorage?: unknown };
  g.localStorage = { getItem: (k: string) => store.get(k) ?? null, setItem: (k: string, v: string) => void store.set(k, v) };
  assert.equal(passkeyOfferDismissed(), false);
  dismissPasskeyOffer();
  assert.equal(passkeyOfferDismissed(), true);
  assert.equal(store.get("ahto.passkey"), undefined, "the dismissal is not the passkey flag");
  assert.equal(passkeyKnown(), false);
  g.localStorage = {
    getItem: () => {
      throw new Error("denied");
    },
    setItem: () => {
      throw new Error("denied");
    },
  };
  assert.equal(passkeyOfferDismissed(), false);
  assert.doesNotThrow(dismissPasskeyOffer);
  delete g.localStorage;
});

// ── Joining from an invite link (RFC 0014, simplified sign-in; issue 1280) ───────────────────────────────

const TOKEN = "A".repeat(43);

test("inviteFromHash reads only #invite= with a 43-character base64url token, and nothing else", () => {
  assert.equal(inviteFromHash(`#invite=${TOKEN}`), TOKEN);
  assert.equal(inviteFromHash(`#invite=${"a-_Z9".repeat(8)}abc`), "a-_Z9".repeat(8) + "abc");
  assert.equal(inviteFromHash(`#invite=${TOKEN}x`), null, "too long");
  assert.equal(inviteFromHash(`#invite=${"A".repeat(42)}`), null, "too short");
  assert.equal(inviteFromHash(`#invite=${"A".repeat(42)}+`), null, "not base64url");
  assert.equal(inviteFromHash("#ABCD2345"), null, "a one-time code is not an invite");
  assert.equal(codeFromHash(`#invite=${TOKEN}`), null, "and an invite is not a code");
  assert.equal(inviteFromHash(""), null);
});

test("the link form is /invite#TOKEN: read at that path with or without invite=, and only #invite= elsewhere", () => {
  assert.equal(inviteFromHash(`#${TOKEN}`, "/invite"), TOKEN);
  assert.equal(inviteFromHash(`#invite=${TOKEN}`, "/invite"), TOKEN, "the old form works there too");
  assert.equal(inviteFromHash(`#${TOKEN}`, "/"), null, "a bare token is no invite off /invite");
  assert.equal(inviteFromHash(`#${TOKEN}x`, "/invite"), null);
  assert.equal(durationDays("7776000s"), 90);
  assert.equal(durationDays(undefined), 0);
  assert.equal(joinCommand("https://demo.example", TOKEN), `ahto identity join --url https://demo.example --invite ${TOKEN}`);
});

test("joinPersonId is the hex of the first 16 bytes of SHA-256('ahto/person/v1\\n' + nonce), as joinID in Go", async () => {
  // The vector is node's own SHA-256 of the same bytes, not the code under test.
  assert.equal(await joinPersonId(new Uint8Array([1, 2, 3, 4, 5, 6, 7, 8])), "7448f0ad77230631cecda3ba63632815");
});

test("joinWithInvite: challenge, one passkey whose user handle is the join id, then AcceptInvite with the token and that nonce", async () => {
  const g = globalThis as Record<string, unknown>;
  const saved = { location: g.location, localStorage: g.localStorage, fetch: g.fetch, navigator: Object.getOwnPropertyDescriptor(globalThis, "navigator") };
  const store = new Map<string, string>();
  const nonce = new Uint8Array([1, 2, 3, 4, 5, 6, 7, 8]);
  const nonceB64 = b64(nonce);
  const sent: { path: string; body: Record<string, unknown> }[] = [];
  let created: { publicKey: { challenge: Uint8Array; user: { id: Uint8Array }; rp: { id: string } } } | undefined;
  g.location = { hostname: "gw.example.com" };
  g.localStorage = { getItem: (k: string) => store.get(k) ?? null, setItem: (k: string, v: string) => void store.set(k, v) };
  Object.defineProperty(globalThis, "navigator", {
    configurable: true,
    value: {
      credentials: {
        create: async (o: typeof created) => {
          created = o;
          const bytes = new Uint8Array([9, 9]).buffer;
          return { response: { clientDataJSON: bytes, attestationObject: bytes } };
        },
      },
    },
  });
  g.fetch = async (url: string, init?: RequestInit) => {
    const path = String(url);
    sent.push({ path, body: init?.body ? JSON.parse(String(init.body)) : {} });
    const json = path.endsWith("/signin/challenge")
      ? { nonce: nonceB64, rp_id: "gw.example.com", attestation_required: false }
      : { session: { id: "s", person_id: "7448f0ad77230631cecda3ba63632815" }, person: { id: "7448f0ad77230631cecda3ba63632815" } };
    return new Response(JSON.stringify(json), { status: 200, headers: { "content-type": "application/json" } });
  };
  try {
    const answer = await joinWithInvite(TOKEN, "Safari on iOS");
    assert.deepEqual(sent.map((c) => c.path), ["/api/v1/identity/signin/challenge", "/api/v1/identity/invites/accept"]);
    assert.equal(new TextDecoder().decode(created!.publicKey.user.id), "7448f0ad77230631cecda3ba63632815", "user.id names the person the join creates");
    assert.deepEqual([...created!.publicKey.challenge], [...nonce], "the challenge is the nonce");
    assert.equal(created!.publicKey.rp.id, "gw.example.com", "origin-bound: the relying party is the page's host");
    const accept = sent[1].body as { token: string; nonce: string; display_name: string; credential: { label: string; passkey: Record<string, string> } };
    assert.equal(accept.token, TOKEN);
    assert.equal(accept.nonce, nonceB64);
    assert.equal(accept.credential.label, "Safari on iOS");
    assert.deepEqual(Object.keys(accept.credential.passkey).sort(), ["attestation_object", "client_data_json"]);
    assert.equal(answer.person?.id, "7448f0ad77230631cecda3ba63632815");
    assert.equal(store.get("ahto.passkey"), "1", "the passkey flag is set: this browser leads with the passkey next time");
  } finally {
    for (const k of ["location", "localStorage", "fetch"] as const) {
      if (saved[k] === undefined) delete g[k];
      else g[k] = saved[k];
    }
    if (saved.navigator) Object.defineProperty(globalThis, "navigator", saved.navigator);
    else delete g.navigator;
  }
});

test("an expired, used or revoked invite, and a lapsed challenge, each get their own line", () => {
  const gw = (m: string) => new ApiError(m, 401, "unauthenticated");
  assert.match(signInError(gw("the invite is not valid: unknown, used, revoked or expired")), /invite link has expired or was already used/);
  assert.match(signInError(new ApiError("the log refused the join: the invite was used meanwhile, or the key is a credential already", 400, "failed_precondition")), /used meanwhile/);
  assert.match(signInError(gw("the challenge has expired")), /took too long/);
  assert.match(signInError(new DOMException("x", "NotAllowedError")), /cancelled or timed out/, "a cancelled Face ID is its own line");
});

test("an invite opened on a foreign origin runs no ceremony: the gateway answers no rp_id, and the page says where to open the link", async () => {
  const g = globalThis as Record<string, unknown>;
  const saved = { location: g.location, localStorage: g.localStorage, fetch: g.fetch, navigator: Object.getOwnPropertyDescriptor(globalThis, "navigator") };
  const store = new Map<string, string>();
  const sent: string[] = [];
  let created = 0;
  g.location = { hostname: "localhost" };
  g.localStorage = { getItem: (k: string) => store.get(k) ?? null, setItem: (k: string, v: string) => void store.set(k, v) };
  Object.defineProperty(globalThis, "navigator", { configurable: true, value: { credentials: { create: async () => void created++ } } });
  g.fetch = async (url: string) => {
    sent.push(String(url));
    return new Response(JSON.stringify({ nonce: b64(new Uint8Array(8)), rp_id: "", attestation_required: false }), { status: 200, headers: { "content-type": "application/json" } });
  };
  try {
    await assert.rejects(joinWithInvite(TOKEN, "Safari on iOS"), (e: unknown) => {
      assert.match(signInError(e), /not on the gateway's own address.*Open the link at the address the gateway itself serves/);
      return true;
    });
    assert.equal(created, 0, "no passkey is made");
    assert.deepEqual(sent, ["/api/v1/identity/signin/challenge"], "the invite is never sent");
    assert.equal(store.get("ahto.passkey"), undefined);
  } finally {
    for (const k of ["location", "localStorage", "fetch"] as const) {
      if (saved[k] === undefined) delete g[k];
      else g[k] = saved[k];
    }
    if (saved.navigator) Object.defineProperty(globalThis, "navigator", saved.navigator);
    else delete g.navigator;
  }
});

/** Runs `fn` with a page on `gw.example.com`, a fetch that answers `answer(path)`, and every place a token could leak
 *  recorded: localStorage keys and values, console output, and history entries. */
async function withLeakWatch(answer: (path: string) => object | Response, fn: (w: { sent: string[]; created: () => number; leaked: (t: string) => boolean }) => Promise<void>) {
  const g = globalThis as Record<string, unknown>;
  const saved = { location: g.location, localStorage: g.localStorage, history: g.history, fetch: g.fetch, navigator: Object.getOwnPropertyDescriptor(globalThis, "navigator") };
  const savedConsole = { ...console };
  const store = new Map<string, string>();
  const logged: string[] = [];
  const entries: unknown[] = [];
  const sent: string[] = [];
  let created = 0;
  for (const k of ["log", "info", "warn", "error", "debug"] as const) console[k] = (...a: unknown[]) => void logged.push(a.map(String).join(" "));
  g.location = { hostname: "gw.example.com", hash: "", pathname: "/", search: "" };
  g.localStorage = { getItem: (k: string) => store.get(k) ?? null, setItem: (k: string, v: string) => void store.set(k, v) };
  g.history = { state: null, pushState: (...a: unknown[]) => void entries.push(a), replaceState: (...a: unknown[]) => void entries.push(a) };
  Object.defineProperty(globalThis, "navigator", { configurable: true, value: { credentials: { create: async () => void created++ } } });
  g.fetch = async (url: string) => {
    sent.push(String(url));
    const r = answer(String(url));
    return r instanceof Response ? r : new Response(JSON.stringify(r), { status: 200, headers: { "content-type": "application/json" } });
  };
  try {
    await fn({
      sent,
      created: () => created,
      leaked: (t) => JSON.stringify([...store.entries()]).includes(t) || logged.join("\n").includes(t) || JSON.stringify(entries).includes(t),
    });
  } finally {
    Object.assign(console, savedConsole);
    for (const k of ["location", "localStorage", "history", "fetch"] as const) {
      if (saved[k] === undefined) delete g[k];
      else g[k] = saved[k];
    }
    if (saved.navigator) Object.defineProperty(globalThis, "navigator", saved.navigator);
    else delete g.navigator;
  }
}

test("an rp_id that is present but is not this page's host refuses with ForeignOriginError, and no ceremony runs", async () => {
  await withLeakWatch(
    () => ({ nonce: b64(new Uint8Array(8)), rp_id: "other.example.com", attestation_required: false }),
    async (w) => {
      await assert.rejects(joinWithInvite(TOKEN, "Safari on iOS"), (e: unknown) => {
        assert.ok(e instanceof ForeignOriginError, "the same refusal as an empty rp_id");
        assert.match(signInError(e), /not on the gateway's own address/);
        assert.ok(!/host name/.test(signInError(e)), "not the misleading 'needs a host name' line");
        return true;
      });
      assert.equal(w.created(), 0, "no passkey is made");
      assert.deepEqual(w.sent, ["/api/v1/identity/signin/challenge"], "the invite is never sent");
    },
  );
});

test("after a failure the token is in no localStorage key, no console output and no history entry", async () => {
  const refused = (path: string) =>
    path.endsWith("/signin/challenge")
      ? { nonce: b64(new Uint8Array(8)), rp_id: "gw.example.com", attestation_required: false }
      : new Response(JSON.stringify({ message: "the invite is not valid: unknown, used, revoked or expired" }), { status: 401, headers: { "content-type": "application/json" } });
  await withLeakWatch(refused, async (w) => {
    const g = globalThis as unknown as { navigator: { credentials: { create: () => Promise<unknown> } } };
    const bytes = new Uint8Array([1]).buffer;
    g.navigator.credentials.create = async () => ({ response: { clientDataJSON: bytes, attestationObject: bytes } });
    await assert.rejects(joinWithInvite(TOKEN, "x"), (e: unknown) => /invite link has expired/.test(signInError(e)));
    assert.equal(w.sent.length, 2, "the accept was sent, and refused");
    assert.equal(w.leaked(TOKEN), false, "refused by the gateway: the token is nowhere");
  });
  await withLeakWatch(
    () => ({ nonce: b64(new Uint8Array(8)), rp_id: "", attestation_required: false }),
    async (w) => {
      await assert.rejects(joinWithInvite(TOKEN, "x"));
      assert.equal(w.leaked(TOKEN), false, "refused on a foreign origin: the token is nowhere");
    },
  );
});

test("isInviteHash is true for any #invite= and false for a route, a code or nothing", () => {
  assert.equal(isInviteHash(`#invite=${TOKEN}`), true);
  assert.equal(isInviteHash("#invite=short"), true, "even a malformed one is not a route");
  for (const h of ["", "#/home", "#ABCD2345", "#/code?invite=x", "invite="]) assert.equal(isInviteHash(h), false);
});

test("inviteFromPaste takes the full link, a fragment or the bare token, and nothing malformed", () => {
  assert.equal(inviteFromPaste(`https://demo.example/invite#${TOKEN}`), TOKEN, "the full link");
  assert.equal(inviteFromPaste(`  https://demo.example/#invite=${TOKEN}\n`), TOKEN, "the older link, with spaces around it");
  assert.equal(inviteFromPaste(`#${TOKEN}`), TOKEN);
  assert.equal(inviteFromPaste(TOKEN), TOKEN, "the bare token");
  assert.equal(inviteFromPaste(`https://demo.example/invite#${TOKEN}x`), null, "too long");
  assert.equal(inviteFromPaste(`https://demo.example/invite#${"A".repeat(42)}`), null, "too short");
  assert.equal(inviteFromPaste("https://demo.example/invite"), null, "a link with no token");
  assert.equal(inviteFromPaste(""), null);
});
