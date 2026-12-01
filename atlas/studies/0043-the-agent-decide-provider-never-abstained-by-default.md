---
kind: study
number: 43
title: The agent decide provider never abstained by default
status: done
date: 2026-12-01
public: false
summary: "With the default agent provider and no request threshold, decide never abstained, and the agent's confidence was a second number the model stated beside its probabilities, which could disagree with them. Root cause: Server.threshold returned 0 for an uncalibrated provider, and Settle preferred a stated confidence. Fix: derive confidence from the probabilities and apply decide.threshold to every provider (ADR 0035)."
---

## What broke

As built in #252 (RFC 0039), the `agent` provider, which is the default, behaved differently
from the others in two ways:

1. **No default abstain.** With no `threshold` on the request, an agent answer was never
   withheld, even at p 0.55 on a bool. `decide.threshold` (0.6) applied to the other providers only.
2. **Two numbers for one answer.** The prompt asked the model for a `confidence` beside its
   probabilities, and `Settle` used the stated number when there was one. A bool with
   probability 0.75 and stated confidence 0.65 settled at 0.65. The threshold then judged a
   number that the probabilities did not support.

## Why

- `src/decide/service.go`, before: `threshold(p, req)` returned the request's threshold, else
  `cfg.Threshold` only when `Calibrated(p.Name())`, else 0. The agent is the one uncalibrated
  provider, so its default was 0, which never abstains.
- `src/decide/provider_agent.go`, before: the system prompt's shapes each ended in
  `"confidence": <0 to 1>`, and the parser set `Rated` when the model gave one. `Settle`
  derives a confidence only when `!Rated`.
- The intent was not to over-trust uncalibrated numbers. Skipping the threshold did the
  opposite: every unsure answer came back as an answer.

## Evidence

- Unit test `TestAgentConfidenceIsNotCalibrated` (`src/decide/outcome_test.go`) covers three
  cases. Before the fix, the first two fail: an agent bool at 0.55 answered, and a stated
  confidence of 0.65 beside p 0.75 settled at 0.65. After the fix, all three pass: 0.55
  abstains under the 0.6 default, the stated case settles at 0.75, and a request threshold of
  0 answers.
- Live, after the fix (2026-12-01): a local build with a Haiku agent answered six `--bool`
  decides, and confidence equalled max(p, 1-p) in each: 0.80/0.80, 0.20/0.80, 0.30/0.70,
  0.60/0.60, 0.12/0.88, and 0.20/0.80 with `--threshold 0`. No live answer fell under 0.6, so
  the default abstain is shown by the unit test only.

## Fix chosen

ADR 0035. Confidence comes from the probabilities for every provider: the agent is not asked
for one, and one it states is dropped. `decide.threshold` applies to every provider when the
request sets none. `calibrated: false` stays on the agent's answers.

## Duplicates found

The old threshold rule was written in five places: RFC 0039 (twice, the Confidence text and a
status entry), `docs/configuration.md`, the proto comments with the generated Go SDK and
descriptor, and the `ahto decide` help. All five were updated in the same change.
`docs/commands.md` was already right.

## Not checked

- How well the agent's probabilities match outcomes. That needs recorded outcomes first.
