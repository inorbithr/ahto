// Tests for the Networks page's helpers in src/networks.ts: which side a network sits on, the address of a
// network, the invite's hours, the listen field, the join form's problems and the member states. No network.
// Written for ahto on 2026-12-03 (issue 281).
import assert from "node:assert/strict";
import { test } from "node:test";
import { addrsOf, createProblem, joinProblem, kindOf, memberState, networkFromRest, networkHash, shortPeer, ttlSeconds } from "../src/networks.ts";

test("a network admitted by log is an organization's, the rest are personal", () => {
  assert.equal(kindOf({ admission: "members" }), "organization");
  assert.equal(kindOf({ admission: "list" }), "personal");
  assert.equal(kindOf({ admission: "" }), "personal");
});

test("the network is in the address and comes back out of it", () => {
  assert.equal(networkHash("acme"), "#/networks/acme");
  assert.equal(networkHash("a b/c"), "#/networks/a%20b%2Fc");
  assert.equal(networkFromRest("a%20b%2Fc"), "a b/c");
  assert.equal(networkFromRest(""), "");
  assert.equal(networkFromRest("acme/extra"), "acme");
  assert.equal(networkFromRest("%E0%A4%A"), "%E0%A4%A");
});

test("the invite's hours become seconds, within a week", () => {
  assert.equal(ttlSeconds(""), 0);
  assert.equal(ttlSeconds(" 2 "), 7200);
  assert.equal(ttlSeconds("168"), 168 * 3600);
  assert.equal(ttlSeconds("169"), null);
  assert.equal(ttlSeconds("0"), null);
  assert.equal(ttlSeconds("1.5"), null);
  assert.equal(ttlSeconds("-1"), null);
});

test("the listen field takes lines and commas", () => {
  assert.deepEqual(addrsOf("/ip4/127.0.0.1/tcp/4001, \n /ip4/127.0.0.1/udp/4001/quic-v1\n\n"), ["/ip4/127.0.0.1/tcp/4001", "/ip4/127.0.0.1/udp/4001/quic-v1"]);
  assert.deepEqual(addrsOf(""), []);
});

test("the join form asks for the invite and the fingerprint", () => {
  assert.match(joinProblem("", "x"), /invite/);
  assert.match(joinProblem("abc", " "), /fingerprint/);
  assert.equal(joinProblem("abc", "def"), "");
});

test("a member's state and a peer's short name", () => {
  assert.equal(memberState({ revoked: true, live: false, connected: false }), "revoked");
  assert.equal(memberState({ revoked: false, live: false, connected: false }), "expired");
  assert.equal(memberState({ revoked: false, live: true, connected: true }), "connected");
  assert.equal(memberState({ revoked: false, live: true, connected: false }), "offline");
  assert.equal(shortPeer("12D3KooWABCDEFGHIJKLMNOP"), "12D3KooW…KLMNOP");
  assert.equal(shortPeer("short"), "short");
});

test("the create form names a network the gateway will take", () => {
  assert.equal(createProblem(""), "Name the network.");
  assert.equal(createProblem("home"), "");
  assert.equal(createProblem(" home-2 "), "");
  assert.notEqual(createProblem("Home"), "");
  assert.notEqual(createProblem("-x"), "");
  assert.notEqual(createProblem("a".repeat(64)), "");
});
