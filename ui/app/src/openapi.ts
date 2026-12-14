// The API explorer's pure part (/docs/api): the gateway's OpenAPI document (src/protocol/openapi.go) as a
// list of operations, each with its names, the URL a form makes and the code that sends the same request.
import { WRITE_HEADER } from "./api.ts";

/** The part of a JSON Schema the gateway writes. */
export type Schema = {
  type?: string;
  format?: string;
  description?: string;
  enum?: string[];
  items?: Schema;
  properties?: Record<string, Schema>;
  additionalProperties?: boolean | Schema;
  required?: string[];
  $ref?: string;
};

export type Param = { in: "query" | "path" | "header"; name: string; required?: boolean; description?: string; schema: Schema };

type RawOp = {
  operationId?: string;
  tags?: string[];
  description?: string;
  summary?: string;
  parameters?: Param[];
  requestBody?: { content?: Record<string, { schema?: Schema }> };
  responses?: Record<string, { content?: Record<string, { schema?: Schema }> } | { $ref: string }>;
  "x-rpc"?: string;
  /** False when the gateway lists the method but does not serve it (src/protocol/openapi.go). */
  "x-served"?: boolean;
  "x-reason"?: string;
};

export type Spec = {
  info?: { title?: string; version?: string; description?: string };
  servers?: { url: string }[];
  paths?: Record<string, Record<string, RawOp>>;
};

/** One REST route of the gateway. */
export type Operation = {
  method: "GET" | "POST" | "PUT" | "PATCH" | "DELETE";
  path: string;
  /** The backend, the operation's first tag: "source". */
  tag: string;
  /** The rpc's method: "RunQuery". */
  name: string;
  /** `<backend>.<Service>.<Method>`, the operationId: "source.SourceService.RunQuery". */
  canonical: string;
  /** `<backend>.<Method>` when no other rpc of the backend has that method, else the canonical name. */
  short: string;
  /** The MCP tool: `<backend>_<method in snake case>`, "source_run_query". */
  tool: string;
  /** The full proto name, as `denied_rpcs` lists it: "ahto.source.v1.SourceService.RunQuery". */
  full: string;
  description: string;
  params: Param[];
  /** The JSON body's schema, for POST. */
  body?: Schema;
  /** The answer comes as server-sent events. */
  stream: boolean;
  /** The answer's schema (one event's, for a stream). */
  response?: Schema;
  /** False when the gateway documents the method but will not run it. */
  served: boolean;
  /** Why it will not: "off in public mode", "identity is off here"; empty when it is served. */
  reason: string;
};

const METHODS = ["get", "post", "put", "patch", "delete"] as const;

/** A method name in snake case, as the gateway names MCP tools (Snake in src/protocol/transcode/rpc.go):
 *  "GetFile" is get_file, "GetHTTPInfo" get_http_info, "V2Ping" v2_ping. */
export function snake(s: string): string {
  const r = [...s];
  const upper = (c?: string) => !!c && c !== c.toLowerCase() && c === c.toUpperCase();
  const lower = (c?: string) => !!c && c !== c.toUpperCase() && c === c.toLowerCase();
  const digit = (c?: string) => !!c && c >= "0" && c <= "9";
  let out = "";
  for (let i = 0; i < r.length; i++) {
    const c = r[i];
    if (i > 0 && upper(c)) {
      const prev = r[i - 1];
      if (lower(prev) || digit(prev) || (upper(prev) && lower(r[i + 1]))) out += "_";
    }
    out += c;
  }
  return out.toLowerCase();
}

/** Every operation of the document, by backend and then by path. */
export function operations(spec: Spec): Operation[] {
  const ops: Operation[] = [];
  for (const [path, item] of Object.entries(spec.paths ?? {})) {
    for (const m of METHODS) {
      const raw = item[m];
      if (!raw) continue;
      const canonical = raw.operationId ?? `${m} ${path}`;
      const name = canonical.split(".").pop() ?? canonical;
      const tag = raw.tags?.[0] ?? canonical.split(".")[0];
      const ok = raw.responses?.["200"];
      const content = ok && "content" in ok ? (ok.content ?? {}) : {};
      const stream = "text/event-stream" in content;
      ops.push({
        method: m.toUpperCase() as Operation["method"],
        path,
        tag,
        name,
        canonical,
        short: canonical,
        tool: `${tag}_${snake(name)}`,
        full: (raw["x-rpc"] ?? "").replace("/", "."),
        description: raw.description ?? raw.summary ?? "",
        params: raw.parameters ?? [],
        body: raw.requestBody?.content?.["application/json"]?.schema,
        stream,
        response: (stream ? content["text/event-stream"] : content["application/json"])?.schema,
        served: raw["x-served"] !== false,
        reason: raw["x-served"] === false ? (raw["x-reason"] ?? "this gateway does not serve it") : "",
      });
    }
  }
  // The short name stands for one rpc only (docs/gateway.md, "Names").
  const rpcs = new Map<string, Set<string>>();
  for (const o of ops) {
    const k = `${o.tag}.${o.name}`;
    rpcs.set(k, (rpcs.get(k) ?? new Set()).add(o.canonical));
  }
  for (const o of ops) if (rpcs.get(`${o.tag}.${o.name}`)!.size === 1) o.short = `${o.tag}.${o.name}`;
  return ops.sort((a, b) => a.tag.localeCompare(b.tag) || a.path.localeCompare(b.path) || a.method.localeCompare(b.method));
}

/** The operation's address under /docs/api: "source/RunQuery", with the method when the rpc has two routes. */
type Named = Pick<Operation, "tag" | "name"> & { method: string };
export function opSlug(op: Named, all: Named[]): string {
  const twin = all.some((o) => o !== op && o.tag === op.tag && o.name === op.name);
  return `${op.tag}/${op.name}${twin ? `-${op.method.toLowerCase()}` : ""}`;
}

/** A body with every field at its zero value, to start the form from. */
export function skeleton(s: Schema | undefined, depth = 0): unknown {
  if (!s || depth > 4) return null;
  switch (s.type) {
    case "object":
      if (!s.properties) return {};
      return Object.fromEntries(Object.entries(s.properties).map(([k, v]) => [k, skeleton(v, depth + 1)]));
    case "array":
      return [];
    case "string":
      return s.enum?.[0] ?? "";
    case "integer":
    case "number":
      return 0;
    case "boolean":
      return false;
    default:
      return null;
  }
}

/** The body as sent: fields left as "" are dropped. For a proto string "" is the default anyway, and a
 *  duration or a time does not parse from "" (the gateway answers invalid_argument). */
export function dropEmpty(v: unknown): unknown {
  if (Array.isArray(v)) return v.map(dropEmpty);
  if (v && typeof v === "object")
    return Object.fromEntries(
      Object.entries(v)
        .filter(([, x]) => x !== "")
        .map(([k, x]) => [k, dropEmpty(x)]),
    );
  return v;
}

/** What the form holds for a parameter: one text, or one per item of an array. */
export type Values = Record<string, string | string[]>;

const filled = (v: string | string[] | undefined): string[] => (Array.isArray(v) ? v : v === undefined ? [] : [v]).filter((x) => x.trim() !== "");

/** The parameters the form leaves out that the route needs. */
export const missing = (op: Operation, values: Values) =>
  op.params.filter((p) => (p.required || p.in === "path") && filled(values[p.name]).length === 0).map((p) => p.name);

/** The route's path with its path parameters filled in and its query: empty ones left out, an array's
 *  items repeated (`?kinds=a&kinds=b`), as the gateway reads them. */
export function buildUrl(op: Operation, values: Values): string {
  // A path parameter not filled in yet keeps its {name}, so a sample shows where it goes.
  const path = op.path.replace(/\{([^}]+)\}/g, (hole, name: string) => {
    const v = filled(values[name])[0];
    return v === undefined ? hole : encodeURIComponent(v);
  });
  const q = new URLSearchParams();
  for (const p of op.params) if (p.in === "query") for (const v of filled(values[p.name])) q.append(p.name, v.trim());
  const s = q.toString();
  return s ? `${path}?${s}` : path;
}

/** One form value as JSON: a number or a boolean when the schema says so, else the text. */
function typed(s: Schema, v: string): unknown {
  const t = v.trim();
  if ((s.type === "integer" || s.type === "number") && t !== "" && !Number.isNaN(Number(t))) return Number(t);
  if (s.type === "boolean" && (t === "true" || t === "false")) return t === "true";
  return t;
}

/** The request as JSON-RPC params: the parameters typed, then the body's fields. */
export function rpcParams(op: Operation, values: Values, body?: unknown): Record<string, unknown> {
  const out: Record<string, unknown> = {};
  for (const p of op.params) {
    const vs = filled(values[p.name]);
    if (!vs.length) continue;
    out[p.name] = p.schema.type === "array" ? vs.map((v) => typed(p.schema.items ?? {}, v)) : typed(p.schema, vs[0]);
  }
  if (body && typeof body === "object" && !Array.isArray(body)) Object.assign(out, body);
  return out;
}

/** A shell word in single quotes. */
export const shq = (s: string) => `'${s.replace(/'/g, `'\\''`)}'`;

/** A way in the gateway answers on, as /v1/base/info lists it: "graphql" at "/graphql". */
export type Surface = { name: string; path: string };

/** `surface` stands for the protocol a Send goes over: the sample tab's own when it has one. */
export type Sample = { label: string; lang: string; code: string; surface?: "rest" | "jsonrpc" | "graphql" | "ws" | "mqtt" | "mcp" | "grpc" };

/** A JSON value as a GraphQL literal: strings quoted, numbers bare, objects `{k: v}`. Enums are String
 *  on ahto's schema and int64 kinds are String too (OpenAPI types those as string already). */
function gqlValue(v: unknown): string {
  if (v === null || v === undefined) return "null";
  if (Array.isArray(v)) return `[${v.map(gqlValue).join(", ")}]`;
  if (typeof v === "object")
    return `{${Object.entries(v as Record<string, unknown>)
      .map(([k, x]) => `${k}: ${gqlValue(x)}`)
      .join(", ")}}`;
  return typeof v === "string" ? JSON.stringify(v) : String(v);
}

/** The fields to ask for: every scalar, enum and list of them; an object with fields asked for its own
 *  (two levels down); a map or a plain message (Struct, Any) is a JSON scalar and asked for bare. */
function gqlSelection(s: Schema | undefined, depth = 0): string {
  const out: string[] = [];
  for (const [k, v] of Object.entries(s?.properties ?? {})) {
    const t = v.type === "array" ? (v.items ?? {}) : v;
    if (t.type === "object" && t.properties && Object.keys(t.properties).length) {
      if (depth >= 2) continue;
      out.push(`${k} { ${gqlSelection(t, depth + 1) || "__typename"} }`);
    } else out.push(k);
  }
  return out.join(" ");
}

/** The operation as one GraphQL document (docs/gateway.md, "GraphQL"): a GET rpc is a Query field,
 *  every other a Mutation field, named by the tool name; its arguments are the request's top-level
 *  fields; a stream answers what it collected as `{ items truncated reason }`. */
export function gqlQuery(op: Operation, values: Values, body?: unknown): string {
  const args = Object.entries(rpcParams(op, values, op.method === "GET" ? undefined : body));
  const sel = gqlSelection(op.response) || "__typename";
  const pick = op.stream ? `items { ${sel} } truncated reason` : sel;
  const call = args.length ? `${op.tool}(${args.map(([k, v]) => `${k}: ${gqlValue(v)}`).join(", ")})` : op.tool;
  return `${op.method === "GET" ? "query" : "mutation"} { ${call} { ${pick} } }`;
}

/** A loopback gateway with identity off takes a write only with its write token in this header
 *  (`ahto write-token` prints it). Every sample reads the token from $AHTO_WRITE_TOKEN and never holds a
 *  real one. The spec does not say which rpc is read-only (a POST can be one), so every call that is not
 *  a GET carries the header; it does no harm on a read. */
const WRITE_ENV = "AHTO_WRITE_TOKEN";
/** The header as one curl or `claude mcp add` argument; the double quotes let the shell expand the variable. */
export const writeHeader = `"${WRITE_HEADER}: $${WRITE_ENV}"`;

/** The same request as curl, fetch, Go and JSON-RPC, and over every other surface `surfaces` lists
 *  (GraphQL, WebSocket, MQTT, MCP, gRPC). `base` is where the REST routes are ("http://127.0.0.1:8080",
 *  or "https://demo.ahto.dev/api"), `rpc` the JSON-RPC endpoint. */
export function samples(op: Operation, values: Values, body: unknown, base: string, rpc: string, surfaces: Surface[] = []): Sample[] {
  const url = base.replace(/\/$/, "") + buildUrl(op, values);
  const post = op.method !== "GET";
  const json = post ? JSON.stringify(body ?? {}) : "";
  const accept = op.stream ? "text/event-stream" : "application/json";

  const curl = ["curl", ...(op.stream ? ["-N"] : []), ...(op.method !== "GET" && op.method !== "POST" ? ["-X", op.method] : [])];
  if (post) curl.push("-H", shq("content-type: application/json"), "-H", writeHeader, "-d", shq(json));
  curl.push(shq(url));

  const init = [
    ...(post ? [`  method: "${op.method}",`] : []),
    `  headers: { accept: "${accept}"${post ? `, "content-type": "application/json", "${WRITE_HEADER}": process.env.${WRITE_ENV}` : ""} },`,
    ...(post ? [`  body: JSON.stringify(${json}),`] : []),
  ];
  const read = op.stream
    ? [
        "// Server-sent events: \"message\" is one answer, \"error\" a problem, \"end\" the last.",
        "const reader = res.body.pipeThrough(new TextDecoderStream()).getReader();",
        "for (;;) {",
        "  const { value, done } = await reader.read();",
        "  if (done) break;",
        "  console.log(value);",
        "}",
      ]
    : ["const answer = await res.json();", "if (!res.ok) throw new Error(answer.message); // a Problem: code, message, details"];
  const fetchCode = [`const res = await fetch(${JSON.stringify(url)}, {`, ...init, "});", ...read].join("\n");

  const goBody = post ? `strings.NewReader(${goString(json)})` : "nil";
  const goCode = [
    "package main",
    "",
    "import (",
    '\t"io"',
    '\t"net/http"',
    '\t"os"',
    ...(post ? ['\t"strings"'] : []),
    ")",
    "",
    "func main() {",
    `\treq, err := http.NewRequest(${JSON.stringify(op.method)}, ${JSON.stringify(url)}, ${goBody})`,
    "\tif err != nil {",
    "\t\tpanic(err)",
    "\t}",
    `\treq.Header.Set("Accept", "${accept}")`,
    ...(post ? ['\treq.Header.Set("Content-Type", "application/json")', `\treq.Header.Set("${WRITE_HEADER}", os.Getenv("${WRITE_ENV}"))`] : []),
    "\tres, err := http.DefaultClient.Do(req)",
    "\tif err != nil {",
    "\t\tpanic(err)",
    "\t}",
    "\tdefer res.Body.Close()",
    op.stream ? "\tio.Copy(os.Stdout, res.Body) // one event per answer, as it comes" : "\tio.Copy(os.Stdout, res.Body)",
    "}",
  ].join("\n");

  const call = JSON.stringify({ jsonrpc: "2.0", id: 1, method: op.short, params: rpcParams(op, values, post ? body : undefined) });
  const rpcCode = ["curl", "-H", shq("content-type: application/json"), ...(post ? ["-H", writeHeader] : []), "-d", shq(call), shq(rpc)].join(" ");

  const out: Sample[] = [
    { label: "curl", lang: "sh", code: curl.join(" "), surface: "rest" },
    { label: "fetch", lang: "js", code: fetchCode, surface: "rest" },
    { label: "Go", lang: "go", code: goCode, surface: "rest" },
    {
      label: "JSON-RPC",
      lang: "sh",
      code: op.stream ? `${rpcCode}\n# JSON-RPC answers a stream as one list, up to protocol.streams.max_items.` : rpcCode,
      surface: "jsonrpc",
    },
  ];
  const root = base.replace(/\/$/, "");
  const at = (name: string) => surfaces.find((s) => s.name === name)?.path;
  const ws = (path: string) => root.replace(/^http/, "ws") + path;
  const params = rpcParams(op, values, post ? body : undefined);

  const gql = at("graphql");
  if (gql) {
    const q = JSON.stringify({ query: gqlQuery(op, values, body) });
    const code = ["curl", "-H", shq("content-type: application/json"), ...(post ? ["-H", writeHeader] : []), "-d", shq(q), shq(root + gql)].join(" ");
    out.push({
      label: "GraphQL",
      lang: "sh",
      code: op.stream ? `${code}\n# GraphQL answers a stream with what it collected: items, and whether it stopped early.` : code,
      surface: "graphql",
    });
  }
  const sock = at("ws");
  if (sock) {
    const frame = JSON.stringify({ type: "call", id: "1", rpc: op.short, body: params });
    out.push({
      label: "WebSocket",
      lang: "js",
      code: [
        ...(post
          ? [
              'import WebSocket from "ws"; // Node: a browser cannot set the write header, so a write runs here',
              `const ws = new WebSocket(${JSON.stringify(ws(sock))}, { headers: { ${JSON.stringify(WRITE_HEADER)}: process.env.${WRITE_ENV} } });`,
            ]
          : [`const ws = new WebSocket(${JSON.stringify(ws(sock))});`]),
        `ws.onopen = () => ws.send(JSON.stringify(${frame}));`,
        "ws.onmessage = (e) => {",
        "  const f = JSON.parse(e.data);",
        `  if (f.type === "data") console.log(f.body); // one answer${op.stream ? ", as it comes" : ""}`,
        '  else if (f.type === "error") console.error(f.error); // a Problem: code, message, details',
        '  else if (f.type === "end") ws.close(); // the call is done',
        "};",
        `// ${op.stream ? 'Send {type: "cancel", id: "1"} to stop it. ' : ""}One socket runs up to 64 calls at once, each by its id.`,
      ].join("\n"),
      surface: "ws",
    });
  }
  const mqtt = at("mqtt");
  if (mqtt) {
    const topic = `rpc/${op.short}`;
    out.push({
      label: "MQTT",
      lang: "js",
      code: [
        'import mqtt from "mqtt"; // MQTT 3.1.1 or 5 over WebSocket',
        "",
        post
          ? `const client = mqtt.connect(${JSON.stringify(ws(mqtt))}, { wsOptions: { headers: { ${JSON.stringify(WRITE_HEADER)}: process.env.${WRITE_ENV} } } }); // Node: the write header`
          : `const client = mqtt.connect(${JSON.stringify(ws(mqtt))});`,
        'client.on("connect", () => {',
        `  client.subscribe(${JSON.stringify(topic + "/+")}); // reply${op.stream ? ", end" : ""} and error`,
        `  client.publish(${JSON.stringify(topic)}, JSON.stringify(${JSON.stringify(params)}));`,
        "});",
        'client.on("message", (topic, payload) => console.log(topic, payload.toString()));',
        "// With MQTT 5 the answer goes to your response topic instead, with a status user property.",
      ].join("\n"),
      surface: "mqtt",
    });
  }
  const mcp = at("mcp");
  if (mcp) {
    const call = JSON.stringify({ jsonrpc: "2.0", id: 1, method: "tools/call", params: { name: op.tool, arguments: params } });
    out.push({
      label: "MCP",
      lang: "sh",
      code: [
        ["curl", "-H", shq("content-type: application/json"), "-H", shq("accept: application/json, text/event-stream"), "-H", writeHeader, "-d", shq(call), shq(root + mcp)].join(" "),
        "",
        "# Or give it to an agent: every rpc is a tool. --header goes last: it is variadic.",
        `claude mcp add --transport http ahto ${root + mcp} --header ${writeHeader}`,
      ].join("\n"),
      surface: "mcp",
    });
  }
  // gRPC listens on the gateway's own port, not under a page's /api, and has no reflection: only for a
  // gateway this sample can reach directly, with the .proto from ahto's proto/ folder.
  if (at("grpc") !== undefined && op.full && /^https?:\/\/[^/]+$/.test(root)) {
    const [pkg, method] = [op.full.slice(0, op.full.lastIndexOf(".")), op.full.slice(op.full.lastIndexOf(".") + 1)];
    const dir = pkg.split(".").slice(0, -1).join("/");
    const file = op.tag === "function" ? "service.proto" : `${op.tag}.proto`;
    out.push({
      label: "gRPC",
      lang: "sh",
      code: [
        "# No reflection: grpcurl reads the service from its .proto.",
        [
          "grpcurl",
          ...(root.startsWith("https") ? [] : ["-plaintext"]),
          "-import-path proto",
          `-proto ${dir}/${file}`,
          "-d",
          shq(JSON.stringify(params)),
          root.replace(/^https?:\/\//, ""),
          `${pkg}/${method}`,
        ].join(" "),
      ].join("\n"),
      surface: "grpc",
    });
  }
  return out;
}

/** A Go string literal: backquoted when it can be. */
const goString = (s: string) => (s.includes("`") ? JSON.stringify(s) : `\`${s}\``);

/** A type as a person reads it: "string", "integer", "string[]", "enum", "object". */
export function typeLabel(s: Schema | undefined): string {
  if (!s) return "";
  if (s.$ref) return s.$ref.split("/").pop() ?? "object";
  if (s.type === "array") return `${typeLabel(s.items) || "any"}[]`;
  if (s.enum) return "enum";
  if (s.type === "object" && s.additionalProperties && typeof s.additionalProperties === "object") return `map<string, ${typeLabel(s.additionalProperties)}>`;
  return s.format ? `${s.type} (${s.format})` : (s.type ?? "any");
}

/** An answer's body made easy to read: JSON indented, events one per block, the rest as it came. */
export function pretty(text: string, type: string): string {
  if (/json/.test(type)) {
    try {
      return JSON.stringify(JSON.parse(text), null, 2);
    } catch {
      return text;
    }
  }
  return text;
}

/** The first paragraph of a description as one plain line, without Markdown's marks: a list row's summary. */
export const firstLine = (s: string) =>
  (s.split(/\n\s*\n/)[0] ?? "")
    .replace(/\[([^\]]*)\]\([^)]*\)/g, "$1")
    .replace(/[`*_]/g, "")
    .replace(/\s+/g, " ")
    .trim();

/** A description's first sentence, for a header's one-line summary. */
export function summaryOf(s: string): string {
  const line = firstLine(s);
  const m = /^.*?[.!?](?=\s|$)/.exec(line);
  return m ? m[0] : line;
}

/** Whether an operation matches a search: every word is in its name, route, backend or summary, any case. */
export function matches(o: Pick<Operation, "name" | "path" | "tag" | "description" | "canonical">, query: string): boolean {
  const words = query.toLowerCase().split(/\s+/).filter(Boolean);
  if (!words.length) return true;
  const hay = `${o.name} ${o.path} ${o.tag} ${o.canonical} ${firstLine(o.description)}`.toLowerCase();
  return words.every((w) => hay.includes(w));
}
