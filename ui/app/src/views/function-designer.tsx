// The function designer (atlas/prd/0002-ahto-ui-code-browser.md, chunk 72): `#/functions/design-your-own`.
// A form that writes a function.yaml and a main.go to start from, checked as the server checks a manifest on Add
// (functions.ts, manifestProblems), with the steps from the form to a function the lake can call. Nothing here is
// sent anywhere: the files are copied or saved, built on the reader's machine and added on the Functions page.
// Written for ahto on 2026-11-26.
import { cn } from "@inorbithr/ui/frame/cn";
import { ArrowLeft, Download, Plus, X } from "lucide-react";
import { useState, type ReactNode } from "react";
import { RPC } from "../api.ts";
import {
  CALL_OP,
  callBody,
  COLUMN_TYPES,
  DEADLINE_CHOICES,
  GRANT_WORDS,
  goStarter,
  idColumn,
  inputBatch,
  manifestProblems,
  manifestYaml,
  MEMORY_CHOICES,
  starterSpec,
  TRIGGER_WORDS,
  type ColumnWord,
  type GrantWord,
  type ManifestSpec,
  type TriggerWord,
} from "../functions.ts";
import { Markdown } from "../markdown.tsx";
import { ReadOnly, useAllowed } from "../notifications.tsx";
import { CopyButton, EYEBROW, Seg } from "../parts.tsx";
import { fenced, RequestCode } from "./docs-api.tsx";
import { BTN, BTN_PRI, CARD, FIELD_LG } from "./lake.tsx";

/** The designer's address under `#/functions/`. A function's name never has a dash, so it cannot clash. */
export const DESIGN_NAME = "design-your-own";

/** What each trigger means for the rows a function gets. The lake runs them when called for now. */
const TRIGGER_ABOUT: Record<TriggerWord, string> = {
  on_blob: "Once per file version the match takes: each row is one file, keyed by blob_oid. Needs the blobs grant to read the file's bytes.",
  on_commit: "Once per commit: each row is one commit, keyed by commit_oid.",
  on_snapshot: "Once per snapshot of a repository.",
  on_view: "When a view opens.",
  on_call: "Only when called: it gets the repository, the commit and the call's args, and may query the lake with the sql grant.",
};

const GRANT_ABOUT: Record<GrantWord, string> = {
  blobs: "Read a file's bytes by its blob_oid",
  sql: "Query the lake with SQL",
};

/** Starting points: the example that ships in examples/functions/todo_count, and one per other common shape. */
const STARTERS: { label: string; about: string; spec: () => ManifestSpec }[] = [
  {
    label: "Count TODOs in files",
    about: "todo_count, the example in ahto's source",
    spec: () => ({
      ...starterSpec("on_blob", "todo_count"),
      languages: "go, rust, python",
      output: [
        { name: "blob_oid", type: "varchar" },
        { name: "todos", type: "int32" },
        { name: "fixmes", type: "int32" },
      ],
    }),
  },
  {
    label: "Score each commit",
    about: "one row per commit",
    spec: () => ({
      ...starterSpec("on_commit", "commit_score"),
      output: [
        { name: "commit_oid", type: "varchar" },
        { name: "score", type: "float64" },
      ],
    }),
  },
  {
    label: "Answer a question",
    about: "called with args, reads the lake with SQL",
    spec: () => ({ ...starterSpec("on_call", "my_report"), output: [{ name: "label", type: "varchar" }, { name: "count", type: "int64" }] }),
  },
];

const LABEL = "text-[12.5px] font-medium";
const HINT = "text-muted-foreground text-[11.5px] leading-[1.45]";
const ICON_BTN = "text-muted-foreground hover:bg-accent hover:text-foreground flex size-8 shrink-0 items-center justify-center rounded-md";

export function FunctionDesigner({ onAdd }: { onAdd: () => void }) {
  const [m, setM] = useState<ManifestSpec>(() => starterSpec());
  const [tab, setTab] = useState<"yaml" | "go">("yaml");
  const canAdd = useAllowed(RPC.addFunction);
  const canCall = useAllowed(RPC.callFunction);
  const set = <K extends keyof ManifestSpec>(k: K, v: ManifestSpec[K]) => setM((x) => ({ ...x, [k]: v }));
  const problems = manifestProblems(m);
  const yaml = manifestYaml(m);
  const go = goStarter(m);
  const file = tab === "yaml" ? { name: "function.yaml", text: yaml, lang: "yaml" } : { name: "main.go", text: go, lang: "go" };
  const id = idColumn(m.trigger);
  const inputs = m.input.map((c) => c.trim()).filter(Boolean);
  const build = `GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared -o ${m.name || "my_function"}.wasm .`;
  const sample = callBody({
    repository: "github.com/you/your-repo",
    rows: inputs.length ? inputBatch(inputs, inputs.map((c) => [c === id ? `<${c}>` : ""])) : null,
  });

  return (
    <div className="mx-auto flex w-full max-w-6xl flex-col gap-5 px-6 py-7 max-sm:px-4">
      <div className="flex flex-col gap-3">
        <a href="#/functions" className="text-muted-foreground hover:text-foreground inline-flex items-center gap-1.5 text-[12.5px]">
          <ArrowLeft className="size-3.5" /> Functions
        </a>
        <div>
          <div className={EYEBROW}>Design a function</div>
          <h1 className="mt-1 text-[24px] font-semibold tracking-[-0.01em]">Design your own</h1>
          <p className="text-muted-foreground mt-1 max-w-[68ch] text-[13.5px]">
            A function is a small WebAssembly program and its function.yaml: what it reads, what it writes and what it may touch. Shape it here, take the two files, build the
            module on your machine and add it. The form checks what the server checks when a function is added; nothing is sent from this page.
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <span className="text-muted-foreground text-[12px]">Start from</span>
          {STARTERS.map((s) => (
            <button key={s.label} type="button" title={s.about} onClick={() => setM(s.spec())} className={BTN}>
              {s.label}
            </button>
          ))}
        </div>
      </div>

      <div className="grid gap-5 lg:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]">
        <section className={cn(CARD, "flex h-fit min-w-0 flex-col gap-5 px-4 py-4")} aria-label="The manifest">
          <Field label="When it runs" hint={TRIGGER_ABOUT[m.trigger]}>
            <div className="max-w-full overflow-x-auto">
              <Seg
                label="Trigger"
                value={m.trigger}
                options={TRIGGER_WORDS.map((t) => [t, t] as [TriggerWord, string])}
                onChange={(t) => setM((x) => ({ ...starterSpec(t, x.name), memory: x.memory, deadline: x.deadline, batchRows: x.batchRows }))}
              />
            </div>
          </Field>

          <Field label="Name" hint="Lower case letters, digits and _. Its rows go to the table fn_<name>; the module is <name>.wasm.">
            <input value={m.name} onChange={(e) => set("name", e.target.value)} spellCheck={false} aria-label="Name" className={cn(FIELD_LG, "font-mono text-[12.5px]")} />
          </Field>

          {m.trigger === "on_blob" ? (
            <div className="grid gap-3 sm:grid-cols-3">
              <Field label="Languages" hint="Comma separated; empty takes any.">
                <input value={m.languages} onChange={(e) => set("languages", e.target.value)} placeholder="go, rust" spellCheck={false} aria-label="Languages" className={cn(FIELD_LG, "font-mono text-[12.5px]")} />
              </Field>
              <Field label="Paths" hint="Globs, comma separated.">
                <input value={m.paths} onChange={(e) => set("paths", e.target.value)} placeholder="cmd/**" spellCheck={false} aria-label="Paths" className={cn(FIELD_LG, "font-mono text-[12.5px]")} />
              </Field>
              <Field label="Largest file" hint="Bytes, or KiB, MiB, GiB.">
                <input value={m.maxBytes} onChange={(e) => set("maxBytes", e.target.value)} placeholder="1MiB" spellCheck={false} aria-label="Largest file" className={cn(FIELD_LG, "font-mono text-[12.5px]")} />
              </Field>
            </div>
          ) : null}

          <Field label="Input columns" hint={id ? `The lake fills them as text, one row per ${m.trigger === "on_blob" ? "file" : "commit"}; ${id} keys each row.` : "Columns a caller sends as rows; an on_call function often needs none."}>
            <div className="flex flex-col gap-2">
              {m.input.map((c, i) => (
                <div key={i} className="flex items-center gap-2">
                  <input
                    value={c}
                    onChange={(e) => set("input", m.input.map((x, j) => (j === i ? e.target.value : x)))}
                    spellCheck={false}
                    aria-label={`Input column ${i + 1}`}
                    className={cn(FIELD_LG, "h-8 font-mono text-[12px]")}
                  />
                  <button type="button" aria-label={`Remove input column ${i + 1}`} onClick={() => set("input", m.input.filter((_, j) => j !== i))} className={ICON_BTN}>
                    <X className="size-3.5" />
                  </button>
                </div>
              ))}
              <div>
                <button type="button" onClick={() => set("input", [...m.input, ""])} className={BTN}>
                  <Plus /> Add an input column
                </button>
              </div>
            </div>
          </Field>

          <Field label="Output columns" hint="What each row it gives back holds.">
            <div className="flex flex-col gap-2">
              {m.output.map((c, i) => (
                <div key={i} className="flex items-center gap-2">
                  <input
                    value={c.name}
                    onChange={(e) => set("output", m.output.map((x, j) => (j === i ? { ...x, name: e.target.value } : x)))}
                    spellCheck={false}
                    aria-label={`Output column ${i + 1} name`}
                    className={cn(FIELD_LG, "h-8 flex-1 font-mono text-[12px]")}
                  />
                  {/* FIELD_LG is w-full; the wrapper holds the type list to a fixed width beside the name. */}
                  <span className="w-28 flex-none">
                    <select
                      value={c.type}
                      onChange={(e) => set("output", m.output.map((x, j) => (j === i ? { ...x, type: e.target.value as ColumnWord } : x)))}
                      aria-label={`Output column ${i + 1} type`}
                      className={cn(FIELD_LG, "h-8 font-mono text-[12px]")}
                    >
                      {COLUMN_TYPES.map((t) => (
                        <option key={t} value={t}>
                          {t}
                        </option>
                      ))}
                    </select>
                  </span>
                  <button type="button" aria-label={`Remove output column ${i + 1}`} onClick={() => set("output", m.output.filter((_, j) => j !== i))} className={ICON_BTN}>
                    <X className="size-3.5" />
                  </button>
                </div>
              ))}
              <div>
                <button type="button" onClick={() => set("output", [...m.output, { name: "", type: "varchar" }])} className={BTN}>
                  <Plus /> Add an output column
                </button>
              </div>
            </div>
          </Field>

          <Field label="Grants" hint="What it may call besides its own memory. No network and no disk, ever.">
            <div className="flex flex-col gap-1.5">
              {GRANT_WORDS.map((g) => (
                <label key={g} className="flex items-center gap-2 text-[12.5px]">
                  <input
                    type="checkbox"
                    checked={m.grants.includes(g)}
                    onChange={(e) => set("grants", e.target.checked ? [...m.grants, g] : m.grants.filter((x) => x !== g))}
                  />
                  <span className="font-mono">{g}</span>
                  <span className="text-muted-foreground">{GRANT_ABOUT[g]}</span>
                </label>
              ))}
            </div>
          </Field>

          <div className="grid gap-3 sm:grid-cols-3">
            <Field label="Memory">
              <Choice value={m.memory} choices={MEMORY_CHOICES} onChange={(v) => set("memory", v)} label="Memory" />
            </Field>
            <Field label="Deadline a batch">
              <Choice value={m.deadline} choices={DEADLINE_CHOICES} onChange={(v) => set("deadline", v)} label="Deadline a batch" />
            </Field>
            <Field label="Rows a batch">
              <input value={m.batchRows} onChange={(e) => set("batchRows", e.target.value)} inputMode="numeric" aria-label="Rows a batch" className={cn(FIELD_LG, "font-mono text-[12.5px]")} />
            </Field>
          </div>

          {problems.length ? (
            <div role="status" className="rounded-lg border border-[var(--tone-amber)]/40 bg-[var(--tone-amber)]/8 px-3 py-2.5 text-[12.5px]">
              <div className="font-medium">The server would refuse this manifest:</div>
              <ul className="mt-1 list-disc pl-5">
                {problems.map((p) => (
                  <li key={p}>{p}</li>
                ))}
              </ul>
            </div>
          ) : (
            <p role="status" className="text-muted-foreground text-[12.5px]">
              The server would take this manifest. It checks it again when the function is added.
            </p>
          )}
        </section>

        <section className={cn(CARD, "flex h-fit min-w-0 flex-col gap-3 px-4 py-4 lg:sticky lg:top-4")} aria-label="The files">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <Seg
              label="File"
              value={tab}
              options={[
                ["yaml", "function.yaml"],
                ["go", "main.go"],
              ]}
              onChange={setTab}
            />
            <div className="flex gap-2">
              <CopyButton text={file.text} />
              <button type="button" onClick={() => save(file.name, file.text)} className={BTN}>
                <Download /> Save
              </button>
            </div>
          </div>
          <Markdown text={fenced(file.lang, file.text)} front="hide" className="[&_pre]:max-h-[560px]" />
          {tab === "go" ? (
            <p className={HINT}>
              It uses the guest package in ahto&apos;s source (src/function/guest): put your checkout&apos;s module path where it says &lt;ahto module&gt;.
            </p>
          ) : null}
        </section>
      </div>

      <section className={cn(CARD, "flex flex-col gap-4 px-4 py-4")} aria-label="How to">
        <h2 className="text-[14px] font-semibold">From this page to a function the lake can call</h2>
        <ol className="flex flex-col gap-4 text-[13px]">
          <Step n={1} title="Shape it here">
            Pick when it runs, what it reads and writes and what it may touch. Fix anything the form says the server would refuse.
          </Step>
          <Step n={2} title="Write main.go">
            Save both files into one folder. main.go reads the input rows, fills one list per output column and gives them back; put your own work in the loop.
          </Step>
          <Step n={3} title="Build the module">
            <span>With Go 1.24 or newer, in that folder:</span>
            <div className="bg-background mt-1.5 flex items-center gap-2 rounded-lg border p-2.5">
              <code className="min-w-0 flex-1 overflow-x-auto font-mono text-[12px] whitespace-nowrap">{build}</code>
              <CopyButton text={build} />
            </div>
          </Step>
          <Step n={4} title="Add it">
            <span>Upload function.yaml and the .wasm module. The server checks the manifest again and keeps both.</span>
            <div className="mt-2 flex flex-wrap items-center gap-3">
              <ReadOnly off={!canAdd}>
                <button type="button" disabled={!canAdd} onClick={onAdd} className={BTN_PRI}>
                  <Plus /> Add function
                </button>
              </ReadOnly>
              {!canAdd ? <span className="text-muted-foreground text-[12px]">This ahto does not take new functions; run ahto on your own machine to add one.</span> : null}
            </div>
          </Step>
          <Step n={5} title="Call it">
            <span>
              From its page with Try it, or with this request{canCall ? "" : " to an ahto on your own machine (this one refuses calls)"}.
            </span>
            <div className="mt-2 min-w-0">
              <RequestCode op={CALL_OP} values={{ name: m.name || "my_function" }} body={sample} />
            </div>
          </Step>
        </ol>
      </section>
    </div>
  );
}

function Field({ label, hint, children }: { label: string; hint?: string; children: ReactNode }) {
  return (
    <div className="flex min-w-0 flex-col gap-1.5">
      <span className={LABEL}>{label}</span>
      {children}
      {hint ? <span className={HINT}>{hint}</span> : null}
    </div>
  );
}

function Choice({ value, choices, onChange, label }: { value: string; choices: string[]; onChange: (v: string) => void; label: string }) {
  return (
    <select value={value} onChange={(e) => onChange(e.target.value)} aria-label={label} className={cn(FIELD_LG, "font-mono text-[12.5px]")}>
      {choices.map((c) => (
        <option key={c} value={c}>
          {c}
        </option>
      ))}
    </select>
  );
}

function Step({ n, title, children }: { n: number; title: string; children: ReactNode }) {
  return (
    <li className="flex min-w-0 gap-3">
      <span className="bg-muted text-muted-foreground flex size-6 shrink-0 items-center justify-center rounded-full font-mono text-[11.5px]">{n}</span>
      <div className="flex min-w-0 flex-1 flex-col">
        <span className="font-medium">{title}</span>
        <span className="text-muted-foreground flex flex-col">{children}</span>
      </div>
    </li>
  );
}

/** Saves a text file the way a download link does, without leaving the page. */
function save(name: string, text: string) {
  const url = URL.createObjectURL(new Blob([text], { type: "text/plain" }));
  const a = document.createElement("a");
  a.href = url;
  a.download = name;
  a.click();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}
