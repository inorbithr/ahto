---
kind: rfc
number: 39
title: Typed decisions: a state and typed questions in, answers with probabilities out
status: draft
date: 2026-12-01
public: false
summary: "A decide service answers typed questions about a state: pick one of 1 to 255 options, rate on 2 to 10 levels, or say yes or no. Every answer carries probabilities and a confidence, and one under a threshold abstains. Three providers sit behind one interface: a local sidecar over HTTP, a hosted one that is off until it has a key, and the existing agent ask path as fallback and baseline. Every call is logged with hashes, never the state. A decision informs a choice; it never replaces a deterministic security check."
---

# Typed decisions: a state and typed questions in, answers with probabilities out

## Problem

Several places want a small judgement about a piece of text or JSON: which kind of change is
this, how risky is it, is it urgent. Today the only way to ask is a free-form agent ask that
returns prose, so each caller parses text and none can tell a sure answer from a guess. A
small classifier model answers these in tens of milliseconds, with probabilities, but ahto has
no typed way to call one, and no record of what was asked of whom.

Searched before building (2026-12-01): there is no classify, decide, score, triage or router
service in the code. The matches are the egress gate's `decided` callback, the deterministic
severity handling in `src/source/security.go`, and `ResolveModel` in the agent package. Nothing
to fold into this; the agent ask path is reused, not copied.

## Proposal

One service, `ahto.decide.v1.DecideService.Decide`, in `proto/ahto/decide/v1/decide.proto`.
REST, gRPC, MCP, GraphQL and OpenAPI come from the gateway's normal generation.

**Request.** A `state` (text or JSON, at most 64 KiB) and up to 32 named questions. A question
is one of three types:

| Type | Needs | Answer |
|---|---|---|
| `choice` | 1 to 255 distinct options | `choice`, `probabilities` by option, `confidence` |
| `score` | 2 to 10 levels, lowest first | `score` (0-based index into the levels), `probabilities` by index, `confidence` |
| `bool` | nothing | `value`, `probability` of yes, `confidence` |

An unknown type, a bool with options and a choice with levels are refused with
INVALID_ARGUMENT before any provider is called. An optional `threshold` (default
`decide.threshold`, 0.6) makes an answer whose confidence is lower abstain: the pick is empty
and `abstained` is true. A call that abstains still succeeds.

**Providers.** One Go interface in `src/decide`, `Provider{Name; Decide(ctx, Request)}`, and one
validator, `Settle`, that checks every answer against its question for every provider (a choice
is one of the options, a score is in range, probabilities are within 0 and 1, every question is
answered, nothing is unasked). A provider that breaks this is ABORTED, never trusted.

- `local`: a sidecar on this machine, `POST {base_url}/v1/decide`. Request
  `{"state", "questions": {name: {"type", "instructions", "options"}}}`; response
  `{"answers": {name: {"choice"|"score"|"probability", "probabilities", "confidence"}}, "model"}`.
  The contract is fixed. One interpretation: `score` is a 0-based index into the levels, and a
  fraction is rounded. The base URL must be loopback.
- `jev`: TypeSafe Jev through Eden AI, `POST {base_url}/v3/alpha/decisions` with a bearer key
  (docs read 2026-12-01). A choice maps to `choice` with criteria as an option map, a score to
  `score` with criteria as the levels array, and a bool to Eden's `noul` (its yes/no type, an
  answer `{noul: p}` with no confidence). Eden's score is a probability-weighted average, so it
  is rounded to an index. The endpoint is alpha and its shape may change. Off until
  `decide.jev.api_key` (`AHTO_DECIDE_JEV_API_KEY`, a secret shown as a fingerprint) is set.
- `agent`: the existing ask path. It calls `agent.Server.Ask` (the haiku `ask_model`) through a
  two-method interface and reads strict JSON in the sidecar's own response shape, so it shares
  the wire parser with `local`. New in the agent package: `AskModel(name)`, which returns the
  agent's ask model for the row. Each decision made this way also appears as a run. It is the
  fallback and the benchmark baseline. Its probabilities are the model's own words and are less
  calibrated than a classifier's.

**Default.** The default provider is `agent` (haiku): on a 60-item labelled check it was the most accurate of the three candidates (0.87 against 0.58 and 0.40 for two local models), so `local` is opt-in through config and `jev` stays off unless configured. A local model may later serve as a first pass for bool decisions, with low-confidence answers escalated to the agent provider.

**Confidence.** Choice and score confidence is the provider's, or the probability of the pick
when it gives none. A bool has no confidence from Eden, so it is `max(p, 1-p)`: the default
threshold therefore abstains on a near 50/50 bool. The agent provider is never asked for a
confidence and any it states is dropped, so its confidence is always derived this way from its
probabilities (the pick's for a choice or score, `max(p, 1-p)` for a bool). A stated number
beside the probabilities could disagree with them, and the threshold would then judge a number
the probabilities do not support. Test: `TestAgentConfidenceIsNotCalibrated`.

**Threshold.** Every provider abstains under the request's `threshold`, or `decide.threshold`
when the request sets none; 0 never abstains. A caller who sets nothing therefore never gets an
answer below the default that reads like a decision. `calibrated` says how far to trust the
confidence of an answer that clears it.

**Config.** A `decide` section in the same style and validation as `agents`: `provider`
(local, jev, agent), `base_url`, `threshold`, `timeout`, `fallback`, `jev.{api_key,base_url,model}`,
`agent.name`. A change needs a restart.

**Log.** Migration `00008_decisions.sql` adds a `decisions` table in the runs file: id, time,
caller, provider, model, a hash of the sorted question names, a hash of the state, the answers
as JSON, latency in ms, abstained. It is a view of the run table (`Views`), so SQL, the query
engine and the shadow tables read it like runs. `runs.keep` prunes it with the runs. The state
and the question text are never stored.

**CLI.** `ahto decide --choice name=a|b|c --score name=lo|hi --bool name --instructions name=text
[state]`, one gateway call, one line per answer. `withGateway` is the one dial-and-sign-in
helper; `withAgents` now calls it.

## What a decision is not

A decision never replaces a deterministic security check. Egress, permissions and sandbox
admission stay rule-based. These models can be confidently wrong, and published interface
attacks show an input crafted to steer a model. The decide service is for choices where a wrong
answer is cheap and a rule is not expressible: routing, labelling, ordering. Nothing in ahto
calls it from the egress gate, the permission check or sandbox admission, and a caller that
did so would be a bug.

## Threats and what answers them

| Threat | Answer |
|---|---|
| The state leaves the machine without the owner knowing | The hosted provider is off without a key; the fallback is the agent only, opt-in, default none; nothing falls back from the hosted provider and it is never a fallback target |
| An input steers the model (prompt injection in the state) | The state is data in a system prompt that says so, and every answer is validated against its question, so the worst result is a wrong pick among the options asked. Callers use the answer to inform, never to authorize |
| A provider returns a malformed or hostile answer | `Settle` rejects it (ABORTED); a body over 1 MiB is cut off; errors never echo the body |
| The key leaks | Bearer only; redirects are not followed so it is not forwarded; https required unless loopback; the key never appears in an error, log row or settings listing |
| A sidecar URL points off the machine | `decide.base_url` must be loopback; a URL with credentials is refused |
| The log leaks the state | Hash only, and the hash is HMAC-SHA256 under a node-local 32-byte key (`decisions.key`, 0600, beside the runs file), so a guessable state cannot be confirmed without the key. Test: `TestStateHashIsKeyed` |
| A model's stated probability is trusted as a measured one | Each response and row carries `calibrated`: false for the agent provider, true for local and jev. Every provider, the agent too, abstains under `decide.threshold` unless the request sets its own |
| A caller rewrites outcomes of other decisions | `RecordOutcome` is admin-only like `Decide`, validates each value against the logged type, and answers NOT_FOUND for an unknown id |
| The alpha hosted shape changes silently | The jev adapter pins the request and response shape (`TestJevShapeIsPinned`), fails closed (ABORTED on a type or shape mismatch, UNAVAILABLE on a missing answer) and logs unknown field names only |
| A remote or public client spends the owner's key | Refused on a public gateway; with `protocol.allow_remote`, a signed-in person is required, and on a members network identity admits admins only (`decideService` in `adminOnly`, tested for a member and an admin), as for agents |
| A slow provider stalls the gateway | Per-call `decide.timeout`; DEADLINE_EXCEEDED |

## Alternatives considered

- Reuse a free-form ask and parse prose. Rejected: no probabilities, no types, no abstaining.
- Make the hosted provider the default or the fallback. Rejected: the state would leave the
  machine on a failure the owner did not see.
- A second HTTP client for the agent provider. Rejected: the ask path already resolves the
  model, runs the agent and records the run.
- Store the state in the log for replay. Rejected: it is the data the owner keeps local; a hash
  proves a call was made about a state without keeping it.

## Trade-offs

A hash makes a decision auditable but not replayable. Rounding Eden's weighted score loses the
spread, which stays in the probabilities. The agent baseline costs a model call and its
self-reported probabilities are not calibrated (`calibrated` is false), yet it abstains under
the same default threshold as the others, so its answers below it never read as decisions. It
is the default because it was the most
accurate of the candidates on the labelled check, and `RecordOutcome` lets a caller store what
happened so the calibration can be measured later.

## Limits

- The agent provider's probabilities are the model's estimate, not a measured frequency. They
  stay uncalibrated until enough outcomes are recorded to measure them; every response and row
  says so with `calibrated: false`. Treat its confidence as a rough ordering, not a chance.
- The default threshold is one number for every question. A family of questions that needs a
  stricter bar sets `threshold` on the request.

## Human provider (built 2026-12-02)

Built. `decide.provider: human` (or `provider: human` on one call) sends the same typed
questions to a person and returns their reply through the same `Settle`, so a reply that is
not one of the options is an error like any provider's.

The code has no other way to ask a person (the debug probe approval is a different thing: it
approves a probe, it does not carry a question), so `src/decide/provider_human.go` adds a small
`Approver` interface and one real implementation, `CommandApprover`: it runs
`decide.human.command`, writes the request to stdin as JSON and reads
`{"answers": {name: {"choice"|"score"|"value": ..., or "abstain": true}}}` from stdout. What a
person answers with is whatever that command shows them. The provider is on only when a command
is set.

Decided: a call waits `decide.human.timeout` (default 10m, in place of `decide.timeout` for this
provider) and then abstains every question; a cancelled call is an error; a declined or missing
reply abstains. A reply has confidence 1 and `calibrated` is false, because a person's
certainty is not a measured frequency. `Settle` now keeps an abstain a provider already made,
so it holds under a threshold of 0. Public mode refuses the whole service, so it refuses this
provider as it refuses the others, and the command is never run.

The command runs with a short environment (`childenv.Base`, the allow list the agent runs use, so
the gateway's own keys do not reach it) in a process group of its own, so a timeout kills it and
everything it started. Settings that run a program (every `command` and `binary`, and the firecracker `jailer`, `firecracker`, `mkfs`, `kernel`, `rootfs` and `base_dir`, such as `decide.human.command`,
`agents.mcp.servers.<name>.command` and `agents.claude.binary`) follow the secret rule: they are not writable by remote
callers (`Options.WriteSecrets` off), so they are set in the config file or their variable.

### Escalation and the human outcome (built 2026-12-03, issue 379)

Found: `Server.Decide` took one provider name, and `RecordOutcome` was the only way to store
an outcome. Decided: a provider setting (`decide.provider` or `provider` on a call) may be an
order, `agent,human`, with no proto change. The first provider answers all questions; each later
one gets a request with only the questions the one before abstained on, so a person is asked
only what the model could not decide. A name listed twice is refused, and a provider that is off
fails the call as before.

When the later provider is the human one, the person's replies are written as the outcome of
the first provider's decision row, through the same `outcomesJSON` check and `SetOutcome` write
`RecordOutcome` uses (`linkOutcome`). The row keeps the model's answers with their abstains, so
how often the model abstained and what a person then chose can be measured. One row is logged
per call; the response carries that row's `decision_id`, `provider: "agent,human"` and
`calibrated: false`. Public mode and remote-without-a-person are refused first, for the whole
order, so the command is never run.

## Open questions

- The hosted endpoint is alpha and experimental; its shape may change. The adapter fails closed rather than guess.
- Whether `local` should offer a batch call once a caller needs many states at once.

## Decision

Draft. One service, one validator, four providers, a hash-only log, and the rule that a
decision informs and never authorizes.

## Status log

- 2026-12-01: opened. Built: proto, `src/decide` with local, jev and agent providers, the
  `decide` settings, migration 00008 and the `decisions` view, `ahto decide`, docs. Tests:
  provider mapping for local and jev, abstain, validation, a log row without raw state, jev
  refused without a key, timeout, agent fallback, and the decisions table with prune. They
  fail before (the package does not exist) and pass after.
- 2026-12-01: added the keyed state hash, `calibrated` (false for the agent), `RecordOutcome` (REST `POST /v1/decide/{decision_id}/outcome`, MCP
  `decide_record_outcome`, `ahto decide --outcome`), migration 00009 (`calibrated`, `outcomes`,
  `outcome_at`) and the pinned, fail-closed jev adapter. Tests: keyed hash, agent not
  calibrated, outcome round trip and validation, jev shape with a fake server.
- 2026-12-01: the agent's confidence is always derived from its probabilities (the prompt no
  longer asks for a confidence and a stated one is dropped), and `decide.threshold` applies to
  every provider when the request sets none. Added Limits and the proposed human provider.
  Tests: an agent bool at 0.55 abstains under the 0.6 default; p 0.75 with a stated 0.65 gives
  0.75; a request threshold of 0 answers. PRD 0009, ADR 0035, study 0043.
- 2026-12-02: built the human provider: `Approver`, `CommandApprover`, `decide.human.command`
  and `decide.human.timeout`, abstain on timeout, `Settle` keeps a provider's abstain. Tests:
  a fake approver answering yes and no, a timeout that abstains under threshold 0, a cancel,
  public mode refusing human like local, jev and agent, and the command approver end to end.
  They fail before (the types do not exist) and pass after.
- 2026-12-02: the command gets a short environment and its own process group; settings that
  name a program to run are write-locked like secrets for remote callers. Tests: the
  environment, a grandchild dead after the timeout, and the settings refusal. Later the lock also
  covers `binary` settings and the firecracker block's program and image paths, and one `procgroup.Kill` serves the agent, the MCP servers and this command.
- 2026-12-03: built the provider order (`agent,human`) and the human outcome link. Tests:
  the person is asked only kind and risk when the agent is sure of urgent, the reply is the
  outcome of the agent's row, a sure agent never asks, a duplicate is refused, public mode
  refuses the order. They fail before (the order is an unknown provider) and pass after.
- 2026-12-03: issue 416. The `provider` comments in decide.proto still listed one name; they
  now state the order (first answers all, each later one gets what the one before abstained on)
  and the generated Go and descriptor were regenerated. docs/configuration.md already said so.
- Not built: a batch call, a decision cache, any caller inside ahto.
