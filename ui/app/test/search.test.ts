// The lake's search engine in src/search.ts. Written for ahto on 2026-11-24.
import assert from "node:assert/strict";
import { test } from "node:test";
import { aboutFile, aboutPerson, countsText, lineAround, looksLikeSql, pathScore, questionsFor, quote, score, splitPath, suggestions } from "../src/search.ts";

const ctx = { year: 2024, hot: { repo: "github.com/golang/example", path: "hello/hello.go" } };

test("score: whole name, its start, a word's start, anywhere, every word", () => {
  assert.equal(score("README.md", "readme.md"), 100);
  assert.equal(score("README.md", "read"), 80);
  assert.equal(score("hello_test.go", "test"), 60);
  assert.equal(score("reverse.go", "vers"), 40);
  assert.equal(score("go types tutorial", "tutorial types"), 20);
  assert.equal(score("main.go", "zzz"), 0);
  assert.equal(score("main.go", "  "), 0);
  assert.ok(pathScore("hello/hello.go", "hello") > pathScore("hello/reverse/reverse.go", "hello"), "a name beats a folder");
  assert.deepEqual(splitPath("a/b/c.go"), { name: "c.go", folder: "a/b" });
  assert.deepEqual(splitPath("c.go"), { name: "c.go", folder: "" });
});

test("looksLikeSql and quote", () => {
  assert.ok(looksLikeSql("SELECT 1"));
  assert.ok(looksLikeSql("  with x as (select 1) select * from x"));
  assert.ok(!looksLikeSql("selection of files"));
  assert.ok(!looksLikeSql("who changed most"));
  assert.equal(quote("O'Brien"), "'O''Brien'");
});

test("suggestions: four questions from this lake, the hot file's among them", () => {
  const s = suggestions(ctx);
  assert.equal(s.length, 4);
  assert.equal(s[0]!.label, "Who changed the most files in 2024?");
  assert.ok(s.some((q) => q.label === "Which files change together with hello.go?"));
  assert.ok(s.every((q) => /^(SELECT|WITH) /.test(q.sql)));
});

test("questionsFor: words call up the standing questions", () => {
  assert.deepEqual(questionsFor("", ctx), []);
  assert.deepEqual(questionsFor("SELECT * FROM commits", ctx), [], "SQL is run, not asked about");
  const busy = questionsFor("busiest month", ctx);
  assert.equal(busy[0]!.label, "Which months were the busiest?");
  assert.equal(questionsFor("stale", ctx)[0]!.label, "Which files have been quiet longest?");
  assert.ok(questionsFor("who", ctx).some((q) => q.key === "people"));
});

test("questionsFor: a year, a person and a file get their own questions, scoped and quoted", () => {
  const y = questionsFor("2019", ctx);
  assert.equal(y[0]!.label, "Who changed the most files in 2019?");
  assert.match(y[0]!.sql, /= 2019 /);
  const p = questionsFor("o'b", { ...ctx, people: ["Pat O'Brien"] });
  assert.equal(p[0]!.label, "What did Pat O'Brien change lately?");
  assert.match(p[0]!.sql, /author_name = 'Pat O''Brien'/);
  assert.ok(!/email/.test(p.map((q) => q.sql).join(" ")), "no question reads an email");
  const f = questionsFor("readme", { ...ctx, files: [{ repo: "github.com/0x19/goesl", path: "docs/README.md" }] });
  const who = f.find((q) => q.label === "Who knows README.md best?");
  assert.ok(who);
  assert.match(who.sql, /display_name = 'github.com\/0x19\/goesl'/);
  assert.match(who.sql, /path = 'docs\/README.md'/);
});

test("questionsFor: free words search commit messages last, and labels do not repeat", () => {
  const q = questionsFor("fix login", ctx);
  assert.equal(q.at(-1)!.label, "Which commits mention “fix login”?");
  assert.match(q.at(-1)!.sql, /contains\(lower\(message\), lower\('fix login'\)\)/);
  const labels = questionsFor("2024 who", ctx).map((x) => x.label);
  assert.equal(new Set(labels).size, labels.length);
});

test("aboutPerson and aboutFile: by name only, scoped to the file's repository", () => {
  const p = aboutPerson("Ann");
  assert.deepEqual(p.map((q) => q.label), ["What did Ann change lately?", "Which files does Ann change most?"]);
  assert.ok(p.every((q) => /author_name = 'Ann'/.test(q.sql) && !/email/.test(q.sql)));
  // A person merged from two spellings is asked for both.
  const two = aboutPerson("Ann Lee", ["Ann Lee", "Ann Lée", "Ann Lee"]);
  assert.ok(two.every((q) => q.sql.includes("author_name IN ('Ann Lee', 'Ann Lée')")));
  assert.equal(two[0]!.label, "What did Ann Lee change lately?");
  const f = aboutFile({ repo: "github.com/golang/example", path: "hello/hello.go" });
  assert.deepEqual(f.map((q) => q.label), ["Who knows hello.go best?", "What changes together with hello.go?"]);
  assert.ok(f.every((q) => /display_name = 'github.com\/golang\/example'/.test(q.sql)));
});

test("lineAround: the indent dropped, a long line started near its first match", () => {
  assert.equal(lineAround("\t\tfunc (c *Client) Send() {", 8), "func (c *Client) Send() {");
  assert.equal(lineAround("   "), "");
  const long = `  ${"x".repeat(100)} client ${"y".repeat(20)}`;
  const at = long.indexOf("client");
  const shown = lineAround(long, at);
  assert.ok(shown.startsWith("…"), shown);
  assert.ok(shown.indexOf("client") <= 20, shown);
  // Code points, not UTF-16 units: an emoji before the match does not shift it.
  assert.equal(lineAround("😀 client", 2), "😀 client");
});

test("countsText: each kind, a lower bound with +, and the verb agrees", () => {
  assert.equal(countsText([]), "");
  assert.equal(countsText([{ n: 1, more: false, one: "file" }]), "1 file matches");
  assert.equal(countsText([{ n: 3, more: false, one: "file" }, { n: 40, more: true, one: "line" }]), "3 files, 40+ lines match");
  assert.equal(countsText([{ n: 1, more: true, one: "commit" }]), "1+ commits match");
  assert.equal(countsText([{ n: 1200, more: false, one: "symbol" }]), "1,200 symbols match");
});
