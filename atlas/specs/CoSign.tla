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
    Win         \* the act-after window: ActWindowW in code, in log time units

ASSUME Req \in People /\ Holders0 \subseteq People /\ Holders1 \subseteq People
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
    served      \* persons that were holders in force when the open action's payload was made

vars == <<t, holders, k, state, exp, signed, appr, live, revoked, served>>

Persons(a) == {a[i].p : i \in 1..Len(a)}

Init ==
    /\ t = 1
    /\ holders = Holders0 /\ k = K0
    /\ state = "none" /\ exp = 0
    /\ signed = {} /\ appr = <<>> /\ served = {}
    /\ live = People /\ revoked = {}

\* Time moves on; no entry goes back.
Tick == /\ t < MaxT /\ t' = t + 1 /\ UNCHANGED <<holders, k, state, exp, signed, appr, live, revoked, served>>

\* openAction: a live requester, an expiry after t and within MaxAge, a set in force.
Open ==
    /\ state = "none" /\ Req \in live
    /\ \E e \in (t + 1)..(t + MaxAge) :
          /\ exp' = e /\ state' = "open"
    /\ served' = holders
    /\ UNCHANGED <<t, holders, k, signed, appr, live, revoked>>

\* A holder's signer signs the payload it was shown: a valid signature exists from then on.
Sign(p) ==
    /\ state = "open" /\ p \in holders
    /\ signed' = signed \cup {p}
    /\ UNCHANGED <<t, holders, k, state, exp, appr, live, revoked, served>>

\* approveAction: every rule, in the code's order; the signature is the holder's own.
Approve(p) ==
    /\ state = "open" /\ t < exp
    /\ p \in holders /\ p \in live /\ p # Req /\ p \notin Persons(appr)
    /\ p \in signed
    /\ appr' = Append(appr, [p |-> p, at |-> t])
    /\ UNCHANGED <<t, holders, k, state, exp, signed, live, revoked, served>>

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
    /\ UNCHANGED <<t, holders, k>>

\* cancelAction: an admin drops the open action, before or after k; it is final (the id is
\* the hash of the opening entry, so the next action is another one).
Cancel ==
    /\ state = "open"
    /\ state' = "none" /\ exp' = 0 /\ signed' = {} /\ appr' = <<>> /\ served' = {}
    /\ UNCHANGED <<t, holders, k, live, revoked>>

\* setHolders: the new set is written by the CA, and every open action is voided.
Reset ==
    /\ \E h \in {Holders0, Holders1} : holders' = h /\ k' = IF h = Holders0 THEN K0 ELSE K1
    /\ holders' # holders
    /\ \A p \in holders' : p \in live
    /\ state' = "none" /\ exp' = 0 /\ signed' = {} /\ appr' = <<>> /\ served' = {}
    /\ UNCHANGED <<t, live, revoked>>

Next == Tick \/ Open \/ Cancel \/ Reset \/ (\E p \in People : Sign(p) \/ Approve(p) \/ Revoke(p))

Spec == Init /\ [][Next]_vars

-----------------------------------------------------------------------------
TypeOK ==
    /\ t \in 1..MaxT /\ holders \subseteq People /\ state \in {"none", "open"}
    /\ appr \in Seq([p : People, at : 1..MaxT])
    /\ live \subseteq People /\ signed \subseteq People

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

\* Order-free: the count is the number of distinct approvers whatever the order they landed.
CountIsOrderFree == Len(appr) = Cardinality(Persons(appr))
=============================================================================
