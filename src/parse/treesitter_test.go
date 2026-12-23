//go:build cgo

package parse

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/lake"
)

// tsBroken is source per tree-sitter language that does not parse.
var tsBroken = map[string]string{
	"Rust":       "fn main( { let x = ; }\n",
	"C":          "int main( { return 0 }\n",
	"C++":        "class A { int x\n",
	"JavaScript": "function f( { return 1 }\n",
	"TypeScript": "function f(a: ): { }\n",
	"TSX":        "const a = <div>;\n",
	"Python":     "def f(:\n    pass\n",
	"Java":       "class A { void f( }\n",
	"PHP":        "<?php function f( { }\n",
	"Solidity":   "contract A { function f( { }\n",
	"Cairo":      "fn main( { let x = ; }\n",
	"FunC":       "int f( { return 1 }\n",
	"Circom":     "template A( { signal input a }\n",
	"Tact":       "contract A { fun f( { }\n",
	"Move":       "module 0x1::m { fun f( { } \n",
	"Sway":       "contract;\nfn main( { let x = ; }\n",
	"Swift":      "func f( { let x = }\n",
	"Dart":       "void f( { var x = }\n",
}

// tsSamples are one small file per tree-sitter language. The rows each gives, one line per
// row (see summarize), are in testdata/treesitter/<lang>.txt; AHTO_TS_UPDATE=1 rewrites
// them.
var tsSamples = []struct{ lang, src string }{
	{"Rust", `use std::collections::HashMap;
use crate::db::{self, Pool as P, query::*};
extern crate serde;

/// A point.
#[derive(Debug)]
pub struct Point { pub x: i32, y: i32 }

pub trait Shape {
    fn area(&self) -> f64;
    fn name(&self) -> String { String::new() }
}

impl Shape for Point {
    fn area(&self) -> f64 { helper(self.x) as f64 }
}

const MAX: usize = 10;

// helper doubles.
fn helper(v: i32) -> i32 {
    let m: HashMap<String, Point> = HashMap::new();
    println!("{}", v);
    db::open(v);
    v * 2
}

/// Twice the value.
#[track_caller]
#[inline]
pub fn twice(v: i32) -> i32 { helper(v) }

cfg_rt! {
    mod coop;
    pub use coop::{yield_now, budget::consume as spend};
}

async fn waits() {
    tokio::join!(db::open(1), tokio::task::coop::consume_budget(), x.run(2, 3));
    rt_test! { fn nested() { Box::<u8>::new(1); } }
}
`},
	{"C", `#include <stdio.h>
#include "util/list.h"

#define MAX 10
#define SQR(x) ((x) * (x))

/* A node. */
struct node { int value; struct node *next; };

typedef struct { int x; } point;

static int count = 0;
int area(point *p);

// sum adds.
int sum(struct node *n) {
    int s = 0;
    printf("%d", n->value);
    return s + area(0) + n->ops->len(n);
}
`},
	{"C++", `#include <vector>
namespace geo {
class Shape {
 public:
  virtual double area() const = 0;
  int sides;
};
}

/// Area of a circle.
double geo::Shape::area() const { return std::sqrt(2.0) + helper(); }

template <typename T> T twice(T v) { return v + v; }
int main() { geo::Shape s; s.area(); return twice<int>(1); }
`},
	{"JavaScript", `import React, { useState as useS } from 'react';
import * as path from "node:path";
const fs = require('fs');
export * from './util';

/** Adds. */
export function add(a, b) { return a + b; }

export const double = (x) => add(x, x);

class Counter extends Base {
  #count = 0;
  inc() { this.#count++; fs.readFileSync(path.join('a', 'b')); return new Map(); }
}
`},
	{"TypeScript", `import { Pool } from './db';

export interface Store {
  get(key: string): Promise<Value>;
  size: number;
}

export type Value = string | number;

enum Color { Red, Green }

export abstract class Base implements Store {
  private cache: Map<string, Value> = new Map();
  get(key: string): Promise<Value> { return this.load(key); }
  abstract load(key: string): Promise<Value>;
  size = 0;
}

function open(p: Pool): Base { return create(p); }
`},
	{"TSX", `import { h } from 'preact';
export function App(props: Props) { return <div onClick={() => go(props)}>hi</div>; }
`},
	{"Python", `"""Module doc."""
import os, sys as system
from .db import Pool, query as q
from typing import *

MAX_SIZE = 10
counter = 0

# helper doubles.
def helper(v):
    return v * 2

class Store(Base):
    """A store."""
    limit = 5

    @property
    def size(self):
        return len(self.items) + helper(1)

    def _load(self, key):
        os.path.join(key, "x")
        return self.size
`},
	{"Java", `package demo;

import java.util.List;
import java.util.*;

/** A store. */
public class Store implements Saver {
    public static final int MAX = 10;
    private List<String> items;

    public Store() { this.items = new ArrayList<>(); }

    /** The count. */
    @Override
    public int size() { return items.size() + helper(1); }

    private static int helper(int v) { return Math.abs(v); }
}

interface Saver {
    void save(Store s);
    default int count() { return 0; }
}
`},
	{"PHP", `<?php
namespace App\Models;

use App\Db\Pool;
use App\Util\{Str, Arr as A};
require_once 'vendor/autoload.php';

/** A user. */
class User extends Model implements HasName {
    private string $name;
    const TABLE = 'users';

    public function getName(): string { return Str::upper($this->name); }

    protected function load(Pool $p) { return $p->query(helper(1)); }
}

interface HasName { public function getName(): string; }

function helper($v) { return new User(); }
`},
	{"Solidity", `// SPDX-License-Identifier: MIT
pragma solidity ^0.8.20;

import "./IERC20.sol";
import {Ownable as Own, Context} from "@openzeppelin/contracts/access/Ownable.sol";
import * as Lib from "./Lib.sol";

/// A token.
contract Token is IERC20, Own {
    uint256 public constant MAX = 10;
    mapping(address => uint256) private balances;

    event Transfer(address indexed from, address indexed to, uint256 value);
    error Insufficient(uint256 want);

    struct Point { uint x; uint y; }
    enum Color { Red, Green }

    modifier onlyPositive(uint256 v) { require(v > 0, "zero"); _; }

    constructor() Own(msg.sender) {}

    /// Moves tokens.
    function transfer(address to, uint256 amount) external onlyPositive(amount) returns (bool) {
        if (balances[msg.sender] < amount) revert Insufficient(amount);
        _move(msg.sender, to, amount);
        emit Transfer(msg.sender, to, amount);
        return Lib.check(to);
    }

    function _move(address a, address b, uint256 v) internal { balances[a] -= v; balances[b] += v; }
}

interface IERC20 { function transfer(address to, uint256 amount) external returns (bool); }

library Lib { function check(address a) internal pure returns (bool) { return a != address(0); } }

function helper(uint x) pure returns (Token.Point memory) { return Token.Point(x, x); }
`},
	{"Cairo", `use core::array::ArrayTrait;
use starknet::{ContractAddress, get_caller_address as caller};

const MAX: u32 = 10;

/// A point.
#[derive(Drop, Serde)]
pub struct Point { x: u32, y: u32 }

pub trait Shape<T> {
    fn area(self: @T) -> u32;
}

impl PointShape of Shape<Point> {
    fn area(self: @Point) -> u32 { helper(*self.x) }
}

// helper doubles.
fn helper(v: u32) -> u32 {
    let a: Array<ContractAddress> = ArrayTrait::new();
    v * 2
}

#[starknet::contract]
mod counter {
    #[storage]
    struct Storage { value: u32 }

    #[external(v0)]
    fn increase(ref self: ContractState) { self.value.write(super::helper(1)); caller(); }
}
`},
	{"FunC", `#include "stdlib.fc";
#include "imports/op-codes.fc";

const int MAX = 10;
global int counter;

;; load_data reads the storage.
(int, slice) load_data() inline {
  slice ds = get_data().begin_parse();
  return (ds~load_uint(64), ds);
}

() recv_internal(int balance, cell msg, slice body) impure {
  var (n, s) = load_data();
  helper(n);
}

int helper(int v) method_id {
  return v * 2;
}
`},
	{"Circom", `pragma circom 2.1.6;

include "circomlib/circuits/poseidon.circom";
include "./utils.circom";

// Multiplier multiplies two signals.
template Multiplier(n) {
    signal input a;
    signal input b;
    signal output c;
    component h = Poseidon(2);
    c <== a * b;
    h.inputs[0] <== helper(a);
}

function helper(x) {
    return x * 2;
}

component main {public [a]} = Multiplier(2);
`},
	{"Tact", `import "@stdlib/deploy";
import "./messages";

const MAX: Int = 10;

message Add { amount: Int as uint32; }

struct Point { x: Int; y: Int; }

/// A counter.
contract Counter with Deployable {
    value: Int as uint32 = 0;

    init() { self.value = 0; }

    receive(msg: Add) { self.value = self.value + helper(msg.amount); }

    get fun value(): Int { return self.value; }
}

trait Ownable {
    owner: Address;
    fun requireOwner() { require(sender() == self.owner, "no"); }
}

fun helper(v: Int): Int { return min(v, MAX) * 2; }
`},
	{"Move", `module 0x1::coin {
    use std::signer;
    use aptos_framework::event::{Self, EventHandle as EH};

    const MAX: u64 = 10;

    /// A coin.
    struct Coin has key, store { value: u64 }

    public fun mint(account: &signer, value: u64): Coin {
        assert!(value < MAX, 1);
        let addr = signer::address_of(account);
        helper(value);
        Coin { value }
    }

    fun helper(v: u64): u64 { v * 2 }

    public entry fun transfer(from: &signer, to: address) acquires Coin {
        let c = borrow_global_mut<Coin>(to);
        event::emit(c.value);
    }
}
`},
	{"Sway", `contract;

use std::hash::sha256;
use ::utils::{add, Point as P};

const MAX: u64 = 10;

/// A point.
pub struct Point { x: u64, y: u64 }

abi Counter {
    #[storage(read, write)]
    fn increment(amount: u64) -> u64;
}

storage { count: u64 = 0 }

impl Counter for Contract {
    #[storage(read, write)]
    fn increment(amount: u64) -> u64 {
        let c = storage.count.read() + helper(amount);
        storage.count.write(c);
        c
    }
}

// helper doubles.
fn helper(v: u64) -> u64 { sha256(v); v * 2 }
`},
	{"Swift", `import Foundation
import XCTest

/// A shape.
public protocol Shape {
    var area: Double { get }
    func draw(at point: Int) throws -> Bool
}

open class Canvas<T: Shape>: Base {
    public private(set) var items: [T] = []
    static let shared = Canvas<Circle>()
    var total: Double { items.map { $0.area }.reduce(0, +) }
    init(items: [T]) { self.items = items; super.init() }
    deinit { cleanup() }
    subscript(index: Int) -> T { items[index] }
    public func redraw() {
        for item in items { _ = try? item.draw(at: 1) }
        DispatchQueue.main.async { [weak self] in self?.redraw() }
        helper(1, two: 2)
        Canvas.reset()
    }
    static func reset() {}
}

struct Circle: Shape {
    let radius: Double
    var area: Double { radius * radius }
    func draw(at point: Int) -> Bool { true }
}

public enum Node {
    case leaf(value: Int)
    case branch, empty
    struct Inner {}
}

actor Store {
    private var cache: [String: Data?] = [:]
    func key(for url: URL) async -> String { await fetch(url); return "\\(url.path)" }
}

public extension Canvas {
    var summary: String { "\\(items.count)" }
    func each() { items.forEach { print($0) } }
    private func hidden() { self.each(); stringify(1); #stringify(2) }
}

typealias Handler = (Result<Int, Error>) -> Void

/// Adds one.
func helper(_ a: Int, two: Int) -> Int {
    let c = Circle(radius: 1)
    let n: Node = .leaf(value: 1)
    let list = [Circle]()
    withLock { $0 } onCancel: { stop() }
    return a
}

let limit = 3

final class CanvasTests: XCTestCase {
    func testRedraw() { Canvas(items: [Circle]()).redraw() }
}
`},
	{"Dart", `import 'package:flutter/material.dart';
import 'shape.dart' show Shape, area;
import '../util/log.dart' as log;
export 'src/public.dart';
part 'canvas.g.dart';

/// A canvas.
abstract class Canvas<T extends Shape> extends Base with Painter implements Drawing {
  static const limit = 3;
  static final shared = Canvas<Circle>.empty();
  final List<T> items;
  int _count = 0;
  Canvas(this.items);
  Canvas.empty() : items = [];
  factory Canvas.of(T one) => Canvas([one]);
  double get total => items.map((e) => e.area()).fold(0, add);
  set count(int v) => _count = v;
  Canvas operator +(Canvas other) => Canvas([...items, ...other.items]);
  void draw(int at);
  @override
  Future<void> redraw() async {
    for (final item in items) { await item.draw(1); }
    log.info('drawn');
    this._reset();
    super.redraw();
    Canvas.of(items.first)..draw(1)..redraw();
    const Point.zero();
    new Buffer(2);
  }
  void _reset() {}
}

mixin Painter on Base { void paint() => print(1); }

enum Node { leaf, branch; bool get done => this == leaf; }

extension Doubling on Circle { double twice() => area() * 2; }

extension type Id(int value) { String show() => value.toString(); }

typedef Handler = void Function(Result<int> r);

/// Adds one.
int add(int a, int b) => a + b;

final shape = Circle(1);
const two = 2;

void main() {
  group('canvas', () {
    test('adds', () { expect(add(1, two), 3); });
    testWidgets('draws', (tester) async { await tester.pumpWidget(Canvas.empty()); });
  });
}
`},
}

// summarize prints the tables of r, one line per row, the way tsSamples writes them.
func summarize(r *Result) []string {
	var out []string
	ptr := func(p *string) string {
		if p == nil {
			return "-"
		}
		return *p
	}
	idx := func(p *int32) string {
		if p == nil {
			return "-"
		}
		return fmt.Sprint(*p)
	}
	for _, s := range r.Symbols {
		exp := ""
		if s.Exported {
			exp = " exported"
		}
		doc := ""
		if s.Doc != nil {
			doc = " doc=" + strings.ReplaceAll(*s.Doc, "\n", `\n`)
		}
		// The name's own line, where a doc comment, an attribute or a decorator puts it below
		// start_line.
		at := ""
		if s.NameLine != s.StartLine {
			at = fmt.Sprintf(" lines=%d..%d", s.StartLine, s.NameLine)
		}
		out = append(out, fmt.Sprintf("sym %d %s %s in=%s%s sig=%s%s%s", s.Idx, s.Kind, s.Name, ptr(s.Container), exp, ptr(s.Signature), at, doc))
	}
	for _, i := range r.Imports {
		out = append(out, fmt.Sprintf("imp %s alias=%s name=%s", i.Path, ptr(i.Alias), i.Name))
	}
	for _, c := range r.Calls {
		out = append(out, fmt.Sprintf("call %s qual=%s path=%s %s target=%s caller=%s args=%d", c.Callee, ptr(c.Qualifier), ptr(c.ImportPath), c.Resolution, idx(c.TargetSymbolIdx), idx(c.CallerIdx), c.Args))
	}
	for _, f := range r.Refs {
		out = append(out, fmt.Sprintf("ref %s qual=%s path=%s %s target=%s in=%s", f.Name, ptr(f.Qualifier), ptr(f.ImportPath), f.Resolution, idx(f.TargetSymbolIdx), idx(f.SymbolIdx)))
	}
	for _, c := range r.Comments {
		out = append(out, fmt.Sprintf("comment %s line %d owner=%s", c.Kind, c.StartLine, idx(c.SymbolIdx)))
	}
	return out
}

func TestTreeSitterLanguages(t *testing.T) {
	for _, s := range tsSamples {
		t.Run(s.lang, func(t *testing.T) {
			if !Parses(s.lang) {
				t.Fatalf("%s is not parsed", s.lang)
			}
			r := Parse(s.lang, []byte(s.src), Options{Nodes: true, Tables: true})
			if r.Status != lake.ParseOK {
				t.Fatalf("status %s: %s", r.Status, r.Error)
			}
			if len(r.Nodes) == 0 || r.Nodes[0].Start != 0 || int(r.Nodes[0].End) != len(s.src) {
				t.Fatalf("root node %+v", r.Nodes[:min(1, len(r.Nodes))])
			}
			if r.Errors != 0 || len(r.Symbols) == 0 || len(r.Imports) == 0 || len(r.Calls) == 0 {
				t.Errorf("errors %d, %d symbols, %d imports, %d calls", r.Errors, len(r.Symbols), len(r.Imports), len(r.Calls))
			}
			got := strings.Join(summarize(r), "\n") + "\n"
			golden := filepath.Join("testdata", "treesitter", strings.ReplaceAll(strings.ToLower(s.lang), "+", "p")+".txt")
			if os.Getenv("AHTO_TS_UPDATE") != "" {
				if err := os.MkdirAll(filepath.Dir(golden), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatalf("%v (AHTO_TS_UPDATE=1 writes it)", err)
			}
			if got != string(want) {
				t.Errorf("rows differ from %s\ngot:\n%s\nwant:\n%s", golden, got, want)
			}

			bad := Parse(s.lang, []byte(tsBroken[s.lang]), Options{Nodes: true, Tables: true})
			if bad.Status != lake.ParseSyntaxError || bad.Errors == 0 || bad.Error == "" {
				t.Errorf("broken source: status %s, %d errors, %q", bad.Status, bad.Errors, bad.Error)
			}
		})
	}
	if ParserOf("Rust") == "" || !strings.Contains(ParserOf("Rust"), "tree-sitter-rust") {
		t.Errorf("parser of Rust is %q", ParserOf("Rust"))
	}
	if LanguageOf("a/b.HPP") != "C++" || LanguageOf("x.tsx") != "TSX" || LanguageOf("x.md") != "" {
		t.Error("LanguageOf maps extensions wrong")
	}
}

// TestRustExportsOnlyPlainPub: pub(crate), pub(super) and pub(in path) are visible only
// inside the crate, so exported_api must not list them. tokio's Notify has
// `pub(crate) fn lock_waiter_list` next to its seven pub methods. Nothing inside a module
// that is not plain pub is exported, and the items of an impl of a trait are.
func TestRustExportsOnlyPlainPub(t *testing.T) {
	check := func(lang, src string, want map[string]bool) {
		t.Helper()
		r := Parse(lang, []byte(src), Options{Tables: true})
		if r.Status != lake.ParseOK {
			t.Fatalf("%s status %s: %s", lang, r.Status, r.Error)
		}
		got := map[string]bool{}
		for _, s := range r.Symbols {
			got[s.Name] = s.Exported
		}
		for name, exp := range want {
			if e, ok := got[name]; !ok || e != exp {
				t.Errorf("%s %s: exported %v (found %v), want %v", lang, name, e, ok, exp)
			}
		}
	}
	check("Rust", `pub struct Notify { pub(crate) state: u8, pub waiters: u8 }

impl Notify {
    pub fn notify_one(&self) {}
    pub(crate) fn lock_waiter_list(&self) {}
    pub(super) fn up(&self) {}
    pub(in crate::sync) fn scoped(&self) {}
    pub(self) fn own(&self) {}
    fn private(&self) {}
}

pub(crate) struct Inner;
pub(crate) const LIMIT: u8 = 1;
pub const MAX: u8 = 2;

pub trait Shape { fn area(&self) -> u8; }
pub(crate) trait Hidden {}
pub enum Kind { A }
pub(crate) enum KindIn { B }
pub type Alias = u8;
pub(crate) type AliasIn = u8;
pub static GLOBAL: u8 = 1;
static LOCAL: u8 = 2;

impl Shape for Notify {
    fn area(&self) -> u8 { 0 }
}
impl Default for Notify {
    fn default() -> Self { Notify { state: 0, waiters: 0 } }
}

mod private_mod {
    pub fn in_private() {}
    pub struct InPrivateStruct;
    pub mod nested { pub fn deep() {} }
}
pub mod open_mod {
    pub fn in_open() {}
    fn hidden_in_open() {}
    pub(crate) mod crate_mod { pub fn in_crate_mod() {} }
}
`, map[string]bool{
		"Notify": true, "waiters": true, "notify_one": true, "MAX": true,
		"state": false, "lock_waiter_list": false, "up": false, "scoped": false, "own": false,
		"private": false, "Inner": false, "LIMIT": false,
		"Shape": true, "area": true, "Hidden": false, "Kind": true, "KindIn": false,
		"Alias": true, "AliasIn": false, "GLOBAL": true, "LOCAL": false, "default": true,
		"in_private": false, "InPrivateStruct": false, "deep": false,
		"in_open": true, "hidden_in_open": false, "in_crate_mod": false,
	})
	// A pub use brings an item of a private module into the public surface.
	check("Rust", `mod imp {
    pub struct Foo { pub x: u8 }
    impl Foo { pub fn go(&self) {} }
    pub struct A;
    pub struct B;
    pub struct Unlisted;
    pub(crate) struct Crate;
}
pub use imp::Foo;
pub use self::imp::{A, B as Renamed};
mod globbed {
    pub fn from_glob() {}
    fn private_in_glob() {}
}
pub use globbed::*;
mod internal {
    pub struct OnlyCrate;
    pub struct Plain;
}
pub(crate) use internal::OnlyCrate;
use internal::Plain;
`, map[string]bool{
		"Foo": true, "x": true, "go": true, "A": true, "B": true, "Unlisted": false, "Crate": false,
		"from_glob": true, "private_in_glob": false, "OnlyCrate": false, "Plain": false,
	})
	// A pub use matches the whole path of the module: other::imp::Foo is not this imp.
	check("Rust", `mod imp { pub struct Foo; pub struct Bar; }
pub use crate::other::imp::Foo;
pub use self::imp::Bar;
`, map[string]bool{"Foo": false, "Bar": true})
	// An out-of-line mod x; is recorded for the cross-file join, and a pub use too.
	r := Parse("Rust", []byte("mod hidden;\npub mod api;\npub use hidden::Kept;\nuse hidden::Priv;\nfn f() { }\n"), Options{Tables: true})
	kinds := map[string]string{}
	for _, i := range r.Imports {
		k := ""
		if i.Kind != nil {
			k = *i.Kind
		}
		kinds[i.Path] = k
	}
	for path, want := range map[string]string{"self::hidden": "mod", "self::api": "pub_mod", "hidden::Kept": "pub_use", "hidden::Priv": ""} {
		if got, ok := kinds[path]; !ok || got != want {
			t.Errorf("import %s kind %q (found %v), want %q in %v", path, got, ok, want, kinds)
		}
	}
	// mod x; inside an inline module and #[path] are recorded, with the path the join reads.
	r = Parse("Rust", []byte("mod a { mod b; pub mod c; pub mod d { pub mod e; } }\n#[path = \"sub/x.rs\"]\nmod renamed;\n"), Options{Tables: true})
	kinds = map[string]string{}
	for _, i := range r.Imports {
		if i.Kind != nil {
			kinds[i.Path] = *i.Kind
		}
	}
	// a is private, so everything under it counts as private, even a pub mod.
	for path, want := range map[string]string{"self::a::b": "mod", "self::a::c": "mod", "self::a::d::e": "mod", "sub/x.rs": "mod"} {
		if got, ok := kinds[path]; !ok || got != want {
			t.Errorf("import %s kind %q (found %v), want %q in %v", path, got, ok, want, kinds)
		}
	}
	// An item of an inline module is recorded with its module, for a pub use elsewhere.
	r = Parse("Rust", []byte("pub mod a { pub mod b { pub struct S; impl S { pub fn m(&self) {} } } }\n"), Options{Tables: true})
	items := map[string]string{}
	for _, i := range r.Imports {
		if i.Kind != nil && *i.Kind == "mod_item" {
			items[i.Name] = i.Path
		}
	}
	if items["S"] != "a::b" || len(items) != 1 {
		t.Errorf("mod_item rows = %v, want S in a::b", items)
	}
	// An impl written with a path records that path, so the type is found in its module.
	r = Parse("Rust", []byte("impl Tr for crate::a::S { fn m(&self) {} }\nimpl<T> Tr for b::U<T> { fn n(&self) {} }\nimpl Tr for V { fn o(&self) {} }\n"), Options{Tables: true})
	paths := map[string]string{}
	for _, i := range r.Imports {
		if i.Kind != nil && *i.Kind == "impl_path" {
			paths[i.Name] = i.Path
		}
	}
	if paths["S"] != "crate::a" || paths["U"] != "b" || len(paths) != 2 {
		t.Errorf("impl_path rows = %v, want S in crate::a and U in b", paths)
	}
	// Cairo shares the visitor and the visibility syntax.
	check("Cairo", `mod hidden_mod {
    pub fn in_hidden() {}
}
pub mod open_mod {
    pub fn in_open() {}
    fn private() {}
}
trait Shape { fn area(self: @Point) -> u32; }
impl PointShape of Shape<Point> {
    fn area(self: @Point) -> u32 { 0 }
}
`, map[string]bool{"hidden_mod": false, "in_hidden": false, "open_mod": true, "in_open": true, "private": false, "area": true})
}

// TestTypeScriptExportTypeStar: TypeScript 5.0 `export type * from` is valid, but
// tree-sitter-typescript v0.23.2 (the latest release, 2026-12-04) has no rule for it
// (upstream issue 348), so it must not count as a parse error.
func TestTypeScriptExportTypeStar(t *testing.T) {
	good := "export type * from \"./models.js\";\nexport type * as M from \"./models.js\";\nexport function after(): number { return 1; }\n"
	for _, lang := range []string{"TypeScript", "TSX"} {
		r := Parse(lang, []byte(good), Options{Nodes: true, Tables: true})
		if r.Status != lake.ParseOK || r.Errors != 0 {
			t.Errorf("%s: status %s, %d errors: %s", lang, r.Status, r.Errors, r.Error)
		}
		found := false
		for _, s := range r.Symbols {
			found = found || s.Name == "after"
		}
		if !found {
			t.Errorf("%s: after() not extracted", lang)
		}
		// a real error next to the form is still reported, on its own line
		bad := Parse(lang, []byte(good+"export function ( {\n"), Options{Nodes: true, Tables: true})
		if bad.Status != lake.ParseSyntaxError || !strings.Contains(bad.Error, "line 4") {
			t.Errorf("%s: broken line: status %s, %q", lang, bad.Status, bad.Error)
		}
	}
}

// TestTestTitlesAndRustTestMarks (issue 674): an it() or test() call is a symbol of kind
// test named by its title, and the calls in its callback have it as the caller; a Rust
// #[test] function is marked by a test_fn import row, which other import logic skips.
func TestTestTitlesAndRustTestMarks(t *testing.T) {
	for _, lang := range []string{"TypeScript", "JavaScript"} {
		src := "import { add } from './m';\ndescribe('math', () => {\n  it('adds two', () => { add(1, 2); });\n  test.skip(`not run`, () => { add(3, 4); });\n  it(`has ${x}`, () => { add(5, 6); });\n});\nfunction helper() { add(7, 8); }\n"
		r := Parse(lang, []byte(src), Options{Tables: true})
		if r.Status != lake.ParseOK {
			t.Fatalf("%s status %s: %s", lang, r.Status, r.Error)
		}
		titles := map[int32]string{}
		for _, s := range r.Symbols {
			if s.Kind == "test" {
				titles[s.Idx] = s.Name
			}
		}
		if len(titles) != 2 {
			t.Fatalf("%s test symbols = %v, want 'adds two' and 'not run'", lang, titles)
		}
		byCaller := map[string]bool{}
		for _, c := range r.Calls {
			if c.Callee == "add" && c.CallerIdx != nil {
				if n, ok := titles[*c.CallerIdx]; ok {
					byCaller[n] = true
				}
			}
		}
		if !byCaller["adds two"] || !byCaller["not run"] || len(byCaller) != 2 {
			t.Errorf("%s add() callers by title = %v", lang, byCaller)
		}
	}
	r := Parse("Rust", []byte("pub fn add(a: u8) -> u8 { a }\n#[cfg(test)]\nmod tests {\n    #[test]\n    fn adds() { super::add(1); }\n    #[tokio::test]\n    async fn later() {}\n    #[rstest]\n    fn cased() {}\n    fn helper() {}\n}\n"), Options{Tables: true})
	marks := map[string]bool{}
	for _, i := range r.Imports {
		if i.Kind != nil && *i.Kind == "test_fn" {
			marks[i.Name] = true
		}
	}
	if len(marks) != 3 || !marks["adds"] || !marks["later"] || !marks["cased"] {
		t.Errorf("test_fn rows = %v, want adds, later and cased", marks)
	}
}

// TestRustMacroTests (issue 919): a #[test] function written inside a macro_rules body is
// marked by a test_macro import row, its calls are call rows, and a macro without a test
// attribute is left alone.
func TestRustMacroTests(t *testing.T) {
	src := "pub fn add(a: i32) -> i32 { a }\nmacro_rules! add_tests {\n    ($name:ident, $x:expr) => {\n        #[test]\n        fn $name() { assert_eq!(add($x), $x); }\n    };\n}\nmacro_rules! plain {\n    ($x:expr) => { fn helper() { add($x); } };\n}\n"
	r := Parse("Rust", []byte(src), Options{Tables: true})
	if r.Status != lake.ParseOK {
		t.Fatalf("status %s: %s", r.Status, r.Error)
	}
	var marks []string
	for _, i := range r.Imports {
		if i.Kind != nil && *i.Kind == "test_macro" {
			marks = append(marks, i.Name)
		}
	}
	if len(marks) != 1 || marks[0] != "$name" {
		t.Errorf("test_macro rows = %v, want [$name]", marks)
	}
	calls := 0
	for _, c := range r.Calls {
		if c.Callee == "add" {
			calls++
		}
	}
	if calls != 1 {
		t.Errorf("add calls = %d, want 1 (the test macro's; the plain macro is left alone)", calls)
	}
}

// TestRustTestMacroCalls (issue 924): each invocation of a macro that writes tests is a
// test_macro_call row with the test name the invocation gives (the argument at the place of
// the $name metavariable), the line of the invocation, and the macro's name in path; the
// macro's definition is a test_macro_def row over its bytes. A name that is not an identifier,
// an arm of another shape and a macro written without a test are not named.
func TestRustTestMacroCalls(t *testing.T) {
	src := "pub fn add(a: i32) -> i32 { a }\n" + // 1
		"macro_rules! add_tests {\n" + // 2
		"    ($name:ident, $x:expr) => {\n" + // 3
		"        #[test]\n" + // 4
		"        fn $name() { assert_eq!(add($x), $x); }\n" + // 5
		"    };\n" + // 6
		"}\n" + // 7
		"add_tests!(adds_one, 1);\n" + // 8
		"add_tests!(adds_two, add(2));\n" + // 9
		"add_tests!(a b, 3);\n" + // 10
		"add_tests!(lonely);\n" + // 11
		"macro_rules! plain { ($x:expr) => { fn helper() { add($x); } }; }\n" + // 12
		"plain!(4);\n"
	r := Parse("Rust", []byte(src), Options{Tables: true})
	if r.Status != lake.ParseOK {
		t.Fatalf("status %s: %s", r.Status, r.Error)
	}
	type row struct {
		name string
		line int32
	}
	var calls []row
	var def *lake.ImportRow
	for i, im := range r.Imports {
		switch {
		case im.Kind != nil && *im.Kind == "test_macro_call":
			if im.Path != "add_tests" {
				t.Errorf("call row path = %q, want add_tests", im.Path)
			}
			calls = append(calls, row{im.Name, im.StartLine})
		case im.Kind != nil && *im.Kind == "test_macro_def":
			def = &r.Imports[i]
		}
	}
	want := []row{{"adds_one", 8}, {"adds_two", 9}, {"", 10}, {"", 11}}
	if len(calls) != len(want) {
		t.Fatalf("test_macro_call rows = %v, want %v", calls, want)
	}
	for i := range want {
		if calls[i] != want[i] {
			t.Errorf("row %d = %v, want %v", i, calls[i], want[i])
		}
	}
	if def == nil || def.Name != "add_tests" || def.StartLine != 2 {
		t.Fatalf("test_macro_def = %+v, want add_tests at line 2", def)
	}
	// The call of add inside the macro body lies in the definition's bytes; the one in the
	// invocation on line 9 lies in that invocation's bytes.
	var inBody, inCall int
	for _, c := range r.Calls {
		if c.Callee != "add" {
			continue
		}
		if c.StartByte >= def.StartByte && c.StartByte <= def.EndByte {
			inBody++
		}
		if c.StartLine == 9 {
			inCall++
		}
	}
	if inBody != 1 || inCall != 1 {
		t.Errorf("add calls in the body = %d, in the invocation on line 9 = %d, want 1 and 1", inBody, inCall)
	}
}

// TestRustTestMacroRepetitionAndPaste (issue 927): the names a macro writes in a $(...),*
// repetition, by paste ([<test_ $name _ok>]) or from a lead fragment before a repetition
// are read from the invocation, one row per chunk; a call in the repetition body is a call
// row; an invocation of another shape stays unnamed.
func TestRustTestMacroRepetitionAndPaste(t *testing.T) {
	src := "pub fn add(a: i32) -> i32 { a }\n" + // 1
		"macro_rules! rep {\n" + // 2
		"    ($($name:ident: $x:expr),*) => {\n" + // 3
		"        $( #[test] fn $name() { assert_eq!(add($x), $x); } )*\n" + // 4
		"    };\n" + // 5
		"}\n" + // 6
		"macro_rules! pst {\n" + // 7
		"    ($name:ident) => { paste::paste! { #[test] fn [<test_ $name _ok>]() { add(1); } } };\n" + // 8
		"}\n" + // 9
		"macro_rules! lead {\n" + // 10
		"    ($pre:ident, $($name:ident),* $(,)?) => {\n" + // 11
		"        $( #[test] fn [<$pre _ $name>]() { add(2); } )*\n" + // 12
		"    };\n" + // 13
		"}\n" + // 14
		"rep!(a: 1, b: 2);\n" + // 15
		"rep!(2: 1);\n" + // 16
		"pst!(c);\n" + // 17
		"lead!(p, x, y,);\n" // 18
	r := Parse("Rust", []byte(src), Options{Tables: true})
	if r.Status != lake.ParseOK {
		t.Fatalf("status %s: %s", r.Status, r.Error)
	}
	got := map[string]bool{}
	for _, im := range r.Imports {
		if im.Kind != nil && *im.Kind == "test_macro_call" {
			got[fmt.Sprintf("%s:%s@%d", im.Path, im.Name, im.StartLine)] = true
		}
	}
	for _, w := range []string{"rep:a@15", "rep:b@15", "rep:@16", "pst:test_c_ok@17", "lead:p_x@18", "lead:p_y@18"} {
		if !got[w] {
			t.Errorf("missing call row %s; got %v", w, got)
		}
	}
	// The lead macro: paste of a lead and a repetition name; its template is not a plain
	// name, so only the fns that read are asserted above. It must not panic and gives rows.
	var tests, adds int
	for _, im := range r.Imports {
		if im.Kind != nil && *im.Kind == "test_macro" {
			tests++
		}
	}
	for _, c := range r.Calls {
		if c.Callee == "add" {
			adds++
		}
	}
	if tests != 3 || adds < 3 {
		t.Errorf("test_macro rows = %d (want 3), add calls = %d (want the repetition body's and the others')", tests, adds)
	}
}

// TestRustTestMacroRepetitionStrayChunks (issue 927): a separator inside a closure's
// parameters or a generic list cuts a chunk the matcher does not describe; it names no test.
func TestRustTestMacroRepetitionStrayChunks(t *testing.T) {
	src := "macro_rules! cl {\n" + // 1
		"    ($($name:ident => $f:expr),*) => {\n" + // 2
		"        $( #[test] fn $name() { let _ = $f; } )*\n" + // 3
		"    };\n" + // 4
		"}\n" + // 5
		"macro_rules! gen {\n" + // 6
		"    ($($name:ident: $v:expr),*) => {\n" + // 7
		"        $( #[test] fn $name() { let _ = $v; } )*\n" + // 8
		"    };\n" + // 9
		"}\n" + // 10
		"cl!(first => |a, b| a + b, second => |a, b| a * b);\n" + // 11
		"gen!(x: Foo::<1, 2>::new(), y: 3);\n" + // 12
		"gen!(u: 1, v: -1);\n" + // 13
		"gen!(p: |a, b: i32| a, q: 3);\n" + // 14
		"gen!(m: 1 | 2, n: 3);\n" // 15: a bit-or cannot be told from a closure: no name
	r := Parse("Rust", []byte(src), Options{Tables: true})
	if r.Status != lake.ParseOK {
		t.Fatalf("status %s: %s", r.Status, r.Error)
	}
	got := map[string]bool{}
	for _, im := range r.Imports {
		if im.Kind != nil && *im.Kind == "test_macro_call" {
			got[fmt.Sprintf("%s:%s@%d", im.Path, im.Name, im.StartLine)] = true
		}
	}
	want := []string{"cl:first@11", "cl:second@11", "gen:x@12", "gen:y@12", "gen:u@13", "gen:v@13", "gen:p@14", "gen:q@14", "gen:@15"}
	if len(got) != len(want) {
		t.Errorf("call rows = %v, want exactly %v", got, want)
	}
	for _, w := range want {
		if !got[w] {
			t.Errorf("missing call row %s; got %v", w, got)
		}
	}
}

// TestRustMacroTplAndUse (issue 932): a macro that writes tests gives a test_macro_tpl row per
// test fn (the name with {k} for the k-th argument, empty when it cannot be read in another
// file), and an item-level invocation of a macro defined elsewhere is a test_macro_use row
// with its top-level arguments. An invocation inside a function body is not kept.
func TestRustMacroTplAndUse(t *testing.T) {
	def := "macro_rules! mk {\n    ($n:ident, $x:expr) => {\n        #[test]\n        fn $n() { f($x); }\n        #[test]\n        fn [<rep_ $n>]() { f($x); }\n    };\n}\n" +
		"macro_rules! many {\n    ($($n:ident),*) => { $( #[test] fn $n() { f(1); } )* };\n}\n"
	r := Parse("Rust", []byte(def), Options{Tables: true})
	var tpls []string
	for _, im := range r.Imports {
		if im.Kind != nil && *im.Kind == "test_macro_tpl" {
			a := ""
			if im.Alias != nil {
				a = *im.Alias
			}
			tpls = append(tpls, im.Path+"|"+im.Name+"|"+a)
		}
	}
	if want := []string{"mk|{0}|2", "mk|rep_{0}|2", "many||0"}; !slices.Equal(tpls, want) {
		t.Errorf("test_macro_tpl rows = %q, want %q", tpls, want)
	}
	use := "mk!(from_b, f(1, 2));\nmod tests {\n    mk!(inner, 3);\n}\nfn body() { mk!(inside, 4); }\n"
	r = Parse("Rust", []byte(use), Options{Tables: true})
	var uses []string
	for _, im := range r.Imports {
		if im.Kind != nil && *im.Kind == "test_macro_use" {
			uses = append(uses, im.Path+"|"+im.Name)
		}
	}
	if want := []string{"mk|from_b\x1ff(1, 2)", "mk|inner\x1f3"}; !slices.Equal(uses, want) {
		t.Errorf("test_macro_use rows = %q, want %q", uses, want)
	}
}

// TestCallOnAValueIsNoCallByName: the find of xs.iter().find() is not the function find of the
// file, nor the method find of the type the caller is in, nor an imported find. Only the name is
// known, so the row says value and names no symbol and no import. A bare find() and a call on a
// plain name stay as they are.
func TestCallOnAValueIsNoCallByName(t *testing.T) {
	for _, c := range []struct{ lang, src string }{
		{"Rust", `
use other::seek;
struct S { xs: Vec<u32> }
impl S {
    fn find(&self) {}
    fn a(&self) { self.xs.iter().find(1); self.xs[0].find(1); (1 + 2).find(1); "a".seek(1); assert!(self.xs.iter().find(1)); }
    fn b(&self) { find(2); self.find(2, 2); }
}
fn find(n: u32) {}
`},
		{"TypeScript", `
import { seek } from "./other"
class S {
  find() {}
  a() { this.xs.filter(f).find(1); this.xs[0].find(1); (1 + 2).find(1); "a".seek(1) }
  b() { find(2); this.find(2, 2) }
}
function find(n: number) {}
`},
		{"JavaScript", `
import { seek } from "./other"
class S {
  find() {}
  a() { this.xs.filter(f).find(1); this.xs[0].find(1); (1 + 2).find(1); "a".seek(1) }
  b() { find(2); this.find(2, 2) }
}
function find(n) {}
`},
		{"Python", `
from other import seek
class S:
    def find(self): pass
    def a(self):
        self.xs.copy().find(1); self.xs[0].find(1); (1 + 2).find(1); "a".seek(1)
    def b(self):
        find(2); self.find(2, 2)
def find(n): pass
`},
		{"Go", `package a
type S struct{ xs []T }
func (s S) find(n int) {}
func (s S) a() { s.get().find(1); s.xs[0].find(1); T{}.find(1); (s).get().seek(1) }
func (s S) b() { find(2) }
func find(n int) {}
func seek(n int) {}
`},
		{"Swift", `import Other
struct S {
    func find(_ n: Int) {}
    func a() {
        xs.map(f).find(1); xs[0].find(1); (1 + 2).find(1); "a".seek(1); .leaf.find(1)
        items.filter { $0 > 1 }.find(1); make()?.find(1); box?.all().find(1)
    }
    func b() { find(2); self.find(2); self?.find(2) }
}
func find(_ n: Int) {}
`},
		{"Dart", `import 'other.dart';
class S {
  void find(int n) {}
  void a() {
    xs.map(f).find(1); xs[0].find(1); (1 + 2).find(1); 'a'.seek(1);
    items.where((e) => e > 1).find(1); make()?.find(1); box?.all().find(1);
  }
  void b() { find(2); this.find(2); }
}
void find(int n) {}
`},
	} {
		r := Parse(c.lang, []byte(c.src), Options{Tables: true})
		if r.Status != lake.ParseOK {
			t.Fatalf("%s: status %s: %s", c.lang, r.Status, r.Error)
		}
		onValue, byName := 0, 0
		for _, call := range r.Calls {
			if call.Callee != "find" && call.Callee != "seek" {
				continue
			}
			caller := ""
			if call.CallerIdx != nil {
				caller = r.Symbols[*call.CallerIdx].Name
			}
			switch caller {
			case "a":
				onValue++
				if call.Resolution != "value" || call.TargetSymbolIdx != nil || call.ImportPath != nil || call.Qualifier != nil {
					t.Errorf("%s line %d: %s on a value is %s (target %v, import %v)", c.lang, call.StartLine, call.Callee, call.Resolution, call.TargetSymbolIdx, call.ImportPath)
				}
			case "b":
				byName++
				if call.Resolution != "same_file" || call.TargetSymbolIdx == nil {
					t.Errorf("%s line %d: %s by name is %s", c.lang, call.StartLine, call.Callee, call.Resolution)
				}
			}
		}
		if onValue < 4 || byName < 1 {
			t.Errorf("%s: %d calls on a value and %d by name", c.lang, onValue, byName)
		}
	}
}
