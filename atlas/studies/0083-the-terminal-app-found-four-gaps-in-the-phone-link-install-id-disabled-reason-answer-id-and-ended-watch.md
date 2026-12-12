---
kind: study
number: 83
title: The terminal app found four gaps in the phone link (install id, disabled reason, answer id, ended watch)
status: built
date: 2026-12-12
public: true
summary: "The phone hello now carries the app's install id (the phone's aud), a gateway with the link off answers phone_link_disabled, AnswerReceived carries answer_id, and a watch that ends clears the phones' table; all additive, none breaks the phone build in TestFlight."
---

# What was asked

Issue #1579 (PRD 0013, RFC 0052, ADR 0008): the terminal app's transport, built against main at
d26358c4, hit four gaps.

# What was found

1. `WatchLinkRequest.install_id` was read by nobody (`WatchLink` passed no id to the hub) and the
   hello built in `AttachResume` had no `install_id`, so a phone could not learn `aud` and every
   answer would be refused `wrong_audience` by the app. This blocks every phone answer.
2. With `p2p.phone.enabled` off the service was not registered, so a call got the generic
   not_found, no reason a program could test. Registering it on every gateway changed the default
   catalog (docs counts, MCP tool groups), so it is registered only with p2p on and the link off.
3. `AnswerReceived` held the answer frame only; the id was scanned by the hub and thrown away.
4. `Watch`'s exit refused the answers in flight but left the table, so phones kept items nobody
   could answer.

# What was decided and built

See RFC 0052 "Term gaps, 2026-12-12". `PhoneHub.WatchAs` keeps the install id; the hello carries
it; `OffPhoneLink` answers `phone_link_disabled`; `AnswerReceived.answer_id` is field 5; the end
of a watch clears the table with an empty snapshot. Tests in `src/p2p/phonelink_test.go`:
`TestPhoneHubHelloCarriesInstallID`, `TestPhoneLinkOffReason`, `TestPhoneHubWatchEndClearsTable`
and the answer id check in `TestPhoneHubAnswerForwardedAndVerified`.

# What stays unproven

A phone connected before the watch starts learns the id only on its next dial. No real phone or
terminal app run was made against this build; `Watch` stays beside `WatchAs` because
`phonestream_test.go` calls it.
