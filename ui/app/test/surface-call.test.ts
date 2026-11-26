// The explorer's MQTT 3.1.1 codec (src/surface-call.ts): what it writes is what MQTT 3.1.1 (OASIS 2014) says, and
// its reader cuts packets out of WebSocket messages however they are split or joined. Written for ahto on 2026-11-26.
import assert from "node:assert/strict";
import { test } from "node:test";
import { mqttConnect, mqttLength, mqttMessage, mqttPublish, mqttSubscribe, MqttReader } from "../src/surface-call.ts";

test("remaining lengths are 7 bits a byte", () => {
  assert.deepEqual(mqttLength(0), [0]);
  assert.deepEqual(mqttLength(127), [127]);
  assert.deepEqual(mqttLength(128), [0x80, 0x01]);
  assert.deepEqual(mqttLength(16_383), [0xff, 0x7f]);
  assert.deepEqual(mqttLength(2_097_152), [0x80, 0x80, 0x80, 0x01]);
});

test("CONNECT, SUBSCRIBE and PUBLISH are written as 3.1.1 says", () => {
  assert.deepEqual([...mqttConnect("c", 60)], [0x10, 13, 0, 4, 0x4d, 0x51, 0x54, 0x54, 4, 0x02, 0, 60, 0, 1, 0x63]);
  assert.deepEqual([...mqttSubscribe(1, "a/+")], [0x82, 8, 0, 1, 0, 3, 0x61, 0x2f, 0x2b, 0]);
  assert.deepEqual([...mqttPublish("t", "{}")], [0x30, 5, 0, 1, 0x74, 0x7b, 0x7d]);
});

test("the reader joins split packets and splits joined ones", () => {
  const r = new MqttReader();
  const a = mqttPublish("rpc/base.Ping/reply", JSON.stringify({ message: "x".repeat(200) }));
  const b = new Uint8Array([0x20, 2, 0, 0]);
  assert.deepEqual(r.push(a.subarray(0, 1)), []);
  assert.deepEqual(r.push(a.subarray(1, 2)), []);
  const one = r.push(new Uint8Array([...a.subarray(2), ...b]));
  assert.equal(one.length, 2);
  assert.equal(one[0].type, 3);
  assert.deepEqual(mqttMessage(one[0]), { topic: "rpc/base.Ping/reply", payload: JSON.stringify({ message: "x".repeat(200) }) });
  assert.equal(one[1].type, 2);
  assert.equal(one[1].body[1], 0);
});

test("a QoS 1 PUBLISH skips its packet id", () => {
  const body = [0, 1, 0x74, 0, 7, 0x6f, 0x6b];
  assert.deepEqual(mqttMessage({ type: 3, flags: 0x02, body: new Uint8Array(body) }), { topic: "t", payload: "ok" });
});
