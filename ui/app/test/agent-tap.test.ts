// The Agent tap view's data helpers (src/agent-tap.ts) over hand-built packets. Written for ahto on 2026-12-06.
import assert from "node:assert/strict";
import { test } from "node:test";
import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { AgentPacketSchema, SpanSchema, GetAgentTurnResponseSchema, ListAgentTrafficResponseSchema, WatchAgentTrafficResponseSchema } from "../src/gen/ahto/debug/v1/debug_pb.ts";
import type { AgentPacket } from "../src/gen/ahto/debug/v1/debug_pb.ts";
import { agentCounts, foldTraffic, latencyRows, quantiles, sessionRows, splitTurn, toolLabel, turnId, turnSpans } from "../src/agent-tap.ts";

let seq = 0n;
const pkt = (o: Partial<AgentPacket>): AgentPacket => create(AgentPacketSchema, { seq: ++seq, agent: "claude", session: "s1", turn: 1n, time: timestampFromMs(1_700_000_000_000 + Number(seq) * 1000), ...o } as never);

test("foldTraffic: a list replaces, a watch adds once and a repeated seq is ignored", () => {
  const a = pkt({ kind: "model_response", model: "m" });
  const list = create(ListAgentTrafficResponseSchema, { packets: [a], enabled: true, addr: "x:1", otlpAddress: "x:2", nextSeq: a.seq + 1n });
  const s0 = foldTraffic(null, { list });
  assert.equal(s0.packets.length, 1);
  assert.equal(s0.otlpAddress, "x:2");
  const b = pkt({ kind: "tool_result", name: "Read" });
  const watch = create(WatchAgentTrafficResponseSchema, { frame: { case: "packet", value: b } });
  const s1 = foldTraffic(s0, { watch });
  assert.deepEqual(s1.packets.map((p) => p.seq), [b.seq, a.seq], "newest first");
  assert.equal(foldTraffic(s1, { watch }).packets.length, 2, "the same seq is not added twice");
});

test("quantiles: nearest rank, null when there is nothing", () => {
  assert.equal(quantiles([]), null);
  const q = quantiles(Array.from({ length: 100 }, (_, i) => i + 1));
  assert.deepEqual(q, { p50: 50, p95: 95, p99: 99 });
});

test("latencyRows: a tool seen as call and result counts once; no time means no percentile", () => {
  const rows = latencyRows([
    pkt({ kind: "tool_call", name: "Read" }),
    pkt({ kind: "tool_result", name: "Read", latencyUs: 2000n }),
    pkt({ kind: "tool_result", name: "Read", latencyUs: 4000n, error: "boom" }),
    pkt({ kind: "model_response", model: "m", latencyUs: 9000n, ttftUs: 1000n }),
    pkt({ kind: "skill_load", name: "ahto-mcp" }),
  ]);
  const read = rows.find((r) => r.name === "Read")!;
  assert.equal(read.calls, 2);
  assert.equal(read.errors, 1);
  assert.equal(read.latency?.p50, 2000);
  assert.equal(rows.find((r) => r.name === "m")!.ttft?.p50, 1000);
  assert.equal(rows.find((r) => r.name === "ahto-mcp")!.latency, null);
});

test("sessionRows and agentCounts group by agent and session", () => {
  const ps = [
    pkt({ kind: "model_response", model: "m", inputTokens: 10n, outputTokens: 5n, latencyUs: 100n }),
    pkt({ kind: "tool_call", name: "Bash", turn: 2n }),
    pkt({ kind: "model_response", agent: "codex", session: "s2", model: "g", inputTokens: 1n }),
  ];
  const rows = sessionRows(ps);
  assert.equal(rows.length, 2);
  const s1 = rows.find((r) => r.session === "s1")!;
  assert.deepEqual([s1.turns, s1.packets, s1.inTokens, s1.outTokens, s1.toolCalls], [2, 2, 10, 5, 1]);
  assert.deepEqual(agentCounts(ps), [["claude", 2], ["codex", 1]]);
});

test("turn ids round trip", () => {
  assert.deepEqual(splitTurn(turnId("abc", 3)), { session: "abc", turn: 3 });
});

test("turnSpans: the model span first, the tool calls as its children", () => {
  const span = create(SpanSchema, { spanId: "0000000000000001", name: "chat m", service: "agent", durationUs: 5000n, start: timestampFromMs(1_700_000_000_000) } as never);
  const r = create(GetAgentTurnResponseSchema, { span, packets: [pkt({ kind: "model_response" }), pkt({ kind: "tool_result", name: "Read", latencyUs: 1000n })] } as never);
  const out = turnSpans(r);
  assert.equal(out.length, 2);
  assert.equal(out[1].parent_span_id, "0000000000000001");
  assert.match(out[1].name, /Read/);
});

test("toolLabel strips the mcp__server__ prefix only when the server is known", () => {
  assert.equal(toolLabel("ahto", "mcp__ahto__source_search"), "ahto · source_search");
  assert.equal(toolLabel("", "Bash"), "Bash");
  assert.equal(toolLabel("ahto", "Read"), "ahto · Read");
});
