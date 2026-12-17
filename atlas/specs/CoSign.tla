------------------------------- MODULE CoSign -------------------------------
(***************************************************************************)
(* Co-signed approvals on the v2 membership log (RFC 0050, phase 2 step 2, *)
(* src/p2p/cosign.go). One action request and the holders' approvals of    *)
(* it, as state.apply decides them on every replica:                       *)
(*   - KindHolders (setHolders): the set, and k, are replaced; every open  *)
(*     action is voided, because each was signed for the old set.          *)
(*   - KindAction (openAction): a requester who is a live person opens one *)
(*     action with an expiry within MaxAge of its time.                    *)
(*   - KindApprove (approveAction): the action is open at the entry's time *)
(*     (log time, no wall clock), the key is a holder in force and live at *)
(*     that time, its person is not the requester and has not approved,    *)
(*     and the signature is the holder's own over the action's payload.    *)
(*     A refused entry changes nothing.                                    *)
(*   - Revoke ends a person's credential; an approval already stored by    *)
(*     the log is a fact of the log and stays, and no later one counts.    *)
(*     G3 (atlas/rfc/0014): a revoke of a counted approver that lands      *)
(*     within Win of the approval that made the count reach k voids the    *)
(*     action (state back to none), as a cancel (KindQuorumCancel) and a   *)
(*     new set do. Approval order is free: only the count matters.        *)
(*     The used entry and its executor wait are step 3 and not modelled.   *)
(*                                                                         *)
(* RFC 0059 (reader 10, src/p2p/sso.go) adds the suspension, behind Sso:  *)
(*   - Suspend (state.suspend): an admin's ungated KindSuspend takes the  *)
(*     person out of live, as a revoke does, but refuses one that would    *)
(*     leave fewer than k live holders (ErrHolderFloor; FloorCheck).       *)
(*   - Lift (state.lift): another live holder brings the person back.     *)
(*   - RemoveUngated: a removal of a person who is no admin and no holder  *)
(*     needs nothing; one of an admin or a holder is class D and is not    *)
(*     ungated (ClassDCheck; state.classDRevoke, removalOf).               *)
(*   - RemoveApproved: a suspended person is removed only by a complete    *)
(*     action (k approvals), which it spends; there is no removal by time. *)
(*                                                                         *)
(* Abstractions: a person has one holder key, so a key is its person (the  *)
(* set refuses two keys of one person). A signature is valid exactly when  *)
(* its person signed: Sign puts a person in signed; an approval entry for  *)
(* a person who did not sign is a forged one. One action at a time (the    *)
(* caps are a count the code tests). Nothing is blocked by an approval:    *)
(* there is no gate in this step, so there is nothing to model after the   *)
(* count.                                                                  *)
(***************************************************************************)
EXTENDS Naturals, Sequences, FiniteSets

CONSTANTS
    People,     \* every person with a credential, holders or not
    Req,        \* the requester, one of People
    Holders0,   \* the holder set first written
    Holders1,   \* the set a later entry writes
    K0, K1,     \* their thresholds
    MaxT,       \* log times are 1..MaxT
    MaxAge,     \* an action expires at most MaxAge after it opens
    Win,        \* the act-after window: ActWindowW in code, in log time units
    Sso,        \* TRUE: the suspension actions of RFC 0059 exist (reader 10)
    Admins,     \* the persons that hold network.admin, a subset of People
    FloorCheck, \* a suspension that would leave fewer than k live holders is refused (the code)
    ClassDCheck \* the removal of an admin or a holder is not ungated (the code)

ASSUME Req \in People /\ Holders0 \subseteq People /\ Holders1 \subseteq People
ASSUME Admins \subseteq People /\ Sso \in BOOLEAN /\ FloorCheck \in BOOLEAN /\ ClassDCheck \in BOOLEAN
ASSUME K0 \in Nat /\ K1 \in Nat /\ MaxT \in Nat \ {0} /\ MaxAge \in Nat \ {0} /\ Win \in Nat \ {0}
ASSUME 2 * K0 > Cardinality(Holders0) /\ K0 < Cardinality(Holders0)
ASSUME 2 * K1 > Cardinality(Holders1) /\ K1 < Cardinality(Holders1)

VARIABLES
    t,          \* the last entry's time
    holders, k, \* the set and the threshold in force
    state,      \* "none" before an action, "open" while one is
    exp,        \* the open action's expiry
    signed,     \* persons whose key signed the open action's payload
    appr,       \* the approvals stored: a sequence of [p, at]
    live,       \* persons whose credential is live
    revoked,    \* the revokes, a set of [p, at]
    served,     \* persons that were holders in force when the open action's payload was made
    susp,       \* persons suspended: out of live, and back by a lift
    gone,       \* persons removed by an entry of RFC 0059
    floorBroken,  \* a suspension left fewer than k live holders
    ungatedAdmin  \* an admin or a holder was removed with no approval

sso == <<susp, gone, floorBroken, ungatedAdmin>>
vars == <<t, holders, k, state, exp, signed, appr, live, revoked, served, susp, gone, floorBroken, ungatedAdmin>>

Persons(a) == {a[i].p : i \in 1..Len(a)}

Init ==
    /\ t = 1
    /\ holders = Holders0 /\ k = K0
    /\ state = "none" /\ exp = 0
    /\ signed = {} /\ appr = <<>> /\ served = {}
    /\ live = People /\ revoked = {}
    /\ susp = {} /\ gone = {} /\ floorBroken = FALSE /\ ungatedAdmin = FALSE

\* Time moves on; no entry goes back.
Tick == /\ t < MaxT /\ t' = t + 1 /\ UNCHANGED <<holders, k, state, exp, signed, appr, live, revoked, served>> /\ UNCHANGED sso

\* openAction: a live requester, an expiry after t and within MaxAge, a set in force.
Open ==
    /\ state = "none" /\ Req \in live
    /\ \E e \in (t + 1)..(t + MaxAge) :
          /\ exp' = e /\ state' = "open"
    /\ served' = holders
    /\ UNCHANGED <<t, holders, k, signed, appr, live, revoked>> /\ UNCHANGED sso

\* A holder's signer signs the payload it was shown: a valid signature exists from then on.
Sign(p) ==
    /\ state = "open" /\ p \in holders
    /\ signed' = signed \cup {p}
    /\ UNCHANGED <<t, holders, k, state, exp, appr, live, revoked, served>> /\ UNCHANGED sso

\* approveAction: every rule, in the code's order; the signature is the holder's own.
Approve(p) ==
    /\ state = "open" /\ t < exp
    /\ p \in holders /\ p \in live /\ p # Req /\ p \notin Persons(appr)
    /\ p \in signed
    /\ appr' = Append(appr, [p |-> p, at |-> t])
    /\ UNCHANGED <<t, holders, k, state, exp, signed, live, revoked, served>> /\ UNCHANGED sso

\* The same entry for a person the rules refuse leaves the state alone: a forged one, a
\* non-holder's, the requester's, a duplicate's and an expired action's are all the one
\* stuttering step, so they are not a separate action here. The invariants below say why.

\* Revoke: a credential ends.
\* Within Win of the approval that reached k, a revoke of a counted approver voids the action.
Voids(p) ==
    /\ state = "open" /\ Len(appr) >= k /\ p \in Persons(appr)
    /\ t < appr[k].at + Win
Revoke(p) ==
    /\ p \in live
    /\ live' = live \ {p} /\ revoked' = revoked \cup {[p |-> p, at |-> t]}
    /\ IF Voids(p)
          THEN /\ state' = "none" /\ exp' = 0 /\ signed' = {} /\ appr' = <<>> /\ served' = {}
          ELSE UNCHANGED <<state, exp, signed, appr, served>>
    /\ UNCHANGED <<t, holders, k>> /\ UNCHANGED sso

\* cancelAction: an admin drops the open action, before or after k; it is final (the id is
\* the hash of the opening entry, so the next action is another one).
Cancel ==
    /\ state = "open"
    /\ state' = "none" /\ exp' = 0 /\ signed' = {} /\ appr' = <<>> /\ served' = {}
    /\ UNCHANGED <<t, holders, k, live, revoked>> /\ UNCHANGED sso

\* setHolders: the new set is written by the CA, and every open action is voided.
Reset ==
    /\ \E h \in {Holders0, Holders1} : holders' = h /\ k' = IF h = Holders0 THEN K0 ELSE K1
    /\ holders' # holders
    /\ \A p \in holders' : p \in live
    /\ state' = "none" /\ exp' = 0 /\ signed' = {} /\ appr' = <<>> /\ served' = {}
    /\ UNCHANGED <<t, live, revoked>> /\ UNCHANGED sso

\* The action is spent or voided: no approval of it counts again.
Spent == state' = "none" /\ exp' = 0 /\ signed' = {} /\ appr' = <<>> /\ served' = {}

\* state.suspend: an admin suspends a live person. The holder floor (ErrHolderFloor) is
\* checked before anything changes; a suspended approver voids a complete action (G3), as a
\* revoke does, and counts for nothing afterwards because it is not live.
LiveHoldersWithout(p) == Cardinality((holders \cap live) \ {p})
Suspend(p) ==
    /\ Sso /\ p \in live /\ p \notin susp
    /\ FloorCheck => (p \in holders => LiveHoldersWithout(p) >= k)
    /\ live' = live \ {p} /\ susp' = susp \cup {p}
    /\ floorBroken' = (floorBroken \/ (p \in holders /\ LiveHoldersWithout(p) < k))
    /\ IF Voids(p) THEN Spent ELSE UNCHANGED <<state, exp, signed, appr, served>>
    /\ UNCHANGED <<t, holders, k, revoked, gone, ungatedAdmin>>

\* state.lift: any other live holder, no admin needed.
Lift(p) ==
    /\ Sso /\ p \in susp
    /\ \E by \in holders \cap live : by # p
    /\ live' = live \cup {p} /\ susp' = susp \ {p}
    /\ UNCHANGED <<t, holders, k, state, exp, signed, appr, revoked, served, gone, floorBroken, ungatedAdmin>>

\* The guard of an ungated removal (KindRevokePerson at reader 10): anyone who is no admin and
\* no holder. An admin or a holder is class D.
CanRemove(p) == p \in live /\ (~ClassDCheck \/ p \notin (Admins \cup holders))
RemoveUngated(p) ==
    /\ Sso /\ CanRemove(p)
    /\ live' = live \ {p} /\ gone' = gone \cup {p}
    /\ ungatedAdmin' = (ungatedAdmin \/ p \in (Admins \cup holders))
    /\ UNCHANGED <<t, holders, k, state, exp, signed, appr, revoked, served, susp, floorBroken>>

\* A suspended person is removed by k approvals of this removal, which are spent.
RemoveApproved(p) ==
    /\ Sso /\ p \in susp /\ state = "open" /\ Len(appr) >= k /\ t >= appr[k].at + Win
    /\ susp' = susp \ {p} /\ gone' = gone \cup {p}
    /\ Spent
    /\ UNCHANGED <<t, holders, k, live, revoked, floorBroken, ungatedAdmin>>

Next == Tick \/ Open \/ Cancel \/ Reset \/ (\E p \in People : Sign(p) \/ Approve(p) \/ Revoke(p) \/ Suspend(p) \/ Lift(p) \/ RemoveUngated(p) \/ RemoveApproved(p))

Spec == Init /\ [][Next]_vars

-----------------------------------------------------------------------------
TypeOK ==
    /\ t \in 1..MaxT /\ holders \subseteq People /\ state \in {"none", "open"}
    /\ appr \in Seq([p : People, at : 1..MaxT])
    /\ live \subseteq People /\ signed \subseteq People
    /\ susp \subseteq People /\ gone \subseteq People /\ floorBroken \in BOOLEAN /\ ungatedAdmin \in BOOLEAN

\* Every approval stored is by a holder of the set the action was made for.
ApproversAreHolders == \A i \in 1..Len(appr) : appr[i].p \in served /\ appr[i].p \in holders

\* The requester never counts.
RequesterNeverApproves == Req \notin Persons(appr)

\* A person counts once: no person twice in the list.
DistinctPersons == \A i, j \in 1..Len(appr) : i # j => appr[i].p # appr[j].p

\* Every approval is the holder's own signature: a forged entry is never stored.
OnlySignedCount == \A i \in 1..Len(appr) : appr[i].p \in signed

\* Every approval was made before the expiry, on log time.
BeforeExpiry == state = "open" => \A i \in 1..Len(appr) : appr[i].at < exp

\* A new set voids what the old one signed.
SetVoidsActions == state = "none" => appr = <<>>

\* An approval is made by a credential that was live when it was stored: none is stored at
\* or after its person's revoke.
LiveWhenApproved == \A i \in 1..Len(appr) : \A r \in revoked : appr[i].p = r.p => appr[i].at <= r.at

\* G3: no action is open and complete with a counted approver revoked strictly after the
\* approval that reached k and inside the window (it was voided at that revoke). A revoke
\* before k, even in the same second, left the stored approval standing (LiveWhenApproved);
\* the used entry of step 3 re-checks the approvers' liveness.
VoidedWithinWindow ==
    (state = "open" /\ Len(appr) >= k) =>
        \A i \in 1..Len(appr) : \A r \in revoked :
            appr[i].p = r.p => ~(r.at > appr[k].at /\ r.at < appr[k].at + Win)

\* A suspension never leaves fewer than k live, non-suspended holders (ErrHolderFloor).
SuspendKeepsFloor == ~floorBroken

\* An admin or a holder is never removed without approvals: only RemoveApproved takes one
\* from susp, and the ungated path refuses them (class D by target).
AdminRemovalGated == ~ungatedAdmin

\* A person who is no admin and no holder can be removed in every state in which they are
\* live: the guard of RemoveUngated does not read the action, the approvals or the time.
OrdinaryMemberUngated == \A p \in People \ (Admins \cup holders) : p \in live => CanRemove(p)

\* A suspended person is not live, so counts for no approval and no access. No removal by
\* waiting: Tick leaves susp and gone alone, and only Lift or RemoveApproved takes a person
\* out of susp.
SuspendedNotLive == susp \cap live = {}

\* Order-free: the count is the number of distinct approvers whatever the order they landed.
CountIsOrderFree == Len(appr) = Cardinality(Persons(appr))
=============================================================================
