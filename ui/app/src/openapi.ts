// The API explorer's pure part (/docs/api): the gateway's OpenAPI document (src/protocol/openapi.go) as a
// list of operations, each with its names, the URL a form makes and the code that sends the same request.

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
export function opSlug(op: Operation, all: Operation[]): string {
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

export type Sample = { label: string; lang: string; code: string };

/** The same request as curl, fetch, Go and JSON-RPC. `base` is where the REST routes are
 *  ("http://127.0.0.1:8080", or "https://demo.ahto.dev/api"), `rpc` the JSON-RPC endpoint. */
export function samples(op: Operation, values: Values, body: unknown, base: string, rpc: string): Sample[] {
  const url = base.replace(/\/$/, "") + buildUrl(op, values);
  const post = op.method !== "GET";
  const json = post ? JSON.stringify(body ?? {}) : "";
  const accept = op.stream ? "text/event-stream" : "application/json";

  const curl = ["curl", ...(op.stream ? ["-N"] : []), ...(op.method !== "GET" && op.method !== "POST" ? ["-X", op.method] : [])];
  if (post) curl.push("-H", shq("content-type: application/json"), "-d", shq(json));
  curl.push(shq(url));

  const init = [
    ...(post ? [`  method: "${op.method}",`] : []),
    `  headers: { accept: "${accept}"${post ? `, "content-type": "application/json"` : ""} },`,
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
    ...(post ? ['\treq.Header.Set("Content-Type", "application/json")'] : []),
    "\tres, err := http.DefaultClient.Do(req)",
    "\tif err != nil {",
    "\t\tpanic(err)",
    "\t}",
    "\tdefer res.Body.Close()",
    op.stream ? "\tio.Copy(os.Stdout, res.Body) // one event per answer, as it comes" : "\tio.Copy(os.Stdout, res.Body)",
    "}",
  ].join("\n");

  const call = JSON.stringify({ jsonrpc: "2.0", id: 1, method: op.short, params: rpcParams(op, values, post ? body : undefined) });
  const rpcCode = ["curl", "-H", shq("content-type: application/json"), "-d", shq(call), shq(rpc)].join(" ");

  return [
    { label: "curl", lang: "sh", code: curl.join(" ") },
    { label: "fetch", lang: "js", code: fetchCode },
    { label: "Go", lang: "go", code: goCode },
    { label: "JSON-RPC", lang: "sh", code: op.stream ? `${rpcCode}\n# JSON-RPC answers a stream as one list, up to protocol.streams.max_items.` : rpcCode },
  ];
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
