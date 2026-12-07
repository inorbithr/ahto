// The docs at /docs (src/docs-data.ts, atlas/prd/0003). Written for ahto on 2026-11-26.
import assert from "node:assert/strict";
import { test } from "node:test";
import { readdirSync, readFileSync } from "node:fs";
import { GROUP_NAMES, GROUP_ORDER, LAYOUT, docMdUrl, docUrl, llmsFull, llmsTxt, rewriteLinks, splitDocs, stripPrivate, summaryOf } from "../src/docs-data.ts";

const README = `# ahto

ahto turns a repository into a lake you can ask. It is one binary.

## Contents

- [Install](#install)

## Install

Build it from source:

<!-- private:start -->
\`\`\`sh
git clone https://example.invalid/secret/ahto
\`\`\`
<!-- private:end -->

### Check

See [the gateway](docs/gateway.md#the-source-service) and [Configuration](#configuration).

## Configuration

Settings come from \`ahto.yaml\`. Read [more](docs/gateway.md).

\`\`\`md
## Not a section
[kept](#install)
\`\`\`

## More

- [docs](docs/)
`;

const GATEWAY = `# The gateway

The gateway serves [every surface](#surfaces): REST, gRPC and more.

## Surfaces

Back to [install](../README.md#install), [the overview](../README.md), [the code](../src/main.go) and [mail](mailto:x@example.invalid).

## The source service

Inline \`[not](a-link)\` stays.
`;

const pages = () =>
  splitDocs([
    { file: "README.md", text: README },
    { file: "docs/gateway.md", text: GATEWAY },
  ]);

test("private blocks are dropped; a stray, nested, shared-line or unclosed marker fails", () => {
  assert.equal(stripPrivate("a\n<!-- private:start -->\nb\n<!-- private:end -->\nc"), "a\nc");
  assert.throws(() => stripPrivate("a\n<!-- private:end -->"), /no private:start/);
  assert.throws(() => stripPrivate("<!-- private:start -->\n<!-- private:start -->"), /inside the one opened on line 1/);
  assert.throws(() => stripPrivate("x <!-- private:start -->"), /a line of its own/);
  assert.throws(() => stripPrivate("<!-- private:start -->\nb", "README.md"), /README.md:1: private block is not closed/);
  // A line naming the private repository fails unless it is in a private block.
  assert.throws(() => stripPrivate("a\ngit clone https://github.com/inorbithr/ahto && cd ahto", "README.md"), /README.md:2: names the private repository/);
  assert.throws(() => stripPrivate('import "github.com/inorbithr/ahto/src/adapters"'), /names the private repository/);
  assert.throws(() => stripPrivate("a\ngit clone git@github.com:0x19/ahto.git", "README.md"), /README.md:2: names the private repository/);
  assert.throws(() => stripPrivate("see https://ahto.pages.dev"), /names the private repository/);
  assert.equal(stripPrivate("a\n<!-- private:start -->\ngithub.com/inorbithr/ahto\ngithub.com/0x19/ahto\n<!-- private:end -->"), "a");
  // The shared UI package and the site are other names under the same owner, not this repository.
  assert.equal(stripPrivate('the frame comes from "@inorbithr/ui"'), 'the frame comes from "@inorbithr/ui"');
});

test("the README is the overview and one page per section; each page has a group", () => {
  const p = pages();
  assert.deepEqual(
    p.map((x) => [x.slug, x.group, x.title]),
    [
      ["", "start", "ahto"],
      ["gateway", "api", "The gateway"],
      ["install", "use", "Install"],
      ["configuration", "config", "Configuration"],
    ],
  );
  const install = p[2].text;
  assert.match(install, /^# Install\n/);
  assert.match(install, /\n## Check\n/);
  assert.doesNotMatch(install, /secret|private:/);
  // A `##` inside a fence is not a section, and stays as written.
  assert.match(p[3].text, /```md\n## Not a section\n\[kept\]\(#install\)\n```/);
});

test("links lead to the page that holds the heading; other repository files keep only their text", () => {
  const [, gateway, install, config] = pages();
  assert.match(install.text, /\[the gateway\]\(\/docs\/gateway#the-source-service\)/);
  assert.match(install.text, /\[Configuration\]\(\/docs\/configuration\)/);
  assert.match(config.text, /\[more\]\(\/docs\/gateway\)/);
  assert.match(gateway.text, /\[every surface\]\(#surfaces\)/);
  assert.match(gateway.text, /\[install\]\(\/docs\/install\)/);
  assert.match(gateway.text, /\[the overview\]\(\/docs\)/);
  assert.match(gateway.text, /, the code and mail\./);
  assert.match(gateway.text, /`\[not\]\(a-link\)`/);
});

test("rewriteLinks keeps code fences and inline code as written", () => {
  const out = rewriteLinks("[a](x) `[b](y)`\n```\n[c](z)\n```", (h) => (h === "x" ? "/docs/x" : null));
  assert.equal(out, "[a](/docs/x) `[b](y)`\n```\n[c](z)\n```");
});

test("a summary is the first sentence under the title, or nothing when the page opens with code", () => {
  assert.equal(summaryOf("# T\n\nThe **gateway** serves [REST](x), `gRPC`. More."), "The gateway serves REST, gRPC.");
  assert.equal(summaryOf("# T\n\nBuild it from source:\n\n```sh\nmake\n```"), "Build it from source.");
  assert.equal(summaryOf("# T\n\n```sh\nmake\n```\n\nLater prose."), "");
  assert.equal(summaryOf("# T\n\n| a |\n|---|"), "");
  assert.equal(summaryOf("# T\n\nCGO_ENABLED is set."), "CGO_ENABLED is set.");
});

test("two pages at one address, or a page at /docs/api, fail the build", () => {
  assert.throws(() => splitDocs([{ file: "docs/api.md", text: "# API\n" }]), /\/docs\/api/);
  assert.throws(
    () =>
      splitDocs([
        { file: "README.md", text: "# a\n\n## Gateway\n" },
        { file: "docs/gateway.md", text: "# g\n" },
      ]),
    /two docs pages would live at \/docs\/gateway/,
  );
});

test("llms.txt lists each page's Markdown with its summary, and the API", () => {
  const p = pages();
  const txt = llmsTxt(p);
  assert.match(txt, /^# ahto\n\n> ahto turns a repository into a lake you can ask\.\n/);
  assert.match(txt, /- \[Install\]\(\/docs\/install\.md\): Build it from source\./);
  assert.match(txt, /- \[The gateway\]\(\/docs\/gateway\.md\): The gateway serves every surface\.\n/);
  assert.match(txt, /\(\/api\/openapi\.json\)/);
  assert.match(txt, /\(\/docs\/api\)/);
  assert.match(txt, /\(\/api\/llms\.txt\)/);
  const full = llmsFull(p);
  assert.match(full, /\(From \/docs\/gateway\)\n\n---\n\n# Install/);
  assert.equal(docUrl(""), "/docs");
  assert.equal(docMdUrl(""), "/docs/index.md");
});

test("every README section and docs file is placed in a group, once", () => {
  const root = new URL("../../../", import.meta.url);
  const files = [{ file: "README.md", text: readFileSync(new URL("README.md", root), "utf8") }];
  for (const f of readdirSync(new URL("docs/", root)).filter((n) => n.endsWith(".md")))
    files.push({ file: `docs/${f}`, text: readFileSync(new URL(`docs/${f}`, root), "utf8") });
  const placed = LAYOUT.flatMap(([, slugs]) => slugs);
  assert.equal(new Set(placed).size, placed.length, "a slug is listed twice");
  assert.deepEqual(GROUP_ORDER, LAYOUT.map(([g]) => g));
  const missing = splitDocs(files).map((p) => p.slug).filter((s) => !placed.includes(s));
  assert.deepEqual(missing, []);
});

test("the README's More table lists every page of LAYOUT in LAYOUT's groups", () => {
  const root = new URL("../../../", import.meta.url);
  const readme = readFileSync(new URL("README.md", root), "utf8");
  const more = readme.slice(readme.indexOf("\n## More\n"), readme.indexOf("\n## Licence"));
  const rows = [...more.matchAll(/^\| (.+?) \| (.+) \|$/gm)].filter((m) => m[1] !== "Group" && !m[1].startsWith("---"));
  assert.deepEqual(rows.map((m) => m[1]), GROUP_ORDER.map((g) => GROUP_NAMES[g]));
  // A docs file links as docs/<slug>.md, a README section as #<slug>; the overview is the README itself.
  const slugOf = (href: string) => href.replace(/^docs\//, "").replace(/\.md$/, "").replace(/^#/, "");
  LAYOUT.forEach(([g, slugs], i) => {
    const got = [...rows[i][2].matchAll(/\]\(([^)]+)\)/g)].map((m) => m[1]).filter((h) => !h.startsWith("atlas/")).map(slugOf);
    assert.deepEqual(got, slugs.filter((s) => s), `README More row "${GROUP_NAMES[g]}" differs from LAYOUT`);
  });
});

test("the docs read start, MCP, core features, configuration, operations, development; one start page", () => {
  assert.deepEqual(GROUP_ORDER, ["start", "api", "use", "config", "operate", "project"]);
  const first = LAYOUT.find(([g]) => g === "api")![1][0];
  assert.equal(first, "mcp");
  assert.ok(!LAYOUT.flatMap(([, s]) => s).includes("quick-start"), "Quick start is part of Getting started");
});
