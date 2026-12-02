// The Functions page (atlas/prd/0002-ahto-ui-code-browser.md, chunk 19; atlas/rfc/0007-functions-over-the-lake.md):
// the lake's WebAssembly functions, each a function.yaml and its module kept by the server. `#/functions`
// lists them with an inspector; `#/functions/<name>` shows one: its manifest, a "Try it" panel that calls it
// on rows from a repository, and its runs (the server's last 50, in memory). Adding and replacing upload the
// two files; a folder on this Mac is offered only when the server serves this machine alone.
// Written for ahto on 2026-11-24. Every number comes from the server (functions.ts); nothing is invented.
import { cn } from "@inorbithr/ui/frame/cn";
import { ArrowLeft, ChevronDown, ChevronRight, FileCode, LoaderCircle, Package, Play, Plus, Replace, SquareFunction, Trash2, Upload, X } from "lucide-react";
import { useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore, type DragEvent, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { ApiError, READ_ONLY, RPC, useLoad } from "../api.ts";
import { useWatch } from "../watch.ts";
import { agoText, bytesText, dayText, whenText } from "../format.ts";
import {
  addFunction,
  addFunctionFolder,
  addedMs,
  argsFrom,
  batchTable,
  CALL_OP,
  callBody,
  callFunction,
  isBuiltin,
  failureText,
  getFunction,
  inputBatch,
  listFunctions,
  connectRuns,
  foldRuns,
  listRuns,
  matchFiles,
  refusalText,
  removeFunction,
  RUNS_KEPT,
  serverText,
  shortVersion,
  startedMs,
  triggerText,
  triggerWord,
  typeText,
  UPLOAD_MAX_BYTES,
  type CallResponse,
  type FunctionInfo,
  type FunctionRun,
  type Param as FnParam,
} from "../functions.ts";
import { useNow } from "../pages.tsx";
import { CloseButton, CopyButton, Dot, EYEBROW, InspectorHead, Note, Pill, ReadFailed, Seg, Switch } from "../parts.tsx";
import { ReadOnly, useAllowed, useNotifications } from "../notifications.tsx";
import { commitOf, walkFiles } from "../source.ts";
import { BrowseButton, FolderBrowser } from "./folders.tsx";
import { RequestCode } from "./docs-api.tsx";
import { DESIGN_NAME, FunctionDesigner } from "./function-designer.tsx";
import { BTN, BTN_PRI, CARD, CHIP, FIELD_LG, plural } from "./lake.tsx";
import { useRepos } from "./code.tsx";
import { Kv, RightPanel, Sec, shortName } from "./workbench.tsx";

/** The address of the list, or of one function. */
export const functionAt = (name?: string) => (name ? `#/functions/${encodeURIComponent(name)}` : "#/functions");

/** How the module is built, as examples/functions/todo_count/function.yaml says. */
const BUILD = "GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared -o todo_count.wasm .";
/** How many matching files "Fill from repository" puts in the rows. */
const FILL_ROWS = 25;
/** How many output rows the result shows before it says how many more there are. */
const SHOW_ROWS = 200;

const num = (n: bigint | number) => Number(n);
const msText = (ms: bigint | number) => {
  const n = num(ms);
  if (n < 1000) return `${n} ms`;
  return n % 1000 === 0 ? `${n / 1000} s` : `${(n / 1000).toFixed(n < 10_000 ? 2 : 1)} s`;
};
const newestFirst = (a: FunctionRun, b: FunctionRun) => startedMs(b) - startedMs(a) || Number(b.id) - Number(a.id);

/** The page: the list, or one function by the name after `#/functions/`. */
export function FunctionsPage({ rest }: { rest: string }) {
  const name = decodeURIComponent(rest.split("#")[0].split("/")[0] ?? "");
  const adding = useAdding();
  // A new add remounts the page, so replacing the function being looked at reads it afresh.
  const stamp = useSyncExternalStore(subscribe, () => lastAdded?.at ?? 0);
  return (
    <>
      {name === DESIGN_NAME ? (
        <FunctionDesigner onAdd={() => openAddFunction()} />
      ) : name ? (
        <FunctionDetail key={`${name}\u0000${stamp}`} name={name} />
      ) : (
        <FunctionList key={stamp} />
      )}
      {adding ? createPortal(<AddFunctionDialog key={adding.replace ?? ""} replace={adding.replace} />, document.body) : null}
    </>
  );
}

// ── The add dialog's store: any part of the page opens it ─────────────────────

type Adding = { replace?: string };
let adding: Adding | null = null;
const listeners = new Set<() => void>();
const setAdding = (a: Adding | null) => {
  adding = a;
  listeners.forEach((l) => l());
};
/** Opens the Add dialog; with a name it replaces that function. */
export const openAddFunction = (replace?: string) => setAdding({ replace });
const closeAddFunction = () => setAdding(null);
const subscribe = (l: () => void) => {
  listeners.add(l);
  return () => void listeners.delete(l);
};
const useAdding = () => useSyncExternalStore(subscribe, () => adding);

/** What the last add did, so the function's page can say it for a moment. */
let lastAdded: { name: string; replaced: boolean; at: number } | null = null;

// ── The list ───────────────────────────────────────────────────────────────

function FunctionList() {
  const fns = useLoad(listFunctions, "functions");
  const [picked, setPicked] = useState<string | null>(null);
  const [cat, setCat] = useState("");
  const all = useMemo(() => [...(fns.data ?? [])].sort((a, b) => a.name.localeCompare(b.name)), [fns.data]);
  const cats = useMemo(() => {
    const n = new Map<string, number>();
    for (const f of all) n.set(catOf(f), (n.get(catOf(f)) ?? 0) + 1);
    // The built-in categories by name, then the functions added here.
    return [...n].sort(([a], [b]) => (a === ADDED) !== (b === ADDED) ? (a === ADDED ? 1 : -1) : a.localeCompare(b));
  }, [all]);
  const list = cat ? all.filter((f) => catOf(f) === cat) : all;
  // Nothing is selected until a row is picked; picking it again, Escape or the inspector's X closes it.
  const selected = picked ? list.find((f) => f.name === picked) : undefined;
  const close = useCallback(() => setPicked(null), []);
  const canAdd = useAllowed(RPC.addFunction);
  return (
    <div className="mx-auto flex w-full max-w-6xl flex-col gap-5 px-6 py-7 max-sm:px-4">
      <div className="flex flex-wrap items-end justify-between gap-4">
        <div>
          <div className={EYEBROW}>Local lake</div>
          <h1 className="mt-1 text-[24px] font-semibold tracking-[-0.01em]">Functions</h1>
          <p className="text-muted-foreground mt-1 max-w-[66ch] text-[13.5px]">
            Questions the lake answers and programs that read it. Built-in functions ship with ahto and answer from a repository and a commit; your own are
            small WebAssembly modules with a function.yaml that says what they read, what they write and what they may touch.
          </p>
        </div>
        <div className="flex flex-wrap gap-2">
          <a href={functionAt(DESIGN_NAME)} className={BTN}>
            <FileCode /> Design your own
          </a>
          <ReadOnly off={!canAdd}>
            <button type="button" disabled={!canAdd} onClick={() => openAddFunction()} className={BTN_PRI}>
              <Plus /> Add function
            </button>
          </ReadOnly>
        </div>
      </div>
      {cats.length > 1 ? (
        <div className="flex flex-wrap gap-1.5" role="group" aria-label="Category">
          <button type="button" aria-pressed={!cat} onClick={() => setCat("")} className={CHIP}>
            All <span className="text-muted-foreground ml-1 tabular-nums">{all.length}</span>
          </button>
          {cats.map(([c, n]) => (
            <button key={c} type="button" aria-pressed={cat === c} onClick={() => setCat(cat === c ? "" : c)} className={CHIP}>
              {c === ADDED ? "Added here" : capital(c)} <span className="text-muted-foreground ml-1 tabular-nums">{n}</span>
            </button>
          ))}
        </div>
      ) : null}
      {fns.error ? (
        <ReadFailed title="Could not read the functions" error={fns.error} retry={fns.reload} />
      ) : !fns.data ? (
        <div className={CARD}>
          <Note>Reading the functions…</Note>
        </div>
      ) : !list.length ? (
        <EmptyFunctions />
      ) : (
        <div className={cn(CARD, "overflow-x-auto")}>
          <table className="w-full min-w-[820px] text-left text-[13px]">
            <thead className="text-muted-foreground border-b text-[11.5px]">
              <tr className="[&>th]:px-3 [&>th]:py-2.5 [&>th]:font-medium">
                <th className="pl-4!">Function</th>
                <th>Trigger</th>
                <th>Reads → writes</th>
                <th>Grants</th>
                <th className="text-right">Module</th>
                <th>Added</th>
                <th className="pr-4!">Last run</th>
              </tr>
            </thead>
            <tbody>
              {list.map((f) => (
                <FunctionRow key={f.name} f={f} selected={f === selected} onPick={() => setPicked(f === selected ? null : f.name)} />
              ))}
              {canAdd ? <tr>
                <td colSpan={7} className="p-2">
                  <button
                    type="button"
                    onClick={() => openAddFunction()}
                    className="text-muted-foreground hover:border-foreground/25 hover:text-foreground flex w-full items-center justify-center gap-2 rounded-lg border border-dashed py-3 text-[13px] transition-colors"
                  >
                    <Plus className="size-3.5" /> Add another function: its function.yaml and .wasm module
                  </button>
                </td>
              </tr> : null}
            </tbody>
          </table>
        </div>
      )}
      {list.length ? (
        <p className="text-muted-foreground text-[12px]">
          The lake does not run functions on their trigger yet: they run when called, from a function&apos;s page or through the API.
        </p>
      ) : null}
      {selected ? (
        <RightPanel>
          <InspectorHead onClose={close} />
          <Sec title="Selected">
            <div className="flex items-center gap-2 text-[15px] font-semibold">
              <SquareFunction className="text-muted-foreground size-4 shrink-0" />
              <span className="truncate">{isBuiltin(selected) ? selected.title || selected.name : selected.name}</span>
            </div>
            <div className="text-muted-foreground mt-1 font-mono text-[11.5px]">{isBuiltin(selected) ? selected.name : shortVersion(selected.version)}</div>
            <div className="mt-3 flex gap-2">
              <a href={functionAt(selected.name)} className={BTN_PRI}>
                <Play /> Open and try
              </a>
              {canAdd && !isBuiltin(selected) ? (
                <button type="button" onClick={() => openAddFunction(selected.name)} className={BTN}>
                  <Replace /> Replace
                </button>
              ) : null}
            </div>
          </Sec>
          {isBuiltin(selected) ? <BuiltinFacts f={selected} /> : <Manifest f={selected} />}
        </RightPanel>
      ) : null}
    </div>
  );
}

/** The list's category for a function: a built-in's own, or "added" for a module added to this lake. */
const ADDED = "\u0000added";
const catOf = (f: FunctionInfo) => (isBuiltin(f) ? f.category || "other" : ADDED);
const capital = (s: string) => (s ? s[0]!.toUpperCase() + s.slice(1) : s);

function FunctionRow({ f, selected, onPick }: { f: FunctionInfo; selected: boolean; onPick: () => void }) {
  const added = addedMs(f);
  const row = "hover:bg-accent/50 aria-selected:bg-accent/70 cursor-pointer border-b last:border-b-0 [&>td]:px-3 [&>td]:py-3 [&>td]:align-top";
  if (isBuiltin(f))
    return (
      <tr onClick={onPick} aria-selected={selected} className={row}>
        <td className="pl-4!">
          <span className="flex flex-wrap items-center gap-1.5">
            <a href={functionAt(f.name)} onClick={(e) => e.stopPropagation()} className="font-mono text-[12.5px] font-semibold hover:underline">
              {f.name}
            </a>
            <Pill>Built in</Pill>
          </span>
          {f.title ? <div className="text-muted-foreground mt-0.5 max-w-[34ch] text-[12px]">{f.title}</div> : null}
        </td>
        <td>
          <div>{triggerText(f.trigger)}</div>
          <div className="text-muted-foreground mt-0.5 font-mono text-[11px]">{triggerWord(f.trigger)}</div>
        </td>
        <td>
          <div className="line-clamp-2 max-w-[38ch] font-mono text-[12px]">
            {f.params.length ? f.params.map((p) => p.name).join(", ") : <span className="text-muted-foreground">no args</span>}
            <span className="text-muted-foreground"> → </span>
            {f.outputColumns.map((c) => c.name).join(", ") || <span className="text-muted-foreground">rows</span>}
          </div>
          {f.category ? <div className="text-muted-foreground mt-0.5 text-[11.5px]">{capital(f.category)}</div> : null}
        </td>
        <td className="text-muted-foreground">reads the lake</td>
        <td className="text-muted-foreground text-right">built in</td>
        <td className="text-muted-foreground">ships with ahto</td>
        <td className="pr-4!">
          <LastRun name={f.name} />
        </td>
      </tr>
    );
  return (
    <tr onClick={onPick} aria-selected={selected} className={row}>
      <td className="pl-4!">
        <a href={functionAt(f.name)} onClick={(e) => e.stopPropagation()} className="font-semibold hover:underline">
          {f.name}
        </a>
        <div className="text-muted-foreground mt-0.5 font-mono text-[11px]" title={f.version}>
          {shortVersion(f.version)}
        </div>
      </td>
      <td>
        <div>{triggerText(f.trigger)}</div>
        <div className="text-muted-foreground mt-0.5 font-mono text-[11px]">{triggerWord(f.trigger)}</div>
      </td>
      <td>
        <div className="font-mono text-[12px]">
          {f.inputColumns.length ? f.inputColumns.join(", ") : <span className="text-muted-foreground">no columns</span>}
          <span className="text-muted-foreground"> → </span>
          {f.outputTable || <span className="text-muted-foreground">rows</span>}
        </div>
        {takesText(f) ? <div className="text-muted-foreground mt-0.5 text-[11.5px]">{takesText(f)}</div> : null}
      </td>
      <td>
        <Grants grants={f.grants} />
      </td>
      <td className="text-right font-mono">{bytesText(num(f.moduleBytes))}</td>
      <td title={added ? new Date(added).toISOString() : undefined}>{added ? dayText(added) : "–"}</td>
      <td className="pr-4!">
        <LastRun name={f.name} />
      </td>
    </tr>
  );
}

/** The newest run of a function, read once with the list. */
function LastRun({ name }: { name: string }) {
  const runs = useLoad((s) => listRuns(name, s), `runs\u0000${name}`);
  const now = useNow();
  if (runs.error) return <span className="text-muted-foreground">–</span>;
  if (!runs.data) return <span className="text-muted-foreground">…</span>;
  const last = [...runs.data].sort(newestFirst)[0];
  if (!last) return <span className="text-muted-foreground">Not run yet</span>;
  return (
    <span className="flex items-center gap-2">
      <Dot tone={last.status === "ok" ? "ok" : "bad"} />
      <span>
        {last.status === "ok" ? "ok" : "failed"} · {agoText(startedMs(last), now)}
      </span>
    </span>
  );
}

const Grants = ({ grants }: { grants: string[] }) =>
  grants.length ? (
    <span className="flex flex-wrap gap-1">
      {grants.map((g) => (
        <Pill key={g} square>
          {g}
        </Pill>
      ))}
    </span>
  ) : (
    <span className="text-muted-foreground">none</span>
  );

/** Which files a blob function takes, in one line: "Go, Rust, Python · up to 1 MiB · cmd/*". */
function takesText(f: FunctionInfo): string {
  const parts = [
    f.matchLanguages.join(", "),
    num(f.matchMaxBytes) ? `up to ${bytesText(num(f.matchMaxBytes))}` : "",
    f.matchPaths.join(", "),
  ].filter(Boolean);
  return parts.join(" · ");
}

function EmptyFunctions() {
  const canAdd = useAllowed(RPC.addFunction);
  return (
    <div className={cn(CARD, "flex flex-col gap-4 px-5 py-6")}>
      <div>
        <h2 className="text-[15px] font-semibold">No function is here yet</h2>
        <p className="text-muted-foreground mt-1 max-w-[64ch] text-[13px]">
          A function is a folder with a function.yaml and a WebAssembly module. The example in examples/functions/todo_count counts TODO and FIXME in
          Go, Rust and Python files. Build its module, then add both files here.
        </p>
      </div>
      <div className="bg-background flex items-center gap-2 rounded-lg border p-3">
        <code className="min-w-0 flex-1 overflow-x-auto font-mono text-[12px] whitespace-nowrap">{BUILD}</code>
        <CopyButton text={BUILD} />
      </div>
      <div>
        <ReadOnly off={!canAdd}>
          <button type="button" disabled={!canAdd} onClick={() => openAddFunction()} className={BTN_PRI}>
            <Plus /> Add function
          </button>
        </ReadOnly>
      </div>
    </div>
  );
}

// ── The manifest, in the inspector and on a function's page ───────────────────

function Manifest({ f }: { f: FunctionInfo }) {
  const added = addedMs(f);
  const blob = !!(f.matchLanguages.length || f.matchPaths.length || num(f.matchMaxBytes));
  return (
    <>
      <Sec title="What it does">
        <Kv
          rows={[
            ["Trigger", <span title={triggerWord(f.trigger)}>{triggerText(f.trigger)}</span>],
            ["Reads", f.inputColumns.length ? f.inputColumns.join(", ") : "no columns"],
            ...(blob
              ? ([
                  ["Languages", f.matchLanguages.length ? f.matchLanguages.join(", ") : "any"],
                  ["Paths", f.matchPaths.length ? <span title={f.matchPaths.join("\n")}>{f.matchPaths.join(", ")}</span> : "any"],
                  ["Largest file", num(f.matchMaxBytes) ? bytesText(num(f.matchMaxBytes)) : "no limit"],
                ] as [string, ReactNode][])
              : []),
            ["Writes", f.outputTable || "rows to the caller"],
          ]}
        />
        <p className="text-muted-foreground mt-2.5 text-[11.5px] leading-[1.45]">
          The lake does not run functions on their trigger yet; for now they run when called.
        </p>
      </Sec>
      <OutputColumns f={f} />
      <Sec title="Grants">
        <Grants grants={f.grants} />
        <p className="text-muted-foreground mt-2 text-[11.5px] leading-[1.45]">
          {f.grants.length ? "What it may call besides its own memory." : "It may call nothing outside its own memory."}
        </p>
      </Sec>
      <Sec title="Limits">
        <Kv
          rows={[
            ["Memory", num(f.memoryBytes) ? bytesText(num(f.memoryBytes)) : "server default"],
            ["Deadline", num(f.deadlineMs) ? `${msText(f.deadlineMs)} a batch` : "server default"],
            ["Batch", f.batchRows ? plural(f.batchRows, "row") : "server default"],
          ]}
        />
      </Sec>
      <Sec title="Module">
        <Kv
          rows={[
            ["Size", bytesText(num(f.moduleBytes))],
            ["Added", added ? <span title={new Date(added).toISOString()}>{dayText(added)}</span> : "–"],
            ["Version", <span title={f.version}>{shortVersion(f.version)}</span>],
          ]}
        />
        <div className="mt-2.5">
          <CopyButton text={f.version} label="Copy version" />
        </div>
      </Sec>
    </>
  );
}

/** The columns each row it gives back holds, with what each means when the server says. */
function OutputColumns({ f }: { f: FunctionInfo }) {
  return (
    <Sec title="Output columns" aside={<span className="text-muted-foreground font-mono text-[11px]">{f.outputColumns.length}</span>}>
      {f.outputColumns.length ? (
        <dl className="grid grid-cols-[minmax(0,1fr)_auto] gap-x-3 gap-y-[7px] text-[12px]">
          {f.outputColumns.map((c) => (
            <div key={c.name} className="contents">
              <dt className="min-w-0">
                <span className="block truncate font-mono">{c.name}</span>
                {c.description ? <span className="text-muted-foreground block text-[11.5px] leading-[1.4]">{c.description}</span> : null}
              </dt>
              <dd className="text-muted-foreground font-mono">{typeText(c.type)}</dd>
            </div>
          ))}
        </dl>
      ) : (
        <p className="text-muted-foreground text-[12px]">{isBuiltin(f) ? "The server names none." : "The manifest names none."}</p>
      )}
    </Sec>
  );
}

/** A built-in's parameters: name, type, whether it is needed or its default, its choices and what it means. */
function ParamList({ params }: { params: FnParam[] }) {
  if (!params.length) return <p className="text-muted-foreground text-[12px]">It takes none: a repository and a commit are enough.</p>;
  return (
    <ul className="flex flex-col gap-3 text-[12px]">
      {params.map((p) => (
        <li key={p.name} className="flex min-w-0 flex-col gap-1">
          <span className="flex flex-wrap items-center gap-1.5">
            <span className="font-mono font-medium">{p.name}</span>
            <Pill square>{p.type}</Pill>
            <span className="text-muted-foreground text-[11.5px]">
              {p.required ? "required" : p.default ? (
                <>
                  default <span className="font-mono">{p.default}</span>
                </>
              ) : (
                "optional"
              )}
            </span>
          </span>
          {p.choices.length ? <span className="text-muted-foreground font-mono text-[11.5px] break-words">{p.choices.join(" · ")}</span> : null}
          {p.description ? <span className="text-muted-foreground leading-[1.45]">{p.description}</span> : null}
        </li>
      ))}
    </ul>
  );
}

/** What the server says of a built-in: what it answers, its parameters, its columns and what being built in means. */
function BuiltinFacts({ f, about = true }: { f: FunctionInfo; about?: boolean }) {
  return (
    <>
      <Sec title="What it answers">
        {about && f.description ? <p className="mb-2.5 text-[12.5px] leading-[1.5]">{f.description}</p> : null}
        <Kv
          rows={[
            ["Category", f.category ? capital(f.category) : "–"],
            ["Kind", "Built in"],
            ["Runs", <span title={triggerWord(f.trigger)}>{triggerText(f.trigger)}</span>],
          ]}
        />
        {about && f.tags.length ? (
          <div className="mt-2.5 flex flex-wrap gap-1">
            {f.tags.map((t) => (
              <Pill key={t} square>
                {t}
              </Pill>
            ))}
          </div>
        ) : null}
      </Sec>
      <Sec title="Parameters" aside={<span className="text-muted-foreground font-mono text-[11px]">{f.params.length}</span>}>
        <ParamList params={f.params} />
      </Sec>
      <OutputColumns f={f} />
      <Sec title="Built in">
        <p className="text-muted-foreground text-[12px] leading-[1.5]">
          SQL the server ships with ahto. It reads the lake itself and takes a repository, a commit and these parameters, never rows. It cannot be replaced
          or removed.
        </p>
      </Sec>
    </>
  );
}

// ── One function ──────────────────────────────────────────────────────────────

function FunctionDetail({ name }: { name: string }) {
  const canAdd = useAllowed(RPC.addFunction);
  const canRemove = useAllowed(RPC.removeFunction);
  // A missing function is an answer, not an error: the page says so and links back.
  const fn = useLoad(
    (s) =>
      getFunction(name, s).then(
        (f) => ({ f }),
        (e: unknown) => {
          if (e instanceof ApiError && e.status === 404) return { f: null };
          throw e;
        },
      ),
    name,
  );
  // WatchRuns: a run shows as it ends; a gateway without the watch is read every 5 s instead.
  const runs = useWatch(() => connectRuns(name), foldRuns, (s) => listRuns(name, s), `runs\u0000${name}`, 5000);
  const [open, setOpen] = useState<string | null>(null);
  const f = fn.data?.f;
  const back = (
    <a href={functionAt()} className="text-muted-foreground hover:text-foreground inline-flex items-center gap-1.5 text-[12.5px]">
      <ArrowLeft className="size-3.5" /> Functions
    </a>
  );
  if (!f)
    return (
      <div className="mx-auto flex w-full max-w-6xl flex-col gap-4 px-6 py-7 max-sm:px-4">
        {back}
        {fn.error ? (
          <ReadFailed title="Could not read this function" error={fn.error} retry={fn.reload} />
        ) : (
          <div className={CARD}>
            <Note>
              {fn.data ? (
                <>
                  There is no function named <span className="text-foreground font-mono">{name}</span> here. It may have been removed.
                </>
              ) : (
                "Reading the function…"
              )}
            </Note>
          </div>
        )}
      </div>
    );
  const fresh = lastAdded && lastAdded.name === f.name && Date.now() - lastAdded.at < 15_000 ? lastAdded : null;
  const builtin = isBuiltin(f);
  const ran = (id: string | undefined) => {
    if (!runs.live) runs.reload();
    if (id) setOpen(id);
  };
  return (
    <div className="mx-auto flex w-full max-w-6xl flex-col gap-5 px-6 py-7 max-sm:px-4">
      <div className="flex flex-col gap-3">
        {back}
        {builtin ? (
          <div className="min-w-0">
            <div className={EYEBROW}>Built-in function{f.category ? ` · ${capital(f.category)}` : ""}</div>
            <h1 className="mt-1 flex flex-wrap items-center gap-2.5 text-[24px] font-semibold tracking-[-0.01em]">
              <span className="min-w-0">{f.title || f.name}</span>
              {f.title ? (
                <Pill square>
                  <span className="font-mono">{f.name}</span>
                </Pill>
              ) : null}
            </h1>
            {f.description ? <p className="text-muted-foreground mt-1.5 max-w-[72ch] text-[13.5px] leading-[1.5]">{f.description}</p> : null}
            {f.tags.length ? (
              <div className="mt-2.5 flex flex-wrap gap-1">
                {f.tags.map((t) => (
                  <Pill key={t} square>
                    {t}
                  </Pill>
                ))}
              </div>
            ) : null}
          </div>
        ) : (
        <div className="flex flex-wrap items-start justify-between gap-4">
          <div className="min-w-0">
            <div className={EYEBROW}>Function</div>
            <h1 className="mt-1 flex flex-wrap items-center gap-2.5 text-[24px] font-semibold tracking-[-0.01em]">
              <span className="min-w-0 break-all">{f.name}</span>
              <Pill square title={f.version}>
                <span className="font-mono">{shortVersion(f.version)}</span>
              </Pill>
              {fresh ? <Pill tone="live">{fresh.replaced ? "Replaced" : "Added"} just now</Pill> : null}
            </h1>
            <p className="text-muted-foreground mt-1 text-[13.5px]">
              {triggerText(f.trigger)} · reads <span className="font-mono text-[12.5px]">{f.inputColumns.join(", ") || "no columns"}</span> · writes{" "}
              <span className="font-mono text-[12.5px]">{f.outputTable || "rows to the caller"}</span>
            </p>
          </div>
          {canAdd || canRemove ? (
            <div className="flex flex-wrap gap-2">
              {canAdd ? (
                <button type="button" onClick={() => openAddFunction(f.name)} className={BTN}>
                  <Replace /> Replace
                </button>
              ) : null}
              {canRemove ? <RemoveButton name={f.name} /> : null}
            </div>
          ) : null}
        </div>
        )}
      </div>
      <div className="grid gap-5 lg:grid-cols-[minmax(0,1fr)_300px]">
        <div className="flex min-w-0 flex-col gap-5">
          {builtin ? <BuiltinTry f={f} onRan={ran} /> : <TryIt f={f} onRan={ran} />}
          <Runs f={f} runs={runs.data} error={runs.error} retry={runs.reload} open={open} setOpen={setOpen} />
        </div>
        <aside className={cn(CARD, "h-fit overflow-hidden [&>section:last-child]:border-b-0")} aria-label={builtin ? "About it" : "Manifest"}>
          {builtin ? <BuiltinFacts f={f} about={false} /> : <Manifest f={f} />}
        </aside>
      </div>
    </div>
  );
}

/** Remove, asked again in place (no browser dialog): it deletes the manifest and the module on the server. */
function RemoveButton({ name }: { name: string }) {
  const [asking, setAsking] = useState(false);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<unknown>(null);
  if (!asking)
    return (
      <button type="button" onClick={() => setAsking(true)} className={cn(BTN, "text-destructive")}>
        <Trash2 /> Remove
      </button>
    );
  return (
    <div role="alertdialog" aria-label={`Remove ${name}`} className="border-destructive/40 bg-destructive/5 flex max-w-[460px] flex-col gap-2 rounded-lg border px-3 py-2.5">
      <p className="text-[12.5px]">
        Remove <span className="font-mono">{name}</span>? The server deletes its function.yaml and module; adding it again needs both files.
      </p>
      {err ? (
        <p className="text-destructive text-[12px]">
          {refusalText(err)} <span className="opacity-80">{serverText(err)}</span>
        </p>
      ) : null}
      <div className="flex gap-2">
        <button
          type="button"
          disabled={busy}
          onClick={() => {
            setBusy(true);
            setErr(null);
            removeFunction(name).then(
              () => (location.hash = functionAt().slice(1)),
              (e: unknown) => {
                setErr(e);
                setBusy(false);
              },
            );
          }}
          className={cn(BTN, "border-destructive/50 text-destructive")}
        >
          {busy ? <LoaderCircle className="animate-spin" /> : <Trash2 />} Remove {name}
        </button>
        <button type="button" disabled={busy} onClick={() => setAsking(false)} className={BTN}>
          Keep it
        </button>
      </div>
    </div>
  );
}

// ── Try it ────────────────────────────────────────────────────────────────────

type Filled = { matched: number; files: number; cut: boolean; commit: string; repo: string };

/** The value "Fill from repository" puts in an input column, by the column's name. */
function valueFor(column: string, c: { path: string; oid: string; size: number; language: string }): string {
  switch (column) {
    case "blob_oid":
    case "oid":
      return c.oid;
    case "path":
      return c.path;
    case "language":
      return c.language;
    case "size":
    case "bytes":
      return String(c.size);
    default:
      return "";
  }
}

/** The lake's repositories (the shared useRepos) by name, for the repository picker. */
function useRepoNames() {
  const repos = useRepos();
  const names = useMemo(() => (repos.data ?? []).map((r) => r.name).sort(), [repos.data]);
  const empty = repos.error ? "The lake did not answer" : repos.data ? "The lake holds no repository" : "Reading…";
  return { names, empty, loaded: !!repos.data };
}
type Repos = ReturnType<typeof useRepoNames>;

/** Which repository a call reads, and optionally at which branch, tag or commit. */
function RepoAt({ repos, at, rev, onRepo, onRev }: { repos: Repos; at: string; rev: string; onRepo: (n: string) => void; onRev: (v: string) => void }) {
  return (
    <div className="grid gap-3 sm:grid-cols-[minmax(0,1fr)_minmax(0,220px)]">
      <label className="flex min-w-0 flex-col gap-1.5">
        <span className="text-[12.5px] font-medium">Repository</span>
        <span className="relative flex items-center">
          <select
            value={at}
            onChange={(e) => onRepo(e.target.value)}
            disabled={!repos.names.length}
            className={cn(FIELD_LG, "appearance-none pr-8 font-mono text-[12.5px]")}
          >
            {!repos.names.length ? <option value="">{repos.empty}</option> : null}
            {repos.names.map((n) => (
              <option key={n} value={n}>
                {shortName(n)}
              </option>
            ))}
          </select>
          <ChevronDown className="text-muted-foreground pointer-events-none absolute right-2.5 size-3.5" />
        </span>
      </label>
      <label className="flex min-w-0 flex-col gap-1.5">
        <span className="text-[12.5px] font-medium">
          At <span className="text-muted-foreground font-normal">(optional)</span>
        </span>
        <input
          value={rev}
          onChange={(e) => onRev(e.target.value)}
          placeholder="default branch"
          spellCheck={false}
          aria-label="Branch, tag or commit"
          className={cn(FIELD_LG, "font-mono text-[12.5px]")}
        />
      </label>
    </div>
  );
}

/** A built-in called from its page: a repository, a commit and its parameters, never rows. */
function BuiltinTry({ f, onRan }: { f: FunctionInfo; onRan: (runId: string | undefined) => void }) {
  const repos = useRepoNames();
  const [repo, setRepo] = useState("");
  const [rev, setRev] = useState("");
  const [values, setValues] = useState<Record<string, string>>({});
  const [tried, setTried] = useState(false);
  const [running, setRunning] = useState(false);
  const canCall = useAllowed(RPC.callFunction);
  const [res, setRes] = useState<CallResponse | null>(null);
  const [failed, setFailed] = useState<unknown>(null);
  const ctl = useRef<AbortController | null>(null);
  useEffect(() => () => ctl.current?.abort(), []);
  const at = repo || repos.names[0] || "";
  const { args, problems } = argsFrom(f.params, values);
  // The request shows a commit only when one is written out; a branch name is resolved when the page runs it.
  const hex = /^[0-9a-f]{7,64}$/.test(rev.trim());

  const run = async () => {
    setTried(true);
    if (!at || problems.length) return;
    ctl.current?.abort();
    const c = (ctl.current = new AbortController());
    setRunning(true);
    setFailed(null);
    setRes(null);
    try {
      const commit = rev.trim() ? await commitOf(at, rev.trim()) : undefined;
      const r = await callFunction(f.name, { repository: at, commit, args }, c.signal);
      setRes(r);
      onRan(r.run?.id);
    } catch (e) {
      if (!c.signal.aborted) setFailed(e);
    } finally {
      if (!c.signal.aborted) setRunning(false);
    }
  };

  return (
    <section className={CARD} aria-label="Try it">
      <div className="flex flex-wrap items-center justify-between gap-2 border-b px-4 py-3">
        <h2 className="text-[14px] font-semibold">Try it</h2>
        <span className="text-muted-foreground text-[12px]">Asks it once about a repository; the run is kept with the others.</span>
      </div>
      <div className="flex flex-col gap-4 px-4 py-4">
        <RepoAt repos={repos} at={at} rev={rev} onRepo={setRepo} onRev={setRev} />
        {f.params.length ? (
          <div className="grid gap-3 sm:grid-cols-2">
            {f.params.map((p) => (
              <ParamField key={p.name} p={p} value={values[p.name] ?? ""} onChange={(v) => setValues((x) => ({ ...x, [p.name]: v }))} />
            ))}
          </div>
        ) : (
          <p className="text-muted-foreground text-[12.5px]">It takes no parameters.</p>
        )}
        {tried && problems.length ? (
          <ul role="alert" className="text-destructive list-disc pl-5 text-[12.5px]">
            {problems.map((p) => (
              <li key={p}>{p}</li>
            ))}
          </ul>
        ) : null}
        <div className="flex flex-wrap items-center gap-3">
          <ReadOnly off={!canCall}>
            <button type="button" disabled={!canCall || !at || running} onClick={run} className={BTN_PRI}>
              {running ? <LoaderCircle className="animate-spin" /> : <Play />} Run
            </button>
          </ReadOnly>
          {!canCall ? (
            <span className="text-muted-foreground text-[12px]">Runs are off on this public demo; run ahto on your own machine and send it the request below.</span>
          ) : null}
        </div>
        {failed ? <Refusal error={failed} /> : null}
        {res ? <CallResult res={res} sent={{}} paths={new Map()} /> : null}
        <div className="flex min-w-0 flex-col gap-1.5">
          <span className="text-[12.5px] font-medium">Call it yourself</span>
          <RequestCode op={CALL_OP} values={{ name: f.name }} body={callBody({ repository: at || "github.com/you/your-repo", commit: hex ? rev.trim() : undefined, args })} />
        </div>
      </div>
    </section>
  );
}

/** One parameter of a built-in as a field: a choice is a list, a number takes digits, a path or text is typed. */
function ParamField({ p, value, onChange }: { p: FnParam; value: string; onChange: (v: string) => void }) {
  const id = `param-${p.name}`;
  return (
    <div className="flex min-w-0 flex-col gap-1.5">
      <label htmlFor={id} className="flex flex-wrap items-baseline gap-1.5 text-[12.5px] font-medium">
        <span className="font-mono">{p.name}</span>
        <span className="text-muted-foreground text-[11.5px] font-normal">{p.required ? "required" : "optional"}</span>
      </label>
      {p.type === "choice" ? (
        <span className="relative flex items-center">
          <select id={id} value={value} onChange={(e) => onChange(e.target.value)} className={cn(FIELD_LG, "appearance-none pr-8 font-mono text-[12.5px]")}>
            {!p.required || !p.choices.length ? <option value="">{p.default ? `default (${p.default})` : "any"}</option> : null}
            {p.choices.map((c) => (
              <option key={c} value={c}>
                {c}
              </option>
            ))}
          </select>
          <ChevronDown className="text-muted-foreground pointer-events-none absolute right-2.5 size-3.5" />
        </span>
      ) : (
        <input
          id={id}
          value={value}
          onChange={(e) => onChange(e.target.value)}
          inputMode={p.type === "int" ? "numeric" : undefined}
          placeholder={p.default ? p.default : p.type === "path" ? "whole repository" : ""}
          spellCheck={false}
          className={cn(FIELD_LG, "font-mono text-[12.5px]")}
        />
      )}
      {p.description ? <span className="text-muted-foreground text-[11.5px] leading-[1.45]">{p.description}</span> : null}
    </div>
  );
}

function TryIt({ f, onRan }: { f: FunctionInfo; onRan: (runId: string | undefined) => void }) {
  const repos = useRepoNames();
  const names = repos.names;
  const [repo, setRepo] = useState("");
  const [rev, setRev] = useState("");
  const cols = f.inputColumns;
  const [rows, setRows] = useState<string[][]>(() => [cols.map(() => "")]);
  const [args, setArgs] = useState<[string, string][]>([]);
  const [paths, setPaths] = useState<Map<string, string>>(new Map());
  const [filled, setFilled] = useState<Filled | null>(null);
  const [filling, setFilling] = useState(false);
  const [running, setRunning] = useState(false);
  const canCall = useAllowed(RPC.callFunction);
  const [result, setResult] = useState<{ res: CallResponse; sent: Record<string, string[]> } | null>(null);
  const [failed, setFailed] = useState<unknown>(null);
  const ctl = useRef<AbortController | null>(null);
  useEffect(() => () => ctl.current?.abort(), []);
  const at = repo || names[0] || "";
  const blob = !!(f.matchLanguages.length || f.matchPaths.length || num(f.matchMaxBytes));
  const used = rows.filter((r) => r.some((v) => v.trim()));

  const fill = async () => {
    if (!at) return;
    setFilling(true);
    setFailed(null);
    try {
      const commit = await commitOf(at, rev.trim() || "HEAD");
      const walk = await walkFiles(at, commit, "", 300);
      const all = walk.files.map((e) => ({ path: e.path, oid: e.oid, size: Number(e.size ?? 0n), language: e.language ?? "" }));
      const matched = blob ? matchFiles(f, all) : all;
      const take = matched.slice(0, FILL_ROWS);
      setRows(take.length ? take.map((c) => cols.map((k) => valueFor(k, c))) : [cols.map(() => "")]);
      setPaths(new Map(take.map((c) => [c.oid, c.path])));
      setFilled({ matched: matched.length, files: all.length, cut: walk.cut, commit, repo: at });
    } catch (e) {
      setFailed(e);
    } finally {
      setFilling(false);
    }
  };

  const run = async () => {
    if (!at) return;
    ctl.current?.abort();
    const c = (ctl.current = new AbortController());
    setRunning(true);
    setFailed(null);
    setResult(null);
    try {
      const commit = rev.trim() ? await commitOf(at, rev.trim()) : undefined;
      const values = cols.map((_, i) => used.map((r) => r[i] ?? ""));
      const res = await callFunction(
        f.name,
        {
          repository: at,
          commit,
          args: Object.fromEntries(args.filter(([k]) => k.trim()).map(([k, v]) => [k.trim(), v])),
          rows: cols.length ? inputBatch(cols, values) : null,
        },
        c.signal,
      );
      setResult({ res, sent: Object.fromEntries(cols.map((k, i) => [k, values[i]])) });
      onRan(res.run?.id);
    } catch (e) {
      if (!c.signal.aborted) setFailed(e);
    } finally {
      if (!c.signal.aborted) setRunning(false);
    }
  };

  const setCell = (r: number, i: number, v: string) => setRows((rs) => rs.map((row, j) => (j === r ? row.map((x, k) => (k === i ? v : x)) : row)));

  return (
    <section className={CARD} aria-label="Try it">
      <div className="flex flex-wrap items-center justify-between gap-2 border-b px-4 py-3">
        <h2 className="text-[14px] font-semibold">Try it</h2>
        <span className="text-muted-foreground text-[12px]">Calls it once on the rows below; the run is kept with the others.</span>
      </div>
      <div className="flex flex-col gap-4 px-4 py-4">
        <RepoAt
          repos={repos}
          at={at}
          rev={rev}
          onRepo={(n) => {
            setRepo(n);
            setFilled(null);
          }}
          onRev={setRev}
        />

        <div className="flex flex-col gap-2">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="text-[12.5px] font-medium">
              Input rows{" "}
              <span className="text-muted-foreground font-normal">
                {cols.length ? `· ${plural(used.length, "row")} · columns from the manifest, sent as text` : "· it reads no columns"}
              </span>
            </span>
            {cols.length ? (
              <button type="button" onClick={fill} disabled={!at || filling} className={BTN} title={blob ? "Files at that commit that the manifest's match takes" : "Files at that commit"}>
                {filling ? <LoaderCircle className="animate-spin" /> : <FileCode />}
                Fill from {at ? shortName(at).split("/").pop() : "repository"}
              </button>
            ) : null}
          </div>
          {filled ? (
            <p className="text-muted-foreground text-[12px]">
              {filled.matched
                ? `${plural(Math.min(filled.matched, FILL_ROWS), "file")} of the ${plural(filled.matched, "file")} ${blob ? "its match takes" : ""} at `
                : `None of the ${plural(filled.files, "file")} matches its manifest at `}
              <span className="font-mono">{filled.commit.slice(0, 7)}</span>
              {filled.cut ? " (only the first 300 folders were read)" : ""}.
            </p>
          ) : null}
          {cols.length ? (
            <div className="overflow-x-auto rounded-lg border">
              <table className="w-full min-w-[420px] text-left text-[12.5px]">
                <thead className="text-muted-foreground bg-muted/40 border-b text-[11.5px]">
                  <tr className="[&>th]:px-2.5 [&>th]:py-1.5 [&>th]:font-medium">
                    <th className="w-8 text-right">#</th>
                    {cols.map((c) => (
                      <th key={c} className="font-mono">
                        {c}
                      </th>
                    ))}
                    {paths.size && !cols.includes("path") ? <th>File</th> : null}
                    <th className="w-8" />
                  </tr>
                </thead>
                <tbody>
                  {rows.map((row, r) => (
                    <tr key={r} className="border-b last:border-b-0">
                      <td className="text-muted-foreground px-2.5 text-right font-mono text-[11px]">{r + 1}</td>
                      {cols.map((c, i) => (
                        <td key={c} className="px-1 py-1">
                          <input
                            value={row[i] ?? ""}
                            onChange={(e) => setCell(r, i, e.target.value)}
                            aria-label={`${c}, row ${r + 1}`}
                            spellCheck={false}
                            className="focus-visible:bg-background focus-visible:border-foreground/30 h-7 w-full min-w-[120px] rounded-md border border-transparent bg-transparent px-1.5 font-mono text-[12px] outline-none"
                          />
                        </td>
                      ))}
                      {paths.size && !cols.includes("path") ? (
                        <td className="text-muted-foreground max-w-[260px] truncate px-2.5 font-mono text-[11.5px]" title={paths.get(row[cols.indexOf("blob_oid")] ?? "")}>
                          {paths.get(row[cols.indexOf("blob_oid")] ?? "") ?? ""}
                        </td>
                      ) : null}
                      <td className="px-1 text-right">
                        <button
                          type="button"
                          aria-label={`Remove row ${r + 1}`}
                          onClick={() => setRows((rs) => (rs.length > 1 ? rs.filter((_, j) => j !== r) : [cols.map(() => "")]))}
                          className="text-muted-foreground hover:bg-accent hover:text-foreground flex size-6 items-center justify-center rounded-md"
                        >
                          <X className="size-3.5" />
                        </button>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
              <button
                type="button"
                onClick={() => setRows((rs) => [...rs, cols.map(() => "")])}
                className="text-muted-foreground hover:text-foreground hover:bg-accent/50 flex w-full items-center gap-1.5 border-t px-3 py-1.5 text-[12px]"
              >
                <Plus className="size-3.5" /> Add a row
              </button>
            </div>
          ) : null}
        </div>

        <div className="flex flex-col gap-2">
          <span className="text-[12.5px] font-medium">
            Arguments <span className="text-muted-foreground font-normal">(optional, as key and value)</span>
          </span>
          {args.map(([k, v], i) => (
            <div key={i} className="flex items-center gap-2">
              <input
                value={k}
                onChange={(e) => setArgs((a) => a.map((x, j) => (j === i ? [e.target.value, x[1]] : x)))}
                placeholder="key"
                aria-label={`Argument ${i + 1} key`}
                spellCheck={false}
                className={cn(FIELD_LG, "h-8 w-40 flex-none font-mono text-[12px]")}
              />
              <input
                value={v}
                onChange={(e) => setArgs((a) => a.map((x, j) => (j === i ? [x[0], e.target.value] : x)))}
                placeholder="value"
                aria-label={`Argument ${i + 1} value`}
                spellCheck={false}
                className={cn(FIELD_LG, "h-8 font-mono text-[12px]")}
              />
              <button
                type="button"
                aria-label={`Remove argument ${i + 1}`}
                onClick={() => setArgs((a) => a.filter((_, j) => j !== i))}
                className="text-muted-foreground hover:bg-accent hover:text-foreground flex size-7 shrink-0 items-center justify-center rounded-md"
              >
                <X className="size-3.5" />
              </button>
            </div>
          ))}
          <div>
            <button type="button" onClick={() => setArgs((a) => [...a, ["", ""]])} className={BTN}>
              <Plus /> Add an argument
            </button>
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-3 border-t pt-4">
          <ReadOnly off={!canCall}>
            <button type="button" onClick={run} disabled={!canCall || !at || running} className={BTN_PRI}>
              {running ? <LoaderCircle className="animate-spin" /> : <Play />}
              {running ? "Running…" : `Run on ${plural(cols.length ? used.length : 0, "row")}`}
            </button>
          </ReadOnly>
          {!canCall ? <span className="text-muted-foreground text-[12px]">{READ_ONLY} Runs are off here; run ahto on your own machine to try it.</span> : null}
          {!at && repos.loaded ? <span className="text-muted-foreground text-[12px]">Add a repository to the lake first: a call reads from one.</span> : null}
        </div>
        {failed ? <Refusal error={failed} /> : null}
        {result ? <CallResult res={result.res} sent={result.sent} paths={filled?.repo === at ? paths : new Map()} /> : null}
      </div>
    </section>
  );
}

/** A request the server refused or could not serve: what it means, then the server's own words. */
function Refusal({ error }: { error: unknown }) {
  const own = serverText(error);
  const plain = refusalText(error);
  return (
    <div role="alert" className="border-destructive/40 bg-destructive/5 rounded-lg border px-3 py-2.5 text-[12.5px]">
      <div className="text-destructive font-medium">{plain}</div>
      {own && own !== plain ? <div className="text-muted-foreground mt-1 font-mono text-[11.5px] break-words">{own}</div> : null}
    </div>
  );
}

function CallResult({ res, paths, sent }: { res: CallResponse; paths: Map<string, string>; sent: Record<string, string[]> }) {
  const run = res.run;
  const ok = !res.error && run?.status !== "failed";
  const t = batchTable(res.rows);
  const oidAt = t.columns.indexOf("blob_oid");
  const withPath = oidAt >= 0 && paths.size > 0 && !t.columns.includes("path");
  // The input values no output row answers, by a column both sides have (blob_oid for todo_count).
  const key = Object.keys(sent).find((c) => t.columns.includes(c));
  const back = key ? new Set(t.rows.map((r) => r[t.columns.indexOf(key)])) : null;
  const missing = key && back && ok ? [...new Set(sent[key])].filter((v) => v && !back.has(v)) : [];
  return (
    <div className="flex flex-col gap-3" aria-label="Result">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5 text-[12.5px]">
        <Pill tone={ok ? "live" : "bad"}>
          <Dot tone={ok ? "ok" : "bad"} className="size-1.5" />
          {ok ? "ok" : "failed"}
        </Pill>
        {res.cached ? (
          <Pill tone="info" title="The server had this answer for these rows and this version already">
            cached
          </Pill>
        ) : null}
        {run ? (
          <span className="text-muted-foreground font-mono text-[12px]">
            run {run.id} · {plural(num(run.rowsIn), "row")} in → {num(run.rowsOut).toLocaleString("en")} out · {msText(run.durationMs)}
          </span>
        ) : null}
      </div>
      {missing.length ? (
        <p className="text-warning text-[12.5px]">
          No row came back for {missing.length === 1 ? "this" : `${missing.length} of the`} {key}
          {missing.length === 1 ? "" : "s"} sent:{" "}
          <span className="font-mono text-[12px]">
            {missing
              .slice(0, 3)
              .map((v) => paths.get(v) ?? v)
              .join(", ")}
          </span>
          {missing.length > 3 ? ` and ${missing.length - 3} more` : ""}. The function left {missing.length === 1 ? "it" : "them"} out.
        </p>
      ) : null}
      {res.error ? (
        <div role="alert" className="border-destructive/40 bg-destructive/5 rounded-lg border px-3 py-2.5 text-[12.5px]">
          <div className="text-destructive font-medium">{failureText(res.error)}</div>
          {res.error.message ? <div className="text-muted-foreground mt-1 font-mono text-[11.5px] break-words">{res.error.message}</div> : null}
          {res.error.inputId ? <div className="text-muted-foreground mt-1 text-[11.5px]">On input {res.error.inputId}</div> : null}
        </div>
      ) : null}
      {t.columns.length ? (
        <div className="overflow-x-auto rounded-lg border">
          <table className="w-full text-left text-[12.5px]">
            <thead className="text-muted-foreground bg-muted/40 border-b text-[11.5px]">
              <tr className="[&>th]:px-2.5 [&>th]:py-1.5 [&>th]:font-medium [&>th]:whitespace-nowrap">
                {t.columns.map((c, i) => (
                  <th key={c} className={cn(t.types[i] !== undefined && /int|float/.test(typeText(t.types[i])) && "text-right")}>
                    <span className="font-mono">{c}</span> <span className="text-muted-foreground/70 font-normal">{typeText(t.types[i])}</span>
                  </th>
                ))}
                {withPath ? <th>File</th> : null}
              </tr>
            </thead>
            <tbody>
              {t.rows.slice(0, SHOW_ROWS).map((row, r) => (
                <tr key={r} className="border-b font-mono text-[12px] last:border-b-0 [&>td]:px-2.5 [&>td]:py-1.5">
                  {row.map((v, i) => (
                    <td key={i} className={cn("max-w-[320px] truncate", /int|float/.test(typeText(t.types[i])) && "text-right")} title={v ?? "null"}>
                      {v === null ? <span className="text-muted-foreground italic">null</span> : v}
                    </td>
                  ))}
                  {withPath ? (
                    <td className="text-muted-foreground max-w-[280px] truncate text-[11.5px]" title={paths.get(row[oidAt] ?? "")}>
                      {paths.get(row[oidAt] ?? "") ?? ""}
                    </td>
                  ) : null}
                </tr>
              ))}
              {!t.rows.length ? (
                <tr>
                  <td colSpan={t.columns.length + (withPath ? 1 : 0)} className="text-muted-foreground px-2.5 py-3 text-center">
                    No rows came back.
                  </td>
                </tr>
              ) : null}
            </tbody>
          </table>
          {t.rows.length > SHOW_ROWS ? (
            <div className="text-muted-foreground border-t px-3 py-1.5 text-[12px]">and {plural(t.rows.length - SHOW_ROWS, "more row")}</div>
          ) : null}
        </div>
      ) : ok ? (
        <p className="text-muted-foreground text-[12.5px]">No rows came back.</p>
      ) : null}
      {res.logs.length ? <Logs lines={res.logs} /> : null}
    </div>
  );
}

const Logs = ({ lines }: { lines: string[] }) => (
  <div>
    <div className="text-muted-foreground mb-1 text-[11.5px]">Its log</div>
    <pre className="bg-background max-h-56 overflow-auto rounded-lg border px-3 py-2 font-mono text-[11.5px] leading-[1.55] whitespace-pre-wrap">{lines.join("\n")}</pre>
  </div>
);

// ── Runs ─────────────────────────────────────────────────────────────────────

function Runs({
  f,
  runs,
  error,
  retry,
  open,
  setOpen,
}: {
  f: FunctionInfo;
  runs: FunctionRun[] | null;
  error: string | null;
  retry: () => void;
  open: string | null;
  setOpen: (id: string | null) => void;
}) {
  const now = useNow();
  const list = useMemo(() => [...(runs ?? [])].sort(newestFirst), [runs]);
  const failed = list.filter((r) => r.status !== "ok").length;
  return (
    <section className={CARD} aria-label="Runs">
      <div className="flex flex-wrap items-center justify-between gap-2 border-b px-4 py-3">
        <h2 className="flex items-center gap-2 text-[14px] font-semibold">
          Runs
          {runs ? <span className="text-muted-foreground font-mono text-[12px] font-normal">{list.length}</span> : null}
          {failed ? <Pill tone="bad">{failed} failed</Pill> : null}
        </h2>
        <span className="text-muted-foreground text-[12px]">The server keeps the last {RUNS_KEPT} in memory; a restart clears them.</span>
      </div>
      {error && !runs ? (
        <ReadFailed title="Could not read the runs" error={error} retry={retry} />
      ) : !runs ? (
        <Note>Reading the runs…</Note>
      ) : !list.length ? (
        <Note>No runs yet. Run it from Try it above.</Note>
      ) : (
        <div className="overflow-x-auto">
          <table className="w-full min-w-[640px] text-left text-[12.5px]">
            <thead className="text-muted-foreground border-b text-[11.5px]">
              <tr className="[&>th]:px-3 [&>th]:py-2 [&>th]:font-medium">
                <th className="w-6 pl-4!" />
                <th>Run</th>
                <th>Started</th>
                <th>Repository</th>
                <th className="text-right">Rows in → out</th>
                <th className="text-right">Took</th>
                <th className="pr-4!">Version</th>
              </tr>
            </thead>
            <tbody>
              {list.map((r) => (
                <RunRow key={r.id} r={r} f={f} now={now} open={open === r.id} onToggle={() => setOpen(open === r.id ? null : r.id)} />
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}

function RunRow({ r, f, now, open, onToggle }: { r: FunctionRun; f: FunctionInfo; now: number; open: boolean; onToggle: () => void }) {
  const ok = r.status === "ok";
  const at = startedMs(r);
  const older = r.version && r.version !== f.version;
  const row = useRef<HTMLTableRowElement>(null);
  useEffect(() => {
    if (open) row.current?.scrollIntoView({ block: "nearest", behavior: "smooth" });
  }, [open]);
  return (
    <>
      <tr
        ref={row}
        onClick={onToggle}
        aria-expanded={open}
        className={cn("hover:bg-accent/50 cursor-pointer border-b [&>td]:px-3 [&>td]:py-2.5", open && "bg-accent/40")}
      >
        <td className="text-muted-foreground pl-4!">{open ? <ChevronDown className="size-3.5" /> : <ChevronRight className="size-3.5" />}</td>
        <td>
          <span className="flex items-center gap-2">
            <Dot tone={ok ? "ok" : "bad"} title={ok ? "ok" : "failed"} />
            <span className="font-mono">#{r.id}</span>
            {r.cached ? <Pill tone="info">cached</Pill> : null}
            {!ok ? <span className="text-destructive text-[12px]">{r.error?.code || "failed"}</span> : null}
          </span>
        </td>
        <td title={at ? new Date(at).toISOString() : undefined}>{at ? whenText(at, now) : "–"}</td>
        <td className="max-w-[220px] truncate font-mono text-[12px]">{r.repository ? shortName(r.repository) : <span className="text-muted-foreground">–</span>}</td>
        <td className="text-right font-mono">
          {num(r.rowsIn).toLocaleString("en")} → {num(r.rowsOut).toLocaleString("en")}
        </td>
        <td className="text-right font-mono">{msText(r.durationMs)}</td>
        <td className="pr-4! font-mono text-[11.5px]" title={r.version}>
          <span className={cn(older ? "text-warning" : "text-muted-foreground")}>{shortVersion(r.version)}</span>
          {older ? <span className="text-warning ml-1.5 font-sans">earlier</span> : null}
        </td>
      </tr>
      {open ? (
        <tr className="border-b">
          <td />
          <td colSpan={6} className="px-3 pt-1 pb-4">
            <div className="flex flex-col gap-3">
              {r.error ? (
                <div className="border-destructive/40 bg-destructive/5 rounded-lg border px-3 py-2.5 text-[12.5px]">
                  <div className="text-destructive font-medium">{failureText(r.error)}</div>
                  {r.error.message ? <div className="text-muted-foreground mt-1 font-mono text-[11.5px] break-words">{r.error.message}</div> : null}
                  {r.error.inputId ? <div className="text-muted-foreground mt-1 text-[11.5px]">On input {r.error.inputId}</div> : null}
                </div>
              ) : null}
              <dl className="grid grid-cols-[96px_1fr] gap-x-2 gap-y-[6px] text-[12px]">
                <dt className="text-muted-foreground">Started</dt>
                <dd className="font-mono">{at ? new Date(at).toISOString().replace("T", " ").replace("Z", " UTC") : "–"}</dd>
                <dt className="text-muted-foreground">Repository</dt>
                <dd className="truncate font-mono">{r.repository || "none"}</dd>
                <dt className="text-muted-foreground">Version</dt>
                <dd className="truncate font-mono" title={r.version}>
                  {r.version}
                  {older ? <span className="text-warning font-sans"> (not the one added now)</span> : null}
                </dd>
                <dt className="text-muted-foreground">Answer</dt>
                <dd>{r.cached ? "From the cache: these rows ran on this version before" : "Ran the module"}</dd>
              </dl>
              {r.logs.length ? <Logs lines={r.logs} /> : <p className="text-muted-foreground text-[12px]">It logged nothing.</p>}
            </div>
          </td>
        </tr>
      ) : null}
    </>
  );
}

// ── Add or replace ────────────────────────────────────────────────────────────

type Picked = { file: File; problem?: string; name?: string };

/** The name a function.yaml gives, read the simple way (a top-level `name:` line); the server parses it in full. */
export function manifestName(text: string): string {
  const m = /^name:\s*["']?([^"'\s#]+)/m.exec(text);
  return m ? m[1] : "";
}

/** Whether a file starts as a WebAssembly module does: \0asm. */
export const isWasm = (head: Uint8Array) => head.length >= 4 && head[0] === 0 && head[1] === 0x61 && head[2] === 0x73 && head[3] === 0x6d;

async function readManifest(file: File): Promise<Picked> {
  if (file.size > 1 << 20) return { file, problem: "This is too big for a function.yaml." };
  const name = manifestName(await file.text());
  return name ? { file, name } : { file, problem: "No `name:` line in it: is this a function.yaml?" };
}

async function readModule(file: File): Promise<Picked> {
  if (file.size > UPLOAD_MAX_BYTES) return { file, problem: `It is ${bytesText(file.size)}; the server takes a module up to 64 MiB.` };
  const head = new Uint8Array(await file.slice(0, 4).arrayBuffer());
  return isWasm(head) ? { file } : { file, problem: "This is not a WebAssembly module (it does not start with \\0asm)." };
}

function AddFunctionDialog({ replace }: { replace?: string }) {
  const info = useNotifications().gateway.data?.info;
  const canAdd = useAllowed(RPC.addFunction);
  const fns = useLoad(listFunctions, "functions-in-dialog");
  const folderOk = !!info && !info.allow_remote;
  const [mode, setMode] = useState<"upload" | "folder">("upload");
  const [manifest, setManifest] = useState<Picked | null>(null);
  const [module, setModule] = useState<Picked | null>(null);
  const [folder, setFolder] = useState("");
  const [browsing, setBrowsing] = useState(false);
  const folderBox = useRef<HTMLInputElement>(null);
  const [swap, setSwap] = useState(!!replace);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<unknown>(null);
  const [stray, setStray] = useState<string[]>([]);
  const [over, setOver] = useState(false);
  const input = useRef<HTMLInputElement>(null);
  useEffect(() => {
    const esc = (e: KeyboardEvent) => e.key === "Escape" && !busy && closeAddFunction();
    addEventListener("keydown", esc);
    addEventListener("hashchange", closeAddFunction);
    return () => {
      removeEventListener("keydown", esc);
      removeEventListener("hashchange", closeAddFunction);
    };
  }, [busy]);

  const take = async (files: FileList | File[]) => {
    setErr(null);
    const left: string[] = [];
    for (const file of Array.from(files)) {
      if (/\.wasm$/i.test(file.name)) setModule(await readModule(file));
      else if (/\.ya?ml$/i.test(file.name)) setManifest(await readManifest(file));
      else left.push(file.name);
    }
    setStray(left);
  };

  const name = manifest?.name ?? "";
  const taken = !!name && (fns.data ?? []).some((f) => f.name === name);
  const other = !!replace && !!name && name !== replace;
  const ready = mode === "upload" ? !!manifest && !!module && !manifest.problem && !module.problem : !!folder.trim();

  const send = async (withReplace = swap) => {
    setBusy(true);
    setErr(null);
    try {
      const res =
        mode === "upload" && manifest && module
          ? await addFunction(manifest.file, module.file, withReplace)
          : await addFunctionFolder(folder.trim(), withReplace);
      const added = res.function?.name ?? name;
      lastAdded = { name: added, replaced: res.replaced, at: Date.now() };
      location.hash = functionAt(added).slice(1);
      closeAddFunction();
    } catch (e) {
      setErr(e);
      setBusy(false);
    }
  };

  const title = replace ? `Replace ${replace}` : "Add a function";
  return (
    <div
      className="fixed inset-0 z-50 flex items-start justify-center overflow-y-auto bg-black/50 px-4 pt-[10vh] pb-8"
      onPointerDown={(e) => e.target === e.currentTarget && !busy && closeAddFunction()}
    >
      <div role="dialog" aria-modal aria-label={title} className="bg-card text-foreground w-full max-w-[560px] overflow-hidden rounded-[14px] border shadow-2xl">
        <div className="flex items-center justify-between border-b px-5 py-3.5">
          <h2 className="text-[15px] font-semibold">{title}</h2>
          <CloseButton onClick={closeAddFunction} disabled={busy} />
        </div>
        <div className="flex flex-col gap-5 px-5 py-5">
          {folderOk ? (
            <Seg
              label="From where"
              value={mode}
              onChange={(m) => {
                setMode(m);
                setErr(null);
              }}
              options={[
                ["upload", "Upload the files"],
                ["folder", "Folder on this Mac"],
              ]}
            />
          ) : null}
          {mode === "upload" ? (
            <div className="flex flex-col gap-2">
              <div
                onDragOver={(e: DragEvent) => {
                  e.preventDefault();
                  setOver(true);
                }}
                onDragLeave={() => setOver(false)}
                onDrop={(e: DragEvent) => {
                  e.preventDefault();
                  setOver(false);
                  void take(e.dataTransfer.files);
                }}
                className={cn(
                  "flex flex-col items-center gap-2 rounded-xl border border-dashed px-4 py-5 text-center transition-colors",
                  over ? "border-foreground/50 bg-accent/60" : "bg-background",
                )}
              >
                <Upload className="text-muted-foreground size-5" />
                <div className="text-[13px]">Drop function.yaml and its .wasm module here</div>
                <button type="button" onClick={() => input.current?.click()} className={BTN}>
                  Choose files…
                </button>
                <input
                  ref={input}
                  type="file"
                  multiple
                  accept=".yaml,.yml,.wasm,application/wasm"
                  className="hidden"
                  aria-label="function.yaml and module"
                  onChange={(e) => {
                    if (e.target.files) void take(e.target.files);
                    e.target.value = "";
                  }}
                />
              </div>
              <FileSlot icon={<FileCode />} what="function.yaml" picked={manifest} onClear={() => setManifest(null)} note={name ? `names ${name}` : undefined} />
              <FileSlot icon={<Package />} what="Module (.wasm)" picked={module} onClear={() => setModule(null)} />
              {stray.length ? (
                <p className="text-warning text-[12px]">
                  Left out {stray.join(", ")}: only a .yaml or .yml manifest and a .wasm module are taken.
                </p>
              ) : null}
            </div>
          ) : (
            <div className="flex flex-col gap-2">
              <label htmlFor="function-folder" className="text-[13px] font-medium">
                Folder on this Mac
              </label>
              <div className="flex gap-2">
                <input
                  id="function-folder"
                  ref={folderBox}
                  autoFocus
                  value={folder}
                  onChange={(e) => setFolder(e.target.value)}
                  placeholder="~/code/my-function"
                  spellCheck={false}
                  className={cn(FIELD_LG, "flex-1 font-mono text-[12.5px]")}
                />
                <BrowseButton open={browsing} onToggle={() => setBrowsing((b) => !b)} controls="function-folder-browser" />
              </div>
              {browsing ? (
                <FolderBrowser
                  id="function-folder-browser"
                  start={folder}
                  onChoose={(p) => {
                    setFolder(p);
                    setBrowsing(false);
                    folderBox.current?.focus();
                  }}
                  onClose={() => {
                    setBrowsing(false);
                    folderBox.current?.focus();
                  }}
                />
              ) : null}
              <span className="text-muted-foreground text-[12px] leading-5">
                The folder holds function.yaml and the module it names. The server reads it itself, so this works only while it serves this Mac alone.
              </span>
            </div>
          )}
          <div className="flex items-center justify-between gap-4">
            <span>
              <span className="block text-[13px] font-medium">Replace one of the same name</span>
              <span className="text-muted-foreground block text-[12px]">
                {taken && !swap
                  ? `A function named ${name} is already here: turn this on to replace it.`
                  : "Off, adding a name that is taken is refused."}
              </span>
            </span>
            <Switch on={swap} label="Replace one of the same name" onChange={setSwap} />
          </div>
          {other ? (
            <p className="text-warning text-[12.5px]">
              This function.yaml names <span className="font-mono">{name}</span>, not <span className="font-mono">{replace}</span>: it adds or replaces{" "}
              <span className="font-mono">{name}</span>, and {replace} stays as it is.
            </p>
          ) : null}
          {err ? (
            <div className="flex flex-col gap-2">
              <Refusal error={err} />
              {err instanceof ApiError && err.code === "already_exists" && !swap ? (
                <div>
                  <button
                    type="button"
                    onClick={() => {
                      setSwap(true);
                      void send(true);
                    }}
                    className={BTN}
                  >
                    <Replace /> Replace it
                  </button>
                </div>
              ) : null}
            </div>
          ) : null}
        </div>
        <div className="flex items-center justify-between gap-2 border-t px-5 py-3.5">
          <span className="text-muted-foreground text-[11.5px] max-sm:hidden">{canAdd ? "The server checks and compiles the module before it keeps it." : READ_ONLY}</span>
          <div className="ml-auto flex gap-2">
            <button type="button" onClick={closeAddFunction} disabled={busy} className={BTN}>
              Cancel
            </button>
            <button type="button" onClick={() => void send()} disabled={!canAdd || !ready || busy} className={BTN_PRI}>
              {busy ? <LoaderCircle className="animate-spin" /> : <Upload />}
              {busy ? "Adding…" : swap && (taken || replace) ? "Replace" : "Add"}
            </button>
          </div>
        </div>
      </div>
    </div>
  );
}

function FileSlot({ icon, what, picked, onClear, note }: { icon: ReactNode; what: string; picked: Picked | null; onClear: () => void; note?: string }) {
  return (
    <div className={cn("flex items-center gap-2.5 rounded-lg border px-3 py-2 text-[12.5px] [&>svg]:size-4 [&>svg]:shrink-0", picked?.problem && "border-destructive/40")}>
      {icon}
      <span className="min-w-0 flex-1">
        <span className="text-muted-foreground block text-[11.5px]">{what}</span>
        {picked ? (
          <>
            <span className="block truncate font-mono text-[12px]">
              {picked.file.name} <span className="text-muted-foreground">· {bytesText(picked.file.size)}</span>
              {note && !picked.problem ? <span className="text-muted-foreground"> · {note}</span> : null}
            </span>
            {picked.problem ? <span className="text-destructive block text-[12px]">{picked.problem}</span> : null}
          </>
        ) : (
          <span className="text-muted-foreground block">Not chosen yet</span>
        )}
      </span>
      {picked ? (
        <button type="button" onClick={onClear} aria-label={`Clear ${what}`} className="text-muted-foreground hover:bg-accent hover:text-foreground flex size-6 items-center justify-center rounded-md">
          <X className="size-3.5" />
        </button>
      ) : null}
    </div>
  );
}
