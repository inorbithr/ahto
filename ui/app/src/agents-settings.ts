// The Agents pane's data: the agents.* rows of GET /v1/settings (RFC 0011), grouped by agent and by MCP
// server, the saves it sends to POST /v1/settings, and the ready state from GET /v1/agents (RFC 0016).
// No JSX, so node --test can load it (test/agents-settings.test.ts).
//
// The server owns every rule: what is editable and why not, which secret shows only as a fingerprint,
// what applies live and what after a restart. This file only groups rows and spells values as YAML.
import { type Agent, type Agents, askAgent, listAgents } from "./agents.ts";
import { type Info, READ_ONLY, call } from "./api.ts";

/** One row of ListSettings, as the gateway writes it (protobuf JSON, snake case, every field). */
export type Setting = {
  key: string;
  /** The value in effect, as one line of YAML; a secret is "sha256:" and 12 hex characters. */
  value: string;
  /** The value the files give now: differs from `value` while `pending`. */
  next_value: string;
  default_value: string;
  source: string;
  source_file: string;
  env: string;
  apply: "live" | "restart" | string;
  editable: boolean;
  locked_reason: string;
  secret: boolean;
  pending: boolean;
  kind: string;
};
export type SettingsList = { settings: Setting[]; writable: boolean; read_only_reason: string; saved_file: string; restart_needed: boolean };
export type Saved = { settings: SettingsList; applied: string[]; restart: string[] };
/** One agent as GET /v1/agents lists it, and the list (agents.ts, which Home's picker reads too). */
export type AgentState = Agent;
export type AgentsList = Agents;
export { listAgents };

export const listSettings = (signal?: AbortSignal) => call<SettingsList>("/v1/settings", { signal });
/** One save: every value as YAML text, and the keys to take out of the saved file. All or nothing. */
export const saveSettings = (values: Record<string, string>, unset: string[] = []) =>
  call<Saved>("/v1/settings", { method: "POST", headers: { "content-type": "application/json" }, body: JSON.stringify({ values, unset }) });

/** The built-in agents, in the order src/agent/settings.go names them. */
export const BUILTINS = ["claude", "codex", "grok", "mistral", "ollama", "deepseek"] as const;
/** The agents that run a signed-in CLI; the rest are API agents. */
export const CLI_AGENTS: readonly string[] = ["claude", "codex"];
/** The maps the pane edits one entry at a time (cli/settings.go, Options.Entries). */
export const CUSTOM = "agents.custom";
export const SERVERS = "agents.mcp.servers";

/** The protocols an API agent speaks. Anthropic first: it runs through the claude CLI with tools. */
export const PROTOCOLS: [string, string][] = [
  ["anthropic", "Anthropic (preferred)"],
  ["openai", "OpenAI-compatible"],
];

/** The built-ins' names as people write them. */
export const LABELS: Record<string, string> = { claude: "Claude", codex: "Codex", grok: "Grok", mistral: "Mistral", ollama: "Ollama", deepseek: "DeepSeek" };
export const labelOf = (name: string) => LABELS[name] ?? name;

/** The protocol an agent speaks: a CLI agent its own vendor's, an API agent its protocol row, or the server's
 *  default when the row is empty (anthropic for DeepSeek, openai for the rest: src/agent/settings.go). */
export function protocolOf(e: Entry): string {
  if (e.name === "claude" && !e.custom) return "anthropic";
  if (e.name === "codex" && !e.custom) return "openai";
  return valueOf(e, "protocol") || (!e.custom && e.name === "deepseek" ? "anthropic" : "openai");
}
export const protocolLabel = (p: string) => (p === "anthropic" ? "Anthropic" : "OpenAI-compatible");

/** The auth modes an agent takes, as Validate allows them. */
export function authsOf(name: string, custom: boolean): string[] {
  if (custom) return ["api_key", "none"];
  if (CLI_AGENTS.includes(name)) return ["subscription", "api_key"];
  if (name === "ollama") return ["none", "api_key"];
  return ["api_key"];
}

/** A one-line YAML value as text: quotes taken off, a flow list as its items. */
export function unquote(text: string | undefined): string {
  const t = (text ?? "").trim();
  if (t === "null" || t === "~") return "";
  if (t.startsWith('"') && t.endsWith('"')) {
    try {
      return JSON.parse(t) as string;
    } catch {
      return t.slice(1, -1);
    }
  }
  if (t.startsWith("'") && t.endsWith("'") && t.length >= 2) return t.slice(1, -1).replaceAll("''", "'");
  if (t.startsWith("[") && t.endsWith("]")) return t.slice(1, -1).split(",").map((x) => unquote(x)).filter(Boolean).join(" ");
  return t;
}

/** Text as a YAML string: JSON is YAML, so a key, a URL or a model name is never read as a number. */
export const yamlText = (s: string) => JSON.stringify(s);
/** A command line as a YAML list: words split on spaces. */
export const yamlList = (s: string) => JSON.stringify(s.trim().split(/\s+/).filter(Boolean));

/** One agent or one MCP server: its rows by field. A header's field is "headers.<Name>". */
export type Entry = { name: string; prefix: string; custom: boolean; fields: Record<string, Setting> };

const group = (rows: Setting[], prefix: string, custom: boolean): Entry[] => {
  const out = new Map<string, Entry>();
  for (const s of rows) {
    if (!s.key.startsWith(`${prefix}.`)) continue;
    const rest = s.key.slice(prefix.length + 1);
    const dot = rest.indexOf(".");
    if (dot < 1) continue;
    const name = rest.slice(0, dot);
    const e = out.get(name) ?? { name, prefix: `${prefix}.${name}`, custom, fields: {} };
    e.fields[rest.slice(dot + 1)] = s;
    out.set(name, e);
  }
  return [...out.values()];
};

/** The built-in agents' rows, in BUILTINS order, then the custom agents', by name. */
export function agentsOf(rows: Setting[]): Entry[] {
  const builtins = group(rows, "agents", false).filter((e) => (BUILTINS as readonly string[]).includes(e.name));
  builtins.sort((a, b) => BUILTINS.indexOf(a.name as never) - BUILTINS.indexOf(b.name as never));
  const custom = group(rows, CUSTOM, true).sort((a, b) => a.name.localeCompare(b.name));
  return [...builtins, ...custom];
}

/** The MCP servers' rows, by name. */
export const serversOf = (rows: Setting[]): Entry[] => group(rows, SERVERS, false).sort((a, b) => a.name.localeCompare(b.name));

/** A field's value as the files give it now (what a save changed), as text. */
export const valueOf = (e: Entry, field: string) => unquote(e.fields[field]?.next_value);

/** A header's names on a server entry. */
export const headersOf = (e: Entry) =>
  Object.keys(e.fields)
    .filter((f) => f.startsWith("headers."))
    .map((f) => f.slice("headers.".length));

/** The variable an agent's key may come from: AHTO_AGENTS_<NAME>_API_KEY (agent.CustomKeyEnv). A built-in's
 *  row names it too; an entry row has none, so it is spelt here the same way. */
export const keyEnv = (name: string) => `AHTO_AGENTS_${name.toUpperCase().replace(/[-.]/g, "_")}_API_KEY`;

/** Why a new entry's name is refused, or "": sandbox.ValidID, and no built-in name for an agent. */
export function nameProblem(name: string, taken: string[], agent: boolean): string {
  if (!name) return "Give it a name.";
  if (!/^[A-Za-z0-9][A-Za-z0-9-]{0,59}$/.test(name)) return "A name is 1 to 60 letters, digits and dashes, not starting with a dash.";
  if (agent && (BUILTINS as readonly string[]).includes(name)) return `${name} is a built-in agent.`;
  if (taken.includes(name)) return `${name} is taken.`;
  return "";
}

/** The values that add a custom agent. Enabled is set: an entry is off until it says so. */
export function newAgent(name: string, a: { protocol: string; base_url: string; model: string; api_key: string }): Record<string, string> {
  const at = `${CUSTOM}.${name}`;
  const v: Record<string, string> = { [`${at}.enabled`]: "true", [`${at}.protocol`]: yamlText(a.protocol), [`${at}.base_url`]: yamlText(a.base_url.trim()) };
  if (a.model.trim()) v[`${at}.model`] = yamlText(a.model.trim());
  if (a.api_key) v[`${at}.api_key`] = yamlText(a.api_key);
  return v;
}

/** "Name: value" lines as headers; a line without a colon is skipped. */
export function headerLines(text: string): [string, string][] {
  return text
    .split("\n")
    .map((l) => l.trim())
    .filter((l) => l.includes(":"))
    .map((l) => {
      const i = l.indexOf(":");
      return [l.slice(0, i).trim(), l.slice(i + 1).trim()] as [string, string];
    })
    .filter(([k]) => k);
}

/** The values that add an MCP server: a URL (streamable HTTP) with its headers, or a command line (stdio)
 *  with its environment. Both kinds of value are secrets on the server, shown back as fingerprints. */
export function newServer(name: string, kind: "url" | "command", target: string, pairs: string): Record<string, string> {
  const at = `${SERVERS}.${name}`;
  const t = target.trim();
  const v: Record<string, string> = kind === "url" ? { [`${at}.url`]: yamlText(t) } : { [`${at}.command`]: yamlList(t) };
  v[`${at}.enabled`] = "true";
  for (const [k, x] of headerLines(pairs)) v[`${at}.${kind === "url" ? "headers" : "env"}.${k}`] = yamlText(x);
  return v;
}

/** The agents.* rows a save changed that wait for a restart. */
export const pendingOf = (rows: Setting[]) => rows.filter((s) => s.pending && s.key.startsWith("agents."));

/** A test of a running agent: the existing Ask (POST /v1/agents/{name}/ask) with a one-word prompt and one turn,
 *  so a test is an ordinary run in the run table, not a second code path. */
export const askTest = (name: string) => askAgent(name, "Reply with the single word ok.", { max_turns: 1 });

/** POST /v1/agents/mcp-servers/{name}/test (AgentService.TestMCPServer): the gateway opens one saved MCP server, runs
 *  initialize and tools/list and answers. A server that fails is `ok` false with `error` (headers masked), not an HTTP error. */
export type McpTest = { ok?: boolean; tool_count?: number; tools?: string[]; error?: string };
export const testMcp = (name: string) =>
  call<McpTest>(`/v1/agents/mcp-servers/${encodeURIComponent(name)}/test`, { method: "POST", headers: { "content-type": "application/json" }, body: "{}" });

/** The result line under an MCP server's Test: "3 tools: a, b, c" (the first names, then "…" when there are more), or
 *  "Failed: <error>". Needs no chat agent, so it never says anything about one. */
export function mcpTestLine(r: McpTest): string {
  if (!r.ok) return `Failed: ${r.error || "the server did not answer"}`;
  const n = r.tool_count ?? 0;
  const names = r.tools ?? [];
  return `${n} tool${n === 1 ? "" : "s"}${names.length ? `: ${names.join(", ")}${n > names.length ? ", …" : ""}` : ""}`;
}

/** Whether an MCP server's card offers Test: the gateway takes the call (`denied` is TestMCPServer in GetInfo's
 *  denied_rpcs), it is not a public gateway (`isPublic` null while GetInfo is unanswered counts as not yet), and the
 *  server's row is not locked (`lockOf`: the page's reason, else the row's). The one rule the card reads. */
export const showsMcpTest = (s: Setting | undefined, g: Gate, o: { denied: boolean; isPublic: boolean | null }): boolean =>
  !o.denied && o.isPublic === false && !lockOf(s, g);

/** Why the pane only shows, or "". Remote callers have no sign-in, so a gateway open to them changes agents
 *  and keys in its config file only; a public gateway and one with no saved file refuse every save. */
export function readOnlyReason(list: SettingsList | null, info: Info | null | undefined): string {
  if (info?.public) return "This is a public ahto: its agents are set in its config file.";
  if (info?.allow_remote) return "Other machines can call this gateway, so agents and keys are changed in its config file, not here.";
  if (list && !list.writable) return `Read only: ${list.read_only_reason}.`;
  return "";
}

// ---------------------------------------------------------------- what may change

/** What a control needs to know about the page: the page's own reason (public, open to other machines, or "Asking the
 *  gateway"), the list's `writable` and `read_only_reason`, and whether `UpdateSettings` is in GetInfo's `denied_rpcs`
 *  (api.ts RPC.updateSettings). settings.tsx builds it once; the controls read it from the edit context. */
export type Gate = { why: string; list: Pick<SettingsList, "writable" | "read_only_reason"> | null; denied?: boolean };

/** Why nothing on the page can change, or "": the same three signals as `readOnlyReason`, plus the refused RPC. */
export const pageLock = (g: Gate): string => g.why || readOnlyReason(g.list as SettingsList | null, null) || (g.denied ? READ_ONLY : "");

/** Why this one row cannot change, in the gateway's own words, or "". `locked_reason` wins; `editable` false with no reason is
 *  "Set elsewhere". */
export const rowLock = (s: Setting): string => s.locked_reason || (s.editable ? "" : "Set elsewhere.");

/** Why one row cannot be changed, or "": the page's reason, else the row's. The one lock the generic rows and the cards use. */
export const lockOf = (s: Setting | undefined, g: Gate): string => pageLock(g) || (s ? rowLock(s) : "Not a setting of this gateway.");

// ---------------------------------------------------------------- what the cards show, and Remove

const isServer = (e: Entry) => e.prefix.startsWith(`${SERVERS}.`);
const isCli = (e: Entry) => !e.custom && CLI_AGENTS.includes(e.name);

/** Whether an agent's card has an API key field: a custom API always, a CLI agent only on the key sign-in, an API agent
 *  unless it takes none. The one place that says it: the card and `cardFields` both read it. */
export const usesKeyOf = (e: Entry): boolean => (e.custom ? true : isCli(e) ? valueOf(e, "auth") === "api_key" : valueOf(e, "auth") !== "none");

/** How the card shows the base URL: "edit" with a control, "text" as one read only line (an API agent that has one), or not at all. */
export const baseUrlOf = (e: Entry): "edit" | "text" | null =>
  e.custom || e.name === "ollama" || (isCli(e) && usesKeyOf(e)) ? "edit" : !isCli(e) && valueOf(e, "base_url") ? "text" : null;

/** The fields of an entry its card shows (views/agents-pane.tsx renders from this list, so the generic Settings rows, which
 *  leave out only these, can not hide a key the card does not show). An MCP server shows its switch, its URL or command and its
 *  header or environment values. */
export function cardFields(e: Entry): string[] {
  if (isServer(e)) {
    const pairs = Object.keys(e.fields).filter((f) => (valueOf(e, "url") ? f.startsWith("headers.") : f.startsWith("env.")));
    return ["enabled", valueOf(e, "url") ? "url" : "command", ...pairs];
  }
  const cli = isCli(e);
  return [
    "enabled",
    ...(cli ? ["auth"] : []),
    ...(e.name === "deepseek" || e.custom ? ["protocol"] : []),
    ...(usesKeyOf(e) ? ["api_key"] : []),
    ...(baseUrlOf(e) ? ["base_url"] : []),
    ...(cli ? ["sandbox"] : []),
    "model",
  ];
}

/** Whether the Agents pane shows a key on a card, so the generic rows leave it out: the pane's own switches (`agents.enabled`,
 *  `agents.default`), the maps it edits one entry at a time, and a field of an entry whose card shows that field. */
export function inCards(key: string, entries: Entry[]): boolean {
  if (key === "agents.enabled" || key === "agents.default" || key === CUSTOM || key === SERVERS) return true;
  const e = entries.find((x) => key.startsWith(`${x.prefix}.`));
  return !!e && cardFields(e).includes(key.slice(e.prefix.length + 1));
}

/** What Remove does for an agent or MCP server. It unsets the entry's whole prefix, so it is refused as a whole, with each
 *  reason, when the page or any one field of the entry is locked: removing only the unlocked fields would leave an entry
 *  half there (a key kept for an agent that has lost its URL, say), which is harder to read than the lock. */
export type RemovePlan = { refused: string; ask: string; keyStored: boolean };
export function removePlan(e: Entry, g: Gate): RemovePlan {
  const what = isServer(e) ? `the MCP server ${e.name}` : e.name;
  const locked = Object.entries(e.fields)
    .map(([f, s]) => [f, rowLock(s)] as const)
    .filter(([, why]) => why);
  const refused = pageLock(g) || (locked.length ? `Cannot remove ${what}: ${locked.map(([f, why]) => `${f} is locked (${why})`).join("; ")}.` : "");
  const stored = Object.entries(e.fields).some(([f, s]) => (f === "api_key" || f.startsWith("headers.") || f.startsWith("env.")) && s.secret && /^sha256:/.test(unquote(s.next_value || s.value)));
  const goes = isServer(e) ? "Its stored header and environment values are removed too." : "Its stored API key is removed too.";
  return { refused, keyStored: stored, ask: `Remove ${what}? ${stored ? `${goes} ` : ""}${isServer(e) ? "Agents lose its tools" : "It stops"} after a restart.` };
}
