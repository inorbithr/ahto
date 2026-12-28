// Tests for the Networks page's helpers in src/networks.ts: which side a network sits on, the address of a
// network, the invite's hours, the listen field, the join form's problems and the member states. No network.
// Written for ahto on 2026-12-03 (issue 281).
import assert from "node:assert/strict";
import { test } from "node:test";
import { networksOff, addrsOf, clearWaiting, createProblem, gatewayLacksNetworks, markWaiting, needsGrant, peersText, stateOf, waitingForGrant, joinProblem, kindOf, memberState, networkFromRest, networkHash, shortPeer, ttlSeconds } from "../src/networks.ts";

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

test("a gateway without the networks route is told from one that failed", () => {
  for (const m of ["no route matches the path", "404 Not Found", "rpc error: code = Unimplemented desc = unknown service", "not implemented"]) assert.equal(gatewayLacksNetworks(m), true, m);
  for (const m of ["boom", "connection refused", "invalid: name taken", "", null, undefined]) assert.equal(gatewayLacksNetworks(m), false, String(m));
});

test("Finish joining waits only for a join whose answer carried a grant key, and is forgotten once finished", () => {
  assert.equal(needsGrant({ grant_key: "GK" }), true);
  assert.equal(needsGrant({ grant_key: "" }), false);
  let v: string | null = null;
  const store = { getItem: () => v, removeItem: () => {}, setItem: (_k: string, x: string) => void (v = x) };
  assert.deepEqual(waitingForGrant(store), []);
  assert.deepEqual(markWaiting(store, "acme"), ["acme"]);
  assert.deepEqual(markWaiting(store, "acme"), ["acme"], "the same name is one row");
  assert.deepEqual(markWaiting(store, "home"), ["acme", "home"]);
  assert.deepEqual(clearWaiting(store, "acme"), ["home"]);
  assert.ok(!String(v).includes("GK"), "only names are kept");
  assert.deepEqual(waitingForGrant({ getItem: () => "not json", removeItem: () => {}, setItem: () => {} }), []);
  assert.deepEqual(waitingForGrant({ getItem: () => '{"a":1}', removeItem: () => {}, setItem: () => {} }), []);
  assert.deepEqual(waitingForGrant(undefined), []);
  assert.deepEqual(markWaiting({ getItem: () => null, removeItem: () => {}, setItem: () => { throw new Error("full"); } }, "x"), ["x"]);
});

test("a card's state and peers read in a few words", () => {
  assert.equal(stateOf({ connected: 2 }), "Connected");
  assert.equal(stateOf({ connected: 0 }), "No peers connected");
  assert.equal(stateOf({ connected: 0, running: true }), "No peers connected");
  assert.equal(stateOf({ connected: 0, running: false }), "Not running");
  assert.equal(peersText({ admission: "list", connected: 2, members: 0 }), "2 connected");
  assert.equal(peersText({ admission: "members", connected: 1, members: 1 }), "1 connected of 1 member");
  assert.equal(peersText({ admission: "members", connected: 0, members: 3 }), "0 connected of 3 members");
});

test("networks are off when GetInfo denies the service, and the reason says which kind of gateway", () => {
  const rpc = "ahto.p2p.v1.P2PService.ListNetworks";
  assert.equal(networksOff({ public: false, allow_remote: false, denied_rpcs: [] }), null);
  assert.equal(networksOff({ public: true, allow_remote: false, denied_rpcs: [] }), null, "public alone is not the signal: the denied list is");
  assert.equal(networksOff({ public: true, allow_remote: false, denied_rpcs: [rpc] }), "public");
  assert.equal(networksOff({ public: false, allow_remote: true, denied_rpcs: [rpc] }), "remote");
  assert.equal(networksOff({ public: false, allow_remote: false, denied_rpcs: [rpc] }), "refused");
});
