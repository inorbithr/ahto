------------------------------- MODULE LogV2 --------------------------------
(***************************************************************************)
(* The v2 membership log's admin timeline and its recovery rule (RFC 0036, *)
(* chunk 5; RFC 0014). Modelled on src/p2p:                                *)
(*   - state.adminAt (snapshot.go:527) and setAdmin (snapshot.go:538): a   *)
(*     key's admin status is the parity of the flips recorded before an   *)
(*     entry index, and a flip at index i takes effect from entry i+1.     *)
(*   - state.apply (snapshot.go:633, :637, :646): the time may not go back, and  *)
(*     the signer must be an admin at the entry's index. Delegate and      *)
(*     Undelegate (snapshot.go:695-708) are the CA's alone and never name  *)
(*     the CA's own key.                                                   *)
(*   - LogV2.append (snapshot.go:1297): an entry at a held index that      *)
(*     differs is ErrFork, ErrBadEntry or ErrDiverged (not modelled: ErrGap,  *)
(*     an entry past the next index; one at the next index must chain).    *)
(*     Where it chains on our entry before it, ErrFork when its signer was *)
(*     an admin at that index in this log, else ErrBadEntry. Where it      *)
(*     chains on another entry it is ErrDiverged, not judged (classify in  *)
(*     members.go, shared with the v1 log).                                *)
(*   - CheckGuardians is all the log asks of a guardian set (openQuorum,   *)
(*     in apply and replay, the same on every version). RecoverableSet,    *)
(*     the rule RecoveryReady holds, is asked where one node chooses: the  *)
(*     proposer (identity.SetGuardians) and the guardian signing           *)
(*     (Quorum.Signable). A set from before the rule may sit in the log;   *)
(*     the log warns on load. A new set clears the rehearsal.              *)
(*   - Genesis (snapshot.go) names the first CA. A guardian-quorum rekey   *)
(*     entry (KindRekey, quorum.go: startRekey, stepRekey) replaces it:    *)
(*     the old CA and every delegate are admins no more from the entry on, *)
(*     and the new key is the CA. A key the log has had as CA is never     *)
(*     named again. GuardianQuorum.tla models the request and its cancel.  *)
(*                                                                         *)
(* GuardianQuorum.tla models the quorum protocol (open, sign, cancel,      *)
(* epochs, locks); this spec does not repeat it. It models what that spec  *)
(* leaves out: adminAt, the fork class at an index, and the recovery rule. *)
(*                                                                         *)
(* Abstractions:                                                           *)
(*   - Entry times are 1..MaxT with no wall clock: reader 8's upper bound   *)
(*     (LogV2.append refuses a time past the reader's clock + WallSkew,    *)
(*     RFC 0050 Phase 2 step 1) is an admission rule, not a state rule, so *)
(*     TimeMonotonic is all apply holds. A time-ahead writer is a cfg of   *)
(*     step 2's HolderCeremony spec, which needs a clock variable.         *)
(*   - Index is the position in the sequence, from 1 (the genesis). The    *)
(*     flip rule is the same shifted by one.                               *)
(*   - Signatures are valid by construction; an entry offered to a node is *)
(*     one another node holds, so it was valid in that node's log.         *)
(*   - The chain check (prev equals the head) is the prefix check: the     *)
(*     entry's branch up to it equals this log.                            *)
(*   - Kinds: delegate, undelegate, and other (any kind an admin signs     *)
(*     with no effect on the admin set). Admissions, revokes and the       *)
(*     last-admin rule (ErrLastAdmin) are left out.                        *)
(*   - A guardian set is (n, k); the entry that installs it is the quorum  *)
(*     GuardianQuorum models. Rehearsal is a flag cleared by a new set.    *)
(***************************************************************************)
EXTENDS Naturals, Sequences, FiniteSets, Common

CONSTANTS
    Nodes,      \* nodes, each with its own copy of the log
    Delegates,  \* keys the CA may delegate to
    CA,         \* the first CA key, named by the genesis
    Spares,     \* keys a rekey may name as the new CA
    Fence,      \* TRUE: a rekey takes the old CA and every delegate off (the code)
    MaxLen,     \* the longest log, genesis included
    MaxT,       \* entry times are 1..MaxT
    MaxN        \* the most guardians in a set

ASSUME CA \notin Delegates /\ Spares \cap (Delegates \cup {CA}) = {} /\ Fence \in BOOLEAN /\ MaxLen \in Nat \ {0} /\ MaxT \in Nat \ {0} /\ MaxN \in Nat \ {0}

Keys == Delegates \cup {CA} \cup Spares

\* The signer a rekey entry carries: the guardians, not an admin key.
GuardianSigner == "guardians"

Entries ==
    {[act |-> a, subj |-> s, by |-> b, t |-> t] :
        a \in {"delegate", "undelegate"}, s \in Delegates, b \in Keys, t \in 1..MaxT}
    \cup {[act |-> "other", subj |-> CA, by |-> b, t |-> t] : b \in Keys, t \in 1..MaxT}
    \cup {[act |-> "rekey", subj |-> s, by |-> GuardianSigner, t |-> t] : s \in Spares, t \in 1..MaxT}

Genesis == [act |-> "genesis", subj |-> CA, by |-> CA, t |-> 1]

VARIABLES
    log,        \* log[n]: the entries of node n
    fl,         \* fl[n][k]: the indexes at which key k's admin status flipped (state.admins)
    gn, gk,     \* the guardian set in the log: n guardians, threshold k
    rehearsed,  \* a rehearsal passed under the current set
    rehSet,     \* the set the last rehearsal passed under
    leaked,\* the CA key has leaked
    ca,         \* ca[n]: the CA key in node n's log
    cah,        \* cah[n]: every key node n's log has had as CA
    quorum,     \* the guardian quorum has signed a rekey to this key, or "none"
    quiet,      \* a fork was classified as a bad entry
    weak,       \* honest guardians completed a change to a set RecoverableSet refuses
    misclass    \* a differing entry was classified against its signer's status at its index

vars == <<log, fl, gn, gk, rehearsed, rehSet, leaked, ca, cah, quorum, quiet, weak, misclass>>

-----------------------------------------------------------------------------
(* state.adminAt, setAdmin, apply *)

\* adminAt: an odd count of flips before index i.
AdminAt(f, k, i) == Cardinality({j \in 1..Len(f[k]) : f[k][j] < i}) % 2 = 1

\* setAdmin: a flip is recorded only when the status changes.
SetAdmin(f, k, i, on) ==
    IF (Len(f[k]) % 2 = 1) # on THEN [f EXCEPT ![k] = Append(@, i)] ELSE f

LastT(l) == l[Len(l)].t

\* The CA at index i of l: the key the last rekey before i named, else the genesis CA.
CAAt(l, i) ==
    LET js == {j \in 1..(i - 1) : l[j].act = "rekey"} IN
    IF js = {} THEN CA ELSE l[CHOOSE j \in js : \A m \in js : m <= j].subj

\* Key k was delegated at index i of l: DelegatedAt, where a rekey also ends every delegation.
DelegatedV2(l, k, i) ==
    \E j \in 1..(i - 1) :
        /\ l[j].act = "delegate" /\ l[j].subj = k
        /\ \A m \in (j + 1)..(i - 1) :
              ~((l[m].act = "undelegate" /\ l[m].subj = k) \/ l[m].act = "rekey")

\* Key k signs as an admin at index i of l, by the entries alone.
AdminByLog(l, k, i) == k = CAAt(l, i) \/ DelegatedV2(l, k, i)

\* A rekey is the guardians', not an admin's: it needs the quorum on that key, and a key the
\* log never had as CA (stepRekey, startRekey). It may take the slot past MaxLen: the bound
\* is the model's, and a leaked CA must always find room for its replacement.
RekeyOk(n, s) ==
    /\ quorum = s /\ s \in Spares /\ s \notin cah[n]
    /\ Len(log[n]) <= MaxLen

\* The checks apply makes of an entry e at index i of node n's log, after the genesis.
Ok(n, e, i) ==
    /\ e.t >= LastT(log[n])
    /\ IF e.act = "rekey"
          THEN RekeyOk(n, e.subj)
          ELSE /\ AdminAt(fl[n], e.by, i)
               /\ e.act \in {"delegate", "undelegate"} => e.by = ca[n]

\* Every key off at index i: the fence of stepRekey.
AllOff(f, i) == [k \in Keys |-> IF Len(f[k]) % 2 = 1 THEN Append(f[k], i) ELSE f[k]]

\* The flips e leaves.
Effect(f, e, i) ==
    IF e.act = "rekey" THEN SetAdmin(IF Fence THEN AllOff(f, i) ELSE f, e.subj, i, TRUE)
    ELSE IF e.act = "delegate" THEN SetAdmin(f, e.subj, i, TRUE)
    ELSE IF e.act = "undelegate" THEN SetAdmin(f, e.subj, i, FALSE)
    ELSE f

Genesis0 == [k \in Keys |-> IF k = CA THEN <<1>> ELSE <<>>]

Init ==
    /\ log = [n \in Nodes |-> <<Genesis>>]
    /\ fl = [n \in Nodes |-> Genesis0]
    \* the set may already be one the rule refuses: a log from before it, or the genesis
    /\ gn \in 1..MaxN /\ gk \in 1..MaxN /\ 2 * gk > gn /\ gk <= gn
    /\ rehearsed = FALSE /\ rehSet = <<0, 0>>
    /\ ca = [n \in Nodes |-> CA] /\ cah = [n \in Nodes |-> {CA}] /\ quorum = "none"
    /\ leaked = FALSE /\ quiet = FALSE /\ weak = FALSE /\ misclass = FALSE

-----------------------------------------------------------------------------
(* Actions *)

\* An admin signs e into node n's log (the admin tools call Log.Add, which runs apply).
Sign(n, e) ==
    LET i == Len(log[n]) + 1 IN
    /\ i <= MaxLen /\ e.act # "rekey"
    /\ Ok(n, e, i)
    /\ log' = [log EXCEPT ![n] = Append(@, e)]
    /\ fl' = [fl EXCEPT ![n] = Effect(@, e, i)]
    /\ UNCHANGED <<gn, gk, rehearsed, rehSet, leaked, ca, cah, quorum, quiet, weak, misclass>>

\* The guardians sign a rekey to key s (GuardianQuorum.tla: open, sign to the threshold).
Quorum(s) ==
    /\ quorum = "none" /\ s \in Spares
    /\ quorum' = s
    /\ UNCHANGED <<log, fl, gn, gk, rehearsed, rehSet, leaked, ca, cah, quiet, weak, misclass>>

\* The rekey entry lands in node n's log (stepRekey): with the fence, the old CA and every
\* delegate are off from this index on; the new key is the CA.
Rekey(n, newCA) ==
    LET i == Len(log[n]) + 1
        e == [act |-> "rekey", subj |-> newCA, by |-> GuardianSigner, t |-> LastT(log[n])]
    IN
    /\ RekeyOk(n, newCA)
    /\ log' = [log EXCEPT ![n] = Append(@, e)]
    /\ fl' = [fl EXCEPT ![n] = Effect(@, e, i)]
    /\ ca' = [ca EXCEPT ![n] = newCA]
    /\ cah' = [cah EXCEPT ![n] = @ \cup {newCA}]
    /\ UNCHANGED <<gn, gk, rehearsed, rehSet, leaked, quorum, quiet, weak, misclass>>

\* LogV2.append of the entry node a holds at index i, offered to node b.
Offer(a, b, i) ==
    LET e == log[a][i]
        h == Len(log[b])
    IN
    /\ a # b /\ i <= Len(log[a])
    /\ \/ \* below the head and the same: already held
          /\ i <= h /\ log[b][i] = e
          /\ UNCHANGED vars
       \/ \* below the head and different: where the entry chains on ours a fork when the signer
          \* was an admin there, else bad; where it chains elsewhere it is only diverged
          \* (ErrDiverged), and the caller's walk back finds the entry where the branches part
          /\ i <= h /\ log[b][i] # e
          \* same: the entry chains on the entry b holds before it (the code compares Prev)
          /\ LET same == IsPrefix(SubSeq(log[a], 1, i - 1), log[b])
                 \* the guardians are no admin: a rekey entry that differs is bad, never a fork
                 \* (the code classifies by admins only)
                 fork == e.by \in Keys /\ AdminAt(fl[b], e.by, i)
                 isAdminA == AdminByLog(log[a], e.by, i)
                 isAdminB == AdminByLog(log[b], e.by, i)
             IN
             /\ quiet' = (quiet \/ (same /\ ~fork /\ isAdminA))
             /\ misclass' = (misclass \/ (same /\ fork # isAdminB))
          /\ UNCHANGED <<log, fl, gn, gk, rehearsed, rehSet, leaked, ca, cah, quorum, weak>>
       \/ \* the next index: it must chain on the head and pass apply
          /\ i = h + 1 /\ (i <= MaxLen \/ e.act = "rekey")
          /\ IsPrefix(SubSeq(log[a], 1, i - 1), log[b])
          /\ Ok(b, e, i)
          /\ log' = [log EXCEPT ![b] = Append(@, e)]
          /\ fl' = [fl EXCEPT ![b] = Effect(@, e, i)]
          /\ ca' = [ca EXCEPT ![b] = IF e.act = "rekey" THEN e.subj ELSE @]
          /\ cah' = [cah EXCEPT ![b] = IF e.act = "rekey" THEN @ \cup {e.subj} ELSE @]
          /\ UNCHANGED <<gn, gk, rehearsed, rehSet, leaked, quorum, quiet, weak, misclass>>

\* A guardian set enters the log when old guardians sign a request for it. The log takes any
\* CheckGuardians set (0 < k <= n, k above half of n), a weak one included, so an old log
\* replays alike on every version; a request for a weak set may be opened but not completed
\* here. Honest guardians refuse to sign a set RecoverableSet refuses (k < n, 2k - n > 1, the
\* rule RecoveryReady holds): the Recoverable conjunct below. Without it, the weak flag trips.
Recoverable(n, k) == k < n /\ 2 * k - n > 1
SetGuardians(n, k) ==
    /\ n \in 1..MaxN /\ 2 * k > n /\ k <= n
    /\ Recoverable(n, k)
    /\ (n # gn \/ k # gk)
    /\ gn' = n /\ gk' = k
    /\ rehearsed' = FALSE
    /\ weak' = (weak \/ ~Recoverable(n, k))
    /\ UNCHANGED <<log, fl, rehSet, leaked, ca, cah, quorum, quiet, misclass>>

\* A rehearsal passes under the current set.
Rehearse ==
    /\ ~rehearsed
    /\ rehearsed' = TRUE /\ rehSet' = <<gn, gk>>
    /\ UNCHANGED <<log, fl, gn, gk, leaked, ca, cah, quorum, quiet, weak, misclass>>

\* The CA's key leaks.
Compromise ==
    /\ ~leaked
    /\ leaked' = TRUE
    /\ UNCHANGED <<log, fl, gn, gk, rehearsed, rehSet, ca, cah, quorum, quiet, weak, misclass>>

Next ==
    \/ \E n \in Nodes, e \in Entries : Sign(n, e)
    \/ \E a, b \in Nodes, i \in 1..MaxLen : Offer(a, b, i)
    \/ \E n \in 1..MaxN, k \in 1..MaxN : SetGuardians(n, k)
    \/ \E s \in Spares : Quorum(s)
    \/ \E n \in Nodes, s \in Spares : Rekey(n, s)
    \/ Rehearse \/ Compromise

Spec == Init /\ [][Next]_vars

-----------------------------------------------------------------------------
(* What the code keeps *)

TypeOK ==
    /\ \A n \in Nodes : log[n] \in Seq(Entries \cup {Genesis}) /\ Len(log[n]) <= MaxLen + 1
    /\ {rehearsed, leaked, quiet, weak, misclass} \subseteq BOOLEAN
    /\ gn \in 1..MaxN /\ gk \in 1..MaxN
    /\ quorum \in Spares \cup {"none"}

\* Every entry is signed by the CA, or by a key the CA delegated in the entries before it
\* and has not taken back. Stated on the entries, not on the flips, so the flip rule is
\* what is tested.
SignedByAdmin ==
    \A n \in Nodes : \A i \in 2..Len(log[n]) :
        LET e == log[n][i] IN
        e.act = "rekey" \/ AdminByLog(log[n], e.by, i)

\* Only the CA delegates or takes a delegation back, and never of its own key.
OnlyCADelegates ==
    \A n \in Nodes : \A i \in 2..Len(log[n]) :
        log[n][i].act \in {"delegate", "undelegate"} =>
            log[n][i].by = CAAt(log[n], i) /\ log[n][i].subj \notin cah[n]

\* The flip list reads the same as the entries: key k is an admin after the last entry
\* exactly when the CA is k, or the entries delegated it last.
AdminTimelineMatches ==
    \A n \in Nodes : \A k \in Keys :
        AdminAt(fl[n], k, Len(log[n]) + 1) = AdminByLog(log[n], k, Len(log[n]) + 1)

\* ca[n] and cah[n] read the same as the entries.
CAMatchesLog ==
    \A n \in Nodes :
        /\ ca[n] = CAAt(log[n], Len(log[n]) + 1)
        /\ cah[n] = {CA} \cup {log[n][j].subj : j \in {i \in 2..Len(log[n]) : log[n][i].act = "rekey"}}

\* A rekey entry is in a log only after the guardian quorum signed it, and the quorum names
\* one key: every rekey entry in a log names that key.
RekeyNeedsQuorum ==
    \A n \in Nodes : \A i \in 2..Len(log[n]) :
        log[n][i].act = "rekey" => quorum = log[n][i].subj

\* No two nodes replace the CA with different keys: the logs that take a rekey agree on it.
RekeyConverges ==
    \A n, m \in Nodes : \A i \in 2..Len(log[n]) : \A j \in 2..Len(log[m]) :
        (log[n][i].act = "rekey" /\ log[m][j].act = "rekey") => log[n][i].subj = log[m][j].subj

\* From a rekey entry on, neither the old CA nor a delegate it had signs: no entry after a
\* rekey is signed by the key the rekey replaced, or by a delegate not delegated since.
OldCAFenced ==
    \A n \in Nodes : \A j \in 2..Len(log[n]) : log[n][j].act = "rekey" =>
        \A i \in (j + 1)..Len(log[n]) :
            /\ log[n][i].by # CAAt(log[n], j)
            /\ log[n][i].by \in Delegates => DelegatedV2(log[n], log[n][i].by, i)

\* Entry times never go back.
TimeMonotonic ==
    \A n \in Nodes : \A i \in 2..Len(log[n]) : log[n][i].t >= log[n][i - 1].t

\* The genesis is first and only first, and it names the CA.
GenesisFirst ==
    \A n \in Nodes : log[n][1] = Genesis /\ \A i \in 2..Len(log[n]) : log[n][i].act # "genesis"

\* A differing entry is a fork exactly when its signer was an admin at its index in this
\* log, not when it is one now: a key demoted since still counts for the index it signed at.
\* An entry that chains elsewhere is not judged: it is diverged.
ClassifiedByIndex == ~misclass

\* A new guardian set clears the rehearsal, which proved the old set.
NewSetClearsRehearsal == rehearsed => rehSet = <<gn, gk>>

\* No weak set is completed by honest signers: every set a change installs survives one lost
\* and one leaked guardian (RecoveryReady: k < n, 2k - n > 1). The set the log starts
\* with may be weak; it stays so until a recoverable one replaces it.
NewSetRecoverable == ~weak

-----------------------------------------------------------------------------
(* Windows: what the code does not promise. Each has a cfg that expects it violated. *)

\* A fork signed by a key this log names is reported as a fork (ErrFork, snapshot.go:1325).
\* The receiver asks whether the signer was an admin at that index in its own log, where
\* the entry chains on ours; elsewhere it is diverged, so a stranger cannot make a node log
\* an incident. The v1 log has the same rule, and its sync walks back to the parting entry
\* (MembershipLog.forkclass, MembershipLog.nowalk).
ForkAlwaysIncident == ~quiet

\* A leaked CA is replaced once the guardians agree: while a quorum names a key and no log
\* holds the rekey yet, the rekey can land in a log with room, so a leak always has a way
\* out. This was a window until the rekey kind (RFC 0014, issue 441): no entry kind then
\* set the CA after the genesis.
CompromisedCAReplaced ==
    leaked =>
        \/ \E n \in Nodes : ca[n] # CA
        \/ quorum = "none"
        \/ \E n \in Nodes : RekeyOk(n, quorum)
=============================================================================
