// The coding agents ahto can run (proto/ahto/agent/v1/agent.proto): the list Home's agent picker and the
// Agents pane show, and the one-shot Ask that Home's ask bar and the pane's Test send. The agents are keys in
// ahto's config file; Settings › Agents (agents-settings.ts) changes them. The runs an agent made are
// debug.ts's listRuns.
import { call } from "./api.ts";
import { localStore, writeSafe } from "./local.ts";

/** One agent as GET /v1/agents gives it (REST JSON: proto field names, every field present). */
export type Agent = {
  name: string;
  kind: string;
  auth: string;
  model: string;
  sandbox: string;
  enabled: boolean;
  ready: boolean;
  reason: string;
  version: string;
};
export type Agents = { agents: Agent[]; default_agent: string };

const opt = (signal?: AbortSignal) => (signal ? { signal } : undefined);

export const listAgents = (signal?: AbortSignal) =>
  call<Partial<Agents>>("/v1/agents", opt(signal)).then((r) => ({ agents: r.agents ?? [], default_agent: r.default_agent ?? "" }));

/** An agent's answer. Token counts are int64, so the gateway sends them as strings. */
export type AskAnswer = { text: string; run_id: string; usage?: { input_tokens?: string | number; output_tokens?: string | number } };

/** One question to `name`, answered when the agent is done. `max_turns` caps the agent's turns (0: its own). */
export const askAgent = (name: string, prompt: string, opts: { signal?: AbortSignal; max_turns?: number } = {}) =>
  call<Partial<AskAnswer>>(`/v1/agents/${encodeURIComponent(name)}/ask`, {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify(opts.max_turns ? { prompt, max_turns: opts.max_turns } : { prompt }),
    signal: opts.signal,
  }).then((r) => ({ ...r, text: r.text ?? "", run_id: r.run_id ?? "" }));

/** Who makes each agent's model, the only thing the picker says about it beside its name. */
const PROVIDER: Record<string, string> = {
  claude: "Anthropic",
  codex: "OpenAI",
  grok: "xAI",
  mistral: "Mistral",
  deepseek: "DeepSeek",
  ollama: "Local",
};
export const providerOf = (name: string) => PROVIDER[name] ?? "Local";

/** Each agent's mark: a round letter in its maker's colour, text in a colour that reads on it. */
const TONE: Record<string, { bg: string; fg: string }> = {
  claude: { bg: "var(--brand-amber)", fg: "#1a1a1a" },
  codex: { bg: "var(--tone-teal)", fg: "#fff" },
  grok: { bg: "var(--tone-violet)", fg: "#fff" },
  mistral: { bg: "var(--tone-red)", fg: "#fff" },
  deepseek: { bg: "var(--tone-blue)", fg: "#fff" },
};
export const toneOf = (name: string) => TONE[name] ?? null;

/** What a person sees about an agent's state: ready to ask, or off and why. */
export const stateOf = (a: Pick<Agent, "enabled" | "ready" | "reason">): { ready: boolean; text: string } =>
  a.ready ? { ready: true, text: "Ready" } : { ready: false, text: a.reason || (a.enabled ? "Not ready" : "Off") };

/** The agent this browser picked last, kept with the other per-browser choices (local.ts). */
export const PICK_KEY = "ahto.agent.pick";
export function readPick(): string {
  try {
    return localStore()?.getItem(PICK_KEY) ?? "";
  } catch {
    return "";
  }
}
export function writePick(name: string) {
  const st = localStore();
  if (st) writeSafe(st, PICK_KEY, name);
}

/** How Home's search card is asked. */
export type AskMode = "search" | "sql" | "agent";
export const MODE_KEY = "ahto.search.mode";
const isMode = (v: unknown): v is AskMode => v === "search" || v === "sql" || v === "agent";
export function readMode(): string {
  try {
    return localStore()?.getItem(MODE_KEY) ?? "";
  } catch {
    return "";
  }
}
export function writeMode(m: AskMode) {
  const st = localStore();
  if (st) writeSafe(st, MODE_KEY, m);
}

/** The side Home's search card shows: the address's `?mode=`, else this browser's last, else Agent when an agent
 *  can be asked (`ask`), else Search. Agent is never shown where it cannot be asked, whatever was asked for.
 *  `ask` is null while that is still being read: then nothing that depends on it is decided (null), so the card
 *  shows no side yet rather than a wrong one. */
export function modeOf(ask: boolean | null, url: string, saved: string): AskMode | null {
  const want = [url, saved].find(isMode);
  if (want === "agent") return ask === null ? null : ask ? "agent" : "search";
  if (want) return want;
  return ask === null ? null : ask ? "agent" : "search";
}

/** What the card treats as "an agent can be asked": the live answer until the person has focused or typed in the
 *  card (`frozen` then holds the answer of that moment), so the card never swaps sides under their hands. */
export const askUsed = (frozen: boolean | undefined, ask: boolean | null): boolean | null => (frozen === undefined ? ask : frozen);

/** Whether an agent can be asked, and why not. `why` is the reason it is off (`off`: the agent itself is) and `ready` is the agents that can be asked now; `allowed` whether
 *  the gateway lets this browser run agents; `canAsk` both; null while the gateway or the list is unread. */
export type Availability = { ready: Agent[]; allowed: boolean | null; canAsk: boolean | null; why: string; off: string };
export function availabilityOf(x: {
  pub: boolean | null;
  info: boolean;
  loading: boolean;
  error: string | null;
  denied: boolean;
  list: Agents | null;
  name: string;
}): Availability {
  const agents = x.list?.agents ?? [];
  const ready = agents.filter((a) => stateOf(a).ready);
  const allowed = x.info ? !x.denied : null;
  const agent = agents.find((a) => a.name === x.name);
  const state = agent ? stateOf(agent) : null;
  const off = !agent ? `${x.name || "No agent"} is not listed` : state && !state.ready ? `${x.name} is ${state.text === "Off" ? "off" : `off: ${state.text}`}` : "";
  const why =
    x.pub === true
      ? "Agents are off on this public server"
      : !agents.length
      ? x.error
        ? "Could not read the agents"
        : "No agents in ahto's config file"
      : off || (allowed === false ? "This gateway does not let this browser run agents" : "");
  const unread = x.pub === null || allowed === null || (x.pub === false && x.loading && !x.list && !x.error);
  const canAsk = x.pub === true ? false : unread ? null : allowed === true && ready.length > 0;
  return { ready, allowed, canAsk, why, off };
}

/** The agent to show picked: this browser's pick while the gateway still has it, else the gateway's default,
 *  else the first. */
export function pickedOf(list: Agents | null, pick: string): string {
  const names = list?.agents.map((a) => a.name) ?? [];
  if (names.includes(pick)) return pick;
  if (list && names.includes(list.default_agent)) return list.default_agent;
  return names[0] ?? "";
}

/** Where agents are turned on, keyed and tested: Settings › Agents. */
export const MANAGE_AGENTS = "#/settings?pane=agents";
