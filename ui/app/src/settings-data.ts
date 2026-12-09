// The settings Settings shows, as data, with the search and the file view. No JSX, so node --test can
// load it (test/settings.test.ts). The layout is in views/settings.tsx (2026-11-23).
//
// One model of a setting (2026-12-08, issue 1289): the API's `Setting`, one row of GET /v1/settings (value, default,
// source, live or restart, editable, locked_reason). A `SettingRow` is that row plus what only the page knows: the pane
// (from the key's prefix, `paneOfKey`), a label and a help line. Every key the gateway lists has exactly one row in
// exactly one pane (2026-12-08, study 0060, PRD 0002); the page keeps no key of its own, so the file view holds no
// key the gateway does not have.
import { type Setting, type SettingsList, authsOf, unquote, yamlText } from "./agents-settings.ts";

export type PaneId = "interface" | "lake" | "memory" | "agents" | "tasks" | "security" | "network" | "server" | "about";
/** A pane of the nav, in the order study 0060 proposes (approved 2026-12-08). */
export type Pane = { id: PaneId; label: string; blurb: string };

export const ALL: Pane[] = [
  { id: "interface", label: "Appearance", blurb: "This browser only: how ahto and its code look. Nothing here is sent to the gateway." },
  { id: "lake", label: "Lake and repositories", blurb: "Where the lake is kept, how often repositories sync and what a crawl keeps." },
  { id: "memory", label: "Memory and limits", blurb: "How much memory, time and work a query, a search or a parse may use." },
  { id: "agents", label: "Agents and MCP", blurb: "The agents that can run, where they run, and the tools the gateway lists to connected clients." },
  { id: "tasks", label: "Tasks, decisions and runs", blurb: "Issue filing, self-review, the decision provider and how long runs are kept." },
  { id: "security", label: "Security", blurb: "Who may call the gateway, the secrets and tokens it holds, how it reaches git, and advisory feeds." },
  { id: "network", label: "Network and sign-in", blurb: "The peer-to-peer node, its peers and who may sign in." },
  { id: "server", label: "Server", blurb: "Listening, TLS, surfaces, RPC rules, streams, rate limits, logging and the debugger." },
  { id: "about", label: "Config file and About", blurb: "The configuration as YAML, and what is running here and whether it is healthy." },
];

/** Links from before the nine panes: where each old pane id lands now. */
export const OLD_PANES: Record<string, PaneId> = { mode: "interface", general: "server", gateway: "server", backends: "server", developer: "about" };

/** Words a pane answers to beyond its rows, so the search finds panes made of panels. */
export const EXTRA: Record<PaneId, string> = {
  lake: "repositories sync schedule per repository next sync holds size",
  memory: "",
  agents:
    "agents claude codex grok mistral ollama deepseek subscription api key sign in model sandbox default custom api protocol anthropic openai base url mcp servers tools headers environment test",
  tasks: "",
  security: "",
  network: "",
  interface:
    "appearance theme light dark system syntax highlighting code theme github solarized high contrast font size line height wrap long lines line numbers developer mode simple keys info layout reset local storage browser inspector preview",
  server: "services ready descriptors reflection arrow duckdb_arrow build tag backends surfaces on",
  about: "file yaml config text ahto config version build commit go runtime host os arch uptime started update health help shortcuts tasks ports surfaces services api links",
};

/** What a public server does not show (ADR 0005): the listen address and the lake's directory. GetInfo.listen is
 *  empty there, so the page says "hidden", never a default. */
export const HIDDEN = "hidden on a public server";
/** The gateway marks every hidden row with value "" and this locked_reason (issue 1292); that is the signal. The list
 *  below is the fallback for an older gateway that does not mark them, and the rows kept back while `public` is unknown. */
export const HIDDEN_ON_PUBLIC = ["protocol.listen", "lake.dir"];
const PATHLIKE = /(^|\.)(listen|dir|path)$/;
/** True for a row the gateway marks hidden on a public server. */
export const marked = (s: { locked_reason: string }) => s.locked_reason === HIDDEN;
/** The keys to keep out of the file view and out of sight: `pub` is null until GetInfo has answered. */
export const hiddenKeys = (list: { key: string }[], pub: boolean | null): string[] =>
  pub === null ? list.map((s) => s.key).filter((k) => PATHLIKE.test(k)).concat(HIDDEN_ON_PUBLIC) : pub ? HIDDEN_ON_PUBLIC : [];

// ------------------------------------------------------------------ the pane of a key

/** The keys that guard access or hold a secret (approved default 1, 2026-12-08): they sit in Security, wherever their
 *  prefix would put them. The first match wins, so this is tested before every other rule. */
const SECURITY_KEYS = [
  /^lake\.security\./,
  /^protocol\.(write_token|origins|allow_remote|local_roots)$/,
  /^protocol\.tls\./,
  /^lake\.git\.(credentials|ssh_command|allow_http|allow_local|local_logins)$/,
  /^lake\.webhook\.secret_file$/,
  /^tasks\.issues\.token\./,
];

/** The pane a gateway key belongs to, by its prefix. Every key has one: what no rule names is the Server's. */
export function paneOfKey(k: string): PaneId {
  if (SECURITY_KEYS.some((re) => re.test(k))) return "security";
  if (/^lake\.limits\./.test(k) || k === "lake.parse.workers" || k === "lake.parse.min_free_bytes") return "memory";
  if (/^lake\./.test(k)) return "lake";
  if (/^protocol\.mcp\./.test(k) || /^agents\./.test(k)) return "agents";
  if (/^(tasks|self_review|decide|runs)\./.test(k)) return "tasks";
  if (/^p2p\./.test(k)) return "network";
  return "server"; // env, log.*, public, debug.*, the rest of protocol.*
}

/** The heading a row sits under in its pane. "agent:<name>" is one built-in agent's own keys (shown as a fold). */
export function groupOfKey(pane: PaneId, k: string): string {
  const p = k.split(".");
  switch (pane) {
    case "server":
      if (k === "env" || p[0] === "log") return "Environment and log";
      if (p[0] === "debug") return "Debugger";
      if (p[1] === "surfaces") return "Surfaces";
      if (p[1] === "rpcs") return "Allowed and denied RPCs";
      if (p[1] === "streams") return "Streams";
      if (p[1] === "limits") return "Rate limits";
      if (p[1] === "services") return "Backends";
      return "Listening";
    case "agents":
      if (p[0] === "protocol") return "What the gateway lists as tools";
      if (p[1] === "dispatch") return "Run elsewhere";
      if (p[1] === "custom") return "Custom APIs";
      if (p[1] === "mcp") return "MCP servers";
      if (p.length === 2) return "Agents";
      return `agent:${p[1]}`;
    case "lake":
      if (p[1] === "git") return "Git";
      if (p[1] === "parse") return "What a crawl parses";
      if (p[1] === "content") return "What a crawl keeps";
      if (p[1] === "parquet" || p[1] === "derive") return "Files written";
      return "Repositories and sync";
    case "memory":
      return p[1] === "parse" ? "Parsing" : "Queries and searches";
    case "tasks":
      return ({ tasks: "Tasks and issue filing", self_review: "Self-review", decide: "Decisions", runs: "Runs" } as Record<string, string>)[p[0]] ?? "";
    case "security":
      if (p[0] === "lake" && p[1] === "security") return "Advisory feeds";
      if (p[0] === "lake" && p[1] === "git") return "Git access";
      if (p[0] === "lake") return "Webhook";
      if (p[0] === "tasks") return "Issue tokens";
      return "Access and secrets";
    case "network":
      return p[1] === "nat" ? "Reaching peers" : p[1] === "limits" ? "Limits" : "Node";
    default:
      return "";
  }
}

/** The order of the headings of a pane; one not named goes last, in the order its first row came. */
const GROUP_ORDER: Partial<Record<PaneId, string[]>> = {
  server: ["Listening", "Surfaces", "Allowed and denied RPCs", "Streams", "Rate limits", "Backends", "Environment and log", "Debugger"],
  agents: ["Agents", "agent:", "Custom APIs", "MCP servers", "Run elsewhere", "What the gateway lists as tools"],
  lake: ["Repositories and sync", "What a crawl keeps", "What a crawl parses", "Files written", "Git"],
  security: ["Access and secrets", "Git access", "Webhook", "Issue tokens", "Advisory feeds"],
  tasks: ["Tasks and issue filing", "Self-review", "Decisions", "Runs"],
};

/** A pane's rows under their headings, in the pane's order. */
export function groupRows(pane: PaneId, rows: SettingRow[]): { group: string; rows: SettingRow[] }[] {
  const by = new Map<string, SettingRow[]>();
  for (const r of rows) by.set(r.group, [...(by.get(r.group) ?? []), r]);
  const ord = GROUP_ORDER[pane] ?? [];
  const at = (g: string) => {
    const i = ord.findIndex((o) => g.startsWith(o));
    return i < 0 ? ord.length : i;
  };
  return [...by.keys()]
    .map((g, n) => ({ g, n }))
    .sort((a, b) => at(a.g) - at(b.g) || a.n - b.n)
    .map(({ g }) => ({ group: g, rows: by.get(g) ?? [] }));
}

// ------------------------------------------------------------------ the words of a key

/** Words in a key that are not ordinary words. */
const ACRONYMS: Record<string, string> = {
  tls: "TLS", ssh: "SSH", api: "API", mcp: "MCP", dht: "DHT", nat: "NAT", ip: "IP", url: "URL", id: "ID", rpcs: "RPCs", rpc: "RPC",
  http: "HTTP", git: "Git", p2p: "P2P", uid: "UID", ttl: "TTL", jev: "JEV", cgroup: "cgroup", mkfs: "mkfs", llm: "LLM", autonat: "AutoNAT",
  env: "environment", dir: "directory", repos: "repositories", ask: "Ask", sql: "SQL", dns: "DNS", fsck: "fsck", http2: "HTTP/2",
};
const cap = (s: string) => s.charAt(0).toUpperCase() + s.slice(1);
const words = (s: string) => s.split("_").map((w) => ACRONYMS[w] ?? w).join(" ");

/** A label the page wrote by hand for a key; every other key's label is made from the key (`labelOf`). */
const LABELS: Record<string, string> = {
  env: "Environment", "log.level": "Log level", "log.format": "Log format", public: "Public server",
  "protocol.listen": "Listen address", "protocol.allow_remote": "Accept remote calls", "protocol.admin_listen": "Admin listen address",
  "protocol.write_token": "Write token", "protocol.local_roots": "Local roots", "protocol.origins": "Allowed origins",
  "protocol.rpcs.allow": "Allowed RPCs", "protocol.rpcs.deny": "Denied RPCs", "protocol.streams.max_items": "Stream item limit",
  "protocol.streams.timeout": "Stream timeout", "protocol.tls.cert_file": "TLS certificate", "protocol.tls.key_file": "TLS key",
  "protocol.surfaces": "Surfaces", "protocol.services": "Backends", "protocol.mcp.allow": "MCP tools allowed",
  "protocol.mcp.deny": "MCP tools denied", "protocol.mcp.tools": "MCP tool overrides",
  "lake.dir": "Lake directory", "lake.sync_interval": "Sync interval", "lake.lock_timeout": "Lock timeout", "lake.locations": "Extra locations",
  "lake.webhook.secret_file": "Webhook secret", "lake.limits.query_memory": "Query memory", "lake.limits.stage_memory": "Staging memory",
  "lake.limits.search_memory": "Search memory", "lake.limits.answer_memory": "Answer memory", "lake.limits.query_threads": "Query threads",
  "lake.parse.workers": "Parse workers", "lake.security.feed_max_age": "Advisory feed max age", "lake.security.first_sync": "Sync advisories on first start",
  "agents.enabled": "Agents", "agents.default": "Default agent", "agents.custom": "Custom APIs", "agents.mcp.servers": "MCP servers",
  "tasks.path": "Task database", "tasks.issues.repos": "Repositories that file issues", "tasks.issues.sync_every": "Issue sync interval",
  "self_review.nightly": "Nightly self-review", "self_review.repo": "Self-review repository",
  "p2p.limits.max_peers": "Most peers", "protocol.limits.requests.per_second": "Requests per second", "protocol.limits.requests.burst": "Request burst",
  "protocol.limits.requests.off": "Request limit off", "protocol.limits.calls.per_second": "Calls per second", "protocol.limits.calls.burst": "Call burst",
  "protocol.limits.calls.off": "Call limit off", "protocol.limits.global.per_second": "All callers per second", "protocol.limits.global.burst": "All callers burst",
  "protocol.limits.global.off": "Global limit off", "protocol.limits.idempotency.ttl": "Idempotency window", "protocol.limits.idempotency.max_bytes": "Idempotency memory",
  "lake.limits.query_time": "Query time", "lake.limits.query_running": "Queries at once", "lake.limits.query_wait": "Query wait",
  "debug.ingest.alert_401_per_minute": "Alert after 401s per minute", "debug.ingest.token_env": "Ingest token variable",
  "debug.retention_days": "Debug retention", "debug.path": "Debug database", "runs.keep": "Keep runs for", "runs.lease": "Run lease",
  "runs.expire_every": "Expire check every", "runs.path": "Runs database", "p2p.enabled": "Peer-to-peer", "p2p.dir": "Node directory", "p2p.mode": "Node mode",
};

/** A key's label: written by hand, or made from the last words of the key with the acronyms spelled right. */
export function labelOf(k: string): string {
  if (LABELS[k]) return LABELS[k];
  const p = k.split(".");
  if (p[0] === "agents" && p.length === 3) return cap(words(p[2]));
  if (p[0] === "agents" && p[1] === "dispatch") return cap(words(p.slice(2).join("_")).replace("firecracker firecracker", "Firecracker binary"));
  if (p.length >= 3) return cap(words(p.slice(-2).join("_")));
  return cap(words(p[p.length - 1]));
}

/** The hand-written help of a key. The 14 keys #1291 left keep its words as they were; the rest are one short sentence. A key
 *  not here has no help line: its label, its key and the gateway's own marks still say what it is. */
const HELP: Record<string, string> = {
  env: "Picks the defaults below. Also --env or -e on the command line.",
  "log.level": "The lowest level written. Also --log-level.",
  "log.format": "console for people, json for machines. Also --log-format.",
  public: "Serves read-only to anyone and hides what a public server must not show.",
  "protocol.listen": "host:port the gateway serves every surface on. ahto serve --listen overrides it.",
  "protocol.allow_remote": "Off keeps the gateway on this machine. There is no sign-in: turn it on only behind TLS and a trusted network.",
  "protocol.tls.cert_file": "PEM certificate file. Set it with key_file, or neither. Both set serves HTTPS.",
  "protocol.tls.key_file": "PEM private key file for the certificate.",
  "protocol.rpcs.allow": "Globs of full method names every surface may call. Empty allows all.",
  "protocol.rpcs.deny": "Globs of full method names no surface may call. Deny wins over allow.",
  "protocol.streams.max_items": "The most items a server stream sends on a surface that collects them (REST, MCP).",
  "protocol.streams.timeout": "How long a collected stream may run.",
  "protocol.mcp.allow": "Globs of the RPCs MCP lists as tools. Empty lists all that rpcs allows.",
  "protocol.mcp.deny": "Globs of the RPCs MCP hides.",
  "lake.dir": "The directory the lake's Parquet files are in. Also --lake.",
  "lake.sync_interval": "How often each repository is fetched. 0 turns it off.",
  "lake.limits.query_memory": "The most memory one SQL query may use.",
  "lake.limits.query_time": "How long one query may run.",
  "lake.limits.query_running": "Queries that may run at once.",
  "lake.limits.query_wait": "How long a query waits for a free slot.",
  "lake.parse.workers": "Files parsed in parallel while a crawl runs.",
  "lake.parse.enabled": "Parse source files into symbols and calls.",
  "lake.security.feed_max_age": "How old an advisory feed may get before it is fetched again.",
  "agents.enabled": "On lets this machine start a run.",
  "agents.default": "The agent used when a request names none.",
  "agents.dispatch.accept": "Accept runs sent by peers.",
  "tasks.issues.sync_every": "How often issues are read from the hosting service.",
  "runs.keep": "How long finished runs are kept.",
  "self_review.nightly": "Review the repository's own changes each night.",
  "p2p.enabled": "Join the peer-to-peer network.",
  "p2p.limits.max_peers": "The most peers connected at once.",
  "debug.retention_days": "Days of debug records kept.",
};
export const helpOf = (k: string): string => HELP[k] ?? "";

/** The surfaces and their default paths (src/protocol/surface.go). grpc is told by its content type. */
export const SURFACES: { name: string; label: string; path: string; help: string }[] = [
  { name: "rest", label: "REST", path: "/", help: "JSON over HTTP from the google.api.http rules." },
  { name: "mcp", label: "MCP", path: "/mcp", help: "Model Context Protocol, one tool per RPC, for agents." },
  { name: "jsonrpc", label: "JSON-RPC", path: "/rpc", help: "JSON-RPC 2.0, one method per RPC." },
  { name: "openapi", label: "OpenAPI", path: "/openapi.json", help: "The OpenAPI document of the REST routes." },
  { name: "ws", label: "WebSocket", path: "/ws", help: "Calls and streams over one WebSocket." },
  { name: "graphql", label: "GraphQL", path: "/graphql", help: "A GraphQL schema built from the services." },
  { name: "mqtt", label: "MQTT", path: "/mqtt", help: "MQTT over WebSocket: publish to call, subscribe to streams." },
  { name: "grpc", label: "gRPC", path: "", help: "Native gRPC and gRPC-Web on the same port." },
];

/** A setting: the API's row and the page's words for it. */
export type SettingRow = Setting & { pane: PaneId; label: string; help: string; group: string; hidden: boolean; wait: boolean };

/** One row for every key the gateway lists, in the order it lists them (none before it has answered). On a public
 *  server the hidden keys carry no value. */
export function rowsFor(list: SettingsList | null, pub: boolean | null): SettingRow[] {
  const all = list?.settings ?? [];
  const hide = hiddenKeys(all, pub);
  return all.map((r) => {
    const pane = paneOfKey(r.key);
    const kept = hide.includes(r.key);
    return { ...r, pane, label: labelOf(r.key), help: helpOf(r.key), group: groupOfKey(pane, r.key), hidden: marked(r) || kept, wait: pub === null && kept && !marked(r) };
  });
}

/** What a row's field says: the value as one line, or that a public server hides it. A secret shows only that it is set. */
export const valueText = (s: SettingRow) => (s.wait ? "" : s.hidden ? HIDDEN : s.secret ? secretText(s.value) : show(s.value));
/** A secret is a fingerprint ("sha256:" and 12 hex characters) or empty; the value itself never reaches the page. */
const secretText = (v: string) => (v.startsWith("sha256:") ? `set · ${v}` : "not set");

/** True once the gateway has reported this row. */
export const known = (s: { source: string }) => s.source !== "";
/** True for a switch: the default is true or false. */
export const isBool = (s: Setting) => s.default_value === "true" || s.default_value === "false";
/** True when something set the row: its source is not the default. This is the one test of "Changed from default":
 *  it reads gateway rows only, never a browser preference, and skips a row a public server hides. */
export const changed = (s: SettingRow) => known(s) && !s.hidden && s.source !== "default";
/** The rows that count for "Changed from default". */
export const changedRows = (rows: SettingRow[]) => rows.filter(changed);

/** A value as one line: "–" for nothing, a list joined, a switch as on or off. `yaml` is the API's one-line YAML. */
export function show(yaml: string | null | undefined): string {
  const raw = (yaml ?? "").trim();
  if (raw === "[]") return "none";
  const t = unquote(raw);
  if (t === "") return "–";
  if (t === "true" || t === "false") return t === "true" ? "on" : "off";
  return raw.startsWith("[") ? t.split(" ").join(", ") : t.replace(/\s*\n\s*/g, " ");
}

/** True when every word of `q` is in the row's label, key, variable or help. */
export function matchesQuery(s: SettingRow, q: string): boolean {
  const hay = `${s.label} ${s.key} ${s.env} ${s.help}`.toLowerCase();
  return q
    .toLowerCase()
    .split(/\s+/)
    .filter(Boolean)
    .every((w) => hay.includes(w));
}

type Tree = { [k: string]: Tree | { leaf: Setting } };

/** The config file as GET /v1/settings reports it: every key it lists, nested by key, the value in effect (the API's
 *  own one-line YAML) and "# default" where nothing set it. A secret is left out (the API gives only a fingerprint),
 *  and so is a key in `hide`. No key of the page's own goes in, so `--config` reads every line as meant. */
export function yamlOf(list: Setting[], hide: string[] = []): string {
  const root: Tree = {};
  for (const r of list) {
    if (r.secret || marked(r) || hide.includes(r.key)) continue;
    const parts = r.key.split(".");
    let at = root;
    for (const p of parts.slice(0, -1)) {
      const next = at[p];
      if (!next || "leaf" in next) at[p] = {};
      at = at[p] as Tree;
    }
    const last = parts[parts.length - 1];
    if (!(last in at)) at[last] = { leaf: r };
  }
  const out = [
    "# ahto config, as this gateway reports it (GET /v1/settings, the keys `ahto config` prints).",
    "# Lines marked default are not set anywhere. Secrets are not shown.",
  ];
  const walk = (t: Tree, depth: number) => {
    for (const [k, v] of Object.entries(t)) {
      const pad = "  ".repeat(depth);
      if ("leaf" in v) {
        const r = v.leaf as Setting;
        out.push(`${pad}${k}: ${r.value.trim().replace(/\s*\n\s*/g, " ") || '""'}${r.source === "default" ? "  # default" : ""}`);
      } else {
        out.push(`${pad}${k}:`);
        walk(v as Tree, depth + 1);
      }
    }
  };
  walk(root, 0);
  return `${out.join("\n")}\n`;
}

// ------------------------------------------------------------------ editing (PR 3, issue 1254)

/** The one write the gateway offers: UpdateSettings, POST /v1/settings (RFC 0011). The gateway has no restart RPC, so a
 *  change that waits for a restart is applied by the person: the banner says how. */
export const RESTART_HOW = "Stop the gateway and start `ahto serve` again (or restart its container or service). The gateway has no restart call.";

/** The values of the choices (the enum PR 2 dropped), as [value, label]; null for a key that is not a choice. The agents' own
 *  fields (sign-in, protocol, sandbox) are choices too, on every agent. */
const LEVELS = ["trace", "debug", "info", "warn", "error", "fatal", "panic", "disabled"];
const plain = (v: string[]): [string, string][] => v.map((x) => [x, x]);
const CHOICES: Record<string, [string, string][]> = {
  env: plain(["development", "test", "staging", "production"]),
  "log.level": plain(LEVELS),
  "log.format": plain(["console", "json"]),
};
const AGENT_CHOICES: Record<string, [string, string][]> = {
  auth: [["subscription", "Subscription"], ["api_key", "API key"], ["none", "None"]],
  protocol: [["anthropic", "Anthropic (preferred)"], ["openai", "OpenAI-compatible"]],
  sandbox: [["read_only", "Read only"], ["workspace_write", "Can edit the workspace"]],
};
export function optionsOf(key: string): [string, string][] | null {
  if (CHOICES[key]) return CHOICES[key];
  const m = /^agents\.(custom\.)?([^.]+)\.(auth|protocol|sandbox)$/.exec(key);
  if (!m) return null;
  // The sign-in an agent takes depends on the agent (agents-settings.ts authsOf).
  if (m[3] === "auth") return AGENT_CHOICES.auth.filter(([v]) => authsOf(m[2], !!m[1]).includes(v));
  return AGENT_CHOICES[m[3]];
}

export type ControlKind = "switch" | "number" | "text" | "list" | "choice" | "secret";
const NUMBER = /^-?\d+(\.\d+)?$/;
/** The value as the files give it now (a saved change that waits shows here, not in `value`). */
export const currentOf = (s: Setting): string => (s.pending && s.next_value != null ? s.next_value : s.value);
/** The control a row's type calls for. A map has none: it is changed one entry at a time, or in the file. */
export function controlOf(s: Setting): ControlKind | null {
  if (s.kind === "map") return null;
  if (s.secret) return "secret";
  if (s.default_value === "true" || s.default_value === "false") return "switch";
  if (optionsOf(s.key)) return "choice";
  if (s.kind === "list") return "list";
  const d = unquote(s.default_value);
  return NUMBER.test(d) && (!unquote(currentOf(s)) || NUMBER.test(unquote(currentOf(s)))) ? "number" : "text";
}

/** What may change here. `on` is the page's say: an admin on a gateway that is not public and can save. The row's own
 *  `editable` and `locked_reason` are the gateway's, and win. */
export const canEdit = (s: Setting, on: boolean): boolean => on && s.editable && !s.locked_reason && controlOf(s) !== null;

/** A list as one line of text: comma separated. */
export const listText = (yaml: string): string => {
  const raw = (yaml ?? "").trim();
  if (!raw.startsWith("[")) return unquote(raw);
  return raw.slice(1, -1).split(",").map((x) => unquote(x.replace(/\s+/g, " ").trim())).filter(Boolean).join(", ");
};
/** A comma separated line as a YAML list (JSON is YAML). */
export const listYaml = (text: string): string => JSON.stringify(text.split(",").map((x) => x.trim()).filter(Boolean));

/** What a control shows as its text. A secret shows only its fingerprint, or that it is not set: never anything else. */
export function editText(s: Setting): string {
  const v = currentOf(s);
  if (s.secret) return v.startsWith("sha256:") ? v : "";
  return s.kind === "list" ? listText(v) : unquote(v);
}

/** The YAML to save for text typed into a row, or an error. A switch is "true" or "false". */
export function writeOf(s: Setting, text: string): { yaml: string } | { error: string } {
  const t = text.trim();
  switch (controlOf(s)) {
    case "switch":
      return { yaml: t === "true" ? "true" : "false" };
    case "number":
      return NUMBER.test(t) ? { yaml: t } : { error: "A number, such as 20." };
    case "list":
      return { yaml: listYaml(text) };
    case "secret":
      return t ? { yaml: yamlText(t) } : { error: "Paste the new value." };
    case "choice": {
      const ok = optionsOf(s.key)?.some(([v]) => v === t);
      return ok ? { yaml: yamlText(t) } : { error: "Pick one of the choices." };
    }
    default:
      return { yaml: yamlText(t) };
  }
}

/** What Reset to default sends, or null where there is nothing to reset: a row that is not changed or may not change, and a
 *  secret (its default is a fingerprint). A value the saved file holds is taken out of it; one a config file holds is
 *  saved as the default. */
export function resetOf(s: Setting, on: boolean): { values: Record<string, string>; unset: string[] } | null {
  if (!canEdit(s, on) || s.secret || !known(s) || s.source === "default") return null;
  if (s.source === "saved") return { values: {}, unset: [s.key] };
  return { values: { [s.key]: s.default_value }, unset: [] };
}

/** The rows whose saved change waits for a restart: the banner's count and its first labels. */
export const waiting = (rows: SettingRow[]): SettingRow[] => rows.filter((s) => s.pending && !s.hidden);
export function waitingText(rows: SettingRow[]): string {
  const w = waiting(rows);
  if (!w.length) return "";
  const names = w.slice(0, 3).map((s) => s.label).join(", ");
  return `${w.length} ${w.length === 1 ? "change waits" : "changes wait"} for a restart: ${names}${w.length > 3 ? ` and ${w.length - 3} more` : ""}.`;
}

/** What a save said, in a line: the gateway names the keys applied now and the keys that wait. */
export function savedText(applied: string[], restart: string[]): string {
  const bits = [applied.length ? `${applied.length} applied now` : "", restart.length ? `${restart.length} waits for a restart` : ""].filter(Boolean);
  return `Saved: ${bits.join(", ") || "nothing changed"}.`;
}

/** The agents.* keys the Agents pane's cards edit (the same controls): the generic rows leave them out so no field shows twice. */
export const CARD_FIELDS = ["enabled", "auth", "protocol", "api_key", "base_url", "sandbox", "model"];
export const inCards = (k: string): boolean => {
  if (k === "agents.enabled" || k === "agents.default") return true;
  if (k === "agents.custom" || k === "agents.mcp.servers" || k.startsWith("agents.custom.") || k.startsWith("agents.mcp.servers.")) return true;
  const m = /^agents\.(claude|codex|grok|mistral|ollama|deepseek)\.(.+)$/.exec(k);
  return !!m && CARD_FIELDS.includes(m[2]);
};
