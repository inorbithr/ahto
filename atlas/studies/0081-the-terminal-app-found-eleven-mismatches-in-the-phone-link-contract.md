---
kind: study
number: 81
title: The terminal app found eleven mismatches between RFC 0052, phonelink.proto and the phone link code
status: built
date: 2026-12-12
public: true
summary: "The terminal app's check of its PhoneAnswer verifier found eleven places where RFC 0052, phonelink.proto and src/p2p/phonelink.go disagreed; each is settled with no renumbered field, one wire addition (PublishItemsResponse.refused), and the app's fixed answer vector is pinned in a test."
---

# What was asked

The terminal app checked its verifier of `PhoneAnswer` against RFC 0052, `phonelink.proto` and
`src/p2p/phonelink.go` and reported eleven disagreements (PRD 0013, RFC 0052, ADR 0008). Settle
each so the three agree.

# What was found

Eleven mismatches, listed below with the decision for each (the same table is in the RFC's "Term
review, 2026-12-12" section). The review was run 2026-12-12 against the three texts on main.
Compat: no field number is renumbered or reused and no enum value is renamed; a phone build
that parses today's proto (TestFlight 1.0.8) still parses.

| # | Mismatch | Decision | Compat |
| --- | --- | --- | --- |
| 1 | RFC said a detail carries sections and answers | Proto and code were right (`item_id`, `hash`, `canonical`, `expires_at`); RFC text changed | none, text only |
| 2 | `model_request` against the app's `held_model_request` and five more kinds | The kind is opaque: the app owns the list, ahto never reads one; RFC and proto comment say so | none, text only |
| 3 | `open_on_mac` against the app's `focus` | `focus`, an app-owned string carried unread; RFC follows the app | none, text only |
| 4 | Edit text "in the detail path" against `PhoneAnswer.edit` | Proto and code were right (`edit`, at most 64 KiB, covered by `edit_sha256`); RFC changed | none, text only |
| 5 | Enum names and reasons | Proto names are right; a reason is any snake case word (at most 64 bytes) or empty, checked in `ResolveAnswer` and `PublishDetail` | stricter reason check; no phone sends a non-snake reason |
| 6 | Control characters "shown escaped"; JSON escapes | The app removes control and bidirectional characters before it hashes `canonical`; the signed message has only ASCII identifiers, hashes and base64url, and the parser refuses a backslash | stricter than before; no phone signs an escape |
| 7 | Units | `since` and `deadline` are Timestamps; every other time (`expires_at`, `signed_at`) is Unix milliseconds | none, text only |
| 8 | One row over 1 KiB refused the whole publish | Only that row is refused: the rest is applied, `PublishItemsResponse.refused` (field 3, `RefusedItem`, reason `too_large`) names it, and an older row with that id is removed | additive field on the app's hop; unknown fields are skipped |
| 9 | `has_detail` required for `detail_get` | Kept and written down: a `detail_get` without it is refused at the gateway | none |
| 10 | `PhoneHello.epoch` missing from the names table | Added to the table | none, text only |
| 11 | Pin the app's fixed answer vector | `TestPhoneAnswerTermVector` checks `VerifyPhoneAnswer` and `DomainDigest` against it; no per-item hash on `PhoneItem` | none |

# Decision

Treat the proto and the code as the reference where the phone already ships them (items 1, 4, 5),
follow the terminal app where the field is the app's own (items 2, 3, 6), and change code only
for items 5 and 8. Rejected for item 8: keeping the whole-publish refusal (one long row would
drop every other row on the phone).

# What was built

- `src/p2p/phonelink.go`: a row over 1 KiB is refused alone; `ResolveAnswer` and `PublishDetail`
  check the snake case form. `proto/ahto/p2p/v1/phonelink.proto` gains `refused = 3`; generated
  files are regenerated (`mise run proto`).
- RFC 0052: the "Term review, 2026-12-12" section and corrected text.
- Tests in `src/p2p`: `TestPhoneHubRefusesOnlyTheLongRow`, `TestPhoneSnakeCase`, and
  `TestPhoneAnswerTermVector` (the app's fixed vector, an invented key, verifies; its digest
  equals `DomainDigest`; a changed message fails).

# Proof

`go test -race -count=1 ./src/p2p -run 'Phone|Answer|Link'`, `mise run lint`,
`mise run proto:check`, `go test ./src/protocol` and `scripts/merge-markers.sh` pass. The touched
hot path is `PhoneHub.Publish`, one `proto.Size` loop that already existed;
`BenchmarkPhoneItemsFanout` is within noise of main (5 allocs/op both, 360 vs 376 B/op for the
new field). No TLA+ spec covers the phone link.

# Not proven

Run as unit tests only: no gateway or phone was driven, and the terminal app's own verifier was
not run against this branch (its vector is copied into a test).
