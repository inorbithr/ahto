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

const stream = <T,>(p: StreamParser<T>): Extension => StreamLanguage.define(p);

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
