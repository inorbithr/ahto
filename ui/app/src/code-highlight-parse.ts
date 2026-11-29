// Copied from eye (ui/app/src/code-highlight-parse.ts, 2026-11-23) for the ahto code browser (atlas/prd/0002-ahto-ui-code-browser.md).
// The heavy half of the highlighter (code-highlight.ts), copied on 2026-11-11 from the Mac app (iohr-mac
// origin/main src/lib/code-highlight-parse.ts and the matching cases of src/components/code-packs.ts): the
// CodeMirror language for a Lang, and @lezer/highlight cutting a text into pieces tagged with RULE_LOOK's ids.
// Only loaded by `import()` (code-highlight.ts loadLanguage), so no page pulls CodeMirror in up front.
import { Language, LanguageSupport, StreamLanguage, type StreamParser } from "@codemirror/language";
import type { Extension } from "@codemirror/state";
import { highlightCode, tagHighlighter, tags as t, type Tag } from "@lezer/highlight";
import { RULE_LOOK, type Lang, type Piece, type RuleId } from "./code-highlight.ts";

/** The Lezer tags each rule colours; the SQL designer's editor (views/query.tsx) colours with the same map. */
export const RULE_TAGS: Record<RuleId, Tag[]> = {
  keyword: [t.keyword, t.modifier, t.controlKeyword, t.operatorKeyword],
  string: [t.string, t.special(t.string), t.regexp],
  comment: [t.comment, t.lineComment, t.blockComment],
  number: [t.number, t.bool, t.null, t.atom],
  function: [t.function(t.variableName), t.function(t.propertyName), t.macroName],
  type: [t.typeName, t.className, t.tagName],
  property: [t.propertyName, t.attributeName],
  heading: [t.heading],
  link: [t.link, t.url],
  meta: [t.meta, t.processingInstruction, t.annotation],
  // What the legacy stream modes emit beyond the tags above.
  definition: [t.definition(t.variableName), t.function(t.definition(t.variableName))],
  standard: [t.standard(t.variableName), t.self],
  constant: [t.special(t.variableName), t.constant(t.variableName)],
  operator: [t.operator, t.definitionOperator],
  inserted: [t.inserted],
  deleted: [t.deleted, t.invalid],
};

const highlighter = tagHighlighter((Object.keys(RULE_TAGS) as RuleId[]).map((id) => ({ tag: RULE_TAGS[id], class: id })));

/** Names some legacy modes put in compound tokens ("property string" in pegjs, "header string" and "tw-…" in tiki,
 * "colon" and "indent" in pug). StreamLanguage resolves the legacy names only when they stand alone. */
const LEGACY_TOKENS: Record<string, Tag | readonly Tag[]> = {
  property: t.propertyName,
  header: t.heading,
  error: t.invalid,
  em: t.emphasis,
  "tw-listitem": t.list,
  "tw-box": t.content,
  "tw-deleted": t.deleted,
  "tw-underline": t.emphasis,
  colon: t.punctuation,
  indent: [],
};

/** A StreamLanguage for `p`. StreamLanguage throws when a mode returns 10 times without moving (ceylon's number rule
 * matches nothing after a `$` or `#`). Here a stuck mode skips one character instead, so one odd line never leaves a
 * whole file plain. */
const stream = <T,>(p: StreamParser<T>): Extension =>
  StreamLanguage.define({
    ...p,
    tokenTable: { ...LEGACY_TOKENS, ...p.tokenTable },
    token(s, st) {
      for (let i = 0; i < 9; i++) {
        const r = p.token(s, st);
        if (s.pos > s.start) return r;
      }
      s.next();
      return null;
    },
  });

/** The language extension for `f`. Rejects only if a chunk fails to load. */
async function packFor(f: Lang): Promise<Extension> {
  switch (f) {
    case "json":
      return (await import("@codemirror/lang-json")).json();
    case "markdown":
      return (await import("@codemirror/lang-markdown")).markdown();
    case "toml":
      return stream((await import("@codemirror/legacy-modes/mode/toml")).toml);
    case "yaml":
      return stream((await import("@codemirror/legacy-modes/mode/yaml")).yaml);
    case "shell":
      return stream(shell((await import("@codemirror/legacy-modes/mode/shell")).shell));
    case "rust":
      return stream((await import("@codemirror/legacy-modes/mode/rust")).rust);
    case "python":
      return stream((await import("@codemirror/legacy-modes/mode/python")).python);
    case "javascript":
      return stream((await import("@codemirror/legacy-modes/mode/javascript")).javascript);
    case "typescript":
      return stream((await import("@codemirror/legacy-modes/mode/javascript")).typescript);
    case "go":
      return stream((await import("@codemirror/legacy-modes/mode/go")).go);
    case "java":
      return stream((await import("@codemirror/legacy-modes/mode/clike")).java);
    case "c":
      return stream((await import("@codemirror/legacy-modes/mode/clike")).c);
    case "cpp":
      return stream((await import("@codemirror/legacy-modes/mode/clike")).cpp);
    case "csharp":
      return stream((await import("@codemirror/legacy-modes/mode/clike")).csharp);
    case "kotlin":
      return stream((await import("@codemirror/legacy-modes/mode/clike")).kotlin);
    case "scala":
      return stream((await import("@codemirror/legacy-modes/mode/clike")).scala);
    case "sql":
      return stream((await import("@codemirror/legacy-modes/mode/sql")).standardSQL);
    case "css":
      return stream((await import("@codemirror/legacy-modes/mode/css")).css);
    case "scss":
      return stream((await import("@codemirror/legacy-modes/mode/css")).sCSS);
    case "html":
      return stream((await import("@codemirror/legacy-modes/mode/xml")).html);
    case "xml":
      return stream((await import("@codemirror/legacy-modes/mode/xml")).xml);
    case "diff":
      return stream((await import("@codemirror/legacy-modes/mode/diff")).diff);
    case "dockerfile":
      return stream((await import("@codemirror/legacy-modes/mode/dockerfile")).dockerFile);
    case "ruby":
      return stream((await import("@codemirror/legacy-modes/mode/ruby")).ruby);
    case "swift":
      return stream((await import("@codemirror/legacy-modes/mode/swift")).swift);
    case "lua":
      return stream((await import("@codemirror/legacy-modes/mode/lua")).lua);
    case "nginx":
      return stream((await import("@codemirror/legacy-modes/mode/nginx")).nginx);
    case "protobuf":
      return stream((await import("@codemirror/legacy-modes/mode/protobuf")).protobuf);
    case "powershell":
      return stream((await import("@codemirror/legacy-modes/mode/powershell")).powerShell);
    case "gomod":
      return stream(GOMOD);
    case "gosum":
      return stream(GOSUM);
    case "makefile":
      return stream(makefile((await import("@codemirror/legacy-modes/mode/shell")).shell));
    case "gotmpl":
      return stream(goTemplate((await import("@codemirror/legacy-modes/mode/xml")).html));
    case "text":
      return stream(TEXT);
    case "asm":
      return stream((await import("@codemirror/legacy-modes/mode/gas")).gas);
    case "perl":
      return stream((await import("@codemirror/legacy-modes/mode/perl")).perl);
    case "haskell":
      return stream((await import("@codemirror/legacy-modes/mode/haskell")).haskell);
    case "clojure":
      return stream((await import("@codemirror/legacy-modes/mode/clojure")).clojure);
    case "erlang":
      return stream((await import("@codemirror/legacy-modes/mode/erlang")).erlang);
    case "groovy":
      return stream((await import("@codemirror/legacy-modes/mode/groovy")).groovy);
    case "julia":
      return stream((await import("@codemirror/legacy-modes/mode/julia")).julia);
    case "r":
      return stream((await import("@codemirror/legacy-modes/mode/r")).r);
    case "latex":
      return stream((await import("@codemirror/legacy-modes/mode/stex")).stex);
    case "vb":
      return stream((await import("@codemirror/legacy-modes/mode/vb")).vb);
    case "verilog":
      return stream((await import("@codemirror/legacy-modes/mode/verilog")).verilog);
    case "tcl":
      return stream((await import("@codemirror/legacy-modes/mode/tcl")).tcl);
    case "elm":
      return stream((await import("@codemirror/legacy-modes/mode/elm")).elm);
    case "d":
      return stream((await import("@codemirror/legacy-modes/mode/d")).d);
    case "pascal":
      return stream((await import("@codemirror/legacy-modes/mode/pascal")).pascal);
    case "fortran":
      return stream((await import("@codemirror/legacy-modes/mode/fortran")).fortran);
    case "sass":
      return stream((await import("@codemirror/legacy-modes/mode/sass")).sass);
    case "dart":
      return stream((await import("@codemirror/legacy-modes/mode/clike")).dart);
    case "objectivec":
      return stream((await import("@codemirror/legacy-modes/mode/clike")).objectiveC);
    case "ocaml":
      return stream((await import("@codemirror/legacy-modes/mode/mllike")).oCaml);
    case "fsharp":
      return stream((await import("@codemirror/legacy-modes/mode/mllike")).fSharp);
    case "properties":
      return stream((await import("@codemirror/legacy-modes/mode/properties")).properties);
    case "cmake":
      return stream((await import("@codemirror/legacy-modes/mode/cmake")).cmake);
    case "jinja":
      return stream((await import("@codemirror/legacy-modes/mode/jinja2")).jinja2);
    case "crystal":
      return stream((await import("@codemirror/legacy-modes/mode/crystal")).crystal);
    case "coffeescript":
      return stream((await import("@codemirror/legacy-modes/mode/coffeescript")).coffeeScript);
    case "scheme":
      return stream((await import("@codemirror/legacy-modes/mode/scheme")).scheme);
    case "lisp":
      return stream((await import("@codemirror/legacy-modes/mode/commonlisp")).commonLisp);
    // Added 2026-11-28 so every language the lake names gets colour (atlas/prd/0002, chunk 77).
    case "solidity":
      return stream(solidity((await import("@codemirror/legacy-modes/mode/clike")).clike));
    case "php":
      return stream(
        php(
          (await import("@codemirror/legacy-modes/mode/clike")).clike,
          (await import("@codemirror/legacy-modes/mode/xml")).html,
        ),
      );
    case "vim":
      return stream(VIM);
    case "code":
      return stream(CODE);
    case "glsl":
      return stream((await import("@codemirror/legacy-modes/mode/clike")).shader);
    case "nesc":
      return stream((await import("@codemirror/legacy-modes/mode/clike")).nesC);
    case "squirrel":
      return stream((await import("@codemirror/legacy-modes/mode/clike")).squirrel);
    case "ceylon":
      return stream((await import("@codemirror/legacy-modes/mode/clike")).ceylon);
    case "objectivecpp":
      return stream((await import("@codemirror/legacy-modes/mode/clike")).objectiveCpp);
    case "mysql":
      return stream((await import("@codemirror/legacy-modes/mode/sql")).mySQL);
    case "pgsql":
      return stream((await import("@codemirror/legacy-modes/mode/sql")).pgSQL);
    case "plsql":
      return stream((await import("@codemirror/legacy-modes/mode/sql")).plSQL);
    case "tsql":
      return stream((await import("@codemirror/legacy-modes/mode/sql")).msSQL);
    case "cassandra":
      return stream((await import("@codemirror/legacy-modes/mode/sql")).cassandra);
    case "hive":
      return stream((await import("@codemirror/legacy-modes/mode/sql")).hive);
    case "sparksql":
      return stream((await import("@codemirror/legacy-modes/mode/sql")).sparkSQL);
    case "vhdl":
      return stream((await import("@codemirror/legacy-modes/mode/vhdl")).vhdl);
    case "octave":
      return stream((await import("@codemirror/legacy-modes/mode/octave")).octave);
    case "haxe":
      return stream((await import("@codemirror/legacy-modes/mode/haxe")).haxe);
    case "hxml":
      return stream((await import("@codemirror/legacy-modes/mode/haxe")).hxml);
    case "pug":
      return stream((await import("@codemirror/legacy-modes/mode/pug")).pug);
    case "puppet":
      return stream((await import("@codemirror/legacy-modes/mode/puppet")).puppet);
    case "stylus":
      return stream((await import("@codemirror/legacy-modes/mode/stylus")).stylus);
    case "sparql":
      return stream((await import("@codemirror/legacy-modes/mode/sparql")).sparql);
    case "cypher":
      return stream((await import("@codemirror/legacy-modes/mode/cypher")).cypher);
    case "gherkin":
      return stream((await import("@codemirror/legacy-modes/mode/gherkin")).gherkin);
    case "smalltalk":
      return stream((await import("@codemirror/legacy-modes/mode/smalltalk")).smalltalk);
    case "cobol":
      return stream((await import("@codemirror/legacy-modes/mode/cobol")).cobol);
    case "troff":
      return stream((await import("@codemirror/legacy-modes/mode/troff")).troff);
    case "webidl":
      return stream((await import("@codemirror/legacy-modes/mode/webidl")).webIDL);
    case "idl":
      return stream((await import("@codemirror/legacy-modes/mode/idl")).idl);
    case "wast":
      return stream((await import("@codemirror/legacy-modes/mode/wast")).wast);
    case "z80":
      return stream((await import("@codemirror/legacy-modes/mode/z80")).z80);
    case "nsis":
      return stream((await import("@codemirror/legacy-modes/mode/nsis")).nsis);
    case "mathematica":
      return stream((await import("@codemirror/legacy-modes/mode/mathematica")).mathematica);
    case "livescript":
      return stream((await import("@codemirror/legacy-modes/mode/livescript")).liveScript);
    case "sas":
      return stream((await import("@codemirror/legacy-modes/mode/sas")).sas);
    case "eiffel":
      return stream((await import("@codemirror/legacy-modes/mode/eiffel")).eiffel);
    case "forth":
      return stream((await import("@codemirror/legacy-modes/mode/forth")).forth);
    case "ebnf":
      return stream((await import("@codemirror/legacy-modes/mode/ebnf")).ebnf);
    case "http":
      return stream((await import("@codemirror/legacy-modes/mode/http")).http);
    case "xquery":
      return stream((await import("@codemirror/legacy-modes/mode/xquery")).xQuery);
    case "velocity":
      return stream((await import("@codemirror/legacy-modes/mode/velocity")).velocity);
    case "vbscript":
      return stream((await import("@codemirror/legacy-modes/mode/vbscript")).vbScript);
    case "apl":
      return stream((await import("@codemirror/legacy-modes/mode/apl")).apl);
    case "brainfuck":
      return stream((await import("@codemirror/legacy-modes/mode/brainfuck")).brainfuck);
    case "dylan":
      return stream((await import("@codemirror/legacy-modes/mode/dylan")).dylan);
    case "ecl":
      return stream((await import("@codemirror/legacy-modes/mode/ecl")).ecl);
    case "factor":
      return stream((await import("@codemirror/legacy-modes/mode/factor")).factor);
    case "fcl":
      return stream((await import("@codemirror/legacy-modes/mode/fcl")).fcl);
    case "mumps":
      return stream((await import("@codemirror/legacy-modes/mode/mumps")).mumps);
    case "mirc":
      return stream((await import("@codemirror/legacy-modes/mode/mirc")).mirc);
    case "modelica":
      return stream((await import("@codemirror/legacy-modes/mode/modelica")).modelica);
    case "mscgen":
      return stream((await import("@codemirror/legacy-modes/mode/mscgen")).mscgen);
    case "turtle":
      return stream((await import("@codemirror/legacy-modes/mode/turtle")).turtle);
    case "ntriples":
      return stream((await import("@codemirror/legacy-modes/mode/ntriples")).ntriples);
    case "oz":
      return stream((await import("@codemirror/legacy-modes/mode/oz")).oz);
    case "pegjs":
      return stream((await import("@codemirror/legacy-modes/mode/pegjs")).pegjs);
    case "pig":
      return stream((await import("@codemirror/legacy-modes/mode/pig")).pig);
    case "q":
      return stream((await import("@codemirror/legacy-modes/mode/q")).q);
    case "rpmspec":
      return stream((await import("@codemirror/legacy-modes/mode/rpm")).rpmSpec);
    case "rpmchanges":
      return stream((await import("@codemirror/legacy-modes/mode/rpm")).rpmChanges);
    case "sieve":
      return stream((await import("@codemirror/legacy-modes/mode/sieve")).sieve);
    case "solr":
      return stream((await import("@codemirror/legacy-modes/mode/solr")).solr);
    case "tiddlywiki":
      return stream((await import("@codemirror/legacy-modes/mode/tiddlywiki")).tiddlyWiki);
    case "tiki":
      return stream((await import("@codemirror/legacy-modes/mode/tiki")).tiki);
    case "textile":
      return stream((await import("@codemirror/legacy-modes/mode/textile")).textile);
    case "ttcn":
      return stream((await import("@codemirror/legacy-modes/mode/ttcn")).ttcn);
    case "ttcncfg":
      return stream((await import("@codemirror/legacy-modes/mode/ttcn-cfg")).ttcnCfg);
    case "yacas":
      return stream((await import("@codemirror/legacy-modes/mode/yacas")).yacas);
    case "asterisk":
      return stream((await import("@codemirror/legacy-modes/mode/asterisk")).asterisk);
    case "dtd":
      return stream((await import("@codemirror/legacy-modes/mode/dtd")).dtd);
    case "asn1":
      return stream((await import("@codemirror/legacy-modes/mode/asn1")).asn1({}));
    case "mbox":
      return stream((await import("@codemirror/legacy-modes/mode/mbox")).mbox);
    case "spreadsheet":
      return stream((await import("@codemirror/legacy-modes/mode/spreadsheet")).spreadsheet);
    case "asciiarmor":
      return stream((await import("@codemirror/legacy-modes/mode/asciiarmor")).asciiArmor);
  }
}

// ── ahto's own small parsers (2026-11-23) ──────────────────────────────────────────────────────────────────
// Stream parsers return the legacy token names StreamLanguage maps to Lezer tags: keyword, string, number,
// comment, def, variable-2, meta, link, header, atom, operator, bracket.

/** A version like v1.2.3, v0.0.0-20240101-abcdef or a Go version 1.22.0. */
const VERSION = /^v?\d+(\.\d+)*([-+][\w.+-]*)?(\/go\.mod)?/;

/** go.mod and go.work: the directives as keywords, module paths as definitions, versions as numbers. */
const GOMOD: StreamParser<{ start: boolean }> = {
  name: "gomod",
  startState: () => ({ start: true }),
  token(s, st) {
    if (s.sol()) st.start = true;
    if (s.eatSpace()) return null;
    if (s.match("//")) {
      s.skipToEnd();
      return "comment";
    }
    const first = st.start;
    st.start = false;
    if (first && s.match(/^(module|go|toolchain|require|replace|exclude|retract|use|godebug|tool|ignore)\b/))
      return "keyword";
    if (s.match(/^[()]/)) return "bracket";
    if (s.match("=>")) return "operator";
    if (s.match(VERSION)) return "number";
    if (s.match(/^"([^"\\]|\\.)*"?/) || s.match(/^`[^`]*`?/)) return "string";
    if (s.match(/^[\w.~/-]+/)) return "def";
    s.next();
    return null;
  },
};

/** go.sum: path, version and the h1: hash. */
const GOSUM: StreamParser<{ col: number }> = {
  name: "gosum",
  startState: () => ({ col: 0 }),
  token(s, st) {
    if (s.sol()) st.col = 0;
    if (s.eatSpace()) return null;
    const col = st.col++;
    if (s.match(/^\S+/)) return col === 0 ? "def" : col === 1 ? "number" : "string";
    s.next();
    return null;
  },
};

/** A Makefile: targets as definitions, variables as properties, directives as keywords, recipes as shell. */
function makefile<T>(sh: StreamParser<T>): StreamParser<{ recipe: boolean; sh: T }> {
  return {
    name: "makefile",
    startState: () => ({ recipe: false, sh: sh.startState!(2) }),
    copyState: (st) => ({ recipe: st.recipe, sh: sh.copyState ? sh.copyState(st.sh) : { ...st.sh } }),
    token(s, st) {
      if (s.sol()) {
        st.recipe = s.peek() === "\t";
        if (st.recipe) st.sh = sh.startState!(2);
      }
      if (st.recipe) {
        if (s.match(/^\$[({][\w.-]+[)}]/) || s.match(/^\$[@<^?*%]/)) return "variable-2";
        return sh.token(s, st.sh);
      }
      if (s.eatSpace()) return null;
      if (s.match("#")) {
        s.skipToEnd();
        return "comment";
      }
      if (s.sol() && s.match(/^(-?include|ifeq|ifneq|ifdef|ifndef|else|endif|define|endef|export|unexport|override|vpath)\b/))
        return "keyword";
      if (s.sol() && s.match(/^[\w.%/$(){}-]+(?=\s*::?(?!=))/)) return "def";
      if (s.sol() && s.match(/^[\w.-]+(?=\s*(\?|:|\+|!)?=)/)) return "propertyName";
      if (s.match(/^\$[({][\w.-]+[)}]/) || s.match(/^\$[@<^?*%]/)) return "variable-2";
      if (s.match(/^\$\((\w+)/)) return "builtin";
      if (s.match(/^(::?=|\?=|\+=|!=|=|::?)/)) return "operator";
      if (s.match(/^"([^"\\]|\\.)*"?/) || s.match(/^'[^']*'?/)) return "string";
      s.next();
      return null;
    },
  };
}

const SH_KEYWORD = /^(if|then|else|elif|fi|for|while|until|do|done|case|esac|in|function|select|return|exit|export|local|readonly|unset|set|source|\.)(?![\w./~@:+-])/;
/** Words after which the next word is still a command: `sudo ahto`, `env X=1 go run`, `time make`. */
const SH_PREFIX = /^(sudo|env|time|exec|nohup|xargs|command|builtin|watch|then|else|do|if|while|until|!)$/;

/** A shell script or a terminal session (2026-11-26). The legacy mode colours strings and comments but leaves
 *  most commands plain: it knows a fixed list of about seventy. This one knows where a command stands (a line's
 *  start, after |, &&, ||, ;, $( and a `$ ` prompt) and colours it as a function, whatever its name, with
 *  flags as properties, $VAR as constants, NAME= as definitions, operators and URLs. Strings, heredocs and
 *  comments still come from the legacy mode, which keeps its own state for them. */
function shell<T>(sh: StreamParser<T>): StreamParser<{ cmd: boolean; cont: boolean; assign: boolean; sh: T }> {
  const open = (st: T) => ((st as { tokens?: unknown[] }).tokens?.length ?? 0) > 0;
  return {
    name: "shell",
    startState: () => ({ cmd: true, cont: false, assign: false, sh: sh.startState!(2) }),
    copyState: (st) => ({ ...st, sh: sh.copyState ? sh.copyState(st.sh) : { ...st.sh } }),
    token(s, st) {
      // Inside a string, a heredoc or a $( … ) the legacy mode owns the text.
      if (open(st.sh)) return sh.token(s, st.sh);
      if (s.sol()) {
        st.cmd = !st.cont;
        st.cont = false;
        st.assign = false;
        if (s.match(/^\s*[$%>❯]\s(?=\S)/)) return "meta";
      }
      if (s.eatSpace()) {
        st.assign = false;
        return null;
      }
      if (s.match(/^\\$/)) {
        st.cont = true;
        return "operator";
      }
      if (s.match(/^\\./)) return null;
      if (s.match(/^(&&|\|\||\|&?|;;?|&(?!>)|\$\(|`|\(|\{(?=\s))/)) {
        st.cmd = true;
        return "operator";
      }
      if (s.match(/^(\d*>>?&?\d*|<<<|<|\)|\}(?=\s|;|$))/)) return "operator";
      if (s.match(/^\$(\{[^}\s]*\}?|[A-Za-z_]\w*|[0-9@#?*!$-])/)) {
        st.cmd = false;
        return "variable-2";
      }
      if (s.match(/^(https?|ftp|wss?):\/\/[^\s'"`)<>]+/)) {
        st.cmd = false;
        return "link";
      }
      if (st.cmd && s.match(/^[A-Za-z_]\w*\+?=/)) {
        st.assign = true;
        return "def";
      }
      if (st.assign && s.match(/^[^\s'"`$\\;|&<>()]+/)) return "string";
      if (st.cmd && s.match(SH_KEYWORD)) return "keyword";
      if (st.cmd && s.match(/^[\w./~@:+%^,-][\w./~@:+%^,=-]*/)) {
        st.cmd = SH_PREFIX.test(s.current());
        return st.cmd ? "keyword" : "variableName.function";
      }
      if (s.match(/^--?[A-Za-z0-9][\w.-]*/)) return "attribute";
      if (s.match(/^\d+(\.\d+)*(?![\w./:-])/)) return "number";
      if (s.match(/^[\w./~@:+%^,=-]+/)) return null;
      const style = sh.token(s, st.sh);
      if (style !== "comment") st.cmd = false;
      return style;
    },
  };
}

const TMPL_KEYWORD =/^(if|else|end|range|with|define|template|block|break|continue|nil|true|false|and|or|not|len|index|slice|print|printf|println|html|js|urlquery|call|eq|ne|lt|le|gt|ge)\b/;

/** A Go template (text/template or html/template): {{ actions }} coloured, the text around them as HTML. The
 *  outer parser sees a line cut at the next {{, the way CodeMirror 5's multiplex mode did. */
function goTemplate<T>(outer: StreamParser<T>): StreamParser<{ inAction: boolean; html: T }> {
  return {
    name: "gotmpl",
    startState: () => ({ inAction: false, html: outer.startState!(2) }),
    copyState: (st) => ({ inAction: st.inAction, html: outer.copyState ? outer.copyState(st.html) : { ...st.html } }),
    token(s, st) {
      if (!st.inAction) {
        if (s.match("{{")) {
          st.inAction = true;
          s.match("-");
          return "meta";
        }
        const at = s.string.indexOf("{{", s.pos);
        if (at < 0) return outer.token(s, st.html);
        const whole = s.string;
        s.string = whole.slice(0, at);
        try {
          return outer.token(s, st.html);
        } finally {
          s.string = whole;
        }
      }
      if (s.match(/^-?}}/)) {
        st.inAction = false;
        return "meta";
      }
      if (s.eatSpace()) return null;
      if (s.match("/*")) {
        if (!s.skipTo("*/")) s.skipToEnd();
        else s.match("*/");
        return "comment";
      }
      if (s.match(TMPL_KEYWORD)) return "keyword";
      if (s.match(/^"([^"\\]|\\.)*"?/) || s.match(/^`[^`]*`?/)) return "string";
      if (s.match(/^\$[\w]*/)) return "variable-2";
      if (s.match(/^\.[\w.]*/)) return "propertyName";
      if (s.match(/^-?\d+(\.\d+)?/)) return "number";
      if (s.match(/^(:=|=|\|)/)) return "operator";
      if (s.match(/^\w+/)) return "variable";
      s.next();
      return null;
    },
  };
}

// ── Languages CodeMirror has no mode for (2026-11-28) ─────────────────────────────────────────────────────

type Clike = typeof import("@codemirror/legacy-modes/mode/clike").clike;

const words = (s: string): Record<string, true> => Object.fromEntries(s.split(/\s+/).filter(Boolean).map((w) => [w, true]));

const SOL_SIZES = Array.from({ length: 32 }, (_, i) => `int${(i + 1) * 8} uint${(i + 1) * 8} bytes${i + 1}`).join(" ");

/** Solidity, on CodeMirror's C-like engine: contracts and their visibility words, the sized integer and bytes
 *  types, the global objects (msg, block, tx, abi) and the ether and time units. */
function solidity(clike: Clike): StreamParser<unknown> {
  return clike({
    name: "solidity",
    keywords: words(`pragma solidity import as from contract interface library abstract is using for function modifier
      event error struct enum mapping constructor fallback receive returns return if else while do break continue
      throw emit try catch revert require assert new delete public private internal external pure view payable
      constant immutable override virtual memory storage calldata transient indexed anonymous unchecked assembly
      let type global`),
    types: words(`address bool string bytes byte int uint fixed ufixed ${SOL_SIZES}`),
    builtin: words(`msg block tx abi this super selfdestruct keccak256 sha256 ripemd160 ecrecover addmod mulmod gasleft
      blockhash blobhash`),
    atoms: words("true false wei gwei ether seconds minutes hours days weeks"),
    blockKeywords: words("contract interface library function modifier struct enum if else for while do try catch assembly unchecked"),
    defKeywords: words("contract interface library function modifier event error struct enum"),
  } as Parameters<Clike>[0]) as StreamParser<unknown>;
}

const PHP_KEYWORDS = `abstract and array as break callable case catch class clone const continue declare default do echo else
  elseif empty enddeclare endfor endforeach endif endswitch endwhile enum extends final finally fn for foreach function
  global goto if implements include include_once instanceof insteadof interface isset list match namespace new or print
  private protected public readonly require require_once return static switch throw trait try unset use var while xor
  yield die exit`;

/** PHP: the code between <?php (or <?=) and ?> on CodeMirror's C-like engine ($variables, # comments), the
 *  text around it as HTML. Each parser sees the line cut at the next switch, the way goTemplate does. */
function php<T>(clike: Clike, outer: StreamParser<T>): StreamParser<{ inCode: boolean; html: T; code: unknown }> {
  const code = clike({
    name: "php",
    keywords: words(PHP_KEYWORDS),
    types: words("int float bool string object mixed void never null iterable self parent"),
    atoms: words("true false null TRUE FALSE NULL __CLASS__ __DIR__ __FILE__ __FUNCTION__ __LINE__ __METHOD__ __NAMESPACE__ __TRAIT__"),
    builtin: words("array_map array_filter count strlen str_replace sprintf printf implode explode isset json_encode json_decode"),
    blockKeywords: words("catch do else elseif for foreach if switch try while match"),
    defKeywords: words("class enum function interface namespace trait"),
    multiLineStrings: true,
    hooks: {
      $: (s: { eatWhile(re: RegExp): boolean }) => (s.eatWhile(/[\w$]/), "variable-2"),
      "#": (s: { peek(): string | undefined; skipToEnd(): void }) => {
        if (s.peek() === "[") return "meta";
        s.skipToEnd();
        return "comment";
      },
    },
  } as Parameters<Clike>[0]) as StreamParser<unknown>;
  const inner = (s: Parameters<StreamParser<unknown>["token"]>[0], p: StreamParser<unknown>, st: unknown, stop: string) => {
    const at = s.string.indexOf(stop, s.pos);
    if (at < 0) return p.token(s, st);
    const whole = s.string;
    s.string = whole.slice(0, at);
    try {
      return p.token(s, st);
    } finally {
      s.string = whole;
    }
  };
  return {
    name: "php",
    startState: (u) => ({ inCode: false, html: outer.startState!(u), code: code.startState!(u) }),
    copyState: (st) => ({
      inCode: st.inCode,
      html: outer.copyState ? outer.copyState(st.html) : { ...st.html },
      code: code.copyState ? code.copyState(st.code) : { ...(st.code as object) },
    }),
    token(s, st) {
      if (!st.inCode) {
        if (s.match(/^<\?(php\b|=)?/)) {
          st.inCode = true;
          return "meta";
        }
        return inner(s, outer as StreamParser<unknown>, st.html, "<?");
      }
      if (s.match("?>")) {
        st.inCode = false;
        return "meta";
      }
      return inner(s, code, st.code, "?>");
    },
    blankLine: (st, u) => {
      if (st.inCode) code.blankLine?.(st.code, u);
    },
  };
}

const VIM_KEYWORD = /^(function|endfunction|func?|endf|if|else|elseif|endif|for|endfor|in|while|endwhile|try|catch|finally|endtry|return|let|unlet|const|var|def|enddef|set|setlocal|setglobal|call|execute|exe|autocmd|au|augroup|aug|command|com|syntax|syn|highlight|hi|source|so|runtime|echo|echom|echomsg|echoerr|silent|normal|norm|finish|break|continue|throw|filetype|map|nmap|vmap|xmap|imap|omap|cmap|noremap|nnoremap|vnoremap|xnoremap|inoremap|onoremap|cnoremap|unmap|abbreviate|ab|vim9script|import|export|packadd|colorscheme|abort|range|dict|closure)(?![\w#:])/;

/** Vim script (.vim, .vimrc): a line starting with " is a comment, scoped variables (g:, s:, l:, a:, v:, b:, w:, t:)
 *  and &options are names, <Key> notation is a constant. */
const VIM: StreamParser<null> = {
  name: "vim",
  startState: () => null,
  token(s) {
    if (s.sol() && s.match(/^\s*("|#\s|#$).*$/)) return "comment";
    if (s.eatSpace()) return null;
    if (s.match(/^"([^"\\]|\\.)*"/) || s.match(/^'([^']|'')*'/)) return "string";
    if (s.peek() === '"') {
      s.skipToEnd();
      return "comment";
    }
    if (s.match(/^[gslavbwt]:[\w#.]*/)) return "variable-2";
    if (s.match(/^&(l:|g:)?\w+/)) return "propertyName";
    if (s.match(/^<[\w-]+>/)) return "atom";
    if (s.match(/^(0x[\da-f]+|\d+(\.\d+)?)/i)) return "number";
    if (s.match(VIM_KEYWORD)) return "keyword";
    if (s.match(/^[\w#]+(?=\()/)) return "variableName.function";
    if (s.match(/^[\w#]+/)) return null;
    if (s.match(/^(==[#?]?|!=[#?]?|=~|!~|\.\.|[-+*/%.=<>!|&])/)) return "operator";
    s.next();
    return null;
  },
};

const CODE_KEYWORD = new RegExp(
  "^(" +
    [
      "abstract as async await begin break case catch class const continue def default defer del delete do done elif",
      "else elsif end enum except export extends extern final finally fn for foreach from fun func function go goto if",
      "impl implements import in include instanceof interface is lambda let local loop macro match mod module mut",
      "namespace new not of or and override package pass private proc protected pub public raise readonly record",
      "require return select self static struct super switch then this throw throws trait try type typedef typeof union",
      "unless until use using val var virtual void when where while with yield",
      "digraph graph subgraph node edge strict",
    ]
      .join(" ")
      .split(" ")
      .join("|") +
    ")(?![\\w$])",
);

/** The fallback for a language CodeMirror has no mode for (Nix, Zig, Dart's cousins, Graphviz dot, a
 *  config dialect): strings, numbers, the common comment forms (//, /* *\/, # after a space) and the keywords
 *  most languages share. It never treats -- as a comment, so an operator is not mistaken for one. */
const CODE: StreamParser<{ block: string | null }> = {
  name: "code",
  startState: () => ({ block: null }),
  copyState: (st) => ({ ...st }),
  token(s, st) {
    if (st.block) {
      const end = st.block === "comment" ? "*/" : st.block;
      if (s.skipTo(end)) {
        s.match(end);
        const was = st.block;
        st.block = null;
        return was === "comment" ? "comment" : "string";
      }
      s.skipToEnd();
      return st.block === "comment" ? "comment" : "string";
    }
    if (s.sol() && s.match(/^\s*#\s*(include|define|undef|if|ifdef|ifndef|elif|else|endif|pragma|error|warning|import|line)\b.*/))
      return "meta";
    if (s.eatSpace()) return null;
    if (s.match("/*")) {
      st.block = "comment";
      return CODE.token(s, st);
    }
    if (s.match("//")) {
      s.skipToEnd();
      return "comment";
    }
    if (s.peek() === "#" && (s.pos === 0 || /\s/.test(s.string.charAt(s.pos - 1))) && !s.match(/^#[[!{(]/, false)) {
      s.skipToEnd();
      return "comment";
    }
    for (const q of ['"""', "'''"])
      if (s.match(q)) {
        st.block = q;
        return CODE.token(s, st);
      }
    if (s.match(/^"([^"\\]|\\.)*"?/) || s.match(/^'([^'\\]|\\.)*'/) || s.match(/^`([^`\\]|\\.)*`?/)) return "string";
    if (s.match(/^(0x[\da-f_]+|0b[01_]+|0o[0-7_]+|\d[\d_]*(\.\d[\d_]*)?(e[-+]?\d+)?)[a-z]*\b/i)) return "number";
    if (s.match(/^(true|false|null|nil|none|None|True|False|undefined)(?![\w$])/)) return "atom";
    if (s.match(CODE_KEYWORD)) return "keyword";
    if (s.match(/^@[\w.]+/)) return "meta";
    if (s.match(/^[A-Za-z_$][\w$]*(?=\s*\()/)) return "variableName.function";
    if (s.match(/^[A-Z][\w$]*/)) return "type";
    if (s.match(/^[A-Za-z_$][\w$]*/)) return null;
    if (s.match(/^[-+*/%=<>!&|^~?:]+/)) return "operator";
    s.next();
    return null;
  },
};

/** Plain text (LICENSE, PATENTS, notes): links, e-mail addresses, years and numbers, quotes and the lines that
 *  read as headings (all capitals, or underlined with === or ---). */
const TEXT: StreamParser<null> = {
  name: "text",
  startState: () => null,
  token(s) {
    if (s.sol() && s.match(/^\s*([=\-~*#]{3,})\s*$/)) return "comment";
    // A short all-capitals line is a heading; the long ones (a licence's disclaimer) are just shouting.
    if (s.sol() && s.match(/^\s*[A-Z][A-Z0-9 ,.'&()/-]{3,40}:?\s*$/)) return "header";
    if (s.sol() && s.match(/^\s*#+\s.*$/)) return "header";
    if (s.match(/^(https?|ftp):\/\/[^\s<>()"']+[^\s<>()"'.,;:]/) || s.match(/^www\.[^\s<>()"']+[^\s<>()"'.,;:]/))
      return "link";
    if (s.match(/^[\w.+-]+@[\w-]+(\.[\w-]+)+/)) return "link";
    if (s.match(/^"[^"\n]{1,200}"/) || s.match(/^“[^”\n]{1,200}”/)) return "string";
    if (s.match(/^\(c\)|^©/i)) return "atom";
    if (s.match(/^\d+([.,]\d+)*\b/)) return "number";
    if (s.match(/^[A-Za-z_][\w'-]*/)) return null;
    s.next();
    return null;
  },
};

function languageIn(ext: Extension): Language | null {
  if (ext instanceof Language) return ext;
  if (ext instanceof LanguageSupport) return ext.language;
  return null;
}

/** `f`'s parser, or null when its pack has none or fails to load. */
export const languageOf = (f: Lang): Promise<Language | null> => packFor(f).then(languageIn, () => null);

/** `src` (newlines already normalised) as lines of pieces, parsed with `lang`. */
export function cut(src: string, lang: Language): Piece[][] {
  const out: Piece[][] = [];
  let line: Piece[] = [];
  highlightCode(
    src,
    lang.parser.parse(src),
    highlighter,
    (s, cls) => {
      const rule = cls.split(" ")[0] as RuleId;
      line.push(rule in RULE_LOOK ? { s, rule } : { s });
    },
    () => {
      out.push(line);
      line = [];
    },
  );
  out.push(line);
  return out;
}
