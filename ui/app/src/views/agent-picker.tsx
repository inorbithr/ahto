// A list in a popover, and the agent picker built on it (atlas/studies/0033-a-home-page-built-on-what-ahto-has.md).
// The list is a listbox the keys of listbox.ts drive: arrows, Home and End light a row, Enter picks it, Esc closes
// and gives focus back to the button. On a wide screen it opens under its button (above when there is no room
// below); under 640px it is a sheet from the bottom with a backdrop. Home's panel width picker uses the same list.
import { cn } from "@inorbithr/ui/frame/cn";
import { Check, ChevronDown, Send, Settings2 } from "lucide-react";
import { type KeyboardEvent, type ReactNode, type RefObject, useCallback, useEffect, useId, useLayoutEffect, useRef, useState } from "react";
import { type Agent, MANAGE_AGENTS, askAgent, listAgents, pickedOf, providerOf, readPick, stateOf, toneOf, writePick } from "../agents.ts";
import { RPC, useLoad } from "../api.ts";
import { runPageAt } from "../debug.ts";
import { abortable, cached } from "./security-advisories.tsx";
import { useAllowed, usePublic } from "../notifications.tsx";
import { listKey } from "../listbox.ts";
import { Dot, FIELD, useDismiss, useMedia } from "../parts.tsx";

/** The button that opens a list: the mock's chip. */
export const POPCHIP =
  "bg-background hover:bg-accent ring-ring inline-flex h-8 min-w-0 shrink-0 items-center gap-1.5 rounded-md border px-2 text-[12.5px] font-medium shadow-xs outline-none transition-colors focus-visible:ring-2 aria-expanded:bg-accent";

export type ListOption = { id: string; label: string; node: ReactNode; disabled?: boolean };

/** Where the wide popover sits: under the button, or above it when there is no room below; kept on screen. */
function placeAt(anchor: HTMLElement, width: number, height: number) {
  const r = anchor.getBoundingClientRect();
  const left = Math.max(8, Math.min(r.left, innerWidth - width - 8));
  const below = innerHeight - r.bottom - 8;
  const up = below < Math.min(height, 260) && r.top > below;
  return up ? { left, bottom: innerHeight - r.top + 6 } : { left, top: r.bottom + 6 };
}

/**
 * A listbox in a popover, open while `open`. `anchor` is the button that opened it, which gets focus back on
 * Esc. Picking a row calls `onPick` and closes it.
 */
export function ListPopover({
  open,
  onClose,
  anchor,
  label,
  options,
  value,
  onPick,
  footer,
  width = 300,
}: {
  open: boolean;
  onClose: () => void;
  anchor: RefObject<HTMLElement | null>;
  label: string;
  options: ListOption[];
  value: string;
  onPick: (id: string) => void;
  footer?: ReactNode;
  width?: number;
}) {
  const wide = useMedia("(min-width: 640px)");
  const id = useId();
  const list = useRef<HTMLUListElement>(null);
  const [active, setActive] = useState(-1);
  const [pos, setPos] = useState<{ left: number; top?: number; bottom?: number } | null>(null);
  const close = useCallback(() => onClose(), [onClose]);
  const box = useDismiss<HTMLDivElement>(open, close);

  useEffect(() => {
    if (!open) return;
    setActive(Math.max(0, options.findIndex((o) => o.id === value)));
    // Focus the list once it is on screen, so the keys work at once.
    const t = requestAnimationFrame(() => list.current?.focus({ preventScroll: true }));
    return () => cancelAnimationFrame(t);
  }, [open]);

  useLayoutEffect(() => {
    if (!open || !wide || !anchor.current) return;
    const place = () => anchor.current && setPos(placeAt(anchor.current, width, box.current?.offsetHeight ?? 320));
    place();
    addEventListener("resize", place);
    addEventListener("scroll", place, true);
    return () => {
      removeEventListener("resize", place);
      removeEventListener("scroll", place, true);
    };
  }, [open, wide, anchor, width, box]);

  useEffect(() => {
    if (active >= 0) document.getElementById(`${id}-${active}`)?.scrollIntoView({ block: "nearest" });
  }, [active, id]);

  if (!open) return null;

  const pick = (i: number) => {
    const o = options[i];
    if (!o || o.disabled) return;
    onPick(o.id);
    onClose();
    anchor.current?.focus();
  };
  const onKey = (e: KeyboardEvent) => {
    const a = listKey(e.key, active, options.length);
    if (a.kind === "none") return;
    if (a.kind !== "close" || a.refocus) e.preventDefault();
    // Esc is ours here: useDismiss would close too, but the button should get focus back.
    e.stopPropagation();
    if (a.kind === "move") setActive(a.to);
    else if (a.kind === "pick") pick(a.index);
    else {
      onClose();
      if (a.refocus) anchor.current?.focus();
    }
  };

  const panel = (
    <div
      ref={box}
      className={cn(
        "bg-popover text-popover-foreground fixed z-[70] flex flex-col border shadow-xl",
        wide ? "pop-in rounded-xl" : "inset-x-0 bottom-0 max-h-[80vh] rounded-t-2xl pb-[env(safe-area-inset-bottom)]",
      )}
      style={wide ? { width, ...(pos ?? { left: -9999, top: 0 }) } : undefined}
    >
      {wide ? null : <span aria-hidden className="bg-muted-foreground/30 mx-auto mt-2 h-1 w-9 shrink-0 rounded-full" />}
      {wide ? null : <p className="text-muted-foreground px-4 pt-2 pb-1 text-[12px] font-medium">{label}</p>}
      <ul
        ref={list}
        role="listbox"
        aria-label={label}
        tabIndex={0}
        aria-activedescendant={active >= 0 ? `${id}-${active}` : undefined}
        onKeyDown={onKey}
        className="max-h-[min(60vh,420px)] overflow-y-auto overscroll-contain p-1.5 outline-none"
      >
        {options.map((o, i) => (
          <li
            key={o.id}
            id={`${id}-${i}`}
            role="option"
            aria-selected={o.id === value}
            aria-disabled={o.disabled || undefined}
            data-on={i === active ? "" : undefined}
            onPointerMove={() => i !== active && setActive(i)}
            onClick={() => pick(i)}
            className={cn("data-[on]:bg-accent flex cursor-pointer items-center gap-2.5 rounded-lg px-2 py-2 text-[13px]", o.disabled && "cursor-not-allowed opacity-50")}
          >
            <span className="flex min-w-0 flex-1 items-center gap-2.5">{o.node}</span>
            <Check aria-hidden className={cn("size-4 shrink-0", o.id === value ? "opacity-100" : "opacity-0")} />
          </li>
        ))}
      </ul>
      {footer ? <div className="border-t p-1.5">{footer}</div> : null}
    </div>
  );
  return wide ? (
    panel
  ) : (
    <>
      <div aria-hidden className="fixed inset-0 z-[65] bg-black/40" />
      {panel}
    </>
  );
}

/** The gateway's agents, one read shared by the ask bar and Home's panels within a minute. */
export const useAgents = () => {
  const pub = usePublic();
  // Not asked before GetInfo has answered, nor on a public server, which refuses it.
  const on = pub === false;
  return useLoad((s) => (on ? abortable(cached("agents", () => listAgents()), s) : Promise.resolve(null)), `agents:${on}`);
};

/** An agent's mark: a round letter in its maker's colour. */
export function AgentMark({ name, size = 16 }: { name: string; size?: number }) {
  const tone = toneOf(name);
  return (
    <span
      aria-hidden
      className={cn("inline-grid shrink-0 place-items-center rounded-full font-semibold uppercase", !tone && "bg-muted text-foreground border")}
      style={{ width: size, height: size, fontSize: Math.round(size * 0.5), ...(tone ? { background: tone.bg, color: tone.fg } : null) }}
    >
      {name.slice(0, 1)}
    </span>
  );
}

/** One agent's row in the list: mark, name, who makes it, and a dot for whether it is on. */
function AgentRow({ a }: { a: Agent }) {
  const s = stateOf(a);
  return (
    <>
      <AgentMark name={a.name} size={28} />
      <span className="flex min-w-0 flex-1 flex-col">
        <span className="truncate font-medium">{a.name}</span>
        <span className="text-muted-foreground truncate text-[11.5px]">{providerOf(a.name)}</span>
      </span>
      <span className="text-muted-foreground flex shrink-0 items-center gap-1.5 text-[11.5px]" title={s.text}>
        <Dot tone={s.ready ? "ok" : "idle"} />
        {s.ready ? "ready" : "off"}
      </span>
    </>
  );
}

/**
 * The agent picker: a chip with the picked agent's mark and name, opening the list of agents. Agents are keys
 * in ahto's config file, which Settings › Agents edits, so the list's foot links there rather than editing them here.
 */
export function AgentPicker({ agents, value, onChange, className }: { agents: Agent[]; value: string; onChange: (name: string) => void; className?: string }) {
  const [open, setOpen] = useState(false);
  const btn = useRef<HTMLButtonElement>(null);
  const picked = agents.find((a) => a.name === value);
  const close = useCallback(() => setOpen(false), []);
  return (
    <>
      <button
        ref={btn}
        type="button"
        aria-haspopup="listbox"
        aria-expanded={open}
        aria-label={`Agent: ${value || "none"}. Change agent`}
        onClick={() => setOpen((o) => !o)}
        className={cn(POPCHIP, className)}
      >
        <AgentMark name={value || "?"} />
        <span className="max-w-[9rem] truncate">{value || "No agent"}</span>
        {picked ? <Dot tone={stateOf(picked).ready ? "ok" : "idle"} /> : null}
        <ChevronDown aria-hidden className="text-muted-foreground size-3.5" />
      </button>
      <ListPopover
        open={open}
        onClose={close}
        anchor={btn}
        label="Agents"
        value={value}
        onPick={onChange}
        options={agents.map((a) => ({ id: a.name, label: a.name, node: <AgentRow a={a} /> }))}
        footer={
          <a
            href={MANAGE_AGENTS}
            onClick={close}
            className="text-muted-foreground hover:text-foreground hover:bg-accent flex items-center gap-2 rounded-lg px-2 py-2 text-[12.5px]"
            title="Settings › Agents turns agents on, keys and tests them"
          >
            <Settings2 className="size-4" /> Manage agents…
          </a>
        }
      />
    </>
  );
}

/** Whether an agent can be asked from this browser: one is ready and the gateway lets this browser run agents.
 *  Home's search card shows and defaults to Agent by this. */
export function useCanAsk(): boolean {
  const list = useAgents();
  const allowed = useAllowed(RPC.askAgent);
  return allowed && !!list.data?.agents.some((a) => stateOf(a).ready);
}

/**
 * Ask an agent from Home's ask bar: the picker, the question and the answer. Asking needs the agent on
 * (Settings › Agents) and a gateway that lets this browser run agents; otherwise Ask is off and says why.
 */
export function AgentAsk({ seed }: { seed?: { text: string; n: number } }) {
  const list = useAgents();
  const pub = usePublic();
  const [pick, setPick] = useState(readPick);
  const [prompt, setPrompt] = useState("");
  const [busy, setBusy] = useState(false);
  const [answer, setAnswer] = useState<{ text: string; run_id: string } | null>(null);
  const [failed, setFailed] = useState("");
  const allowed = useAllowed(RPC.askAgent);
  const agents = list.data?.agents ?? [];
  const name = pickedOf(list.data, pick);
  const agent = agents.find((a) => a.name === name);
  const state = agent ? stateOf(agent) : null;
  // Whether it is off, and why when the gateway says more than "Off".
  const off = !agent ? `${name || "No agent"} is not listed` : state && !state.ready ? `${name} is ${state.text === "Off" ? "off" : `off: ${state.text}`}` : "";
  const why = pub
    ? "Agents are off on this public server"
    : !agents.length
    ? list.error
      ? "Could not read the agents"
      : "No agents in ahto's config file"
    : off || (!allowed ? "This gateway does not let this browser run agents" : "");
  const send = (text: string) => {
    if (why || !text.trim() || busy) return;
    setBusy(true);
    setFailed("");
    setAnswer(null);
    askAgent(name, text.trim())
      .then(setAnswer)
      .catch((e: unknown) => setFailed(e instanceof Error ? e.message : "The agent did not answer"))
      .finally(() => setBusy(false));
  };
  const ask = () => send(prompt);
  // A question chip on the card asks as soon as the agent list has loaded.
  const asked = useRef(0);
  useEffect(() => {
    if (!seed || seed.n === asked.current || !agents.length) return;
    asked.current = seed.n;
    setPrompt(seed.text);
    send(seed.text);
  });
  return (
    <div className="flex flex-col gap-2">
      <div className={cn(FIELD, "flex h-10 items-center gap-2 pr-1 pl-1")}>
        <AgentPicker
          agents={agents}
          value={name}
          onChange={(n) => {
            setPick(n);
            writePick(n);
          }}
        />
        <input
          value={prompt}
          onChange={(e) => setPrompt(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Enter") {
              e.preventDefault();
              ask();
            }
          }}
          placeholder={name ? `Ask ${name} about the code in the lake` : "Ask an agent"}
          aria-label="Ask an agent"
          autoComplete="off"
          className="min-w-0 flex-1 bg-transparent text-[14px] outline-none"
        />
        <button
          type="button"
          onClick={ask}
          disabled={!!why || !prompt.trim() || busy}
          title={why || undefined}
          className="bg-foreground text-background inline-flex h-8 shrink-0 items-center gap-1.5 rounded-md px-3 text-[12.5px] font-medium disabled:cursor-not-allowed disabled:opacity-40"
        >
          <Send className="size-3.5" />
          {busy ? "Asking…" : "Ask"}
        </button>
      </div>
      {off && agents.length ? (
        <p className="text-muted-foreground text-[12px]">
          {off.replace(/\.?$/, ".")}{" "}
          <a href={MANAGE_AGENTS} className="text-foreground underline-offset-2 hover:underline">
            Turn it on in Settings › Agents
          </a>
        </p>
      ) : null}
      {failed ? <p className="text-destructive text-[12.5px]">{failed}</p> : null}
      {answer ? (
        <div className="bg-muted/30 rounded-lg border px-3 py-2.5 text-[13px] leading-relaxed">
          <p className="whitespace-pre-wrap">{answer.text || "The agent answered with no text."}</p>
          {answer.run_id ? (
            <a href={runPageAt(answer.run_id)} className="text-muted-foreground hover:text-foreground mt-1.5 inline-block text-[12px]">
              Open the run in the Debugger
            </a>
          ) : null}
        </div>
      ) : null}
    </div>
  );
}
