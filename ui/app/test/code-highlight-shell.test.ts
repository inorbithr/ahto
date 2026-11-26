import assert from "node:assert/strict";
import { test } from "node:test";
import { cut, languageOf } from "../src/code-highlight-parse.ts";

/** Each coloured piece of `src` as "text:rule", so a test reads like the line it checks. */
async function marks(src: string): Promise<string[]> {
  const lang = await languageOf("shell");
  assert.ok(lang, "the shell parser loads");
  return cut(src, lang)
    .flat()
    .filter((p) => p.rule && p.s.trim())
    .map((p) => `${p.s.trim()}:${p.rule}`);
}

test("shell: any command at a command position is a function, its flags are properties", async () => {
  const m = await marks("ahto serve --repo ./x -v && go test ./... | tee out.txt");
  for (const want of ["ahto:function", "--repo:property", "-v:property", "&&:operator", "go:function", "|:operator", "tee:function"])
    assert.ok(m.includes(want), `${want} in ${m.join(" ")}`);
  assert.ok(!m.includes("serve:function"), "a subcommand is an argument, not a command");
});

test("shell: variables, assignments, prompts, URLs, strings and comments", async () => {
  const m = await marks('$ AHTO_TOKEN=abc curl -H "Authorization: Bearer $AHTO_TOKEN" https://demo.ahto.dev/api/health # ping');
  for (const want of ["$:meta", "AHTO_TOKEN=:definition", "curl:function", "-H:property", "https://demo.ahto.dev/api/health:link", "# ping:comment"])
    assert.ok(m.includes(want), `${want} in ${m.join(" ")}`);
  assert.ok(m.some((p) => p.endsWith(":string")), "the quoted header is a string");
});

test("shell: a continued line keeps its arguments, sudo passes the command on", async () => {
  const m = await marks("sudo docker run \\\n  --rm ghcr.io/x/y:1\n");
  assert.ok(m.includes("docker:function"), m.join(" "));
  assert.ok(m.includes("--rm:property"), m.join(" "));
  assert.ok(!m.includes("ghcr.io/x/y:1:function"), "the image after a continuation is an argument");
});
