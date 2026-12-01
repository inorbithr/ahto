# Formal specs

This page says when a change needs a TLA+ spec, how to check one, how to read what TLC
reports, and how to turn a counterexample into a Go test. The specs live in `atlas/specs/`;
RFC 0036 is the decision behind them.

```sh
mise run spec:check                     # every spec, every cfg
mise run spec:check MembershipLog       # one spec
mise run spec:check MembershipLog.file  # one cfg
scripts/spec-check.sh -v MembershipLog  # with TLC's full output
```

The check is opt-in: `check`, `ci`, `test` and the CI workflow do not run it. It needs Java 11
or newer. The first run fetches TLC's `tla2tools.jar` (v1.7.4), checks its SHA-256 and keeps
it in your cache directory (`~/Library/Caches/ahto/tla` on macOS,
`$XDG_CACHE_HOME/ahto/tla` elsewhere); nothing is written into the repository.

## When to write a spec

Write or change a spec when a change adds or alters what nodes send each other, or what a
node decides from it: the membership log and its sync, the gater, invites and joins, leases,
co-signing, dispatch, or what a node shares. Write it with the RFC, before the code, and name
each property in the RFC's text. A pull request that changes a protocol's behaviour changes
its spec in the same PR and shows the `spec:check` output.

A spec states what must always hold (an invariant, such as "a node is connected only to
peers its log admits") and, where it matters, what must eventually happen (a revoked peer is
disconnected). Keep the constants small: two nodes, one peer and a log of three entries find
the interleavings that matter and finish in seconds.

## The files

| File | What it holds |
| --- | --- |
| `<Name>.tla` | The module: constants, state, one action per Go function it models, and the properties. |
| `<Name>.cfg` | The constants and the properties the code keeps. TLC must find no error. |
| `<Name>.<case>.cfg` | Another set of constants, or a window: a property the code does not keep. |

A window cfg starts with `\* expect: violated <Property>`; it passes only when TLC breaks
exactly that property. The windows record what the code leaves open on purpose or has not
closed yet. Closing one makes its cfg fail, so the spec changes with the code.

| Spec | Runs | What it models |
| --- | --- | --- |
| `MembershipLog` | 2 kept, 4 windows, under a minute | The v1 membership log, its sync and log file, and the gater (RFC 0036). |

## Reading a trace

When a property fails, TLC prints the shortest behaviour that reaches the bad state, one
state per step:

```text
Error: Invariant GaterAdmission is violated.
Error: The behavior up to this point is:
State 1: <Initial predicate>
/\ log = (n1 :> <<[act |-> "genesis", subj |-> ca, by |-> ca]>> @@ n2 :> ...)
/\ conn = (n1 :> {} @@ n2 :> {})
State 2: <Sign line 172, col 5 to line 175, col 79 of module MembershipLog>
/\ file = (n1 :> <<[act |-> "genesis", ...], [act |-> "revoke", subj |-> p1, by |-> ca]>> @@ ...)
State 3: <Reload line 180, ...>
State 4: <Enforce line 215, ...>
State 5: <Connect line 208, ...>
/\ conn = (n1 :> {p1} @@ n2 :> {})
```

- The first line names the property. "Temporal properties were violated" means a liveness
  property: the trace then ends in a loop ("Back to state N") that can repeat for ever
  without the good thing happening.
- Each `State N` names the action that led to it and where it is in the module. The action
  is the Go function to look at.
- The `/\ var = ...` lines are every variable after that step. A function prints as
  `n1 :> x @@ n2 :> y`: the value `x` for `n1` and `y` for `n2`. `<< ... >>` is a sequence,
  `[act |-> ...]` a record.
- Compare each state with the one before: only the variables the action changed differ.

The trace above is from a gater that ignored revocations: the CA signs a revoke of `p1`
into `n1`'s log file, `n1` reloads it and enforces, and `p1` can still connect to `n1`.

## From a trace to a Go test

Every counterexample TLC finds against a kept property becomes a Go test, unless one
already covers it:

1. Write the trace as steps of the real code: each action is the Go function its comment
   names (`Sign` is `p2pSign` in the CLI writing into the log file, `Reload` is the reload on
   SIGHUP, `Enforce` is `Node.enforce`, `Connect` is the gater).
2. Build the starting state with the test helpers of the package (`testCA`, `admit` and
   `randomID` in `src/p2p/members_test.go`) and drive the steps in the trace's order.
3. Assert the property at the state where TLC broke it.
4. Break the code the way the trace suggests and see the test fail, then restore it.

For the trace above, `TestPolicyLogDecides` already asserts that a revoked peer is refused.
`SignedByAdmin` had no test for a key the CA delegated, so `TestDelegatedKeySigns` covers it.

Each kept property of `MembershipLog` was shown to fail when the rule behind it is broken:

| Change to the spec | Caught by |
| --- | --- |
| The gater admits a named peer without checking it is live | `GaterAdmission` (exit 12) |
| An entry is valid without an admin's signature | `SignedByAdmin` (exit 12) |
| A sync reports a fork as nothing new | `NoSilentSync` (exit 12) |
| No fairness on `Enforce` (the tick never comes) | `RevokeTakesEffect` (exit 13) |

## What TLC does not tell you

TLC checks every state of the model at the cfg's constants. A pass says no bug exists in
that model at that size; it is not a proof for every size, and it says nothing about code the
spec does not model. The spec abstracts signatures, hashes, time and the network. Keep the
Go tests that run the real code, such as the lease model in `src/p2p/authority`.
