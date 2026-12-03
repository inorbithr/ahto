------------------------------ MODULE Common --------------------------------
(***************************************************************************)
(* Operators two or more specs share (RFC 0036). A spec EXTENDS it;        *)
(* spec-check copies every .tla into its work directory, and a module with *)
(* no cfg is not run on its own.                                           *)
(*                                                                         *)
(* IsPrefix and Comparable were in MembershipLog; DelegatedAt was in its   *)
(* SignedByAdmin block. LogV2 needs the same three.                        *)
(***************************************************************************)
EXTENDS Naturals, Sequences

IsPrefix(s, t) == Len(s) <= Len(t) /\ SubSeq(t, 1, Len(s)) = s

Comparable(s, t) == IsPrefix(s, t) \/ IsPrefix(t, s)

\* Key k was delegated at entry i of r: a delegation of k before i, and no undelegation
\* of k between it and i. Stated without IsAdmin and Valid, so a change to them shows.
DelegatedAt(r, k, i) ==
    \E j \in 1..(i - 1) :
        /\ r[j].act = "delegate" /\ r[j].subj = k
        /\ \A m \in (j + 1)..(i - 1) : ~(r[m].act = "undelegate" /\ r[m].subj = k)
=============================================================================
