---
kind: prd
number: 9
title: Typed decisions a caller can tell from a guess
status: accepted
date: 2026-12-01
public: false
summary: "ahto answers small typed judgements about a state (pick one, rate, yes or no) with probabilities and a confidence, abstains when it is unsure, and logs every call without the state, so a caller can act on a sure answer and route an unsure one elsewhere. RFC 0039 is the design."
---

## Problem

Several places in ahto want a small judgement about a piece of text or JSON: which kind of
change this is, how risky it is, whether it is urgent. The only way to ask was a free-form
agent ask that returns prose. Each caller parsed text, and none could tell a sure answer from
a guess.

## Users

- Code inside ahto that needs a judgement to route work: triage, labelling, escalation.
- People and agents at the CLI, REST, gRPC or MCP who want a typed answer to a question about a state.

## Goals

- A typed question in, a typed answer out: one of up to 255 options, a level on 2 to 10, or yes or no.
- Every answer carries its probabilities and one confidence, computed the same way for every
  provider, so two answers can be compared.
- An answer under the threshold abstains by default, for every provider. A caller who sets
  nothing never gets a guess that reads like a decision.
- Every call is logged with hashes, never the state, and its true outcome can be recorded so
  calibration can be measured later.
- Providers can be swapped behind one interface without changing what callers see.

## Out of scope

- Replacing a deterministic check. A decision informs a choice; it never authorizes one.
- Calibrating the agent provider's probabilities now. That waits on recorded outcomes.
- A human provider. RFC 0039 proposes one; it is not built.

## Success

- Confidence for each answer is the pick's probability (choice and score) or max(p, 1-p) (bool),
  for every provider. Test: `TestAgentConfidenceIsNotCalibrated`.
- With no request threshold, an answer under `decide.threshold` abstains, the agent's too.
- Every response says whether its provider is calibrated.

## Status log

- 2026-12-01: written with the follow-up to #252, which brought the agent provider in line
  with the goals above (study 0043, ADR 0035). The service, providers, log and outcomes were
  built under RFC 0039 in #252.
