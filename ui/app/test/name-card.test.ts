// The name card's helpers in src/name-card.ts (study 0025, step 2), against a fake fetch. The explain_symbol rows
// follow the live gateway's answer on 2026-11-28 (ahto's own Service.GetInfo in src/base/base.go): the same
// sections and detail strings, with invented paths, names and ids.
// Written for ahto on 2026-11-28.
import assert from "node:assert/strict";
import { beforeEach, test } from "node:test";
import { askFor, cardOf, clearNameCards, goModule, importedPath, loadCard, loadTargets, moduleOf, placeTargets, targetAt, targetsSql, utf16Offsets, type Target } from "../src/name-card.ts";
import { clearSourceCache } from "../src/source.ts";
import { panelAt } from "../src/hover-panel.ts";

const BLOB = "b".repeat(40);
type Row = Parameters<typeof placeTargets>[2][number];
// [what, idx, kind, name, container, qualifier, import_path, resolution, target_symbol_idx, start_byte, end_byte]
const def = (idx: number, kind: string, name: string, container: string | null, s: number): Row => ["def", idx, kind, name, container, null, null, null, null, s, s + new TextEncoder().encode(name).length];
const use = (what: "ref" | "call", name: string, q: string | null, ip: string | null, res: string, t: number | null, s: number, e: number): Row => [what, 0, null, name, null, q, ip, res, t, s, e];
const bytes = (text: string, sub: string, from = 0) => new TextEncoder().encode(text.slice(0, text.indexOf(sub, from))).length;

test("utf16Offsets turns UTF-8 byte offsets into UTF-16 columns past multibyte text", () => {
  // "é" is 2 bytes and 1 unit, "😀" is 4 bytes and 2 units.
  const m = utf16Offsets("aé😀b", [0, 1, 3, 7, 8]);
  assert.deepEqual([...m.entries()], [
    [0, 0],
    [1, 1],
    [3, 2],
    [7, 4],
    [8, 5],
  ]);
});

test("importedPath resolves a relative import against the file's folder, and refuses anything else", () => {
  assert.equal(importedPath("ui/app/src/views/code-file.tsx", "../source.ts"), "ui/app/src/source.ts");
  assert.equal(importedPath("ui/app/src/views/code-file.tsx", "./name-card.tsx"), "ui/app/src/views/name-card.tsx");
  assert.equal(importedPath("a.ts", "../../x.ts"), "");
  assert.equal(importedPath("a/b.ts", "react"), "");
});

test("targetsSql refuses anything but a blob id", () => {
  assert.match(targetsSql(BLOB), /blob_oid = 'b{40}'/);
  assert.throws(() => targetsSql("x' or 1=1 --"), /not a blob id/);
});

test("placeTargets places definitions and uses, resolves what it can and leaves out what the card cannot help with", () => {
  const text = [
    "// café",
    "func (s *Service) GetInfo() { runtime.Version(); len(x); s.helper() }",
    'import { getFile as file } from "../source.ts";',
    "file(); missing();",
  ].join("\n");
  const l2 = text.indexOf("func");
  const rows: Row[] = [
    def(1, "method", "GetInfo", "Service", bytes(text, "GetInfo")),
    def(2, "function", "helper", null, 999), // where the row puts it holds other text: left out
    use("call", "Version", "runtime", "runtime", "import", null, bytes(text, "runtime."), bytes(text, "();", l2)),
    use("call", "len", null, null, "predeclared", null, bytes(text, "len"), bytes(text, "len") + 3),
    use("ref", "x", null, null, "local", null, bytes(text, "x)"), bytes(text, "x)") + 1),
    use("call", "helper", "s", null, "same_file", 1, bytes(text, "s.helper"), bytes(text, "s.helper") + 8),
    use("call", "file", null, "../source.ts#getFile", "import", null, bytes(text, "file()"), bytes(text, "file()") + 4),
    // A row whose span holds other text than its name: left out.
    use("call", "missing", null, null, "unresolved", null, bytes(text, "file()"), bytes(text, "file()") + 6),
  ];
  const ts = placeTargets(text, "ui/app/src/views/f.ts", rows);
  const all = [...ts.values()].flat();
  assert.deepEqual(
    all.map((t) => [t.what, t.name, t.line, t.from]),
    [
      ["call", "GetInfo", 2, 59],
      ["def", "GetInfo", 2, 18],
      ["call", "Version", 2, 38],
      ["call", "getFile", 4, 0],
    ],
  );
  const [helper, info, version] = ts.get(2) as Target[];
  assert.deepEqual([info.kind, info.container, info.path], ["method", "Service", "ui/app/src/views/f.ts"]);
  assert.deepEqual([version.from_import, version.path], ["runtime", ""], "a package outside the tree has no path");
  assert.deepEqual([helper.container, helper.path], ["Service", "ui/app/src/views/f.ts"], "same_file asks for its definition");
  assert.equal((ts.get(4) as Target[])[0].path, "ui/app/src/source.ts", "an aliased import asks for the exported name in its file");
  assert.equal(targetAt(ts, 2, 18)?.what, "def");
  assert.equal(targetAt(ts, 2, 60)?.what, "call");
  assert.equal(targetAt(ts, 2, 25), null);
  assert.equal(targetAt(null, 2, 18), null);
});

test("targetAt picks the narrowest name that holds the column", () => {
  const text = "a.bcd";
  const ts = placeTargets(text, "f.ts", [use("ref", "a", null, null, "unresolved", null, 0, 1), use("ref", "bcd", "a", null, "unresolved", null, 0, 5), use("call", "a.bcd", null, null, "unresolved", null, 0, 5)]);
  assert.equal(targetAt(ts, 1, 0)?.name, "a");
  assert.equal(targetAt(ts, 1, 3)?.name, "bcd");
});

// explain_symbol's rows: section, path, line, name, detail.
const rows: (string | null)[][] = [
  ["definition", "src/base/base.go", "82", "Service.GetInfo", "method (context.Context, *basev1.GetInfoRequest) (*basev1.GetInfoResponse, error) (33 lines)"],
  ["doc", "src/base/base.go", "82", "Service.GetInfo", "GetInfo returns the version."],
  ["caller", "src/x/a.go", "10", "Guess", "by name: method in package call of GetInfo at src/base/base.go:82"],
  ["caller", "src/base/base.go", "183", "Service.WatchStatus", "method in package call of Service.GetInfo at src/base/base.go:82"],
  ["more", null, null, "caller", "6 more of 8; raise limit to see them"],
  ["test", "src/base/base_test.go", "20", "TestUnary", "2 use(s)"],
  ["history", "src/base/base.go", "82", "Ada Example", "body in 762223916c72 at 2026-11-25: feat(base): denied_rpcs on GetInfo"],
  ["history", "src/base/base.go", "80", "Ada Example", "body in db1b6b06bbd5 at 2026-11-24: older"],
  ["owner", null, null, "Ada Example", "7 change(s), last 2026-11-25"],
];

test("cardOf reads explain_symbol's sections; callers matched by name only go last", () => {
  const c = cardOf("GetInfo", rows);
  assert.equal(c.found, true);
  assert.deepEqual([c.name, c.kind, c.at], ["Service.GetInfo", "method", { path: "src/base/base.go", line: 82 }]);
  assert.equal(c.signature, "(context.Context, *basev1.GetInfoRequest) (*basev1.GetInfoResponse, error)");
  assert.equal(c.doc, "GetInfo returns the version.");
  assert.deepEqual(
    c.callers.map((x) => [x.name, x.byName]),
    [
      ["Service.WatchStatus", false],
      ["Guess", true],
    ],
  );
  assert.equal(c.moreCallers, 6);
  assert.deepEqual(c.tests.map((x) => x.name), ["TestUnary"]);
  assert.deepEqual(c.last && [c.last.commit, c.last.author, c.last.date, c.last.subject], ["762223916c72", "Ada Example", "2026-11-25", "feat(base): denied_rpcs on GetInfo"]);
  assert.deepEqual(c.owners, [{ name: "Ada Example", changes: 7 }]);
  assert.equal(cardOf("Nope", [["not_found", null, null, "Nope", "no symbol named Nope"]]).found, false);
});

test("cardOf joins a doc comment's wrapped lines and keeps its blank lines", () => {
  const c = cardOf("GetInfo", [rows[0], ["doc", "src/base/base.go", "82", "Service.GetInfo", "GetInfo returns the runtime of the\ngateway.\n\nIt never fails."]]);
  assert.equal(c.doc, "GetInfo returns the runtime of the gateway.\n\nIt never fails.");
});

test("panelAt opens below, or above when below is short, and is never taller than its side", () => {
  // A name near the top of a 900-high window: below, capped at what is left under it.
  assert.deepEqual(panelAt({ left: 500, top: 100, bottom: 120 }, 360, 420, 1440, 900), { left: 500, width: 360, top: 126, maxHeight: 758 });
  // At 472 (where the preview cut the card off): less than `room` below and more above, so above.
  assert.deepEqual(panelAt({ left: 500, top: 452, bottom: 472 }, 360, 420, 1440, 900), { left: 500, width: 360, bottom: 454, maxHeight: 430 });
  // A phone: the width shrinks to the window less its gutters and the left stays inside it.
  assert.deepEqual(panelAt({ left: 300, top: 100, bottom: 120 }, 360, 420, 390, 900), { left: 16, width: 358, top: 126, maxHeight: 758 });
});

const t = (o: Partial<Target>): Target => ({ what: "call", name: "Version", line: 1, from: 0, to: 7, kind: "", container: "", path: "", from_import: "", resolution: "", ...o });

test("askFor sends a package outside the repository to its own docs, and a name in it to explain_symbol", () => {
  const mod = "github.com/acme/thing";
  assert.deepEqual(askFor(t({ resolution: "import", from_import: "runtime" }), "src/a.go", mod), { external: "runtime" });
  assert.deepEqual(askFor(t({ resolution: "import", from_import: "runtime" }), "src/a.go", ""), { external: "runtime" }, "no go.mod: every import is outside");
  assert.deepEqual(askFor(t({ resolution: "import", from_import: `${mod}/src/base` }), "src/a.go", mod), { args: { name: "Version", limit: "5", path: "src/base" } });
  assert.deepEqual(askFor(t({ resolution: "import", from_import: mod }), "main.go", mod), { args: { name: "Version", limit: "5" } }, "the module's root package");
  assert.deepEqual(askFor(t({ resolution: "import", from_import: `${mod}x/y` }), "src/a.go", mod), { external: `${mod}x/y` }, "a module that only starts the same is another");
  assert.deepEqual(askFor(t({ resolution: "import", from_import: "react#useState" }), "ui/a.tsx", ""), { external: "react" });
  assert.deepEqual(askFor(t({ container: "Service", path: "src/base/base.go" }), "src/base/base.go", ""), { args: { name: "Version", limit: "5", container: "Service", path: "src/base/base.go" } });
  assert.deepEqual(askFor(t({}), "x.py", ""), { args: { name: "Version", limit: "5" } });
});

// A gateway: go.mod for GetFile and its raw text, explain_symbol's rows for Call (answered when `release` runs).
let asked: string[] = [];
let held: (() => void)[] = [];
let hold = false;
let gomod = 200; // the status GetFile answers for go.mod
const json = (body: unknown) => new Response(JSON.stringify(body), { status: 200, headers: { "content-type": "application/json" } });
const batch = (rs: (string | null)[][]) => ({
  rows: String(rs.length),
  columns: ["section", "path", "line", "name", "detail"].map((name, i) => ({
    name,
    type: "COLUMN_TYPE_VARCHAR",
    ints: [],
    floats: [],
    bools: [],
    blobs: [],
    strings: rs.map((r) => r[i] ?? ""),
    nulls: rs.map((r) => r[i] === null),
  })),
});
beforeEach(() => {
  asked = [];
  held = [];
  hold = false;
  gomod = 200;
  clearSourceCache();
  clearNameCards();
  globalThis.fetch = (async (input: string | URL | Request, init?: RequestInit) => {
    const url = String(input);
    asked.push(url);
    if (url.includes("/source/file?") && gomod !== 200) return new Response(JSON.stringify({ message: "no" }), { status: gomod, headers: { "content-type": "application/json" } });
    if (url.includes("/source/file?")) return json({ raw_url: "/raw/gomod" });
    if (url.includes("/raw/gomod")) return new Response("// x\nmodule github.com/acme/thing\n\ngo 1.25\n", { status: 200 });
    if (url.includes("/source/query")) return json({ columns: [], rows: [[...def(1, "function", "Go", null, 5)]], truncated: false });
    const answer = () => json({ rows: batch(rows) });
    if (!hold) return answer();
    const signal = init?.signal;
    return new Promise<Response>((ok, no) => {
      held.push(() => ok(answer()));
      signal?.addEventListener("abort", () => no(new DOMException("aborted", "AbortError")));
    });
  }) as typeof fetch;
});

test("goModule reads go.mod's module line once per commit", async () => {
  assert.equal(await goModule("ahto", "c".repeat(40)), "github.com/acme/thing");
  await goModule("ahto", "c".repeat(40));
  assert.equal(asked.filter((u) => u.includes("/source/file?")).length, 1);
});

test("go.mod gives the module path, quoted or not", () => {
  assert.equal(moduleOf("// x\nmodule github.com/examplecorp/ledgerd\n\ngo 1.23\n"), "github.com/examplecorp/ledgerd");
  assert.equal(moduleOf('module "example.com/m"\n'), "example.com/m");
  assert.equal(moduleOf("go 1.23\n"), "");
});

test("goModule answers \"\" for a repository with no go.mod, and throws a failed read without keeping it", async () => {
  gomod = 404;
  assert.equal(await goModule("ahto", "d".repeat(40)), "");
  gomod = 429;
  await assert.rejects(goModule("ahto", "e".repeat(40)));
  clearSourceCache();
  gomod = 200;
  assert.equal(await goModule("ahto", "e".repeat(40)), "github.com/acme/thing");
});

test("loadTargets asks once per blob and path", async () => {
  const text = "func Go() {}";
  const a = await loadTargets(BLOB, "f.go", text);
  await loadTargets(BLOB, "f.go", text);
  assert.equal(targetAt(a, 1, 5)?.name, "Go");
  assert.equal(asked.filter((u) => u.includes("/source/query")).length, 1);
});

test("loadCard keeps a card per commit and name, asks nothing for an outside package, and forgets an aborted call", async () => {
  const go = t({ what: "def", name: "GetInfo", container: "Service", path: "src/base/base.go" });
  const c = await loadCard("ahto", "c".repeat(40), "src/base/base.go", go);
  assert.equal(c.name, "Service.GetInfo");
  assert.equal(c.byNameOnly, false);
  await loadCard("ahto", "c".repeat(40), "src/base/base.go", go);
  assert.equal(asked.filter((u) => u.includes("/explain_symbol/call")).length, 1, "the second hover comes from the cache");

  const ext = await loadCard("ahto", "c".repeat(40), "src/base/base.go", t({ resolution: "import", from_import: "runtime" }));
  assert.deepEqual([ext.external, ext.found], ["runtime", false]);
  assert.equal(asked.filter((u) => u.includes("/explain_symbol/call")).length, 1, "nothing is asked for runtime.Version");

  // Hover away mid-call, then straight back: the second hover gets a call of its own, not the aborted one.
  hold = true;
  const name = t({ name: "Other" });
  const ctl = new AbortController();
  const first = loadCard("ahto", "c".repeat(40), "x.py", name, ctl.signal);
  await new Promise((r) => setTimeout(r, 0));
  ctl.abort();
  const again = loadCard("ahto", "c".repeat(40), "x.py", name);
  await assert.rejects(first);
  await new Promise((r) => setTimeout(r, 0));
  held.at(-1)?.();
  assert.equal((await again).name, "Service.GetInfo");
  assert.equal(asked.filter((u) => u.includes("/explain_symbol/call")).length, 3);
});

test("loadCard throws a function's error and keeps nothing, so the next hover asks again", async () => {
  const real = globalThis.fetch;
  let n = 0;
  globalThis.fetch = (async (input: string | URL | Request, init?: RequestInit) => {
    if (String(input).includes("/explain_symbol/call") && !n++) return json({ error: { code: "deadline_exceeded", message: "took too long" } });
    return real(input, init);
  }) as typeof fetch;
  const name = t({ name: "Slow" });
  await assert.rejects(loadCard("ahto", "c".repeat(40), "x.py", name), /took too long/);
  assert.equal((await loadCard("ahto", "c".repeat(40), "x.py", name)).name, "Service.GetInfo");
});
