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
  leaseText,
  passkeyHost,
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
