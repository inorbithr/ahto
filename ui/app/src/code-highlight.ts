// Copied from eye (ui/app/src/code-highlight.ts, 2026-11-23) for the ahto code browser (atlas/prd/0002-ahto-ui-code-browser.md).
// The one code highlighter in eye, copied on 2026-11-11 from the Mac app (iohr-mac origin/main
// src/lib/code-highlight.ts, code-editor.ts TAG_COLORS and editor-theme.ts SYNTAX_SOURCE). A CodeMirror 6
// language parses the text and @lezer/highlight cuts it into pieces, each drawn in a syntax colour made from
// the SDK frame's tone tokens, so light and dark repaint it at once. This half is light: the parser half
// (code-highlight-parse.ts) and each language load on first use, so a view draws plain text first and
// coloured once `loadLanguage` resolves. Differences from the Mac: only the languages eye shows, no
// editor palette (`--ed-*`), `meta` is teal because amber is never a text colour, and numbers, constants and
// TOML section headers are violet because red means a failure: only a diff's removed lines are red.
// Since 2026-11-17 (ADR 0003) it also colours the languages pages in Discover show most, and `guessLang`
// names the language of a block that came without one, so a crawled page's code is coloured too.

/** The languages eye colours. */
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
] as const;
export type Lang = (typeof LANGS)[number];

/** The syntax tags, each from an SDK frame token; property and operator are blended so they read apart. */
const tone = (t: string) => `var(--${t})`;
const blend = (t: string, other: string, share: number) => `color-mix(in oklch, var(--${t}) ${100 - share * 100}%, var(--${other}))`;
export const TAG_COLORS = {
  keyword: tone("tone-violet"),
  string: tone("tone-green"),
  comment: tone("muted-foreground"),
  number: tone("tone-violet"),
  constant: tone("tone-violet"),
  function: tone("tone-blue"),
  type: tone("tone-teal"),
  property: blend("tone-blue", "foreground", 0.4),
  meta: tone("tone-teal"),
  operator: blend("foreground", "muted-foreground", 0.45),
  variable: tone("foreground"),
  removed: tone("tone-red"),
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
  // ahto, 2026-11-23: the names and extensions a repository holds beyond eye's fences.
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

/** The language a repository file is coloured in: its own (codeLang), else plain text with its links, numbers
 *  and quotes picked out, so every file in the code browser has colour (ahto, 2026-11-23). */
export const fileLang = (name: string | undefined): Lang => codeLang(name) ?? "text";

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

/** Past this the text is drawn plain: a parse should never hold a page up. */
const MAX_CHARS = 200_000;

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

/** Each fenced block of a Markdown text: its info word and its text (the walk markdown.tsx `blocks` does). */
export function* fences(text: string): Generator<{ info: string; body: string }> {
  const lines = text.split("\n");
  for (let i = 0; i < lines.length; i++) {
    const m = /^ {0,3}(`{3,}|~{3,})\s*([^\s`]*)/.exec(lines[i]);
    if (!m) continue;
    const body: string[] = [];
    const close = new RegExp(`^ {0,3}${m[1][0]}{${m[1].length},}\\s*$`);
    for (i++; i < lines.length && !close.test(lines[i]); i++) body.push(lines[i]);
    yield { info: m[2], body: body.join("\n") };
  }
}

/** The fence languages a Markdown text uses (named or guessed), to load before it is drawn. */
export function fenceLangs(text: string): Lang[] {
  const out = new Set<Lang>();
  for (const f of fences(text)) {
    const l = isMermaid(f.info, f.body) ? null : fenceLang(f.info, f.body);
    if (l) out.add(l);
  }
  return [...out];
}

/** Whether a Markdown text holds a Mermaid diagram, so `Markdown` loads Mermaid only when it does. */
export function hasMermaid(text: string): boolean {
  for (const f of fences(text)) if (isMermaid(f.info, f.body)) return true;
  return false;
}
