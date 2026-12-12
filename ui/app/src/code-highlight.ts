// For the ahto code browser (atlas/prd/0002-ahto-ui-code-browser.md), added 2026-11-23.
// The one code highlighter. A CodeMirror 6
// language parses the text and @lezer/highlight cuts it into pieces, each drawn in a syntax colour made from
// the SDK frame's tone tokens, so light and dark repaint it at once. This half is light: the parser half
// (code-highlight-parse.ts) and each language load on first use, so a view draws plain text first and
// coloured once `loadLanguage` resolves. Left out: languages the code browser does not show, and the
// editor palette (`--ed-*`), `meta` is teal because amber is never a text colour, and numbers, constants and
// TOML section headers are violet because red means a failure: only a diff's removed lines are red.
// Since 2026-11-17 (ADR 0003) it also colours the languages pages in Discover show most, and `guessLang`
// names the language of a block that came without one, so a crawled page's code is coloured too.

/** The languages the code browser colours. */
export const LANGS = [
  "toml", "json", "yaml", "markdown", "shell", "rust", "python", "javascript", "typescript", "go", "java",
  "c", "cpp", "csharp", "kotlin", "scala", "sql", "css", "scss", "html", "xml", "diff", "dockerfile", "ruby",
  "swift", "lua", "nginx", "protobuf", "powershell",
  // ahto, 2026-11-23: every file in a repository is coloured (PRD 0002 chunk 8). The first five are
  // small parsers of our own in code-highlight-parse.ts; the rest are CodeMirror's legacy modes.
  "gomod", "gosum", "gotmpl", "makefile", "text",
  "asm", "perl", "haskell", "clojure", "erlang", "groovy", "julia", "r", "latex", "vb", "verilog", "tcl",
  "elm", "d", "pascal", "fortran", "sass", "dart", "objectivec", "ocaml", "fsharp", "properties", "cmake",
  "jinja", "crystal", "coffeescript", "scheme", "lisp",
  // ahto, 2026-11-28: the rest of CodeMirror's legacy modes, Solidity and PHP from its C-like factory, Vim
  // script, and `code`, a plain parser for a language with none of its own (PRD 0002 chunk 77).
  "solidity", "php", "vim", "code", "glsl", "nesc", "squirrel", "ceylon", "objectivecpp", "vhdl", "octave",
  "haxe", "hxml", "pug", "puppet", "stylus", "sparql", "cypher", "gherkin", "smalltalk", "cobol", "troff",
  "webidl", "idl", "wast", "z80", "nsis", "mathematica", "livescript", "sas", "eiffel", "forth", "ebnf",
  "http", "xquery", "velocity", "vbscript", "apl", "brainfuck", "dylan", "ecl", "factor", "fcl", "mumps",
  "mirc", "modelica", "mscgen", "turtle", "ntriples", "oz", "pegjs", "pig", "q", "rpmspec", "rpmchanges",
  "sieve", "solr", "tiddlywiki", "tiki", "textile", "ttcn", "ttcncfg", "yacas", "asterisk", "dtd", "asn1",
  "mbox", "spreadsheet", "asciiarmor", "mysql", "pgsql", "plsql", "tsql", "cassandra", "hive", "sparksql",
] as const;
export type Lang = (typeof LANGS)[number];

/** The syntax tags, each from an SDK frame token; property and operator are blended so they read apart. */
// Each is var(--code-<tag>, the ahto colour): a code theme (code-prefs.ts, Settings › Appearance) sets the --code-* variables.
const tone = (t: string) => `var(--${t})`;
const blend = (t: string, other: string, share: number) => `color-mix(in oklch, var(--${t}) ${100 - share * 100}%, var(--${other}))`;
const code = (tag: string, own: string) => `var(--code-${tag}, ${own})`;
export const TAG_COLORS = {
  keyword: code("keyword", tone("tone-violet")),
  string: code("string", tone("tone-green")),
  comment: code("comment", tone("muted-foreground")),
  number: code("number", tone("tone-violet")),
  constant: code("constant", tone("tone-violet")),
  function: code("function", tone("tone-blue")),
  type: code("type", tone("tone-teal")),
  property: code("property", blend("tone-blue", "foreground", 0.4)),
  meta: code("meta", tone("tone-teal")),
  operator: code("operator", blend("foreground", "muted-foreground", 0.45)),
  variable: code("variable", tone("foreground")),
  removed: code("removed", tone("tone-red")),
} as const;
export type SyntaxTag = keyof typeof TAG_COLORS;

type Look = { fontStyle?: "italic"; fontWeight?: "600"; textDecoration?: "underline" };
/** The colour a rule draws in and its italic, bold or underline. */
export type RuleLook = { name: SyntaxTag; look?: Look };

/** Each highlight rule and the syntax tag it is drawn in; its Lezer tags are in code-highlight-parse.ts RULE_TAGS. */
export const RULE_LOOK = {
  keyword: { name: "keyword" },
  string: { name: "string" },
  comment: { name: "comment", look: { fontStyle: "italic" } },
  number: { name: "number" },
  function: { name: "function" },
  type: { name: "type" },
  property: { name: "property" },
  heading: { name: "function", look: { fontWeight: "600" } },
  link: { name: "property", look: { textDecoration: "underline" } },
  meta: { name: "meta" },
  definition: { name: "function" },
  standard: { name: "keyword" },
  constant: { name: "constant" },
  operator: { name: "operator" },
  // A diff's added lines in the green of strings, its removed lines red.
  inserted: { name: "string" },
  deleted: { name: "removed" },
} satisfies Record<string, RuleLook>;
export type RuleId = keyof typeof RULE_LOOK;

/** A run of text and the rule it is drawn with (none: plain). Joining a line's pieces gives it back. */
export type Piece = { s: string; rule?: RuleId };

/** A piece's style: its colour, and italic, bold or underline where the rule says. */
export function pieceStyle(p: Piece): ({ color: string } & Look) | undefined {
  const r: RuleLook | undefined = p.rule === undefined ? undefined : RULE_LOOK[p.rule];
  return r && { color: TAG_COLORS[r.name], ...r.look };
}

/** The same style as an inline `style` attribute, for HTML built as text. */
export function pieceCss(p: Piece): string {
  const s = pieceStyle(p);
  if (!s) return "";
  return Object.entries(s)
    .map(([k, v]) => `${k.replace(/[A-Z]/g, (c) => `-${c.toLowerCase()}`)}:${v}`)
    .join(";");
}

const ALIAS: Record<string, Lang> = {
  toml: "toml", json: "json", jsonc: "json", json5: "json", jsonl: "json",
  yml: "yaml", yaml: "yaml", md: "markdown", markdown: "markdown",
  bash: "shell", sh: "shell", zsh: "shell", shell: "shell", console: "shell",
  rs: "rust", rust: "rust",
  py: "python", python: "python", python3: "python", py3: "python", pycon: "python", ipython: "python",
  js: "javascript", javascript: "javascript", jsx: "javascript", mjs: "javascript", cjs: "javascript", node: "javascript",
  ts: "typescript", typescript: "typescript", tsx: "typescript", mts: "typescript",
  go: "go", golang: "go", java: "java", c: "c", h: "c", cpp: "cpp", "c++": "cpp", cc: "cpp", cxx: "cpp", hpp: "cpp",
  cs: "csharp", csharp: "csharp", "c#": "csharp", kt: "kotlin", kotlin: "kotlin", kts: "kotlin", scala: "scala",
  sql: "sql", psql: "sql", postgres: "sql", postgresql: "sql", mysql: "sql", sqlite: "sql",
  css: "css", scss: "scss", sass: "scss", less: "scss",
  html: "html", htm: "html", xhtml: "html", vue: "html", svelte: "html", xml: "xml", svg: "xml", plist: "xml",
  diff: "diff", patch: "diff", dockerfile: "dockerfile", docker: "dockerfile", containerfile: "dockerfile",
  rb: "ruby", ruby: "ruby", swift: "swift", lua: "lua", nginx: "nginx", proto: "protobuf", protobuf: "protobuf",
  ps1: "powershell", powershell: "powershell", pwsh: "powershell",
  env: "shell", dotenv: "shell", ini: "toml", cfg: "toml", conf: "toml",
  // ahto, 2026-11-23: the names and extensions a repository holds beyond the common fenced ones.
  "go.mod": "gomod", "go.work": "gomod", gomod: "gomod", "go.sum": "gosum", "go.work.sum": "gosum", gosum: "gosum",
  tmpl: "gotmpl", gotmpl: "gotmpl", gohtml: "gotmpl", tpl: "gotmpl",
  makefile: "makefile", gnumakefile: "makefile", make: "makefile", mk: "makefile", mak: "makefile",
  txt: "text", text: "text", license: "text", licence: "text", patents: "text", authors: "text",
  contributors: "text", notice: "text", copying: "text", codeowners: "text", rst: "text", adoc: "text",
  gitignore: "shell", dockerignore: "shell", gitattributes: "shell", gitmodules: "toml", editorconfig: "toml",
  bash_profile: "shell", bashrc: "shell", zshrc: "shell", profile: "shell", envrc: "shell",
  s: "asm", asm: "asm", bzl: "python", bazel: "python", build: "python", workspace: "python", star: "python",
  pyi: "python", pyw: "python", gyp: "python",
  pl: "perl", pm: "perl", perl: "perl", hs: "haskell", haskell: "haskell", clj: "clojure", cljs: "clojure",
  cljc: "clojure", edn: "clojure", erl: "erlang", hrl: "erlang", ex: "ruby", exs: "ruby", groovy: "groovy",
  gradle: "groovy", jenkinsfile: "groovy", jl: "julia", r: "r", tex: "latex", sty: "latex", latex: "latex",
  vb: "vb", bas: "vb", v: "verilog", sv: "verilog", svh: "verilog", tcl: "tcl", elm: "elm", d: "d",
  pas: "pascal", pp: "pascal", f: "fortran", f90: "fortran", f95: "fortran", for: "fortran",
  dart: "dart", m: "objectivec", mm: "objectivec", ml: "ocaml", mli: "ocaml", fs: "fsharp", fsx: "fsharp",
  properties: "properties", cmake: "cmake", "cmakelists.txt": "cmake", j2: "jinja", jinja: "jinja",
  jinja2: "jinja", cr: "crystal", coffee: "coffeescript", scm: "scheme", ss: "scheme", rkt: "scheme",
  lisp: "lisp", el: "lisp", cl: "lisp", tf: "toml", hcl: "toml", gql: "sql", graphql: "sql",
  mod: "gomod", sum: "gosum", lock: "toml", csv: "text", tsv: "text", log: "text",
  zig: "c", ino: "cpp", cu: "cpp", glsl: "c", hlsl: "c", m4: "shell", awk: "shell", fish: "shell",
  ksh: "shell", bats: "shell", bat: "powershell", cmd: "powershell", psm1: "powershell",
  rake: "ruby", gemspec: "ruby", gemfile: "ruby", rakefile: "ruby", podfile: "ruby", vagrantfile: "ruby",
  mdx: "markdown", rmd: "markdown", astro: "html", xsd: "xml", xsl: "xml", wsdl: "xml",
  csproj: "xml", props: "xml", targets: "xml", "web.config": "xml", resx: "xml", storyboard: "xml",
  webmanifest: "json", babelrc: "json", eslintrc: "json", prettierrc: "json", ipynb: "json", har: "json",
  "package.json": "json", "tsconfig.json": "json", "cargo.lock": "toml", "pipfile": "toml",
  procfile: "shell", "requirements.txt": "shell", "dockerfile.dev": "dockerfile",
  // ahto, 2026-11-28. An extension two languages share (.inc, .x, .m, .pp, .fs, .v, .pl) keeps one meaning
  // here; the lake's own language name (LINGUIST below) settles the file.
  sol: "solidity", php: "php", php3: "php", php4: "php", php5: "php", phtml: "php", phpt: "php",
  vim: "vim", vimrc: "vim", gvimrc: "vim", _vimrc: "vim", exrc: "vim", vimscript: "vim", viml: "vim",
  dot: "code", gv: "code", graphviz: "code",
  vert: "glsl", frag: "glsl", geom: "glsl", tesc: "glsl", tese: "glsl", comp: "glsl", shader: "glsl",
  nc: "nesc", nut: "squirrel", ceylon: "ceylon", vhd: "vhdl", vhdl: "vhdl", vho: "vhdl", vht: "vhdl",
  octave: "octave", matlab: "octave", hx: "haxe", haxe: "haxe", hxml: "hxml", pug: "pug", jade: "pug",
  puppet: "puppet", styl: "stylus", stylus: "stylus", rq: "sparql", sparql: "sparql", cyp: "cypher",
  cypher: "cypher", cql: "cassandra", feature: "gherkin", gherkin: "gherkin", st: "smalltalk",
  smalltalk: "smalltalk", cob: "cobol", cbl: "cobol", cpy: "cobol", cobol: "cobol",
  roff: "troff", man: "troff", mdoc: "troff", troff: "troff", groff: "troff", "1": "troff", "2": "troff",
  "3": "troff", "4": "troff", "5": "troff", "6": "troff", "7": "troff", "8": "troff", "9": "troff",
  webidl: "webidl", idl: "idl", wat: "wast", wast: "wast", z80: "z80", nsi: "nsis", nsh: "nsis",
  nsis: "nsis", wl: "mathematica", nb: "mathematica", wls: "mathematica", mathematica: "mathematica",
  ls: "livescript", livescript: "livescript", sas: "sas", e: "eiffel", eiffel: "eiffel", fth: "forth",
  "4th": "forth", forth: "forth", ebnf: "ebnf", bnf: "ebnf", abnf: "ebnf", http: "http", xq: "xquery",
  xql: "xquery", xqm: "xquery", xquery: "xquery", xqy: "xquery", vm: "velocity", velocity: "velocity",
  vbs: "vbscript", vbscript: "vbscript", asp: "vbscript", apl: "apl", dyalog: "apl",
  bf: "brainfuck", brainfuck: "brainfuck", dylan: "dylan", ecl: "ecl", factor: "factor", fcl: "fcl",
  mumps: "mumps", mrc: "mirc", mirc: "mirc", modelica: "modelica", msc: "mscgen",
  mscgen: "mscgen", msgenny: "mscgen", ttl: "turtle", turtle: "turtle", nt: "ntriples", nq: "ntriples",
  ntriples: "ntriples", oz: "oz", pegjs: "pegjs", peggy: "pegjs", pig: "pig", q: "q", spec: "rpmspec",
  rpmspec: "rpmspec", changes: "rpmchanges", sieve: "sieve", siv: "sieve", solr: "solr", tid: "tiddlywiki",
  tiki: "tiki", textile: "textile", ttcn: "ttcn", ttcn3: "ttcn", ttcnpp: "ttcn", cfg_ttcn: "ttcncfg",
  ys: "yacas", yacas: "yacas", "extensions.conf": "asterisk", asterisk: "asterisk", dtd: "dtd",
  ent: "dtd", mod_dtd: "dtd", asn: "asn1", asn1: "asn1", mbox: "mbox", eml: "mbox", asc: "asciiarmor",
  gpg: "asciiarmor", pgp: "asciiarmor", sig: "asciiarmor", pgsql: "pgsql", plsql: "plsql",
  pls: "plsql", pkb: "plsql", pks: "plsql", tsql: "tsql", hql: "hive", hive: "hive",
  "objective-c++": "objectivecpp", "objective-c": "objectivec", objc: "objectivec",
  vtl: "velocity",
};

/** Linguist's language names (the lake's `language`; github-linguist languages.yml, 804 names, read 2026-11-28),
 *  lowercased, for the ones the aliases above do not already name right: each to its own parser where one
 *  exists, else the closest family's (Elixir to Ruby, Prolog to Erlang, Racket to Scheme). A name in neither
 *  falls to the file's extension, then to `code`. A few override an alias that means another
 *  language as a Linguist name (Linguist's E, V and M are not Eiffel, Verilog and Objective-C). */
const LINGUIST: Record<string, Lang> = {
  actionscript: "javascript", "adblock filter list": "text", agda: "haskell", "ags script": "cpp", aidl: "java",
  angelscript: "cpp", apacheconf: "nginx", apex: "java", "apollo guidance computer": "asm", asciidoc: "text",
  asl: "c", "asn.1": "asn1", "asp.net": "csharp", aspectj: "java", assembly: "asm", "avro idl": "java",
  ballerina: "java", basic: "vb", batchfile: "powershell", beef: "csharp", bison: "c", bitbake: "shell",
  blade: "html", blitzbasic: "vb", blitzmax: "vb", bluespec: "verilog", "bluespec bh": "haskell", boo: "python",
  bqn: "apl", brighterscript: "vb", brightscript: "vb", browserslist: "text", "c-objdump": "asm", c3: "c",
  caddyfile: "nginx", cadence: "kotlin", cairo: "rust", "cairo zero": "rust", cameligo: "ocaml", cangjie: "swift",
  "cap'n proto": "protobuf", carbon: "cpp", cartocss: "css", chapel: "c", chuck: "c", circom: "javascript",
  clarity: "lisp", "classic asp": "vbscript", clean: "haskell", clojure: "clojure", coffeescript: "coffeescript",
  coldfusion: "html", "coldfusion cfc": "javascript", "common lisp": "lisp", "common workflow language": "yaml",
  "component pascal": "pascal", "cpp-objdump": "asm", crontab: "shell", crystal: "crystal", cuda: "cpp",
  "curl config": "toml", curry: "haskell", cweb: "c", cycript: "javascript", cython: "python", "d-objdump": "asm",
  "darcs patch": "diff", "debian package control file": "properties", desktop: "toml", dhall: "haskell",
  dircolors: "shell", dm: "cpp", dtrace: "c", dune: "lisp", e: "code", "e-mail": "mbox", earthly: "dockerfile",
  easybuild: "python", ec: "c", "ecere projects": "javascript", eclipse: "erlang", ecmarkup: "html", edge: "html",
  edgeql: "sql", ejs: "html", elixir: "ruby", elvish: "shell", "elvish transcript": "shell", "emacs lisp": "lisp",
  emberscript: "coffeescript", eq: "csharp", erlang: "erlang", "f*": "fsharp", "f#": "fsharp", fancy: "ruby",
  fantom: "java", faust: "c", fennel: "lisp", flatbuffers: "protobuf", flix: "scala", fortran: "fortran",
  "fortran free form": "fortran", freebasic: "vb", freemarker: "html", frege: "haskell", futhark: "haskell",
  "game maker language": "javascript", gdb: "shell", gdscript: "python", gdshader: "glsl", "gemfile.lock": "text",
  gemini: "text", genshi: "xml", "gentoo ebuild": "shell", "gentoo eclass": "shell", "gettext catalog": "properties",
  "git attributes": "shell", "git commit": "text", "git config": "toml", "git revision list": "text", gleam: "rust",
  "glimmer js": "javascript", "glimmer ts": "typescript", glsl: "glsl", gn: "python", gnuplot: "shell",
  "go checksums": "gosum", "go module": "gomod", "go template": "gotmpl", "go workspace": "gomod",
  "godot resource": "toml", golo: "java", gosu: "java", "gradle kotlin dsl": "kotlin", "graphviz (dot)": "code",
  "groovy server pages": "groovy", gsc: "cpp", hack: "php", handlebars: "html", hare: "c", hip: "cpp", hiveql: "hive",
  holyc: "c", "hosts file": "properties", "html+ecr": "html", "html+eex": "html", "html+erb": "html",
  "html+php": "php", "html+razor": "html", hurl: "http", hy: "lisp", icalendar: "properties", idris: "haskell",
  "ignore list": "shell", "inform 7": "text", "inno setup": "properties", "irc log": "text", ispc: "c", jac: "python",
  jai: "c", janet: "lisp", "jar manifest": "properties", jasmin: "asm", "java properties": "properties",
  "java server pages": "java", "java template engine": "java", "javascript+erb": "javascript",
  "jest snapshot": "javascript", "jetbrains mps": "xml", jflex: "java", jison: "c", "jison lex": "c", jolie: "java",
  "json with comments": "json", jsoniq: "xquery", jsonld: "json", jsonnet: "javascript", julia: "julia",
  "julia repl": "julia", "jupyter notebook": "json", just: "makefile", "kaitai struct": "yaml",
  kakounescript: "shell", kcl: "python", "kicad layout": "lisp", "kicad legacy layout": "text",
  "kicad schematic": "lisp", kickstart: "shell", kit: "html", koka: "haskell", kusto: "sql", labview: "xml",
  lark: "ebnf", latte: "html", lean: "haskell", "lean 4": "haskell", leo: "rust", lex: "c", lfe: "lisp", limbo: "c",
  "linker script": "c", "linux kernel module": "text", liquid: "jinja", "literate agda": "haskell",
  "literate coffeescript": "markdown", "literate haskell": "haskell", logos: "objectivec", lookml: "yaml", lsl: "c",
  "ltspice symbol": "text", luau: "lua", m: "mumps", m3u: "text", m4sugar: "shell", mako: "html", marko: "html",
  "maven pom": "xml", max: "json", mdsvex: "markdown", metal: "cpp", metta: "lisp",
  "microsoft developer studio project": "text", "microsoft visual studio solution": "text", miniyaml: "yaml",
  mirah: "ruby", "mirc script": "mirc", "modula-2": "pascal", "modula-3": "pascal", mojo: "python",
  "monkey c": "java", moonbit: "rust", moonscript: "coffeescript", "motorola 68k assembly": "asm", move: "rust",
  mql4: "cpp", mql5: "cpp", mtml: "html", muf: "forth", muse: "text", mustache: "html", myghty: "html",
  nanorc: "shell", nasal: "javascript", nasl: "c", nearley: "ebnf", nemerle: "csharp", neon: "yaml", nesc: "nesc",
  netlinx: "c", "netlinx+erb": "c", newlisp: "lisp", nextflow: "groovy", nim: "python", ninja: "shell", nl: "text",
  noir: "rust", "npm config": "toml", numpy: "python", nunjucks: "jinja", nushell: "shell", nwscript: "c",
  "oasv2-json": "json", "oasv2-yaml": "yaml", "oasv3-json": "json", "oasv3-yaml": "yaml", oberon: "pascal",
  objdump: "asm", "objective-j": "javascript", ocaml: "ocaml", odin: "go", "omnet++ msg": "cpp",
  "openapi specification v2": "yaml", "openapi specification v3": "yaml", opencl: "c", openqasm: "c",
  "openrc runscript": "shell", openscad: "c", "option list": "shell", org: "text", ox: "c", oxygene: "pascal",
  p4: "c", pact: "lisp", pascal: "pascal", pawn: "c", pddl: "lisp", "peg.js": "pegjs", pep8: "asm", pic: "troff",
  pickle: "text", picolisp: "lisp", piglatin: "pig", pike: "c", "pip requirements": "shell", plpgsql: "pgsql",
  pod: "text", "pod 6": "text", postcss: "css", "pov-ray sdl": "c", processing: "java", proguard: "text",
  prolog: "erlang", promela: "c", "protocol buffer": "protobuf", "public key": "asciiarmor", "pure data": "text",
  purebasic: "vb", purescript: "haskell", "python console": "python", "python traceback": "python", "q#": "csharp",
  qml: "javascript", "qt script": "javascript", quakec: "c", quickbasic: "vb", racket: "scheme", ragel: "c",
  raku: "perl", raml: "yaml", "raw token data": "text", rbs: "ruby", rdoc: "text", "readline config": "toml",
  realbasic: "vb", reason: "javascript", reasonligo: "javascript", "record jar": "text", redcode: "asm",
  "redirect rules": "text", "regular expression": "text", "ren'py": "python", renderscript: "c",
  rescript: "javascript", restructuredtext: "text", rez: "c", "rich text format": "text", riot: "html",
  rmarkdown: "markdown", "robots.txt": "text", "rocq prover": "ocaml", "roff manpage": "troff", rouge: "lisp",
  rpc: "c", "rpm spec": "rpmspec", runoff: "troff", sage: "python", saltstack: "yaml", scenic: "python",
  scheme: "scheme", scilab: "octave", sed: "shell", self: "smalltalk", "shellcheck config": "shell",
  shellsession: "shell", shen: "lisp", "simple file verification": "text", singularity: "shell", slang: "glsl",
  smarty: "html", smpl: "c", smt: "lisp", snakemake: "python", solidity: "solidity", sourcepawn: "c",
  "spline font database": "text", sqf: "c", sqlpl: "sql", squirrel: "squirrel", "srecode template": "text",
  "ssh config": "properties", stan: "c", "standard ml": "ocaml", star: "text", starlark: "python", stl: "text",
  ston: "smalltalk", stringtemplate: "html", "subrip text": "text", sugarss: "stylus", surrealql: "sql",
  "survex data": "text", sway: "rust", sweave: "latex", swig: "cpp", systemverilog: "verilog", tcsh: "shell",
  tea: "html", teal: "lua", templ: "go", terra: "lua", "terraform template": "toml", texinfo: "latex",
  textgrid: "text", "textmate properties": "properties", thrift: "cpp", "tl-verilog": "verilog", toit: "python",
  "tor config": "properties", "tree-sitter query": "scheme", "tsplib data": "text", twig: "jinja",
  typespec: "typescript", "unified parallel c": "c", "unity3d asset": "yaml", "unix assembly": "asm", uno: "csharp",
  unrealscript: "java", v: "go", vala: "csharp", vba: "vb", vcard: "properties",
  "velocity template language": "velocity", vento: "html", verilog: "verilog", "vim help file": "text",
  "vim script": "vim", "vim snippet": "vim", "visual basic .net": "vb", "visual basic 6.0": "vb", vyper: "python",
  "wavefront material": "text", "wavefront object": "text", "web ontology language": "xml", webassembly: "wast",
  webvtt: "text", "wget config": "toml", wgsl: "glsl", wikitext: "text", "win32 message file": "text",
  "windows registry entries": "toml", wisp: "scheme", "wolfram language": "mathematica",
  "world of warcraft addon data": "text", "x bitmap": "c", "x font directory index": "text", "x pixmap": "c",
  x10: "java", xc: "c", xcompose: "text", xmake: "lua", "xml property list": "xml", xojo: "vb", xonsh: "python",
  xpages: "xml", xproc: "xml", xs: "c", xslt: "xml", xtend: "java", yacc: "c", yasnippet: "text", zap: "lisp",
  zephir: "php", zil: "lisp",
};

/** The language a fence's info word or a file's name names (toml, json, SKILL.md, a.toml, go.mod, src/Makefile);
 *  null for plain or unknown. */
export function codeLang(name: string | undefined): Lang | null {
  const n = (name ?? "").trim().toLowerCase().replace(/^.*\//, "");
  if (!n) return null;
  if (ALIAS[n]) return ALIAS[n];
  if (n.startsWith("dockerfile") || n.endsWith(".dockerfile")) return "dockerfile";
  if (n.startsWith("makefile")) return "makefile";
  if (n.startsWith(".env")) return "shell";
  const bare = n.replace(/^\./, "");
  return ALIAS[bare] ?? ALIAS[n.slice(n.lastIndexOf(".") + 1)] ?? null;
}

/** The Lang for a Linguist language name (the lake's `language` of a file); null when it names none. */
export function lakeLang(lake: string | undefined): Lang | null {
  const n = (lake ?? "").trim().toLowerCase();
  return n ? (LINGUIST[n] ?? ALIAS[n] ?? null) : null;
}

/** The language a repository file is coloured in (ahto, 2026-11-23; the lake's name since 2026-11-28): the
 *  lake's language when it names one, since it read the file and settles an extension two languages share;
 *  else the file's own name (codeLang); else `code` for a language the lake named but no parser knows; else
 *  plain text with its links, numbers and quotes picked out. Every file in the code browser has colour. */
export function fileLang(name: string | undefined, lake?: string): Lang {
  return lakeLang(lake) ?? codeLang(name) ?? (lake?.trim() ? "code" : "text");
}

type Parse = typeof import("./code-highlight-parse.ts");
let parse: Parse | null = null;
const ready = new Map<Lang, unknown>();
const pending = new Map<Lang, Promise<boolean>>();

/** Loads the parser half and `f`'s language once; true when it can colour. A language that fails to load leaves the text plain. */
export function loadLanguage(f: Lang | null): Promise<boolean> {
  if (!f) return Promise.resolve(false);
  if (ready.has(f)) return Promise.resolve(!!ready.get(f));
  let p = pending.get(f);
  if (!p) {
    p = import("./code-highlight-parse.ts")
      .then((m) => {
        parse = m;
        return m.languageOf(f);
      })
      .catch(() => null)
      .then((l) => {
        ready.set(f, l);
        pending.delete(f);
        return !!l;
      });
    pending.set(f, p);
  }
  return p;
}

/** Whether `f` is loaded (or there is nothing to load): codeLines colours it now. */
export const languageReady = (f: Lang | null): boolean => !f || ready.has(f);

/** Past this the text is drawn plain: a parse should never hold a page up. 4 MB parses in well under a second
 *  (a 2.57 MB generated C parser took 204 ms on 2026-11-28). The file page colours 2,000 lines at a time (a
 *  window of file-windows.ts), so only a diff's "Show all" can bring a text this large here. */
export const MAX_CHARS = 4_000_000;

/** The text as lines of pieces, coloured when `f` is loaded, plain until then (and for plain text). */
export function codeLines(text: string, f: Lang | null): Piece[][] {
  const src = text.replace(/\r\n?/g, "\n");
  const lang = f ? ready.get(f) : null;
  if (!lang || !parse || src.length > MAX_CHARS) return src.split("\n").map((s) => (s ? [{ s }] : []));
  return parse.cut(src, lang as Parameters<Parse["cut"]>[1]);
}

/** The first words of a Mermaid diagram (mermaid.js.org syntax reference, read 2026-11-17). */
const MERMAID =
  /^(?:sequenceDiagram|graph\s+(?:TD|TB|BT|RL|LR)|graph\s*$|flowchart(?:-elk)?\b|classDiagram(?:-v2)?|stateDiagram(?:-v2)?|erDiagram|gantt|pie\b|gitGraph|mindmap|timeline|journey|quadrantChart|requirementDiagram|C4(?:Context|Container|Component|Dynamic|Deployment)|sankey(?:-beta)?|xychart(?:-beta)?|block(?:-beta)?|packet(?:-beta)?|kanban|architecture(?:-beta)?|radar(?:-beta)?|treemap(?:-beta)?)/;

/** Whether a fence is a Mermaid diagram: its info word says so, or (with none) its first real line starts one. */
export function isMermaid(info: string, text: string): boolean {
  if (info) return info.trim().toLowerCase() === "mermaid";
  // Skip %% comments, %%{init}%% and a --- front matter block before the diagram's keyword.
  const lines = text.split("\n").map((l) => l.trim());
  let i = 0;
  if (lines[0] === "---") for (i = 1; i < lines.length && lines[i] !== "---"; i++);
  for (; i < lines.length; i++) {
    const l = lines[i];
    if (!l || l === "---" || l.startsWith("%%")) continue;
    return MERMAID.test(l);
  }
  return false;
}

/** Each test: the language it names and the signs of it, strongest first. The first that matches wins. */
const SIGNS: [Lang, RegExp][] = [
  ["diff", /^(?:diff --git |@@ -\d+(?:,\d+)? \+\d+|--- a\/.*\n\+\+\+ b\/)/m],
  ["shell", /^#!\/(?:usr\/)?bin\/(?:env\s+)?(?:ba|z|da)?sh\b/],
  ["python", /^#!\/(?:usr\/)?bin\/(?:env\s+)?python/],
  ["dockerfile", /^FROM\s+[\w./:@-]+(?:\s+AS\s+\w+)?[ \t]*$[\s\S]*^(?:RUN|COPY|CMD|ENTRYPOINT|WORKDIR|ENV|ADD|EXPOSE)\s/m],
  ["html", /^\s*<(?:!DOCTYPE html|html|head|body|div|span|template|script|section|p|a|ul|table|form|button|img)\b[^>]*>/i],
  ["xml", /^\s*<\?xml\b|^\s*<([\w:-]+)(?:\s[^>]*)?>[\s\S]*<\/\1>\s*$/],
  ["swift", /^[ \t]*import[ \t]+(?:SwiftUI|Foundation|UIKit)\b|^[ \t]*(?:struct|class)[ \t]+\w+[ \t]*:[ \t]*View\b/m],
  ["go", /^package[ \t]+\w+[ \t]*$|^func[ \t]+(?:\([^)\n]*\)[ \t]*)?\w+\(|^import[ \t]+\([ \t]*$/m],
  ["cpp", /^[ \t]*#include[ \t]*<(?:iostream|vector|string|map|memory)>|\bstd::\w+|\bcout[ \t]*<</m],
  ["c", /^[ \t]*#include[ \t]*[<"][\w./]+\.h[>"]|^[ \t]*int[ \t]+main[ \t]*\(/m],
  ["csharp", /^[ \t]*using[ \t]+System\b|\bConsole\.Write(?:Line)?\(|^[ \t]*namespace[ \t]+[\w.]+[ \t]*[;{]?[ \t]*$/m],
  ["java", /^[ \t]*(?:public|private|protected)[ \t]+(?:static[ \t]+)?(?:final[ \t]+)?(?:class|interface|void|record)\b|\bSystem\.out\.print|^import[ \t]+java\./m],
  ["kotlin", /^[ \t]*fun[ \t]+\w+[ \t]*\(|^[ \t]*(?:data[ \t]+)?class[ \t]+\w+[ \t]*\([ \t]*val[ \t]/m],
  ["rust", /^[ \t]*(?:pub(?:\(crate\))?[ \t]+)?(?:fn|impl|trait|mod)[ \t]+\w+|^[ \t]*use[ \t]+\w+::|\blet[ \t]+mut[ \t]|#\[derive\(|\bprintln!\(/m],
  ["python", /^[ \t]*(?:from[ \t]+[\w.]+[ \t]+import[ \t]|import[ \t]+[\w.]+(?:[ \t]+as[ \t]+\w+)?(?:[ \t]*,[ \t]*[\w.]+)*[ \t]*$|def[ \t]+\w+[ \t]*\(|class[ \t]+\w+(?:\([^)\n]*\))?[ \t]*:|async[ \t]+def[ \t]|if[ \t]+__name__[ \t]*==|elif[ \t]|print\()/m],
  ["typescript", /^[ \t]*(?:export[ \t]+)?(?:interface|type)[ \t]+\w+(?:<[^>\n]*>)?[ \t]*(?:=|\{)|\b(?:const|let|var)[ \t]+\w+[ \t]*:[ \t]*[\w<>[\]| ]+=|\)[ \t]*:[ \t]*(?:string|number|boolean|void|Promise<)|\bas[ \t]+const\b/m],
  ["javascript", /^[ \t]*(?:import[ \t]+[^\n]*?[ \t]from[ \t]+["']|import[ \t]+["']|export[ \t]+(?:default|const|function|class)\b)|\brequire\(["']|\bconsole\.log\(|\b(?:const|let|var)[ \t]+\w+[ \t]*=|=>[ \t]*[{(]|\bfunction[ \t]*\w*[ \t]*\(|\bdocument\.\w+|\bawait[ \t]+fetch\(/m],
  ["ruby", /^[ \t]*(?:require[ \t]+["'][\w/]+["']|def[ \t]+\w+[?!]?[ \t]*$|puts[ \t])/m],
  ["sql", /^[ \t]*(?:SELECT\s[\s\S]+?\sFROM\s|INSERT\s+INTO\s|CREATE\s+(?:TABLE|INDEX|VIEW|UNIQUE\s+INDEX)\s|UPDATE\s+\w+\s+SET\s|DELETE\s+FROM\s|ALTER\s+TABLE\s|WITH\s+\w+\s+AS\s*\()/im],
  ["shell", /^[ \t]*(?:\$[ \t]+\S|(?:sudo[ \t]+)?(?:pip3?|npm|npx|pnpm|yarn|brew|apt(?:-get)?|curl|wget|git|cd|export|cargo|docker|kubectl|helm|go[ \t]+(?:install|run|get)|make|chmod|mkdir|uv|pipx|conda|gcloud|aws|vllm|python3?[ \t]+-m)[ \t])/m],
  ["css", /^[^\n{};]+\{\s*[\w-]+[ \t]*:[ \t]*[^;\n{}]+;/m],
  ["toml", /^[ \t]*\[{1,2}[\w.-]+\]{1,2}[ \t]*$[\s\S]*^[ \t]*[\w.-]+[ \t]*=[ \t]*\S/m],
];

/**
 * The language a block without an info word is most likely in, from its text alone; null when nothing is
 * clear (it is then drawn plain, as before). JSON is the one that is proven, by parsing it; the rest are signs.
 */
export function guessLang(text: string): Lang | null {
  const src = text.replace(/\r\n?/g, "\n").trim();
  if (!src) return null;
  if (/^[[{]/.test(src)) {
    try {
      JSON.parse(src);
      return "json";
    } catch {
      // Not JSON: a JS object, a TOML table or a list in brackets, tested below.
    }
  }
  for (const [lang, sign] of SIGNS) if (sign.test(src)) return lang;
  // YAML last: two or more "key: value" or "- item" lines and nothing that reads as code.
  const lines = src.split("\n").filter((l) => l.trim() && !l.trim().startsWith("#"));
  const yamlish = lines.filter((l) => /^\s*(?:- )?[\w.-]+:(?:\s|$)|^\s*- \S/.test(l)).length;
  if (lines.length >= 2 && yamlish / lines.length >= 0.8 && !/[;{}]\s*$/m.test(src)) return "yaml";
  return null;
}

/** What a fence is drawn as: its info word's language, else a guess from its text. */
export const fenceLang = (info: string, text: string): Lang | null => (info ? codeLang(info) : guessLang(text));
