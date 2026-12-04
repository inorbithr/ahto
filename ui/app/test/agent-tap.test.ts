// The Agent tap sample's latency numbers: they come from the packets through one helper. Written for ahto on 2026-12-04.
import assert from "node:assert/strict";
import { test } from "node:test";
import { PACKETS, tapStats } from "../src/agent-tap-sample.ts";

test("tapStats: a long tail, so p99 is above p95 above p50, for latency and first token", () => {
  const s = tapStats(PACKETS);
  assert.ok(s.latency && s.ttft);
  for (const q of [s.latency, s.ttft]) {
    assert.ok(q.p50 < q.p95, `p50 ${q.p50} < p95 ${q.p95}`);
    assert.ok(q.p95 < q.p99, `p95 ${q.p95} < p99 ${q.p99}`);
  }
});

test("tapStats: counts only packets that took time, and no first token means no quantiles", () => {
  const s = tapStats(PACKETS.filter((p) => p.kind === "req"));
  assert.equal(s.latency, null);
  assert.equal(s.ttft, null);
  assert.equal(s.calls, 0);
  assert.equal(tapStats(PACKETS).calls, PACKETS.filter((p) => p.ms > 0).length);
});
