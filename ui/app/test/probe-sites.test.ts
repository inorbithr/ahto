// The code view marks only the lines GetProbeSites returns and offers a probe only there (issue 431). The
// fetch is a fake gateway; the rest is the helpers src/debug.ts gives the view.
import assert from "node:assert/strict";
import { beforeEach, test } from "node:test";
import { probeSiteLines, siteProblem } from "../src/debug.ts";

const build = { service: "gateway", version: "v1" };
let asked: string[] = [];
let reply: { status: number; body: unknown } = { status: 200, body: {} };
beforeEach(() => {
  asked = [];
  globalThis.fetch = (async (input: string | URL | Request) => {
    asked.push(String(input));
    return new Response(JSON.stringify(reply.body), { status: reply.status, headers: { "content-type": "application/json" } });
  }) as typeof fetch;
});

test("the lines the endpoint returns are the only ones that can be probed", async () => {
  reply = { status: 200, body: { known: true, file: "src/a.go", sites: [{ line: 4, function: "f", variables: [] }, { line: 9, function: "f", variables: ["x"] }] } };
  const sites = await probeSiteLines(build, "src/a.go");
  assert.match(asked[0], /\/v1\/debug\/probes\/sites\?service=gateway&version=v1&file=src%2Fa\.go$/);
  assert.deepEqual([...sites!], [4, 9]);
  assert.equal(siteProblem(sites, 4), "");
  assert.equal(siteProblem(sites, 9), "");
  assert.match(siteProblem(sites, 5), /no probe site on line 5/);
});

test("a build with no site table keeps the plain behaviour: any line", async () => {
  reply = { status: 200, body: { known: false, file: "", sites: [] } };
  const sites = await probeSiteLines(build, "src/a.go");
  assert.equal(sites, null);
  assert.equal(siteProblem(sites, 5), "");
  assert.equal(siteProblem(undefined, 5), "");
});

test("a build with a table and no site in the file says so: no line", async () => {
  reply = { status: 404, body: { code: "not_found", message: "no file of the build matches a.go" } };
  const sites = await probeSiteLines(build, "src/a.go");
  assert.equal(sites!.size, 0);
  assert.match(siteProblem(sites, 1), /no probe site in this file/);
});

test("any other failure is thrown, never read as no sites", async () => {
  reply = { status: 500, body: { code: "internal", message: "boom" } };
  await assert.rejects(probeSiteLines(build, "src/a.go"), /boom/);
});
