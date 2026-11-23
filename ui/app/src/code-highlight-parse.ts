// Copied from eye (ui/app/src/code-highlight-parse.ts, 2026-11-23) for the ahto code browser (atlas/prd/0002-ahto-ui-code-browser.md).
// The heavy half of the highlighter (code-highlight.ts), copied on 2026-11-11 from the Mac app (iohr-mac
// origin/main src/lib/code-highlight-parse.ts and the matching cases of src/components/code-packs.ts): the
// CodeMirror language for a Lang, and @lezer/highlight cutting a text into pieces tagged with RULE_LOOK's ids.
// Only loaded by `import()` (code-highlight.ts loadLanguage), so no page pulls CodeMirror in up front.
import { Language, LanguageSupport, StreamLanguage, type StreamParser } from "@codemirror/language";
import type { Extension } from "@codemirror/state";
import { highlightCode, tagHighlighter, tags as t, type Tag } from "@lezer/highlight";
import { RULE_LOOK, type Lang, type Piece, type RuleId } from "./code-highlight.ts";

/** The Lezer tags each rule colours. */
const RULE_TAGS: Record<RuleId, Tag[]> = {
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
      return stream((await import("@codemirror/legacy-modes/mode/shell")).shell);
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
  }
}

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
