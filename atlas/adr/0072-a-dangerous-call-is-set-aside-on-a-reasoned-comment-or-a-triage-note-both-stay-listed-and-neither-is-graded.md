---
kind: adr
number: 72
title: A dangerous call is set aside on a reasoned comment or a triage note, both stay listed and neither is graded
status: accepted
date: 2026-12-09
public: false
summary: "A dangerous call is set aside as suppressed_in_code on the author's reasoned linter comment, or as reviewed on an ahto-scan note after a per-call triage. Both stay listed with the reason and neither is graded. Set-aside stays allowed for high severity; showing such a finding in the default list is follow-up #1405."
---

## Context

Issue #1389 (PR #1392): ahto's own security page graded C on findings that were false positives or calls its authors had already judged (study 0036). The 44 of 48 go-exec-variable hits carry a reasoned `//nolint:gosec // why`. Counting them again makes the grade say nothing; hiding them makes the page say less than the code does.

## Decision

- A Go hit with `//nolint:gosec` and a reason after `//` or `--` is set aside as `suppressed_in_code` (`query.AsideSuppressedInCode`). A bare `//nolint:gosec` does not count.
- A hit with `ahto-scan: reviewed <reason>` in a comment on the line, or on a comment-only line above, is set aside as `reviewed` (`query.AsideReviewed`), in any language. It is added after a per-call triage.
- Both are listed with the reason on request (the aside list) and are out of the counts and the grade. They are named differently on purpose: the first is the author's claim read from a linter comment, the second is a triage result.
- Set-aside is not refused for high severity. The rule is the same for every dangerous-call rule. The supervisor's view, kept here: such a finding is shown with its reason even in the default list. That needs a filter change in the posture list, the CLI and the UI, which is more than a few lines, so it is follow-up #1405 and is not in #1392.

## Alternatives rejected

- Count them anyway: the grade keeps blaming calls whose author gave a reason.
- Hide them: nothing tells a reader the call exists.
- Refuse set-aside for high severity: no rule says which severity is too high, and a refusal makes a reasoned comment pointless on the rules that matter most. The cost is below.

## Consequences

- A repository's author can lower their own count with comments, on any rule, including high severity (for example TLS verification turned off). That is why the reason must be visible (#1401) and why the two states have different names. Until #1405 lands, a high-severity set-aside finding is visible only in the aside list.
- 2026-12-09 (#1405): built. `Finding.ShownAside` (src/query/analysis.go) puts a `suppressed_in_code` or `reviewed` call of severity high or critical in the default list too (gateway findings list, stream and CLI), with its aside kind and reason; lower severities and path-based asides (tests, tooling) keep the old behaviour. Counts and grade are unchanged: the call is still not graded. Tests: TestHighAsideShownByDefault (src/query), TestAsideReason (src/source), TestFindingRowShowsHighAside (cli). The web app's default view should show these rows with the `aside` and `aside_reason` fields (UI session).
- The go-math-rand-secret rule needs a `rand.X(` call with a secret-like name on the same line in a file that imports math/rand. It misses an aliased import (for example `mrand.Int`), and it can flag crypto/rand when a file imports both. A math/rand flow over several lines is not seen.
- Tests: TestReasonedNolint, TestReviewedNote, TestMathRandNeedsASecret in src/secscan/secscan_test.go.
- 2026-12-10 (#1425): `GetPostureResponse.aside_by_reason` (field 25, repeated Facet, value = `Finding.aside`: `tests`, `examples`, `tooling`, `vendored`, `suppressed_in_code` or `reviewed`) is the one source of the set-aside counts by reason; `aside` (field 19) is unchanged in meaning (every set-aside finding, all reasons, 60 on the demo) and only its comment was wrong (it named tests, examples and generator folders alone). The CLI posture prints the split. Test: TestPostureAsideByReason and TestAsideReason (src/source) pin each count to ListFindings aside=true grouped by aside. The web app shows the total and each reason from this field (UI session).
- 2026-12-10 (#1470): `GetPostureResponse` gained `graded_findings` (26), `graded_by_severity` (27) and `graded_fixable` (28), the findings without the dangerous calls. They use `query.GradedKinds` (src/query/commitvuln.go) through `FindingFilter.KeepKind`, the rule `ListFindings` applies to a kinds filter (src/source/posture.go), so they equal that call's total, severities and fixable. `findings`, `by_severity` and `fixable` keep their meaning (dangerous calls included) and their comments now say so. Found: on the demo the Home headline read 237 and its bar 2,530 because `by_severity` held 2,293 dangerous calls. Test: TestPostureGraded (src/source) on a repository with a secret and two dangerous calls (findings 3, graded 1) and one without (1 and 1). A VEX-covered finding is still in graded_findings, as in the list; the grade itself skips it.
- 2026-12-11 (#1470, review hold): one rule for graded kinds. `GradedKinds` is derived from `Kinds` minus `dangerous_call`, and `IsGradedKind` (src/query/commitvuln.go) is what `Finding.Graded`, `Grade` and `ShownAside` read. `ShownAside` now answers true for a dangerous call only: a graded kind set aside is never in the default list (the scan already overwrites a secret's aside with its path reason, and a dependency's aside is path-based), so `graded_findings` cannot differ from the default list's graded count. Found by the read: the fixture was one secret, so graded_fixable, the severity split and set-aside handling were unproven. Tests: TestGradedKindsOneRule (src/query, every kind against every aside) and TestPostureGradedMixed (src/source: two fixable dependencies of high and critical severity, a secret, a dependency and a secret set aside in testdata, a dangerous call in a test file, a suppressed high call, compared with ListFindings). A finding with no kind is no longer graded (the posture case table now names its kind).
