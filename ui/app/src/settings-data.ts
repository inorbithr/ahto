// The settings Settings shows, as data, with the search and the file view. No JSX, so node --test can
// load it (test/settings.test.ts). The layout is in views/settings.tsx (2026-11-23); the rows are ahto's own config keys (src/config/config.go, src/protocol/config.go,
// src/adapters/*). The gateway has no config endpoint: GET /v1/base/info reports env, listen,
// allow_remote, TLS on or off and the surfaces that are on, and every other row shows its default.
import type { Info } from "./api.ts";

export type PaneId = "lake" | "agents" | "interface" | "mode" | "general" | "gateway" | "backends" | "developer" | "about";
/** `group` places the pane in the nav as the design's Settings board does (2026-11-24): ahto's own panes, the
 *  ones for developers, and About and system at the foot. */
export type Pane = { id: PaneId; label: string; blurb: string; group: "ahto" | "dev" | "foot" };

export const ALL: Pane[] = [
  { id: "lake", label: "Lake and repositories", blurb: "Where ahto keeps what it read, and how it stays current.", group: "ahto" },
  { id: "agents", label: "Agents and connections", blurb: "Who answers the ask bar, and the tools every agent gets.", group: "ahto" },
  { id: "interface", label: "Appearance", blurb: "This browser only: the layout.", group: "ahto" },
  { id: "mode", label: "Developer mode", blurb: "Every setting's key and Info panel, and the pages for developers.", group: "dev" },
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
  interface: "appearance layout sidebar reset local storage browser inspector",
  mode: "developer mode simple keys info",
  general: "",
  gateway: "",
  backends: "services ready descriptors reflection arrow duckdb_arrow build tag",
  developer: "file yaml config text ahto config",
  about: "version build commit go runtime host os arch uptime started help shortcuts tasks ports surfaces services api links",
};

export type Kind = "bool" | "enum" | "text" | "number" | "duration" | "list";
export type Value = string | number | boolean | string[];

export type SettingRow = {
  /** The YAML key path, for example protocol.listen. */
  key: string;
  pane: PaneId;
  label: string;
  help: string;
  kind: Kind;
  options?: string[];
  default: Value;
  /** The value in effect, when the gateway reports it (live). Otherwise the default. */
  value: Value;
  /** True when `value` came from the running gateway. */
  live: boolean;
  /** The environment variable that sets it. */
  env: string;
  used_by: string[];
  /** Short marks next to the label: a path, a state. */
  tags?: string[];
  /** False for a row that is not a key of its own in the file (TLS on or off). */
  file?: boolean;
  /** How to change a row that is not one key: what to set instead. */
  change?: string;
};

/** The variable that sets a key: AHTO_ and the key path upper-cased, dots to underscores (src/config Env). */
export const envVar = (key: string) => `AHTO_${key.toUpperCase().replace(/\./g, "_")}`;

/** The log settings an environment starts with (src/config/config.go SetDefaults). */
export function logDefaults(env: string): { level: string; format: string } {
  if (env === "development") return { level: "debug", format: "console" };
  if (env === "test") return { level: "warn", format: "console" };
  return { level: "info", format: "json" };
}

const LEVELS = ["trace", "debug", "info", "warn", "error", "fatal", "panic", "disabled"];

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

type Spec = Omit<SettingRow, "value" | "live" | "env" | "pane"> & { env?: string; value?: Value; live?: boolean };

function rows(pane: PaneId, specs: Spec[]): SettingRow[] {
  return specs.map((s) => ({ ...s, pane, env: s.env ?? envVar(s.key), value: s.value ?? s.default, live: s.live ?? false }));
}

/** Every row, filled with what `info` reports. Without info (the gateway did not answer) all are defaults. */
export function rowsFor(info: Info | null): SettingRow[] {
  const env = info?.environment || "development";
  const log = logDefaults(env);
  const on = new Map((info?.surfaces ?? []).map((s) => [s.name, s.path]));
  const live = info != null;
  return [
    ...rows("general", [
      {
        key: "env",
        label: "Environment",
        help: "Picks the defaults below. Also --env or -e on the command line.",
        kind: "enum",
        options: ["development", "test", "staging", "production"],
        default: "development",
        value: info?.environment || undefined,
        live: live && !!info?.environment,
        used_by: ["the config defaults", "the log"],
      },
      {
        key: "log.level",
        label: "Log level",
        help: "The lowest level written. Also --log-level.",
        kind: "enum",
        options: LEVELS,
        default: log.level,
        used_by: ["every command"],
      },
      {
        key: "log.format",
        label: "Log format",
        help: "console for people, json for machines. Also --log-format.",
        kind: "enum",
        options: ["console", "json"],
        default: log.format,
        used_by: ["every command"],
      },
    ]),
    ...rows("gateway", [
      {
        key: "protocol.listen",
        label: "Listen address",
        help: "host:port the gateway serves every surface on. ahto serve --listen overrides it.",
        kind: "text",
        default: "127.0.0.1:8080",
        value: info?.listen || undefined,
        live: live && !!info?.listen,
        used_by: ["ahto serve", "every surface"],
      },
      {
        key: "protocol.allow_remote",
        label: "Accept remote calls",
        help: "Off keeps the gateway on this machine. There is no sign-in: turn it on only behind TLS and a trusted network.",
        kind: "bool",
        default: false,
        value: info?.allow_remote,
        live,
        used_by: ["ahto serve"],
      },
      {
        key: "protocol.tls",
        label: "HTTPS",
        help: "On when both TLS files are set. Off serves plain HTTP with h2c.",
        kind: "bool",
        default: false,
        value: info?.tls,
        live,
        used_by: ["every surface"],
        file: false,
        change: "set protocol.tls.cert_file and protocol.tls.key_file in the config YAML, or AHTO_PROTOCOL_TLS_CERT_FILE and AHTO_PROTOCOL_TLS_KEY_FILE",
      },
      {
        key: "protocol.tls.cert_file",
        label: "TLS certificate",
        help: "PEM certificate file. Set it with key_file, or neither.",
        kind: "text",
        default: "",
        used_by: ["every surface"],
      },
      {
        key: "protocol.tls.key_file",
        label: "TLS key",
        help: "PEM private key file for the certificate.",
        kind: "text",
        default: "",
        used_by: ["every surface"],
      },
      ...SURFACES.map(
        (s): Spec => ({
          key: `protocol.surfaces.${s.name}.enabled`,
          label: s.label,
          help: `${s.help}${s.path ? ` Default path ${s.path} (protocol.surfaces.${s.name}.path).` : ""}`,
          kind: "bool",
          default: true,
          value: live ? on.has(s.name) : undefined,
          live,
          used_by: [`the ${s.label} surface`],
          tags: on.get(s.name) ? [on.get(s.name)!] : undefined,
        }),
      ),
      {
        key: "protocol.rpcs.allow",
        label: "Allowed RPCs",
        help: "Globs of full method names every surface may call. Empty allows all.",
        kind: "list",
        default: [],
        used_by: ["every surface"],
      },
      {
        key: "protocol.rpcs.deny",
        label: "Denied RPCs",
        help: "Globs of full method names no surface may call. Deny wins over allow.",
        kind: "list",
        default: [],
        used_by: ["every surface"],
      },
      {
        key: "protocol.streams.max_items",
        label: "Stream item limit",
        help: "The most items a server stream sends on a surface that collects them (REST, MCP).",
        kind: "number",
        default: 100,
        used_by: ["REST", "MCP", "JSON-RPC"],
      },
      {
        key: "protocol.streams.timeout",
        label: "Stream timeout",
        help: "How long a collected stream may run.",
        kind: "duration",
        default: "10s",
        used_by: ["REST", "MCP", "JSON-RPC"],
      },
      {
        key: "protocol.mcp.allow",
        label: "MCP tools allowed",
        help: "Globs of the RPCs MCP lists as tools. Empty lists all that rpcs allows.",
        kind: "list",
        default: [],
        used_by: ["the MCP surface"],
      },
      {
        key: "protocol.mcp.deny",
        label: "MCP tools denied",
        help: "Globs of the RPCs MCP hides.",
        kind: "list",
        default: [],
        used_by: ["the MCP surface"],
      },
    ]),
    ...rows("backends", [
      {
        key: "protocol.services.<name>.timeout",
        env: "AHTO_PROTOCOL_SERVICES_<NAME>_TIMEOUT",
        label: "Backend call timeout",
        help: "Bounds one unary call to a backend. Streams have none. Each backend also has an address and descriptors (reflection or embedded).",
        kind: "duration",
        default: "30s",
        used_by: ["every backend"],
        file: false,
        change: "set timeout under protocol.services.<name> in the config YAML, or AHTO_PROTOCOL_SERVICES_<NAME>_TIMEOUT",
      },
      ...adapter("postgres", "PostgreSQL", [
        ["host", "Host", "text", "127.0.0.1", "The server's host name."],
        ["port", "Port", "number", 5432, "The server's port. compose.yaml publishes AHTO_POSTGRES_PORT."],
        ["database", "Database", "text", "", "Required."],
        ["user", "User", "text", "postgres", "The role to sign in as."],
        ["password", "Password", "text", "", "A secret: {env:NAME} or {file:path}, never the password itself."],
        ["sslmode", "SSL mode", "enum", "prefer", "disable, allow, prefer, require, verify-ca or verify-full.", ["disable", "allow", "prefer", "require", "verify-ca", "verify-full"]],
        ["connect_timeout", "Connect timeout", "duration", "5s", "How long to wait for a connection."],
        ["pool.max_open", "Open connections", "number", 10, "The most connections open at once."],
        ["pool.max_idle", "Idle connections", "number", 5, "The most kept idle."],
        ["pool.max_lifetime", "Connection lifetime", "duration", "1h", "A connection is closed after this long."],
        ["migrations.auto", "Migrate on start", "bool", false, "Runs the pending migrations when the adapter opens. Off: ahto migrate up runs them."],
      ]),
      ...adapter("clickhouse", "ClickHouse", [
        ["addresses", "Addresses", "list", ["127.0.0.1:9000"], "host:port of each server. 9000 is native, 8123 is HTTP."],
        ["protocol", "Protocol", "enum", "native", "native or http.", ["native", "http"]],
        ["database", "Database", "text", "default", "The database to use."],
        ["user", "User", "text", "default", "The user to sign in as."],
        ["tls", "TLS", "bool", false, "Connect over TLS."],
        ["compression", "Compression", "text", "lz4", "How blocks are compressed on the wire."],
        ["dial_timeout", "Dial timeout", "duration", "5s", "How long to wait for a connection."],
        ["read_timeout", "Read timeout", "duration", "5m", "How long one query may read."],
      ]),
      ...adapter("duckdb", "DuckDB", [
        ["path", "Database file", "text", "", "Empty keeps the database in memory."],
        ["access_mode", "Access mode", "enum", "read_write", "read_write or read_only.", ["read_write", "read_only"]],
        ["memory_limit", "Memory limit", "text", "", "DuckDB's own limit, for example 4GB. Empty is DuckDB's default."],
        ["extensions", "Extensions", "list", [], "Extensions to load when it opens, for example httpfs."],
      ]),
      ...adapter("parquet", "Parquet", [
        ["dir", "Directory", "text", "", "Required. Where the files are written."],
        ["create", "Create the directory", "bool", true, "Makes the directory when it is missing."],
        ["compression", "Compression", "text", "zstd", "The codec of each column chunk."],
        ["max_rows_per_group", "Rows per group", "number", 1000000, "The most rows in one row group."],
      ]),
    ]),
  ];
}

type AdapterSpec = [string, string, Kind, Value, string, string[]?];

/** One adapter's rows. Adapters are named by you (adapters.<name>.kind); the rows use the kind as the name. */
function adapter(kind: string, label: string, specs: AdapterSpec[]): Spec[] {
  return [
    {
      key: `adapters.${kind}.kind`,
      label: `${label} adapter`,
      help: `kind: ${kind} under any name you choose. Shown here as ${kind}.`,
      kind: "text",
      default: kind,
      used_by: ["ahto migrate", "the adapters"],
    },
    ...specs.map(
      ([k, l, kd, d, h, options]): Spec => ({
        key: `adapters.${kind}.${k}`,
        label: `${label} ${l.charAt(0).toLowerCase()}${l.slice(1)}`,
        help: h,
        kind: kd,
        options,
        default: d,
        used_by: [`the ${label} adapter`],
      }),
    ),
  ];
}

/** A value as one line: "–" for nothing, a list joined, a switch as on or off. */
export function show(v: Value | null | undefined): string {
  if (v == null || v === "") return "–";
  if (Array.isArray(v)) return v.length ? v.join(", ") : "none";
  if (typeof v === "boolean") return v ? "on" : "off";
  return String(v);
}

export const same = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b);

/** True when every word of `q` is in the row's label, key, variable, help, users or pane. */
export function matchesQuery(s: SettingRow, paneLabel: string, q: string): boolean {
  const hay = `${s.label} ${s.key} ${s.env} ${s.help} ${s.used_by.join(" ")} ${paneLabel}`.toLowerCase();
  return q
    .toLowerCase()
    .split(/\s+/)
    .filter(Boolean)
    .every((w) => hay.includes(w));
}

/** A YAML scalar: quoted when YAML would read it as something else. */
function scalar(v: Value): string {
  if (Array.isArray(v)) return v.length ? `[${v.map((x) => scalar(x)).join(", ")}]` : "[]";
  if (typeof v === "boolean" || typeof v === "number") return String(v);
  if (v === "" || /^[\s]|[\s]$|[:#{}[\],&*!|>'"%@`]|^(true|false|yes|no|on|off|null|~|[-+.\d].*)$/i.test(v)) return JSON.stringify(v);
  return v;
}

type Tree = { [k: string]: Tree | { leaf: SettingRow } };

/** The rows as the config file they come from, nested by key, live values in effect and the rest
 *  marked "# default". Rows that are not keys of their own (file: false) are left out. */
export function yamlOf(list: SettingRow[]): string {
  const root: Tree = {};
  for (const r of list) {
    if (r.file === false) continue;
    const parts = r.key.split(".");
    let at = root;
    for (const p of parts.slice(0, -1)) {
      const next = at[p];
      if (!next || "leaf" in next) at[p] = {};
      at = at[p] as Tree;
    }
    at[parts[parts.length - 1]] = { leaf: r };
  }
  const out = [
    "# ahto config, as this page knows it. `ahto config` prints the settings in effect.",
    "# Values marked default are not reported by the gateway: they are the defaults for this environment.",
  ];
  const walk = (t: Tree, depth: number) => {
    for (const [k, v] of Object.entries(t)) {
      const pad = "  ".repeat(depth);
      if ("leaf" in v) {
        const r = v.leaf as SettingRow;
        out.push(`${pad}${k}: ${scalar(r.value)}${r.live ? "" : "  # default"}`);
      } else {
        out.push(`${pad}${k}:`);
        walk(v as Tree, depth + 1);
      }
    }
  };
  walk(root, 0);
  return `${out.join("\n")}\n`;
}
