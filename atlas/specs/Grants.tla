------------------------------ MODULE Grants --------------------------------
(***************************************************************************)
(* Grants between member and admin (atlas/rfc/0047, P8): what a credential *)
(* may call is the set of grants the membership log gives it, read on the  *)
(* node that serves the call. Modelled on:                                 *)
(*                                                                         *)
(*   src/p2p/snapshot.go  apply of KindGrant, KindUngrant, KindJoin and    *)
(*                        KindRevokePerson: a grant adds its role bits to  *)
(*                        its principal, an ungrant takes back the one     *)
(*                        grant whose hash it names, a join adds the bits  *)
(*                        of its invite, a revoke ends the principal; the  *)
(*                        last-admin rule (ErrLastAdmin);                  *)
(*   src/p2p/logv2.go     an entry signs its index and the hash before it, *)
(*                        so a copy at another index is refused;           *)
(*   src/identity/authorize.go  Authorize: a credential's bits, read from  *)
(*                        the snapshot on each call; an rpc that declares  *)
(*                        tasks.write needs that bit or admin; read needs  *)
(*                        read or admin; admin needs admin;                *)
(*   src/identity/roles.go GrantRole and RevokeRole (grant by hash only).  *)
(*                                                                         *)
(* Abstractions:                                                           *)
(*   - One credential per principal; a credential is its principal.        *)
(*   - Signatures and hashes are perfect. "ca" stands for the CA and every *)
(*     key it delegated; "x" is any other key, such as an agent's own.     *)
(*     An entry's id is the index it was first written at, its hash.       *)
(*   - Who asked for an entry is checked at the gateway (GrantRole is      *)
(*     network.admin only), not by the log; the log checks the signer.     *)
(*     The spec models the log's check (OnlyAuthorsGrant) and states the   *)
(*     gateway's as the actions an admin takes.                            *)
(*   - An invite and the join that uses it are one Join entry with the     *)
(*     invite's bits.                                                      *)
(*   - A node's view is a prefix of the one log (Sync); the authority     *)
(*     appends. Grants are the three this node serves: admin, read, tasks. *)
(*     Nodes do not talk to each other here and every property is per     *)
(*     node, so the cfgs use one node whose view lags the log.             *)
(*   - A grant may carry an end (exp, 0 = none; src/p2p/snapshot.go, reader  *)
(*     7): the row counts while the clock (now) is before it. An admin      *)
(*     grant never has one. ExpiryCheck FALSE is a node that ignores it.    *)
(*   - Old is a node built before tasks.write: it knows bits admin and     *)
(*     read only.                                                          *)
(***************************************************************************)
EXTENDS Naturals, Sequences, FiniteSets

CONSTANTS
    Nodes,       \* nodes that serve calls, each with its view of the log
    Creds,       \* credentials (principals)
    Admin0,      \* the credential the genesis makes admin
    MaxLen,      \* the longest log, genesis included
    CheckGrant,  \* Authorize asks for the need's own bit (FALSE: read lets a task write)
    RevokeCheck, \* Authorize refuses a revoked credential (Credential is live only)
    OldMask,     \* an old node reads the member bit, not "any bit", as a reader
    ByHash,      \* an ungrant takes back the grant it names (FALSE: every grant of the principal)
    ChainCheck,  \* apply refuses an entry at another index than the one it signed
    SignCheck,   \* apply refuses a grant not signed by the CA or a delegate
    LastAdmin,   \* the log refuses an ungrant or revoke that leaves no admin
    UngrantJoin, \* an ungrant may name a join (atlas/rfc/0047, P2; reader 6, p2p.UngrantJoinReader)
    ExpiryCheck, \* a grant with a ttl counts only until its end (reader 7, p2p.ExpiringGrantsReader)
    MaxTime      \* the clock runs 0..MaxTime

Grants == {"admin", "read", "tasks"}
Needs == Grants
\* The grant sets an admin gives in one entry (GrantRole, CreateInvite).
GrantSets == {{"admin"}, {"read"}, {"tasks"}, {"read", "tasks"}}

Entry == [kind : {"grant", "join", "ungrant", "revoke"}, id : 1..MaxLen,
          subj : Creds, bits : SUBSET Grants, exp : 0..MaxTime, ref : 0..MaxLen,
          signer : {"ca", "x"}, at : 1..MaxLen]

VARIABLES log, seen, now
vars == <<log, seen, now>>

Genesis == [kind |-> "grant", id |-> 1, subj |-> Admin0, bits |-> {"admin"}, exp |-> 0, ref |-> 0, signer |-> "ca", at |-> 1]

(***************************************************************************)
(* What a node holds after applying its view: the fold of apply.           *)
(***************************************************************************)

\* Entry k of s applies: signed by the CA (or a delegate), at the index it signed.
Applies(s, k) == (s[k].signer = "ca" \/ ~SignCheck) /\ (s[k].at = k \/ ~ChainCheck)

\* What apply leaves of the rows (grants and joins by id) and revocation of c.
RECURSIVE Fold(_, _, _)
Fold(s, k, c) ==
    IF k = 0 THEN [rows |-> {}, revoked |-> FALSE]
    ELSE LET h == Fold(s, k - 1, c)
             e == s[k]
         IN IF ~Applies(s, k) \/ e.subj # c THEN h
            ELSE CASE e.kind \in {"grant", "join"} ->
                        [h EXCEPT !.rows = @ \cup {[id |-> e.id, bits |-> e.bits, kind |-> e.kind, exp |-> e.exp]}]
                   [] e.kind = "ungrant" /\ ByHash ->
                        [h EXCEPT !.rows = {r \in @ : r.id # e.ref}]
                   [] e.kind = "ungrant" ->
                        [h EXCEPT !.rows = {r \in @ : r.kind # "grant"}]
                   [] e.kind = "revoke" ->
                        [h EXCEPT !.revoked = TRUE]
                   [] OTHER -> h

View(n) == SubSeq(log, 1, seen[n])
State(s, c) == Fold(s, Len(s), c)
\* A row with an end counts while the clock is before it; an admin row never has one.
Live(r) == ~ExpiryCheck \/ r.exp = 0 \/ r.exp > now
BitsIn(s, c) == UNION {r.bits : r \in {q \in State(s, c).rows : Live(q)}}
Bits(n, c) == BitsIn(View(n), c)
Revoked(n, c) == State(View(n), c).revoked

(***************************************************************************)
(* Authorize, on a node built with grants and on an old one.               *)
(***************************************************************************)

Allowed(n, c, need) ==
    /\ RevokeCheck => ~Revoked(n, c)
    /\ \/ "admin" \in Bits(n, c)
       \/ need \in Bits(n, c)
       \/ ~CheckGrant /\ need = "tasks" /\ "read" \in Bits(n, c)

\* A node built before tasks.write: admin calls everything, a member reads, nothing else.
AllowedOld(n, c, need) ==
    /\ ~Revoked(n, c)
    /\ \/ "admin" \in Bits(n, c)
       \/ need = "read" /\ IF OldMask THEN "read" \in Bits(n, c) ELSE Bits(n, c) # {}

(***************************************************************************)
(* Actions. The admin's: Grant, Join, Ungrant, Revoke. The attacker's:     *)
(* Forge (an entry under its own key), Replay (an old entry again).        *)
(***************************************************************************)

Room == Len(log) < MaxLen
Next1 == Len(log) + 1
Write(e) == log' = Append(log, e)

\* The authority's own view keeps an admin after e (the last-admin rule).
KeepsAdmin(e) ==
    LET s == Append(log, e) IN
    \E c \in Creds : ~State(s, c).revoked /\ "admin" \in BitsIn(s, c)

Grant(c, G) ==
    /\ Room
    /\ Write([kind |-> "grant", id |-> Next1, subj |-> c, bits |-> G, exp |-> 0, ref |-> 0, signer |-> "ca", at |-> Next1])
    /\ UNCHANGED seen

Join(c, G) ==
    /\ Room
    /\ Write([kind |-> "join", id |-> Next1, subj |-> c, bits |-> G, exp |-> 0, ref |-> 0, signer |-> "ca", at |-> Next1])
    /\ UNCHANGED seen

\* RevokeRole names one entry by its hash, a grant or a join (UngrantJoin). The code gates
\* the join case by KindMinReader 6: a node that does not know the rule is fenced, which
\* the model's Old reader covers as an ungrant it ignores, never as more rights.
Ungrant(k) ==
    LET e == [kind |-> "ungrant", id |-> Next1, subj |-> log[k].subj, bits |-> {}, exp |-> 0, ref |-> log[k].id, signer |-> "ca", at |-> Next1]
    IN /\ Room
       /\ Applies(log, k)
       /\ \/ log[k].kind = "grant"
          \/ log[k].kind = "join" /\ UngrantJoin
       /\ \E r \in State(log, log[k].subj).rows : r.id = log[k].id
       /\ LastAdmin => KeepsAdmin(e)
       /\ Write(e)
       /\ UNCHANGED seen

Revoke(c) ==
    LET e == [kind |-> "revoke", id |-> Next1, subj |-> c, bits |-> {}, exp |-> 0, ref |-> 0, signer |-> "ca", at |-> Next1]
    IN /\ Room
       /\ ~State(log, c).revoked
       /\ LastAdmin => KeepsAdmin(e)
       /\ Write(e)
       /\ UNCHANGED seen

\* A grant of non-admin bits with a ttl: it ends when the clock reaches exp (RFC 0047, P8).
GrantTtl(c, G, x) ==
    /\ Room
    /\ "admin" \notin G
    /\ Write([kind |-> "grant", id |-> Next1, subj |-> c, bits |-> G, exp |-> x, ref |-> 0, signer |-> "ca", at |-> Next1])
    /\ UNCHANGED seen

Forge(c, G) ==
    /\ Room
    /\ Write([kind |-> "grant", id |-> Next1, subj |-> c, bits |-> G, exp |-> 0, ref |-> 0, signer |-> "x", at |-> Next1])
    /\ UNCHANGED seen

Replay(k) ==
    /\ Room
    /\ Write(log[k])
    /\ UNCHANGED seen

Sync(n) ==
    /\ seen[n] < Len(log)
    /\ \E m \in (seen[n] + 1)..Len(log) : seen' = [seen EXCEPT ![n] = m]
    /\ UNCHANGED log

Init ==
    /\ log = <<Genesis>>
    /\ seen = [n \in Nodes |-> 1]
    /\ now = 0

Tick == now < MaxTime /\ now' = now + 1 /\ UNCHANGED <<log, seen>>

Next ==
    \/ Tick
    \/ /\ UNCHANGED now
       /\ \/ \E c \in Creds, G \in GrantSets : Grant(c, G) \/ Join(c, G)
          \/ \E c \in Creds, G \in GrantSets, x \in 1..MaxTime : GrantTtl(c, G, x)
          \/ \E c \in Creds \ {Admin0}, G \in {{"admin"}, {"tasks"}} : Forge(c, G)
          \/ \E k \in 1..Len(log) : Ungrant(k) \/ Replay(k)
          \/ \E c \in Creds : Revoke(c)
          \/ \E n \in Nodes : Sync(n)

Spec == Init /\ [][Next]_vars

(***************************************************************************)
(* Properties.                                                             *)
(***************************************************************************)

TypeOK ==
    /\ Len(log) <= MaxLen
    /\ \A i \in 1..Len(log) : log[i] \in Entry
    /\ now \in 0..MaxTime
    /\ seen \in [Nodes -> 1..MaxLen]
    /\ \A n \in Nodes : seen[n] <= Len(log)

\* Grant g reached c on n the way the RFC means: an entry the CA signed, at its own index,
\* that gives c the bit, and no later ungrant of it, and no revoke of c, in n's view.
Earned(n, c, g) ==
    /\ ~\E j \in 1..seen[n] : log[j].kind = "revoke" /\ log[j].subj = c /\ log[j].signer = "ca" /\ log[j].at = j
    /\ \E k \in 1..seen[n] :
        LET e == log[k] IN
        /\ e.kind \in {"grant", "join"} /\ e.subj = c /\ g \in e.bits
        /\ e.signer = "ca" /\ e.at = k /\ (e.exp = 0 \/ e.exp > now)
        /\ ~\E j \in (k + 1)..seen[n] :
               log[j].kind = "ungrant" /\ log[j].ref = e.id /\ log[j].signer = "ca" /\ log[j].at = j

\* 1. Every grant a node holds came from an entry the CA or a delegate signed.
OnlyAuthorsGrant ==
    \A n \in Nodes, c \in Creds :
        Bits(n, c) \subseteq UNION {log[k].bits : k \in {i \in 1..seen[n] :
            log[i].signer = "ca" /\ log[i].subj = c /\ log[i].kind \in {"grant", "join"}}}

\* 2. A call is allowed only for a need the caller earned, or for an admin.
NoEscalation ==
    \A n \in Nodes, c \in Creds, need \in Needs :
        Allowed(n, c, need) => Earned(n, c, need) \/ Earned(n, c, "admin")

\* 3. Some live credential holds admin, on every node, after any entry.
AdminKept ==
    \A n \in Nodes : \E c \in Creds : ~Revoked(n, c) /\ "admin" \in Bits(n, c)

\* 4. A revoked credential is allowed nothing, whatever grants are still in the log.
RevokedHoldsNothing ==
    \A n \in Nodes, c \in Creds, need \in Needs :
        Revoked(n, c) => ~Allowed(n, c, need)

\* 5. A node built before grants allows at most what a new node allows on the same view.
OldNodeNeverMore ==
    \A n \in Nodes, c \in Creds, need \in Needs :
        AllowedOld(n, c, need) => Allowed(n, c, need)

\* 6. An ungrant takes back exactly the grant it names; the others stay.
GrantIsByHash ==
    \A n \in Nodes, c \in Creds, g \in Grants :
        Earned(n, c, g) => g \in Bits(n, c)

\* 7. An entry offered again at another index adds no grant.
ReplayInert ==
    \A n \in Nodes, c \in Creds, g \in Grants :
        g \in Bits(n, c) /\ ~Revoked(n, c) => Earned(n, c, g)

\* 8. A bit a join gave can be taken back without revoking the person: the ungrant of a
\* join is enabled for every join that still holds roles (RevokeRole, reader 6;
\* atlas/rfc/0047, P2, D2). Grants.joinungrant drops it and expects this violated.
JoinBitsRevocable ==
    \A k \in 1..Len(log) :
        (log[k].kind = "join" /\ Applies(log, k) /\ Room /\ "admin" \notin log[k].bits
         /\ \E r \in State(log, log[k].subj).rows : r.id = log[k].id)
        => ENABLED Ungrant(k)
=============================================================================
