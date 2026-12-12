// Settings, Agents and connections: who answers the ask bar, and the tools every agent gets (RFC 0016). The
// layout is the approved v3 home mock's "Agents and connections" sheet (2026-12-01): the master switch, three
// tabs (Agents, Custom APIs, MCP servers) with counts, one card per agent with its sign-in, key, model, switch,
// ready dot and Default radio, and a footer that counts the changes waiting for a restart.
//
// Nothing is kept here: every value is a row of GET /v1/settings and every change one POST /v1/settings
// (RFC 0011), so the server decides what is editable, what is a secret and what applies live. A key is
// written once and shown back only as its fingerprint. Ready states are GET /v1/agents; Test is the existing
// Ask. The data helpers are in ../agents-settings.ts.
import { cn } from "@inorbithr/ui/frame/cn";
import { Info, Layers, Link2, Lock, Play, Plus, ShieldCheck, Trash2 } from "lucide-react";
import { type FormEvent, type ReactNode, useState } from "react";
import { RPC, serverText, useLoad } from "../api.ts";
import { useAllowed, usePublic } from "../notifications.tsx";
import {
  CLI_AGENTS,
  type Entry,
  lockOf as lockRow,
  removePlan,
  cardFields,
  pageLock,
  baseUrlOf,
  PROTOCOLS,
  type Setting,
  agentsOf,
  askTest,
  headersOf,
  keyEnv,
  labelOf,
  listAgents,
  mcpTestLine,
  showsMcpTest,
  testMcp,
  nameProblem,
  newAgent,
  newServer,
  protocolLabel,
  protocolOf,
  serversOf,
  unquote,
  valueOf,
  yamlText,
} from "../agents-settings.ts";
import { int } from "../debug.ts";
import { num } from "../format.ts";
import { type Edit, SMALL, SettingControl, useEdit } from "./setting-controls.tsx";
import { Avatar, Card, Dot, FIELD, GLASS, Seg, Switch, outlineButton, primaryButton } from "../parts.tsx";

const TAG = "text-muted-foreground inline-flex h-5 shrink-0 items-center gap-1 rounded-full border px-1.5 text-[10.5px] leading-none whitespace-nowrap";
const INPUT = cn(FIELD, "h-8 min-w-0 text-[12.5px]");

/** Saved now, used after ahto restarts: keys, URLs, protocols, custom APIs and MCP servers (agent.LiveKeys). */
const Restart = () => (
  <span className={cn(TAG, "border-dashed")} title="Saved now, used after ahto restarts (RFC 0016).">
    applies after restart
  </span>
);

type Ctx = Edit;

/** Why one row cannot be changed: the one lock the generic rows use too (agents-settings.ts lockOf). */
const lockOf = (ctx: Ctx, s: Setting | undefined) => lockRow(s, ctx);

function Field({ label, extra, children }: { label: string; extra?: ReactNode; children: ReactNode }) {
  return (
    <div className="flex min-w-0 flex-col gap-1">
      <div className="text-muted-foreground flex min-h-5 flex-wrap items-center gap-1.5 text-[11.5px]">
        <span>{label}</span>
        {extra}
      </div>
      {children}
    </div>
  );
}

type Ready = { ok: boolean; text: string };

function ReadyLine({ r }: { r: Ready }) {
  return (
    <span className="text-muted-foreground flex min-w-0 items-start gap-1.5 text-[11.5px] leading-4">
      <Dot tone={r.ok ? "ok" : "idle"} className="mt-1" />
      <span className="min-w-0 break-words">{r.text}</span>
    </span>
  );
}

function DefaultRadio({ ctx, name, on, s }: { ctx: Ctx; name: string; on: boolean; s: Setting | undefined }) {
  const lock = lockOf(ctx, s);
  return (
    <button
      type="button"
      role="radio"
      aria-checked={on}
      aria-label={`Use ${labelOf(name)} by default`}
      disabled={!!lock || ctx.busy}
      title={lock || undefined}
      onClick={() => !on && s && void ctx.save({ [s.key]: yamlText(name) }, [], `Runs without a named agent use ${labelOf(name)}.`)}
      className="text-muted-foreground hover:text-foreground aria-checked:text-foreground ring-ring inline-flex h-6 shrink-0 items-center gap-1.5 rounded-full px-1.5 text-[11.5px] outline-none focus-visible:ring-2 disabled:cursor-not-allowed"
    >
      <span className={cn("grid size-3.5 place-items-center rounded-full border", on && "border-foreground")}>{on ? <span className="bg-foreground size-1.5 rounded-full" /> : null}</span>
      Default
    </button>
  );
}

function CardHead({ ctx, e, ready, isDefault, defaultRow, tags }: { ctx: Ctx; e: Entry; ready: Ready; isDefault: boolean; defaultRow: Setting | undefined; tags?: ReactNode }) {
  const on = valueOf(e, "enabled") === "true";
  const s = e.fields.enabled;
  const lock = lockOf(ctx, s);
  return (
    <div className="flex items-center gap-2.5">
      <Avatar name={labelOf(e.name)} size={32} />
      <div className="min-w-0 flex-1">
        <div className="flex flex-wrap items-center gap-1.5">
          <span className="truncate text-[13.5px] font-semibold">{labelOf(e.name)}</span>
          <span className={TAG}>{protocolLabel(protocolOf(e))}</span>
          {tags}
        </div>
        <ReadyLine r={ready} />
      </div>
      <div className="flex shrink-0 flex-col items-end gap-1" title={lock || undefined}>
        <Switch
          small
          on={on}
          label={`Turn ${labelOf(e.name)} ${on ? "off" : "on"}`}
          onChange={lock || ctx.busy || !s ? undefined : (v) => void ctx.save({ [s.key]: String(v) }, [], `${labelOf(e.name)} is ${v ? "on" : "off"}.`)}
        />
        <DefaultRadio ctx={ctx} name={e.name} on={isDefault} s={defaultRow} />
      </div>
    </div>
  );
}

/** One agent: a built-in or a custom API. The body holds only the rows that agent has. */
function AgentCard({ ctx, e, ready, isDefault, defaultRow }: { ctx: Ctx; e: Entry; ready: Ready; isDefault: boolean; defaultRow: Setting | undefined }) {
  const cli = !e.custom && CLI_AGENTS.includes(e.name);
  const auth = valueOf(e, "auth");
  // What the card shows is cardFields(e): the generic Settings rows leave out those keys and no others.
  const shows = cardFields(e);
  const name = labelOf(e.name);
  const restart = (f: string) => (e.fields[f]?.apply === "restart" || e.fields[f]?.pending ? <Restart /> : null);
  const keyHint = (
    <span className="text-muted-foreground/80">
      or <span className="font-mono">{e.fields.api_key?.env || keyEnv(e.name)}</span>
    </span>
  );
  return (
    <li className="bg-background flex flex-col gap-3 rounded-xl border p-3 shadow-xs">
      <CardHead ctx={ctx} e={e} ready={ready} isDefault={isDefault} defaultRow={defaultRow} />
      <div className="flex flex-col gap-2.5 border-t pt-3">
        {shows.includes("auth") ? (
          <Field label="Sign in" extra={auth === "subscription" ? <span className={TAG}>default</span> : null}>
            {e.fields.auth ? <SettingControl s={e.fields.auth} label={`${name} sign-in`} /> : null}
          </Field>
        ) : null}
        {shows.includes("protocol") ? (
          <Field label="Protocol" extra={restart("protocol")}>
            {e.fields.protocol ? <SettingControl s={e.fields.protocol} label={`${name} protocol`} /> : null}
          </Field>
        ) : null}
        {shows.includes("api_key") ? (
          <Field label="API key" extra={<>{restart("api_key")}{cli ? <span className="text-muted-foreground/80">through ahto's key proxy; the CLI never sees it</span> : keyHint}</>}>
            {e.fields.api_key ? <SettingControl s={e.fields.api_key} label={`${name} API key`} placeholder={e.name === "claude" ? "sk-ant-…" : "Paste a key"} done="Key saved. Only its fingerprint is kept." /> : null}
          </Field>
        ) : null}
        {baseUrlOf(e) === "edit" ? (
          <Field label={cli ? "Base URL (optional)" : "Base URL"} extra={restart("base_url")}>
            {e.fields.base_url ? <SettingControl s={e.fields.base_url} label={`${name} base URL`} placeholder={cli ? "the vendor's own API" : "https://…/v1"} /> : null}
          </Field>
        ) : baseUrlOf(e) === "text" ? (
          <p className="text-muted-foreground -mt-1 truncate font-mono text-[11px]" title="The endpoint this agent calls">
            {valueOf(e, "base_url")}
          </p>
        ) : null}
        {shows.includes("sandbox") ? (
          <Field label="Sandbox">
            {e.fields.sandbox ? <SettingControl s={e.fields.sandbox} label={`${name} sandbox`} /> : null}
          </Field>
        ) : null}
        <Field label="Model" extra={restart("model")}>
          {e.fields.model ? <SettingControl s={e.fields.model} label={`${name} model`} placeholder={cli ? "the CLI's default" : "the model id the API expects"} /> : null}
        </Field>
        {e.custom ? <CustomActions ctx={ctx} e={e} ready={ready} /> : null}
      </div>
    </li>
  );
}

/** A custom API's Test and Remove. Test asks the running agent for one word through the existing Ask. */
function CustomActions({ ctx, e, ready }: { ctx: Ctx; e: Entry; ready: Ready }) {
  const [test, setTest] = useState<string>("");
  const run = async () => {
    setTest("Testing…");
    const t0 = performance.now();
    try {
      const a = await askTest(e.name);
      const s = ((performance.now() - t0) / 1000).toFixed(1);
      const tokens = int(a.usage?.input_tokens) + int(a.usage?.output_tokens);
      setTest(`Answered in ${s}s${tokens ? `, ${num(tokens)} tokens` : ""}: “${a.text.trim().slice(0, 80)}”`);
    } catch (err) {
      setTest(`Failed: ${serverText(err)}`);
    }
  };
  return (
    <div className="flex flex-wrap items-center gap-2 pt-0.5">
      <button type="button" onClick={run} disabled={!ready.ok || test === "Testing…"} title={ready.ok ? "Ask it for one word: an ordinary run" : ready.text} className={SMALL}>
        <Play />
        Test
      </button>
      <RemoveEntry ctx={ctx} e={e} done={`${e.name} removed; it stops after a restart.`} />
      {test ? <span className="text-muted-foreground min-w-0 basis-full text-[11.5px]">{test}</span> : null}
    </div>
  );
}

/** Remove for a custom API or an MCP server. It asks first, in the page (the lake's Remove asks the same way), and says
 *  that the stored key goes too. It is refused, with each reason, when the page or any field of the entry is locked
 *  (agents-settings.ts removePlan): nothing is unset then. */
function RemoveEntry({ ctx, e, done }: { ctx: Ctx; e: Entry; done: string }) {
  const [asking, setAsking] = useState(false);
  const plan = removePlan(e, ctx);
  const fieldLock = plan.refused && plan.refused !== pageLock(ctx);
  const remove = async () => {
    if (await ctx.save({}, [e.prefix], done)) setAsking(false);
  };
  return (
    <>
      <button
        type="button"
        aria-label={`Remove ${e.name}`}
        aria-expanded={asking}
        disabled={!!plan.refused || ctx.busy}
        title={plan.refused || `Remove ${e.name}`}
        onClick={() => setAsking(true)}
        className={SMALL}
      >
        <Trash2 />
      </button>
      {fieldLock ? (
        <p className="text-muted-foreground flex min-w-0 basis-full items-start gap-1.5 text-[11.5px] leading-4">
          <Lock className="mt-px size-3 shrink-0" />
          <span>{plan.refused}</span>
        </p>
      ) : null}
      {asking && !plan.refused ? (
        <div role="alertdialog" aria-label={`Remove ${e.name}`} className="border-destructive/40 flex basis-full flex-col gap-2 rounded-lg border p-2.5">
          <p className="text-[12.5px] leading-5">{plan.ask}</p>
          <div className="flex gap-2">
            <button type="button" onClick={() => setAsking(false)} disabled={ctx.busy} className={SMALL}>
              Keep it
            </button>
            <button type="button" onClick={remove} disabled={ctx.busy} className={cn(SMALL, "border-destructive/50 text-destructive hover:bg-destructive/10")}>
              {ctx.busy ? "Removing…" : "Remove"}
            </button>
          </div>
        </div>
      ) : null}
    </>
  );
}

function AddCustom({ ctx, taken, close }: { ctx: Ctx; taken: string[]; close: () => void }) {
  const [protocol, setProtocol] = useState("anthropic");
  const [problem, setProblem] = useState("");
  const submit = async (ev: FormEvent<HTMLFormElement>) => {
    ev.preventDefault();
    const f = new FormData(ev.currentTarget);
    const name = String(f.get("name") ?? "").trim();
    const why = nameProblem(name, taken, true);
    if (why) return setProblem(why);
    const v = newAgent(name, { protocol, base_url: String(f.get("base_url") ?? ""), model: String(f.get("model") ?? ""), api_key: String(f.get("api_key") ?? "").trim() });
    if (await ctx.save(v, [], `${name} added. It answers after a restart, and shows in the agent picker under Custom.`)) close();
  };
  return (
    <li>
      <form onSubmit={submit} className="bg-background flex flex-col gap-2.5 rounded-xl border-2 border-[var(--tone-blue)]/50 p-3 shadow-xs">
        <div className="flex items-center gap-2">
          <span className="text-[13px] font-semibold">Add a custom API</span>
          <span className="flex-1" />
          <Restart />
        </div>
        <Field label="Name">
          <input name="name" required placeholder="openrouter" spellCheck={false} aria-label="Name" className={INPUT} onChange={() => setProblem("")} />
        </Field>
        <Field label="Base URL">
          <input name="base_url" required type="url" placeholder="https://…/v1" spellCheck={false} aria-label="Base URL" className={cn(INPUT, "font-mono")} />
        </Field>
        <Field label="Protocol">
          <Seg label="Protocol" value={protocol} options={PROTOCOLS} onChange={setProtocol} />
        </Field>
        <Field label="Model">
          <input name="model" placeholder="the model id the API expects" spellCheck={false} aria-label="Model" className={cn(INPUT, "font-mono")} />
        </Field>
        <Field label="API key" extra={<span className="text-muted-foreground/80">optional, kept as a fingerprint</span>}>
          <input name="api_key" type="password" autoComplete="off" spellCheck={false} placeholder="optional" aria-label="API key" className={cn(INPUT, "font-mono")} />
        </Field>
        {problem ? <p className="text-destructive text-[12px]">{problem}</p> : null}
        <div className="flex items-center gap-2 pt-1">
          <span className="flex-1" />
          <button type="button" onClick={close} className={SMALL}>
            Cancel
          </button>
          <button disabled={ctx.busy} className={cn(primaryButton, "h-7")}>
            Add
          </button>
        </div>
      </form>
    </li>
  );
}

function ServerCard({ ctx, e }: { ctx: Ctx; e: Entry }) {
  const url = valueOf(e, "url");
  const on = valueOf(e, "enabled") !== "false";
  const pending = Object.values(e.fields).some((s) => s.pending);
  const pairs = url ? headersOf(e).map((h) => `headers.${h}`) : Object.keys(e.fields).filter((f) => f.startsWith("env."));
  const s = e.fields.enabled;
  const lock = lockOf(ctx, s);
  const canTest = showsMcpTest(s, ctx, { denied: !useAllowed(RPC.testMcpServer), isPublic: usePublic() });
  const [test, setTest] = useState("");
  const run = async () => {
    setTest("Testing…");
    try {
      setTest(mcpTestLine(await testMcp(e.name)));
    } catch (err) {
      setTest(`Failed: ${serverText(err)}`);
    }
  };
  const state: [Parameters<typeof Dot>[0]["tone"], string] = !on ? ["idle", "Off"] : pending ? ["warn", "Connects after a restart"] : ["ok", "On"];
  return (
    <li className="bg-background flex flex-col gap-2 rounded-xl border p-3 shadow-xs">
      <div className="flex items-center gap-2.5">
        <span className="bg-muted grid size-8 shrink-0 place-items-center rounded-lg">{url ? <Link2 className="size-4" /> : <Layers className="size-4" />}</span>
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-1.5">
            <span className="truncate text-[13.5px] font-semibold">{e.name}</span>
            <span className={TAG}>{url ? "URL" : "Command"}</span>
          </div>
          <span className="text-muted-foreground inline-flex items-center gap-1.5 text-[11.5px]">
            <Dot tone={state[0]} />
            {state[1]}
          </span>
        </div>
        <div title={lock || undefined}>
          <Switch small on={on} label={`Turn ${e.name} ${on ? "off" : "on"}`} onChange={lock || ctx.busy || !s ? undefined : (v) => void ctx.save({ [s.key]: String(v) }, [], `${e.name} is ${v ? "on" : "off"} after a restart.`)} />
        </div>
      </div>
      <p className="truncate border-t pt-1.5 font-mono text-[11.5px]">{url || valueOf(e, "command")}</p>
      {pairs.map((f) => (
        <Field key={f} label={f.slice(f.indexOf(".") + 1)}>
          {e.fields[f] ? <SettingControl s={e.fields[f]} label={`${e.name} ${f}`} placeholder="the new value" done="Saved. Only its fingerprint is kept." /> : null}
        </Field>
      ))}
      <div className="flex flex-wrap items-center gap-2 pt-0.5">
        {canTest ? (
          <button type="button" onClick={run} disabled={test === "Testing…"} title="Connect with the saved URL and headers: initialize, then list the tools" className={SMALL}>
            <Play />
            Test
          </button>
        ) : null}
        <RemoveEntry ctx={ctx} e={e} done={`${e.name} removed; agents lose its tools after a restart.`} />
        {test ? <span className="text-muted-foreground min-w-0 basis-full text-[11.5px] break-words">{test}</span> : null}
      </div>
    </li>
  );
}

function AddServer({ ctx, taken, close }: { ctx: Ctx; taken: string[]; close: () => void }) {
  const [kind, setKind] = useState<"command" | "url">("command");
  const [problem, setProblem] = useState("");
  const submit = async (ev: FormEvent<HTMLFormElement>) => {
    ev.preventDefault();
    const f = new FormData(ev.currentTarget);
    const name = String(f.get("name") ?? "").trim();
    const why = nameProblem(name, taken, false);
    if (why) return setProblem(why);
    const v = newServer(name, kind, String(f.get("target") ?? ""), String(f.get("pairs") ?? ""));
    if (await ctx.save(v, [], `${name} saved. Every agent gets its tools after a restart.`)) close();
  };
  const url = kind === "url";
  return (
    <li>
      <form onSubmit={submit} className="bg-background flex flex-col gap-2.5 rounded-xl border-2 border-[var(--tone-blue)]/50 p-3 shadow-xs">
        <div className="flex items-center gap-2">
          <span className="text-[13px] font-semibold">Add an MCP server</span>
          <span className="flex-1" />
          <Restart />
        </div>
        <Field label="Name">
          <input name="name" required placeholder="github" spellCheck={false} aria-label="Name" className={INPUT} onChange={() => setProblem("")} />
        </Field>
        <Field label="Type">
          <Seg label="Type" value={kind} options={[["command", "Command (stdio)"], ["url", "URL (streamable HTTP)"]]} onChange={setKind} />
        </Field>
        <Field label={url ? "URL" : "Command line"}>
          <input
            key={kind}
            name="target"
            required
            type={url ? "url" : "text"}
            placeholder={url ? "https://…/mcp" : "npx -y some-mcp-server"}
            spellCheck={false}
            aria-label={url ? "URL" : "Command line"}
            className={cn(INPUT, "font-mono")}
          />
        </Field>
        <Field label={url ? "Headers" : "Environment"} extra={<span className="text-muted-foreground/80">one “Name: value” a line; values are kept as fingerprints</span>}>
          <textarea
            name="pairs"
            rows={2}
            spellCheck={false}
            placeholder={url ? "Authorization: Bearer …" : "LOG_LEVEL: info"}
            aria-label={url ? "Headers" : "Environment"}
            className={cn(FIELD, "h-auto py-1.5 font-mono text-[12.5px]")}
          />
        </Field>
        {problem ? <p className="text-destructive text-[12px]">{problem}</p> : null}
        <div className="flex items-center gap-2 pt-1">
          <span className="flex-1" />
          <button type="button" onClick={close} className={SMALL}>
            Cancel
          </button>
          <button disabled={ctx.busy} className={cn(primaryButton, "h-7")}>
            Add
          </button>
        </div>
      </form>
    </li>
  );
}

const Note = ({ icon, children }: { icon: ReactNode; children: ReactNode }) => (
  <p className="text-muted-foreground bg-muted/40 flex items-start gap-2 rounded-lg border px-3 py-2 text-[12px] [&>svg]:mt-0.5 [&>svg]:size-3.5 [&>svg]:shrink-0">
    {icon}
    <span>{children}</span>
  </p>
);

type Tab = "agents" | "custom" | "mcp";

export function AgentsPane() {
  // The page's copy of the settings and its one save (setting-controls.tsx): no second read, no second write.
  const ed = useEdit();
  const list = { data: ed.list, error: null as string | null };
  const states = useLoad(listAgents, `agents-states-${ed.version}`);
  const [tab, setTab] = useState<Tab>("agents");
  const [adding, setAdding] = useState(false);
  const busy = ed.busy;
  const save = ed.save;

  const rows = list.data?.settings ?? [];
  const ro = ed.why;
  const ctx: Ctx = ed;

  if (list.error && !list.data)
    return (
      <Card className={GLASS}>
        <p className="text-destructive text-[13px]">Could not read the settings: {list.error}</p>
      </Card>
    );
  if (!list.data) return <p className="text-muted-foreground px-1 text-[13px]">Reading the settings…</p>;

  const byName = new Map((states.data?.agents ?? []).map((a) => [a.name, a]));
  const all = agentsOf(rows);
  const builtins = all.filter((e) => !e.custom);
  const custom = all.filter((e) => e.custom);
  const servers = serversOf(rows);
  const enabledRow = rows.find((s) => s.key === "agents.enabled");
  const defaultRow = rows.find((s) => s.key === "agents.default");
  const enabled = unquote(enabledRow?.next_value) === "true";
  const def = unquote(defaultRow?.next_value) || states.data?.default_agent || "claude";
  const readyOf = (e: Entry): Ready => {
    const a = byName.get(e.name);
    const waits = Object.values(e.fields).some((s) => s.pending);
    if (!a) return { ok: false, text: states.error ? `Not known: ${states.error}` : waits ? "Not ready: waits for a restart" : "Not ready: not running" };
    if (!a.ready) return { ok: false, text: `Not ready: ${a.reason || "unknown"}` };
    const cli = !e.custom && CLI_AGENTS.includes(e.name);
    // A CLI agent's version is its CLI's; an Anthropic API agent runs through the claude CLI; an OpenAI one
    // reports its URL, which the card already shows.
    const how = cli ? (a.version ? ` · ${a.version}` : "") : protocolOf(e) === "anthropic" ? " · through the claude CLI" : "";
    return { ok: true, text: `${cli && a.auth === "subscription" ? "Signed in" : "Ready"}${how}${waits ? " · changes wait for a restart" : ""}` };
  };
  const card = (e: Entry) => <AgentCard key={e.prefix} ctx={ctx} e={e} ready={readyOf(e)} isDefault={def === e.name} defaultRow={defaultRow} />;
  const tabs: [Tab, string, number][] = [
    ["agents", "Agents", builtins.length],
    ["custom", "Custom APIs", custom.length],
    ["mcp", "MCP servers", servers.length],
  ];
  const lock = lockOf(ctx, enabledRow);
  const pick = (t: Tab) => (setTab(t), setAdding(false));

  return (
    <Card className={cn(GLASS, "max-w-3xl")} bodyClass="p-0">
      <div className="flex items-center gap-3 border-b px-4 py-3">
        <div className="min-w-0 flex-1">
          <div className="text-[13px] font-medium">Agents</div>
          <p className="text-muted-foreground text-[11.5px]">{enabled ? "On. Only this machine can start a run." : "Off, so nothing runs. Only this machine can start a run."}</p>
        </div>
        <div title={lock || undefined}>
          <Switch on={enabled} label="Agents" onChange={lock || busy || !enabledRow ? undefined : (v) => void save({ "agents.enabled": String(v) }, [], v ? "Agents are on." : "Agents are off. Nothing runs.")} />
        </div>
      </div>
      {ro ? (
        <div className="px-4 pt-3">
          <Note icon={<Lock />}>{ro}</Note>
        </div>
      ) : null}
      <div className="px-4 pt-3">
        <div role="tablist" aria-label="Sections" className="bg-muted/40 flex flex-wrap gap-0.5 rounded-lg border p-0.5">
          {tabs.map(([k, label, n]) => (
            <button
              key={k}
              type="button"
              role="tab"
              aria-selected={k === tab}
              onClick={() => pick(k)}
              className={cn(
                "ring-ring inline-flex h-7 flex-auto items-center justify-center gap-1.5 rounded-md px-2 text-[12px] whitespace-nowrap outline-none focus-visible:ring-2",
                k === tab ? "bg-background text-foreground shadow-xs" : "text-muted-foreground hover:text-foreground",
              )}
            >
              <span>{label}</span>
              <span className="text-muted-foreground tabular-nums">{n}</span>
            </button>
          ))}
        </div>
      </div>
      <div className="flex flex-col gap-3 px-4 py-3">
        {tab === "agents" ? (
          <>
            <Note icon={<ShieldCheck />}>A subscription never falls back to a paid key. When its limit runs out, the run stops with an error.</Note>
            <ul role="radiogroup" aria-label="Default agent" className="flex flex-col gap-2.5">
              {builtins.map(card)}
            </ul>
          </>
        ) : tab === "custom" ? (
          <>
            <Note icon={<Info />}>
              Any API that speaks the Anthropic or the OpenAI chat protocol. Anthropic runs through the claude CLI with every tool; OpenAI-compatible runs ahto's chat
              driver. Custom APIs show in the agent picker under Custom.
            </Note>
            <ul role="radiogroup" aria-label="Default agent" className="flex flex-col gap-2.5">
              {adding ? <AddCustom ctx={ctx} taken={all.map((e) => e.name)} close={() => setAdding(false)} /> : null}
              {custom.map(card)}
            </ul>
            {!adding ? (
              <button type="button" disabled={!!ro} title={ro || undefined} onClick={() => setAdding(true)} className={cn(outlineButton, "self-start")}>
                <Plus />
                Add custom API
              </button>
            ) : null}
          </>
        ) : (
          <>
            <Note icon={<Layers />}>Every server here is attached to every agent as tools: to Claude as --mcp-config, to Codex as mcp_servers, and to the chat agents through ahto.</Note>
            <ul className="flex flex-col gap-2.5">
              {adding ? <AddServer ctx={ctx} taken={servers.map((e) => e.name)} close={() => setAdding(false)} /> : null}
              {servers.map((e) => (
                <ServerCard key={e.prefix} ctx={ctx} e={e} />
              ))}
              {!servers.length && !adding ? <li className="text-muted-foreground px-1 text-[12.5px]">No MCP servers yet.</li> : null}
            </ul>
            {!adding ? (
              <button type="button" disabled={!!ro} title={ro || undefined} onClick={() => setAdding(true)} className={cn(outlineButton, "self-start")}>
                <Plus />
                Add MCP server
              </button>
            ) : null}
          </>
        )}
      </div>
      <footer className="flex flex-col gap-2 border-t px-4 py-3">
        <p className="text-muted-foreground flex items-start gap-1.5 text-[11.5px]">
          <Lock className="mt-px size-3.5 shrink-0" />
          Keys stay on this machine; the page only ever shows a fingerprint.
        </p>
        <p className="text-muted-foreground text-[12px]">
          Switches, models and the default apply at once. Keys, URLs, protocols, custom APIs and MCP servers wait for a restart, as the banner above lists.
        </p>
      </footer>
    </Card>
  );
}
