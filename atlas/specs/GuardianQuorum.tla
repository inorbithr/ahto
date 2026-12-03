--------------------------- MODULE GuardianQuorum ---------------------------
(***************************************************************************)
(* The guardians of a network (RFC 0014): the quorum requests that change  *)
(* or rehearse the set, and the epoch certificates the set signs, as       *)
(* src/p2p does it today (RFC 0036). Modelled on:                          *)
(*                                                                         *)
(*   quorum.go    CheckGuardians; openQuorum, live, cancelQuorum,          *)
(*                signQuorum and complete: a request opens, expires,       *)
(*                is cancelled or completes under the set in force;        *)
(*                openRekey and stepRekey: a guardian opens a CA rekey     *)
(*                that k of the set in force sign, and no admin may        *)
(*                cancel it (cancelQuorum refuses a rekey; issue 441);     *)
(*   snapshot.go  apply: entry times never go back; KindEpoch installs     *)
(*                the next epoch when k of the set in force signed it;     *)
(*   epoch.go     VerifyCert, Renewal and Fresh;                           *)
(*   authority    guardian.go Sign: a guardian keeps the first body it     *)
(*                signs for an epoch (atomicfile.WriteOnce, "epoch-N")     *)
(*                and refuses any other; group.go and cosign.go renew:     *)
(*                the body is always Renewal(now) of the cert in force.    *)
(*                                                                         *)
(* Abstractions:                                                           *)
(*   - Signatures and hashes are perfect. A quorum's id is its entry's     *)
(*     hash, so no id opens twice.                                         *)
(*   - One log, applied in order: no forks and no node that lags. Time is  *)
(*     the entry time, in days, the Renewal step; it only grows.           *)
(*   - A certificate body is its epoch and not_after: the network and the  *)
(*     group keys never change here. Sets, not bitmaps.                    *)
(*   - Labels, signedAt and the network name are left out. A rehearsal's   *)
(*     throwaway keys are left out: they never sign (only a change lets a  *)
(*     key outside the set in force sign).                                 *)
(*   - When a renewal is due is not modelled: a guardian in force may sign *)
(*     Renewal(now) at any time. The first certificate is given.           *)
(***************************************************************************)
EXTENDS Naturals, Sequences, FiniteSets

CONSTANTS
    Keys,     \* every guardian key that may ever be proposed
    G0,       \* the guardians the genesis names
    K0,       \* the genesis's threshold
    Ids,      \* quorum request ids (entry hashes)
    MaxOpen,  \* maxOpen: unexpired open requests at most
    MaxAge,   \* MaxQuorumAge, in days
    MaxLife,  \* MaxEpochLifetime + WallSkew, in days
    MaxTime,  \* the last day modelled
    RekeyFence \* TRUE: cancelQuorum refuses a guardian-opened rekey (the code)

\* CheckGuardians: a set of 1 to n keys with n/2 < k <= n, so two quorums of k share a key.
ValidSet(keys, k) == keys # {} /\ k <= Cardinality(keys) /\ 2 * k > Cardinality(keys)

ASSUME G0 \subseteq Keys /\ ValidSet(G0, K0) /\ MaxOpen \in Nat \ {0}
    /\ MaxAge \in Nat \ {0} /\ MaxLife \in Nat \ {0} /\ MaxTime \in Nat

\* Cert.Renewal: one step past not_after, or past now when that is already gone.
Renewal(c, t) == IF c.notAfter + 1 <= t THEN t + 1 ELSE c.notAfter + 1

\* Cert.Fresh: what a guardian signs and the log installs.
Fresh(na, t) == na > t /\ na <= t + MaxLife

VARIABLES
    guardians,  \* state.guardians: the set in force
    threshold,  \* state.threshold
    time,       \* state.time: the last entry's time
    used,       \* ids of every request opened so far
    quorums,    \* state.quorums: open requests, expired ones until the next entry drops them
    rehearsed,  \* state.rehearsed: when a rehearsal last passed under this set, 0 for none
    changes,    \* every change of the set that applied, in order
    rekeys,     \* every CA rekey that completed: the set and threshold that signed it
    lateSign,   \* a signature applied to a request at or after its expiry
    cert,       \* state.cert: the certificate in force, with the set and k it was checked against
    certStale,  \* state.certStale
    lock,       \* lock[g]: the <<epoch, not_after>> bodies guardian g's epoch-N files hold
    sigs        \* <<g, epoch, not_after>>: every certificate signature a guardian gave

vars == <<guardians, threshold, time, used, quorums, rehearsed, changes, rekeys, lateSign,
          cert, certStale, lock, sigs>>

Gen == Len(changes)

\* The set and threshold in force after change i, 0 for the genesis.
SetAt(i) == IF i = 0 THEN G0 ELSE changes[i].to
KAt(i)   == IF i = 0 THEN K0 ELSE changes[i].toK

\* live: the open requests an entry at time t still sees.
Live(t) == {q \in quorums : t < q.expires}

-----------------------------------------------------------------------------
(* Quorum requests (quorum.go) *)

\* openQuorum for a KindGuardians entry: propose keys with threshold k.
OpenChange(id, keys, k, exp) ==
    /\ id \notin used
    /\ ValidSet(keys, k)
    /\ exp > time /\ exp - time <= MaxAge
    /\ Cardinality(Live(time)) < MaxOpen
    /\ quorums' = Live(time) \cup {[id |-> id, kind |-> "change", keys |-> keys, k |-> k, by |-> "admin",
                                    signers |-> {}, created |-> time, expires |-> exp, gen |-> Gen]}
    /\ used' = used \cup {id}
    /\ UNCHANGED <<guardians, threshold, time, rehearsed, changes, rekeys, lateSign, cert, certStale, lock, sigs>>

\* openQuorum for a KindRehearsal entry.
OpenRehearsal(id, exp) ==
    /\ id \notin used
    /\ exp > time /\ exp - time <= MaxAge
    /\ Cardinality(Live(time)) < MaxOpen
    /\ quorums' = Live(time) \cup {[id |-> id, kind |-> "rehearsal", keys |-> {}, k |-> 0, by |-> "admin",
                                    signers |-> {}, created |-> time, expires |-> exp, gen |-> Gen]}
    /\ used' = used \cup {id}
    /\ UNCHANGED <<guardians, threshold, time, rehearsed, changes, rekeys, lateSign, cert, certStale, lock, sigs>>

\* openRekey: a guardian asks to replace the network CA. The new CA key rides in the entry
\* and is not modelled: the request is what the guardians sign. One request is open at a
\* time, as for any kind (MaxOpen).
OpenRekey(id, exp) ==
    /\ id \notin used
    /\ exp > time /\ exp - time <= MaxAge
    /\ Cardinality(Live(time)) < MaxOpen
    /\ quorums' = Live(time) \cup {[id |-> id, kind |-> "rekey", keys |-> {}, k |-> 0, by |-> "guardian",
                                    signers |-> {}, created |-> time, expires |-> exp, gen |-> Gen]}
    /\ used' = used \cup {id}
    /\ UNCHANGED <<guardians, threshold, time, rehearsed, changes, rekeys, lateSign, cert, certStale, lock, sigs>>

\* cancelQuorum: an admin drops a live request. A rekey a guardian opened is not an admin's to
\* drop: the admins are the key a rekey replaces.
Cancel(q) ==
    /\ q \in Live(time)
    /\ RekeyFence => q.by # "guardian"
    /\ quorums' = Live(time) \ {q}
    /\ UNCHANGED <<guardians, threshold, time, used, rehearsed, changes, rekeys, lateSign, cert, certStale, lock, sigs>>

\* complete: k signers of the set in force, and for a change every proposed key not in
\* force signed too.
Complete(q, signers) ==
    /\ Cardinality(signers \cap guardians) >= threshold
    /\ q.kind = "change" => q.keys \ guardians \subseteq signers

\* signQuorum: a guardian in force, or a key the change proposes, signs a live request.
SignQ(q, key) ==
    /\ q \in Live(time)
    /\ \/ key \in guardians
       \/ q.kind = "change" /\ key \in q.keys
    /\ key \notin q.signers
    /\ lateSign' = (lateSign \/ time >= q.expires)
    /\ LET s == q.signers \cup {key}
           rest == Live(time) \ {q}
       IN  IF ~Complete(q, s) THEN
               /\ quorums' = rest \cup {[q EXCEPT !.signers = s]}
               /\ UNCHANGED <<guardians, threshold, rehearsed, changes, rekeys, certStale>>
           ELSE IF q.kind = "rehearsal" THEN
               /\ rehearsed' = time
               /\ quorums' = rest
               /\ UNCHANGED <<guardians, threshold, changes, rekeys, certStale>>
           ELSE IF q.kind = "rekey" THEN
               \* stepRekey: the request is done; the set in force stays, and every open request goes
               /\ rekeys' = Append(rekeys, [signers |-> s, from |-> guardians, fromK |-> threshold])
               /\ quorums' = {}
               /\ UNCHANGED <<guardians, threshold, rehearsed, changes, certStale>>
           ELSE
               /\ guardians' = q.keys
               /\ threshold' = q.k
               /\ quorums' = {}
               /\ rehearsed' = 0
               /\ changes' = Append(changes, [from |-> guardians, fromK |-> threshold,
                                              signers |-> s, to |-> q.keys, toK |-> q.k])
               /\ certStale' = (cert.epoch > 0)
               /\ UNCHANGED rekeys
    /\ UNCHANGED <<time, used, cert, lock, sigs>>

\* The next entry is written a day later.
Tick ==
    /\ time < MaxTime
    /\ time' = time + 1
    /\ UNCHANGED <<guardians, threshold, used, quorums, rehearsed, changes, rekeys, lateSign, cert, certStale, lock, sigs>>

-----------------------------------------------------------------------------
(* Epoch certificates (epoch.go, authority) *)

\* authority: group.renew asks guardian g for Renewal(now) of the cert in force; Guardian.Sign
\* signs it if it is fresh and the guardian holds no other body for that epoch.
GuardianSign(g) ==
    LET e  == cert.epoch + 1
        na == Renewal(cert, time)
    IN  /\ g \in guardians
        /\ Fresh(na, time)
        /\ ~\E p \in lock[g] : p[1] = e /\ p[2] # na
        /\ <<g, e, na>> \notin sigs
        /\ lock' = [lock EXCEPT ![g] = @ \cup {<<e, na>>}]
        /\ sigs' = sigs \cup {<<g, e, na>>}
        /\ UNCHANGED <<guardians, threshold, time, used, quorums, rehearsed, changes, rekeys, lateSign, cert, certStale>>

\* apply, KindEpoch: the next epoch, fresh, signed by k of the set in force (VerifyCert).
InstallCert(na) ==
    LET e == cert.epoch + 1
        s == {g \in guardians : <<g, e, na>> \in sigs}
    IN  /\ Cardinality(s) >= threshold
        /\ Fresh(na, time)
        /\ cert' = [epoch |-> e, notAfter |-> na, signers |-> s, set |-> guardians,
                    k |-> threshold, gen |-> Gen]
        /\ certStale' = FALSE
        /\ UNCHANGED <<guardians, threshold, time, used, quorums, rehearsed, changes, rekeys, lateSign, lock, sigs>>

-----------------------------------------------------------------------------
Init ==
    /\ guardians = G0
    /\ threshold = K0
    /\ time = 0
    /\ used = {}
    /\ quorums = {}
    /\ rehearsed = 0
    /\ changes = <<>>
    /\ rekeys = <<>>
    /\ lateSign = FALSE
    /\ cert = [epoch |-> 1, notAfter |-> 1, signers |-> G0, set |-> G0, k |-> K0, gen |-> 0]
    /\ certStale = FALSE
    /\ lock = [g \in Keys |-> IF g \in G0 THEN {<<1, 1>>} ELSE {}]
    /\ sigs = {<<g, 1, 1>> : g \in G0}

Next ==
    \/ \E id \in Ids, keys \in SUBSET Keys, k \in 1..Cardinality(Keys), x \in 1..MaxAge :
           OpenChange(id, keys, k, time + x)
    \/ \E id \in Ids, x \in 1..MaxAge : OpenRehearsal(id, time + x)
    \/ \E id \in Ids, x \in 1..MaxAge : OpenRekey(id, time + x)
    \/ \E q \in quorums : Cancel(q)
    \/ \E q \in quorums, key \in Keys : SignQ(q, key)
    \/ Tick
    \/ \E g \in Keys : GuardianSign(g)
    \/ \E na \in {s[3] : s \in sigs} : InstallCert(na)

Spec == Init /\ [][Next]_vars

-----------------------------------------------------------------------------
(* The guarantees the code keeps. *)

TypeOK ==
    /\ guardians \subseteq Keys /\ threshold \in 1..Cardinality(Keys)
    /\ time \in 0..MaxTime /\ used \subseteq Ids /\ rehearsed \in 0..MaxTime
    /\ \A q \in quorums :
           /\ q.id \in used /\ q.kind \in {"change", "rehearsal", "rekey"} /\ q.by \in {"admin", "guardian"}
           /\ q.keys \subseteq Keys /\ q.signers \subseteq Keys
    /\ lateSign \in BOOLEAN /\ certStale \in BOOLEAN
    /\ cert.signers \subseteq Keys /\ cert.set \subseteq Keys
    /\ \A g \in Keys : lock[g] \subseteq Nat \X Nat
    /\ sigs \subseteq Keys \X Nat \X Nat

\* CheckGuardians holds for every set that comes into force.
SetValid == ValidSet(guardians, threshold)

\* openQuorum: at most maxOpen requests are kept, expired ones included.
AtMostMaxOpen == Cardinality(quorums) <= MaxOpen

\* openQuorum: a request expires after its time and at most MaxQuorumAge after it.
ExpiryWithinAge == \A q \in quorums : q.created < q.expires /\ q.expires <= q.created + MaxAge

\* live: no signature applies to a request at or after its expiry.
NoSignAtOrAfterExpiry == ~lateSign

\* signQuorum: only the set in force signs, and for a change the keys it proposes.
SignersAllowed ==
    \A q \in quorums :
        q.signers \subseteq guardians \cup (IF q.kind = "change" THEN q.keys ELSE {})

\* complete: every change had k of the set it replaced, and every newcomer proved its key.
ChangeHadQuorum ==
    \A i \in 1..Gen :
        /\ Cardinality(changes[i].signers \cap changes[i].from) >= changes[i].fromK
        /\ changes[i].to \ changes[i].from \subseteq changes[i].signers

\* complete: every rekey had k of the set in force when it completed.
RekeyHadQuorum ==
    \A i \in 1..Len(rekeys) :
        Cardinality(rekeys[i].signers \cap rekeys[i].from) >= rekeys[i].fromK

\* cancelQuorum: no step but a completed request or an expiry drops a live guardian-opened
\* rekey. An admin's cancel leaves it open.
AdminCannotCancelRekey ==
    [][\A q \in Live(time) :
        (q.kind = "rekey" /\ q.by = "guardian") =>
            (q.id \in {x.id : x \in quorums'} \/ Len(rekeys') > Len(rekeys)
             \/ Len(changes') > Len(changes))]_vars

\* signQuorum: a change drops every open request, which the old set was asked to sign.
NoQuorumOutlivesSet == \A q \in quorums : q.gen = Gen

\* certStale is set exactly while the cert in force was signed under an earlier set.
StaleIffChanged == certStale <=> cert.gen # Gen

\* KindEpoch: the cert in force had k signers of the set in force when it was installed.
InstalledByQuorum ==
    /\ cert.signers \subseteq cert.set
    /\ Cardinality(cert.signers) >= cert.k
    /\ cert.set = SetAt(cert.gen) /\ cert.k = KAt(cert.gen)

\* Guardian.Sign: a guardian signs one body per epoch, the one its file holds.
LockOneBodyPerEpoch ==
    \A g \in Keys :
        /\ \A p, r \in lock[g] : p[1] = r[1] => p[2] = r[2]
        /\ \A s \in sigs : s[1] = g => <<s[2], s[3]>> \in lock[g]

\* CheckGuardians' claim: one set never has k signatures on two bodies of one epoch.
OneBodyPerEpochPerSet ==
    \A i \in 0..Gen, s1, s2 \in sigs :
        LET signed(e, na) == {g \in SetAt(i) : <<g, e, na>> \in sigs}
        IN  (s1[2] = s2[2] /\ s1[3] # s2[3]) =>
                ~(Cardinality(signed(s1[2], s1[3])) >= KAt(i)
                  /\ Cardinality(signed(s2[2], s2[3])) >= KAt(i))

\* The set and threshold change only by a completed change request.
ChangesOnlyByQuorum ==
    [][(guardians' # guardians \/ threshold' # threshold) =>
        /\ Len(changes') = Len(changes) + 1
        /\ changes'[Len(changes')].to = guardians'
        /\ changes'[Len(changes')].toK = threshold']_vars

-----------------------------------------------------------------------------
(* Windows: what the code does not promise. Each has a cfg that expects it violated. *)

\* A renewal can always be signed: k guardians in force hold no other body for the next
\* epoch. Not so: a guardian that signed a renewal keeps that body, and once now passes
\* the old not_after by a step, Renewal(now) is a new body it refuses. If more than n - k
\* guardians signed a renewal that was never installed in time, the epoch cannot move
\* until a change of the set brings in keys that hold no lock.
RenewalAlwaysPossible ==
    LET e  == cert.epoch + 1
        na == Renewal(cert, time)
    IN  Cardinality({g \in guardians : ~\E p \in lock[g] : p[1] = e /\ p[2] # na}) >= threshold

\* The cert in force was signed by guardians in force. Not so after a change, until the
\* next epoch: certStale says so, and the group renews early.
CertSignedBySetInForce == cert.signers \subseteq guardians

\* No two bodies of one epoch ever have k signatures each under some set that was in
\* force. Not so across a change: the old set signs one renewal, the new set, with keys
\* that hold no lock, a later one. One log installs only one of them (the epoch must be
\* the next); two forked logs could each install one, which is MembershipLog's concern.
OneBodyPerEpoch ==
    \A s1, s2 \in sigs :
        (s1[2] = s2[2] /\ s1[3] # s2[3]) =>
            ~\E i, j \in 0..Gen :
                /\ Cardinality({g \in SetAt(i) : <<g, s1[2], s1[3]>> \in sigs}) >= KAt(i)
                /\ Cardinality({g \in SetAt(j) : <<g, s2[2], s2[3]>> \in sigs}) >= KAt(j)
=============================================================================
