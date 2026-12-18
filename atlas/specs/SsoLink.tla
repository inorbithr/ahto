------------------------------ MODULE SsoLink -------------------------------
(***************************************************************************)
(* One subject, one live person (RFC 0059, section 5, rules 1 to 3).       *)
(* Modelled on src/p2p/sso.go and snapshot.go: state.link (KindLink),      *)
(* state.suspend and state.lift (KindSuspend, KindLift), KindRevokePerson  *)
(* and KindPerson.                                                         *)
(*                                                                         *)
(*   - A link names a person who is live now and a subject hash. It is     *)
(*     refused while another person that still stands holds the hash.      *)
(*     "Stands" is live or suspended: a suspended person comes back by a   *)
(*     lift, so their account stays theirs (standing in sso.go). A removed *)
(*     person does not count, so the account may link to a new person.     *)
(*   - A person admitted again after a removal is a new person (a new      *)
(*     gen): the old person's links are not theirs.                        *)
(*   - A lift ends a suspension and nothing else: it never brings back a   *)
(*     removed person (state.lift: the person must be suspended under the  *)
(*     admission the lift names). LiftNeverRevives says it.                *)
(*                                                                         *)
(* Abstractions: a person is a slot with a generation; a link row belongs  *)
(* to the generation that made it. One provider; signatures are perfect;   *)
(* the holder set and its rules are in CoSign.tla.                         *)
(***************************************************************************)
EXTENDS Naturals, FiniteSets

CONSTANTS
    Persons,   \* person slots
    Subjects,  \* subject hashes
    MaxGen,    \* the most times a slot is admitted
    Check,     \* TRUE: a link is refused while another standing person holds the hash (the code)
    CheckLift  \* TRUE: a lift needs a suspended person (the code); FALSE: it also takes a removed one

ASSUME MaxGen \in Nat \ {0} /\ Check \in BOOLEAN /\ CheckLift \in BOOLEAN

VARIABLES
    phase,   \* per slot: "none", "live", "susp" or "gone"
    gen,     \* per slot: how many times it was admitted
    links    \* a set of [p, g, s]: person p of generation g is linked to subject s

vars == <<phase, gen, links>>

Init == phase = [p \in Persons |-> "none"] /\ gen = [p \in Persons |-> 0] /\ links = {}

Stands(p) == phase[p] \in {"live", "susp"}

\* The persons, as (slot, generation), that hold subject s and still stand.
Holders(s) == {l.p : l \in {x \in links : x.s = s /\ x.g = gen[x.p] /\ Stands(x.p)}}

Admit(p) ==
    /\ phase[p] \in {"none", "gone"} /\ gen[p] < MaxGen
    /\ phase' = [phase EXCEPT ![p] = "live"] /\ gen' = [gen EXCEPT ![p] = @ + 1]
    /\ UNCHANGED links

Link(p, s) ==
    /\ phase[p] = "live"
    /\ Check => \A q \in Holders(s) : q = p
    /\ links' = links \cup {[p |-> p, g |-> gen[p], s |-> s]}
    /\ UNCHANGED <<phase, gen>>

Suspend(p) == /\ phase[p] = "live" /\ phase' = [phase EXCEPT ![p] = "susp"] /\ UNCHANGED <<gen, links>>
Lift(p)    == /\ (phase[p] = "susp" \/ (~CheckLift /\ phase[p] = "gone"))
              /\ phase' = [phase EXCEPT ![p] = "live"] /\ UNCHANGED <<gen, links>>
Remove(p)  == /\ phase[p] \in {"live", "susp"} /\ phase' = [phase EXCEPT ![p] = "gone"] /\ UNCHANGED <<gen, links>>

Next == \E p \in Persons : Admit(p) \/ Suspend(p) \/ Lift(p) \/ Remove(p) \/ \E s \in Subjects : Link(p, s)

Spec == Init /\ [][Next]_vars

-----------------------------------------------------------------------------
TypeOK ==
    /\ phase \in [Persons -> {"none", "live", "susp", "gone"}]
    /\ gen \in [Persons -> 0..MaxGen]
    /\ links \subseteq [p : Persons, g : 1..MaxGen, s : Subjects]

\* No subject is held by two persons that stand.
OneSubjectOneLivePerson == \A s \in Subjects : Cardinality(Holders(s)) <= 1

\* A removed person's link frees the subject: it can be linked again, by a new person.
RemovedFreesSubject == \A s \in Subjects : \A p \in Persons : phase[p] = "gone" => p \notin Holders(s)

\* A removed person is live again only by an admission, which is a new generation: never by a lift.
LiftNeverRevives == [][\A p \in Persons : (phase[p] = "gone" /\ phase'[p] = "live") => gen'[p] = gen[p] + 1]_vars
=============================================================================
