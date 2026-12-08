// The settings Settings shows, as data, with the search and the file view. No JSX, so node --test can
// load it (test/settings.test.ts). The layout is in views/settings.tsx (2026-11-23).
//
// One model of a setting (2026-12-08, issue 1289): the API's `Setting`, one row of GET /v1/settings (value, default,
// source, live or restart, editable, locked_reason). A `SettingRow` is that row plus what only the page knows: the pane,
// a label and a help line (META below). The page keeps no values of its own, so a key the gateway does not list
// has no row and the file view holds no key the gateway does not have.
import { type Setting, type SettingsList, unquote } from "./agents-settings.ts";

export type PaneId = "lake" | "agents" | "interface" | "general" | "gateway" | "backends" | "developer" | "about";
/** `group` places the pane in the nav as the design's Settings board does (2026-11-24): ahto's own panes, the
 *  ones for developers, and About and system at the foot. */
export type Pane = { id: PaneId; label: string; blurb: string; group: "ahto" | "dev" | "foot" };

export const ALL: Pane[] = [
  { id: "interface", label: "Appearance", blurb: "This browser only: how ahto and its code look. Nothing here is sent to the gateway.", group: "ahto" },
  { id: "lake", label: "Lake and repositories", blurb: "Where ahto keeps what it read, and how it stays current.", group: "ahto" },
  { id: "agents", label: "Agents and connections", blurb: "Who answers the ask bar, and the tools every agent gets.", group: "ahto" },
  { id: "general", label: "Environment and log", blurb: "The environment and the log.", group: "dev" },
  { id: "gateway", label: "Gateway", blurb: "Where the gateway listens and the protocols it speaks.", group: "dev" },
  { id: "backends", label: "Backends and storage", blurb: "The gRPC backends it forwards to and the storage adapters.", group: "dev" },
  { id: "developer", label: "Config file", blurb: "The settings as a config file.", group: "dev" },
  { id: "about", label: "About and system", blurb: "What is running here, and whether it is healthy. Open this when something looks wrong.", group: "foot" },
];

/** Words a pane answers to beyond its rows, so the search finds panes made of panels. */
export const EXTRA: Record<PaneId, string> = {
  lake: "lake repositories sync interval crawl depth branches database file holds",
  agents:
    "agents claude codex grok mistral ollama deepseek subscription api key sign in model sandbox default custom api protocol anthropic openai base url mcp servers tools headers environment test",
  interface:
    "appearance theme light dark system syntax highlighting code theme github solarized high contrast font size line height wrap long lines line numbers developer mode simple keys info layout reset local storage browser inspector preview",
  general: "",
  gateway: "",
  backends: "services ready descriptors reflection arrow duckdb_arrow build tag",
  developer: "file yaml config text ahto config",
  about: "version build commit go runtime host os arch uptime started help shortcuts tasks ports surfaces services api links",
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

/** The page's own words for a key: the pane, a label, a help line, and the values of an enum. */
type Meta = { pane: PaneId; label: string; help: string; options?: string[] };

const LEVELS = ["trace", "debug", "info", "warn", "error", "fatal", "panic", "disabled"];

/** Every key with a row, in the order shown. Each is a real key of GET /v1/settings (test/settings.test.ts holds this). */
const META: Record<string, Meta> = {
  "lake.dir": { pane: "lake", label: "Kept in", help: "The directory the lake's Parquet files are in. Also --lake." },
  env: { pane: "general", label: "Environment", help: "Picks the defaults below. Also --env or -e on the command line.", options: ["development", "test", "staging", "production"] },
  "log.level": { pane: "general", label: "Log level", help: "The lowest level written. Also --log-level.", options: LEVELS },
  "log.format": { pane: "general", label: "Log format", help: "console for people, json for machines. Also --log-format.", options: ["console", "json"] },
  "protocol.listen": { pane: "gateway", label: "Listen address", help: "host:port the gateway serves every surface on. ahto serve --listen overrides it." },
  "protocol.allow_remote": {
    pane: "gateway",
    label: "Accept remote calls",
    help: "Off keeps the gateway on this machine. There is no sign-in: turn it on only behind TLS and a trusted network.",
  },
  "protocol.tls.cert_file": { pane: "gateway", label: "TLS certificate", help: "PEM certificate file. Set it with key_file, or neither. Both set serves HTTPS." },
  "protocol.tls.key_file": { pane: "gateway", label: "TLS key", help: "PEM private key file for the certificate." },
  "protocol.rpcs.allow": { pane: "gateway", label: "Allowed RPCs", help: "Globs of full method names every surface may call. Empty allows all." },
  "protocol.rpcs.deny": { pane: "gateway", label: "Denied RPCs", help: "Globs of full method names no surface may call. Deny wins over allow." },
  "protocol.streams.max_items": {
    pane: "gateway",
    label: "Stream item limit",
    help: "The most items a server stream sends on a surface that collects them (REST, MCP).",
  },
  "protocol.streams.timeout": { pane: "gateway", label: "Stream timeout", help: "How long a collected stream may run." },
  "protocol.mcp.allow": { pane: "gateway", label: "MCP tools allowed", help: "Globs of the RPCs MCP lists as tools. Empty lists all that rpcs allows." },
  "protocol.mcp.deny": { pane: "gateway", label: "MCP tools denied", help: "Globs of the RPCs MCP hides." },
};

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

/** A setting: the API's row and the page's words for it. `source` is "" until the gateway has answered. */
export type SettingRow = Setting & Meta & { hidden: boolean; wait: boolean };

const blank = (key: string): Setting => ({
  key,
  value: "",
  next_value: "",
  default_value: "",
  source: "",
  source_file: "",
  env: "",
  apply: "restart",
  editable: false,
  locked_reason: "",
  secret: false,
  pending: false,
  kind: "scalar",
});

/** The rows with a label: each META key as GET /v1/settings lists it (blank before it has answered). On a public
 *  server the hidden keys carry no value. */
export function rowsFor(list: SettingsList | null, pub: boolean | null): SettingRow[] {
  const api = new Map((list?.settings ?? []).map((s) => [s.key, s]));
  const hide = hiddenKeys(list?.settings ?? [], pub);
  return Object.entries(META).map(([key, m]) => {
    const r = api.get(key) ?? blank(key);
    const kept = hide.includes(key);
    return { ...r, ...m, hidden: marked(r) || kept, wait: pub === null && kept && !marked(r) };
  });
}

/** What a row's field says: the value as one line, or that a public server hides it. */
export const valueText = (s: SettingRow) => (s.wait ? "" : s.hidden ? HIDDEN : show(s.value));

/** True once the gateway has reported this row. */
export const known = (s: SettingRow) => s.source !== "";
/** True for a switch: the default is true or false. */
export const isBool = (s: Setting) => s.default_value === "true" || s.default_value === "false";
/** True when the value in effect is not the default. */
export const differs = (s: SettingRow) => known(s) && !s.hidden && s.value !== s.default_value;

/** A value as one line: "–" for nothing, a list joined, a switch as on or off. `yaml` is the API's one-line YAML. */
export function show(yaml: string | null | undefined): string {
  const raw = (yaml ?? "").trim();
  if (raw === "[]") return "none";
  const t = unquote(raw);
  if (t === "") return "–";
  if (t === "true" || t === "false") return t === "true" ? "on" : "off";
  return raw.startsWith("[") ? t.split(" ").join(", ") : t.replace(/\s*\n\s*/g, " ");
}

/** True when every word of `q` is in the row's label, key, variable, help or pane. */
export function matchesQuery(s: SettingRow, paneLabel: string, q: string): boolean {
  const hay = `${s.label} ${s.key} ${s.env} ${s.help} ${paneLabel}`.toLowerCase();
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
