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

test("headers: secrets are masked in the data, safe headers are shown as sent", async () => {
  const { PACKETS } = await import("../src/agent-tap-sample.ts");
  const secret = /^(authorization|x-api-key|cookie|set-cookie|chatgpt-account-id)$/i;
  let seen = 0;
  for (const p of PACKETS) {
    for (const h of p.headers ?? []) {
      if (secret.test(h.name)) { seen++; assert.match(h.value, /<masked>/, `${h.name} on packet ${p.n}`); }
    }
  }
  assert.ok(seen > 100);
  const req = PACKETS.find((p) => p.agent === "claude" && p.kind === "req")!;
  const get = (n: string) => req.headers!.find((h) => h.name === n)?.value;
  assert.equal(get("anthropic-version"), "2023-06-01");
  assert.match(get("user-agent")!, /^claude-cli\//);
  assert.equal(get("x-claude-code-session-id"), req.session);
  assert.equal(PACKETS.find((p) => p.kind === "tool")!.headers!.length, 0);
});

test("tapStats reads a backend summary when given and falls back to the helper", async () => {
  const { PACKETS, SUMMARY, tapStats } = await import("../src/agent-tap-sample.ts");
  const sent = { latency_ms: { p50: 1, p95: 2, p99: 3 }, ttft_ms: null };
  assert.deepEqual(tapStats(PACKETS, sent).latency, sent.latency_ms);
  assert.equal(tapStats(PACKETS, sent).ttft, null);
  assert.deepEqual(tapStats(PACKETS).latency, SUMMARY.latency_ms);
});
