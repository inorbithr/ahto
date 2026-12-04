// One test per Networks screen (issue 281): list, detail, create, invite and join. Each loads the page's own
// component through Vite's SSR loader, renders it to HTML with react-dom/server, and checks what a person
// would read; the create, invite and join tests also drive the request the form sends through a fake fetch.
// No browser and no gateway. Written for ahto on 2026-12-03.
import assert from "node:assert/strict";
import { after, before, test } from "node:test";
import react from "@vitejs/plugin-react";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { createServer, type ViteDevServer } from "vite";
import type { Member, Network, Peer, Self } from "../src/networks.ts";

type Screens = typeof import("../src/views/networks.tsx");
let vite: ViteDevServer;
let ui: Screens;
const html = (el: ReturnType<typeof createElement>) => renderToStaticMarkup(el);
const text = (s: string) => s.replace(/<[^>]*>/g, " ").replace(/\s+/g, " ");

before(async () => {
  vite = await createServer({ configFile: false, plugins: [react()], server: { middlewareMode: true }, appType: "custom", logLevel: "silent", optimizeDeps: { noDiscovery: true } });
  ui = (await vite.ssrLoadModule("/src/views/networks.tsx")) as Screens;
});
after(async () => {
  await vite.close();
});

const personal: Network = { id: "home", admission: "list", ca: "", fingerprint: "", peer_id: "12D3KooWhome", mode: "full", reachability: "private", members: 0, connected: 1, shares: [] };
const org: Network = { id: "acme", admission: "members", ca: "ca1", fingerprint: "sha256:abc", peer_id: "12D3KooWacme", mode: "full", reachability: "public", members: 2, connected: 0, shares: [{ repo: "ahto", access: "read" }] };

/** Runs `fn` with fetch answering `answer`, and returns the one request it made. */
async function withFetch(answer: unknown, fn: () => Promise<unknown>) {
  const real = globalThis.fetch;
  const seen: { url: string; method: string; body: unknown }[] = [];
  globalThis.fetch = (async (url: string, init?: RequestInit) => {
    seen.push({ url: String(url), method: init?.method ?? "GET", body: init?.body ? JSON.parse(String(init.body)) : undefined });
    return new Response(JSON.stringify(answer), { status: 200, headers: { "content-type": "application/json" } });
  }) as typeof fetch;
  try {
    await fn();
  } finally {
    globalThis.fetch = real;
  }
  return seen;
}

const noStore = { getItem: () => null, removeItem: () => {}, setItem: () => {} };
const memory = (init: string[] = []) => {
  let v: string | null = init.length ? JSON.stringify(init) : null;
  return { getItem: () => v, removeItem: () => {}, setItem: (_k: string, x: string) => void (v = x) };
};

test("list screen: the networks come first, each with its kind, peers and state, and the actions sit in the header", () => {
  const raw = html(createElement(ui.NetworkListScreen, { nets: [personal, org], error: null, store: noStore }));
  const out = text(raw);
  assert.match(out, /Personal/);
  assert.match(out, /Organization/);
  assert.match(out, /home/);
  assert.match(out, /acme/);
  assert.match(out, /1 connected/);
  assert.match(out, /0 connected of 2 members/);
  assert.match(out, /Connected/);
  assert.match(out, /No peers connected/);
  assert.match(out, /ahto \(read\)/);
  assert.match(out, /Create a network/);
  assert.match(out, /Join with an invite/);
  assert.match(raw, /href="#\/networks\/home"/);
  // The forms are not on the page until asked for.
  assert.doesNotMatch(out, /Listen addresses/);
  assert.doesNotMatch(out, /Finish joining/);
  assert.doesNotMatch(out, /Fingerprint\s+Paste/);
});

test("list screen: with no network it is an empty state with the two actions; a gateway without the route gets one sentence and no actions", () => {
  const empty = text(html(createElement(ui.NetworkListScreen, { nets: [], error: null, store: noStore })));
  assert.match(empty, /in no network yet/);
  assert.equal(empty.match(/Create a network/g)?.length, 1);
  assert.equal(empty.match(/Join with an invite/g)?.length, 1);
  assert.doesNotMatch(empty, /ahto p2p ca init/);
  const old = text(html(createElement(ui.NetworkListScreen, { nets: null, error: "no route matches the path", store: noStore })));
  assert.match(old, /This gateway is an older build and does not have networks; update ahto to use them\./);
  assert.doesNotMatch(old, /no route matches/);
  assert.doesNotMatch(old, /Create a network|Join with an invite/);
  const boom = text(html(createElement(ui.NetworkListScreen, { nets: null, error: "boom", store: noStore })));
  assert.match(boom, /did not load/);
  assert.doesNotMatch(boom, /older build/);
});

test("list screen: Finish joining shows only on the row of a join that waits for a grant", () => {
  const none = text(html(createElement(ui.NetworkListScreen, { nets: [personal], error: null, store: memory() })));
  assert.doesNotMatch(none, /Finish joining|Waiting for/);
  const waiting = text(html(createElement(ui.NetworkListScreen, { nets: [personal], error: null, store: memory(["acme"]) })));
  assert.match(waiting, /Waiting for a grant/);
  assert.match(waiting, /acme/);
  assert.match(waiting, /Finish joining/);
  // Once the network is in the list its key is in place: no row.
  const listed = text(html(createElement(ui.NetworkListScreen, { nets: [org], error: null, store: memory(["acme"]) })));
  assert.doesNotMatch(listed, /Waiting for a grant/);
});

test("detail screen: this machine, peers, shares and, for an organization, members", () => {
  const self: Self = { network: "acme", peer_id: "12D3KooWacme", mode: "full", listen: ["/ip4/127.0.0.1/udp/18322/quic-v1"], addrs: [], reachability: "public", routing: 1, bootstrap: [], log_entries: "3" };
  const peers: Peer[] = [{ peer_id: "12D3KooWpeerpeerpeerpeerpeerpeer", name: "laptop", addrs: [], direction: "inbound", latency_ms: 12 }];
  const members: Member[] = [{ peer_id: "12D3KooWmember", name: "ana", roles: ["admin"], expires: null, revoked: false, live: true, connected: true }];
  const props = { id: "acme", net: org, self, selfError: null, peers, peersLoading: false, members, membersLoading: false };
  const out = text(html(createElement(ui.NetworkDetail, props)));
  assert.match(out, /Organization network/);
  assert.match(out, /12D3KooWacme/);
  assert.match(out, /laptop/);
  assert.match(out, /12 ms/);
  assert.match(out, /ana/);
  assert.match(out, /connected/);
  const personalOut = text(html(createElement(ui.NetworkDetail, { ...props, id: "home", net: personal })));
  assert.match(personalOut, /Personal network/);
  assert.doesNotMatch(personalOut, /Everyone the network's log names/);
});

test("create screen: a form that posts the name and shows the peer ID and the restart note", async () => {
  const form = html(createElement(ui.CreateForm, { onClose: () => {}, onCreated: () => {} }));
  assert.match(text(form), /Advanced/);
  assert.match(text(form), /Create/);
  assert.doesNotMatch(form, /disabled=""/, "Create looks enabled until a request runs");
  const { createNetwork } = await import("../src/networks.ts");
  const answer = { network: "home", peer_id: "12D3KooWnew", settings: "/x/settings.yaml", restart_required: true };
  const seen = await withFetch(answer, () => createNetwork(" home ", ["/ip4/127.0.0.1/udp/18323/quic-v1"]));
  assert.deepEqual(seen, [{ url: "/api/v1/p2p/networks", method: "POST", body: { network: "home", listen: ["/ip4/127.0.0.1/udp/18323/quic-v1"] } }]);
  const done = text(html(createElement(ui.CreatedShown, { done: answer, onDone: () => {} })));
  assert.match(done, /Created home/);
  assert.match(done, /Restart ahto serve/);
  assert.match(done, /12D3KooWnew/);
});

test("invite screen: the form posts hours and bootstrap; the card shows the secrets once", async () => {
  const form = text(html(createElement(ui.InviteCard, { id: "acme" })));
  assert.match(form, /Invite a machine/);
  assert.match(form, /Make invite/);
  const { createInvite } = await import("../src/networks.ts");
  const made = { network: "acme", invite: "INVITE-TEXT", fingerprint: "sha256:fp", needs_psk: true, expires: null };
  const seen = await withFetch(made, () => createInvite("acme", 7200, ["/ip4/127.0.0.1/udp/1/p2p/x"]));
  assert.deepEqual(seen, [{ url: "/api/v1/p2p/networks/acme/invites", method: "POST", body: { ttl_seconds: "7200", bootstrap: ["/ip4/127.0.0.1/udp/1/p2p/x"] } }]);
  const shown = html(createElement(ui.InviteShown, { made, onDone: () => {} }));
  assert.match(text(shown), /Shown once/);
  assert.match(text(shown), /pre-shared key/);
  for (const s of ["INVITE-TEXT", "sha256:fp"]) assert.ok(shown.includes(s), s);
  assert.ok(!form.includes("INVITE-TEXT"), "the form holds no secret");
});

test("join screen: the form posts invite, fingerprint and listen; the card shows the peer ID", async () => {
  const form = text(html(createElement(ui.JoinForm, { onClose: () => {}, onJoined: () => {} })));
  assert.match(form, /Paste the invite and/);
  assert.match(form, /Advanced/);
  const { joinNetwork } = await import("../src/networks.ts");
  const joined = { network: "acme", fingerprint: "sha256:fp", peer_id: "12D3KooWjoin", invite_id: "i1", settings: "/x", restart_required: true, grant_key: "GRANT-KEY" };
  const seen = await withFetch(joined, () => joinNetwork(" INV ", " sha256:fp ", ["/ip4/127.0.0.1/udp/18324/quic-v1"]));
  assert.deepEqual(seen, [{ url: "/api/v1/p2p/networks:join", method: "POST", body: { invite: "INV", fingerprint: "sha256:fp", listen: ["/ip4/127.0.0.1/udp/18324/quic-v1"] } }]);
  const done = text(html(createElement(ui.JoinedShown, { done: joined, onDone: () => {} })));
  assert.match(done, /Joined acme/);
  assert.match(done, /12D3KooWjoin/);
  assert.ok(html(createElement(ui.JoinedShown, { done: joined, onDone: () => {} })).includes("GRANT-KEY"));
});

test("admit and finish screens: the admin admits with the grant key and publishes; the joiner pastes the grant", async () => {
  const form = text(html(createElement(ui.AdmitCard, { id: "acme" })));
  assert.match(form, /Admit a joiner/);
  assert.match(form, /Paste the joiner.{1,8}s peer ID\./);
  assert.doesNotMatch(form, /ahto p2p/);
  const { admitMember, publishLog, finishJoin } = await import("../src/networks.ts");
  const admitted = { network: "acme", peer_id: "12D3KooWjoin", entry_index: "4", roles: ["member"], expires: null, log_entries: "5", grant: "GRANT-TEXT", grant_expires: "2026-12-04T00:00:00Z" };
  let seen = await withFetch(admitted, () => admitMember("acme", " 12D3KooWjoin ", " laptop ", "i1", " GKEY "));
  assert.deepEqual(seen, [{ url: "/api/v1/p2p/networks/acme/members", method: "POST", body: { peer_id: "12D3KooWjoin", name: "laptop", invite_id: "i1", grant_key: "GKEY", grant_ttl_seconds: 0 } }]);
  const shown = html(createElement(ui.AdmittedShown, { id: "acme", done: admitted, onDone: () => {} }));
  assert.ok(shown.includes("GRANT-TEXT"));
  assert.match(text(shown), /Shown once/);
  assert.match(text(shown), /Publish the log/);
  const none = html(createElement(ui.AdmittedShown, { id: "acme", done: { ...admitted, grant: "", grant_expires: null }, onDone: () => {} }));
  assert.doesNotMatch(none, /Shown once/);
  seen = await withFetch({ targets: [], log_entries: "5", head: "h", fingerprint: "f" }, () => publishLog("acme"));
  assert.deepEqual(seen, [{ url: "/api/v1/p2p/networks/acme/log:publish", method: "POST", body: { to: [] } }]);
  seen = await withFetch({ network: "acme", psk_file: "/x/acme.psk", restart_required: true }, () => finishJoin(" GRANT-TEXT "));
  assert.deepEqual(seen, [{ url: "/api/v1/p2p/networks:finish-join", method: "POST", body: { grant: "GRANT-TEXT" } }]);
  const fin = text(html(createElement(ui.FinishForm, {})));
  assert.match(fin, /Grant/);
  assert.match(fin, /Finish/);
  const joined = { network: "acme", fingerprint: "f", peer_id: "p", invite_id: "i", settings: "/x", restart_required: true, grant_key: "GK" };
  const j = text(html(createElement(ui.JoinedShown, { done: joined, onDone: () => {} })));
  assert.doesNotMatch(j, /ahto p2p/);
  assert.match(j, /Finish/);
  const done = text(html(createElement(ui.FinishedShown, { done: { network: "acme", psk_file: "/x/acme.psk", restart_required: true }, onDone: () => {} })));
  assert.match(done, /Finished joining acme/);
  assert.match(done, /\/x\/acme\.psk/);
});

test("off screen: a gateway that refuses networks gets the explainer, the two lines to run it and no actions", () => {
  const pub = text(html(createElement(ui.NetworksOffScreen, { off: "public" })));
  assert.match(pub, /Run it on your machine/);
  assert.match(pub, /Off on this public gateway/);
  assert.match(pub, /no sign-in/);
  assert.match(pub, /curl -fsSL https:\/\/ahto\.dev\/install\.sh \| sh/);
  assert.match(pub, /ahto serve/);
  assert.match(pub, /Your networks, as cards/);
  assert.match(pub, /Invite a machine/);
  assert.match(pub, /Who is connected/);
  assert.doesNotMatch(pub, /Create a network|Join with an invite|Make invite|older build/);
  assert.doesNotMatch(pub, /peerd|@/);
  assert.match(text(html(createElement(ui.NetworksOffScreen, { off: "remote" }))), /takes clients from other machines/);
  assert.match(text(html(createElement(ui.NetworksOffScreen, { off: "refused" }))), /refuses the networks service/);
});

test("the page: Loading before GetInfo, the explainer and no ListNetworks call on a refusing gateway, the list on one that serves", async () => {
  const { NotificationsContext } = (await vite.ssrLoadModule("/src/notifications.tsx")) as typeof import("../src/notifications.tsx");
  const gw = (denied: string[], pub: boolean) => ({
    needs: [],
    count: () => 0,
    gateway: { data: { info: { public: pub, allow_remote: false, denied_rpcs: denied } } as never, error: null, loading: false, reload: () => {} },
  });
  const page = (value: object) => createElement(NotificationsContext.Provider, { value: value as never }, createElement(ui.NetworksPage, { rest: "" }));
  const real = globalThis.fetch;
  const calls: string[] = [];
  globalThis.fetch = (async (url: string) => {
    calls.push(String(url));
    return new Response("{}", { status: 200, headers: { "content-type": "application/json" } });
  }) as typeof fetch;
  try {
    // No provider: the context's default has no GetInfo yet.
    const loading = text(html(createElement(ui.NetworksPage, { rest: "" })));
    assert.match(loading, /Loading/);
    assert.doesNotMatch(loading, /Run it on your machine|Create a network/);
    const refused = text(html(page(gw(["ahto.p2p.v1.P2PService.ListNetworks"], true))));
    assert.match(refused, /Run it on your machine/);
    assert.match(refused, /Off on this public gateway/);
    assert.doesNotMatch(refused, /Loading|Create a network|Join with an invite/);
    // The detail address is gated the same way.
    const detail = text(html(createElement(NotificationsContext.Provider, { value: gw(["ahto.p2p.v1.P2PService.ListNetworks"], true) as never }, createElement(ui.NetworksPage, { rest: "acme" }))));
    assert.match(detail, /Run it on your machine/);
    const served = text(html(page(gw([], false))));
    assert.doesNotMatch(served, /Run it on your machine/);
    assert.match(served, /Networks/);
    assert.deepEqual(calls.filter((u) => /networks/i.test(u)), [], "a server render starts no request; the refusing page also mounts no list that could");
  } finally {
    globalThis.fetch = real;
  }
});
