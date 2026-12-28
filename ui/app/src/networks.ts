// The Networks page's data (RFC 0034, "Join"): the gateway's P2PService over REST
// (proto/ahto/p2p/v1/p2p.proto), typed by hand the way identity.ts types IdentityService. The types are the
// REST JSON as the gateway writes it (proto field names, every field present, int64 as a string, a
// Timestamp as RFC 3339). The helpers at the end are pure, so test/networks.test.ts checks them alone.
//
// An invite's grant key is a secret. It is held in the page's state for as long as the card is open and
// is never written to the address, localStorage or a log: `createInvite`, `joinNetwork`, `admitMember` and
// `finishJoin` take or answer it in a body only, and the gateway keeps neither the arguments nor the answer
// of the calls marked secret in its call log. The grant `admitMember` answers is a secret too.
import { type Store } from "./local.ts";
import { call, type Info, unserved } from "./api.ts";

export type Share = { repo: string; access: string };
export type Network = {
  id: string;
  admission: string;
  ca: string;
  fingerprint: string;
  peer_id: string;
  mode: string;
  reachability: string;
  members: number;
  connected: number;
  /** Whether it runs now; missing from an older gateway. */
  running?: boolean;
  shares: Share[];
};
export type Bootstrap = { peer_id: string; connected: boolean };
export type Self = {
  network: string;
  peer_id: string;
  mode: string;
  listen: string[];
  addrs: string[];
  reachability: string;
  routing: number;
  bootstrap: Bootstrap[];
  log_entries: string;
};
export type Peer = { peer_id: string; name: string; addrs: string[]; direction: string; latency_ms: number };
export type Member = { peer_id: string; name: string; roles: string[]; expires: string | null; revoked: boolean; live: boolean; connected: boolean };
export type Invite = { network: string; invite: string; fingerprint: string; needs_psk: boolean; expires: string | null };
export type Admitted = { network: string; peer_id: string; entry_index: string; roles: string[]; expires: string | null; log_entries: string; grant: string; grant_expires: string | null };
export type PublishTarget = { peer_id: string; ok: boolean; error: string };
export type Published = { targets: PublishTarget[]; log_entries: string; head: string; fingerprint: string };
export type Finished = { network: string; psk_file: string; restart_required: boolean };
export type Created = { network: string; peer_id: string; settings: string; restart_required: boolean };
export type Joined = { network: string; fingerprint: string; peer_id: string; invite_id: string; settings: string; restart_required: boolean; grant_key: string };

const base = (id: string) => `/v1/p2p/networks/${encodeURIComponent(id)}`;
const post = <T>(path: string, body: unknown) =>
  call<T>(path, { method: "POST", headers: { "content-type": "application/json" }, body: JSON.stringify(body), credentials: "same-origin" });

export const listNetworks = async (signal?: AbortSignal) => (await call<{ networks: Network[] }>("/v1/p2p/networks", { signal })).networks ?? [];
export const getSelf = (id: string, signal?: AbortSignal) => call<Self>(`${base(id)}/self`, { signal });
export const listPeers = async (id: string, signal?: AbortSignal) => (await call<{ peers: Peer[] }>(`${base(id)}/peers`, { signal })).peers ?? [];
export const listMembers = async (id: string, signal?: AbortSignal) => (await call<{ members: Member[] }>(`${base(id)}/members`, { signal })).members ?? [];
/** Makes a Personal network on this machine (the CLI's `ahto p2p init --save`): a key and an entry in the settings file. */
export const createNetwork = (network: string, listen: string[]) => post<Created>("/v1/p2p/networks", { network: network.trim(), listen });
/** Mints an invite. `ttlSeconds` 0 takes the default (24 hours, 1 hour for a network with a psk). */
export const createInvite = (id: string, ttlSeconds: number, bootstrap: string[]) =>
  post<Invite>(`${base(id)}/invites`, { ttl_seconds: String(ttlSeconds), bootstrap });
export const joinNetwork = (invite: string, fingerprint: string, listen: string[]) =>
  post<Joined>("/v1/p2p/networks:join", { invite: invite.trim(), fingerprint: fingerprint.trim(), listen });
/** Admits a joiner into the log (the CLI's `ahto p2p admit`). With the joiner's grant key (a psk network) the
 *  answer carries the sealed grant to send back; without one `grant` is empty. */
export const admitMember = (id: string, peerId: string, name: string, inviteId: string, grantKey: string, grantTtlSeconds = 0) =>
  post<Admitted>(`${base(id)}/members`, {
    peer_id: peerId.trim(),
    name: name.trim(),
    invite_id: inviteId.trim(),
    grant_key: grantKey.trim(),
    grant_ttl_seconds: grantTtlSeconds,
  });
/** Sends the log to the peers (the CLI's `ahto p2p publish`); `to` empty means every peer this node knows. */
export const publishLog = (id: string, to: string[] = []) => post<Published>(`${base(id)}/log:publish`, { to });
/** Finishes a psk join on the joiner with the grant the admin sent back (the CLI's `ahto p2p join --grant`). */
export const finishJoin = (grant: string) => post<Finished>("/v1/p2p/networks:finish-join", { grant: grant.trim() });

// ── Pure helpers ────────────────────────────────────────────────────────────

/** Where a network sits on the page: the ones a node admits by CA-signed log are an organization's; the
 *  rest (a list of peers, or an open one) are the person's own. */
export const kindOf = (n: Pick<Network, "admission">): "organization" | "personal" => (n.admission === "members" ? "organization" : "personal");

/** `#/networks/<id>`, the address of one network's page (RFC 0034: the network is in the address). */
export const networkHash = (id: string) => `#/networks/${encodeURIComponent(id)}`;
/** The network id in the rest of the address after `networks/`; "" for the list. */
export const networkFromRest = (rest: string) => {
  const first = rest.split("/").filter(Boolean)[0] ?? "";
  try {
    return decodeURIComponent(first);
  } catch {
    return first;
  }
};

/** The hours field as seconds: empty is 0 (the default), a whole number of hours up to 168 (a week), else null. */
export function ttlSeconds(hours: string): number | null {
  const t = hours.trim();
  if (t === "") return 0;
  if (!/^\d+$/.test(t)) return null;
  const h = Number(t);
  return h >= 1 && h <= 168 ? h * 3600 : null;
}

/** The listen field: one address per line or comma, blanks dropped. */
export const addrsOf = (text: string) =>
  text
    .split(/[\n,]/)
    .map((s) => s.trim())
    .filter(Boolean);

/** Why the create form cannot be sent yet, or "" when it can. The gateway refuses a name that is taken. */
export function createProblem(id: string): string {
  const t = id.trim();
  if (t === "") return "Name the network.";
  if (!/^[a-z0-9][a-z0-9-]{0,62}$/.test(t)) return "Lowercase letters, digits and dashes, up to 63, not starting with a dash.";
  return "";
}

/** Why the join form cannot be sent yet, or "" when it can. The grant key a psk network needs
 *  is made by the gateway on join, so the form asks for nothing more. */
export function joinProblem(invite: string, fingerprint: string): string {
  if (invite.trim() === "") return "Paste the invite.";
  if (fingerprint.trim() === "") return "Paste the fingerprint the admin sent with it, apart from the invite.";
  return "";
}

/** Why the admit form cannot be sent yet, or "" when it can. The grant key is optional: only a network with a
 *  pre-shared key sends one back. */
export const admitProblem = (peerId: string): string => (peerId.trim() === "" ? "Paste the joiner's peer ID." : "");

/** Why the finish form cannot be sent yet, or "" when it can. */
export const finishProblem = (grant: string): string => (grant.trim() === "" ? "Paste the grant the admin sent back." : "");

/** What a member's row says about it. */
export const memberState = (m: Pick<Member, "revoked" | "live" | "connected">) => (m.revoked ? "revoked" : !m.live ? "expired" : m.connected ? "connected" : "offline");

/** A peer ID cut for a row: the first and last characters. The whole one stays in the title. */
export const shortPeer = (id: string) => (id.length > 16 ? `${id.slice(0, 8)}…${id.slice(-6)}` : id);

/** The rpc whose refusal (GetInfo's denied_rpcs) means the whole P2PService is off. */
const NETWORKS_RPC = "ahto.p2p.v1.P2PService.ListNetworks";

/** Why a gateway does not offer networks, or null when it does. The gateway names the refused rpcs in
 *  `denied_rpcs` (cli/settings.go: a public gateway, or one open to other machines, with no sign-in to say who
 *  an admin is, refuses the whole service), so the page reads that and makes no call; `public` and `allow_remote`
 *  say which sentence to show. A gateway that refuses it for another reason (a policy) gets "refused". */
export const networksOff = (info: Pick<Info, "public" | "allow_remote" | "denied_rpcs">): "public" | "remote" | "refused" | null =>
  info.denied_rpcs?.includes(NETWORKS_RPC) ? (info.public ? "public" : info.allow_remote ? "remote" : "refused") : null;

/** Whether a failed read means this gateway does not serve networks at all (an older build, since a refusal is
 *  `networksOff`): the router's "no route matches", an rpc it does not have, a 404 or an unimplemented answer.
 *  The page then says so in one sentence and hides its actions; any other failure (a timeout, a refusal) is a
 *  different notice. */
export const gatewayLacksNetworks = (message: string | null | undefined): boolean =>
  !!message && (unserved(message) || /\b404\b|unimplemented|not implemented|method not allowed/i.test(message));

// A join on a pre-shared-key network is not over until the admin's grant is pasted. The gateway does not say
// which joins wait (the list has no such field), so the page remembers the NAME of each network whose join answered
// a grant key, in this browser, until Finish succeeds. Only the name is kept: the grant key and the grant are
// secrets and never leave the card's state.
const WAITING = "ahto.networks.waiting-for-grant";

/** The networks whose join is waiting for a grant, oldest first. A broken or missing store reads as none. */
export function waitingForGrant(store: Store | null | undefined): string[] {
  try {
    const v: unknown = JSON.parse(store?.getItem(WAITING) ?? "[]");
    return Array.isArray(v) ? v.filter((x): x is string => typeof x === "string" && x !== "") : [];
  } catch {
    return [];
  }
}
const keep = (store: Store | null | undefined, ids: string[]) => {
  try {
    store?.setItem(WAITING, JSON.stringify(ids));
  } catch {
    // A full or blocked store only means the row is not remembered after a reload.
  }
  return ids;
};
/** Remembers that `id` waits for a grant; the same name twice is one row. */
export const markWaiting = (store: Store | null | undefined, id: string) => {
  const now = waitingForGrant(store);
  return now.includes(id) ? now : keep(store, [...now, id]);
};
/** Forgets `id` once its join is finished. */
export const clearWaiting = (store: Store | null | undefined, id: string) => keep(store, waitingForGrant(store).filter((x) => x !== id));
/** Finish shows only for a join that waits: the Join answer carried a grant key. */
export const needsGrant = (joined: Pick<Joined, "grant_key">) => joined.grant_key !== "";

/** A network's state in one word for its card: not running, connected when a peer is, else waiting for a peer. */
export const stateOf = (n: Pick<Network, "connected" | "running">) =>
  n.running === false ? "Not running" : n.connected > 0 ? "Connected" : "No peers connected";
/** Peers in a sentence: "2 connected" for a Personal one, "2 connected, 5 members" when the log names members. */
export const peersText = (n: Pick<Network, "admission" | "connected" | "members">) =>
  n.admission === "members" ? `${n.connected} connected of ${n.members} member${n.members === 1 ? "" : "s"}` : `${n.connected} connected`;
