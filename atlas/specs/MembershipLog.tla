--------------------------- MODULE MembershipLog ---------------------------
(***************************************************************************)
(* The membership log of a network (RFC 0008, RFC 0014) and the gater that *)
(* follows it, as src/p2p does it today (RFC 0036). Modelled on:           *)
(*                                                                         *)
(*   members.go  Log.append, check, apply, Merge: an append-only log in    *)
(*               which every entry names its predecessor's hash;           *)
(*   sync.go     exchange: heads first, then what the other side lacks,    *)
(*               overlapping by one entry so a fork shows;                 *)
(*   node.go     saveLog, ReloadLog, changed, enforce and the tick;        *)
(*   gater.go    Policy.Allowed;                                           *)
(*   cli         `ahto p2p admit|revoke|delegate`, which signs an entry    *)
(*               into the log file on disk, not into the running node.     *)
(*                                                                         *)
(* Abstractions:                                                           *)
(*   - A hash is perfect: entry i of two sequences is "the same entry" iff *)
(*     the two prefixes up to i are equal (the hash covers Prev).          *)
(*   - Signatures are perfect: nobody signs with a key they do not hold,   *)
(*     so every entry in flight was checked by some log when it was added. *)
(*   - Time is not modelled: no expiry (Member.Live's clock), no 30 s      *)
(*     tick length. The tick is weak fairness on Enforce.                  *)
(*   - One sync is one step: both sides take the other's head, append,     *)
(*     save and report at once. The code appends entry by entry under the  *)
(*     log's lock, so a sync that interleaves with another can only skip   *)
(*     entries it already has.                                             *)
(*   - Roles, names, the network id, the disabled list and the v2 log      *)
(*     (which the gater asks first when the node follows one) are left    *)
(*     out.                                                                *)
(***************************************************************************)
EXTENDS Naturals, Sequences, FiniteSets, TLC, Common

CONSTANTS
    Nodes,      \* nodes of the network, each with a log in memory and a log file on disk
    Peers,      \* peers that ask to connect
    Delegates,  \* admin keys the CA may delegate to
    CA,         \* the network's CA key, named in every node's config and in the genesis
    Bootstrap,  \* peers the config lists; let in only while the log does not name them
    MaxLen      \* the longest log, genesis included

ASSUME CA \notin Delegates /\ Bootstrap \subseteq Peers /\ MaxLen \in Nat \ {0}

Keys == {CA} \cup Delegates

Genesis == [act |-> "genesis", subj |-> CA, by |-> CA]

\* Every entry an admin tool can sign. Whether it may go next is Valid's job.
Entries ==
    {Genesis}
    \cup [act : {"admit", "revoke"}, subj : Peers, by : Keys]
    \cup [act : {"delegate", "undelegate"}, subj : Delegates, by : {CA}]

VARIABLES
    log,        \* log[n]: node n's log in memory (Node.log)
    file,       \* file[n]: node n's log file, where the admin tool signs (Settings.LogPath)
    saved,      \* saved[n]: how long the log was when node n last wrote its file (Node.saved)
    conn,       \* conn[n]: the peers node n is connected to
    pending,    \* pending[n]: node n's log grew since its last enforce
    silentSync, \* a sync ended without an error on either side and left the two logs forked
    quietFork,  \* a sync met a fork and neither side reported ErrFork (an incident)
    fileDrop    \* saveLog overwrote a log file whose entries the node did not take

vars == <<log, file, saved, conn, pending, silentSync, quietFork, fileDrop>>

-----------------------------------------------------------------------------
\* Sequences.

Max(S) == CHOOSE x \in S : \A y \in S : y <= x
Min2(x, y) == IF x < y THEN x ELSE y

\* The index of the last entry of l about subj whose action is in A; 0 when none.
LastAbout(l, subj, A) ==
    LET I == {i \in 1..Len(l) : l[i].subj = subj /\ l[i].act \in A}
    IN  IF I = {} THEN 0 ELSE Max(I)

-----------------------------------------------------------------------------
\* What a log holds (Log.apply).

\* l.admins: the CA, and every key whose last delegation in l is a delegate.
IsAdmin(l, k) ==
    \/ k = CA
    \/ LET i == LastAbout(l, k, {"delegate", "undelegate"})
       IN  i > 0 /\ l[i].act = "delegate"

\* l.members[p] exists: some admit or revoke names p.
Named(l, p) == LastAbout(l, p, {"admit", "revoke"}) > 0

\* Member.Live without the clock: p's last admit or revoke is an admit.
Live(l, p) ==
    LET i == LastAbout(l, p, {"admit", "revoke"})
    IN  i > 0 /\ l[i].act = "admit"

\* Log.check for e as the entry after l. Network, time, prev, peer id and signature
\* checks are implied by the abstractions above.
Valid(l, e) ==
    CASE e.act = "genesis"                   -> Len(l) = 0 /\ e = Genesis
      [] e.act \in {"admit", "revoke"}       -> Len(l) > 0 /\ IsAdmin(l, e.by)
      [] e.act \in {"delegate", "undelegate"} -> Len(l) > 0 /\ e.by = CA /\ e.subj # CA

-----------------------------------------------------------------------------
\* The gater (Policy.Allowed) and what it should mean.

\* The code: a peer the log names is let in while its member is live; a peer it does not
\* name only if the config lists it as a bootstrap peer.
Allowed(l, p) == IF Named(l, p) THEN Live(l, p) ELSE p \in Bootstrap

\* The rule, stated independently of the code: the log admits p and holds no later revoke
\* of p, or the log does not name p at all and p is a bootstrap peer.
Entitled(l, p) ==
    \/ \E i \in 1..Len(l) :
          /\ l[i].act = "admit" /\ l[i].subj = p
          /\ \A j \in (i + 1)..Len(l) : ~(l[j].act = "revoke" /\ l[j].subj = p)
    \/ p \in Bootstrap /\ \A i \in 1..Len(l) : l[i].subj # p

-----------------------------------------------------------------------------
\* Log.append of entry i of s, whose prefix s[1..i-1] travels as its Prev hash.
\* The result is "same", "add", or the error: "fork" (ErrFork), "bad" (ErrBadEntry),
\* "div" (ErrDiverged) or "gap" (ErrGap).
AppendOf(l, s, i) ==
    IF i <= Len(l) THEN
        IF SubSeq(l, 1, i) = SubSeq(s, 1, i) THEN "same"
        \* On our branch (it chains on our entry i - 1) our own timeline decides (classify):
        \* an admin there signed a second history, anyone else is junk. On another branch our
        \* timeline says nothing of the signer, so the entry only says "div" (ErrDiverged).
        ELSE IF SubSeq(s, 1, i - 1) # SubSeq(l, 1, i - 1) THEN "div"
        ELSE IF IsAdmin(SubSeq(l, 1, i - 1), s[i].by) THEN "fork"
        ELSE "bad"
    ELSE IF i > Len(l) + 1 THEN "gap"
    ELSE IF SubSeq(s, 1, i - 1) # l THEN "bad"     \* Prev does not match
    ELSE IF Valid(l, s[i]) THEN "add"
    ELSE "bad"

\* Log.Merge of s[i..] into l, and the receiving loop of exchange: append in order, stop
\* at the first error.
RECURSIVE MergeFrom(_, _, _, _)
MergeFrom(l, s, i, added) ==
    IF i > Len(s) THEN [log |-> l, err |-> "none", added |-> added]
    ELSE LET k == AppendOf(l, s, i) IN
         CASE k = "same" -> MergeFrom(l, s, i + 1, added)
           [] k = "add"  -> MergeFrom(Append(l, s[i]), s, i + 1, added + 1)
           [] OTHER      -> [log |-> l, err |-> k, added |-> added]

\* exchange's send rule: the other side is shorter, or as long with another head.
Sends(s, r) == Len(s) > Len(r) \/ (Len(s) = Len(r) /\ Len(s) > 0 /\ s # r)

\* The walk back after "div" (Node.walkBack): r syncs again announcing a shorter log, so the
\* sender starts further back, until the entry where the branches part chains on r's own.
\* The sender, old or new, sends from the entry before the announced length, so the walk
\* needs no new protocol. Its end is a pass from the genesis; the common entries are "same".
Walk(r, s, first) == MergeFrom(r, s, 1, 0)

\* The same without the walk back, for MembershipLog.nowalk.cfg.
NoWalk(r, s, first) == first

\* What r makes of what s sends: everything from r's last index (Since(their.Len - 1)).
Recv(r, s) ==
    IF Sends(s, r)
    THEN LET first == MergeFrom(r, s, Max({Len(r), 1}), 0)
         IN IF first.err = "div" THEN Walk(r, s, first) ELSE first
    ELSE [log |-> r, err |-> "none", added |-> 0]

\* Node.saveLog: when the log grew since the last write, take in the file first, ignoring
\* any error, then write the log over the file.
SaveLog(l, f, s) ==
    IF Len(l) = s THEN [log |-> l, file |-> f, saved |-> s, drop |-> FALSE]
    ELSE LET m == MergeFrom(l, f, 1, 0)
         IN  [log |-> m.log, file |-> m.log, saved |-> Len(m.log),
              drop |-> ~IsPrefix(f, m.log)]

-----------------------------------------------------------------------------
Init ==
    /\ log = [n \in Nodes |-> <<Genesis>>]
    /\ file = [n \in Nodes |-> <<Genesis>>]
    /\ saved = [n \in Nodes |-> 1]
    /\ conn = [n \in Nodes |-> {}]
    /\ pending = [n \in Nodes |-> FALSE]
    /\ silentSync = FALSE
    /\ quietFork = FALSE
    /\ fileDrop = FALSE

\* An admin signs e into node n's log file (p2pSign: open the file, Log.Add, Save). Log.Add
\* runs the same check, so a key that is not an admin in that file signs nothing.
Sign(n, e) ==
    /\ Len(file[n]) < MaxLen
    /\ Valid(file[n], e)
    /\ file' = [file EXCEPT ![n] = Append(@, e)]
    /\ UNCHANGED <<log, saved, conn, pending, silentSync, quietFork, fileDrop>>

\* SIGHUP: ReloadLog merges the file into the log; an error is logged, nothing is lost.
Reload(n) ==
    LET m == MergeFrom(log[n], file[n], 1, 0) IN
    /\ m.added > 0
    /\ log' = [log EXCEPT ![n] = m.log]
    /\ pending' = [pending EXCEPT ![n] = TRUE]
    /\ UNCHANGED <<file, saved, conn, silentSync, quietFork, fileDrop>>

\* exchange between a and b, then saveLog on both sides. A side that took entries runs
\* changed(), which enforces at once; modelled as pending, which Enforce clears.
Sync(a, b) ==
    /\ a # b
    /\ Sends(log[a], log[b]) \/ Sends(log[b], log[a])
    /\ LET ra == Recv(log[a], log[b])
           rb == Recv(log[b], log[a])
           sa == SaveLog(ra.log, file[a], saved[a])
           sb == SaveLog(rb.log, file[b], saved[b])
       IN  /\ log' = [log EXCEPT ![a] = sa.log, ![b] = sb.log]
           /\ file' = [file EXCEPT ![a] = sa.file, ![b] = sb.file]
           /\ saved' = [saved EXCEPT ![a] = sa.saved, ![b] = sb.saved]
           /\ pending' = [pending EXCEPT ![a] = @ \/ Len(sa.log) > Len(log[a]),
                                         ![b] = @ \/ Len(sb.log) > Len(log[b])]
           /\ silentSync' = (silentSync \/ (ra.err = "none" /\ rb.err = "none"
                                             /\ ~Comparable(ra.log, rb.log)))
           /\ quietFork' = (quietFork \/ (~Comparable(log[a], log[b])
                                           /\ ra.err # "fork" /\ rb.err # "fork"))
           /\ fileDrop' = (fileDrop \/ sa.drop \/ sb.drop)
    /\ UNCHANGED conn

\* The gater on a dial or an inbound connection (InterceptPeerDial, InterceptSecured).
Connect(n, p) ==
    /\ p \notin conn[n]
    /\ Allowed(log[n], p)
    /\ conn' = [conn EXCEPT ![n] = @ \cup {p}]
    /\ UNCHANGED <<log, file, saved, pending, silentSync, quietFork, fileDrop>>

\* Node.enforce, from changed() or the tick: close every peer the log no longer allows.
Enforce(n) ==
    /\ pending[n]
    /\ conn' = [conn EXCEPT ![n] = {p \in @ : Allowed(log[n], p)}]
    /\ pending' = [pending EXCEPT ![n] = FALSE]
    /\ UNCHANGED <<log, file, saved, silentSync, quietFork, fileDrop>>

Next ==
    \/ \E n \in Nodes, e \in Entries : Sign(n, e)
    \/ \E n \in Nodes : Reload(n) \/ Enforce(n)
    \/ \E a, b \in Nodes : Sync(a, b)
    \/ \E n \in Nodes, p \in Peers : Connect(n, p)

\* The tick (EnforceEvery) makes Enforce weakly fair.
Spec == Init /\ [][Next]_vars /\ \A n \in Nodes : WF_vars(Enforce(n))

-----------------------------------------------------------------------------
\* Properties the code keeps. MembershipLog.cfg checks them all.

TypeOK ==
    /\ \A n \in Nodes :
          /\ log[n] \in Seq(Entries) /\ file[n] \in Seq(Entries)
          /\ saved[n] \in 1..MaxLen /\ conn[n] \subseteq Peers
          /\ pending[n] \in BOOLEAN
    /\ {silentSync, quietFork, fileDrop} \subseteq BOOLEAN

\* (b) Every entry of every copy is signed by the CA, or by a key the CA delegated in the
\* entries before it; only the CA delegates; the genesis is first and only first.
SignedByAdmin ==
    \A r \in {log[n] : n \in Nodes} \cup {file[n] : n \in Nodes} :
        /\ Len(r) > 0 /\ r[1] = Genesis
        /\ \A i \in 2..Len(r) :
              /\ r[i].act # "genesis"
              /\ r[i].act \in {"delegate", "undelegate"} => r[i].by = CA
              /\ r[i].by = CA \/ DelegatedAt(r, r[i].by, i)

\* (a) A node is connected to a peer only while its own log entitles that peer, or while
\* an enforce is due after the log grew.
GaterAdmission ==
    \A n \in Nodes : \A p \in conn[n] : Entitled(log[n], p) \/ pending[n]

\* (c) A sync that both sides report as clean never leaves the two logs forked.
NoSilentSync == ~silentSync

\* A peer the log stops entitling is disconnected, unless a later entry entitles it again.
RevokeTakesEffect ==
    \A n \in Nodes, p \in Peers :
        (p \in conn[n] /\ ~Entitled(log[n], p)) ~> (p \notin conn[n] \/ Entitled(log[n], p))

-----------------------------------------------------------------------------
\* Windows the code leaves open. Each has a cfg that expects TLC to show it violated
\* (RFC 0036, "What the first spec found").

\* A revoke reaches a node only when it syncs: until then the node still serves the peer.
RevokedEverywhereAtOnce ==
    \A n, m \in Nodes : \A p \in conn[n] :
        IsPrefix(log[n], log[m]) => Entitled(log[m], p)

\* Two admins signing into different copies fork the log for good; sync reports it and
\* nothing merges it.
NoFork == \A n, m \in Nodes : Comparable(log[n], log[m])

\* An entry an admin signed into a node's file is never dropped without an error.
NoSilentFileDrop == ~fileDrop

\* Every sync that meets a fork reports ErrFork, an incident, on at least one side. An entry
\* that chains on the receiver's log is classified by whether its signer was an admin at that
\* index in the receiver's own log (v2 asks the same); one that chains elsewhere is only
\* "div", and the walk back brings the first divergent entry to the receiver as one that
\* chains on its own. MembershipLog.nowalk.cfg shows the fork stays quiet without the walk.
\* A stranger's entry on our branch is a bad entry, so no stranger can make a node log an incident.
ForksAlwaysIncident == ~quietFork

\* For forkclass: one node holds a longest log at a time (a fork needs one side longer), and
\* the two nodes are interchangeable, and no entry revokes, which together keep the run inside CI's limit.
OneLongest == Cardinality({n \in Nodes : Len(log[n]) = MaxLen}) <= 1
NodeSym == Permutations(Nodes)
\* Revoking a peer plays no part in how a fork is classed, so forkclass leaves it out.
NoRevoke == \A n \in Nodes : \A i \in 1..Len(log[n]) : log[n][i].act # "revoke"

\* A state constraint for the cfgs that check the log alone: no peer connects, which keeps
\* the longer logs those cfgs need inside a minute.
LogsOnly == \A n \in Nodes : conn[n] = {}
=============================================================================
