// The one control set for a gateway setting (PR 3, issue 1254): a switch, a number, text, a choice or a secret, each
// saved through UpdateSettings (POST /v1/settings, RFC 0011) and each with Reset to default. The Settings rows and the
// Agents pane's cards both use it; the agents editor's own ChoiceRow, TextRow and SecretRow are gone. The rules (which
// control, what may change, what a save sends) are in settings-data.ts, where node --test reads them.
import { cn } from "@inorbithr/ui/frame/cn";
import { KeyRound, Undo2 } from "lucide-react";
import { createContext, type FormEvent, useContext, useState } from "react";
import type { Gate, Setting, SettingsList } from "../agents-settings.ts";
import { FIELD, Seg, Switch, outlineButton } from "../parts.tsx";
import { type ControlKind, HIDDEN, canEdit, controlOf, editText, optionsOf, resetOf, show, writeOf } from "../settings-data.ts";

/** What a page gives its controls: whether this visitor may change settings, and how a change is saved. */
export type Edit = Gate & {
  /** An admin on a gateway that is not public, can save and takes UpdateSettings. */
  on: boolean;
  /** Whether UpdateSettings is in GetInfo's denied_rpcs (with `why` and `list.writable`, what `lockOf` reads). */
  denied: boolean;
  busy: boolean;
  /** The page's copy of GET /v1/settings (replaced by each save's answer), and a count that goes up with every save. */
  list: SettingsList | null;
  version: number;
  /** One save, all or nothing. Resolves true when the gateway took it; `done` is the line to say. */
  save: (values: Record<string, string>, unset?: string[], done?: string) => Promise<boolean>;
};
export const EditContext = createContext<Edit>({ on: false, why: "Settings are not loaded.", denied: false, busy: false, list: null, version: 0, save: async () => false });
export const useEdit = () => useContext(EditContext);

export const SMALL = cn(outlineButton, "h-7 px-2.5 text-[12px]");
const INPUT = cn(FIELD, "h-8 min-w-0 text-[12.5px]");

/** The value as plain text, for a row that cannot change: On or Off for a switch, the fingerprint for a secret. */
export function ReadValue({ s, hidden }: { s: Setting; hidden?: boolean }) {
  if (hidden) return <span className="text-muted-foreground block py-1.5 text-right text-[12.5px] italic">{HIDDEN}</span>;
  const k = controlOf(s);
  const text =
    k === null ? "In the config file" : k === "secret" ? (editText(s) ? `set · ${editText(s)}` : "not set") : k === "switch" ? (show(s.value) === "on" ? "On" : "Off") : show(s.value);
  return (
    <span title={text} className="block max-w-full truncate py-1.5 text-right font-mono text-[12.5px]" data-readonly>
      {text}
    </span>
  );
}

/** A control for one setting. Where the row may not change it shows the value as text and no control. */
export function SettingControl({ s, label, placeholder, done, mono = true, compact }: { s: Setting; label: string; placeholder?: string; done?: string; mono?: boolean; compact?: boolean }) {
  const ed = useEdit();
  if (!canEdit(s, ed)) return <ReadValue s={s} />;
  const kind = controlOf(s) as ControlKind;
  const say = (v: string) => done ?? `${label}: ${v}.`;
  if (kind === "switch") {
    const on = editText(s) === "true";
    return <Switch on={on} label={label} onChange={ed.busy ? undefined : (v) => void ed.save({ [s.key]: String(v) }, [], done ?? `${label} is ${v ? "on" : "off"}.`)} />;
  }
  if (kind === "choice") {
    const options = optionsOf(s.key) ?? [];
    const value = editText(s) || options[0][0];
    // A short list is a segmented control; a long one (log levels) a select.
    if (options.length <= 3)
      return <Seg label={label} value={value} options={options.map(([v, t]) => [v, t, { disabled: ed.busy }])} onChange={(v) => v !== value && void ed.save({ [s.key]: JSON.stringify(v) }, [], say(options.find((o) => o[0] === v)?.[1] ?? v))} />;
    return (
      <select
        aria-label={label}
        value={value}
        disabled={ed.busy}
        onChange={(e) => void ed.save({ [s.key]: JSON.stringify(e.target.value) }, [], say(e.target.value))}
        className={cn(FIELD, "h-8 text-[12.5px]")}
      >
        {options.map(([v, t]) => (
          <option key={v} value={v}>
            {t}
          </option>
        ))}
      </select>
    );
  }
  if (kind === "secret") return <Secret s={s} label={label} placeholder={placeholder} done={done ?? "Saved. Only its fingerprint is kept."} compact={compact} />;
  return <Typed s={s} kind={kind} label={label} placeholder={placeholder} mono={mono} say={say} />;
}

/** A number, text or comma separated list edited in place: saved on Enter or when the field loses focus, if it changed. */
function Typed({ s, kind, label, placeholder, mono, say }: { s: Setting; kind: ControlKind; label: string; placeholder?: string; mono: boolean; say: (v: string) => string }) {
  const ed = useEdit();
  const now = editText(s);
  const [draft, setDraft] = useState<string | null>(null);
  const [bad, setBad] = useState("");
  const commit = () => {
    if (draft === null) return;
    const text = draft.trim();
    setDraft(null);
    if (text === now) return;
    const w = writeOf(s, text);
    if ("error" in w) return setBad(w.error);
    setBad("");
    void ed.save({ [s.key]: w.yaml }, [], say(text || "empty"));
  };
  return (
    <div className="w-full">
      <input
        type={kind === "number" ? "number" : "text"}
        inputMode={kind === "number" ? "decimal" : undefined}
        value={draft ?? now}
        onChange={(e) => setDraft(e.target.value)}
        onBlur={commit}
        onKeyDown={(e) => {
          if (e.key === "Enter") commit();
          if (e.key === "Escape") (setDraft(null), setBad(""));
        }}
        disabled={ed.busy}
        aria-label={label}
        aria-invalid={bad ? true : undefined}
        placeholder={placeholder ?? (kind === "list" ? "comma separated" : "empty")}
        spellCheck={false}
        className={cn(INPUT, mono && "font-mono")}
      />
      {bad ? <p className="text-destructive mt-1 text-[11.5px]">{bad}</p> : null}
    </div>
  );
}

/** A secret: its fingerprint and Replace once saved, a password field until then. The value is sent once and never read
 *  back; the gateway answers with "sha256:" and 12 hex characters, and that is all this shows. */
function Secret({ s, label, placeholder, done, compact }: { s: Setting; label: string; placeholder?: string; done: string; compact?: boolean }) {
  const ed = useEdit();
  const [replacing, setReplacing] = useState(false);
  const fp = editText(s);
  if (fp && !replacing)
    return (
      <div className="flex w-full items-center gap-2">
        <span className="bg-muted/50 flex h-8 min-w-0 flex-1 items-center gap-1.5 rounded-md border px-2.5 font-mono text-[12px]" aria-label={`${label}: saved, fingerprint ${fp}`}>
          <KeyRound className="text-muted-foreground size-3.5 shrink-0" />
          <span className="truncate">{fp}</span>
        </span>
        <button type="button" disabled={ed.busy} onClick={() => setReplacing(true)} className={SMALL}>
          Replace
        </button>
      </div>
    );
  const submit = async (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    const input = e.currentTarget.elements.namedItem("secret") as HTMLInputElement;
    const w = writeOf(s, input.value);
    if ("error" in w) return;
    const ok = await ed.save({ [s.key]: w.yaml }, [], done);
    input.value = "";
    if (ok) setReplacing(false);
  };
  return (
    <form onSubmit={submit} className={cn("flex w-full items-center gap-2", compact && "flex-wrap")}>
      <input name="secret" type="password" autoComplete="off" spellCheck={false} required disabled={ed.busy} aria-label={label} placeholder={placeholder ?? "Paste a value"} className={cn(INPUT, "font-mono")} />
      <button disabled={ed.busy} className={SMALL}>
        Save
      </button>
      {fp ? (
        <button type="button" onClick={() => setReplacing(false)} className={SMALL}>
          Cancel
        </button>
      ) : null}
    </form>
  );
}

/** Reset to default, in a slot that is always there so the controls do not move: it shows for a changed row that may change. */
export function ResetButton({ s, label }: { s: Setting; label: string }) {
  const ed = useEdit();
  const r = resetOf(s, ed);
  return (
    <button
      type="button"
      aria-label={`Reset ${label} to default`}
      title="Reset to default"
      disabled={!r || ed.busy}
      tabIndex={r ? 0 : -1}
      onClick={() => r && void ed.save(r.values, r.unset, `${label} is back to its default.`)}
      className={cn("text-muted-foreground hover:text-foreground ring-ring/50 grid size-7 shrink-0 place-items-center rounded-md outline-none focus-visible:ring-2", !r && "invisible")}
    >
      <Undo2 className="size-3.5" />
    </button>
  );
}
