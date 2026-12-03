------------------------------ MODULE Dispatch ------------------------------
(***************************************************************************)
(* A run dispatched to a peer (RFC 0030, with the share list of RFC 0034): *)
(* what the peer checks before it takes a run, what it does while the run  *)
(* goes on, and when it lets the result out. Modelled on                   *)
(* src/agent/dispatch.go (Server.Dispatch, hold, the heartbeat that calls  *)
(* Recheck), src/agent/sandboxed.go (fetchTree, the patch) and             *)
(* src/p2p/shares.go (Shares.Allows, swapped whole by Shares.Set on        *)
(* reload).                                                                *)
(*                                                                         *)
(* Abstractions:                                                           *)
(*   - One caller, one repository. The caller is admitted while the log    *)
(*     says it is a live admin; Recheck says no from the revoke on. A      *)
(*     revoke is for good, as in the membership log.                       *)
(*   - Authorize, the egress, model and provider checks and the lease are  *)
(*     left out: each is a refusal before anything starts and is a plain   *)
(*     Go test. What stays is every check that depends on state that can   *)
(*     change: admission, the share list, the live runs.                   *)
(*   - A run is a slot with a state: accepted, fetched (the repository is  *)
(*     in the sandbox), then done (the patch went out) or stopped (a       *)
(*     heartbeat saw the caller's admission gone). The agent's events are  *)
(*     not modelled; the patch is the result.                              *)
(*   - Time is not modelled: a heartbeat may come at any point, and fair   *)
(*     scheduling makes it come.                                           *)
(***************************************************************************)
EXTENDS Naturals, FiniteSets

CONSTANTS
    Slots,    \* the runs a peer can hold at once, an upper bound on max_runs
    MaxRuns,  \* agents.dispatch.max_runs
    CallerIDs,\* caller_run_id values that dedupe
    NoID,     \* the empty caller_run_id: counted, never deduped
    MaxTries  \* dispatches of one caller_run_id the model follows

ASSUME MaxRuns \in 1..Cardinality(Slots) /\ NoID \notin CallerIDs /\ MaxTries \in Nat \ {0}

AllIDs == CallerIDs \cup {NoID}

VARIABLES
    admitted,  \* the caller is a live admin in the peer's log
    shared,    \* Shares.Allows(network, repo, AccessRun)
    st,        \* st[r]: idle, accepted, fetched, done or stopped
    cid,       \* cid[r]: the caller_run_id the run came with
    tries,     \* tries[c]: how many runs c has opened
    patches,   \* patches[c]: how many patches went out for c
    badAccept, \* runs taken while the caller was not admitted or the repo not shared
    unshared,  \* runs whose repository was fetched while it was not shared
    leaked     \* runs whose patch went out while the caller was not admitted

vars == <<admitted, shared, st, cid, tries, patches, badAccept, unshared, leaked>>

Live(r) == st[r] \in {"accepted", "fetched"}
LiveSlots == {r \in Slots : Live(r)}

Init ==
    /\ admitted = TRUE /\ shared = TRUE
    /\ st = [r \in Slots |-> "idle"] /\ cid = [r \in Slots |-> NoID]
    /\ tries = [c \in AllIDs |-> 0] /\ patches = [c \in AllIDs |-> 0]
    /\ badAccept = {} /\ unshared = {} /\ leaked = {}

-----------------------------------------------------------------------------
(* The environment *)

\* The CA revokes the caller (or demotes it), and the peer's copy of the log applies it.
Revoke ==
    /\ admitted
    /\ admitted' = FALSE
    /\ UNCHANGED <<shared, st, cid, tries, patches, badAccept, unshared, leaked>>

\* A settings reload swaps the share lists whole: the repository is shared or not after it.
Reload ==
    /\ \E s \in BOOLEAN : s # shared /\ shared' = s
    /\ UNCHANGED <<admitted, st, cid, tries, patches, badAccept, unshared, leaked>>

-----------------------------------------------------------------------------
(* Server.Dispatch *)

\* Authorize, the share check and hold, then the row and the accepted message.
Accept(r, c) ==
    /\ st[r] = "idle"
    /\ admitted                                              \* Authorize
    /\ shared                                                \* Shares.Allows(..., AccessRun)
    /\ Cardinality(LiveSlots) < MaxRuns                      \* hold: RESOURCE_EXHAUSTED
    /\ c = NoID \/ \A q \in LiveSlots : cid[q] # c           \* hold: ALREADY_EXISTS
    /\ tries[c] < MaxTries
    /\ st' = [st EXCEPT ![r] = "accepted"]
    /\ cid' = [cid EXCEPT ![r] = c]
    /\ tries' = [tries EXCEPT ![c] = @ + 1]
    /\ badAccept' = IF admitted /\ shared THEN badAccept ELSE badAccept \cup {r}
    /\ UNCHANGED <<admitted, shared, patches, unshared, leaked>>

\* fetchTree: the repository reaches the sandbox, once Shares.Allows is asked again.
Fetch(r) ==
    /\ st[r] = "accepted"
    /\ shared                                               \* the fetch asks the share list again
    /\ st' = [st EXCEPT ![r] = "fetched"]
    /\ UNCHANGED <<admitted, shared, cid, tries, patches, badAccept, unshared, leaked>>

\* The fetch finds the share gone (a reload since Accept): the run fails with PERMISSION_DENIED.
FetchRefused(r) ==
    /\ st[r] = "accepted"
    /\ ~shared
    /\ st' = [st EXCEPT ![r] = "stopped"]
    /\ UNCHANGED <<admitted, shared, cid, tries, patches, badAccept, unshared, leaked>>

\* The heartbeat: Recheck stops a run whose caller is no longer admitted.
Beat(r) ==
    /\ Live(r)
    /\ ~admitted
    /\ st' = [st EXCEPT ![r] = "stopped"]
    /\ UNCHANGED <<admitted, shared, cid, tries, patches, badAccept, unshared, leaked>>

\* The agent ends and the patch goes out on the stream, once Recheck says the caller is admitted.
Patch(r) ==
    /\ st[r] = "fetched"
    /\ admitted
    /\ st' = [st EXCEPT ![r] = "done"]
    /\ patches' = [patches EXCEPT ![cid[r]] = @ + 1]
    /\ leaked' = IF admitted THEN leaked ELSE leaked \cup {r}
    /\ UNCHANGED <<admitted, shared, cid, tries, badAccept, unshared>>

\* A text or tool-call event goes out on the stream, once Recheck says the caller is admitted
\* (issue 421): the send of every event asks it, not only the patch.
Emit(r) ==
    /\ st[r] = "fetched"
    /\ admitted
    /\ leaked' = IF admitted THEN leaked ELSE leaked \cup {r}
    /\ UNCHANGED <<admitted, shared, st, cid, tries, patches, badAccept, unshared>>

\* The run's sandbox is destroyed and its slot and caller_run_id are free again (release).
Release(r) ==
    /\ st[r] \in {"done", "stopped"}
    /\ st' = [st EXCEPT ![r] = "idle"]
    /\ cid' = [cid EXCEPT ![r] = NoID]
    /\ UNCHANGED <<admitted, shared, tries, patches, badAccept, unshared, leaked>>

Next ==
    \/ Revoke \/ Reload
    \/ \E r \in Slots : \/ \E c \in AllIDs : Accept(r, c)
                        \/ Fetch(r) \/ FetchRefused(r) \/ Beat(r) \/ Emit(r) \/ Patch(r) \/ Release(r)

Spec == Init /\ [][Next]_vars
        /\ \A r \in Slots : WF_vars(Beat(r)) /\ WF_vars(Release(r))

-----------------------------------------------------------------------------
(* What the code keeps *)

TypeOK ==
    /\ admitted \in BOOLEAN /\ shared \in BOOLEAN
    /\ st \in [Slots -> {"idle", "accepted", "fetched", "done", "stopped"}]
    /\ cid \in [Slots -> AllIDs]
    /\ tries \in [AllIDs -> Nat] /\ patches \in [AllIDs -> Nat]
    /\ badAccept \subseteq Slots /\ unshared \subseteq Slots /\ leaked \subseteq Slots

\* hold: no more than max_runs dispatched runs at once.
AtMostMaxRuns == Cardinality(LiveSlots) <= MaxRuns

\* hold: a caller_run_id of one caller is live in one run only.
OneLiveRunPerCallerRun ==
    \A q, r \in LiveSlots : (q # r /\ cid[q] # NoID) => cid[q] # cid[r]

\* Dispatch: a run is taken only for an admitted caller and a repository shared for run.
AcceptNeedsAdmissionAndShare == badAccept = {}

\* A revoked caller's run ends: the heartbeat stops it, or it finishes.
RevokedRunEnds == \A r \in Slots : [](~admitted /\ Live(r) => <>~Live(r))

-----------------------------------------------------------------------------
(* Windows: what the code does not promise. Each has a cfg that expects it violated. *)
(* FetchOnlyShared and NoResultAfterRevoke were windows until the fetch and the patch   *)
(* asked again; they are invariants in Dispatch.cfg now.                                *)

\* The share list is asked in Dispatch and again at the fetch: a reload that removes the
\* share between the two stops the fetch (issue 390).
FetchOnlyShared == unshared = {}

\* A caller revoked mid-run gets no result and no event: Recheck runs before the patch and
\* before every text or tool-call event goes out, not only on the heartbeat (issues 391, 421).
NoResultAfterRevoke == leaked = {}

\* A caller_run_id is answered once. The id dedupes only while the run is live: after the
\* release the same id is a new request.
PatchOncePerRequest == \A c \in CallerIDs : patches[c] <= 1
=============================================================================
