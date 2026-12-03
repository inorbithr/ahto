// The Networks page's data (RFC 0034, "Join"): the gateway's P2PService over REST
// (proto/ahto/p2p/v1/p2p.proto), typed by hand the way identity.ts types IdentityService. The types are the
// REST JSON as the gateway writes it (proto field names, every field present, int64 as a string, a
// Timestamp as RFC 3339). The helpers at the end are pure, so test/networks.test.ts checks them alone.
//
// An invite's one-time code is a secret. It is held in the page's state for as long as the card is open and
// is never written to the address, localStorage or a log: `createInvite` and `joinNetwork` take it in a
// body only, and the gateway keeps neither the arguments nor the answer in its call log.
import { call } from "./api.ts";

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
export type Invite = { network: string; invite: string; fingerprint: string; code: string; expires: string | null };
export type Created = { network: string; peer_id: string; settings: string; restart_required: boolean };
export type Joined = { network: string; fingerprint: string; peer_id: string; invite_id: string; settings: string; restart_required: boolean };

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
export const joinNetwork = (invite: string, fingerprint: string, code: string, listen: string[]) =>
  post<Joined>("/v1/p2p/networks:join", { invite: invite.trim(), fingerprint: fingerprint.trim(), code: code.trim(), listen });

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

/** Why the join form cannot be sent yet, or "" when it can. A psk network's invite needs its code; whether
 *  one does is only known to the gateway, so the code is optional here. */
export function joinProblem(invite: string, fingerprint: string): string {
  if (invite.trim() === "") return "Paste the invite.";
  if (fingerprint.trim() === "") return "Paste the fingerprint the admin sent with it, apart from the invite.";
  return "";
}

/** What a member's row says about it. */
export const memberState = (m: Pick<Member, "revoked" | "live" | "connected">) => (m.revoked ? "revoked" : !m.live ? "expired" : m.connected ? "connected" : "offline");

/** A peer ID cut for a row: the first and last characters. The whole one stays in the title. */
export const shortPeer = (id: string) => (id.length > 16 ? `${id.slice(0, 8)}…${id.slice(-6)}` : id);
