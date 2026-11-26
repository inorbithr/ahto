// The API explorer at /docs/api (atlas/prd/0003): every route of the gateway's OpenAPI document (src/protocol/openapi.go)
// with its names on each surface, a form that sends a real request to this gateway, the answer as it came (a stream's
// events as they come), and the same request as curl, fetch, Go and JSON-RPC. The pure part is in openapi.ts.
import { cn } from "@inorbithr/ui/frame/cn";
import { ArrowRight, Braces, CircleStop, Play, RotateCcw } from "lucide-react";
import { type ReactNode, useEffect, useMemo, useRef, useState } from "react";
import { API, allowedBy, READ_ONLY, sseEvents, type Info } from "../api.ts";
import { Markdown } from "../markdown.tsx";
import { ReadOnly, useNotifications } from "../notifications.tsx";
import {
  buildUrl,
  dropEmpty,
  missing,
  pretty,
  samples,
  skeleton,
  typeLabel,
  type Operation,
  type Param,
  type Schema,
  type Spec,
  type Values,
} from "../openapi.ts";
import { EYEBROW, Facts, FIELD, Note, outlineButton, PICKED, Pill, primaryButton, Seg } from "../parts.tsx";

export const METHOD_TONE: Record<Operation["method"], string> = {
  GET: "text-success",
  POST: "text-[var(--tone-blue)]",
  PUT: "text-warning",
  PATCH: "text-warning",
  DELETE: "text-destructive",
};

function Method({ m, className }: { m: Operation["method"]; className?: string }) {
  return <span className={cn("inline-block w-10 shrink-0 font-mono text-[10.5px] font-semibold", METHOD_TONE[m], className)}>{m}</span>;
}

/** A Markdown code fence around `text`, longer than any run of backquotes inside it. */
export const fenced = (lang: string, text: string) => {
  const run = Math.max(2, ...[...text.matchAll(/`+/g)].map((m) => m[0].length));
  const f = "`".repeat(run + 1);
  return `${f}${lang}\n${text}\n${f}`;
};

/** The first sentence of a description, without Markdown's marks. */
const firstLine = (s: string) =>
  (s.split(/\n\s*\n/)[0] ?? "")
    .replace(/\[([^\]]*)\]\([^)]*\)/g, "$1")
    .replace(/[`*_]/g, "")
    .replace(/\s+/g, " ")
    .trim();

/** Where the samples send: this machine's gateway as it listens when it is local, else this page's own /api. */
function sampleBase(info: Info | undefined): { base: string; rpc: string | null } {
  const surface = info?.surfaces.find((s) => s.name === "jsonrpc")?.path;
  const base = info?.local && info.listen ? `${info.tls ? "https" : "http"}://${info.listen.replace(/^:/, "127.0.0.1:")}` : location.origin + API;
  return { base, rpc: surface ? base + surface : null };
}

/** The request as code: curl, fetch, Go and, when the gateway serves it, JSON-RPC. The explorer and a function's
 *  Try it (views/functions.tsx) both show it. */
export function RequestCode({ op, values, body }: { op: Operation; values: Values; body: unknown }) {
  const info = useNotifications().gateway.data?.info;
  const [lang, setLang] = useState("curl");
  const { base, rpc } = sampleBase(info);
  const code = samples(op, values, body, base, rpc ?? `${base}/rpc`).filter((s) => rpc || s.label !== "JSON-RPC");
  const shown = code.find((c) => c.label === lang) ?? code[0]!;
  return (
    <div className="flex min-w-0 flex-col gap-2">
      <div className="flex items-center justify-between gap-2">
        <Seg label="The request as code" value={shown.label} options={code.map((c) => [c.label, c.label])} onChange={setLang} />
      </div>
      <Markdown text={fenced(shown.lang, shown.code)} front="hide" className="[&_pre]:max-h-80" />
      {info && !info.local ? <p className="text-muted-foreground text-[12px]">The samples call this site's gateway at {base}.</p> : null}
    </div>
  );
}

// ── The index ────────────────────────────────────────────────────────────────

export function ApiIndex({ spec, ops, slugs }: { spec: { data: Spec | null; error: string | null; loading: boolean }; ops: Operation[]; slugs: Map<Operation, string> }) {
  const info = useNotifications().gateway.data?.info;
  const tags = [...new Set(ops.map((o) => o.tag))];
  const refused = ops.filter((o) => !allowedBy(info, o.full)).length;
  return (
    <div className="mx-auto flex max-w-5xl flex-col gap-8 px-5 py-8 sm:px-8 lg:py-10">
      <section className="flex flex-col gap-2">
        <p className={EYEBROW}>API</p>
        <h1 className="text-[28px] leading-tight font-semibold tracking-tight">API explorer</h1>
        <p className="text-muted-foreground max-w-2xl text-[14px] text-pretty">
          Every route this gateway serves, read from its own OpenAPI document. Each one has a form that sends a real request here, the answer as it comes, and the same call
          in curl, fetch, Go and JSON-RPC. The names it has as an rpc, a JSON-RPC method and an MCP tool are on its page.
        </p>
        <p className="text-muted-foreground flex flex-wrap items-center gap-x-4 gap-y-1 text-[12.5px]">
          <a href={`${API}/openapi.json`} target="_blank" rel="noreferrer" className="hover:text-foreground inline-flex items-center gap-1.5 underline-offset-4 hover:underline">
            <Braces className="size-3.5" /> The OpenAPI document
          </a>
          {refused ? (
            <span title={READ_ONLY}>
              This ahto is read-only: it refuses {refused} of {ops.length} operations.
            </span>
          ) : null}
        </p>
      </section>
      {spec.error && !spec.data ? <Note>The gateway did not send its API: {spec.error}</Note> : null}
      {spec.loading && !spec.data ? <Note>Reading the gateway's API…</Note> : null}
      {tags.map((t) => (
        <section key={t} className="flex flex-col gap-2">
          <h2 className="font-mono text-[13px] font-semibold">{t}</h2>
          <ul className="flex flex-col divide-y rounded-xl border">
            {ops
              .filter((o) => o.tag === t)
              .map((o) => (
                <li key={slugs.get(o)}>
                  <a href={`/docs/api/${slugs.get(o)}`} className="hover:bg-muted/40 group flex items-start gap-3 px-4 py-2.5 transition-colors">
                    <Method m={o.method} className="pt-0.5" />
                    <span className="min-w-0 flex-1">
                      <span className="flex flex-wrap items-baseline gap-x-3">
                        <span className="text-[13.5px] font-medium">{o.name}</span>
                        <code className="text-muted-foreground min-w-0 truncate font-mono text-[12px]">{o.path}</code>
                        {o.stream ? <Pill>stream</Pill> : null}
                        {!allowedBy(info, o.full) ? <Pill tone="warn">refused here</Pill> : null}
                      </span>
                      {o.description ? <span className="text-muted-foreground line-clamp-1 text-[12.5px]">{firstLine(o.description)}</span> : null}
                    </span>
                    <ArrowRight className="text-muted-foreground mt-1 size-3.5 shrink-0 opacity-0 transition-opacity group-hover:opacity-100" />
                  </a>
                </li>
              ))}
          </ul>
        </section>
      ))}
    </div>
  );
}

// ── One operation ────────────────────────────────────────────────────────────

/** What came back. A stream's events are kept as they arrive, up to CAP. */
type Answer = {
  status: number;
  ok: boolean;
  type: string;
  ms: number;
  bytes: number;
  text: string;
  events?: { event: string; data: string }[];
  done: boolean;
  /** The request failed before an answer: the network, or the person stopped it. */
  fault?: string;
};
const CAP = 500;
const BIG = 200_000;

export function ApiOperation({ op }: { op: Operation }) {
  const info = useNotifications().gateway.data?.info;
  const allowed = allowedBy(info, op.full);
  const start = useMemo(() => (op.body ? JSON.stringify(skeleton(op.body), null, 2) : ""), [op]);
  const [values, setValues] = useState<Values>({});
  const [text, setText] = useState(start);
  const [answer, setAnswer] = useState<Answer | null>(null);
  const ctl = useRef<AbortController | null>(null);
  useEffect(() => () => ctl.current?.abort(), []);

  const parsed = useMemo((): { ok: true; body: unknown } | { ok: false; error: string } => {
    if (!op.body) return { ok: true, body: undefined };
    try {
      return { ok: true, body: text.trim() ? JSON.parse(text) : {} };
    } catch (e) {
      return { ok: false, error: e instanceof Error ? e.message : "not JSON" };
    }
  }, [op.body, text]);
  const body = parsed.ok && op.body ? dropEmpty(parsed.body) : undefined;
  const lacking = missing(op, values);
  const running = !!answer && !answer.done;
  const why = !allowed ? READ_ONLY : lacking.length ? `Fill in ${lacking.join(", ")}` : !parsed.ok ? "The body is not JSON" : "";

  async function send() {
    if (why || running) return;
    ctl.current?.abort();
    const c = new AbortController();
    ctl.current = c;
    const t0 = performance.now();
    const at = (a: Omit<Answer, "ms">) => setAnswer({ ...a, ms: Math.round(performance.now() - t0) });
    setAnswer({ status: 0, ok: false, type: "", ms: 0, bytes: 0, text: "", done: false });
    try {
      const res = await fetch(API + buildUrl(op, values), {
        method: op.method,
        headers: { accept: op.stream ? "text/event-stream" : "application/json", ...(op.method !== "GET" ? { "content-type": "application/json" } : {}) },
        body: op.method !== "GET" ? JSON.stringify(body ?? {}) : undefined,
        signal: c.signal,
      });
      const type = res.headers.get("content-type") ?? "";
      const head = { status: res.status, ok: res.ok, type };
      if (type.startsWith("text/event-stream") && res.body) {
        const reader = res.body.pipeThrough(new TextDecoderStream()).getReader();
        let buf = "";
        let bytes = 0;
        const events: Answer["events"] = [];
        for (;;) {
          const { value, done } = await reader.read();
          if (done) break;
          bytes += new TextEncoder().encode(value).length;
          const got = sseEvents(buf + value);
          buf = got.rest;
          events.push(...got.events);
          const full = events.length >= CAP || got.events.some((e) => e.event === "end");
          at({ ...head, bytes, text: "", events: events.slice(0, CAP), done: false });
          if (full) {
            if (events.length >= CAP) await reader.cancel();
            break;
          }
        }
        at({ ...head, bytes, text: "", events: events.slice(0, CAP), done: true });
      } else {
        const raw = await res.text();
        at({ ...head, bytes: new TextEncoder().encode(raw).length, text: raw, done: true });
      }
    } catch (e) {
      const stopped = c.signal.aborted;
      setAnswer((a) => ({
        ...(a ?? { status: 0, ok: false, type: "", bytes: 0, text: "" }),
        ms: Math.round(performance.now() - t0),
        done: true,
        fault: stopped ? "Stopped." : `No answer: ${e instanceof Error ? e.message : String(e)}`,
      }));
    }
  }

  return (
    <div className="mx-auto flex max-w-7xl flex-col gap-8 px-5 py-8 sm:px-8 lg:py-10">
      <header className="flex flex-col gap-3">
        <p className={EYEBROW}>
          <a href="/docs/api" className="hover:text-foreground">
            API
          </a>{" "}
          / {op.tag}
        </p>
        <h1 className="text-[26px] leading-tight font-semibold tracking-tight">{op.name}</h1>
        <p className="flex flex-wrap items-center gap-2">
          <span className="bg-muted/50 flex min-w-0 items-center gap-2 rounded-lg border px-2.5 py-1">
            <Method m={op.method} className="w-auto" />
            <code className="min-w-0 truncate font-mono text-[12.5px]">{API + op.path}</code>
          </span>
          {op.stream ? <Pill title="The answer comes as server-sent events: message, error, end">stream</Pill> : null}
          {!allowed ? <Pill tone="warn" title={READ_ONLY}>refused here</Pill> : null}
        </p>
      </header>

      <div className="grid gap-8 lg:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]">
        <div className="flex min-w-0 flex-col gap-7">
          {op.description ? <Markdown text={op.description} front="hide" /> : null}
          <Block title="Names">
            <Facts
              rows={[
                ["REST", `${op.method} ${API}${op.path}`],
                ["rpc", op.canonical],
                ["JSON-RPC", op.short],
                ["MCP tool", op.tool],
                ["gRPC", op.full.replace(/\.([^.]+)$/, "/$1")],
              ]}
            />
          </Block>

          {op.params.length ? (
            <Block title="Parameters">
              <div className="flex flex-col gap-3">
                {op.params.map((p) => (
                  <ParamField key={`${p.in}:${p.name}`} p={p} value={values[p.name]} onChange={(v) => setValues((s) => ({ ...s, [p.name]: v }))} />
                ))}
              </div>
            </Block>
          ) : null}

          {op.body ? (
            <Block
              title="Body"
              aside={
                <button type="button" className={outlineButton} onClick={() => setText(start)} disabled={text === start}>
                  <RotateCcw /> Reset
                </button>
              }
            >
              <textarea
                value={text}
                onChange={(e) => setText(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) {
                    e.preventDefault();
                    void send();
                  }
                }}
                spellCheck={false}
                aria-label="The request's JSON body"
                rows={Math.min(18, Math.max(4, text.split("\n").length + 1))}
                className={cn(FIELD, "h-auto resize-y py-2 font-mono text-[12.5px] leading-5", !parsed.ok && "border-destructive/60")}
              />
              {!parsed.ok ? <p className="text-destructive mt-1.5 text-[12px]">{parsed.error}</p> : null}
              <p className="text-muted-foreground mt-1.5 text-[12px]">Empty strings are left out when sent. A field you leave out takes its default.</p>
              <details className="mt-3">
                <summary className="text-muted-foreground hover:text-foreground cursor-pointer text-[12.5px]">The body's fields</summary>
                <div className="mt-2">
                  <Fields s={op.body} />
                </div>
              </details>
            </Block>
          ) : null}

          {op.response ? (
            <details>
              <summary className={cn(EYEBROW, "hover:text-foreground cursor-pointer")}>{op.stream ? "Each event's fields" : "The answer's fields"}</summary>
              <div className="mt-2">
                <Fields s={op.response} />
              </div>
            </details>
          ) : null}
        </div>

        <div className="flex min-w-0 flex-col gap-5 lg:sticky lg:top-6 lg:self-start">
          <RequestCode op={op} values={values} body={body} />

          <div className="flex flex-wrap items-center gap-2">
            <ReadOnly off={!allowed}>
              <button type="button" className={primaryButton} onClick={() => void send()} disabled={!!why || running} title={why || "Send the request to this gateway (⌘↵ in the body)"}>
                <Play /> Send
              </button>
            </ReadOnly>
            {running ? (
              <button type="button" className={outlineButton} onClick={() => ctl.current?.abort()}>
                <CircleStop /> Stop
              </button>
            ) : null}
            {why && allowed ? <span className="text-muted-foreground text-[12.5px]">{why}.</span> : null}
          </div>

          {answer ? <AnswerView a={answer} stream={op.stream} /> : null}
        </div>
      </div>
    </div>
  );
}

function Block({ title, aside, children }: { title: string; aside?: ReactNode; children: ReactNode }) {
  return (
    <section className="flex flex-col gap-2.5">
      <div className="flex min-h-8 items-center justify-between gap-3">
        <h2 className={EYEBROW}>{title}</h2>
        {aside}
      </div>
      {children}
    </section>
  );
}

/** One parameter: a list for an enum or a boolean, chips for an enum list, else text (a list's items split at commas). */
function ParamField({ p, value, onChange }: { p: Param; value: string | string[] | undefined; onChange: (v: string | string[]) => void }) {
  const s = p.schema;
  const id = `param-${p.in}-${p.name}`;
  const need = p.required || p.in === "path";
  let field: ReactNode;
  if (s.type === "array" && s.items?.enum) {
    const on = Array.isArray(value) ? value : [];
    field = (
      <div className="flex flex-wrap gap-1.5" role="group" aria-labelledby={`${id}-label`}>
        {s.items.enum.map((v) => {
          const picked = on.includes(v);
          return (
            <button
              key={v}
              type="button"
              aria-pressed={picked}
              onClick={() => onChange(picked ? on.filter((x) => x !== v) : [...on, v])}
              className={cn("h-7 rounded-md border px-2 font-mono text-[11.5px] transition-colors", picked ? PICKED : "text-muted-foreground hover:text-foreground")}
            >
              {v}
            </button>
          );
        })}
      </div>
    );
  } else if (s.enum || s.type === "boolean") {
    const options = s.enum ?? ["true", "false"];
    field = (
      <select id={id} value={typeof value === "string" ? value : ""} onChange={(e) => onChange(e.target.value)} className={cn(FIELD, "font-mono text-[12.5px]")}>
        <option value="">—</option>
        {options.map((v) => (
          <option key={v} value={v}>
            {v}
          </option>
        ))}
      </select>
    );
  } else {
    const list = s.type === "array";
    field = (
      <input
        id={id}
        value={Array.isArray(value) ? value.join(", ") : (value ?? "")}
        onChange={(e) => onChange(list ? e.target.value.split(",").map((x) => x.trim()) : e.target.value)}
        inputMode={s.type === "integer" || s.type === "number" ? "numeric" : undefined}
        placeholder={list ? "a, b, c" : s.format ?? s.type ?? ""}
        className={cn(FIELD, "font-mono text-[12.5px]")}
      />
    );
  }
  return (
    <div className="flex flex-col gap-1">
      <label id={`${id}-label`} htmlFor={id} className="flex flex-wrap items-baseline gap-x-2 text-[12.5px]">
        <code className="font-mono font-medium">{p.name}</code>
        <span className="text-muted-foreground font-mono text-[11px]">
          {typeLabel(s)} · {p.in}
        </span>
        {need ? <span className="text-destructive text-[11px]">required</span> : null}
      </label>
      {field}
      {p.description ? <p className="text-muted-foreground text-[12px] text-pretty">{firstLine(p.description)}</p> : null}
    </div>
  );
}

/** A schema's fields as a table, nested objects indented, three levels deep. */
function Fields({ s, depth = 0 }: { s: Schema; depth?: number }) {
  const props = Object.entries(s.properties ?? {});
  if (!props.length) return <p className="text-muted-foreground text-[12.5px]">{typeLabel(s) || "No fields."}</p>;
  return (
    <ul className={cn("flex flex-col", depth ? "ml-3 border-l pl-3" : "divide-y rounded-lg border")}>
      {props.map(([name, f]) => {
        const inner = f.type === "array" ? f.items : f;
        return (
          <li key={name} className={cn("flex flex-col gap-0.5", depth ? "py-1" : "px-3 py-2")}>
            <span className="flex flex-wrap items-baseline gap-x-2">
              <code className="font-mono text-[12.5px] font-medium">{name}</code>
              <span className="text-muted-foreground font-mono text-[11px]">{typeLabel(f)}</span>
            </span>
            {f.description ? <span className="text-muted-foreground text-[12px] text-pretty">{firstLine(f.description)}</span> : null}
            {inner?.enum ? <span className="text-muted-foreground font-mono text-[11px] break-words">{inner.enum.join(" · ")}</span> : null}
            {inner?.properties && depth < 2 ? <Fields s={inner} depth={depth + 1} /> : null}
          </li>
        );
      })}
    </ul>
  );
}

const size = (n: number) => (n < 1024 ? `${n} B` : n < 1024 * 1024 ? `${(n / 1024).toFixed(1)} KB` : `${(n / 1024 / 1024).toFixed(1)} MB`);

/** A gateway Problem in a body: code, message, details. */
function problemOf(text: string): { code: string; message: string } | null {
  try {
    const p = JSON.parse(text) as { code?: unknown; message?: unknown };
    return typeof p.message === "string" ? { code: typeof p.code === "string" ? p.code : "", message: p.message } : null;
  } catch {
    return null;
  }
}

function AnswerView({ a, stream }: { a: Answer; stream: boolean }) {
  const problem = !a.ok && a.text ? problemOf(a.text) : null;
  const body = a.text ? pretty(a.text, a.type) : "";
  const json = /json/.test(a.type);
  return (
    <section aria-live="polite" className="flex flex-col gap-2.5">
      <div className="flex flex-wrap items-center gap-2 text-[12.5px]">
        <h2 className={EYEBROW}>Answer</h2>
        {a.status ? <Pill tone={a.ok ? "live" : "bad"}>{a.status}</Pill> : null}
        {a.done ? <span className="text-muted-foreground font-mono text-[11.5px]">{a.ms} ms</span> : <span className="text-muted-foreground text-[12px]">waiting…</span>}
        {a.bytes ? <span className="text-muted-foreground font-mono text-[11.5px]">{size(a.bytes)}</span> : null}
        {a.type ? <span className="text-muted-foreground truncate font-mono text-[11.5px]">{a.type.split(";")[0]}</span> : null}
      </div>
      {a.fault ? <p className="text-muted-foreground text-[13px]">{a.fault}</p> : null}
      {problem ? (
        <div className="border-destructive/40 bg-destructive/5 rounded-lg border px-3 py-2.5">
          <p className="text-destructive font-mono text-[11.5px]">{problem.code || "error"}</p>
          <p className="text-[13px]">{problem.message}</p>
        </div>
      ) : null}
      {a.events ? (
        <ol className="bg-muted/30 flex max-h-[32rem] flex-col divide-y overflow-auto rounded-lg border font-mono text-[11.5px]">
          {a.events.map((e, i) => (
            <li key={i} className="flex gap-3 px-3 py-1.5">
              <span className={cn("w-14 shrink-0", e.event === "error" ? "text-destructive" : e.event === "end" ? "text-muted-foreground" : "text-success")}>{e.event}</span>
              <span className="min-w-0 break-all whitespace-pre-wrap">{e.data}</span>
            </li>
          ))}
          {!a.events.length && a.done ? <li className="text-muted-foreground px-3 py-2">No events.</li> : null}
          {a.events.length >= CAP ? <li className="text-muted-foreground px-3 py-2">The first {CAP} events; the rest were left.</li> : null}
        </ol>
      ) : body ? (
        body.length < BIG && json ? (
          <Markdown text={fenced("json", body)} front="hide" className="[&_pre]:max-h-[32rem]" />
        ) : (
          <pre className="bg-muted/30 max-h-[32rem] overflow-auto rounded-lg border p-3 font-mono text-[11.5px] whitespace-pre-wrap">{body.length > BIG * 5 ? `${body.slice(0, BIG * 5)}\n…` : body}</pre>
        )
      ) : a.done && !a.fault && !stream ? (
        <p className="text-muted-foreground text-[12.5px]">An empty body.</p>
      ) : null}
    </section>
  );
}
