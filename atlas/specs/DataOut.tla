------------------------------- MODULE DataOut ------------------------------
(***************************************************************************)
(* What leaves a gateway for one peer, and under which grant (RFC 0036,    *)
(* chunk 3; RFC 0034 for the repository share list). The channels that     *)
(* exist today, modelled on:                                               *)
(*   - the members stream: src/p2p/node.go registers handleSync, which     *)
(*     sends the log from the common index. It wraps the stream in         *)
(*     peerconn (src/internal/peerconn), which asks Policy.Allowed on     *)
(*     every read and write; the first denial resets the stream and        *)
(*     closes the peer (cutIfDenied).                                      *)
(*   - Node.enforce and cutIfDenied (node.go:496, :510): close the peers   *)
(*     the log no longer allows. A close resets the peer's streams.        *)
(*   - the authority stream: src/p2p/authority/transport.go (voter) is     *)
(*     asked when a stream opens and, through the same peerconn wrapper,   *)
(*     on every read and write, which resets the stream of a peer that     *)
(*     stopped being a voter. Layer.cut resets the streams that are idle,  *)
(*     from the lease loop (lease.go:200).                                 *)
(*   - repository bytes: Shares.Allows (src/p2p/shares.go:105) has one      *)
(*     caller today, Server.Dispatch (src/agent/dispatch.go), and Dispatch *)
(*     models that. No code serves a repository to a peer yet (RFC 0008    *)
(*     chunk 5), so ServeRepo is the rule the RFC states, with no Go to    *)
(*     cite. The invariant on it says what that code must keep.            *)
(*                                                                         *)
(* Abstractions:                                                           *)
(*   - One peer. Entitled is the gater's view of it (Policy.Allowed): a    *)
(*     named peer is allowed while its member is live; an unnamed pinned   *)
(*     bootstrap peer is allowed always (Bootstrap = TRUE), by design,     *)
(*     so a joiner can fetch the log.                                      *)
(*   - A revoke is for good, as in the membership log. A removed voter     *)
(*     is not added back.                                                  *)
(*   - A send is one step; its content is not modelled, only to whom and  *)
(*     under which state it went.                                          *)
(*   - The run result (the patch) is Dispatch's; it is not repeated here.  *)
(*   - Time is not modelled; the tick (EnforceEvery) and the lease loop    *)
(*     are weak fairness on Enforce and Cut.                               *)
(***************************************************************************)
EXTENDS Naturals

CONSTANTS
    Bootstrap  \* the peer is an unnamed bootstrap pin: allowed, never entitled

ASSUME Bootstrap \in BOOLEAN

VARIABLES
    entitled,  \* the log names the peer and its member is live
    voter,     \* the peer holds a key of the current epoch certificate
    shared,    \* Shares.Allows(network, repo, AccessRead)
    conn,      \* the peer is connected
    pending,   \* the log changed and enforce has not run
    cutDue,    \* the certificate changed and the lease loop has not run
    mem,       \* a members stream is open
    auth,      \* an authority stream is open
    late,      \* the log went to a peer the log had revoked
    unnamed,   \* the log went to a peer the log never named
    authLate,  \* authority traffic went to a peer that is no longer a voter
    repoLeak   \* repository bytes went out while the repository was not shared

vars == <<entitled, voter, shared, conn, pending, cutDue, mem, auth,
          late, unnamed, authLate, repoLeak>>

\* Policy.Allowed for this peer.
Allowed == Bootstrap \/ entitled

Init ==
    /\ entitled = ~Bootstrap /\ voter = TRUE /\ shared = TRUE
    /\ conn = FALSE /\ pending = FALSE /\ cutDue = FALSE
    /\ mem = FALSE /\ auth = FALSE
    /\ late = FALSE /\ unnamed = FALSE /\ authLate = FALSE /\ repoLeak = FALSE

-----------------------------------------------------------------------------
(* The environment *)

\* A revoke entry reaches the log (a sync, a reload, an admin tool). Enforce is due.
Revoke ==
    /\ entitled
    /\ entitled' = FALSE /\ pending' = TRUE
    /\ UNCHANGED <<voter, shared, conn, cutDue, mem, auth, late, unnamed, authLate, repoLeak>>

\* A certificate takes the peer out of the voter set. The lease loop is due.
RemoveVoter ==
    /\ voter
    /\ voter' = FALSE /\ cutDue' = TRUE
    /\ UNCHANGED <<entitled, shared, conn, pending, mem, auth, late, unnamed, authLate, repoLeak>>

\* A settings reload swaps the share lists whole (Shares.Set).
Reshare ==
    /\ shared' = ~shared
    /\ UNCHANGED <<entitled, voter, conn, pending, cutDue, mem, auth, late, unnamed, authLate, repoLeak>>

-----------------------------------------------------------------------------
(* The gater and enforce *)

\* InterceptPeerDial, InterceptSecured.
Connect ==
    /\ ~conn /\ Allowed
    /\ conn' = TRUE
    /\ UNCHANGED <<entitled, voter, shared, pending, cutDue, mem, auth, late, unnamed, authLate, repoLeak>>

\* Node.enforce, from changed() or the tick: ClosePeer when the policy no longer allows,
\* which resets every stream of the peer.
Enforce ==
    /\ pending
    /\ pending' = FALSE
    /\ IF Allowed THEN UNCHANGED <<conn, mem, auth>>
       ELSE /\ conn' = FALSE /\ mem' = FALSE /\ auth' = FALSE
    /\ UNCHANGED <<entitled, voter, shared, cutDue, late, unnamed, authLate, repoLeak>>

-----------------------------------------------------------------------------
(* The members stream *)

\* The peer opens a sync on its connection (handleSync, node.go).
OpenMem ==
    /\ conn /\ ~mem
    /\ mem' = TRUE
    /\ UNCHANGED <<entitled, voter, shared, conn, pending, cutDue, auth, late, unnamed, authLate, repoLeak>>

\* exchange sends the log. The write asks Policy.Allowed first. When it says no, the
\* stream is reset and the peer is closed, which resets its other streams (cutIfDenied).
SendLog ==
    /\ mem
    /\ IF Allowed
       THEN /\ late' = (late \/ (~entitled /\ ~Bootstrap))
            /\ unnamed' = (unnamed \/ (~entitled /\ Bootstrap))
            /\ UNCHANGED <<conn, mem, auth>>
       ELSE /\ conn' = FALSE /\ mem' = FALSE /\ auth' = FALSE
            /\ UNCHANGED <<late, unnamed>>
    /\ UNCHANGED <<entitled, voter, shared, pending, cutDue, authLate, repoLeak>>

-----------------------------------------------------------------------------
(* The authority stream *)

\* Layer.Accept asks voter when the stream opens.
OpenAuth ==
    /\ conn /\ voter /\ ~auth
    /\ auth' = TRUE
    /\ UNCHANGED <<entitled, voter, shared, conn, pending, cutDue, mem, late, unnamed, authLate, repoLeak>>

\* Raft or lease traffic on an open stream. The wrapper asks voter on each read and write;
\* a peer that is no longer a voter gets a reset, not the traffic.
SendAuth ==
    /\ auth
    /\ IF voter THEN authLate' = (authLate \/ ~voter) /\ UNCHANGED auth
       ELSE auth' = FALSE /\ UNCHANGED authLate
    /\ UNCHANGED <<entitled, voter, shared, conn, pending, cutDue, mem, late, unnamed, repoLeak>>

\* Layer.cut, once per lease iteration: reset the streams of a peer that is not a voter.
Cut ==
    /\ cutDue
    /\ cutDue' = FALSE
    /\ auth' = (auth /\ voter)
    /\ UNCHANGED <<entitled, voter, shared, conn, pending, mem, late, unnamed, authLate, repoLeak>>

-----------------------------------------------------------------------------
(* Repository bytes: the RFC 0034 rule, no code yet *)

\* A read of the repository goes out only while Shares.Allows(read) says yes, asked at
\* send time, and only to a peer the gater lets stay.
ServeRepo ==
    /\ conn /\ shared
    /\ repoLeak' = (repoLeak \/ ~shared)
    /\ UNCHANGED <<entitled, voter, shared, conn, pending, cutDue, mem, auth, late, unnamed, authLate>>

Next ==
    \/ Revoke \/ RemoveVoter \/ Reshare
    \/ Connect \/ Enforce
    \/ OpenMem \/ SendLog
    \/ OpenAuth \/ SendAuth \/ Cut
    \/ ServeRepo

Spec == Init /\ [][Next]_vars /\ WF_vars(Enforce) /\ WF_vars(Cut)

-----------------------------------------------------------------------------
(* What the code keeps *)

TypeOK ==
    /\ {entitled, voter, shared, conn, pending, cutDue, mem, auth,
        late, unnamed, authLate, repoLeak} \subseteq BOOLEAN

\* A peer is connected only while the log allows it, or while an enforce is due.
ConnNeedsAllowed == conn => Allowed \/ pending

\* Streams live inside the connection: a close resets them.
StreamsNeedConn == (mem \/ auth) => conn

\* An authority stream is opened only for a voter.
AuthOpensForVoter == auth => voter \/ cutDue

\* Repository bytes go out only while the repository is shared for read. This is the
\* RFC 0034 rule; no Go code serves a repository yet, so it is a check on the design.
RepoOnlyShared == ~repoLeak

\* A revoked peer is disconnected, and a removed voter loses its streams.
RevokeEndsConn == (conn /\ ~Allowed) ~> ~conn
RemovalEndsAuth == (auth /\ ~voter) ~> ~auth

-----------------------------------------------------------------------------
(* Windows: NoLogAfterRevoke and NoAuthAfterRemoval were violated by the code before the *)
(* per-write checks and now hold; LogOnlyToNamed is a design choice and has a cfg that     *)
(* expects it violated. *)

\* The log is sent only to a peer Policy.Allowed admits. The model checks this against a
\* revoke that comes after the stream opened and before the next enforce, with the check
\* on every write.
NoLogAfterRevoke == ~late

\* The log is sent only to a peer the log names. A bootstrap node admits a pinned peer
\* before it is named, which is how a joiner starts.
LogOnlyToNamed == ~unnamed

\* Authority traffic goes only to a peer that is a voter. The model checks this against a
\* voter removal that comes before the next Layer.cut (lease loop), with the check on every
\* read and write.
NoAuthAfterRemoval == ~authLate
=============================================================================
