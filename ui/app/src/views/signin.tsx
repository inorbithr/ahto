// Sign-in in the web UI (atlas/prd/0005, chunk 2). Written for ahto on 2026-11-30.
//
// IdentityGate wraps the app. Before anything loads it asks the gateway for this browser's session
// (identity.ts): no identity service means the app as it always was; a session means the app, with the
// session menu in the top bar; neither means the sign-in page, since every route but /healthz then answers
// 401. A later 401 (signed out in another tab, the session revoked or expired) asks again (api.ts fires
// SIGNIN_EVENT). The one-time code `ahto ui` prints opens the page as `/#CODE`: the code leaves the address
// before it is sent, so it never stays in the history. An invite link is `/invite#TOKEN` (the older
// `/#invite=TOKEN`, which `ahto ui --phone` prints a QR of, is moved there in the browser, the fragment kept):
// the token stays in the fragment, which no server sees, and a person who is not signed in gets the invite
// page (InvitePage) instead of the sign-in page.
import { cn } from "@inorbithr/ui/frame/cn";
import { BookOpen, KeyRound, LogOut, Plus, X } from "lucide-react";
import { createContext, type FormEvent, type ReactNode, useCallback, useContext, useEffect, useRef, useState } from "react";
import { ApiError, forgetGateway, getInfo, SIGNIN_EVENT, unserved, useLoad } from "../api.ts";
import { AhtoMark } from "../brand.tsx";
import { docUrl } from "../docs-data.ts";
import { agoText } from "../format.ts";
import {
  addPasskey,
  dismissPasskeyOffer,
  passkeySignInError,
  shouldOfferPasskey,
  clientText,
  codeFromHash,
  codeInput,
  durationDays,
  INVITE_PATH,
  inviteFromHash,
  inviteFromPaste,
  type InvitePeek,
  joinCommand,
  joinWithInvite,
  peekInvite,
  type Credential,
  getAuthority,
  getSession,
  identityState,
  type IdState,
  leaseText,
  listCredentials,
  listSessions,
  canUsePasskey,
  rememberPasskey,
  signInOffer,
  type Person,
  personName,
  revokeSession,
  roleOf,
  type Session,
  type SessionAnswer,
  showSignInOff,
  signInError,
  signInWithCode,
  signInWithPasskey,
  signOut,
} from "../identity.ts";
import { go } from "../nav.ts";
import { useOutageEpoch } from "../outage.ts";
import { Avatar, CopyButton, EYEBROW, FIELD, outlineButton, Pill, primaryButton } from "../parts.tsx";

/** The code from `/#CODE` or the invite token from `/invite#TOKEN` (or `/#invite=TOKEN`), taken when the app loads or the address
 *  changes to it (the link opened in a tab that already shows the sign-in page only changes the hash), and
 *  dropped from the address at once. */
function takeHash(): { code: string | null; invite: string | null } {
  if (typeof location === "undefined") return { code: null, invite: null };
  const code = codeFromHash(location.hash);
  const invite = inviteFromHash(location.hash, location.pathname);
  // The one link form is /invite#TOKEN (the old /#invite=TOKEN moves to the same path). Either way the token
  // leaves the address at once, with no hash left, and is held in memory only.
  if (invite) history.replaceState(history.state, "", INVITE_PATH + location.search);
  else if (code) history.replaceState(history.state, "", location.pathname + location.search);
  return { code, invite };
}
const first = takeHash();
let hashCode = first.code;
let hashInvite = first.invite;

type Identity = { person: Person; session: Session; signOut: () => Promise<void> };
const IdentityContext = createContext<Identity | null>(null);
/** The signed-in person and session; null when the gateway has no identity service. */
export const useIdentity = () => useContext(IdentityContext);
/** What the gate found when nobody is signed in here: "off" (no identity service) or "error". */
const GateKind = createContext<IdState["kind"] | null>(null);

export function IdentityGate({ children }: { children: ReactNode }) {
  const [state, setState] = useState<IdState | null>(null);
  const [failed, setFailed] = useState("");
  const [offer, setOffer] = useState(false);
  const [, leave] = useState(0); // leaving /invite changes only the address: this draws the gate again
  // The invite from the address, held in memory until it is used or set aside; never written anywhere.
  const [invite, setInvite] = useState<string | null>(() => {
    const t = hashInvite;
    hashInvite = null;
    return t;
  });
  // One check at a time: a check asked for while one runs runs once after it, so an answer from before a
  // sign-in never lands after it.
  const running = useRef(false);
  const again = useRef(false);
  // "Is this server public?" is GetInfo.public (ADR 0005), asked once before the first session read. A public
  // server may still have an identity service (the demo does, for invite links), so the session is read here too:
  // 404 or unimplemented is "off", 401 or a session is "on" (ADR 0005, 2026-12-22). A public server lets an
  // anonymous browser read its public surface, so there a 401 is not a locked door: only an invite page shows.
  // A failed GetInfo is not asked again here (a 401 would fire SIGNIN_EVENT, which would only run this check again).
  const isPublic = useRef<boolean | null>(null);
  const check = useCallback(async () => {
    if (running.current) {
      again.current = true;
      return;
    }
    running.current = true;
    try {
      do {
        again.current = false;
        let got: SessionAnswer | null = null;
        let err: unknown = null;
        if (isPublic.current === null) isPublic.current = await getInfo().then((i) => i.public === true, () => false);
        try {
          got = await getSession();
        } catch (e) {
          err = e;
        }
        let next = identityState(got, err);
        // A code is used once, by the check that finds it: signed out, or asked to sign in again. Signed in
        // already, it is dropped, so it never signs in by itself after a later sign-out.
        const code = hashCode;
        hashCode = null;
        if (code && (next.kind === "signin" || (next.kind === "in" && next.session.needs_reauth))) {
          try {
            next = identityState(await signInWithCode(code), null);
            setOffer(shouldOfferPasskey(location));
          } catch (e) {
            setFailed(signInError(e));
          }
        }
        if (next.kind === "in" && !next.session.needs_reauth) setInvite(null);
        setState(next);
      } while (again.current);
    } finally {
      running.current = false;
    }
  }, []);
  useEffect(() => {
    void check();
    const on = () => void check();
    const onHash = () => {
      const { code, invite: token } = takeHash();
      if (token) {
        setInvite(token);
        setFailed("");
        void check();
        return;
      }
      if (!code) return;
      hashCode = code;
      setFailed("");
      void check();
    };
    window.addEventListener(SIGNIN_EVENT, on);
    window.addEventListener("hashchange", onHash);
    return () => {
      window.removeEventListener(SIGNIN_EVENT, on);
      window.removeEventListener("hashchange", onHash);
    };
  }, [check]);

  // The gateway came back after the check failed: ask again, so the page does not wait for a reload.
  const outages = useOutageEpoch();
  const kind = useRef<string | undefined>(undefined);
  kind.current = state?.kind;
  useEffect(() => {
    if (outages > 0 && kind.current === "error") void check();
  }, [outages, check]);

  const signedIn = useCallback((a: SessionAnswer, how?: "code" | "passkey") => {
    setFailed("");
    setInvite(null);
    if (location.pathname === INVITE_PATH) history.replaceState(history.state, "", "/");
    forgetGateway(); // what the gateway told before this sign-in may differ from what it tells this person
    setOffer(how === "code" && shouldOfferPasskey(location));
    setState(identityState(a, null));
  }, []);
  const out = useCallback(async () => {
    try {
      await signOut();
    } finally {
      forgetGateway();
      setState({ kind: "signin", why: "" });
    }
  }, []);

  if (!state) return <div className="bg-background h-dvh" />;
  const leaveInvite = () => {
    setInvite(null);
    history.replaceState(history.state, "", "/");
    leave((n) => n + 1);
  };
  const onInvitePath = typeof location !== "undefined" && location.pathname === INVITE_PATH;
  if (state.kind === "signin" && invite) return <InvitePage token={invite} onIn={signedIn} onOther={leaveInvite} />;
  // `/invite` with no readable token (bare, or a malformed fragment) stays on the invite page, never on Home or the lake.
  if (state.kind === "signin" && onInvitePath)
    return <InvitePage token={null} onToken={(t) => { setInvite(t); history.replaceState(history.state, "", INVITE_PATH + location.search); }} onIn={signedIn} onOther={leaveInvite} />;
  // Sign-in off: a full link and a bare one get the same plain page, with no sign-in state invented for a pasted token.
  if (state.kind === "off" && onInvitePath) return <MissingInvite noSignIn onOther={leaveInvite} />;
  // Public and no session: the public surface is open to anyone, so the app shows as it does with identity off.
  if (state.kind === "signin" && isPublic.current) return <GateKind.Provider value="off">{children}</GateKind.Provider>;
  if (state.kind === "signin") return <SignInPage failed={failed} onIn={signedIn} />;
  if (state.kind === "in" && state.session.needs_reauth) return <SignInPage again={state.person} failed={failed} onIn={signedIn} onOut={out} />;
  if (state.kind !== "in") return <GateKind.Provider value={state.kind}>{children}</GateKind.Provider>;
  return (
    <IdentityContext.Provider value={{ person: state.person, session: state.session, signOut: out }}>
      {children}
      <LeaseBanner />
      {offer ? <PasskeyOffer person={state.person} done={() => setOffer(false)} /> : null}
    </IdentityContext.Provider>
  );
}

/** The whole window while nobody is signed in: a passkey, or the one-time code from `ahto ui`. */
export function SignInPage({ failed, again, onIn, onOut }: { failed: string; again?: Person; onIn: (a: SessionAnswer, how?: "code" | "passkey") => void; onOut?: () => void }) {
  const [code, setCode] = useState("");
  const [busy, setBusy] = useState<"" | "code" | "passkey">("");
  const [error, setError] = useState(failed);
  useEffect(() => setError(failed), [failed]);
  // One primary action (identity.ts signInOffer). A passkey this browser has used leads, with the code behind a
  // link. Otherwise the code leads and the passkey is a second outline button below it (a passkey synced from
  // another device is not recorded here). No passkey at all on an IP host or without WebAuthn.
  const offer = signInOffer(location);
  const passkeyFirst = offer.passkeyFirst;
  const [showCode, setShowCode] = useState(false);
  // A failed passkey opens the code form and moves focus to it (the effect runs after the form is there).
  const codeField = useRef<HTMLInputElement>(null);
  const [focusCode, setFocusCode] = useState(0);
  useEffect(() => {
    if (focusCode > 0) codeField.current?.focus();
  }, [focusCode]);
  const codeOpen = !passkeyFirst || showCode;
  const passkeyButton = (
    <button type="button" className={cn(outlineButton, "h-9 w-full")} disabled={!!busy} onClick={() => void run("passkey", signInWithPasskey)}>
      <KeyRound aria-hidden />
      {busy === "passkey" ? "Waiting for the passkey…" : "Sign in with a passkey"}
    </button>
  );

  const run = async (kind: "code" | "passkey", f: () => Promise<SessionAnswer>) => {
    setBusy(kind);
    setError("");
    try {
      onIn(await f(), kind);
    } catch (e) {
      if (kind === "passkey") {
        setError(passkeySignInError(e));
        setShowCode(true);
        setFocusCode((n) => n + 1);
      } else setError(signInError(e));
      setBusy("");
    }
  };
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (code.length === 8) void run("code", () => signInWithCode(code));
  };

  return (
    <main className="bg-background text-foreground grid min-h-dvh place-items-center px-4 py-10">
      <div className="w-full max-w-[22rem]">
        <div className="mb-6 flex flex-col items-center gap-3 text-center">
          <AhtoMark className="size-9" />
          <h1 className="text-[19px] font-semibold tracking-[-0.01em]">{again ? "Sign in again" : "Sign in to ahto"}</h1>
          <p className="text-muted-foreground text-[13px] leading-relaxed">
            {again
              ? `This network asks for a fresh sign-in every so often. Sign in again as ${personName(again)} to go on.`
              : passkeyFirst
                ? "This gateway is in a private network. Sign in with your passkey."
                : "This gateway is in a private network. Sign in with a one-time code."}
          </p>
        </div>
        <div className="bg-card space-y-4 rounded-xl border p-5 shadow-xs">
          {offer.localhost ? (
            <p className="text-muted-foreground text-[12px] leading-relaxed">
              Passkeys need a host name, not an IP address.{" "}
              <a href={offer.localhost} className="text-foreground underline underline-offset-2">
                Open this page on localhost
              </a>{" "}
              to use one.
            </p>
          ) : null}
          {passkeyFirst ? passkeyButton : null}
          {passkeyFirst && !showCode ? (
            <button type="button" className="text-muted-foreground hover:text-foreground mx-auto block text-[12.5px] underline-offset-2 hover:underline" onClick={() => setShowCode(true)}>
              No passkey here? Use a one-time code
            </button>
          ) : null}
          {codeOpen ? (
            <form onSubmit={submit} className="space-y-2">
              <label htmlFor="signin-code" className={EYEBROW}>
                One-time code
              </label>
              <div className="flex gap-2">
                <input
                  id="signin-code"
                  ref={codeField}
                  value={code}
                  onChange={(e) => setCode(codeInput(e.target.value))}
                  autoComplete="one-time-code"
                  autoCapitalize="characters"
                  spellCheck={false}
                  inputMode="text"
                  placeholder="ABCD2345"
                  aria-describedby="signin-code-help"
                  className={cn(FIELD, "h-9 font-mono text-[14px] tracking-[0.2em]")}
                />
                <button type="submit" className={cn(passkeyFirst ? outlineButton : primaryButton, "h-9")} disabled={code.length !== 8 || !!busy}>
                  {busy === "code" ? "Signing in…" : "Sign in"}
                </button>
              </div>
              <p id="signin-code-help" className="text-muted-foreground text-[12px] leading-relaxed">
                Run <code className="bg-muted rounded px-1 py-0.5 font-mono text-[11.5px]">ahto ui</code> on the gateway&apos;s machine. It prints a code
                that works once, for a few minutes, and opens this page signed in.
              </p>
            </form>
          ) : null}
          {offer.passkey && !passkeyFirst ? passkeyButton : null}
          {error ? (
            <p role="alert" className="rounded-md border border-red-500/30 bg-red-500/10 px-3 py-2 text-[12.5px] text-red-700 dark:text-red-300">
              {error}
            </p>
          ) : null}
        </div>
        {onOut ? (
          <button type="button" className="text-muted-foreground hover:text-foreground mx-auto mt-4 block text-[12.5px] underline-offset-2 hover:underline" onClick={onOut}>
            Sign out instead
          </button>
        ) : null}
      </div>
    </main>
  );
}

/** The longest the invite page keeps its passkey button off while the gateway has not answered the peek. */
const PEEK_WAIT_MS = 10_000;

/** The window for a person who opened an invite link (`/invite#TOKEN`) and is not signed in. It peeks at the invite (no
 *  secret comes back) and says who invited them, what they get, for how long, how to install ahto and the one join
 *  command with a Copy button, beside "Create passkey", which makes a passkey for this host and joins with it
 *  (identity.ts joinWithInvite). An invite with a code asks for it. A used, expired or withdrawn link, or one the
 *  gateway does not know, says so and offers the usual sign-in page. The passkey button waits for the peek's answer, but
 *  no longer than PEEK_WAIT_MS, so a dead link leaves no passkey behind and a gateway that never answers does not keep
 *  the person out; a later answer still counts. A peek that fails for another reason (network, rate limit) still lets
 *  the person join, and the join says why if the link is no good. */
export function InvitePage({ token, onToken, onIn, onOther }: { token: string | null; onToken?: (t: string) => void; onIn: (a: SessionAnswer, how?: "code" | "passkey") => void; onOther: () => void }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [peek, setPeek] = useState<InvitePeek | null>(null);
  const [asked, setAsked] = useState<"pending" | "unknown" | "settled">("pending"); // how the peek ended
  const [code, setCode] = useState("");
  const can = canUsePasskey(location);
  useEffect(() => {
    if (token === null) return;
    let live = true;
    setPeek(null);
    setAsked("pending");
    const limit = setTimeout(() => setAsked((a) => (a === "pending" ? "settled" : a)), PEEK_WAIT_MS);
    peekInvite(token).then(
      (p) => {
        if (!live) return;
        setPeek(p);
        setAsked("settled");
      },
      (e) => live && setAsked(e instanceof ApiError && e.code === "not_found" && !unserved(e) ? "unknown" : "settled"),
    );
    return () => {
      live = false;
      clearTimeout(limit);
    };
  }, [token]);
  const needsCode = peek?.state === "STATE_NEEDS_CODE";
  const open = asked !== "unknown" && (peek === null || peek.state === "STATE_VALID" || needsCode);
  const ready = asked !== "pending" && (!needsCode || /^[0-9]{6}$/.test(code));
  const join = async () => {
    if (token === null) return;
    setBusy(true);
    setError("");
    try {
      onIn(await joinWithInvite(token, clientText(navigator.userAgent), code), "passkey");
    } catch (e) {
      setError(signInError(e));
      setBusy(false);
    }
  };
  if (token === null) return <MissingInvite onToken={onToken} onOther={onOther} />;
  const days = durationDays(peek?.access_ttl);
  const rate = peek?.tester_requests_per_second;
  const closed =
    peek?.state === "STATE_USED"
      ? `This invite was already used${peek.used_device_kind ? ` on a ${peek.used_device_kind}` : ""}. Ask for a new one.`
      : peek?.state === "STATE_EXPIRED"
        ? "This invite has expired. Ask for a new one."
        : peek?.state === "STATE_REVOKED"
          ? "This invite was withdrawn. Ask for a new one."
          : asked === "unknown"
            ? "This gateway does not know this link. Check that you copied all of it, or ask the person who sent it for a new one."
            : "";
  return (
    <main className="bg-background text-foreground grid min-h-dvh place-items-center px-4 py-10">
      <div className="w-full max-w-[26rem]">
        <div className="mb-6 flex flex-col items-center gap-3 text-center">
          <AhtoMark className="size-9" />
          <h1 className="text-[19px] font-semibold tracking-[-0.01em]">{closed ? "This invite can't be used" : "You're invited to the ahto demo"}</h1>
          {peek?.display_name ? <p className="text-muted-foreground text-[13px]">Invited by {peek.display_name}</p> : null}
        </div>
        <div className="bg-card space-y-4 rounded-xl border p-5 shadow-xs">
          {closed ? (
            <p role="status" className="text-[13px] leading-relaxed">
              {closed}
            </p>
          ) : null}
          {open && peek ? (
            <ul className="text-muted-foreground list-disc space-y-1 pl-4 text-[13px] leading-relaxed">
              <li>{peek.read_only ? "Read-only access: you can look, not change anything." : "Access to this gateway."}</li>
              {peek.read_only && rate ? <li>Up to {rate} requests a second.</li> : null}
              <li>{days ? `Your access lasts ${days} days from when you join.` : "Your access has no set end."}</li>
              {peek.expires_at ? <li>This link works once and ends {new Date(peek.expires_at).toLocaleString()}.</li> : null}
            </ul>
          ) : null}
          {open && needsCode ? (
            <label className="block text-[12.5px]">
              The 6-digit code you were sent
              <input className={cn(FIELD, "mt-1 w-full tracking-[0.3em]")} inputMode="numeric" autoComplete="one-time-code" maxLength={6} value={code} onChange={(e) => setCode(e.target.value.replace(/\D/g, ""))} />
            </label>
          ) : null}
          {open ? (
            <>
              <button type="button" className={cn(primaryButton, "h-10 w-full")} disabled={!can || busy || !ready} onClick={() => void join()}>
                <KeyRound aria-hidden />
                {busy ? "Waiting for the passkey…" : "Create passkey"}
              </button>
              {can ? null : (
                <p className="text-muted-foreground text-[12px] leading-relaxed">
                  This browser or address cannot make a passkey. Open the invite link in a browser with passkeys, at the gateway&apos;s https address.
                </p>
              )}
              {peek ? (
              <div className="space-y-2 border-t pt-4">
                <p className="text-[12.5px] font-medium">Or from a terminal</p>
                <code className="bg-muted block rounded-md px-2.5 py-2 text-[12px] wrap-anywhere">curl -fsSL https://ahto.dev/install.sh | sh</code>
                <code className="bg-muted block rounded-md px-2.5 py-2 text-[12px] wrap-anywhere">{joinCommand(location.origin, token)}</code>
                <CopyButton text={joinCommand(location.origin, token)} label="Copy join command" />
                {needsCode ? <p className="text-muted-foreground text-[12px]">The command asks for the 6-digit code you were sent.</p> : null}
              </div>
              ) : null}
            </>
          ) : null}
          {error ? (
            <p role="alert" className="rounded-md border border-red-500/30 bg-red-500/10 px-3 py-2 text-[12.5px] text-red-700 dark:text-red-300">
              {error}
            </p>
          ) : null}
        </div>
        <button type="button" className="text-muted-foreground hover:text-foreground mx-auto mt-4 block text-[12.5px] underline-offset-2 hover:underline" disabled={busy} onClick={onOther}>
          Sign in another way
        </button>
      </div>
    </main>
  );
}

/** `/invite` with no token, or one that is not 43 base64url characters: the same window as InvitePage, asking for the
 *  invite. The one field takes the full link or the token; a good paste goes to the gate, which shows InvitePage for it
 *  (and so peeks as it always does). Nothing is read from the lake behind it. */
export function MissingInvite({ noSignIn, onToken, onOther }: { noSignIn?: boolean; onToken?: (t: string) => void; onOther: () => void }) {
  const [text, setText] = useState("");
  const [shown, setShown] = useState(false); // the error waits for a paste, a blur or a whole-token length
  const t = text.trim();
  const bad = t !== "" && inviteFromPaste(t) === null && (shown || t.length >= 43);
  const take = (v: string) => {
    setText(v);
    if (v.trim() === "") setShown(false);
    const token = inviteFromPaste(v);
    if (token) onToken?.(token);
  };
  return (
    <main className="bg-background text-foreground grid min-h-dvh place-items-center px-4 py-10">
      <div className="w-full max-w-[26rem]">
        <div className="mb-6 flex flex-col items-center gap-3 text-center">
          <AhtoMark className="size-9" />
          <h1 className="text-[19px] font-semibold tracking-[-0.01em]">{noSignIn ? "This gateway has no sign-in" : "This link is missing its invite"}</h1>
          <p className="text-muted-foreground text-[13px]">{noSignIn ? "An invite link has nothing to open here: this gateway does not ask anyone to sign in." : "Open the full link you were sent, or paste it here."}</p>
        </div>
        {noSignIn ? null : (
          <div className="bg-card space-y-3 rounded-xl border p-5 shadow-xs">
            <label className="block text-[12.5px]">
              The invite link or token
              <input
                className={cn(FIELD, "mt-1 w-full font-mono")}
                autoComplete="off"
                spellCheck={false}
                autoFocus
                value={text}
                onChange={(e) => take(e.target.value)}
                onPaste={() => setShown(true)}
                onBlur={() => setShown(true)}
              />
            </label>
            {bad ? (
              <p role="alert" className="rounded-md border border-red-500/30 bg-red-500/10 px-3 py-2 text-[12.5px] text-red-700 dark:text-red-300">
                That is not an invite link or token. Paste the whole link you were sent.
              </p>
            ) : null}
          </div>
        )}
        <button type="button" className="text-muted-foreground hover:text-foreground mx-auto mt-4 block text-[12.5px] underline-offset-2 hover:underline" onClick={onOther}>
          {noSignIn ? "Go to the start page" : "Sign in another way"}
        </button>
      </div>
    </main>
  );
}

/** The one add-passkey action, for the account menu and the notice after a code sign-in (identity.ts addPasskey). */
const addPasskeyHere = (person: Person) => addPasskey(person, clientText(navigator.userAgent));

/** Offered once after a one-time-code sign-in on a host that can hold a passkey. Dismissing is remembered
 *  (identity.ts dismissPasskeyOffer); the account menu keeps "Add a passkey". */
export function PasskeyOffer({ person, done }: { person: Person; done: () => void }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const dismiss = () => {
    dismissPasskeyOffer();
    done();
  };
  const add = async () => {
    setBusy(true);
    setError("");
    try {
      await addPasskeyHere(person);
      done();
    } catch (e) {
      setError(signInError(e));
      setBusy(false);
    }
  };
  return (
    <div role="status" className="bg-card fixed right-3 bottom-3 z-50 w-[min(24rem,calc(100vw-1.5rem))] rounded-lg border p-3.5 text-[12.5px] shadow-md">
      <p className="leading-relaxed">
        Add a passkey to sign in without a code? It is saved for <span className="font-mono">{location.hostname}</span> and reaches your other devices only through your
        password manager&apos;s sync.
      </p>
      {error ? <p className="mt-2 text-red-700 dark:text-red-300">{error}</p> : null}
      <div className="mt-2.5 flex gap-2">
        <button type="button" className={cn(outlineButton, "h-8")} disabled={busy} onClick={() => void add()}>
          <KeyRound aria-hidden />
          {busy ? "Waiting for the passkey…" : "Add a passkey"}
        </button>
        <button type="button" className="text-muted-foreground hover:text-foreground px-2 text-[12.5px]" disabled={busy} onClick={dismiss}>
          Not now
        </button>
      </div>
    </div>
  );
}

const SECURITY_DOC = `${docUrl("security")}#how-ahto-keeps-itself-safe`;

/** Whether the top bar's menu says sign-in is off: on a private gateway with no identity service, so a person
 *  knows it can be turned on. Null when it says nothing (identity on, or a public gateway, which has none);
 *  `remote` when the gateway takes other machines. */
export function useSignInOff(): { remote: boolean } | null {
  const kind = useContext(GateKind);
  const info = useLoad(getInfo, "info").data;
  if (!showSignInOff(kind, info)) return null;
  return { remote: info?.allow_remote === true };
}

/** What sign-in off means here and how to turn it on, in the top bar's menu. */
export function SignInOffPanel({ remote, close }: { remote: boolean; close: () => void }) {
  return (
    <div>
      <div className="border-b px-4 py-3">
        <p className="text-[13.5px] font-medium">Sign-in is off</p>
        <p className="text-muted-foreground mt-1 text-[12.5px] leading-relaxed">
          {remote
            ? "Other machines can reach this gateway, and it does not ask who they are."
            : "This gateway answers only on this machine, and it does not ask who you are."}
        </p>
      </div>
      <div className="px-4 py-3 text-[12.5px] leading-relaxed">
        <p className={cn(EYEBROW, "pb-1.5")}>Turn it on</p>
        <ol className="list-decimal space-y-1 pl-4">
          <li>
            Make this node a member of its network's authority group: <span className="font-mono text-[11.5px]">p2p.networks[].authority.member</span> in the config.
          </li>
          <li>Restart the gateway.</li>
          <li>
            Run <span className="font-mono text-[11.5px]">ahto ui</span> on this machine. It prints a one-time code that signs this browser in.
          </li>
        </ol>
        {remote ? <p className="text-muted-foreground mt-2 text-[12px]">A gateway that takes other machines prints no code: sign in first with allow_remote off.</p> : null}
      </div>
      <div className="p-2">
        <a
          href={SECURITY_DOC}
          onClick={(e) => {
            if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
            e.preventDefault();
            close();
            go(SECURITY_DOC);
          }}
          className="hover:bg-muted flex h-8 w-full items-center gap-2 rounded-md px-2 text-[13px]"
        >
          <BookOpen className="text-muted-foreground size-3.5" aria-hidden />
          How sign-in works
        </a>
      </div>
    </div>
  );
}

/** The account in the top bar's menu (top-menu.tsx): who, which role, their sessions and passkeys, sign out.
 *  `close` runs before signing out, so the menu is gone when the sign-in page comes back. */
export function AccountPanel({ me, close }: { me: Identity; close: () => void }) {
  const name = personName(me.person);
  const role = roleOf(me.person);
  const [sessions, setSessions] = useState<Session[] | null>(null);
  const [keys, setKeys] = useState<Credential[] | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState("");
  const load = useCallback(
    (signal?: AbortSignal) => {
      listSessions(signal).then(
        (r) => setSessions(r.sessions ?? []),
        (e) => signal?.aborted || setError(signInError(e)),
      );
      listCredentials(me.person.id, signal).then(
        (r) => {
          setKeys(r.credentials ?? []);
          if (r.credentials?.some((k) => k.kind === "KIND_PASSKEY")) rememberPasskey();
        },
        (e) => signal?.aborted || setError(signInError(e)),
      );
    },
    [me.person.id],
  );
  useEffect(() => {
    const ac = new AbortController();
    load(ac.signal);
    return () => ac.abort();
  }, [load]);

  const act = async (what: string, f: () => Promise<unknown>) => {
    setBusy(what);
    setError("");
    try {
      await f();
      load();
    } catch (e) {
      setError(signInError(e));
    } finally {
      setBusy("");
    }
  };
  const canPasskey = canUsePasskey(location);
  const since = me.session.created_at ? Date.parse(me.session.created_at) : NaN;

  return (
    <div>
      <div className="flex items-center gap-3 border-b px-4 py-3">
        <Avatar name={name} size={32} />
        <div className="min-w-0 flex-1">
          <p className="truncate text-[13.5px] font-medium" title={name}>
            {name}
          </p>
          <p className="text-muted-foreground truncate text-[11.5px]">{Number.isFinite(since) ? `Signed in ${agoText(since)}` : "Signed in"}</p>
        </div>
        {role ? <Pill tone={role === "Member" ? "muted" : "info"}>{role}</Pill> : null}
      </div>

      <section className="border-b py-2">
        <p className={cn(EYEBROW, "px-4 pt-1 pb-1.5")}>Sessions</p>
        {sessions === null ? (
          <p className="text-muted-foreground px-4 py-1.5 text-[12.5px]">Loading…</p>
        ) : (
          <ul>
            {sessions.map((s) => {
              const used = s.last_used_at ? Date.parse(s.last_used_at) : NaN;
              return (
                <li key={s.id} className="flex items-center gap-2 px-4 py-1.5 text-[12.5px]">
                  <span className="min-w-0 flex-1">
                    <span className="block truncate" title={s.client}>
                      {clientText(s.client)}
                    </span>
                    <span className="text-muted-foreground block text-[11.5px]">{Number.isFinite(used) ? `Used ${agoText(used)}` : " "}</span>
                  </span>
                  {s.current ? (
                    <Pill tone="live">This browser</Pill>
                  ) : (
                    <button
                      type="button"
                      className="text-muted-foreground hover:bg-muted hover:text-foreground grid size-7 place-items-center rounded-md disabled:opacity-50"
                      title="Sign this session out"
                      aria-label={`Sign out ${clientText(s.client)}`}
                      disabled={!!busy}
                      onClick={() => void act(`revoke:${s.id}`, () => revokeSession(s.id))}
                    >
                      <X className="size-3.5" aria-hidden />
                    </button>
                  )}
                </li>
              );
            })}
          </ul>
        )}
      </section>

      <section className="border-b py-2">
        <p className={cn(EYEBROW, "px-4 pt-1 pb-1.5")}>Passkeys and keys</p>
        {keys === null ? (
          <p className="text-muted-foreground px-4 py-1.5 text-[12.5px]">Loading…</p>
        ) : keys.length === 0 ? (
          <p className="text-muted-foreground px-4 py-1.5 text-[12.5px]">None yet. Add a passkey to sign in without a code.</p>
        ) : (
          <ul>
            {keys.map((k) => {
              const kind = k.kind === "KIND_PASSKEY" ? "Passkey" : "Device key";
              const label = k.label.trim();
              return (
                <li key={k.id} className="flex items-center gap-2 px-4 py-1.5 text-[12.5px]">
                  <KeyRound className="text-muted-foreground size-3.5 shrink-0" aria-hidden />
                  <span className="min-w-0 flex-1 truncate" title={label || k.fingerprint}>
                    {label || kind}
                  </span>
                  {label && label !== kind ? <span className="text-muted-foreground shrink-0 text-[11.5px]">{kind}</span> : null}
                </li>
              );
            })}
          </ul>
        )}
        <div className="px-4 pt-1.5 pb-1">
          <button
            type="button"
            className={cn(outlineButton, "w-full")}
            disabled={!canPasskey || !!busy}
            title={canPasskey ? undefined : "Passkeys need a host name: open this page on localhost or the gateway's domain."}
            onClick={() => void act("passkey", () => addPasskeyHere(me.person))}
          >
            <Plus aria-hidden />
            {busy === "passkey" ? "Waiting for the passkey…" : "Add a passkey"}
          </button>
        </div>
      </section>

      {error ? (
        <p role="alert" className="mx-4 mt-3 rounded-md border border-red-500/30 bg-red-500/10 px-3 py-2 text-[12px] text-red-700 dark:text-red-300">
          {error}
        </p>
      ) : null}
      <div className="p-2">
        <button
          type="button"
          className="hover:bg-muted flex h-8 w-full items-center gap-2 rounded-md px-2 text-[13px]"
          onClick={() => {
            close();
            void me.signOut();
          }}
        >
          <LogOut className="text-muted-foreground size-3.5" aria-hidden />
          Sign out
        </button>
      </div>
    </div>
  );
}

/** A line at the foot of the window while this node cannot reach the network's authority. Nobody is signed
 *  out meanwhile; it says what still works. Checked every 30 s. */
function LeaseBanner() {
  const [line, setLine] = useState<ReturnType<typeof leaseText>>(null);
  useEffect(() => {
    const ac = new AbortController();
    const tick = () =>
      getAuthority(ac.signal).then(
        (a) => setLine(leaseText(a)),
        () => undefined,
      );
    void tick();
    const id = setInterval(() => void tick(), 30_000);
    return () => {
      ac.abort();
      clearInterval(id);
    };
  }, []);
  if (!line) return null;
  return (
    <div
      role="status"
      className={cn(
        "fixed bottom-3 left-1/2 z-50 w-[min(36rem,calc(100vw-2rem))] -translate-x-1/2 rounded-lg border px-3.5 py-2 text-[12.5px] shadow-md backdrop-blur-md",
        line.tone === "bad" ? "border-red-500/30 bg-red-500/10 text-red-800 dark:text-red-200" : "border-amber-500/30 bg-amber-500/10 text-amber-900 dark:text-amber-100",
      )}
    >
      {line.text}
    </div>
  );
}
