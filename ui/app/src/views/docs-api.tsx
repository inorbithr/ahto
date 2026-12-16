// The API explorer at /docs/api (atlas/prd/0003): every route of the gateway's OpenAPI document (src/protocol/openapi.go)
// with its names on each surface, a form that sends a real request to this gateway, the answer as it came (a stream's
// events as they come), and the same request on every surface the gateway serves: curl, fetch and Go over REST, JSON-RPC,
// GraphQL, WebSocket, MQTT, MCP and gRPC. Send goes over the surface of the tab that is open (surface-call.ts); the pure
// part is in openapi.ts.
import { cn } from "@inorbithr/ui/frame/cn";
import { ArrowRight, Bot, Braces, CircleStop, Lock, Play, RotateCcw, Search, Waypoints } from "lucide-react";
import { type CSSProperties, type ReactNode, useEffect, useMemo, useRef, useState } from "react";
import { API, allowedBy, READ_ONLY, type Info } from "../api.ts";
import { Markdown } from "../markdown.tsx";
import { ReadOnly, useNotifications } from "../notifications.tsx";
import {
  dropEmpty,
  firstLine,
  matches,
  missing,
  pretty,
  samples,
  skeleton,
  summaryOf,
  typeLabel,
  type Operation,
  type Param,
  type Sample,
  type Schema,
  type Spec,
  type Values,
} from "../openapi.ts";
import { CopyButton, EYEBROW, Facts, FIELD, Note, outlineButton, PICKED, Pill, primaryButton, ReadFailed, ScrollStrip, Seg } from "../parts.tsx";
import { SURFACES } from "../settings-data.ts";
import { type Answer, CAP, sendOver } from "../surface-call.ts";

export const METHOD_TONE: Record<Operation["method"], string> = {
  GET: "text-success",
  POST: "text-[var(--tone-blue)]",
  PUT: "text-warning",
  PATCH: "text-warning",
  DELETE: "text-destructive",
};

/** An HTTP method as a small chip tinted in its colour: the explorer, an operation's page and the docs' sidebar. */
export function Method({ m, className }: { m: Operation["method"]; className?: string }) {
  return (
    <span className={cn("inline-block w-11 shrink-0 rounded-[5px] bg-current/10 py-px text-center font-mono text-[10.5px] font-semibold tracking-wide", METHOD_TONE[m], className)}>
      {m}
    </span>
  );
}

/** How many operations use each method, as chips with their counts (the docs overview and the explorer's head). */
export function MethodCounts({ ops }: { ops: Operation[] }) {
  const methods = [...new Set(ops.map((o) => o.method))].map((m) => [m, ops.filter((o) => o.method === m).length] as const);
  return (
    <span className="flex flex-wrap gap-1.5">
      {methods.map(([m, n]) => (
        <span key={m} className="bg-muted/60 inline-flex items-center gap-1.5 rounded-md py-0.5 pr-2 pl-0.5">
          <Method m={m} />
          <span className="text-muted-foreground font-mono text-[12px] tabular-nums">{n}</span>
        </span>
      ))}
    </span>
  );
}

/** A card's entrance delay, so cards in a row rise in turn (the docs-rise class in styles.css). */
export const rise = (i: number): CSSProperties => ({ animationDelay: `${i * 70}ms` });

/** The docs' hero surface: a card with an amber and blue glow and a faint grid (the overview and the explorer). */
export function HeroCard({ children }: { children: ReactNode }) {
  return (
    <section className="bg-card relative isolate overflow-hidden rounded-2xl border shadow-sm">
      <div
        aria-hidden
        className="docs-glow pointer-events-none absolute inset-0 -z-10"
        style={{
          background:
            "radial-gradient(60% 80% at 0% 0%, color-mix(in oklab, var(--brand-amber) 16%, transparent), transparent 70%), radial-gradient(50% 70% at 100% 100%, color-mix(in oklab, var(--tone-blue) 14%, transparent), transparent 70%)",
        }}
      />
      <div
        aria-hidden
        className="pointer-events-none absolute inset-0 -z-10 opacity-60"
        style={{
          backgroundImage:
            "linear-gradient(to right, color-mix(in oklab, var(--border) 70%, transparent) 1px, transparent 1px), linear-gradient(to bottom, color-mix(in oklab, var(--border) 70%, transparent) 1px, transparent 1px)",
          backgroundSize: "28px 28px",
          maskImage: "radial-gradient(ellipse at 70% 50%, black 10%, transparent 75%)",
          WebkitMaskImage: "radial-gradient(ellipse at 70% 50%, black 10%, transparent 75%)",
        }}
      />
      {children}
    </section>
  );
}

/** A Markdown code fence around `text`, longer than any run of backquotes inside it. */
export const fenced = (lang: string, text: string) => {
  const run = Math.max(2, ...[...text.matchAll(/`+/g)].map((m) => m[0].length));
  const f = "`".repeat(run + 1);
  return `${f}${lang}\n${text}\n${f}`;
};

/** Where the samples send: this machine's gateway as it listens when it is local, else this page's own /api. */
function sampleBase(info: Info | undefined): { base: string; rpc: string | null } {
  const surface = info?.surfaces.find((s) => s.name === "jsonrpc")?.path;
  const base = info?.local && info.listen ? `${info.tls ? "https" : "http"}://${info.listen.replace(/^:/, "127.0.0.1:")}` : location.origin + API;
  return { base, rpc: surface ? base + surface : null };
}

/** The request on each surface this gateway serves, for the samples' tabs. */
function useSamples(op: Operation, values: Values, body: unknown): { code: Sample[]; base: string; info: Info | undefined } {
  const info = useNotifications().gateway.data?.info;
  const { base, rpc } = sampleBase(info);
  const code = samples(op, values, body, base, rpc ?? `${base}/rpc`, info?.surfaces ?? []).filter((s) => rpc || s.label !== "JSON-RPC");
  return { code, base, info };
}

/** The request as code: curl, fetch and Go, and the gateway's other surfaces (JSON-RPC, GraphQL, WebSocket, MQTT, MCP,
 *  gRPC) where it serves them. The explorer and a function's Try it (views/functions.tsx) both show it; the explorer
 *  holds the tab (`lang`), so Send goes over the surface shown. */
export function RequestCode({ op, values, body, lang: held, onLang }: { op: Operation; values: Values; body: unknown; lang?: string; onLang?: (l: string) => void }) {
  const { code, base, info } = useSamples(op, values, body);
  const [own, setOwn] = useState("curl");
  const lang = held ?? own;
  const shown = code.find((c) => c.label === lang) ?? code[0]!;
  return (
    <div className="flex min-w-0 flex-col gap-2">
      <div className="flex items-center justify-between gap-2 overflow-x-auto">
        <Seg label="The request as code" value={shown.label} options={code.map((c) => [c.label, c.label])} onChange={onLang ?? setOwn} />
      </div>
      <Markdown text={fenced(shown.lang, shown.code)} front="hide" className="md-docs [&_pre]:max-h-80" />
      {info && !info.local ? <p className="text-muted-foreground text-[13px]">The samples call this site's gateway at {base}.</p> : null}
    </div>
  );
}

// ── The index ────────────────────────────────────────────────────────────────

/** Why a gateway will not run an operation, or "" when it will: the spec's own reason, else the read-only refusal. */
export function whyNot(op: Operation, info: Info | undefined): string {
  return !op.served ? op.reason : !allowedBy(info, op.full) ? "off in public mode" : "";
}

type Show = "all" | "here" | "off";

/** One route of the list: its verb, name, path and summary, dimmed with its reason when this gateway does not run it. */
function OpRow({ o, slug, why }: { o: Operation; slug: string; why: string }) {
  return (
    <li>
      <a
        href={`/docs/api/${slug}`}
        className="group relative flex items-start gap-3 px-4 py-3 transition-colors hover:bg-[color-mix(in_oklab,var(--brand-amber)_5%,transparent)]"
      >
        <span aria-hidden className="absolute inset-y-0 left-0 w-0.5 bg-[var(--brand-amber)] opacity-0 transition-opacity group-hover:opacity-100" />
        <Method m={o.method} className={cn("mt-0.5", why && "opacity-60")} />
        <span className="min-w-0 flex-1">
          <span className="flex flex-wrap items-baseline gap-x-3 gap-y-0.5">
            <span className={cn("text-[15px] font-medium", why && "text-muted-foreground")}>{o.name}</span>
            <code className="text-muted-foreground min-w-0 truncate font-mono text-[13px]">{o.path}</code>
            {o.stream ? <Pill>stream</Pill> : null}
            {why ? (
              <Pill tone="warn" title={`This gateway does not run it: ${why}. Its page documents it.`}>
                <Lock className="size-2.5" /> {why}
              </Pill>
            ) : null}
          </span>
          {o.description ? <span className="text-muted-foreground line-clamp-2 text-[13.5px] sm:line-clamp-1">{firstLine(o.description)}</span> : null}
        </span>
        <ArrowRight className="text-muted-foreground mt-1 hidden size-3.5 shrink-0 -translate-x-1 opacity-0 transition-all group-hover:translate-x-0 group-hover:text-[var(--brand-amber)] group-hover:opacity-100 sm:block" />
      </a>
    </li>
  );
}

export function ApiIndex({ spec, ops, slugs }: { spec: { data: Spec | null; error: string | null; loading: boolean; reload?: () => void }; ops: Operation[]; slugs: Map<Operation, string> }) {
  const info = useNotifications().gateway.data?.info;
  const [q, setQ] = useState("");
  const [show, setShow] = useState<Show>("all");
  const search = useRef<HTMLInputElement>(null);
  // "/" jumps to the search, as on the reference sites.
  useEffect(() => {
    const on = (e: KeyboardEvent) => {
      const t = e.target as HTMLElement | null;
      if (e.key === "/" && !e.metaKey && !e.ctrlKey && !/^(INPUT|TEXTAREA|SELECT)$/.test(t?.tagName ?? "") && !t?.isContentEditable) {
        e.preventDefault();
        search.current?.focus();
      }
    };
    window.addEventListener("keydown", on);
    return () => window.removeEventListener("keydown", on);
  }, []);

  const why = (o: Operation) => whyNot(o, info);
  const tags = [...new Set(ops.map((o) => o.tag))];
  const here = ops.filter((o) => !why(o)).length;
  const shown = ops.filter((o) => matches(o, q) && (show === "all" || (show === "here") === !why(o)));
  const found = tags.map((t) => [t, shown.filter((o) => o.tag === t)] as const).filter(([, l]) => l.length);
  const filtered = q.trim() !== "" || show !== "all";
  return (
    <div className="mx-auto flex max-w-5xl flex-col gap-8 px-5 py-8 sm:px-8 lg:py-10">
      <HeroCard>
        <div className="flex flex-col gap-4 p-6 sm:p-8">
          <p className="flex items-center gap-2.5">
            <span className="flex size-8 items-center justify-center rounded-lg bg-[color-mix(in_oklab,var(--brand-amber)_14%,transparent)] text-[var(--brand-amber)]">
              <Braces className="size-4" />
            </span>
            <span className={EYEBROW}>API reference</span>
          </p>
          <h1 className="text-[30px] leading-tight font-semibold tracking-tight sm:text-[34px]">API explorer</h1>
          <p className="text-muted-foreground max-w-2xl text-[15px] text-pretty">
            Every method of the ahto API, with its fields, a form that sends a real request, and the same call as curl, fetch, Go, JSON-RPC, GraphQL, WebSocket, MQTT, MCP and gRPC.
          </p>
          <div className="flex flex-wrap items-center gap-x-4 gap-y-3">
            {ops.length ? (
              <span className="flex flex-wrap items-center gap-x-3 gap-y-2 text-[13.5px]">
                <span className="font-mono tabular-nums">
                  <b className="text-[17px] font-semibold">{ops.length}</b> methods
                </span>
                <span className="text-success font-mono tabular-nums">{here} callable here</span>
                {ops.length > here ? <span className="text-warning font-mono tabular-nums">{ops.length - here} documented only</span> : null}
              </span>
            ) : null}
            {ops.length ? <MethodCounts ops={ops} /> : null}
            <a href={`${API}/openapi.json`} target="_blank" rel="noreferrer" className={cn(outlineButton, "h-8 gap-1.5 text-[13.5px]")}>
              <Braces className="size-3.5" /> The OpenAPI document
            </a>
          </div>
        </div>
      </HeroCard>
      <Surfaces info={info} />
      {spec.error && !spec.data ? <ReadFailed title="The gateway did not send its API" error={spec.error} retry={spec.reload} /> : null}
      {spec.loading && !spec.data ? <Note>Reading the gateway's API…</Note> : null}
      {ops.length ? (
        <div className="bg-background/85 sticky top-0 z-[5] -mx-5 flex flex-col gap-2.5 border-b px-5 py-3 backdrop-blur-xl sm:-mx-8 sm:px-8 lg:top-0">
          <div className="flex flex-wrap items-center gap-2">
            <label className="relative min-w-0 flex-1 basis-56">
              <Search aria-hidden className="text-muted-foreground pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2" />
              <input
                ref={search}
                type="search"
                value={q}
                onChange={(e) => setQ(e.target.value)}
                placeholder={`Search ${ops.length} methods by name, route or what they do`}
                aria-label="Search the API"
                className={cn(FIELD, "pl-8 text-[14px]")}
              />
              {!q ? <kbd className="text-muted-foreground pointer-events-none absolute top-1/2 right-2.5 hidden -translate-y-1/2 rounded border px-1 font-mono text-[11px] sm:block">/</kbd> : null}
            </label>
            <Seg
              label="Which methods"
              value={show}
              onChange={setShow}
              options={[
                ["all", `All ${ops.length}`],
                ["here", `Callable ${here}`],
                ["off", `Documented only ${ops.length - here}`, { disabled: ops.length === here }],
              ]}
            />
          </div>
          <ScrollStrip as="nav" aria-label="Services" className="flex gap-1.5 [scrollbar-width:none]">
            {tags.map((t) => {
              const n = shown.filter((o) => o.tag === t).length;
              return (
                <a
                  key={t}
                  href={`#tag-${t}`}
                  className={cn(
                    "bg-muted/50 hover:bg-muted flex min-h-6 shrink-0 items-center gap-1.5 rounded-full px-2.5 py-0.5 font-mono text-[12.5px] transition-colors",
                    n ? "text-foreground" : "text-muted-foreground opacity-50",
                  )}
                >
                  {t}
                  <span className="text-muted-foreground tabular-nums">{n}</span>
                </a>
              );
            })}
          </ScrollStrip>
        </div>
      ) : null}
      {filtered && ops.length ? (
        <p className="text-muted-foreground -mt-4 text-[13.5px]" aria-live="polite">
          {shown.length ? `${shown.length} of ${ops.length} methods.` : `No method matches${q.trim() ? ` “${q.trim()}”` : ""}.`}{" "}
          <button
            type="button"
            className="text-foreground underline underline-offset-4"
            onClick={() => {
              setQ("");
              setShow("all");
            }}
          >
            Show all
          </button>
        </p>
      ) : null}
      {found.map(([t, inTag], i) => (
        <section key={t} id={`tag-${t}`} className="docs-rise flex scroll-mt-40 flex-col gap-2.5" style={rise(i)}>
          <h2 className="flex items-center gap-2.5">
            <span className="font-mono text-[15px] font-semibold">{t}</span>
            <span className="bg-muted text-muted-foreground rounded-full px-2 font-mono text-[11.5px] tabular-nums">{inTag.length}</span>
            <span aria-hidden className="h-px flex-1 bg-gradient-to-r from-[var(--border)] to-transparent" />
          </h2>
          <ul className="bg-card flex flex-col divide-y overflow-hidden rounded-xl border shadow-sm">
            {inTag.map((o) => (
              <OpRow key={slugs.get(o)} o={o} slug={slugs.get(o)!} why={why(o)} />
            ))}
          </ul>
        </section>
      ))}
    </div>
  );
}

// ── One operation ────────────────────────────────────────────────────────────

const BIG = 200_000;

/** The surfaces this gateway serves, from SURFACES (settings-data.ts) with the paths it reports, and the files it
 *  keeps for agents. */
function Surfaces({ info }: { info: Info | undefined }) {
  const on = new Map(info?.surfaces.map((s) => [s.name, s.path]) ?? []);
  const rows = SURFACES.filter((s) => !info || on.has(s.name) || s.name === "grpc");
  const agents = (["llms", "llms-full", "agent"] as const).filter((n) => on.has(n));
  return (
    <section className="docs-rise flex flex-col gap-2.5">
      <h2 className="flex items-center gap-2.5">
        <Waypoints className="size-4 text-[var(--brand-amber)]" />
        <span className="text-[15px] font-semibold">Surfaces</span>
        <span className="bg-muted text-muted-foreground rounded-full px-2 font-mono text-[11.5px] tabular-nums">{rows.length}</span>
        <span aria-hidden className="h-px flex-1 bg-gradient-to-r from-[var(--border)] to-transparent" />
      </h2>
      <p className="text-muted-foreground text-[13.5px] text-pretty">
        One API, many ways in. Every operation below answers on each of them; pick a surface's tab on an operation's page and Send goes over it.
      </p>
      <ul className="grid gap-2.5 sm:grid-cols-2 lg:grid-cols-4">
        {rows.map((s, i) => (
          <li key={s.name} className="docs-rise bg-card flex flex-col gap-1 rounded-xl border px-3.5 py-3 shadow-sm" style={rise(i)}>
            <span className="flex items-baseline justify-between gap-2">
              <span className="text-[14px] font-medium">{s.label}</span>
              <code className="text-muted-foreground truncate font-mono text-[12px]">{s.name === "grpc" ? "same port" : API + (on.get(s.name) ?? s.path)}</code>
            </span>
            <span className="text-muted-foreground text-[13px] leading-snug">{s.help}</span>
          </li>
        ))}
      </ul>
      {agents.length ? (
        <p className="text-muted-foreground flex flex-wrap items-center gap-x-3 gap-y-1 text-[13.5px]">
          <Bot className="size-3.5 text-[var(--brand-amber)]" /> For agents:
          {agents.map((n) => (
            <a key={n} href={API + on.get(n)} target="_blank" rel="noreferrer" className="text-foreground font-mono text-[13px] hover:underline">
              {on.get(n)}
            </a>
          ))}
        </p>
      ) : null}
    </section>
  );
}

/** The method before and the one after in the same service, for the foot of an operation's page. */
function Neighbours({ op, ops, slugs }: { op: Operation; ops: Operation[]; slugs: Map<Operation, string> }) {
  const same = ops.filter((o) => o.tag === op.tag);
  const at = same.indexOf(op);
  const prev = same[at - 1];
  const next = same[at + 1];
  if (!prev && !next) return null;
  const card = (o: Operation, dir: "prev" | "next") => (
    <a
      href={`/docs/api/${slugs.get(o)}`}
      className={cn(
        "bg-card hover:border-foreground/20 flex min-w-0 flex-col gap-0.5 rounded-xl border px-4 py-3 shadow-xs transition-all duration-200 hover:shadow-md motion-safe:hover:-translate-y-0.5",
        dir === "next" && "text-right sm:col-start-2",
      )}
    >
      <span className="text-muted-foreground text-[12.5px]">{dir === "prev" ? "Previous method" : "Next method"}</span>
      <span className={cn("flex min-w-0 items-center gap-2 text-[15px] font-medium", dir === "next" && "justify-end")}>
        <Method m={o.method} />
        <span className="truncate">{o.name}</span>
      </span>
    </a>
  );
  return (
    <nav aria-label="Other methods of this service" className="grid gap-3 sm:grid-cols-2">
      {prev ? card(prev, "prev") : <span />}
      {next ? card(next, "next") : null}
    </nav>
  );
}

export function ApiOperation({ op, ops = [], slugs = new Map() }: { op: Operation; ops?: Operation[]; slugs?: Map<Operation, string> }) {
  const info = useNotifications().gateway.data?.info;
  const refusal = whyNot(op, info);
  const allowed = !refusal;
  const start = useMemo(() => (op.body ? JSON.stringify(skeleton(op.body), null, 2) : ""), [op]);
  const [values, setValues] = useState<Values>({});
  const [text, setText] = useState(start);
  const [answer, setAnswer] = useState<Answer | null>(null);
  const [lang, setLang] = useState("curl");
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
  const why = !allowed ? (op.served ? READ_ONLY : `Not run here: ${refusal}`) : lacking.length ? `Fill in ${lacking.join(", ")}` : !parsed.ok ? "The body is not JSON" : "";

  const { code } = useSamples(op, values, body);
  const tab = code.find((c) => c.label === lang) ?? code[0];
  const way = tab?.surface ?? "rest";
  // gRPC is not a browser's protocol: its tab sends over REST, and says so.
  const via = way === "rest" || way === "grpc" ? "REST" : tab!.label;

  async function send() {
    if (why || running) return;
    ctl.current?.abort();
    const c = new AbortController();
    ctl.current = c;
    const t0 = performance.now();
    const started = Date.now();
    const at = (a: Omit<Answer, "ms">) => setAnswer({ ...a, via, started, ms: Math.round(performance.now() - t0) });
    setAnswer({ status: 0, ok: false, type: "", ms: 0, bytes: 0, text: "", done: false, via, started });
    try {
      await sendOver(way, op, values, body, info?.surfaces ?? [], at, c.signal);
    } catch (e) {
      const stopped = c.signal.aborted;
      setAnswer((a) => ({
        ...(a ?? { status: 0, ok: false, type: "", bytes: 0, text: "" }),
        ms: Math.round(performance.now() - t0),
        done: true,
        via,
        fault: stopped ? "Stopped." : `No answer over ${via}: ${e instanceof Error ? e.message : String(e)}`,
      }));
    }
  }

  const summary = summaryOf(op.description);
  const more = firstLine(op.description) !== summary || op.description.includes("\n");
  const url = API + op.path;
  return (
    <div className="mx-auto flex max-w-7xl flex-col gap-8 px-5 py-8 sm:px-8 lg:py-10">
      <header className="flex flex-col gap-3">
        <p className={EYEBROW}>
          <a href="/docs/api" className="hover:text-foreground">
            API
          </a>{" "}
          /{" "}
          <a href={`/docs/api#tag-${op.tag}`} className="hover:text-foreground">
            {op.tag}
          </a>
        </p>
        <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
          <h1 className="text-[26px] leading-tight font-semibold tracking-tight">{op.name}</h1>
          {op.stream ? <Pill title="The answer comes as server-sent events: message, error, end">stream</Pill> : null}
          {!allowed ? (
            <Pill tone="warn" title="This gateway documents the method but does not run it.">
              <Lock className="size-2.5" /> {refusal}
            </Pill>
          ) : (
            <Pill tone="live">callable here</Pill>
          )}
        </div>
        {summary ? <p className="text-muted-foreground max-w-3xl text-[16px] text-pretty">{summary}</p> : null}
        <p className="flex flex-wrap items-center gap-2">
          <span className="bg-muted/50 flex min-w-0 max-w-full items-center gap-2 rounded-lg border py-1 pr-1 pl-2.5">
            <Method m={op.method} className="w-auto" />
            <code className="min-w-0 truncate font-mono text-[13.5px]">{url}</code>
            <CopyButton text={url} label="Copy" className="h-6 px-1.5 text-[12px]" />
          </span>
        </p>
      </header>

      <div className="grid grid-cols-[minmax(0,1fr)] gap-x-8 gap-y-8 lg:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]">
        <div className="flex min-w-0 flex-col gap-7">
          {more ? (
            <Block title="About">
              <Markdown text={op.description} front="hide" className="md-docs" />
            </Block>
          ) : null}
        </div>

        <div className="flex min-w-0 flex-col gap-5 lg:sticky lg:top-4 lg:row-span-2 lg:max-h-[calc(100dvh-2rem)] lg:self-start lg:overflow-y-auto lg:overscroll-contain lg:pr-1 lg:[scrollbar-width:thin]">
          <section aria-label="Try it" className="bg-card flex flex-col gap-4 rounded-2xl border p-4 shadow-sm">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <h2 className="flex items-center gap-2 text-[15px] font-semibold">
                <Play className="size-3.5 text-[var(--brand-amber)]" /> Try it
              </h2>
              {allowed ? (
                <span className="text-muted-foreground text-[12.5px]">
                  Sends a real request to this gateway over <span className="font-mono">{via}</span>
                </span>
              ) : null}
            </div>
            {!allowed ? (
              <div className="bg-warning/8 border-warning/30 flex gap-2.5 rounded-lg border px-3 py-2.5 text-[13.5px]">
                <Lock className="text-warning mt-0.5 size-3.5 shrink-0" />
                <p className="text-pretty">
                  <b className="font-medium">This gateway does not run {op.name}: {refusal}.</b> Its fields and samples are documented here. Call it on a gateway that serves it.
                </p>
              </div>
            ) : null}
            {allowed && op.params.length ? (
              <div className="flex flex-col gap-3">
                {op.params.map((p) => (
                  <ParamField key={`${p.in}:${p.name}`} p={p} value={values[p.name]} onChange={(v) => setValues((s) => ({ ...s, [p.name]: v }))} />
                ))}
              </div>
            ) : null}
            {allowed && op.body ? (
              <div className="flex flex-col gap-1.5">
                <div className="flex min-h-7 items-center justify-between gap-3">
                  <h3 className={EYEBROW}>Body</h3>
                  <button type="button" className={outlineButton} onClick={() => setText(start)} disabled={text === start}>
                    <RotateCcw /> Reset
                  </button>
                </div>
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
                  rows={Math.min(14, Math.max(4, text.split("\n").length + 1))}
                  className={cn(FIELD, "h-auto resize-y py-2 font-mono text-[13.5px] leading-5", !parsed.ok && "border-destructive/60")}
                />
                {!parsed.ok ? <p className="text-destructive text-[13px]">{parsed.error}</p> : null}
                <p className="text-muted-foreground text-[13px]">Empty strings are left out when sent. A field you leave out takes its default.</p>
              </div>
            ) : null}
            {allowed && !op.params.length && !op.body ? <p className="text-muted-foreground text-[13.5px]">This method takes no input.</p> : null}
            <div className="flex flex-wrap items-center gap-2">
              <ReadOnly off={!allowed}>
                <button type="button" className={primaryButton} onClick={() => void send()} disabled={!!why || running} title={why || `Send the request to this gateway over ${via} (⌘↵ in the body)`}>
                  <Play /> Send over {via}
                </button>
              </ReadOnly>
              {running ? (
                <button type="button" className={outlineButton} onClick={() => ctl.current?.abort()}>
                  <CircleStop /> Stop
                </button>
              ) : null}
              {why && allowed ? <span className="text-muted-foreground text-[13.5px]">{why}.</span> : null}
              {way === "grpc" && !why ? <span className="text-muted-foreground text-[13.5px]">A browser cannot speak gRPC, so this tab sends over REST.</span> : null}
            </div>
            {answer ? <AnswerView a={answer} stream={op.stream} /> : null}
          </section>

          <section aria-label="Samples" className="bg-card flex flex-col gap-2 rounded-2xl border p-4 shadow-sm">
            <h2 className="flex items-center gap-2 text-[15px] font-semibold">
              <Braces className="size-3.5 text-[var(--brand-amber)]" /> Samples
            </h2>
            <RequestCode op={op} values={values} body={body} lang={tab?.label} onLang={setLang} />
          </section>
        </div>

        <div className="flex min-w-0 flex-col gap-7">
          {op.params.length ? (
            <Block title="Parameters">
              <ParamRows params={op.params} />
            </Block>
          ) : null}
          {op.body ? (
            <Block title="Request body">
              <Fields s={op.body} />
            </Block>
          ) : null}
          {op.response ? (
            <Block title={op.stream ? "Each event" : "Response"} aside={<Pill tone="live">200</Pill>}>
              <Fields s={op.response} />
            </Block>
          ) : null}
          <p className="text-muted-foreground text-[13.5px] text-pretty">
            A call that fails answers with a Problem: <code className="font-mono">code</code>, <code className="font-mono">message</code> and <code className="font-mono">details</code>.
          </p>
          <Block title="Names on each surface">
            <Facts
              rows={[
                ["REST", `${op.method} ${API}${op.path}`],
                ["rpc", op.canonical],
                ["JSON-RPC", op.short],
                ["GraphQL", `${op.method === "GET" ? "query" : "mutation"} { ${op.tool} }`],
                ["MQTT topic", `rpc/${op.short}`],
                ["WebSocket", `{"type":"call","rpc":"${op.short}"}`],
                ["MCP tool", op.tool],
                ["gRPC", op.full.replace(/\.([^.]+)$/, "/$1")],
              ]}
            />
          </Block>
        </div>
      </div>
      <Neighbours op={op} ops={ops} slugs={slugs} />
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
              className={cn("h-7 rounded-md border px-2 font-mono text-[12.5px] transition-colors", picked ? PICKED : "text-muted-foreground hover:text-foreground")}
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
      <select id={id} value={typeof value === "string" ? value : ""} onChange={(e) => onChange(e.target.value)} className={cn(FIELD, "font-mono text-[13.5px]")}>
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
        className={cn(FIELD, "font-mono text-[13.5px]")}
      />
    );
  }
  return (
    <div className="flex flex-col gap-1">
      <label id={`${id}-label`} htmlFor={id} className="flex flex-wrap items-baseline gap-x-2 text-[13.5px]">
        <code className="font-mono font-medium">{p.name}</code>
        <span className="text-muted-foreground font-mono text-[12px]">
          {typeLabel(s)} · {p.in}
        </span>
        {need ? <span className="text-destructive text-[12px]">required</span> : null}
      </label>
      {field}
      {p.description ? <p className="text-muted-foreground text-[13px] text-pretty">{firstLine(p.description)}</p> : null}
    </div>
  );
}

type Row = { name: string; depth: number; schema: Schema; required: boolean };

/** A schema's fields as rows: nested objects (and the objects in a list) follow their parent, three levels deep. */
function rowsOf(s: Schema, depth = 0): Row[] {
  const need = new Set(s.required ?? []);
  return Object.entries(s.properties ?? {}).flatMap(([name, f]) => {
    const inner = f.type === "array" ? f.items : f;
    return [{ name, depth, schema: f, required: need.has(name) }, ...(inner?.properties && depth < 2 ? rowsOf(inner, depth + 1) : [])];
  });
}

/** One row per field: its name and type, then what it is for and the values an enum takes. */
function FieldRows({ rows }: { rows: Row[] }) {
  return (
    <ul className="bg-card divide-y overflow-hidden rounded-xl border">
      {rows.map(({ name, depth, schema: f, required }, i) => {
        const inner = f.type === "array" ? f.items : f;
        return (
          <li key={`${i}:${name}`} className="grid gap-x-4 gap-y-0.5 px-3.5 py-2.5 sm:grid-cols-[minmax(10rem,14rem)_minmax(0,1fr)]" style={{ paddingLeft: `${0.875 + depth * 1.1}rem` }}>
            <span className="flex min-w-0 flex-wrap items-baseline gap-x-2">
              {depth ? <span aria-hidden className="text-muted-foreground/50 font-mono text-[12px]">└</span> : null}
              <code className="font-mono text-[13.5px] font-medium break-all">{name}</code>
              <span className="text-muted-foreground font-mono text-[12px]">{typeLabel(f)}</span>
              {required ? <span className="text-destructive text-[11.5px]">required</span> : null}
            </span>
            <span className="min-w-0 text-[13.5px]">
              {f.description ? <span className="text-muted-foreground text-pretty">{firstLine(f.description)}</span> : null}
              {inner?.enum ? (
                <span className="mt-1 flex flex-wrap gap-1">
                  {inner.enum.map((v) => (
                    <code key={v} className="bg-muted/60 rounded px-1.5 font-mono text-[11.5px]">
                      {v}
                    </code>
                  ))}
                </span>
              ) : null}
            </span>
          </li>
        );
      })}
    </ul>
  );
}

/** A schema's fields as a table; a schema without fields says what it is instead. */
function Fields({ s }: { s: Schema }) {
  const rows = rowsOf(s);
  if (!rows.length) return <p className="text-muted-foreground text-[13.5px]">{typeLabel(s) || "No fields."}</p>;
  return <FieldRows rows={rows} />;
}

/** The path and query parameters as a table. */
function ParamRows({ params }: { params: Param[] }) {
  return (
    <ul className="bg-card divide-y overflow-hidden rounded-xl border">
      {params.map((p) => (
        <li key={`${p.in}:${p.name}`} className="grid gap-x-4 gap-y-0.5 px-3.5 py-2.5 sm:grid-cols-[minmax(10rem,14rem)_minmax(0,1fr)]">
          <span className="flex min-w-0 flex-wrap items-baseline gap-x-2">
            <code className="font-mono text-[13.5px] font-medium break-all">{p.name}</code>
            <span className="text-muted-foreground font-mono text-[12px]">{typeLabel(p.schema)}</span>
            <span className="bg-muted/60 text-muted-foreground rounded px-1.5 font-mono text-[11px]">{p.in}</span>
            {p.required || p.in === "path" ? <span className="text-destructive text-[11.5px]">required</span> : null}
          </span>
          <span className="text-muted-foreground min-w-0 text-[13.5px] text-pretty">
            {p.description ? firstLine(p.description) : null}
            {p.schema.enum || p.schema.items?.enum ? (
              <span className="mt-1 flex flex-wrap gap-1">
                {(p.schema.enum ?? p.schema.items?.enum ?? []).map((v) => (
                  <code key={v} className="bg-muted/60 rounded px-1.5 font-mono text-[11.5px]">
                    {v}
                  </code>
                ))}
              </span>
            ) : null}
          </span>
        </li>
      ))}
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

/** Seconds since `from` as "12 s" or "3 m 05 s", ticking while `on`. */
function useElapsed(from: number | undefined, on: boolean): string {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!on) return;
    setNow(Date.now());
    const t = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(t);
  }, [on]);
  const s = Math.max(0, Math.floor((now - (from ?? now)) / 1000));
  return s < 60 ? `${s} s` : `${Math.floor(s / 60)} m ${String(s % 60).padStart(2, "0")} s`;
}

function AnswerView({ a, stream }: { a: Answer; stream: boolean }) {
  const problem = !a.ok && a.text ? problemOf(a.text) : null;
  const body = a.text ? pretty(a.text, a.type) : "";
  const json = /json/.test(a.type);
  const elapsed = useElapsed(a.started, !a.done);
  // Before the first byte the call is connecting; after it a stream is live until its end, an error or Stop.
  const connecting = !a.done && !a.status && !a.events;
  const list = useRef<HTMLOListElement>(null);
  const count = a.events?.length ?? 0;
  useEffect(() => {
    const el = list.current;
    if (el && el.scrollHeight - el.scrollTop - el.clientHeight < 80) el.scrollTop = el.scrollHeight;
  }, [count]);
  return (
    <section aria-live="polite" className="flex flex-col gap-2.5">
      <div className="flex flex-wrap items-center gap-2 text-[13.5px]">
        <h2 className={EYEBROW}>Answer</h2>
        {a.via ? <span className="bg-muted text-muted-foreground rounded-md px-1.5 py-px font-mono text-[11.5px]">{a.via}</span> : null}
        {a.status ? <Pill tone={a.ok ? "live" : "bad"}>{a.status}</Pill> : null}
        {a.done ? (
          <span className="text-muted-foreground font-mono text-[12.5px]">{a.ms} ms</span>
        ) : (
          <span className="inline-flex items-center gap-1.5 text-[13px]">
            <span className="relative flex size-2">
              <span className={cn("absolute inline-flex size-full animate-ping rounded-full opacity-60", connecting ? "bg-warning" : "bg-success")} />
              <span className={cn("relative inline-flex size-2 rounded-full", connecting ? "bg-warning" : "bg-success")} />
            </span>
            <span className={connecting ? "text-warning" : "text-success"}>{connecting ? "connecting" : "live"}</span>
            <span className="text-muted-foreground font-mono text-[12.5px] tabular-nums">
              {elapsed}
              {a.events ? ` · ${count} event${count === 1 ? "" : "s"}` : ""}
            </span>
          </span>
        )}
        {a.bytes ? <span className="text-muted-foreground font-mono text-[12.5px]">{size(a.bytes)}</span> : null}
        {a.type ? <span className="text-muted-foreground truncate font-mono text-[12.5px]">{a.type.split(";")[0]}</span> : null}
      </div>
      {a.fault ? <p className="text-muted-foreground text-[14px]">{a.fault}</p> : null}
      {!a.done && stream && !connecting ? (
        <p className="text-muted-foreground text-[13px]">A stream keeps its connection open: a watch sends each change as it happens and runs until you Stop it.</p>
      ) : null}
      {problem ? (
        <div className="border-destructive/40 bg-destructive/5 rounded-lg border px-3 py-2.5">
          <p className="text-destructive font-mono text-[12.5px]">{problem.code || "error"}</p>
          <p className="text-[14px]">{problem.message}</p>
        </div>
      ) : null}
      {a.events ? (
        <ol ref={list} className="bg-muted/30 flex max-h-[32rem] flex-col divide-y overflow-auto rounded-lg border font-mono text-[12.5px]">
          {a.events.map((e, i) => (
            <li key={i} className="flex gap-3 px-3 py-1.5">
              <span className={cn("docs-rise w-14 shrink-0", e.event === "error" ? "text-destructive" : e.event === "end" ? "text-muted-foreground" : "text-success")}>{e.event}</span>
              <span className="min-w-0 break-all whitespace-pre-wrap">{e.data}</span>
            </li>
          ))}
          {!a.events.length ? <li className="text-muted-foreground px-3 py-2">{a.done ? "No events." : "Connected; no event yet. A watch sends one when something changes."}</li> : null}
          {a.events.length >= CAP ? <li className="text-muted-foreground px-3 py-2">The first {CAP} events; the rest were left.</li> : null}
        </ol>
      ) : body ? (
        body.length < BIG && json ? (
          <Markdown text={fenced("json", body)} front="hide" className="md-docs [&_pre]:max-h-[32rem]" />
        ) : (
          <pre className="bg-muted/30 max-h-[32rem] overflow-auto rounded-lg border p-3 font-mono text-[12.5px] whitespace-pre-wrap">{body.length > BIG * 5 ? `${body.slice(0, BIG * 5)}\n…` : body}</pre>
        )
      ) : a.done && !a.fault && !stream ? (
        <p className="text-muted-foreground text-[13.5px]">An empty body.</p>
      ) : null}
    </section>
  );
}
