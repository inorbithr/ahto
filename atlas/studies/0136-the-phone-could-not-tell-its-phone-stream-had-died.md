# Study 0136: the phone could not tell its phone stream had died

Date: 2026-12-20. Issue #1915. PRD 0013, RFC 0052, ADR 0008.

## What broke

A gateway behind a TCP port forwarder was recreated. The phone's TCP connection ended at the forwarder and
survived half open: writes were accepted and nothing came back. The phone kept treating the link as up, every
new stream went into the dead connection, the new gateway saw nothing and logged no refusal, and the phone
showed nothing for hours.

## Why

`PhoneSession.pinger` (src/p2p/phoneclient.go) wrote a `PhonePing` every 30 s and never expected anything back,
and the phone set no read deadline after the hello. Only the gateway side had a bound (`phoneIdleTimeout`, 90 s,
src/p2p/phonestream.go). A write into a half-open connection succeeds until the buffers fill, so a failed write
was not a usable signal either.

## Decision

Use libp2p's own ping protocol, which every gateway already serves (libp2p.New in src/p2p/node.go, no
`DisablePing`), so old gateways need no change, no flag and no new proto field. After each `PhonePing` the session
runs one ping round (32 random bytes out, the same 32 back, within `phoneProbeTimeout`, 10 s) **on the
connection the phone stream runs on** (`st.Conn().NewStream`, then a multistream select of the ping protocol).
`h.NewStream` or `ping.Ping` pick any connection to the peer: with a dead connection and a fresh one side by
side, the ping would succeed on the fresh one and the dead stream would never be noticed, which is the observed
case. Two misses in a row (`phoneProbeMisses`, a failed `PhonePing` write counts as one) close that connection,
reset the stream and make `Recv` return `ErrPhoneStreamDead`; the caller then dials in full. About 60 to 70 s to
notice with the 30 s interval.

A gateway-side ping answer and a "gateway says it answers pings" hello flag were considered first and dropped: they
need a proto change and do not help against an old gateway. The phone side has no frame rate limit, so nothing
changes for it.

## Evidence

- `TestPhoneSessionUnansweredPingsAreDead`: pings taken and never echoed end the session with
  `ErrPhoneStreamDead` within 2 s (short test intervals) and the connection is closed.
- `TestPhoneSessionPingRefusedIsDead`: no ping handler at all, same result.
- `TestPhoneSessionHealthyPeerIsNeverDead`: about 16 probes over a healthy peer, no reset.
- `TestPhoneSessionProbeUsesTheStreamsConnection`: each ping reaches the gateway from the stream's own address.
- `BenchmarkPhoneFrameRead`, main and branch interleaved: 199.9 / 193.0 (main), 192.0 / 193.4 (branch) ns/op,
  512 B/op, 1 allocs/op both.

## Over a relay circuit

Away from home the stream runs on a limited connection. The probe's context comes from `phoneStreamCtx`
(`network.WithAllowLimitedConn`), so `NewStream` on the circuit is allowed; the gateway serves ping on a limited
connection too. `TestPhoneSessionHealthyPeerIsNeverDeadOverRelay` runs a session over a real circuit
(`Stat().Limited` is true) through about 16 probes and it is never dead; with the probe's context made a plain
`context.Background()` the same test fails with `ErrPhoneStreamDead`, so the test does see the difference.

Cost against the relay's limits (`relayCircuitTime` 10 min, `relayCircuitBytes` 64 MiB per circuit, src/p2p/relay.go):
a round is 32 bytes out and 32 back plus a short protocol negotiation, about 150 bytes a round, every 30 s: under
2 KB over a circuit's whole 10 minutes, next to a 64 MiB data cap, and no change to the duration (the phone redials
at 9 minutes anyway). The probe does not cost anything that matters against them.

## Not proven

A real half-open connection through a forwarder; a test with two live connections to one peer, one dead, could not
be built on the in-process mesh (the swarm reuses a connection per peer), so the binding to the stream's connection
is proved by address.
