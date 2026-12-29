// Sign-in for the web UI (atlas/prd/0005, chunk 2): the gateway's IdentityService over REST
// (proto/ahto/identity/v1/identity.proto). Written for ahto on 2026-11-30. The types are the REST JSON as the
// gateway writes it (src/protocol/transcode/bind.go: proto field names, every field present, int64 as a
// string, bytes as standard base64, a Timestamp as RFC 3339), the way debug.ts types the Debugger's reads.
//
// Identity is on only when the gateway is in a network and its authority (RFC 0014). Then every route but
// /healthz answers 401 "sign in first" until the browser holds the `ahto_session` cookie, which the gateway
// sets on a sign-in (HttpOnly, SameSite Strict): this file never sees it. With identity off, the routes
// below answer 404 and the UI works as before. The helpers at the end are pure, so test/identity.test.ts
// checks them on their own.
import { ApiError, call, serverText, unserved } from "./api.ts";
import { keepPagePart } from "./page-part.ts";

export type Session = {
  id: string;
  person_id: string;
  credential_id: string;
  created_at: string | null;
  last_used_at: string | null;
  idle_expires_at: string | null;
  expires_at: string | null;
  /** The network's profile asks for a fresh sign-in: every call but this one and sign-out is refused. */
  needs_reauth: boolean;
  /** This browser's session, in a list of them. */
  current: boolean;
  /** What signed in (the browser's user agent, or the CLI), as the gateway recorded it. */
  client: string;
  /** Only in the answer that opens the session, and taken out of it at once (`opened`). */
  page_secret?: string;
};
export type Grant = { id: string; principal_id: string; role: string; resource: string };
export type Person = { id: string; display_name: string; owner: boolean; grants: Grant[]; state: string; created_at: string | null };
export type SessionAnswer = { session: Session | null; person: Person | null };
export type Challenge = { nonce: string; expires_at: string | null; network_fingerprint: string; rp_id: string; attestation_required: boolean };
export type Sessions = { sessions: Session[]; next_page_token: string; total_size: string };
export type AuthorityNode = { peer_id: string; leader: boolean; reachable: boolean };
export type Authority = {
  lease_state: string;
  lease_expires_at: string | null;
  last_verified_at: string | null;
  serve_last_verified_until: string | null;
  epoch: string;
  nodes: AuthorityNode[];
  outage: string;
  certificate_superseded: boolean;
};
export type Credential = {
  id: string;
  person_id: string;
  kind: string;
  label: string;
  key_type: string;
  fingerprint: string;
  state: string;
  created_at: string | null;
  last_used_at: string | null;
};
export type Credentials = { credentials: Credential[]; next_page_token: string; total_size: string };

const post = <T>(path: string, body: unknown) =>
  call<T>(path, { method: "POST", headers: { "content-type": "application/json" }, body: JSON.stringify(body), credentials: "same-origin" });

export const getSession = (signal?: AbortSignal) => call<SessionAnswer>("/v1/identity/session", { signal });
export const createChallenge = () => post<Challenge>("/v1/identity/signin/challenge", {});
/** A call that opens a session: the second part of its secret goes to the page's storage and nowhere else. */
async function opened(path: string, body: unknown): Promise<SessionAnswer> {
  const a = await post<SessionAnswer>(path, body);
  if (a.session?.page_secret) keepPagePart(a.session.page_secret);
  if (a.session) delete a.session.page_secret;
  return a;
}
export const signInWithCode = (code: string) => opened("/v1/identity/signin", { one_time_code: code });
export const signOut = async () => {
  await post<Record<string, never>>("/v1/identity/signout", {});
  keepPagePart("");
};
export const listSessions = (signal?: AbortSignal) => call<Sessions>("/v1/identity/sessions?page_size=50", { signal });
export const revokeSession = (id: string) => post<Record<string, never>>("/v1/identity/sessions/revoke", { id });
export const getAuthority = (signal?: AbortSignal) => call<Authority>("/v1/identity/authority", { signal });
/** One person's device keys and passkeys (an admin with no person would get the whole network's). */
export const listCredentials = (personId: string, signal?: AbortSignal) =>
  call<Credentials>(`/v1/identity/credentials?${new URLSearchParams({ person_id: personId, page_size: "50" })}`, { signal });

// ── Passkeys (WebAuthn) ─────────────────────────────────────────────────────
// The gateway is the relying party: the challenge is the sign-in nonce, the relying party ID is the host the
// page is on (`rp_id`: the gateway's answer must equal the page's host, else `ForeignOriginError` and no ceremony),
// and user verification is required.
// The user handle is the person's id as UTF-8 (src/identity/webauthn.go), so a passkey made here signs in as
// that person and nobody else. Browsers refuse an IP address as the relying party: use `localhost`.

export const passkeysHere = () => typeof window !== "undefined" && !!window.PublicKeyCredential && !!navigator.credentials;
/** Whether a page on this host can use passkeys: browsers take a host name as the relying party, never an IP
 *  address (127.0.0.1 or [::1]), so `ahto ui`'s address needs `localhost` instead. */
export const passkeyHost = (hostname: string) => !!hostname && !/^\d{1,3}(\.\d{1,3}){3}$/.test(hostname) && !hostname.includes(":") && !hostname.startsWith("[");

/** The same page on `localhost` when it is open on a loopback IP (127.0.0.1 or [::1], which `ahto ui` may
 *  print): same scheme, port, path, query and hash. Null for any other host, so a public name or a LAN
 *  address is never rewritten. */
export function localhostUrl(loc: Pick<Location, "protocol" | "hostname" | "port" | "pathname" | "search" | "hash">): string | null {
  if (loc.hostname !== "127.0.0.1" && loc.hostname !== "[::1]" && loc.hostname !== "::1") return null;
  return `${loc.protocol}//localhost${loc.port ? `:${loc.port}` : ""}${loc.pathname}${loc.search}${loc.hash}`;
}

// A browser cannot be asked whether it holds a passkey for this gateway (that would leak which sites a person
// uses), so this browser remembers that one worked here: made in the account menu, or used to sign in. The
// sign-in page leads with the passkey only then.
const PASSKEY_KEY = "ahto.passkey";
export function passkeyKnown(): boolean {
  try {
    return localStorage.getItem(PASSKEY_KEY) === "1";
  } catch {
    return false;
  }
}
export function rememberPasskey(): void {
  try {
    localStorage.setItem(PASSKEY_KEY, "1");
  } catch {
    // Storage is off: the page falls back to the code, which always works.
  }
}

// The offer to make a passkey after a one-time-code sign-in is shown once: a dismissal is remembered here.
const OFFER_KEY = "ahto.passkey.offer";
export function passkeyOfferDismissed(): boolean {
  try {
    return localStorage.getItem(OFFER_KEY) === "dismissed";
  } catch {
    return false;
  }
}
export function dismissPasskeyOffer(): void {
  try {
    localStorage.setItem(OFFER_KEY, "dismissed");
  } catch {
    // Storage is off: the notice is simply offered again next time.
  }
}

/** Whether this page can use a passkey at all: a browser with passkeys and a host name rather than an IP. */
export const canUsePasskey = (loc: Pick<Location, "hostname">, here = passkeysHere()) => here && passkeyHost(loc.hostname);

/** What the sign-in page offers on this host. `passkey`: a passkey action is shown (a browser with passkeys, a
 *  host name rather than an IP). `passkeyFirst`: it leads, because this browser has used one here; otherwise the
 *  code leads and the passkey is the second choice below it, since a passkey synced from another device or a
 *  cleared browser is not recorded here. On a loopback IP, `localhost` is the link to the same page where one can. */
export function signInOffer(
  loc: Parameters<typeof localhostUrl>[0],
  here = passkeysHere(),
  known = passkeyKnown(),
): { passkey: boolean; passkeyFirst: boolean; localhost: string | null } {
  const passkey = canUsePasskey(loc, here);
  return { passkey, passkeyFirst: passkey && known, localhost: here ? localhostUrl(loc) : null };
}

/** Whether to offer a passkey after a one-time-code sign-in: on a host that can hold one, when this browser has
 *  not made or used one here and the person has not dismissed the offer. */
export const shouldOfferPasskey = (loc: Pick<Location, "hostname">, here = passkeysHere(), known = passkeyKnown(), dismissed = passkeyOfferDismissed()) =>
  canUsePasskey(loc, here) && !known && !dismissed;

/** Sign in, or sign in again, with a passkey this device or a phone holds. */
export async function signInWithPasskey(): Promise<SessionAnswer> {
  const ch = await createChallenge();
  const got = (await navigator.credentials.get({
    publicKey: { challenge: bytesOf(ch.nonce), rpId: rpOf(ch), userVerification: "required", allowCredentials: [], timeout: 120_000 },
  })) as PublicKeyCredential | null;
  if (!got) throw new Error("No passkey was chosen.");
  const a = got.response as AuthenticatorAssertionResponse;
  const answer = await opened("/v1/identity/signin", {
    nonce: ch.nonce,
    passkey: {
      credential_id: b64url(new Uint8Array(got.rawId)),
      client_data_json: b64(new Uint8Array(a.clientDataJSON)),
      authenticator_data: b64(new Uint8Array(a.authenticatorData)),
      signature: b64(new Uint8Array(a.signature)),
      user_handle: a.userHandle ? b64(new Uint8Array(a.userHandle)) : "",
    },
  });
  rememberPasskey();
  return answer;
}

/** One passkey registration over the challenge `ch`, for the user handle `userId` (the person's id as UTF-8): the
 *  one place a passkey is created, for `addPasskey` and `joinWithInvite`. */
async function registerPasskey(ch: Challenge, userId: string, displayName: string): Promise<{ client_data_json: string; attestation_object: string }> {
  const made = (await navigator.credentials.create({
    publicKey: {
      challenge: bytesOf(ch.nonce),
      rp: { id: rpOf(ch), name: "ahto" },
      user: { id: new TextEncoder().encode(userId), name: userId, displayName },
      pubKeyCredParams: [
        { type: "public-key", alg: -7 },
        { type: "public-key", alg: -8 },
        { type: "public-key", alg: -257 },
      ],
      authenticatorSelection: { userVerification: "required", residentKey: "required" },
      attestation: ch.attestation_required ? "direct" : "none",
      timeout: 120_000,
    },
  })) as PublicKeyCredential | null;
  if (!made) throw new Error("No passkey was made.");
  const r = made.response as AuthenticatorAttestationResponse;
  return { client_data_json: b64(new Uint8Array(r.clientDataJSON)), attestation_object: b64(new Uint8Array(r.attestationObject)) };
}

/** Make a passkey for the signed-in person and add it to their credentials. The gateway takes it only within
 *  five minutes of a sign-in. */
export async function addPasskey(person: Person, label: string): Promise<Credential> {
  const ch = await createChallenge();
  const passkey = await registerPasskey(ch, person.id, personName(person));
  const got = await post<{ credential: Credential }>("/v1/identity/credentials", { nonce: ch.nonce, credential: { label, passkey } });
  rememberPasskey();
  return got.credential;
}

/** The person id a join over this challenge creates: the lowercase hex of the first 16 bytes of
 *  SHA-256("ahto/person/v1\n" + nonce), the nonce as raw bytes (`joinID`, src/identity/invites.go). The passkey's
 *  user handle is these characters as UTF-8, so the passkey names the person before they exist. */
export async function joinPersonId(nonce: Uint8Array<ArrayBuffer>, digest = (b: Uint8Array<ArrayBuffer>) => crypto.subtle.digest("SHA-256", b)): Promise<string> {
  const prefix = new TextEncoder().encode("ahto/person/v1\n");
  const msg = new Uint8Array(prefix.length + nonce.length);
  msg.set(prefix);
  msg.set(nonce, prefix.length);
  return [...new Uint8Array(await digest(msg)).slice(0, 16)].map((x) => x.toString(16).padStart(2, "0")).join("");
}

/** Join the network from an invite link with a new passkey (RFC 0014, simplified sign-in): a challenge, a passkey
 *  whose user handle is the id the join will give the person, then AcceptInvite, which spends the invite and
 *  signs the person in. No name is asked for: the log keeps none (src/identity/invites.go). */
export async function joinWithInvite(token: string, label: string, code = ""): Promise<SessionAnswer> {
  const ch = await createChallenge();
  const id = await joinPersonId(bytesOf(ch.nonce));
  const passkey = await registerPasskey(ch, id, label);
  const answer = await opened("/v1/identity/invites/accept", { token, nonce: ch.nonce, display_name: "", code, credential: { label, passkey } });
  rememberPasskey();
  return answer;
}

/** The gateway takes a passkey only from its own origin (src/protocol/principal.go, OwnOrigin; study 0084) and
 *  answers an empty `rp_id` anywhere else: a page on another port, or behind a proxy that changes the host. Then no
 *  ceremony is run, and the person is told where to open the link. */
export class ForeignOriginError extends Error {
  constructor() {
    super("This page is not on the gateway's own address, so a passkey cannot be made here. Open the link at the address the gateway itself serves, not through another site or port.");
  }
}
const rpOf = (ch: Challenge) => {
  // An empty rp_id is the gateway's refusal of this origin; one that is not this page's host would make the browser
  // throw SecurityError (shown as "needs a host name"), so it is the same refusal, before any ceremony.
  if (!ch.rp_id || (typeof location !== "undefined" && ch.rp_id !== location.hostname)) throw new ForeignOriginError();
  return ch.rp_id;
};

// ── Pure helpers ────────────────────────────────────────────────────────────

/** Standard base64, the way protojson writes bytes. */
export function b64(b: Uint8Array): string {
  let s = "";
  for (const x of b) s += String.fromCharCode(x);
  return btoa(s);
}
/** URL-safe base64 without padding: a WebAuthn credential id. */
export const b64url = (b: Uint8Array) => b64(b).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
/** Bytes from either base64 alphabet, with or without padding. */
export function bytesOf(s: string): Uint8Array<ArrayBuffer> {
  const std = s.replace(/-/g, "+").replace(/_/g, "/");
  const bin = atob(std + "=".repeat((4 - (std.length % 4)) % 4));
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}

/** The one-time code in the address `ahto ui` opens (`http://host/#CODE`): eight letters A–Z and digits 2–7. */
export function codeFromHash(hash: string): string | null {
  const m = /^#([A-Za-z2-7]{8})$/.exec(hash.trim());
  return m ? m[1].toUpperCase() : null;
}
/** The invite link is `/invite#TOKEN`: 32 random bytes as unpadded base64url, 43 characters, in the fragment so a
 *  server log never holds it. The older `/#invite=TOKEN` (`ahto ui --phone` printed it) is still read, and the gate
 *  moves it to `/invite#TOKEN` without sending it anywhere. Anything else is not read as an invite. */
export const INVITE_PATH = "/invite";
export function inviteFromHash(hash: string, path = ""): string | null {
  const m = path === INVITE_PATH ? /^#(?:invite=)?([A-Za-z0-9_-]{43})$/.exec(hash.trim()) : /^#invite=([A-Za-z0-9_-]{43})$/.exec(hash.trim());
  return m ? m[1] : null;
}
/** The token from what a person pastes on the "needs its invite" page: the full link (`https://host/invite#TOKEN`, or the
 *  older `/#invite=TOKEN`), a `#TOKEN` fragment, or the bare token. Anything else is not an invite: null. */
export function inviteFromPaste(text: string): string | null {
  const t = text.trim();
  const i = t.indexOf("#");
  if (i >= 0) return inviteFromHash(t.slice(i), INVITE_PATH);
  return inviteFromHash("#" + t, INVITE_PATH);
}
/** Whether an address is an invite link (`/invite#...` or `#invite=...`, whatever follows): the gate takes it, and the
 *  router, the nav and `useHashQuery` skip it so a signed-in tab never routes to "invite=...". */
export const isInviteHash = (hash: string) => hash.startsWith("#invite=") || (typeof location !== "undefined" && location.pathname === INVITE_PATH);

/** What an invite link may show its holder (PeekInvite): a state and public facts, no secret, no person. */
export type InvitePeek = {
  state: "STATE_VALID" | "STATE_NEEDS_CODE" | "STATE_USED" | "STATE_EXPIRED" | "STATE_REVOKED";
  display_name?: string;
  expires_at?: string;
  read_only?: boolean;
  /** A protobuf Duration as JSON: seconds with an "s". */
  access_ttl?: string;
  tester_requests_per_second?: number;
  tester_calls_per_second?: number;
  used_device_kind?: string;
};
/** Checks an invite by its token without spending it. The token travels in the body, never in a URL. */
export const peekInvite = (token: string) => post<InvitePeek>("/v1/identity/invites/peek", { token });
/** Whole days of a protobuf Duration ("7776000s"); 0 for none. */
export const durationDays = (d?: string) => Math.round(Number.parseFloat(d ?? "0") / 86400) || 0;
/** The command a tester runs in a terminal to join with the link's token. An invite with a code is asked for it there. */
export const joinCommand = (origin: string, token: string) => `ahto identity join --url ${origin} --invite ${token}`;
/** What a person types into the code field: spaces and dashes dropped, upper case, at most eight. */
export const codeInput = (s: string) =>
  s
    .toUpperCase()
    .replace(/[^A-Z2-7]/g, "")
    .slice(0, 8);

/** Where the UI stands with the gateway's identity service, from GetSession's answer or failure.
 *  off: the gateway has no identity service (404 or unimplemented; not in a network): nothing changes. A public gateway
 *  is read like any other (the demo has identity on): only its answer decides.
 *  signin: identity is on and this browser has no session.
 *  in: signed in. error: the service answered something else; the UI says so and does not lock anyone out. */
export type IdState = { kind: "off" } | { kind: "signin"; why: string } | { kind: "in"; session: Session; person: Person } | { kind: "error"; message: string };
export function identityState(got: SessionAnswer | null, err: unknown): IdState {
  if (err) {
    if (err instanceof ApiError && (err.status === 404 || err.code === "not_found" || err.code === "unimplemented")) return { kind: "off" };
    if (unserved(err)) return { kind: "off" };
    if (err instanceof ApiError && (err.status === 401 || err.code === "unauthenticated")) return { kind: "signin", why: "" };
    return { kind: "error", message: serverText(err) };
  }
  if (!got?.session) return { kind: "signin", why: "" };
  return { kind: "in", session: got.session, person: got.person ?? { id: got.session.person_id, display_name: "", owner: false, grants: [], state: "", created_at: null } };
}

/** Whether the top bar shows "sign-in is off" on a gateway without identity: only on a private one. A public
 *  gateway lets anyone read, so it says nothing; an unknown answer (GetInfo not back yet) says nothing too. */
export const showSignInOff = (state: IdState["kind"] | null, info: { public?: boolean } | null | undefined) =>
  state === "off" && !!info && info.public !== true;

/** A person's name: the display name, else their id. */
export const personName = (p: Pick<Person, "id" | "display_name"> | null | undefined) => p?.display_name?.trim() || p?.id || "";

/** The role to show: Owner, Admin or Member, from the person's grants. Nothing when the gateway gives none. */
export function roleOf(p: Pick<Person, "owner" | "grants"> | null | undefined): string {
  if (!p) return "";
  if (p.owner) return "Owner";
  const roles = new Set((p.grants ?? []).map((g) => g.role));
  if (roles.has("ROLE_ADMIN")) return "Admin";
  if (roles.has("ROLE_MEMBER")) return "Member";
  return "";
}

/** The lease line: nothing when the node holds its lease, else what people should know. */
export function leaseText(a: Pick<Authority, "lease_state" | "serve_last_verified_until"> | null | undefined, now = Date.now()): { tone: "warn" | "bad"; text: string } | null {
  switch (a?.lease_state) {
    case "LEASE_STATE_RECONNECTING":
      return { tone: "warn", text: "Reconnecting to the network's authority. Calls to other nodes wait until it is back." };
    case "LEASE_STATE_SERVING_LAST_VERIFIED": {
      const until = a.serve_last_verified_until ? Date.parse(a.serve_last_verified_until) : NaN;
      const left = Number.isFinite(until) && until > now ? ` for ${minutesText(until - now)}` : "";
      return { tone: "warn", text: `The network's authority is unreachable. Members are checked against the last verified list${left}.` };
    }
    case "LEASE_STATE_OFF":
      return { tone: "bad", text: "This node has no lease from the network's authority. Sign-ins and calls to other nodes are refused." };
    case "LEASE_STATE_NOT_VOTER":
      return { tone: "warn", text: "This node is not one of the authority's voters, so it never holds a lease. It is not in authority.voters; add it there, or call a voter." };
    default:
      return null;
  }
}
const minutesText = (ms: number) => {
  const m = Math.max(1, Math.round(ms / 60_000));
  return m < 60 ? `${m} min` : `${Math.floor(m / 60)} h${m % 60 ? ` ${m % 60} min` : ""}`;
};

/** A session's client as a short name: the browser and OS from a user agent, or the text as it is. */
export function clientText(ua: string): string {
  const s = ua.trim();
  if (!s) return "Unknown client";
  if (!/Mozilla\//.test(s)) return s.length > 40 ? `${s.slice(0, 39)}…` : s;
  const browser = /Edg\//.test(s) ? "Edge" : /Firefox\//.test(s) ? "Firefox" : /Chrome\//.test(s) ? "Chrome" : /Safari\//.test(s) ? "Safari" : "Browser";
  const os = /iPhone|iPad/.test(s) ? "iOS" : /Android/.test(s) ? "Android" : /Mac OS X/.test(s) ? "macOS" : /Windows/.test(s) ? "Windows" : /Linux/.test(s) ? "Linux" : "";
  return os ? `${browser} on ${os}` : browser;
}

/** A sign-in failure as a person reads it: the gateway's own line, with the WebAuthn errors browsers throw. */
export function signInError(e: unknown): string {
  if (e instanceof ForeignOriginError) return e.message;
  if (e instanceof DOMException) {
    if (e.name === "NotAllowedError") return "The passkey request was cancelled or timed out.";
    if (e.name === "InvalidStateError") return "This device already holds a passkey for you here.";
    if (e.name === "SecurityError") return "Passkeys need a host name, not an IP address: open the page on localhost or its domain.";
    if (e.name === "NotSupportedError") return "This browser or device cannot make that kind of passkey.";
  }
  const t = serverText(e);
  if (/one-time code is not valid/i.test(t)) return "That code is not valid. Codes work once and for a few minutes: run ahto ui for a new one.";
  if (/reauthenticate first|last five minutes/i.test(t)) return "Adding a passkey needs a recent sign-in. Sign out and in again, then add it.";
  if (/code is wrong/i.test(t)) return "That code is not right. Check the six digits you were sent.";
  if (/invite is not valid/i.test(t)) return "This invite link has expired or was already used. Ask for a new one.";
  if (/challenge has expired/i.test(t)) return "The request took too long. Try again.";
  if (/used meanwhile/i.test(t)) return "This invite was used meanwhile. Ask for a new one.";
  if (/bound already/i.test(t)) return "That passkey is already added.";
  return t;
}

export const NO_PASSKEY_HINT = "This browser may not have a passkey for this gateway yet. Sign in with a one-time code instead.";
/** A failed passkey sign-in as a person reads it. Only a cancelled, timed-out or refused passkey request (the browser
 *  has no passkey to offer) gets the hint that leads to the one-time code; every other failure (a gateway error, a
 *  rejected signature, a network failure, an unsupported host) keeps its own line from signInError. */
export function passkeySignInError(e: unknown): string {
  if (e instanceof DOMException && (e.name === "NotAllowedError" || e.name === "AbortError")) return NO_PASSKEY_HINT;
  return signInError(e);
}
