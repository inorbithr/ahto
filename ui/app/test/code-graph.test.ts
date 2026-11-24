// The Canvas lens's code graph in src/code-graph.ts. Written for ahto on 2026-11-24.
import assert from "node:assert/strict";
import { test } from "node:test";
import {
  addItems,
  callEdgesFrom,
  calleesFrom,
  callersSql,
  edgesSql,
  fileId,
  importEdgesFrom,
  importersSql,
  layoutBoard,
  lit,
  moduleOf,
  parentId,
  pickSymbols,
  pkgId,
  readBoard,
  refOf,
  removeItems,
  rollUp,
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
  assert.equal(moduleOf("// x\nmodule github.com/peerdns/peerd\n\ngo 1.23\n"), "github.com/peerdns/peerd");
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
  assert.doesNotMatch(edgesSql("c0", "", ["a"]), /starts_with/);
  assert.match(importersSql("c0", "example.com/m", "pkg/x"), /i\.path = 'example\.com\/m\/pkg\/x'/);
});

test("callers of a method use only the lake's own resolution", () => {
  const fn = callersSql("c0", "m", "p/a.go", "New");
  assert.match(fn, /resolution = 'none'/);
  assert.match(fn, /resolution = 'import' AND k\.import_path = 'm\/p'/);
  const method = callersSql("c0", "m", "p/a.go", "T.Get");
  assert.match(method, /s\.name = 'Get' AND coalesce\(s\.container, ''\) = 'T'/);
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
});

test("kinds take the Mac's palette families", () => {
  assert.equal(toneOf("package"), "unit");
  assert.equal(toneOf("file", "a_test.go"), "test");
  assert.equal(toneOf("method"), "method");
  assert.equal(toneOf("function", "pkg/a_test.go"), "test");
  assert.equal(toneOf("struct"), "type");
});
