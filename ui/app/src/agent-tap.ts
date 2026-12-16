// The agent tap's data: the packets the gateway's tap saw pass, from ListAgentTraffic and WatchAgentTraffic, one turn
// from GetAgentTurn and the offered-versus-called table from GetAgentEfficiency. The tap keeps names, status and timings,
// never text unless it was started with bodies. Everything here is read from those four rpcs; nothing is made up.
import type { DescMessage, JsonValue, MessageShape } from "@bufbuild/protobuf";
import { timestampMs } from "@bufbuild/protobuf/wkt";
import { call, couldNot, parse, serverText } from "./api.ts";
import { percentile } from "./format.ts";
import { connectWatch, type Connect } from "./watch.ts";
import type { Span as JsonSpan } from "./debug.ts";
import {
  GetAgentEfficiencyResponseSchema,
  GetAgentTurnResponseSchema,
  ListAgentTrafficResponseSchema,
  WatchAgentTrafficResponseSchema,
  type AgentPacket,
  type AgentToolSet,
  type AgentTrafficSummary,
  type GetAgentEfficiencyResponse,
  type GetAgentTurnResponse,
  type ListAgentTrafficResponse,
  type WatchAgentTrafficResponse,
} from "./gen/ahto/debug/v1/debug_pb.ts";

/** The packets kept on screen, newest first: the tap itself keeps 4,096. */
export const PACKETS_KEPT = 2000;
const PAGE = 500;

/** Packet kinds as the tap names them, the words the tables show and the order the filter offers them. */
export const KIND_TEXT: Record<string, string> = {
  model_request: "Model request",
  model_response: "Model response",
  tool_call: "Tool call",
  tool_result: "Tool result",
  mcp_call: "MCP call",
  skill_load: "Skill load",
  hook: "Hook",
  mcp_connect: "MCP connect",
};
export const KIND_FILTER: [string, string][] = [
  ["", "All"],
  ["model", "Model"],
  ["tool_call", "Tool calls"],
  ["tool_result", "Results"],
  ["mcp_call", "MCP"],
  ["skill_load", "Skills"],
  ["hook", "Hooks"],
  ["mcp_connect", "Connects"],
];
export const kindText = (k: string) => KIND_TEXT[k] ?? k;
/** Whether `p` is of the filter's kind: "" is every kind and "model" a request or a response. */
export const kindMatch = (p: Pick<AgentPacket, "kind">, k: string) => !k || (k === "model" ? p.kind === "model_request" || p.kind === "model_response" : p.kind === k);

/** A bigint count as a number: counts here stay far below 2^53. */
const n = (v: bigint | number) => Number(v);
export const timeOf = (p: Pick<AgentPacket, "time">): number => (p.time ? timestampMs(p.time) : NaN);
/** Whether the packet is a model exchange (it has tokens and a model), not a tool, hook or connect. */
export const isModel = (p: Pick<AgentPacket, "kind">) => p.kind === "model_request" || p.kind === "model_response";
export const isError = (p: AgentPacket) => !!p.error || p.status >= 400;

/** The state the tap view shows: the packets newest first, their tool sets, the server's summary and where to point an agent. */
export type TapState = {
  packets: AgentPacket[];
  toolSets: Record<number, AgentToolSet>;
  summary: AgentTrafficSummary | null;
  enabled: boolean;
  addr: string;
  otlpAddress: string;
  routes: string[];
  /** Packets a watch missed because it fell behind the tap's ring. */
  dropped: number;
  /** The seq a watch follows on from. */
  nextSeq: bigint;
};

/** What the stream says: the list (first, and again on a reload) or one watch message after it. */
export type TapMsg = { list: ListAgentTrafficResponse } | { watch: WatchAgentTrafficResponse };

const sets = (into: Record<number, AgentToolSet>, from: AgentToolSet[]) => {
  for (const s of from) into[s.id] = s;
  return into;
};

/** The state after one message. A list replaces the packets; a watch adds its packet (the tap sends them oldest first)
 *  unless the seq is already there, and its summary frame replaces the summary. */
export function foldTraffic(s: TapState | null, m: TapMsg): TapState {
  if ("list" in m) {
    const l = m.list;
    return {
      packets: l.packets.slice(0, PACKETS_KEPT),
      toolSets: sets({}, l.toolSets),
      summary: l.summary ?? null,
      enabled: l.enabled,
      addr: l.addr,
      otlpAddress: l.otlpAddress,
      routes: l.routes,
      dropped: 0,
      nextSeq: l.nextSeq,
    };
  }
  const base = s ?? { packets: [], toolSets: {}, summary: null, enabled: true, addr: "", otlpAddress: "", routes: [], dropped: 0, nextSeq: 0n };
  const w = m.watch;
  const next = { ...base, dropped: base.dropped + n(w.dropped) };
  switch (w.frame.case) {
    case "packet": {
      const p = w.frame.value;
      if (p.seq < next.nextSeq || base.packets.some((x) => x.seq === p.seq)) return next;
      next.packets = [p, ...base.packets].slice(0, PACKETS_KEPT);
      next.nextSeq = p.seq + 1n;
      return next;
    }
    case "toolSet":
      next.toolSets = sets({ ...base.toolSets }, [w.frame.value]);
      return next;
    case "summary":
      next.summary = w.frame.value;
      return next;
    default:
      return next;
  }
}

const get = async <D extends DescMessage>(path: string, schema: D, signal?: AbortSignal): Promise<MessageShape<D>> => parse(schema, await call<JsonValue>(path, { signal }));

export const listTraffic = (signal?: AbortSignal): Promise<ListAgentTrafficResponse> => get(`/v1/debug/agent/traffic?page_size=${PAGE}`, ListAgentTrafficResponseSchema, signal);

/** ListAgentTraffic as the first message, then the watch from where the list ended; a gateway that runs no tap gets the list alone. */
export const connectTraffic: Connect<TapMsg> = (on, fail) => {
  let stop = () => {};
  let closed = false;
  const ctl = new AbortController();
  listTraffic(ctl.signal).then(
    (list) => {
      if (closed) return;
      on({ list });
      if (!list.enabled) return;
      stop = connectWatch(
        { rpc: "debug_watch_agent_traffic", path: `/v1/debug/agent/traffic/watch?from_seq=${list.nextSeq}`, body: { from_seq: String(list.nextSeq) } },
        WatchAgentTrafficResponseSchema,
      )((watch) => on({ watch }), fail);
    },
    (e) => !closed && fail(e),
  );
  return () => {
    closed = true;
    ctl.abort();
    stop();
  };
};

/** The whole state from one read, for a gateway that does not serve the watch. */
export const loadTraffic = async (signal: AbortSignal): Promise<TapState> => foldTraffic(null, { list: await listTraffic(signal) });

/** One exchange of a session: `turnId` is "<session>~<turn>", as the packets' links write it. */
export const turnId = (session: string, turn: number) => `${session}~${turn}`;
export function splitTurn(id: string): { session: string; turn: number } {
  const i = id.lastIndexOf("~");
  return { session: i < 0 ? "" : id.slice(0, i), turn: Number(i < 0 ? id : id.slice(i + 1)) };
}
export const getTurn = (id: string, signal?: AbortSignal): Promise<GetAgentTurnResponse> => {
  const { session, turn } = splitTurn(id);
  return get(`/v1/debug/agent/traffic/turns/${turn}?session=${encodeURIComponent(session)}`, GetAgentTurnResponseSchema, signal);
};
export const getEfficiency = (agent: string, signal?: AbortSignal): Promise<GetAgentEfficiencyResponse> =>
  get(`/v1/debug/agent/efficiency${agent ? `?agent=${encodeURIComponent(agent)}` : ""}`, GetAgentEfficiencyResponseSchema, signal);

// ——— What the packets give ———

/** Latency of a packet in microseconds, 0 when it took none that the tap could see. */
const took = (p: AgentPacket) => n(p.latencyUs);

/** Nearest-rank percentiles of the values, or null for none. */
export type Quantiles = { p50: number; p95: number; p99: number } | null;
export const quantiles = (values: readonly number[]): Quantiles => (values.length ? { p50: percentile(values, 50), p95: percentile(values, 95), p99: percentile(values, 99) } : null);

/** One row of the latency table: a model, tool, MCP server or skill, the calls seen and the percentiles of those that took time. */
export type LatencyRow = { group: string; name: string; calls: number; errors: number; latency: Quantiles; ttft: Quantiles };

/** The packets grouped for the latency table. A model is its responses (latency, first token); a tool its results where
 *  the tap has them, else its calls; an MCP server its calls and results; a skill its loads. Packets that took no time count
 *  as calls but have no percentile, so a row never shows a number the packets did not give. */
export function latencyRows(packets: readonly AgentPacket[]): LatencyRow[] {
  const by = new Map<string, { group: string; name: string; calls: number; errors: number; lat: number[]; ttft: number[] }>();
  const add = (group: string, name: string, p: AgentPacket) => {
    if (!name) return;
    const k = `${group}\n${name}`;
    const r = by.get(k) ?? { group, name, calls: 0, errors: 0, lat: [], ttft: [] };
    r.calls++;
    if (isError(p)) r.errors++;
    if (took(p) > 0) r.lat.push(took(p));
    if (n(p.ttftUs) > 0) r.ttft.push(n(p.ttftUs));
    by.set(k, r);
  };
  // A tool seen as a call and then as a result is one use: count the result when the tap has results for it, the call otherwise.
  const hasResult = new Set(packets.filter((p) => p.kind === "tool_result" || p.kind === "mcp_call").map((p) => p.name));
  for (const p of packets) {
    if (p.kind === "model_response") add("Model", p.model, p);
    else if (p.kind === "tool_result" && !p.mcpServer) add("Tool", p.name, p);
    else if (p.kind === "tool_call" && !hasResult.has(p.name) && !p.mcpServer) add("Tool", p.name, p);
    else if ((p.kind === "mcp_call" || p.kind === "tool_result" || p.kind === "mcp_connect") && p.mcpServer) add("MCP server", p.mcpServer, p);
    else if (p.kind === "skill_load") add("Skill", p.name, p);
    else if (p.kind === "hook") add("Hook", p.name, p);
  }
  return [...by.values()].map((r) => ({ group: r.group, name: r.name, calls: r.calls, errors: r.errors, latency: quantiles(r.lat), ttft: quantiles(r.ttft) }));
}

/** A session: the packets of one agent session grouped, as the tap gives them (it keeps no session list of its own). */
export type SessionRow = {
  session: string;
  agent: string;
  provider: string;
  model: string;
  started: number;
  last: number;
  turns: number;
  packets: number;
  inTokens: number;
  outTokens: number;
  toolCalls: number;
  errors: number;
  latency: Quantiles;
};
export function sessionRows(packets: readonly AgentPacket[]): SessionRow[] {
  const by = new Map<string, SessionRow & { lat: number[] }>();
  for (const p of packets) {
    const key = `${p.agent}\n${p.session}`;
    const r = by.get(key) ?? { session: p.session, agent: p.agent, provider: p.provider, model: "", started: Infinity, last: -Infinity, turns: 0, packets: 0, inTokens: 0, outTokens: 0, toolCalls: 0, errors: 0, latency: null, lat: [] };
    const t = timeOf(p);
    r.started = Math.min(r.started, t);
    r.last = Math.max(r.last, t);
    r.turns = Math.max(r.turns, n(p.turn));
    r.packets++;
    if (p.kind === "model_response") {
      r.inTokens += n(p.inputTokens);
      r.outTokens += n(p.outputTokens);
      if (took(p) > 0) r.lat.push(took(p));
      if (!r.model && p.model) r.model = p.model;
    }
    if (p.kind === "tool_call" || p.kind === "mcp_call" || p.kind === "skill_load") r.toolCalls++;
    if (isError(p)) r.errors++;
    by.set(key, r);
  }
  return [...by.values()].map(({ lat, ...r }) => ({ ...r, latency: quantiles(lat) })).sort((a, b) => b.last - a.last);
}

/** The agents seen in the packets with how many packets each sent, most first. */
export function agentCounts(packets: readonly AgentPacket[]): [string, number][] {
  const c = new Map<string, number>();
  for (const p of packets) c.set(p.agent, (c.get(p.agent) ?? 0) + 1);
  return [...c].sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]));
}

/** The packets with their summary figures taken from the server when it gave them over exactly these packets, else computed. */
export function packetStats(rows: readonly AgentPacket[], server: AgentTrafficSummary | null, all: boolean) {
  if (all && server) {
    const q = (a: bigint, b: bigint, c: bigint): Quantiles => (a || b || c ? { p50: n(a), p95: n(b), p99: n(c) } : null);
    return { replies: n(server.replies), latency: q(server.latencyP50Us, server.latencyP95Us, server.latencyP99Us), ttft: q(server.ttftP50Us, server.ttftP95Us, server.ttftP99Us) };
  }
  const res = rows.filter((p) => p.kind === "model_response");
  return { replies: res.length, latency: quantiles(res.map(took).filter((v) => v > 0)), ttft: quantiles(res.map((p) => n(p.ttftUs)).filter((v) => v > 0)) };
}

/** The agent's request headers or response headers as name and value. */
export const headerRows = (p: AgentPacket) => p.headers.map((h) => ({ name: h.key, value: h.value }));

/** The tools a packet's request offered: the tool set it names. */
export const offeredTools = (p: AgentPacket, toolSets: Record<number, AgentToolSet>) => (p.toolSet ? (toolSets[p.toolSet]?.tools ?? []) : []);

// ——— One turn on the Debugger's waterfall ———

/** The turn's span with its packets as child spans, in the JSON shape the Debugger's waterfall draws. The API gives the one
 *  GenAI span (the model call, with events for the first byte, each result and each call); every packet that took time or
 *  is a call becomes a child bar, so the tools and MCP calls sit under the model call that asked for them. */
export function turnSpans(r: GetAgentTurnResponse): JsonSpan[] {
  const root = r.span;
  if (!root) return [];
  const iso = (t: { seconds: bigint; nanos: number } | undefined) => (t ? `${new Date(Number(t.seconds) * 1000).toISOString().slice(0, 19)}.${String(t.nanos).padStart(9, "0").slice(0, 6)}Z` : null);
  const out: JsonSpan[] = [
    {
      span_id: root.spanId,
      parent_span_id: "",
      name: root.name,
      service: root.service,
      kind: "client",
      start: iso(root.start),
      duration_us: String(root.durationUs),
      error: root.error,
      status_message: root.statusMessage,
      attributes: root.attributes.map((a) => ({ key: a.key, value: a.value })),
      events: root.events.map((e) => ({ name: e.name, time: iso(e.time), attributes: e.attributes.map((a) => ({ key: a.key, value: a.value })) })),
      code: null,
    },
  ];
  for (const p of r.packets) {
    if (isModel(p)) continue;
    const start = p.time && took(p) > 0 ? new Date(timeOf(p) - took(p) / 1000) : null;
    const t = start ? { seconds: BigInt(Math.floor(start.getTime() / 1000)), nanos: (start.getTime() % 1000) * 1e6 } : p.time;
    out.push({
      span_id: spanIdOf(p.seq),
      parent_span_id: root.spanId,
      name: `${kindText(p.kind)} ${p.name}`.trim(),
      service: p.mcpServer || p.agent,
      kind: "internal",
      start: iso(t),
      duration_us: String(took(p)),
      error: isError(p),
      status_message: p.error,
      attributes: [
        { key: "ahto.packet.kind", value: p.kind },
        ...(p.mcpServer ? [{ key: "ahto.mcp.server", value: p.mcpServer }] : []),
        ...(p.bytes ? [{ key: "ahto.packet.bytes", value: String(p.bytes) }] : []),
        ...(p.provider ? [{ key: "ahto.tap.route", value: p.provider }] : []),
      ],
      events: [],
      code: null,
    });
  }
  return out;
}
const spanIdOf = (seq: bigint) => seq.toString(16).padStart(16, "0");

/** The error text a read failed with, and whether the gateway refused the tap rather than failing to answer it. */
export const tapError = (e: string | null) => (e && /permission|not allowed|denied|public/i.test(e) ? { refused: true, text: serverText(e) } : e ? { refused: false, text: serverText(e) } : null);

/** The note for a tap read that failed: the refusal's own line for a permission error, else one sentence
 *  ("ahto could not read agent traffic right now." or "ahto could not read agent traffic: <the server's line>."). */
export const tapNote = (e: string | null, what: string, refusal: string): string | null => {
  const err = tapError(e);
  return err ? (err.refused ? refusal : couldNot(what, err.text)) : null;
};

/** "server · tool": the tool name without its mcp__<server>__ prefix when the server is known. */
export const toolLabel = (server: string, name: string) => {
  const pre = server ? `mcp__${server}__` : "";
  return [server, pre && name.startsWith(pre) ? name.slice(pre.length) : name].filter(Boolean).join(" · ");
};
