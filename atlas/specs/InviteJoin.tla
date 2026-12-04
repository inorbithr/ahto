---------------------------- MODULE InviteJoin ----------------------------
(***************************************************************************)
(* Inviting a node to a network and joining it (RFC 0034, "Join"), as the  *)
(* code does it today (RFC 0036). Modelled on:                             *)
(*                                                                         *)
(*   cli/p2p_invite.go  p2pInvite: refuses a ttl outside 0..168h and a     *)
(*                      network with no bootstrap; signs                   *)
(*                      the genesis, bootstrap and expiry with the CA key; *)
(*                      openInvite: the signature by the genesis's own     *)
(*                      key, the expiry, the genesis, the fingerprint;     *)
(*                      p2pJoin: refuses a network the node is in with a   *)
(*                      log and key, and finishes one that is not (a half  *)
(*                      join, issue #362); saveNetwork (settings file,     *)
(*                      with the fingerprint), Log.Save (the one-entry     *)
(*                      log) and LoadKey (the node key), in turn;          *)
<<<<<<< Updated upstream
(*   cli/p2p_grant.go   makeGrant, openGrant, checkGrantLog, JoinGrant:    *)
(*                      on a psk network the CA seals the psk to one       *)
(*                      node's X25519 key, bound to its admit entry and a  *)
(*                      deadline (issue #374); the node opens it only if   *)
(*                      it is the node, unexpired, and its own log shows   *)
(*                      no revoke;                                         *)
||||||| Stash base
(*                      p2pJoin: refuses a network the node is in, then    *)
(*                      saveNetwork (settings file), Log.Save (the one-    *)
(*                      entry log) and LoadKey (the node key), in turn;    *)
=======
>>>>>>> Stashed changes
(*   src/p2p/members.go Log.Merge and check: a log is accepted when its    *)
(*                      genesis names the CA the node's config names, is   *)
(*                      the one its saved fingerprint names (issue #363)   *)
(*                      and every entry after it is signed by that CA;     *)
(*   src/p2p/node.go    New: a missing log file is an empty log that       *)
(*                      fills from the bootstrap peers; Sync;              *)
(*   src/p2p/gater.go   Policy.Allowed: the network's peers connect a      *)
(*                      node only once their log admits it.                *)
(*                                                                         *)
(* Abstractions:                                                           *)
(*   - Signatures and hashes are perfect. An invite is a content (genesis, *)
(*     bootstrap, expiry) and a signature that names a key and the content *)
(*     it signed. The attacker signs with its own key and replays or       *)
(*     changes anything the CA issued; the invite is no secret.            *)
(*   - A genesis is a hash. The fingerprint the joiner holds, from the     *)
(*     channel the invite did not come through, is the real genesis. If    *)
(*     the attacker controls that channel too, nothing can help; it is     *)
(*     out of scope here and in RFC 0034.                                  *)
(*   - One clock for everyone: no skew between the admin and the joiner.   *)
(*   - A join is three writes in turn; a crash is a process that stops     *)
(*     between them and starts again (Crash).                              *)
(*   - Only the CA signs admit and revoke; delegates, roles, names, the    *)
(*     network id, relays and the v2 log are out (MembershipLog covers     *)
(*     how a log grows and who enforces it). A peer id is its node.        *)
(*   - A sync is one step; an honest peer serves a prefix of the real      *)
(*     log, and only to a node its log admits.                             *)
(***************************************************************************)
EXTENDS Naturals, Sequences, FiniteSets

CONSTANTS
    Nodes,    \* nodes that may join, each with a settings file and a log file
    Boots,    \* bootstrap lists an invite may carry
    MaxTTL,   \* inviteMaxTTL, in ticks
    MaxIssued,\* invites the CA signs, at most, to keep the model small
    MaxTime,  \* the last tick modelled
    MaxLen,   \* the longest real log, genesis included
    Psk,      \* the network has a psk_file (issue #282): its nodes need a grant
    Bound,    \* join --grant opens a grant only on the node it names (openGrant)
    Checks,   \* join --grant refuses an expired grant, and one the node's own log contradicts
    ReInit    \* the CA also signed a second genesis, with the same key

\* The genesis hashes: the real one, a second one the same CA key signed, the attacker's.
RealGen == "gR"
Gens    == {"gR", "gR2", "gE"}
CA      == "ca"
Evil    == "evil"
Keys    == {CA, Evil}

GenKey(g) == IF g = "gE" THEN Evil ELSE CA

\* What the joiner was told apart from the invite: the fingerprint of the real genesis.
Fp == RealGen

ASSUME Nodes # {} /\ Boots # {} /\ MaxTTL \in Nat \ {0} /\ MaxTime \in Nat \ {0}
    /\ MaxLen \in Nat \ {0} /\ MaxIssued \in Nat \ {0} /\ Psk \in BOOLEAN /\ Bound \in BOOLEAN /\ Checks \in BOOLEAN /\ ReInit \in BOOLEAN

Contents == [gen : Gens, boot : Boots, exp : 1..(MaxTime + MaxTTL)]

VARIABLES
    time,      \* the clock, in ticks
    issued,    \* every invite the CA signed: [content, at]
    realLog,   \* the network's log: genesis, then admits and revokes of nodes
    stage,     \* stage[n]: where a running `ahto p2p join` is on node n
    via,       \* via[n]: the invite the join of node n was verified on, and when
    settings,  \* settings[n]: the saved settings file names the network
    jlog,      \* jlog[n]: node n's log file for the network
    keyMade,   \* keyMade[n]: the node key for the network exists
    grants,    \* the signed grants: [n, idx (its admit entry), exp (a tick)]
    pskHeld,   \* pskHeld[n]: node n has written the psk file
    fresh      \* every grant opened so far was unexpired and fit the node's own log then

vars == <<time, issued, realLog, stage, via, settings, jlog, keyMade, grants, pskHeld, fresh>>

Genesis(g) == [act |-> "genesis", g |-> g]

IssuedSigs == {[key |-> CA, over |-> i.content] : i \in issued}

\* Every invite an attacker can put in front of a joiner: signed with its own key over the
\* content, or a signature the CA gave, on any content. A change of the content under a CA
\* signature is a bad signature, which Verifies below tells apart.
Invites ==
    {[content |-> c, sig |-> [key |-> Evil, over |-> c]] : c \in Contents}
    \cup {[content |-> c, sig |-> s] : c \in Contents, s \in IssuedSigs}

-----------------------------------------------------------------------------
(* The checks, one definition each, used by the actions and the windows. *)

\* issue: p2pInvite refuses what it cannot carry.
IssueAllowed(ttl) == ttl >= 1 /\ ttl <= MaxTTL /\ Boots # {}

\* join: the node is in the network already, by its settings file, with a log file. A node
\* with the settings and no log file is half joined, and join finishes it (issue #362).
RerunAllowed(n) == ~settings[n] \/ jlog[n] = <<>>

\* openInvite: the signature is by the key of the genesis the invite carries, over the
\* invite as it is, the invite has not expired, and the genesis is the one the joiner holds.
Verifies(inv, now) ==
    /\ inv.sig.key = GenKey(inv.content.gen) /\ inv.sig.over = inv.content
    /\ now < inv.content.exp
    /\ inv.content.gen = Fp

\* Entitled: the real log admits node n and has not revoked it since.
Entitled(n) ==
    \E i \in 1..Len(realLog) :
        /\ realLog[i].act = "admit" /\ realLog[i].subj = n
        /\ \A j \in (i + 1)..Len(realLog) : ~(realLog[j].act = "revoke" /\ realLog[j].subj = n)

\* Log.Merge on a log whose config names CA key k and the fingerprint the join saved: the
\* first entry is the genesis the fingerprint names, of k, every later one is signed by k.
Acceptable(s, k) ==
    /\ s # <<>> /\ s[1].act = "genesis" /\ GenKey(s[1].g) = k /\ s[1].g = Fp
    /\ \A i \in 2..Len(s) : s[i].by = k

Prefixes(s) == {SubSeq(s, 1, i) : i \in 1..Len(s)}

\* What a bootstrap peer can serve: a prefix of the real log, and only to a node it admits;
\* a hostile one serves any log it has, here the attacker's and, with ReInit, the second
\* genesis of the CA.
Offers(n) ==
    (IF Entitled(n) THEN Prefixes(realLog) ELSE {})
    \cup {<<Genesis("gE")>>, <<Genesis("gE"), [act |-> "admit", subj |-> n, by |-> Evil]>>}
    \cup (IF ReInit THEN {<<Genesis("gR2")>>} ELSE {})

-----------------------------------------------------------------------------
Init ==
    /\ time = 0
    /\ issued = {}
    /\ realLog = <<Genesis(RealGen)>>
    /\ stage = [n \in Nodes |-> "none"]
    /\ via = [n \in Nodes |-> <<>>]
    /\ settings = [n \in Nodes |-> FALSE]
    /\ jlog = [n \in Nodes |-> <<>>]
    /\ keyMade = [n \in Nodes |-> FALSE]
    /\ grants = {}
    /\ pskHeld = [n \in Nodes |-> FALSE]
    /\ fresh = TRUE

Tick ==
    /\ time < MaxTime
    /\ time' = time + 1
    /\ UNCHANGED <<issued, realLog, stage, via, settings, jlog, keyMade, grants, pskHeld, fresh>>

\* p2pInvite: the admin with the CA key signs an invite for the real genesis.
Issue(b, ttl) ==
    /\ IssueAllowed(ttl)
    /\ time + ttl <= MaxTime + MaxTTL
    /\ Cardinality(issued) < MaxIssued
    /\ issued' = issued \cup {[content |-> [gen |-> RealGen, boot |-> b, exp |-> time + ttl], at |-> time]}
    /\ UNCHANGED <<time, realLog, stage, via, settings, jlog, keyMade, grants, pskHeld, fresh>>

\* `ahto p2p admit [--invite id]`: the CA signs the node into the real log. An admit that
\* names an invite is refused when another node was admitted under it (Log.check,
\* ErrInviteSpent): the spent state is the log itself, so it survives a restart and
\* reaches every admin that merges the log.
NoInv == {}  \* an invite is named as {its content}, so "none" is a set too

Admit(n, inv) ==
    /\ Len(realLog) < MaxLen
    /\ inv = NoInv \/ \A j \in 1..Len(realLog) :
           ~(realLog[j].act = "admit" /\ realLog[j].inv = inv /\ realLog[j].subj # n)
    /\ realLog' = Append(realLog, [act |-> "admit", subj |-> n, by |-> CA, inv |-> inv])
    /\ UNCHANGED <<time, issued, stage, via, settings, jlog, keyMade, grants, pskHeld, fresh>>

\* `ahto p2p revoke`.
Revoke(n) ==
    /\ Len(realLog) < MaxLen
    /\ realLog' = Append(realLog, [act |-> "revoke", subj |-> n, by |-> CA])
    /\ UNCHANGED <<time, issued, stage, via, settings, jlog, keyMade, grants, pskHeld, fresh>>

\* p2pJoin, openInvite: any invite, checked, and the node not in the network yet.
JoinStart(n, inv) ==
    /\ stage[n] = "none" /\ RerunAllowed(n)
    /\ Verifies(inv, time)
    /\ stage' = [stage EXCEPT ![n] = "verified"]
    /\ via' = [via EXCEPT ![n] = [inv |-> inv, at |-> time]]
    /\ UNCHANGED <<time, issued, realLog, settings, jlog, keyMade, grants, pskHeld, fresh>>

\* saveNetwork: the network goes into the saved settings file.
JoinSettings(n) ==
    /\ stage[n] = "verified"
    /\ settings' = [settings EXCEPT ![n] = TRUE]
    /\ stage' = [stage EXCEPT ![n] = "settings"]
    /\ UNCHANGED <<time, issued, realLog, via, jlog, keyMade, grants, pskHeld, fresh>>

\* Log.Save and LoadKey: the one-entry log, then the node key. Join ends.
JoinLog(n) ==
    /\ stage[n] = "settings"
    /\ jlog' = [jlog EXCEPT ![n] = <<Genesis(via[n].inv.content.gen)>>]
    /\ keyMade' = [keyMade EXCEPT ![n] = TRUE]
    /\ stage' = [stage EXCEPT ![n] = "none"]
    /\ UNCHANGED <<time, issued, realLog, via, settings, grants, pskHeld, fresh>>

\* The process stops between two writes. What was written stays.
Crash(n) ==
    /\ stage[n] \in {"verified", "settings"}
    /\ stage' = [stage EXCEPT ![n] = "none"]
    /\ UNCHANGED <<time, issued, realLog, via, settings, jlog, keyMade, grants, pskHeld, fresh>>

\* serve starts with the saved network, and then Node.Sync with a bootstrap peer: Merge
\* the entries of the log it serves, or stop at the first one that does not append.
Sync(n) ==
    /\ settings[n]
    /\ \E o \in Offers(n) :
           LET k == GenKey(via[n].inv.content.gen)
           IN  /\ Acceptable(o, k)
               /\ IF jlog[n] = <<>> THEN TRUE
                  ELSE Len(o) >= Len(jlog[n]) /\ SubSeq(o, 1, Len(jlog[n])) = jlog[n]
               /\ jlog' = [jlog EXCEPT ![n] = o]
    /\ UNCHANGED <<time, issued, realLog, stage, via, settings, keyMade, grants, pskHeld, fresh>>

\* A node's own log says the peer was revoked.
RevokedIn(l, n) == \E j \in 1..Len(l) : l[j].act = "revoke" /\ l[j].subj = n

\* checkGrantLog: a log that has reached the grant's admit entry must hold that admit for the
\* node, and no revoke of it; a log that has not reached it cannot say.
GrantLogOK(l, g, m) ==
    /\ Len(l) >= g.idx => (l[g.idx].act = "admit" /\ l[g.idx].subj = m)
    /\ ~RevokedIn(l, m)

\* `ahto p2p admit --grant <key>`: on a psk network the CA seals the psk to the node it admits
\* and signs the grant, bound to the admit entry and a deadline (MaxTTL ticks from now). The
\* grant is no secret to the network: anyone can carry it to any node.
Grant(n) ==
    /\ Psk
    /\ \E i \in 1..Len(realLog) :
        /\ realLog[i].act = "admit" /\ realLog[i].subj = n
        /\ \A j \in (i + 1)..Len(realLog) : ~(realLog[j].act = "revoke" /\ realLog[j].subj = n)
        /\ grants' = grants \cup {[n |-> n, idx |-> i, exp |-> time + MaxTTL]}
    /\ UNCHANGED <<time, issued, realLog, stage, via, settings, jlog, keyMade, pskHeld, fresh>>

\* `ahto p2p join --grant`: node m joined the network, holds a grant and opens it. openGrant
\* checks the CA signature, that the grant names this node, that the seal opens under this
\* node's X25519 key (Bound) and that it has not expired; checkGrantLog checks the node's own
\* log (Checks). A node whose log has not seen a revoke yet still opens: the check is only as
\* fresh as the log.
OpenGrant(m, g) ==
    /\ settings[m] /\ g \in grants /\ ~pskHeld[m]
    /\ Bound => g.n = m
    /\ Checks => (time < g.exp /\ GrantLogOK(jlog[m], g, m))
    /\ pskHeld' = [pskHeld EXCEPT ![m] = TRUE]
    /\ fresh' = (fresh /\ time < g.exp /\ GrantLogOK(jlog[m], g, m))
    /\ UNCHANGED <<time, issued, realLog, stage, via, settings, jlog, keyMade, grants>>

Next ==
    \/ Tick
    \/ \E b \in Boots, ttl \in 1..(MaxTTL + 1) : Issue(b, ttl)
    \/ \E n \in Nodes, inv \in {NoInv} \cup {{i.content} : i \in issued} : Admit(n, inv)
    \/ \E n \in Nodes : Revoke(n)
    \/ \E n \in Nodes, inv \in Invites : JoinStart(n, inv)
    \/ \E n \in Nodes : Grant(n)
    \/ \E m \in Nodes, g \in grants : OpenGrant(m, g)
    \/ \E n \in Nodes : JoinSettings(n) \/ JoinLog(n) \/ Crash(n) \/ Sync(n)

Spec == Init /\ [][Next]_vars

-----------------------------------------------------------------------------
(* The guarantees the code keeps. *)

TypeOK ==
    /\ time \in 0..MaxTime
    /\ \A i \in issued : i.content \in Contents /\ i.at \in 0..MaxTime
    /\ Len(realLog) \in 1..MaxLen
    /\ \A n \in Nodes :
           /\ stage[n] \in {"none", "verified", "settings"}
           /\ settings[n] \in BOOLEAN /\ keyMade[n] \in BOOLEAN
           /\ Len(jlog[n]) \in 0..MaxLen
           /\ pskHeld[n] \in BOOLEAN
    /\ grants \subseteq [n : Nodes, idx : 1..MaxLen, exp : 0..(MaxTime + MaxTTL)]
    /\ fresh \in BOOLEAN

\* Stated without Verifies, so a change to that check shows. Every join that wrote anything
\* was verified on an invite the CA signed, as signed (no byte changed), before it expired,
\* for the genesis the fingerprint names.
JoinedOnVerifiedInvite ==
    \A n \in Nodes :
        (stage[n] # "none" \/ settings[n] \/ jlog[n] # <<>>) =>
            /\ \E i \in issued : i.content = via[n].inv.content
                                 /\ via[n].inv.sig = [key |-> CA, over |-> i.content]
            /\ via[n].at < via[n].inv.content.exp
            /\ via[n].inv.content.gen = Fp

\* p2pInvite: an invite lives for at least one tick and at most MaxTTL.
InviteTTLBounded ==
    \A i \in issued : i.content.exp > i.at /\ i.content.exp <= i.at + MaxTTL

\* join --grant (issue #374): a node holds the psk only if the CA admitted it. The invite
\* carries no psk, and a grant opens on the node it names only, so a grant carried to another
\* node gives that node nothing. It does not say who can keep the psk: one psk serves the
\* whole network, and a node that holds it can copy it.
PskOnlyToAdmittedNode ==
    \A n \in Nodes : pskHeld[n] =>
        \E i \in 1..Len(realLog) : realLog[i].act = "admit" /\ realLog[i].subj = n

\* join --grant (issue #374, hold 2): every grant opened was unexpired, and the node's own log
\* then showed no revoke of it and no other entry where the grant's admit entry is.
GrantOpenedFresh ==
    fresh

\* The join's writes go in order: the log file and the key only after the settings file.
WritesInOrder ==
    \A n \in Nodes : (jlog[n] # <<>> \/ keyMade[n]) => settings[n] /\ via[n] # <<>>

\* An invite grants nothing: no log beyond the genesis reaches a joined node before the
\* real log admits it.
NothingBeforeAdmit ==
    \A n \in Nodes :
        Len(jlog[n]) > 1 => \E i \in 1..Len(realLog) :
                                realLog[i].act = "admit" /\ realLog[i].subj = n

\* Log.Merge: a joined node's log starts with a genesis of the CA key its invite named and
\* holds no entry signed by anyone else, whoever served it.
JoinedLogRooted ==
    \A n \in Nodes :
        jlog[n] # <<>> => /\ jlog[n][1].act = "genesis" /\ GenKey(jlog[n][1].g) = CA
                          /\ \A i \in 2..Len(jlog[n]) : jlog[n][i].by = CA

\* A join that stopped after the settings file can be run again: p2pJoin finishes a network
\* the settings file names when the node has no log file for it.
HalfJoinRecoverable ==
    \A n \in Nodes :
        (stage[n] = "none" /\ settings[n] /\ jlog[n] = <<>>) => RerunAllowed(n)

\* The genesis a node keeps is the one the fingerprint names, also for a node with no log
\* file: the join saves the fingerprint and every log load checks the genesis against it.
\* Only the CA can sign another genesis (ReInit says it did).
FingerprintPinned ==
    \A n \in Nodes : jlog[n] # <<>> => jlog[n][1].g = Fp

<<<<<<< Updated upstream
\* One invite admits one node (issue #361): no two admits of different nodes in the log
\* name the same invite. A join alone writes nothing the admin sees, so the invite is
\* spent where the admin signs, in the log. It does not stop a second holder from joining
\* (it reads the psk of a psk invite offline); it stops the admin admitting a second node.
InviteUsedOnce ==
    \A i, j \in 1..Len(realLog) :
        (realLog[i].act = "admit" /\ realLog[j].act = "admit"
         /\ realLog[i].inv # NoInv /\ realLog[i].inv = realLog[j].inv)
            => realLog[i].subj = realLog[j].subj
||||||| Stash base
-----------------------------------------------------------------------------
(* Windows: what the code does not promise. Each has a cfg that expects it violated. *)

\* One invite joins one node. Not so: an invite is a bearer token, valid for any node
\* until it expires, and nothing records that it was used. A join still grants nothing
\* until the admin admits the peer id the node prints.
InviteUsedOnce ==
    \A n1, n2 \in Nodes :
        (settings[n1] /\ settings[n2] /\ via[n1].inv = via[n2].inv) => n1 = n2

\* A psk network can be joined by an invite (issue #282). Not so: p2pInvite refuses it, so
\* its nodes copy the psk file and the config by hand.
PskNetworkJoinable == time \in Nat /\ (\A ttl \in 1..MaxTTL : Psk => IssueAllowed(ttl))

\* A join that stopped after the settings file can be run again. Not so: p2pJoin refuses a
\* network the settings file names, so the node is left with the network and no log file
\* (it still fills its log from the bootstrap peers once the admin admits it) until its
\* settings are edited by hand.
HalfJoinRecoverable ==
    \A n \in Nodes :
        (stage[n] = "none" /\ settings[n] /\ jlog[n] = <<>>) => RerunAllowed(n)

\* The genesis a node keeps is the one the fingerprint names. Not so for a node left with
\* no log file: it accepts any genesis of the CA key its config holds, the fingerprint is
\* not saved. Only the CA can sign such a genesis (ReInit says it did).
FingerprintPinned ==
    \A n \in Nodes : jlog[n] # <<>> => jlog[n][1].g = Fp
=======
-----------------------------------------------------------------------------
(* Windows: what the code does not promise. Each has a cfg that expects it violated. *)

\* One invite joins one node. Not so: an invite is a bearer token, valid for any node
\* until it expires, and nothing records that it was used. A join still grants nothing
\* until the admin admits the peer id the node prints.
InviteUsedOnce ==
    \A n1, n2 \in Nodes :
        (settings[n1] /\ settings[n2] /\ via[n1].inv = via[n2].inv) => n1 = n2

\* A psk network can be joined by an invite (issue #282). Not so: p2pInvite refuses it, so
\* its nodes copy the psk file and the config by hand.
PskNetworkJoinable == time \in Nat /\ (\A ttl \in 1..MaxTTL : Psk => IssueAllowed(ttl))
>>>>>>> Stashed changes

=============================================================================
