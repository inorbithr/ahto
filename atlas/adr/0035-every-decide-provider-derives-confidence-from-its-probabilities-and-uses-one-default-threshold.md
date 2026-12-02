---
kind: adr
number: 35
title: Every decide provider derives confidence from its probabilities and uses one default threshold
status: accepted
date: 2026-12-01
public: false
summary: "The agent provider is no longer asked for a confidence, and one it states is dropped: Settle derives it from the probabilities for every provider. decide.threshold applies to every provider when the request sets none; the request's own threshold still wins and 0 never abstains. The agent stays calibrated: false."
---

## Context

RFC 0039 (PRD 0009) gives every decide answer probabilities and a confidence, and an answer
under the threshold abstains. Two rules made the agent provider, the default one, behave
differently from the rest (study 0043):

- The prompt asked the model for a confidence beside its probabilities, and `Settle` used the
  stated number whenever there was one. The two could disagree: probability 0.75 with a stated
  confidence of 0.65.
- `Server.threshold` returned 0 for an uncalibrated provider unless the request set one. With
  the default provider and no request threshold, nothing ever abstained.

## Decision

- The agent prompt asks only for probabilities. `AgentProvider.Decide` clears `Confidence` and
  `Rated` on every parsed answer. `Settle` then derives confidence for every provider by the
  same rule: the pick's probability for choice and score, `max(p, 1-p)` for bool.
- `Server.threshold(req)` returns the request's threshold, else `decide.threshold` (default
  0.6), for every provider. An explicit 0 never abstains.
- `Calibrated` stays false for the agent, and every response and log row still says so.

## Consequences

- A caller that sets nothing now gets an abstain from the agent under 0.6 where it used to get
  an answer. A caller that wants the old behaviour passes `threshold: 0`.
- One confidence rule for every provider, so answers from different providers compare on the
  same scale, and the threshold judges the numbers the answer carries.
- The agent's confidence is only as good as its probabilities, which are uncalibrated
  estimates. Calibration waits on recorded outcomes (RFC 0039, Limits).
- The rule was written in five places (RFC 0039, `docs/configuration.md`, the proto comments
  and the generated Go SDK, the `ahto decide` help, an earlier RFC status entry). All five now
  say the same thing.

## Alternatives

- Keep the stated confidence and take the smaller of it and the derived one. Rejected: two
  numbers for one answer still need explaining, and the stated one has no source.
- A separate, lower default threshold for the agent. Rejected: one more setting to explain
  while the agent's numbers are not yet measured. A request can set its own.
