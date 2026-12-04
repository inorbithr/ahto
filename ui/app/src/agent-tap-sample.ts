// Sample data for the Agent tap views: made-up sessions, packets and turns, no real prompts, paths or hosts.
import type { Span } from "./debug.ts";
import { percentile } from "./format.ts";

export type TapKind = "req" | "res" | "tool" | "mcp" | "skill";
export type TapPacket = {
  n: number;
  time: string;
  agent: "claude" | "codex" | "grok" | "local/ollama" | "local/llama.cpp";
  session: string;
  dir: "out" | "in";
  kind: TapKind;
  model: string;
  tokIn: number;
  tokOut: number;
  ms: number;
  bytes: number;
  status: string;
  summary: string;
  /** Time to first token, on a response that streamed. */
  ttftMs?: number;
  /** The tool, MCP method or skill a tool, MCP or skill packet is about. */
  tool?: string;
  /** The MCP server an MCP packet went to. */
  server?: string;
  /** The HTTP headers of this request or response as the tap recorded them: secret values are already masked in the data. */
  headers?: Attr[];
};
/** One header: the backend's Attribute {name, value}. */
export type Attr = { name: string; value: string };

export const KIND_TEXT: Record<TapKind, string> = { req: "Model request", res: "Model response", tool: "Tool call", mcp: "MCP call", skill: "Skill load" };
export const KIND_FILTER: [string, string][] = [["", "All"], ["model", "Model"], ["tool", "Tool"], ["mcp", "MCP"], ["skill", "Skill"]];
export const AGENT_FILTER: [string, string][] = [["", "Every agent"], ["claude", "claude"], ["codex", "codex"], ["grok", "grok"], ["local", "local"]];

const P = (n: number, time: string, agent: TapPacket["agent"], session: string, dir: "out" | "in", kind: TapKind, model: string, tokIn: number, tokOut: number, ms: number, bytes: number, status: string, summary: string): TapPacket => ({ n, time, agent, session, dir, kind, model, tokIn, tokOut, ms, bytes, status, summary });
const CS = "claude-sonnet-5-5";

const HAND: TapPacket[] = [
  P(1, "14:02:10.500", "claude", "cc-7f3a", "out", "req", CS, 18420, 0, 0, 61230, "200", "messages.create, 14 messages, 12 tools offered"),
  P(2, "14:02:12.640", "claude", "cc-7f3a", "in", "res", CS, 0, 412, 2140, 3980, "200", "stop_reason: tool_use, 2 tool_use blocks"),
  P(3, "14:02:12.660", "claude", "cc-7f3a", "out", "tool", CS, 0, 0, 150, 640, "ok", "tool_use: source_get_file"),
  P(4, "14:02:12.671", "claude", "cc-7f3a", "out", "mcp", "", 0, 0, 38, 1120, "ok", "source_get_file, 49 lines returned"),
  P(5, "14:02:12.830", "claude", "cc-7f3a", "out", "tool", CS, 0, 0, 71, 410, "ok", "tool_use: relevant_tests"),
  P(6, "14:02:12.841", "claude", "cc-7f3a", "out", "mcp", "", 0, 0, 58, 9340, "ok", "relevant_tests, 6 tests returned"),
  P(7, "14:02:12.903", "codex", "cx-2b9e", "out", "req", "gpt-5-codex", 9310, 0, 0, 28700, "200", "responses.create, 6 input items"),
  P(8, "14:02:13.000", "claude", "cc-7f3a", "out", "req", CS, 21904, 0, 0, 70410, "200", "messages.create, 17 messages, 12 tools offered"),
  P(9, "14:02:13.512", "codex", "cx-2b9e", "in", "res", "gpt-5-codex", 0, 288, 609, 2210, "200", "function_call: shell.exec"),
  P(10, "14:02:13.520", "codex", "cx-2b9e", "out", "tool", "gpt-5-codex", 0, 0, 280, 410, "ok", "function_call: shell.exec"),
  P(11, "14:02:14.980", "grok", "gk-91c4", "out", "req", "grok-4-code", 6120, 0, 0, 19480, "200", "chat.completions, 4 messages"),
  P(12, "14:02:16.118", "grok", "gk-91c4", "in", "res", "grok-4-code", 0, 355, 1138, 2760, "200", "stop_reason: tool_calls"),
  P(13, "14:02:16.502", "codex", "cx-c4d7", "out", "req", "qwen2.5-coder-14b", 4210, 0, 0, 13320, "200", "chat.completions via LM Studio, 3 messages"),
  P(14, "14:02:17.340", "claude", "cc-7f3a", "in", "res", CS, 0, 1204, 4340, 7120, "200", "stop_reason: end_turn"),
  P(15, "14:02:17.911", "claude", "cc-7f3a", "out", "skill", "", 0, 0, 12, 5420, "ok", "skill loaded: ahto-mcp"),
  P(16, "14:02:18.204", "codex", "cx-2b9e", "out", "mcp", "", 0, 0, 1820, 380, "error", "explain_symbol, timeout after 1.8 s"),
  P(17, "14:02:18.760", "codex", "cx-c4d7", "in", "res", "qwen2.5-coder-14b", 0, 611, 3180, 3650, "200", "stop_reason: stop"),
  P(18, "14:02:19.133", "claude", "cc-e5a0", "out", "req", "claude-haiku-5-5", 3870, 0, 0, 12110, "200", "messages.create, 3 messages, 12 tools offered"),
  P(19, "14:02:19.402", "grok", "gk-91c4", "out", "tool", "grok-4-code", 0, 0, 210, 520, "ok", "tool_call: web.fetch"),
  P(20, "14:02:19.744", "claude", "cc-e5a0", "in", "res", "claude-haiku-5-5", 0, 96, 611, 1180, "200", "stop_reason: end_turn"),
  P(21, "14:02:20.318", "codex", "cx-2b9e", "out", "req", "gpt-5-codex", 10020, 0, 0, 31050, "429", "rate limited, retry-after 2 s"),
  P(22, "14:02:20.902", "claude", "cc-7f3a", "out", "mcp", "", 0, 0, 96, 2210, "ok", "impact, 9 symbols affected"),
  P(23, "14:02:22.390", "codex", "cx-2b9e", "out", "req", "gpt-5-codex", 10020, 0, 0, 31050, "200", "responses.create, retry 1"),
  P(24, "14:02:23.061", "grok", "gk-91c4", "out", "skill", "", 0, 0, 9, 3180, "ok", "skill loaded: release-notes"),
  P(25, "14:02:23.884", "codex", "cx-2b9e", "in", "res", "gpt-5-codex", 0, 502, 1494, 3340, "200", "message, 2 output items"),
  P(26, "14:02:24.250", "claude", "cc-7f3a", "out", "mcp", "", 0, 0, 54, 1480, "ok", "security_list_findings, 3 findings"),
];

/** The tool, MCP method or skill a hand-written packet names in its summary. */
const toolOf = (p: TapPacket) => (p.kind === "tool" ? p.summary.replace(/^[a-z_]+: /, "") : p.kind === "mcp" ? p.summary.split(",")[0] : p.kind === "skill" ? p.summary.replace("skill loaded: ", "") : undefined);
/** A first-token time for a streamed response: a fraction of its latency. */
const ttftOf = (p: TapPacket) => (p.kind === "res" && p.ms ? Math.round(p.ms * (p.tokOut > 800 ? 0.19 : 0.38)) : undefined);

// A deterministic long tail: each group draws from a log-normal around its median, so most calls are quick and a few are slow,
// the shape real latency has. The seed is fixed, so the numbers are the same on every load.
function rng(seed: number) {
  return () => {
    seed = (seed + 0x6d2b79f5) | 0;
    let t = Math.imul(seed ^ (seed >>> 15), 1 | seed);
    t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}
type Group = { agent: TapPacket["agent"]; session: string; model: string; median: number; sigma: number; tools: [string, number][]; servers: [string, string, number][] };
const GROUPS: Group[] = [
  { agent: "claude", session: "cc-7f3a", model: CS, median: 3300, sigma: 0.62, tools: [["source_get_file", 150], ["relevant_tests", 90], ["explain_symbol", 1500], ["impact", 120]], servers: [["ahto", "source_get_file", 40], ["ahto", "relevant_tests", 60], ["ahto", "impact", 95], ["github", "pr_view", 420]] },
  { agent: "claude", session: "cc-e5a0", model: "claude-haiku-5-5", median: 700, sigma: 0.5, tools: [["source_list_repositories", 60], ["explain_symbol", 900]], servers: [["ahto", "source_list_repositories", 35], ["docs", "search", 260]] },
  { agent: "codex", session: "cx-2b9e", model: "gpt-5-codex", median: 1500, sigma: 0.7, tools: [["shell.exec", 280], ["fs.read_file", 60], ["fs.write_file", 45]], servers: [["ahto", "explain_symbol", 1100], ["browser", "page_text", 700]] },
  { agent: "codex", session: "cx-c4d7", model: "qwen2.5-coder-14b", median: 3300, sigma: 0.5, tools: [["shell.exec", 330], ["fs.read_file", 80]], servers: [["docs", "search", 300]] },
  { agent: "local/ollama", session: "ol-5d10", model: "llama3.1:8b", median: 2600, sigma: 0.75, tools: [["shell.exec", 400], ["fs.read_file", 90]], servers: [["docs", "search", 340]] },
  { agent: "local/llama.cpp", session: "lc-3a88", model: "gemma-3-12b-q4", median: 4100, sigma: 0.55, tools: [["fs.read_file", 110], ["git.diff", 160]], servers: [["ahto", "explain_symbol", 1300]] },
  { agent: "grok", session: "gk-91c4", model: "grok-4-code", median: 1200, sigma: 0.6, tools: [["web.fetch", 210], ["git.diff", 110], ["shell.exec", 300]], servers: [["ahto", "security_list_findings", 55]] },
];
const SKILLS: [string, number][] = [["ahto-mcp", 12], ["pdf", 40], ["release-notes", 9]];

function generated(first: number): TapPacket[] {
  const r = rng(20261204);
  const gauss = () => Math.sqrt(-2 * Math.log(1 - r())) * Math.cos(2 * Math.PI * r());
  const draw = (median: number, sigma: number) => Math.max(1, Math.round(median * Math.exp(sigma * gauss())));
  const pickOf = <T,>(xs: readonly T[]) => xs[Math.floor(r() * xs.length)];
  const out: TapPacket[] = [];
  let at = Date.parse("2026-12-04T14:02:26.000Z");
  const stamp = () => new Date((at += 40 + Math.floor(r() * 900))).toISOString().slice(11, 23);
  const add = (g: Group, dir: "out" | "in", kind: TapKind, model: string, tokIn: number, tokOut: number, ms: number, bytes: number, status: string, summary: string, extra: Partial<TapPacket> = {}) =>
    out.push({ n: first + out.length, time: stamp(), agent: g.agent, session: g.session, dir, kind, model, tokIn, tokOut, ms, bytes, status, summary, ...extra });
  for (let i = 0; i < 520; i++) {
    const g = pickOf(GROUPS);
    const x = r();
    if (x < 0.3) {
      const tokIn = 3000 + Math.floor(r() * 24000);
      add(g, "out", "req", g.model, tokIn, 0, 0, tokIn * 3, r() < 0.02 ? "429" : "200", "messages.create, streamed");
    } else if (x < 0.55) {
      const ms = draw(g.median, g.sigma);
      const tokOut = Math.max(40, Math.round(ms * 0.35));
      add(g, "in", "res", g.model, 0, tokOut, ms, tokOut * 6, r() < 0.015 ? "529" : "200", "stop_reason: tool_use", { ttftMs: Math.max(60, Math.round(ms * (0.12 + r() * 0.3))) });
    } else if (x < 0.75) {
      const [tool, med] = pickOf(g.tools);
      const bad = r() < 0.06;
      add(g, "out", "tool", g.model, 0, 0, draw(med, 0.9), 300 + Math.floor(r() * 900), bad ? "error" : "ok", `tool_use: ${tool}`, { tool });
    } else if (x < 0.95) {
      const [server, tool, med] = pickOf(g.servers);
      const bad = r() < 0.05;
      add(g, "out", "mcp", "", 0, 0, draw(med, 0.9), 400 + Math.floor(r() * 9000), bad ? "error" : "ok", `${tool}, ${server} server`, { tool, server });
    } else {
      const [skill, med] = pickOf(SKILLS);
      add(g, "out", "skill", "", 0, 0, draw(med, 0.8), 1500 + Math.floor(r() * 4500), "ok", `skill loaded: ${skill}`, { tool: skill });
    }
  }
  return out;
}

const MASK = "<masked>";
/** The provider a packet went to. */
export const providerOf = (p: TapPacket) => (p.agent === "claude" ? "anthropic" : p.agent === "codex" ? (p.model.startsWith("gpt") ? "openai-codex" : "local") : p.agent === "grok" ? "xai" : "local");
const reqId = (p: TapPacket, pre: string) => `${pre}${(p.n * 2654435761 >>> 0).toString(16).padStart(8, "0")}${(p.n * 40503 >>> 0).toString(16).padStart(6, "0")}`;

/** The headers a packet carries, per provider. Secrets (authorization, api keys, cookies, account ids) are masked here, the way the backend
 * masks them before they leave the tap; the UI only ever shows what it is given. The beta flags, versions, User-Agent and session id are shown as sent. */
function headersOf(p: TapPacket): Attr[] {
  const h = (...pairs: [string, string][]): Attr[] => pairs.map(([name, value]) => ({ name, value }));
  const out = p.dir === "out";
  if (p.kind === "mcp") {
    return out
      ? h(["accept", "application/json, text/event-stream"], ["authorization", `Bearer ${MASK}`], ["content-type", "application/json"], ["mcp-protocol-version", "2025-06-18"], ["mcp-session-id", `mcp-${p.session}`], ["user-agent", "ahto-agent-tap/0.1"])
      : h(["content-type", "text/event-stream"], ["mcp-session-id", `mcp-${p.session}`], ["cache-control", "no-cache"]);
  }
  if (p.kind !== "req" && p.kind !== "res") return [];
  const sse = p.kind === "res" ? "text/event-stream; charset=utf-8" : "application/json";
  switch (providerOf(p)) {
    case "anthropic":
      return out
        ? h(["accept", "text/event-stream"], ["anthropic-beta", "interleaved-thinking-2025-05-14,prompt-caching-scope-2026-01-05"], ["anthropic-version", "2023-06-01"], ["content-type", "application/json"], ["user-agent", "claude-cli/2.1.0 (external, cli)"], ["x-api-key", MASK], ["x-claude-code-session-id", p.session])
        : h(["cache-control", "no-cache"], ["content-type", sse], ["request-id", reqId(p, "req_")], ["anthropic-ratelimit-requests-remaining", "3991"], ["set-cookie", `_cfuvid=${MASK}; Path=/; HttpOnly; Secure`], ["x-envoy-upstream-service-time", String(Math.max(1, p.ttftMs ?? 200))]);
    case "openai-codex":
      return out
        ? h(["accept", "text/event-stream"], ["authorization", `Bearer ${MASK}`], ["chatgpt-account-id", MASK], ["content-type", "application/json"], ["openai-beta", "responses=experimental"], ["originator", "codex_cli_rs"], ["session_id", p.session], ["user-agent", "codex_cli_rs/0.46.0"])
        : h(["content-type", sse], ["openai-processing-ms", String(Math.max(1, p.ttftMs ?? 300))], ["x-request-id", reqId(p, "")], ["x-ratelimit-remaining-requests", p.status === "429" ? "0" : "4998"], ...(p.status === "429" ? ([["retry-after", "2"]] as [string, string][]) : []), ["set-cookie", `__cf_bm=${MASK}; Path=/; HttpOnly; Secure`]);
    case "xai":
      return out
        ? h(["accept", "text/event-stream"], ["authorization", `Bearer ${MASK}`], ["content-type", "application/json"], ["user-agent", "grok-cli/0.3.1"], ["x-session-id", p.session])
        : h(["content-type", sse], ["x-request-id", reqId(p, "")], ["x-ratelimit-remaining-requests", "1799"]);
    default:
      return out
        ? h(["accept", "application/json"], ["content-type", "application/json"], ["user-agent", p.agent === "local/ollama" ? "codex_cli_rs/0.46.0" : "grok-cli/0.3.1"], ["x-session-id", p.session])
        : h(["content-type", p.agent === "local/ollama" ? "application/x-ndjson" : sse], ["server", p.agent === "local/ollama" ? "ollama" : "llama.cpp"]);
  }
}

export const PACKETS: TapPacket[] = (() => {
  const hand = HAND.map((p) => ({ ...p, ...(toolOf(p) ? { tool: toolOf(p), ...(p.kind === "mcp" ? { server: "ahto" } : {}) } : {}), ...(ttftOf(p) ? { ttftMs: ttftOf(p) } : {}) }));
  return [...hand, ...generated(hand.length + 1)].map((p) => ({ ...p, headers: headersOf(p) }));
})();

/** Latency and time to first token of a set of packets: the count, then the p50, p95 and p99 of each (nearest rank), from the packets alone. */
export type Quantiles = { p50: number; p95: number; p99: number } | null;
/** The backend's summary of a traffic window (RFC 0045): exact nearest-rank percentiles over a 4,096-packet ring, in GetAgentEfficiency rows,
 * ListAgentTraffic and every WatchAgentTraffic summary frame. */
export type AgentSummary = { latency_ms: Quantiles; ttft_ms: Quantiles };
export type TapStats = { n: number; latency: Quantiles; ttft: Quantiles; calls: number };
const quantiles = (xs: number[]): Quantiles => (xs.length ? { p50: percentile(xs, 50), p95: percentile(xs, 95), p99: percentile(xs, 99) } : null);
/** The count and percentiles of a set of packets. When the backend sent a summary for exactly this set, its percentiles are read as sent;
 * otherwise they are worked out from the packets with the shared `percentile` helper. */
export function tapStats(packets: readonly TapPacket[], summary?: AgentSummary): TapStats {
  const lat = packets.map((p) => p.ms).filter((ms) => ms > 0);
  return {
    n: packets.length,
    calls: lat.length,
    latency: summary ? summary.latency_ms : quantiles(lat),
    ttft: summary ? summary.ttft_ms : quantiles(packets.flatMap((p) => (p.ttftMs ? [p.ttftMs] : []))),
  };
}
/** What the mock backend sends with the whole window: the summary frame, here worked out once from the sample. */
export const SUMMARY: AgentSummary = (() => {
  const s = tapStats(PACKETS);
  return { latency_ms: s.latency, ttft_ms: s.ttft };
})();

export const TURN_ID = "cc-7f3a-14";
export const TURN = {
  id: TURN_ID,
  agent: "claude",
  session: "cc-7f3a",
  model: CS,
  provider: "Anthropic",
  latencyMs: 6840,
  modelCalls: 2,
  toolCalls: 2,
  ttftMs: 812,
  tokIn: 40324,
  toolDefBytes: "28.7 KB",
  packets: 14,
  tokOut: 1616,
  cacheRead: 29760,
  cachePct: "73.8%",
  started: "14:02:10.500",
  capture: "Gateway",
};

const T0 = Date.parse("2026-12-04T14:02:10.500Z");
const iso = (ms: number) => new Date(T0 + ms).toISOString();
const at = (k: string, v: string) => ({ key: k, value: v });
let seq = 0;
function sp(parent: string, name: string, service: string, kind: string, ms: number, dur: number, attrs: [string, string][], error = false): Span {
  seq++;
  return { span_id: `s${String(seq).padStart(2, "0")}`, parent_span_id: parent, name, service, kind, start: iso(ms), duration_us: String(dur * 1000), error, status_message: "", attributes: attrs.map(([k, v]) => at(k, v)), events: [], code: null };
}

/** The turn as OpenTelemetry GenAI spans: the Debugger's waterfall and inspector read them as any other trace. */
export const TURN_SPANS: Span[] = (() => {
  seq = 0;
  const root = sp("", "claude turn 14", "claude", "server", 0, 6840, [["tap.kind", "turn"], ["gen_ai.agent.name", "claude"], ["gen_ai.conversation.id", "cc-7f3a"], ["tap.capture", "Gateway"]]);
  const m1 = sp(root.span_id, "messages.create, call 1", "anthropic", "client", 0, 2140, [
    ["tap.kind", "model"], ["gen_ai.system", "anthropic"], ["gen_ai.request.model", CS], ["gen_ai.usage.input_tokens", "18,420"], ["gen_ai.usage.output_tokens", "412"],
    ["gen_ai.usage.cache_read_input_tokens", "14,880"], ["gen_ai.response.finish_reasons", "tool_use"], ["tap.tools_offered", "12"], ["tap.time_to_first_token", "812 ms"], ["http.response.status_code", "200"], ["tap.request_body", "[redacted: 61,230 chars]"],
  ]);
  const t1 = sp(root.span_id, "tool_use source_get_file", "claude", "internal", 2160, 150, [
    ["tap.kind", "tool"], ["gen_ai.tool.name", "source_get_file"], ["gen_ai.tool.call.id", "toolu_01"], ["tool.arguments.repository", "acme/checkout-api"], ["tool.arguments.path", "[redacted path]"],
    ["tool.arguments.start_line", "40"], ["tool.arguments.end_line", "88"], ["tool.result", "[redacted: 2,310 chars], 49 lines"],
  ]);
  const c1 = sp(t1.span_id, "tools/call source_get_file", "ahto mcp", "server", 2171, 38, [["tap.kind", "mcp"], ["mcp.method.name", "tools/call"], ["jsonrpc.request.id", "41"], ["tap.bytes", "1,120"]]);
  const t2 = sp(root.span_id, "tool_use relevant_tests", "claude", "internal", 2330, 71, [
    ["tap.kind", "tool"], ["gen_ai.tool.name", "relevant_tests"], ["gen_ai.tool.call.id", "toolu_02"], ["tool.arguments.repository", "acme/checkout-api"], ["tool.arguments.symbol", "[redacted: 22 chars]"], ["tool.result", "6 tests, 1 command"],
  ]);
  const c2 = sp(t2.span_id, "tools/call relevant_tests", "ahto mcp", "server", 2341, 58, [["tap.kind", "mcp"], ["mcp.method.name", "tools/call"], ["jsonrpc.request.id", "42"], ["tap.bytes", "9,340"]]);
  const m2 = sp(root.span_id, "messages.create, call 2", "anthropic", "client", 2500, 4340, [
    ["tap.kind", "model"], ["gen_ai.system", "anthropic"], ["gen_ai.request.model", CS], ["gen_ai.usage.input_tokens", "21,904"], ["gen_ai.usage.output_tokens", "1,204"],
    ["gen_ai.usage.cache_read_input_tokens", "14,880"], ["gen_ai.response.finish_reasons", "end_turn"], ["http.response.status_code", "200"], ["tap.response_body", "[redacted: 4,102 chars]"],
  ]);
  return [root, m1, t1, c1, t2, c2, m2];
})();

/** The first response's stream: each event name with how many arrived and when (ms into the stream's turn). */
export const SSE_EVENTS: [name: string, count: number, from: number, to: number, kind: string][] = [
  ["message_start", 1, 604, 604, "event"],
  ["content_block_start", 3, 790, 1230, "event"],
  ["content_block_delta (text)", 9, 812, 1180, "delta"],
  ["content_block_stop", 3, 1210, 2030, "event"],
  ["content_block_delta (input_json)", 22, 1260, 2110, "delta"],
  ["ping", 1, 1500, 1500, "ping"],
  ["message_delta", 1, 2132, 2132, "event"],
  ["message_stop", 1, 2140, 2140, "event"],
];
export const SSE_SPANS: Span[] = (() => {
  seq = 100;
  const root = sp("", "response stream, 41 events", "gateway", "server", 0, 2140, [["tap.kind", "stream"], ["http.response.status_code", "200"], ["tap.time_to_first_token", "812 ms"]]);
  const kids = SSE_EVENTS.map(([name, n, from, to, kind]) =>
    sp(root.span_id, n > 1 ? `${name} x${n}` : name, "gateway", "internal", from, Math.max(to - from, 4), [["tap.kind", kind], ["sse.event", name.replace(/ \(.*/, "")], ["sse.count", String(n)], ["sse.first", `+${from} ms`], ["sse.last", `+${to} ms`]]),
  );
  // One SpanEvent per SSE event, in arrival order, as the gateway records them.
  let k = 0;
  for (const [name, n, from, to] of SSE_EVENTS) {
    for (let i = 0; i < n; i++) {
      k++;
      const t = n > 1 ? from + Math.round(((to - from) * i) / (n - 1)) : from;
      root.events.push({ name: name.replace(/ \(.*/, ""), time: iso(t), attributes: [at("sse.index", String(k)), at("sse.bytes", String(60 + ((k * 37) % 140)))] });
    }
  }
  return [root, ...kids];
})();

export const TOOL_CALLS = [
  { id: "toolu_01", tool: "source_get_file", source: "MCP (ahto)", args: "repository, path, start_line, end_line", result: "49 lines, 2,310 chars", ms: 150, status: "ok" },
  { id: "toolu_02", tool: "relevant_tests", source: "MCP (ahto)", args: "repository, symbol", result: "6 tests, 1 command", ms: 71, status: "ok" },
];

export const RAW: { head: string; lines: [string, string][] }[] = [
  { head: "POST /anthropic/v1/messages", lines: [["upstream", "provider, TLS"]] },
  {
    head: "Request body",
    lines: [
      ["model", '"claude-sonnet-5-5"'], ["stream", "true"], ["max_tokens", "8192"], ["system", '"[redacted: 3,906 chars]"'], ["messages", "14 items"],
      ["messages[0]", 'user  "[redacted: 1,284 chars]"'], ["messages[12]", 'assistant  "[redacted: 702 chars]"'], ["messages[13]", 'user  "[redacted: 1,284 chars]"'], ["tools", "12 definitions, 7,180 tokens"],
    ],
  },
  {
    head: "Response (stream, 41 events)",
    lines: [
      ["type", '"message"'], ["stop_reason", '"tool_use"'], ["content[0]", 'text  "[redacted: 96 chars]"'], ["content[1]", 'tool_use  source_get_file  input "[redacted: 138 chars]"'],
      ["content[2]", 'tool_use  relevant_tests  input "[redacted: 74 chars]"'], ["usage.input_tokens", "18,420"], ["usage.cache_read_input_tokens", "14,880"], ["usage.output_tokens", "412"],
    ],
  },
];

export type Offer = { name: string; kind: "tool" | "skill"; defBytes: number; offered: number; loaded: number; called: number; errored: number; retries: number; median: number };
/** Bytes are what the gateway sees; a token count from them is an estimate (about 4 bytes to a token). */
export const BYTES_PER_TOKEN = 4;
const O = (name: string, defTokens: number, called: number, errored: number, retries: number, _ignored: number, median: number): Offer => ({ name, kind: "tool", defBytes: defTokens * BYTES_PER_TOKEN, offered: 120, loaded: 120, called, errored, retries, median });
export const OFFERS: Offer[] = [
  O("source_list_repositories", 640, 14, 0, 0, 2, 1180),
  O("source_get_file", 520, 96, 5, 4, 9, 2310),
  O("explain_symbol", 610, 22, 3, 3, 2, 1640),
  O("impact", 480, 11, 0, 0, 1, 1420),
  O("relevant_tests", 590, 13, 1, 1, 0, 980),
  O("explain_change", 470, 0, 0, 0, 0, 0),
  O("security_list_findings", 560, 0, 0, 0, 0, 0),
  O("fs.read_file", 430, 58, 2, 2, 11, 1870),
  O("fs.write_file", 410, 0, 0, 0, 0, 0),
  O("shell.exec", 920, 71, 9, 7, 6, 640),
  O("web.fetch", 780, 0, 0, 0, 0, 0),
  O("git.diff", 770, 0, 0, 0, 0, 0),
  ...(
    [["ahto-mcp", 310, 24, 18, 0, 0, 5420], ["pdf", 190, 3, 2, 0, 0, 3900], ["release-notes", 150, 6, 4, 1, 0, 2100]] as const
  ).map(([name, d, l, c, e, r, m]): Offer => ({ name, kind: "skill", defBytes: d * BYTES_PER_TOKEN, offered: 120, loaded: l, called: c, errored: e, retries: r, median: m })),
];

export type TapSession = { id: string; agent: string; provider: string; model: string; started: string; turns: number; tokIn: number | null; tokOut: number | null; source: "Gateway" | "Hooks" | "OTel" | "Transcript"; approx?: boolean; bodies: "off" | "masked" };
export const SESSIONS: TapSession[] = [
  { id: "cc-7f3a", agent: "claude", provider: "Anthropic", model: CS, started: "13:48", turns: 15, tokIn: 412380, tokOut: 21940, source: "Gateway", bodies: "off" },
  { id: "cc-e5a0", agent: "claude", provider: "Anthropic", model: "claude-haiku-5-5", started: "13:58", turns: 6, tokIn: 28410, tokOut: 1720, source: "Gateway", bodies: "masked" },
  { id: "cx-2b9e", agent: "codex", provider: "OpenAI", model: "gpt-5-codex", started: "13:41", turns: 22, tokIn: 236900, tokOut: 12480, source: "Gateway", bodies: "off" },
  { id: "cx-c4d7", agent: "codex", provider: "LM Studio, local", model: "qwen2.5-coder-14b", started: "13:55", turns: 5, tokIn: 21050, tokOut: 3060, source: "Gateway", bodies: "off" },
  { id: "gk-91c4", agent: "grok", provider: "xAI", model: "grok-4-code", started: "13:52", turns: 9, tokIn: 58200, tokOut: 5410, source: "Gateway", bodies: "off" },
  { id: "gk-a2f6", agent: "grok", provider: "xAI", model: "grok-4-code", started: "13:44", turns: 4, tokIn: null, tokOut: null, source: "Hooks", bodies: "off" },
  { id: "ol-5d10", agent: "local/ollama", provider: "Ollama, local", model: "llama3.1:8b", started: "13:30", turns: 11, tokIn: 44200, tokOut: 6310, source: "OTel", bodies: "off" },
  { id: "lc-3a88", agent: "local/llama.cpp", provider: "llama.cpp, local", model: "gemma-3-12b-q4", started: "13:20", turns: 8, tokIn: 31600, tokOut: 4120, source: "Transcript", approx: true, bodies: "off" },
];

export const SOURCES: { name: TapSession["source"]; how: string; sees: string; blind: string }[] = [
  { name: "Gateway", how: "The agent's base URL points at ahto. Requests are forwarded upstream and the response stream is decoded.", sees: "Every request and response, tokens, cache reads, latency, time to first token, tool_use blocks.", blind: "Tools the agent runs on its own machine, unless they are MCP calls through ahto." },
  { name: "Hooks", how: "The agent calls a hook before and after each tool.", sees: "Tool name, arguments and duration for every tool the agent runs.", blind: "Model requests, tokens and cache. The hook runs outside the conversation." },
  { name: "OTel", how: "The agent exports OpenTelemetry spans to ahto's OTLP intake.", sees: "Requests as spans with the token counts the agent reports.", blind: "Time to first token, the stream's events and anything the agent does not export." },
  { name: "Transcript", how: "ahto reads the agent's transcript file as it grows.", sees: "The text of each turn (redacted) and the tools called, after the turn ends.", blind: "Live timing and the wire. Tokens are an estimate." },
];
export const CAPS: { name: TapSession["source"]; cells: string[] }[] = [
  { name: "Gateway", cells: ["Yes, decoded", "Yes", "Yes, with time to first token", "Yes, with cache reads", "Yes, from tool_use blocks", "With the MCP call log"] },
  { name: "Hooks", cells: ["No", "No", "Tool duration only", "No", "Yes, with arguments", "Yes"] },
  { name: "OTel", cells: ["No", "No", "Per request, no first token", "Yes, as reported", "As spans", "As spans"] },
  { name: "Transcript", cells: ["Text of turns, redacted", "No", "No", "Approximate", "Yes, after the turn", "Names only"] },
];
export const CAP_COLS = ["Bodies", "Headers", "Latency", "Tokens and cache", "Tool calls", "MCP calls"];

export const CONNECT: [agent: string, env: string][] = [
  ["Claude Code", "ANTHROPIC_BASE_URL=http://localhost:7411/anthropic"],
  ["Codex", "OPENAI_BASE_URL=http://localhost:7411/openai/v1"],
  ["Grok CLI", "GROK_BASE_URL=http://localhost:7411/xai"],
  ["Ollama", "OLLAMA_HOST=http://localhost:7411/ollama"],
  ["LM Studio", "OPENAI_BASE_URL=http://localhost:7411/lmstudio/v1"],
  ["llama.cpp", "OPENAI_BASE_URL=http://localhost:7411/llamacpp/v1"],
  ["OpenTelemetry", "OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:7411/otlp"],
];
