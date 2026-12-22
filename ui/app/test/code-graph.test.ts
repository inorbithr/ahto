// The Canvas lens's code graph in src/code-graph.ts. Written for ahto on 2026-11-24.
import assert from "node:assert/strict";
import { test } from "node:test";
import {
  addItems,
  callEdgesFrom,
  callItems,
  copyTexts,
  firstLine,
  placeHelper,
  clearOfSheet,
  rankCalls,
  calleesFrom,
  calleesSql,
  callersSql,
  edgesSql,
  extensionsSql,
  familyOf,
  isCode,
  noParseText,
  parsedFrom,
  parsedSql,
  fileId,
  importEdgesFrom,
  importersSql,
  layoutBoard,
  lit,
  moduleOf,
  namedEdgesSql,
  namedFamilies,
  parentId,
  patchItem,
  pickSymbols,
  folderItems,
  worthFiles,
  pkgId,
  readBoard,
  refOf,
  removeItems,
  rollUp,
  sliceLines,
  splitSignature,
  stepOf,
  symId,
  symbolsFrom,
  toneOf,
  visibleOf,
  type Board,
  type GraphEdge,
} from "../src/code-graph.ts";

test("ids go up from a symbol to its file and its folder", () => {
  const s = symId("pkg/types/address.go", "Address.Hex");
  assert.deepEqual(refOf(s), { kind: "symbol", path: "pkg/types/address.go", qual: "Address.Hex" });
  assert.equal(parentId(s), fileId("pkg/types/address.go"));
  assert.equal(parentId(fileId("pkg/types/address.go")), pkgId("pkg/types"));
  assert.equal(parentId(fileId("main.go")), pkgId(""));
  assert.equal(parentId(pkgId("pkg/types")), null);
  assert.deepEqual(refOf("n:1"), { kind: "note", id: "n:1" });
});

test("go.mod gives the module path, quoted or not", () => {
  assert.equal(moduleOf("// x\nmodule github.com/examplecorp/ledgerd\n\ngo 1.23\n"), "github.com/examplecorp/ledgerd");
  assert.equal(moduleOf('module "example.com/m"\n'), "example.com/m");
  assert.equal(moduleOf("go 1.23\n"), "");
});

test("SQL quotes every value it is given", () => {
  assert.equal(lit("it's"), "'it''s'");
  const sql = edgesSql("c0", "example.com/m", ["a'b"]);
  assert.match(sql, /IN \('a''b'\)/);
  assert.doesNotMatch(sql, /'a'b'/);
  // An import of the module itself is the root folder; one of a sub-folder is that folder.
  assert.match(sql, /WHEN k\.import_path = 'example\.com\/m' THEN ''/);
  assert.match(sql, /starts_with\(k\.import_path, 'example\.com\/m\/'\) THEN substr\(k\.import_path, 15\)/);
  // Without a module, imports name nothing.
  // (Relative imports in other languages still use starts_with(k.import_path, '.').)
  const bare = edgesSql("c0", "", ["a"]);
  assert.doesNotMatch(bare, /starts_with\(k\.import_path, '[^.]/);
  assert.match(bare, /JOIN d ON d\.dir = NULL AND d\.name = k\.callee WHERE k\.resolution = 'import'/);
  assert.match(namedEdgesSql("c0", ["r's"], ["a'b"]), /fam IN \('r''s'\).* IN \('a''b'\)/);
  assert.match(extensionsSql("c0", ["a'b"]), /IN \('a''b'\)/);
  assert.match(importersSql("c0", "example.com/m", "pkg/x"), /i\.path = 'example\.com\/m\/pkg\/x'/);
});

test("callers of a method use only the lake's own resolution", () => {
  const fn = callersSql("c0", "m", "p/a.go", "New");
  assert.match(fn, /resolution = 'none'/);
  assert.match(fn, /resolution = 'import' AND k\.import_path = 'm\/p'/);
  const method = callersSql("c0", "m", "p/a.go", "T.Get");
  assert.match(method, /name = 'Get' AND coalesce\(container, ''\) = 'T'/);
  assert.doesNotMatch(method, /resolution = 'none'/);
});

test("rows become symbols and edges", () => {
  const syms = symbolsFrom([["p/a.go", "method", "Hex", "Address", 10, 12, true, "() string", "Hex returns it."]]);
  assert.deepEqual(syms[0], { path: "p/a.go", kind: "method", name: "Hex", container: "Address", qual: "Address.Hex", line: 10, end: 12, exported: true, signature: "() string", doc: "Hex returns it." });
  const calls = callEdgesFrom([
    ["p/a.go", "Address", "UnmarshalJSON", "p/a.go", null, "AddressFromHex", 2n.toString()],
    ["p/a.go", null, null, "p/b.go", null, "New", 1],
  ]);
  assert.deepEqual(calls, [
    { from: symId("p/a.go", "Address.UnmarshalJSON"), to: symId("p/a.go", "AddressFromHex"), kind: "calls", n: 2 },
    { from: fileId("p/a.go"), to: symId("p/b.go", "New"), kind: "calls", n: 1 },
  ]);
  assert.deepEqual(importEdgesFrom([["p/a.go", "q"]]), [{ from: fileId("p/a.go"), to: pkgId("q"), kind: "imports", n: 1 }]);
  const out = calleesFrom([
    ["AddressFromHex", null, null, "same_file", "p/a.go", null, "AddressFromHex", "function", 1, 175],
    ["Trim", "strings", "strings", "import", null, null, null, null, 1, 174],
  ]);
  assert.deepEqual(out[0].to, { path: "p/a.go", qual: "AddressFromHex", kind: "function" });
  assert.equal(out[1].to, null);
  assert.equal(out[1].qualifier, "strings");
});

test("edges roll up to the nearest node on the board and count together", () => {
  const e: GraphEdge[] = [
    { from: symId("p/a.go", "A"), to: symId("p/b.go", "B"), kind: "calls", n: 2 },
    { from: symId("p/a.go", "C"), to: symId("p/b.go", "B"), kind: "calls", n: 1 },
    { from: symId("p/a.go", "A"), to: symId("p/a.go", "C"), kind: "calls", n: 5 },
    { from: symId("q/c.go", "D"), to: symId("p/a.go", "A"), kind: "calls", n: 1 },
  ];
  // Only the two files and folder q are on the board: A→B and C→B become one edge a.go→b.go ×3; A→C is
  // inside a.go and goes; D's call comes from folder q.
  const drawn = new Set([fileId("p/a.go"), fileId("p/b.go"), pkgId("q")]);
  assert.deepEqual(rollUp(e, drawn), [
    { from: fileId("p/a.go"), to: fileId("p/b.go"), kind: "calls", n: 3 },
    { from: pkgId("q"), to: fileId("p/a.go"), kind: "calls", n: 1 },
  ]);
  // With a.go's symbol A drawn inside it, the edge from A to its own file is dropped, not drawn.
  const inside = new Set([fileId("p/a.go"), symId("p/a.go", "A")]);
  assert.deepEqual(rollUp([{ from: symId("p/a.go", "A"), to: symId("p/a.go", "C"), kind: "calls", n: 1 }], inside), []);
  // Ends that are not on the board at all are left out.
  assert.deepEqual(rollUp(e, new Set([fileId("p/b.go")])), []);
});

test("the board adds, removes, folds and carries the first board over", () => {
  let b: Board = readBoard("r", null, JSON.stringify([
    { id: "1", kind: "note", text: "hello" },
    { id: "2", kind: "file", text: "p/a.go" },
    { id: "3", kind: "folder", text: "p" },
  ]));
  assert.deepEqual(b.items.map((i) => i.id), ["n:1", fileId("p/a.go"), pkgId("p")]);
  b = addItems(b, [{ id: symId("p/a.go", "A") }, { id: fileId("p/a.go") }, { id: symId("p/a.go", "A") }]);
  assert.equal(b.items.length, 4);
  const v = visibleOf(b);
  assert.equal(v.frameOf.get(symId("p/a.go", "A")), fileId("p/a.go"));
  assert.equal(v.frameOf.get(fileId("p/a.go")), pkgId("p"));
  assert.ok(v.frames.has(pkgId("p")));
  const folded = visibleOf({ ...b, items: b.items.map((i) => (i.id === pkgId("p") ? { ...i, folded: true } : i)) });
  assert.deepEqual(folded.items.map((i) => i.id), ["n:1", pkgId("p")]);
  assert.deepEqual(removeItems(b, [pkgId("p")]).items.map((i) => i.id), ["n:1"]);
  // A stored board is read back as it was; something unreadable is a new board.
  const again = readBoard("r", JSON.stringify(b), null);
  assert.deepEqual(again.items, b.items);
  assert.equal(again.canvas_id, b.canvas_id);
  assert.deepEqual(readBoard("r", "{not json", null).items, []);
});

test("layout puts children inside their frame and keeps pinned nodes", () => {
  const items = [{ id: pkgId("p") }, { id: fileId("p/a.go") }, { id: fileId("p/b.go"), pinned: true, x: 300, y: 200 }, { id: pkgId("q") }];
  const frameOf = new Map([[fileId("p/a.go"), pkgId("p")], [fileId("p/b.go"), pkgId("p")]]);
  const edges: GraphEdge[] = [{ from: fileId("p/a.go"), to: pkgId("q"), kind: "imports", n: 1 }];
  const at = layoutBoard(items, frameOf, edges, () => ({ w: 100, h: 40 }), "LR");
  const a = at.get(fileId("p/a.go"))!;
  const b = at.get(fileId("p/b.go"))!;
  const p = at.get(pkgId("p"))!;
  const q = at.get(pkgId("q"))!;
  assert.equal(a.parent, pkgId("p"));
  assert.ok(a.x >= 16 && a.y >= 34, "inside the frame, under its header");
  assert.deepEqual([b.x, b.y], [300, 200]);
  assert.ok(p.w >= b.x + b.w && p.h >= b.y + b.h, "the frame holds its pinned child");
  assert.ok(q.x >= p.x + p.w, "left to right: the imported folder comes after the frame that imports it");
});

test("files with no link between them are packed in rows, not one tall column", () => {
  const files = Array.from({ length: 19 }, (_, i) => ({ id: fileId(`p/f${i}.go`) }));
  const items = [{ id: pkgId("p") }, ...files];
  const frameOf = new Map(files.map((f) => [f.id, pkgId("p")]));
  // f0 → f1 is the one link: those two go through dagre, the other 17 are packed under them.
  const edges: GraphEdge[] = [{ from: fileId("p/f0.go"), to: fileId("p/f1.go"), kind: "calls", n: 1 }];
  const at = layoutBoard(items, frameOf, edges, () => ({ w: 180, h: 44 }), "LR");
  const p = at.get(pkgId("p"))!;
  assert.ok(p.w >= p.h, `the frame is wider than tall: ${p.w}×${p.h}`);
  const f0 = at.get(fileId("p/f0.go"))!;
  const f1 = at.get(fileId("p/f1.go"))!;
  assert.ok(f1.x > f0.x, "the linked pair still reads left to right");
  for (const f of files.slice(2)) assert.ok(at.get(f.id)!.y > f0.y + f0.h, "the loose files sit under the linked ones");
  // No two cards overlap.
  const boxes = files.map((f) => at.get(f.id)!);
  for (const a of boxes)
    for (const b of boxes)
      if (a !== b) assert.ok(a.x + a.w <= b.x || b.x + b.w <= a.x || a.y + a.h <= b.y || b.y + b.h <= a.y, `${a.id} and ${b.id} overlap`);
});

test("a file opens to its exported symbols first, in file order", () => {
  const s = (name: string, kind: string, exported: boolean) => ({ path: "a.go", kind, name, container: "", qual: name, line: 0, end: 0, exported, signature: "", doc: "" });
  const syms = [s("x", "function", false), s("Y", "function", true), s("C", "constant", true), s("Z", "type", true)];
  assert.deepEqual(pickSymbols(syms, 2).map((x) => x.name), ["Y", "Z"]);
  assert.deepEqual(pickSymbols(syms).map((x) => x.name), ["x", "Y", "Z"]);
  // C's `typedef struct internal_hooks {…} internal_hooks;` defines the name twice: one node, the first.
  const twice = [s("internal_hooks", "struct", false), s("internal_hooks", "type", false), s("f", "function", true)];
  assert.deepEqual(pickSymbols(twice).map((x) => `${x.kind}:${x.name}`), ["struct:internal_hooks", "function:f"]);
});

test("a history entry gives back the board only when it is this repository's canvas", () => {
  const board = addItems(readBoard("r", null, null), [{ id: fileId("p/a.go") }, { id: pkgId("p"), folded: true }]);
  const canvas = { repo: "r", path: "p", board, sel: fileId("p/a.go"), n: 3, back: true, label: "Dig into a.go", view: { x: 10, y: -4, zoom: 0.8 } };
  // A history entry goes through structured clone: what comes back is plain data.
  const st = stepOf(structuredClone({ other: 1, canvas }), "r")!;
  assert.deepEqual(st.board.items, board.items);
  assert.equal(st.sel, fileId("p/a.go"));
  assert.deepEqual([st.n, st.back, st.label], [3, true, "Dig into a.go"]);
  assert.deepEqual(st.view, { x: 10, y: -4, zoom: 0.8 });
  // Another repository, a link's null state, a string, a broken board: none of them is a step.
  assert.equal(stepOf({ canvas }, "other"), null);
  for (const bad of [null, undefined, "x", 3, {}, { canvas: null }, { canvas: { ...canvas, n: NaN } }, { canvas: { ...canvas, board: { items: [] } } }, { canvas: { ...canvas, path: 4 } }])
    assert.equal(stepOf(bad, "r"), null, JSON.stringify(bad));
  // A view that is not a number is dropped, the step is kept; a selection that is not a string is none.
  const loose = stepOf({ canvas: { ...canvas, sel: 7, view: { x: "1", y: 0, zoom: 1 } } }, "r")!;
  assert.equal(loose.view, undefined);
  assert.equal(loose.sel, null);
  assert.equal(stepOf({ canvas: { ...canvas, view: { x: 0, y: 0, zoom: 0 } } }, "r")!.view, undefined);
});

test("source lines are cut to the symbol and to a limit", () => {
  const text = Array.from({ length: 10 }, (_, i) => `l${i + 1}`).join("\r\n") + "\n";
  assert.deepEqual(sliceLines(text, 3, 5, 80), { text: "l3\nl4\nl5", from: 3, to: 5, cut: false });
  assert.deepEqual(sliceLines(text, 2, 9, 3), { text: "l2\nl3\nl4", from: 2, to: 4, cut: true });
  // Past the end, before the start, or the wrong way round: clamped to the text.
  assert.deepEqual(sliceLines(text, 9, 40, 80), { text: "l9\nl10", from: 9, to: 10, cut: false });
  assert.deepEqual(sliceLines(text, 0, 1, 80), { text: "l1", from: 1, to: 1, cut: false });
  assert.deepEqual(sliceLines(text, 6, 2, 80), { text: "l6", from: 6, to: 6, cut: false });
  assert.deepEqual(sliceLines(text, 40, 50, 80), { text: "l10", from: 10, to: 10, cut: false });
  // A whole file from the top: the first `max` lines, cut when there is more.
  assert.deepEqual(sliceLines(text, 1, Infinity, 4), { text: "l1\nl2\nl3\nl4", from: 1, to: 4, cut: true });
});

test("a patch that changes nothing gives back the same board, so it is no step", () => {
  const b: Board = patchItem(addItems(readBoard("r", null, null), [{ id: fileId("a.go") }, { id: fileId("b.go") }]), fileId("a.go"), { folded: true });
  assert.equal(b.items[0].folded, true);
  assert.equal(patchItem(b, fileId("b.go"), {}), b);
  assert.equal(patchItem(b, fileId("a.go"), { folded: true }), b);
  assert.equal(patchItem(b, fileId("nope.go"), { folded: false }), b);
  const open = patchItem(b, fileId("a.go"), { folded: false });
  assert.notEqual(open, b);
  assert.equal(open.items[0].folded, false);
  assert.equal(open.items[1], b.items[1]);
});

test("kinds take the Mac's palette families", () => {
  assert.equal(toneOf("package"), "unit");
  assert.equal(toneOf("file", "a_test.go"), "test");
  assert.equal(toneOf("method"), "method");
  assert.equal(toneOf("function", "pkg/a_test.go"), "test");
  assert.equal(toneOf("struct"), "type");
});

test("a function's calls are ranked and dug by side", () => {
  const calls = {
    callers: [
      { path: "a.go", kind: "function", qual: "Few", line: 3, n: 1 },
      { path: "b.go", kind: "method", qual: "T.Many", line: 9, n: 5 },
      { path: "init.go", kind: "", qual: "", line: 1, n: 2 },
    ],
    callees: [
      { callee: "Println", qualifier: "fmt", importPath: "fmt", resolution: "external", to: null, n: 7, line: 4 },
      { callee: "Load", qualifier: "", importPath: "", resolution: "local", to: { path: "c.go", qual: "Load", kind: "function" }, n: 2, line: 5 },
    ],
  };
  const k = rankCalls(calls);
  assert.deepEqual(k.callers.map((c) => c.n), [5, 2, 1]);
  assert.deepEqual(k.resolved.map((c) => c.to.qual), ["Load"]);
  assert.deepEqual(k.outside.map((c) => c.callee), ["Println"]);
  // A call outside any function puts its file on the board.
  assert.deepEqual(callItems(calls, "callers", 2), [
    { id: symId("b.go", "T.Many"), sk: "method" },
    { id: fileId("init.go") },
  ]);
  assert.deepEqual(callItems(calls, "calls", 12), [{ id: symId("c.go", "Load"), sk: "function" }]);
  assert.equal(callItems(calls, "both", 12).length, 4);
  assert.deepEqual(callItems({ callers: [], callees: [] }, "both", 12), []);
});

test("the helper card sits under its node, else above, beside, and stays in the pane", () => {
  const pane = { w: 1000, h: 700 };
  const card = { w: 320, h: 200 };
  const pad = { top: 60, bottom: 56, side: 8 };
  // Room below: centred under the node.
  assert.deepEqual(placeHelper({ x: 400, y: 100, w: 200, h: 60 }, pane, card, pad), { x: 340, y: 170 });
  // At the bottom: above it.
  assert.deepEqual(placeHelper({ x: 400, y: 500, w: 200, h: 60 }, pane, card, pad), { x: 340, y: 290 });
  // Near the left edge: kept inside the side padding.
  assert.equal(placeHelper({ x: 0, y: 100, w: 100, h: 60 }, pane, card, pad)?.x, 8);
  // A tall node with no room above or below: to its right.
  assert.deepEqual(placeHelper({ x: 100, y: 80, w: 200, h: 520 }, pane, card, pad), { x: 310, y: 80 });
  // Off screen: no card.
  assert.equal(placeHelper({ x: -400, y: 100, w: 200, h: 60 }, pane, card, pad), null);
  // A pane smaller than the card: pinned under the toolbar.
  assert.deepEqual(placeHelper({ x: 10, y: 70, w: 200, h: 60 }, { w: 330, h: 240 }, card, pad), { x: 8, y: 60 });
});

test("a folder opens to its subfolders and the files worth a card", () => {
  // golang/example's root: folders and a licence, no code. The folders must come, or the board shows nothing.
  const root = folderItems(["LICENSE", "README.md", "go.mod"], ["hello", "gotypes"]).map((i) => i.id);
  assert.deepEqual(root, ["p:hello", "p:gotypes", "f:LICENSE", "f:README.md", "f:go.mod"]);
  // A folder with code shows its code files only.
  assert.deepEqual(worthFiles(["a.go", "README.md", "b_test.go"]), ["a.go", "b_test.go"]);
  assert.deepEqual(folderItems(["a.go", "README.md"], ["sub"]).map((i) => i.id), ["p:sub", "f:a.go"]);
  // Capped, folders first.
  assert.equal(folderItems(["a.go", "b.go"], ["x", "y"], 3).length, 3);
  assert.deepEqual(folderItems([], []), []);
});

test("a long signature splits into its parameters, commas inside brackets kept", () => {
  // InlineArray.Parse as the lake keeps it (solgo ast/inline_array.go): a multi-line list ending in a comma.
  const parse = splitSignature(
    "( unit *SourceUnit[Node[ast_pb.SourceUnit]], contractNode Node[NodeType], fnNode Node[NodeType], bodyNode *BodyNode,\n vDeclar *VariableDeclaration, expNode Node[NodeType], ctx *parser.InlineArrayContext, ) Node[NodeType]",
  )!;
  assert.deepEqual(
    parse.params.map((p) => p.name),
    ["unit", "contractNode", "fnNode", "bodyNode", "vDeclar", "expNode", "ctx"],
  );
  assert.equal(parse.params[0].type, "*SourceUnit[Node[ast_pb.SourceUnit]]");
  assert.equal(parse.params[6].type, "*parser.InlineArrayContext");
  assert.equal(parse.results, "Node[NodeType]");
  assert.deepEqual(splitSignature("(key string, value string, sync bool) (m *Message, err error)")!.results, "(m *Message, err error)");
  assert.deepEqual(splitSignature("()"), { params: [], results: "" });
  assert.deepEqual(splitSignature("(m map[string]func(a, b int) error, ch <-chan int, out chan<- T)")!.params, [
    { name: "m", type: "map[string]func(a, b int) error" },
    { name: "ch", type: "<-chan int" },
    { name: "out", type: "chan<- T" },
  ]);
  assert.deepEqual(splitSignature("(int, string)")!.params, [
    { name: "", type: "int" },
    { name: "", type: "string" },
  ]);
  const ts = splitSignature("<T>(items: Map<string, T>, ...rest: T[]): Promise<void>")!;
  assert.deepEqual(ts.params, [
    { name: "items", type: "Map<string, T>" },
    { name: "...rest", type: "T[]" },
  ]);
  assert.equal(ts.results, "Promise<void>");
  assert.equal(splitSignature("(self, x: int = 3) -> str")!.results, "str");
  assert.equal(splitSignature("type Pair struct"), null);
});

test("on a phone the view moves so the node is not behind the helper's sheet", () => {
  // In plain view: nothing moves.
  assert.equal(clearOfSheet({ x: 0, y: 100, w: 200, h: 40 }, 400, 60), 0);
  // Behind the sheet: up until its bottom is just above it.
  assert.equal(clearOfSheet({ x: 0, y: 500, w: 200, h: 40 }, 400, 60), -148);
  // Under the toolbar: down.
  assert.equal(clearOfSheet({ x: 0, y: 20, w: 200, h: 40 }, 400, 60), 40);
  // Taller than the room: its top goes under the toolbar.
  assert.equal(clearOfSheet({ x: 0, y: 300, w: 200, h: 600 }, 400, 60), -240);
});

test("a doc's first line", () => {
  assert.equal(firstLine("\n  Load reads the lake.\nMore here."), "Load reads the lake.");
  assert.equal(firstLine(""), "");
});

test("copying a node gives its name and where it is", () => {
  assert.deepEqual(copyTexts(symId("pkg/a.go", "T.Run"), 42), { name: "T.Run", path: "pkg/a.go:42" });
  assert.deepEqual(copyTexts(symId("pkg/a.go", "Run")), { name: "Run", path: "pkg/a.go" });
  assert.deepEqual(copyTexts(fileId("pkg/a.go")), { name: "a.go", path: "pkg/a.go" });
  assert.deepEqual(copyTexts(pkgId("pkg/sub")), { name: "sub", path: "pkg/sub" });
  assert.deepEqual(copyTexts(pkgId("")), { name: ".", path: "." });
  assert.equal(copyTexts("n:x"), null);
});

test("every language ahto parses has a family, and only code files are code", () => {
  assert.equal(familyOf("lib/cJSON.h"), "c");
  assert.equal(familyOf("x/y.CPP"), "c");
  assert.equal(familyOf("source/core/Ky.ts"), "js");
  assert.equal(familyOf("a/b.jsx"), "js");
  assert.equal(familyOf("src/itsdangerous/signer.py"), "py");
  assert.equal(familyOf("src/lib.rs"), "rs");
  assert.equal(familyOf("main.go"), "go");
  for (const f of ["src/lib.rs", "a.c", "a.h", "b.ts", "c.tsx", "d.py", "e.go", "F.Java", "g.sol"]) assert.ok(isCode(f), f);
  for (const f of ["MAINTAINERS", "README.md", "Makefile", "a/b.json", ".gitignore"]) assert.ok(!isCode(f), f);
});

// The demo's GetInfo on 2026-11-29: it parses C, yet its lake had no parse of torvalds/linux's C files (the
// reparse was queued behind another repository), and the canvas said "Not parsed on this server".
const DEMO_LANGS = [
  { name: "Go", parser: "go/parser", extensions: [".go"] },
  { name: "C", parser: "tree-sitter-c", extensions: [".c", ".h"] },
  { name: "Rust", parser: "tree-sitter-rust", extensions: [".rs"] },
];

test("a code file follows the gateway's own parsed languages, and the copy only without them", () => {
  assert.ok(isCode("kernel/fork.c", DEMO_LANGS));
  assert.ok(isCode("include/linux/SCHED.H", DEMO_LANGS));
  // A gateway that parses only Go (a build without cgo) has no functions to offer in C, so it is not code there.
  assert.ok(!isCode("kernel/fork.c", [DEMO_LANGS[0]]));
  assert.ok(!isCode("a.php", DEMO_LANGS));
  assert.ok(isCode("a.php", []));
});

test("an unparsed file in a language the server parses says the parse has not reached it, not that it cannot", () => {
  const one = noParseText(["kernel/fork.c"], DEMO_LANGS);
  assert.match(one, /^This server parses C but has not parsed this file/);
  assert.doesNotMatch(one, /Not parsed on this server/);
  const board = noParseText(["kernel/fork.c", "include/linux/sched.h", "rust/kernel/lib.rs"], DEMO_LANGS, true);
  assert.match(board, /^This server parses C and Rust but has not parsed these files/);
  assert.match(board, /Functions and calls show once it does/);
  // An older gateway lists no languages: the plain lines stay.
  assert.equal(noParseText(["kernel/fork.c"]), "Not parsed on this server, so no functions yet.");
  assert.equal(noParseText(["kernel/fork.c"], [], true), "No file on the board is parsed on this server yet, so there are no functions or calls to show.");
});

test("edges read against every folder on the board, counted only where one end is new", () => {
  const sql = edgesSql("c0", "", ["lib", "src"], ["src"]);
  // The calls and definitions come from both folders, so a call from new src into old lib is found.
  assert.match(sql, /WHERE f\.dir IN \('lib', 'src'\) AND k\.callee/);
  assert.match(sql, /WHERE f\.dir IN \('lib', 'src'\)\)/);
  // Pairs with neither end in src were counted when lib came, so they are left out.
  assert.match(sql, /WHERE t\.dir IN \('src'\) OR t\.td IN \('src'\) GROUP BY ALL$/);
  // Outside Go, calls resolve by name in the same family; Rust's module::name needs no use.
  const named = namedEdgesSql("c0", ["rs", "ts"], ["lib", "src"], ["src"]);
  assert.match(named, /fam IN \('rs', 'ts'\)/);
  assert.match(named, /g\.dir IN \('lib', 'src'\) AND k\.resolution/);
  assert.match(named, /u\.dir IN \('lib', 'src'\)/);
  assert.match(named, /u\.fam = k\.fam AND u\.name = k\.callee/);
  assert.match(named, /k\.fam = 'rs' AND/);
  assert.match(named, /WHERE t\.dir IN \('src'\) OR t\.td IN \('src'\) GROUP BY ALL$/);
  // With no fresh list, every folder is new.
  assert.match(edgesSql("c0", "", ["a"]), /WHERE t\.dir IN \('a'\) OR t\.td IN \('a'\)/);
});

// How often a query reads one of the lake's tables.
const reads = (sql: string, table: string) => sql.match(new RegExp(`(FROM|JOIN) ${table}\\b`, "g"))?.length ?? 0;

test("an edge query reads each of the lake's two largest tables once", () => {
  // symbols and calls hold every blob the gateway knows, so each further read costs seconds on a large
  // lake, and the gateway stops a query at ten.
  for (const sql of [edgesSql("c0", "example.com/m", ["a", "b"], ["b"]), namedEdgesSql("c0", ["ts"], ["a", "b"], ["b"])]) {
    assert.equal(reads(sql, "symbols"), 1);
    assert.equal(reads(sql, "calls"), 1);
    // A plain WITH is inlined at each use, which is a read again.
    for (const cte of ["f", "k", "sy"]) assert.match(sql, new RegExp(`\\b${cte} AS MATERIALIZED \\(`));
  }
});

test("the callers and callees of one function read each of the two largest tables once", () => {
  for (const [path, qual] of [["p/a.go", "New"], ["p/a.go", "T.Get"], ["src/a.ts", "load"]] as const) {
    for (const sql of [callersSql("c0", "example.com/m", path, qual), calleesSql("c0", "example.com/m", path, qual)]) {
      assert.equal(reads(sql, "symbols"), 1);
      assert.equal(reads(sql, "calls"), 1);
      // The few files come first, so each large table is joined to them and not read whole.
      assert.match(sql, /FROM (w|o|sw) f JOIN (calls|symbols)\b/);
    }
  }
});

test("calls are read by name only for the parsed languages on the board, never for Go", () => {
  assert.deepEqual(namedFamilies(["go", "md", "", "yaml"]), []);
  assert.deepEqual(namedFamilies(["go", "tsx", "ts", "rs"]), [...new Set([familyOf("x.rs"), familyOf("x.ts")])].sort());
  // A server that parses Go alone has no names to look up.
  assert.deepEqual(namedFamilies(["go", "ts"], [{ name: "Go", extensions: [".go"] }]), []);
});

test("a file's parse status: a status, or null when no parser has seen it", () => {
  const sql = parsedSql("c0", ["a.c", "b'.rs"]);
  assert.match(sql, /LEFT JOIN parse_status p ON p\.blob_oid = f\.oid/);
  assert.match(sql, /f\.path IN \('a\.c', 'b''\.rs'\)/);
  const m = parsedFrom([
    ["a.c", "ok"],
    ["b.rs", null],
    ["c.py", "syntax_error"],
  ]);
  assert.equal(m.get("a.c"), "ok");
  assert.equal(m.get("b.rs"), null);
  assert.equal(m.get("c.py"), "syntax_error");
  assert.ok(!m.has("d.ts"));
});
