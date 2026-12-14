----------------------------- MODULE LeaderFork -----------------------------
(***************************************************************************)
(* A Raft authority group whose leader lies (RFC 0014, "Ordering and       *)
(* checking the log against lying writers"; Study 0107, gap G2). The       *)
(* leader signs a head in every lease answer (authority/lease.go, the      *)
(* lease answer); a voter checks it against its own log only. A leader    *)
(* that signs, per voter, the head that voter holds is never contradicted, *)
(* and with n = 2f + 1 voters two majorities share the liar, so both       *)
(* branches commit. The model also has the proposed fix: voters swap the   *)
(* last answer they took on a heads stream; two answers under the leader's *)
(* key, same epoch and same index, with different heads, are a proof; a    *)
(* voter with a proof drops its lease and stops marked actions (fail       *)
(* closed), raises an alert, and may mute the leader.                      *)
(*                                                                         *)
(* This is a model of a design, not of code: nothing in src/ does it yet.  *)
(* It is run before the code, as the RFC and the Study ask. Cfgs:          *)
(*   LeaderFork.cfg / .five.cfg  the fix on, 3 and 5 voters: kept          *)
(*                               (the five-voter cfg has one index)        *)
(*   LeaderFork.off.cfg          the fix off: the window (a fork goes      *)
(*                               unseen)                                   *)
(*   LeaderFork.norelay.cfg      five voters, a proof not shown to peers:  *)
(*                               a voter with a short log never learns     *)
(*   LeaderFork.honest.cfg       an honest leader over two epochs: never   *)
(*                               muted                                     *)
(*   LeaderFork.uncommitted.cfg  an answer that names a head Raft later    *)
(*                               replaces: a false proof (the window)      *)
(*                                                                         *)
(* Abstractions:                                                           *)
(*   - Signatures and hashes are perfect: only the leader adds a signed    *)
(*     answer. A signed answer is (epoch, index, head). One leader key.    *)
(*   - Exactly one liar and it is the leader, a voter like the others.     *)
(*     Colluding voters are out: if the liar and its helpers are a         *)
(*     majority the honest voters can only alert (Study 0107).             *)
(*   - A head covers its whole prefix, so a voter's log is a branch label *)
(*     and a tip. A voter on another branch refuses an answer, so the     *)
(*     liar shows each voter only the branch it holds, the worst case for *)
(*     the fix. A voter whose log is shorter than an answer's index       *)
(*     cannot compare it; the one with the longer log can.                *)
(*   - A lease is held from the first answer; its expiry and renewal are   *)
(*     not modelled (the liar renews at will). Fail closed ends it.        *)
(*   - Time is a round, the exchange interval (the 5 s lease round). The   *)
(*     round advances only when the honest voters have swapped answers     *)
(*     and every voter shown a proof has failed closed: a synchronous    *)
(*     network, the assumption the "after the exchange interval" claim     *)
(*     rests on. With the exchange off nothing holds time back.            *)
(*   - A voter sends its LAST answer. The receiver keeps every answer it   *)
(*     took and compares a relayed one with them and with its own log      *)
(*     (HeadAt): two ways to one proof (see Proof).                        *)
(*   - Heads, indexes and epochs are two or three values: enough for the   *)
(*     interleavings, small enough for TLC (docs/specs.md).                *)
(*   - An honest leader signs one head per index: its applied head (the   *)
(*     lease answer names the applied head). With SignUncommitted it may   *)
(*     sign a head Raft later replaces, and an honest voter then holds a   *)
(*     proof against an honest leader. Raft's overwrite is not modelled.   *)
(***************************************************************************)
EXTENDS Integers, FiniteSets, TLC

CONSTANTS
    Voters,          \* the authority group, n = Cardinality(Voters)
    Leader,          \* the one voter that leads; it lies when LeaderLies
    Epochs,          \* leader epochs, 1..k
    Idxs,            \* log indexes an answer can name
    Hashes,          \* heads an answer can carry
    None,            \* a model value: no head held yet
    MaxRound,        \* the last round modelled
    ExchangeOn,      \* TRUE: the proposed heads stream
    LeaderLies,      \* TRUE: it may sign any head at any index, twice
    SignUncommitted, \* an honest leader may sign a head the next epoch replaces
    RelayProof       \* TRUE: a voter shows its proof to its peers, who act on it

ASSUME Leader \in Voters /\ Cardinality(Voters) >= 3 /\ Epochs \subseteq Nat \ {0}
ASSUME None \notin Hashes /\ Cardinality(Hashes) >= 2 /\ MaxRound \in Nat

Honest == Voters \ {Leader}
Sigs == [ep : Epochs, idx : Idxs, hash : Hashes]
Fixed == CHOOSE h \in Hashes : TRUE   \* the head an honest leader's log has

VARIABLES
    round,    \* the exchange interval we are in
    lep,      \* the honest leader's current epoch
    sigs,     \* every answer the leader ever signed
    last,     \* the last answer each honest voter took from the leader
    seen,     \* every answer each honest voter holds (taken or relayed)
    br,       \* the branch each honest voter's log is on (a head covers its prefix)
    tip,      \* the last index each honest voter's log reaches
    dead,     \* the voter dropped its lease: fail closed, alert raised
    muted,    \* the voter mutes the leader on a proof
    xch,      \* the answers were swapped this round
    forkAt    \* the round two honest voters first held different heads at an index

vars == <<round, lep, sigs, last, seen, br, tip, dead, muted, xch, forkAt>>

TypeOK ==
    /\ round \in 0..MaxRound /\ lep \in Epochs
    /\ sigs \subseteq Sigs
    /\ last \in [Honest -> SUBSET Sigs]
    /\ seen \in [Honest -> SUBSET Sigs]
    /\ br \in [Honest -> Hashes \cup {None}] /\ tip \in [Honest -> Idxs \cup {0}]
    /\ dead \in [Honest -> BOOLEAN] /\ muted \in [Honest -> BOOLEAN]
    /\ xch \in BOOLEAN
    /\ forkAt \in [Idxs -> -1..MaxRound]

Init ==
    /\ round = 0 /\ lep = CHOOSE e \in Epochs : \A f \in Epochs : e <= f
    /\ sigs = {}
    /\ last = [v \in Honest |-> {}]
    /\ seen = [v \in Honest |-> {}]
    /\ br = [v \in Honest |-> None] /\ tip = [v \in Honest |-> 0]
    /\ dead = [v \in Honest |-> FALSE] /\ muted = [v \in Honest |-> FALSE]
    /\ xch = FALSE
    /\ forkAt = [i \in Idxs |-> -1]

\* A proof is a signed answer that contradicts what this voter holds, in either of two ways:
\* two answers under the leader's key, same index, different heads (a head the answer
\* names is applied, so two epochs cannot differ there); or one answer whose index this voter's log reaches
\* and whose head is not the head of its own log (HeadAt). Self-contained: anyone with the
\* certificate can check the first; the second needs the voter's entries. A voter whose log
\* is shorter than the answer's index cannot compare it.
Proof(v) ==
    \/ \E s, t \in seen[v] : s.idx = t.idx /\ s.hash # t.hash
    \/ \E s \in seen[v] : s.idx <= tip[v] /\ br[v] # s.hash

\* What a lying leader really did: signed two heads that cannot both be applied, one at an
\* index and another at the same or a later index on a different branch.
Equivocated ==
    LeaderLies /\ \E s, t \in sigs : s.idx <= t.idx /\ s.hash # t.hash

\* The leader signs an answer. A liar signs any; an honest leader one head per (epoch, index),
\* the head of its log, in its own epoch.
LeaderSign(s) ==
    /\ s \in Sigs /\ s \notin sigs
    /\ \/ LeaderLies
       \/ /\ s.ep = lep
          /\ \A t \in sigs : ~(t.ep = s.ep /\ t.idx = s.idx)
          /\ SignUncommitted \/ s.hash = Fixed
    /\ sigs' = sigs \cup {s}
    /\ UNCHANGED <<round, lep, last, seen, br, tip, dead, muted, xch, forkAt>>

\* An honest leader starts a new epoch.
NewEpoch ==
    /\ ~LeaderLies /\ \E e \in Epochs : e > lep
    /\ lep' = CHOOSE e \in Epochs : e > lep /\ \A f \in Epochs : f > lep => e <= f
    /\ UNCHANGED <<round, sigs, last, seen, br, tip, dead, muted, xch, forkAt>>

\* The head voter v's log has at index i: a head covers its whole prefix, so one label.
HeadOf(b, t, v, i) == IF b[v] # None /\ i <= t[v] THEN b[v] ELSE None
HeldDiffer(b, t, i) ==
    \E v, w \in Honest :
        /\ HeadOf(b, t, v, i) # None /\ HeadOf(b, t, w, i) # None
        /\ HeadOf(b, t, v, i) # HeadOf(b, t, w, i)

\* A voter takes a signed answer: it checks it against its own log (the lease check) and
\* keeps it. A voter on another branch refuses it.
Deliver(v, s) ==
    /\ v \in Honest /\ s \in sigs
    /\ br[v] \in {None, s.hash}
    /\ LET nb == [br EXCEPT ![v] = s.hash]
           nt == [tip EXCEPT ![v] = IF s.idx > @ THEN s.idx ELSE @]
       IN /\ br' = nb /\ tip' = nt
          /\ forkAt' = [i \in Idxs |->
                 IF forkAt[i] = -1 /\ HeldDiffer(nb, nt, i) THEN round ELSE forkAt[i]]
    /\ last' = [last EXCEPT ![v] = {s}]
    /\ seen' = [seen EXCEPT ![v] = @ \cup {s}]
    /\ UNCHANGED <<round, lep, sigs, dead, muted, xch>>

\* Every pair of honest voters swaps its last answers (the heads stream), once per round. One
\* step for the round: the pairs are symmetric and need not be interleaved one by one.
Gossip ==
    /\ ExchangeOn /\ ~xch
    /\ seen' = [v \in Honest |-> seen[v] \cup UNION {last[w] : w \in Honest \ {v}}]
    /\ xch' = TRUE
    /\ UNCHANGED <<round, lep, sigs, last, br, tip, dead, muted, forkAt>>

\* A voter acts on a proof it holds or that a peer showed it in this round's exchange. The
\* proof is self-contained (the answers, and the entries between two indexes), so a peer
\* checks it and needs no log of its own that reaches the answer: a voter with a short log
\* cannot compare an answer by itself, and without this it never learns of the fork.
Alarmed(v) == Proof(v) \/ (RelayProof /\ xch /\ \E w \in Honest \ {v} : Proof(w))

\* A proof: drop the lease, stop marked actions, alert.
FailClosed(v) ==
    /\ Alarmed(v) /\ ~dead[v]
    /\ dead' = [dead EXCEPT ![v] = TRUE]
    /\ UNCHANGED <<round, lep, sigs, last, seen, br, tip, muted, xch, forkAt>>

\* An honest voter may mute the leader, only with a proof.
Mute(v) ==
    /\ Alarmed(v) /\ ~muted[v]
    /\ muted' = [muted EXCEPT ![v] = TRUE]
    /\ UNCHANGED <<round, lep, sigs, last, seen, br, tip, dead, xch, forkAt>>

\* The interval ends. With the exchange on it needs every pair swapped and every proof acted on.
Tick ==
    /\ round < MaxRound
    /\ ExchangeOn => xch /\ \A v \in Honest : Alarmed(v) => dead[v]
    /\ round' = round + 1 /\ xch' = FALSE
    /\ UNCHANGED <<lep, sigs, last, seen, br, tip, dead, muted, forkAt>>

Next ==
    \/ \E s \in Sigs : LeaderSign(s)
    \/ NewEpoch
    \/ \E v \in Honest, s \in Sigs : Deliver(v, s)
    \/ Gossip
    \/ \E v \in Honest : FailClosed(v) \/ Mute(v)
    \/ Tick

Spec == Init /\ [][Next]_vars

\* The honest voters are interchangeable (the cfgs name it as SYMMETRY).
Sym == Permutations(Honest)

-----------------------------------------------------------------------------
\* The properties.

\* A voter accepts marked actions at an index while it holds a head there and has its lease.
Accepts(v, i) == HeadOf(br, tip, v, i) # None /\ ~dead[v]

\* The leader and the honest voters that hold h at i are a majority: h is committed.
Committed(i, h) ==
    2 * (1 + Cardinality({v \in Honest : HeadOf(br, tip, v, i) = h})) > Cardinality(Voters)

\* After one full exchange interval past the fork, no two honest voters both accept marked
\* actions on different committed heads at one index. This is the claim the fix is for.
NoSplitAccepting ==
    \A i \in Idxs :
        (forkAt[i] # -1 /\ round >= forkAt[i] + 2) =>
            ~\E v, w \in Honest :
                /\ Accepts(v, i) /\ Accepts(w, i) /\ br[v] # br[w]
                /\ Committed(i, br[v]) /\ Committed(i, br[w])

\* The same without the commit condition.
NoSplitAcceptingAny ==
    \A i \in Idxs :
        (forkAt[i] # -1 /\ round >= forkAt[i] + 2) =>
            ~\E v, w \in Honest :
                Accepts(v, i) /\ Accepts(w, i) /\ br[v] # br[w]

\* No false proof: a voter holds one, fails closed or mutes only if the leader really
\* equivocated. An honest leader, whose answers name applied heads, never has.
NoFalseProof == \A v \in Honest : Proof(v) => Equivocated
NoFalseDead == \A v \in Honest : dead[v] => Equivocated
NoFalseMute == \A v \in Honest : muted[v] => Equivocated
HonestLeaderNeverMuted == ~LeaderLies => \A v \in Honest : ~muted[v] /\ ~dead[v]
=============================================================================
