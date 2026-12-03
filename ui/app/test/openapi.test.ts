// The API explorer's helpers (src/openapi.ts, atlas/prd/0003). Written for ahto on 2026-11-26; the spec
// below has the shapes src/protocol/openapi.go writes.
import assert from "node:assert/strict";
import { test } from "node:test";
import { buildUrl, firstLine, matches, summaryOf, dropEmpty, gqlQuery, missing, operations, opSlug, rpcParams, samples, shq, skeleton, snake, typeLabel, type Spec } from "../src/openapi.ts";

const spec: Spec = {
  paths: {
    "/v1/base/ping": {
      get: {
        operationId: "base.BaseService.Ping",
        tags: ["base"],
        "x-rpc": "ahto.base.v1.BaseService/Ping",
        parameters: [{ in: "query", name: "message", schema: { type: "string" } }],
        responses: { "200": { content: { "application/json": { schema: { type: "object" } } } } },
      },
    },
    "/v1/base/watch": {
      post: {
        operationId: "base.BaseService.Watch",
        tags: ["base"],
        "x-rpc": "ahto.base.v1.BaseService/Watch",
        requestBody: { content: { "application/json": { schema: { type: "object", properties: { count: { type: "integer" }, interval_ms: { type: "integer" } } } } } },
        responses: { "200": { content: { "text/event-stream": { schema: { type: "object" } } } } },
      },
    },
    "/v1/source/search": {
      get: {
        operationId: "source.SourceService.Search",
        tags: ["source"],
        "x-rpc": "ahto.source.v1.SourceService/Search",
        parameters: [
          { in: "query", name: "q", required: true, schema: { type: "string" } },
          { in: "query", name: "kinds", schema: { type: "array", items: { type: "string", enum: ["SEARCH_KIND_FILE", "SEARCH_KIND_COMMIT"] } } },
          { in: "query", name: "limit", schema: { type: "integer" } },
          { in: "query", name: "exact", schema: { type: "boolean" } },
        ],
      },
    },
    "/v1/functions/{name}/runs": {
      get: { operationId: "function.FunctionService.ListRuns", tags: ["function"], parameters: [{ in: "path", name: "name", required: true, schema: { type: "string" } }] },
    },
    "/v1/settings": {
      get: { operationId: "settings.SettingsService.Get", tags: ["settings"] },
      post: {
        operationId: "settings.SettingsService.Set",
        tags: ["settings"],
        requestBody: {
          content: {
            "application/json": {
              schema: { type: "object", properties: { unset: { type: "array", items: { type: "string" } }, values: { type: "object", additionalProperties: { type: "string" } } } },
            },
          },
        },
      },
    },
    "/v1/other/get": { get: { operationId: "other.AService.Get", tags: ["other"] } },
    "/v1/other/b-get": { get: { operationId: "other.BService.Get", tags: ["other"] } },
  },
};

test("snake case is the gateway's (transcode.Snake): tool names match MCP's", () => {
  assert.equal(snake("Ping"), "ping");
  assert.equal(snake("GetFile"), "get_file");
  assert.equal(snake("GetHTTPInfo"), "get_http_info");
  assert.equal(snake("ListV2Runs"), "list_v2_runs");
  assert.equal(snake("SHA256Sum"), "sha256_sum");
});

test("operations carry the three names, the full proto name, a stream flag, in backend then path order", () => {
  const ops = operations(spec);
  assert.deepEqual(
    ops.map((o) => `${o.method} ${o.path}`),
    ["GET /v1/base/ping", "POST /v1/base/watch", "GET /v1/functions/{name}/runs", "GET /v1/other/b-get", "GET /v1/other/get", "GET /v1/settings", "POST /v1/settings", "GET /v1/source/search"],
  );
  const ping = ops[0];
  assert.equal(ping.canonical, "base.BaseService.Ping");
  assert.equal(ping.short, "base.Ping");
  assert.equal(ping.tool, "base_ping");
  assert.equal(ping.full, "ahto.base.v1.BaseService.Ping");
  assert.equal(ops[1].stream, true);
  assert.equal(ping.stream, false);
  // Two services of one backend with the same method: no short name.
  assert.equal(ops.find((o) => o.path === "/v1/other/get")!.short, "other.AService.Get");
  // Two routes of one rpc name get the method in their address.
  assert.equal(opSlug(ops[5], ops), "settings/Get");
  assert.equal(opSlug(ping, ops), "base/Ping");
});

test("the URL fills path parameters, leaves empty ones out and repeats an array's items", () => {
  const ops = operations(spec);
  const search = ops.find((o) => o.name === "Search")!;
  assert.equal(buildUrl(search, { q: "main loop", kinds: ["SEARCH_KIND_FILE", "", "SEARCH_KIND_COMMIT"], limit: "" }), "/v1/source/search?q=main+loop&kinds=SEARCH_KIND_FILE&kinds=SEARCH_KIND_COMMIT");
  assert.deepEqual(missing(search, { q: " " }), ["q"]);
  const runs = ops.find((o) => o.name === "ListRuns")!;
  assert.equal(buildUrl(runs, { name: "a/b c" }), "/v1/functions/a%2Fb%20c/runs");
  assert.equal(buildUrl(runs, { name: "" }), "/v1/functions/{name}/runs");
  assert.deepEqual(missing(runs, {}), ["name"]);
});

test("a body starts at zero values; empty strings are left out when sent", () => {
  const set = operations(spec).find((o) => o.name === "Set")!;
  assert.deepEqual(skeleton(set.body), { unset: [], values: {} });
  assert.deepEqual(skeleton({ type: "object", properties: { sql: { type: "string" }, limit: { type: "integer" }, k: { type: "string", enum: ["A", "B"] } } }), { sql: "", limit: 0, k: "A" });
  assert.deepEqual(dropEmpty({ sql: "SELECT 1", timeout: "", nested: { a: "", b: 1 }, list: [""] }), { sql: "SELECT 1", nested: { b: 1 }, list: [""] });
  assert.equal(typeLabel(set.body!.properties!.values), "map<string, string>");
  assert.equal(typeLabel({ type: "array", items: { type: "string", enum: ["A"] } }), "enum[]");
});

test("JSON-RPC params are typed from the schema", () => {
  const search = operations(spec).find((o) => o.name === "Search")!;
  assert.deepEqual(rpcParams(search, { q: "x", limit: "5", exact: "true", kinds: ["SEARCH_KIND_FILE"] }), { q: "x", limit: 5, exact: true, kinds: ["SEARCH_KIND_FILE"] });
  assert.deepEqual(rpcParams(search, { limit: "five" }), { limit: "five" });
});

test("samples send the same request four ways", () => {
  const ops = operations(spec);
  const watch = ops[1];
  const s = samples(watch, {}, { count: 3 }, "https://demo.ahto.dev/api/", "https://demo.ahto.dev/api/rpc");
  assert.deepEqual(
    s.map((x) => x.label),
    ["curl", "fetch", "Go", "JSON-RPC"],
  );
  assert.equal(s[0].code, `curl -N -H 'content-type: application/json' -H "Ahto-Write: $AHTO_WRITE_TOKEN" -d '{"count":3}' 'https://demo.ahto.dev/api/v1/base/watch'`);
  assert.match(s[1].code, /fetch\("https:\/\/demo\.ahto\.dev\/api\/v1\/base\/watch"/);
  assert.match(s[1].code, /body: JSON\.stringify\(\{"count":3\}\)/);
  assert.match(s[2].code, /http\.NewRequest\("POST", "https:\/\/demo\.ahto\.dev\/api\/v1\/base\/watch", strings\.NewReader\(`\{"count":3\}`\)\)/);
  assert.match(s[3].code, /"method":"base\.Watch","params":\{"count":3\}/);
  assert.match(s[3].code, /'https:\/\/demo\.ahto\.dev\/api\/rpc'/);

  const ping = samples(ops[0], { message: "it's" }, undefined, "http://127.0.0.1:8080", "http://127.0.0.1:8080/rpc");
  assert.equal(ping[0].code, `curl 'http://127.0.0.1:8080/v1/base/ping?message=it%27s'`);
  assert.doesNotMatch(ping[2].code, /strings/);
  assert.equal(shq("it's"), `'it'\\''s'`);
});

test("samples add each surface the gateway serves, and gRPC only for a direct gateway", () => {
  const ops = operations(spec);
  const surfaces = ["graphql", "ws", "mqtt", "mcp"].map((name) => ({ name, path: `/${name === "mcp" ? "mcp" : name}` }));
  const s = samples(ops[1], {}, { count: 3 }, "https://demo.ahto.dev/api", "https://demo.ahto.dev/api/rpc", surfaces);
  assert.deepEqual(
    s.map((x) => x.label),
    ["curl", "fetch", "Go", "JSON-RPC", "GraphQL", "WebSocket", "MQTT", "MCP"],
  );
  const by = (l: string) => s.find((x) => x.label === l)!;
  assert.match(by("GraphQL").code, /mutation \{ base_watch\(count: 3\) \{ items \{/);
  assert.match(by("WebSocket").code, /new WebSocket\("wss:\/\/demo\.ahto\.dev\/api\/ws"/);
  assert.match(by("WebSocket").code, /"type":"call".*"rpc":"base\.Watch"/s);
  assert.match(by("MQTT").code, /rpc\/base\.Watch/);
  assert.match(by("MCP").code, /"name":"base_watch","arguments":\{"count":3\}/);
  assert.equal(by("MQTT").surface, "mqtt");
  // The write token rides in Ahto-Write; --header is variadic, so it follows the name and URL.
  assert.match(by("MCP").code, /^claude mcp add --transport http ahto https:\/\/demo\.ahto\.dev\/api\/mcp --header "Ahto-Write: \$AHTO_WRITE_TOKEN"$/m);
  assert.match(by("MCP").code, /-H "Ahto-Write: \$AHTO_WRITE_TOKEN" -d /);

  const direct = samples(ops[0], {}, undefined, "http://127.0.0.1:8080", "http://127.0.0.1:8080/rpc", [{ name: "grpc", path: "" }]);
  assert.match(direct.find((x) => x.label === "gRPC")!.code, /grpcurl -plaintext .*127\.0\.0\.1:8080 ahto\.base\.v1\.BaseService\/Ping/s);
});

test("a write carries the Ahto-Write header on every surface, a GET does not", () => {
  const ops = operations(spec);
  const surfaces = [{ name: "graphql", path: "/graphql" }, { name: "ws", path: "/ws" }, { name: "mqtt", path: "/mqtt" }];
  const w = samples(ops[1], {}, { count: 3 }, "http://127.0.0.1:8080", "http://127.0.0.1:8080/rpc", surfaces);
  const by = (l: string) => w.find((x) => x.label === l)!.code;
  assert.match(by("curl"), /-H "Ahto-Write: \$AHTO_WRITE_TOKEN" -d /);
  assert.match(by("fetch"), /"Ahto-Write": process\.env\.AHTO_WRITE_TOKEN/);
  assert.match(by("Go"), /req\.Header\.Set\("Ahto-Write", os\.Getenv\("AHTO_WRITE_TOKEN"\)\)/);
  assert.match(by("JSON-RPC"), /-H "Ahto-Write: \$AHTO_WRITE_TOKEN" -d /);
  assert.match(by("GraphQL"), /-H "Ahto-Write: \$AHTO_WRITE_TOKEN" -d /);
  assert.match(by("WebSocket"), /new WebSocket\("ws:\/\/127\.0\.0\.1:8080\/ws", \{ headers: \{ "Ahto-Write": process\.env\.AHTO_WRITE_TOKEN \} \}\)/);
  assert.match(by("MQTT"), /wsOptions: \{ headers: \{ "Ahto-Write": process\.env\.AHTO_WRITE_TOKEN \} \}/);
  const r = samples(ops[0], {}, undefined, "http://127.0.0.1:8080", "http://127.0.0.1:8080/rpc", surfaces);
  for (const x of r) assert.doesNotMatch(x.code, /Ahto-Write/, x.label);
});

test("a GraphQL query reads its arguments from the request and its fields from the schema", () => {
  const ping = operations(spec)[0];
  assert.match(gqlQuery(ping, { message: "hi" }), /^query \{ base_ping\(message: "hi"\) \{ .+ \} \}$/);
});

test("a method the gateway documents but does not serve says why", () => {
  const ops = operations({
    paths: {
      "/v1/identity/sign-in": { post: { operationId: "identity.IdentityService.VerifySignIn", tags: ["identity"], "x-served": false, "x-reason": "identity is off here" } },
      "/v1/base/ping": { get: { operationId: "base.BaseService.Ping", tags: ["base"] } },
    },
  });
  const by = Object.fromEntries(ops.map((o) => [o.name, o]));
  assert.deepEqual([by.VerifySignIn!.served, by.VerifySignIn!.reason], [false, "identity is off here"]);
  assert.deepEqual([by.Ping!.served, by.Ping!.reason], [true, ""]);
});

test("search matches the name, the route and the summary, every word", () => {
  const [op] = operations({ paths: { "/v1/source/query": { post: { operationId: "source.SourceService.RunQuery", tags: ["source"], description: "Runs a **read-only** SQL query.\n\nMore." } } } });
  assert.equal(firstLine(op!.description), "Runs a read-only SQL query.");
  assert.equal(summaryOf(op!.description), "Runs a read-only SQL query.");
  for (const q of ["", "runquery", "SQL read", "/v1/source", "source"]) assert.ok(matches(op!, q), q);
  assert.ok(!matches(op!, "sql delete"));
});
