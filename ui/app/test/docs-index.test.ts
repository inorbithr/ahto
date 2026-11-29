// What ⌘K finds in the docs (src/docs-index.ts): pages, their headings and the API's operations, each with its
// address under /docs, ranked on search.ts's scale. Written for ahto on 2026-11-26.
import assert from "node:assert/strict";
import { test } from "node:test";
import type { DocPage } from "../src/docs-data.ts";
import { docsIndex, findDocs } from "../src/docs-index.ts";
import type { Spec } from "../src/openapi.ts";

const pages: DocPage[] = [
  { slug: "", title: "ahto", group: "start", summary: "What ahto is.", text: "# ahto\n\nIntro.\n\n## Why\n\nText.", source: "README.md" },
  {
    slug: "gateway",
    title: "Gateway",
    group: "reference",
    summary: "Every surface the gateway serves.",
    text: "# Gateway\n\n## MQTT\n\nOver WebSocket.\n\n### Topics\n\nrpc/<name>.\n\n#### Deep\n\nNot indexed.",
    source: "docs/gateway.md",
  },
];

const spec: Spec = {
  paths: {
    "/v1/base/ping": {
      get: {
        operationId: "base.BaseService.Ping",
        tags: ["base"],
        "x-rpc": "ahto.base.v1.BaseService/Ping",
        responses: { "200": { content: { "application/json": { schema: { type: "object" } } } } },
      },
    },
  },
};

test("the index holds each page, its h2 and h3 headings, and each operation", () => {
  const index = docsIndex(pages, spec);
  const by = (href: string) => index.find((h) => h.href === href);
  assert.equal(by("/docs")?.title, "Overview");
  assert.equal(by("/docs/gateway")?.kind, "page");
  assert.equal(by("/docs/gateway#mqtt")?.where, "Gateway");
  assert.equal(by("/docs/gateway#topics")?.kind, "heading");
  assert.equal(by("/docs/gateway#deep"), undefined);
  const op = index.find((h) => h.kind === "op")!;
  assert.match(op.href, /^\/docs\/api\//);
  assert.equal(op.where, "GET /v1/base/ping");
});

test("with no API document the pages are still found", () => {
  const index = docsIndex(pages, null);
  assert.ok(index.length > 0);
  assert.ok(index.every((h) => h.kind !== "op"));
});

test("every word must be there; a title that matches ranks first, a page above its heading", () => {
  const index = docsIndex(pages, spec);
  assert.deepEqual(findDocs(index, ""), []);
  assert.deepEqual(findDocs(index, "nothing-like-this"), []);
  const mqtt = findDocs(index, "mqtt");
  assert.equal(mqtt[0].href, "/docs/gateway#mqtt");
  const gw = findDocs(index, "gateway");
  assert.equal(gw[0].href, "/docs/gateway");
  assert.ok(gw.slice(1).every((h) => h.score <= gw[0].score));
  assert.equal(findDocs(index, "ping")[0].kind, "op");
  assert.equal(findDocs(index, "gateway", 2).length, 2);
});
