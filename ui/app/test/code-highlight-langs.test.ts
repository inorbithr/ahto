import assert from "node:assert/strict";
import { test } from "node:test";
import { LANGS, MAX_CHARS, codeLines, fileLang, lakeLang, loadLanguage, type Lang } from "../src/code-highlight.ts";
import { cut, languageOf } from "../src/code-highlight-parse.ts";

/** Each coloured piece of `src` as "text:rule", parsed as `f`. */
async function marks(f: Lang, src: string): Promise<string[]> {
  const lang = await languageOf(f);
  assert.ok(lang, `the ${f} parser loads`);
  return cut(src, lang)
    .flat()
    .filter((p) => p.rule && p.s.trim())
    .map((p) => `${p.s.trim()}:${p.rule}`);
}

test("every language in LANGS loads and cuts a sample without throwing", async () => {
  const sample = 'x = "a" // b\n# c\n/* d */ if (y) { return 1; }\n<?php $v = 2; ?>\n';
  for (const f of LANGS) {
    const lang = await languageOf(f);
    assert.ok(lang, `${f} has a parser`);
    const lines = cut(sample, lang);
    assert.equal(lines.length, sample.split("\n").length, `${f} keeps every line`);
  }
});

test("a generated parser the size of tree-sitter's parser.c is coloured, not left plain", async () => {
  const row = "  [STATE(12)] = { .count = 1, .reusable = true }, SHIFT(42), // state 12\n";
  const text = "#include \"tree_sitter/parser.h\"\nstatic const uint16_t ts_parse_table[] = {\n" + row.repeat(4000) + "};\n";
  assert.ok(text.length > 200_000 && text.length < MAX_CHARS, `${text.length} characters`);
  assert.ok(await loadLanguage("c"));
  const lines = codeLines(text, "c");
  const rules = new Set(lines.flat().map((p) => p.rule));
  for (const want of ["meta", "comment", "number", "keyword"] as const) assert.ok(rules.has(want), `${want} in ${[...rules].join(" ")}`);
});

test("solidity: contracts, functions, sized types and the global objects", async () => {
  const m = await marks(
    "solidity",
    'pragma solidity ^0.8.20;\ncontract Vault is Ownable {\n  mapping(address => uint256) public balances;\n  function deposit() external payable { balances[msg.sender] += msg.value; } // in wei\n}\n',
  );
  for (const want of ["pragma:keyword", "contract:keyword", "function:keyword", "uint256:type", "address:type", "msg:standard", "// in wei:comment"])
    assert.ok(m.includes(want), `${want} in ${m.join(" ")}`);
});

test("php: the code between <?php and ?> is PHP, the text around it HTML", async () => {
  const m = await marks("php", '<div class="x"><?php echo $name; # hi ?></div>\n<?php\nfunction f(int $a): string { return "s"; }\n');
  for (const want of ["<?php:meta", "echo:keyword", "$name:constant", "# hi:comment", "?>:meta", "function:keyword", "int:type", "$a:constant"])
    assert.ok(m.includes(want), `${want} in ${m.join(" ")}`);
  assert.ok(m.includes("div:type"), `the HTML tag is a tag: ${m.join(" ")}`);
});

test("vim: quote comments, scoped variables, options and keys", async () => {
  const m = await marks("vim", '" settings\nset &tabstop=4\nlet g:loaded = 1\nnnoremap <leader>w :w<CR>\nfunction! s:Go(a) abort\n  echo "x"\nendfunction\n');
  for (const want of ['" settings:comment', "set:keyword", "&tabstop:property", "g:loaded:constant", "<leader>:number", "function:keyword", '"x":string'])
    assert.ok(m.includes(want), `${want} in ${m.join(" ")}`);
});

test("code (the fallback): strings, comments, numbers and the shared keywords", async () => {
  const m = await marks("code", 'digraph G { a -> b } // dot\nlet x = "s" # note\nfn main() { return 0x1f; }\nx--\n');
  for (const want of ["digraph:keyword", "// dot:comment", "let:keyword", '"s":string', "# note:comment", "main:function", "0x1f:number"])
    assert.ok(m.includes(want), `${want} in ${m.join(" ")}`);
  assert.ok(!m.some((p) => p.startsWith("--") && p.endsWith(":comment")), "-- is an operator, not a comment");
});

test("a lake's Linguist name picks the language before the file's extension", () => {
  assert.equal(fileLang("third_party/treesitter/solidity/src/parser.c", "C"), "c");
  assert.equal(fileLang("contracts/Vault.sol"), "solidity");
  assert.equal(fileLang("contracts/Vault.sol", "Solidity"), "solidity");
  assert.equal(fileLang("src/syscall/mkerrors", "Shell"), "shell");
  assert.equal(fileLang("src/syscall/mkerrors"), "text");
  assert.equal(fileLang("index.php"), "php");
  assert.equal(fileLang(".vimrc"), "vim");
  assert.equal(lakeLang("Perl"), "perl");
  assert.equal(lakeLang("Unix Assembly"), "asm");
  assert.equal(lakeLang("Go Module"), "gomod");
  assert.equal(lakeLang("Puppet"), "puppet");
  assert.equal(fileLang("manifests/site.pp", "Puppet"), "puppet");
  assert.equal(fileLang("units.pp"), "pascal");
  // Linguist's V, E and M are not Verilog, Eiffel and Objective-C.
  assert.equal(lakeLang("V"), "go");
  assert.equal(lakeLang("E"), "code");
  assert.equal(lakeLang("M"), "mumps");
  // A language with no parser of its own still gets the fallback's colour, not plain text.
  assert.equal(fileLang("flake.nix", "Nix"), lakeLang("Nix") ?? "code");
  assert.equal(fileLang("x.unknown-ext", "Some New Language"), "code");
  assert.equal(fileLang("x.unknown-ext"), "text");
});
