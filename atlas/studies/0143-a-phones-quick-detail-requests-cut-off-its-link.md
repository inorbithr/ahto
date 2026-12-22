# Study 0143: a phone's quick detail requests cut off its link

Date: 2026-12-21. Implements: RFC 0052. PRD: 0013.

## What broke
`src/p2p/phonestream.go` charged detail, terminal, push-token, attestation and sign-in frames to one bucket of 4 per second (burst 4). The frame over it reset the stream. A Deck load sends the push token and then one detail request per ask, more than 4 within a second on fast Wi-Fi, so the phone's link dropped.

## Fix
Bucket of 1000 per second, burst 1000, for the stream of an attached, paired member (an unpaired peer is refused at attach, before the loop). The any-frame cap rises to 1100 so it stays the outer bound. A frame over the bucket is refused alone: a detail gets a `PhoneDetailReply` with `rate_limited` (the reason the request path already uses), the other kinds are dropped; the stream stays up. More than 1000 such refusals within 5 s (a small count of 1000 refusals in memory: one int and one int64 per stream) reset it. Oversize and bad-tag frames are reset as before.

Worst cost of a stream: 1000 frames/s x a reply of at most 64 KiB = 64 MiB/s, a bound no phone nears (a detail is 1 to 8 KiB), for a member holding at most 2 streams.

## Not proven live
Real phone on a relayed path; the dropped sign-in/push/attest frames are not retried by the gateway.
