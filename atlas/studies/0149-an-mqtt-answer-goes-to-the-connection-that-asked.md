---
kind: study
number: 149
title: An MQTT answer goes to the connection that asked
status: built
date: 2026-12-23
public: true
summary: "The MQTT surface is request and reply, and now each connection stands alone: an answer is written to the connection that asked, a last will is not sent, and a client id takes over no session. One call takes 42 microseconds, 48 before."
---

# What was asked

Diagram: art-9ab576e9bdf2676a40a8 (artifacts/diagrams/ahto-an-mqtt-answer-goes-to-the-connection-that-asked.json)

From a review of the surfaces: MQTT must give the same promise as REST and WebSocket, that the caller gets the
answer (RFC 0002).

# What was found (2026-12-23)

- The gateway used the broker as it comes: an answer was published to a topic, and the broker delivers a topic
  to its subscribers.
- The broker also has parts of a message bus that a request and reply surface does not need: last wills, sessions
  that outlive a connection and follow the client id, shared subscriptions.

# What was decided

- An answer is written to the connection that asked, when that connection subscribed to the topic of the answer. The topics,
  the correlation data, the subscription identifiers and the `status` property stay as they were, so clients change nothing.
- Every connection gets an id of its own inside the broker, and its session ends with it. After a reconnect a client
  subscribes again.
- A last will is dropped, and shared subscriptions are not offered.
- A client that does not take what is written to it for 10 seconds is disconnected, so it does not hold one of the 256
  places for calls.
- Not chosen: a check of who may read which topic. A topic says nothing about whose answer it is.

# What was built, and the proof

- `src/protocol/mqtt.go`, `docs/gateway.md`.
- `TestMQTTClientsApart`: plain answers, answers on an own topic, a stream and an error, a last will, and two
  connections with one client id. It fails on the code before, and passes with the race detector.
- `BenchmarkMQTTCall`, one call and its answer, five rounds in turn, medians: 48.1 to 42.5 µs/op, 12,483 to 10,543 B/op, 182
  to 173 allocs/op.

# Not covered

- The API page of the web app was not opened against this build; its code uses the same topics.

# 2026-12-23: a slow client gets a long answer

Diagram: art-9ab576e9bdf2676a40a8 (artifacts/diagrams/ahto-an-mqtt-answer-goes-to-the-connection-that-asked.json)

The 10 seconds were for a whole answer, and an answer has up to 4 MiB: a client on a line slower than 3.4 Mbit/s lost its
connection in the middle of the longest ones. Now each 256 KiB of an answer has 10 seconds, so a client that takes 26 kB
a second gets every answer, and one that takes nothing is still given up after 10 seconds. An answer of up to 256 KiB is
written as before. `TestMQTTWriteTime` shows both in virtual time; with one limit for the whole answer the slow client fails.
