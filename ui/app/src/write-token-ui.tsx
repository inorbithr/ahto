// Where a person enters the write token for this tab (issue 1488): one field, used in the prompt that opens on a refused
// write and in Settings > Security. The value is never shown, never prefilled and never in an attribute: the input is
// a password field, empty after saving, and the state is only "Held for this tab" or "None held".
import { useCallback, useEffect, useId, useRef, useState } from "react";
import { WRITE_TOKEN_EVENT } from "./api.ts";
import { useNotifications } from "./notifications.tsx";
import { Dialog, FIELD, outlineButton } from "./parts.tsx";
import { useWriteTokenHeld, writeToken } from "./write-token.ts";

export const SAVED_TEXT = "Token saved. Repeat the change.";
const HELP = "Kept for this tab only. Closing the tab forgets it.";

/** The labelled input, "Use token", the state line and "Forget". `onSaved` runs after a token is kept. */
export function WriteTokenField({ onSaved, autoFocus, described }: { onSaved?: () => void; autoFocus?: boolean; described?: string }) {
  const held = useWriteTokenHeld();
  const [value, setValue] = useState("");
  const id = useId();
  const input = useRef<HTMLInputElement>(null);
  const use = (e: React.FormEvent) => {
    e.preventDefault();
    if (!value.trim()) return;
    writeToken.set(value);
    setValue("");
    onSaved?.();
  };
  const forget = () => {
    writeToken.clear();
    setValue("");
    input.current?.focus();
  };
  return (
    <form onSubmit={use} className="flex w-full min-w-0 flex-col gap-1.5" autoComplete="off">
      <label htmlFor={id} className="text-[12.5px] font-medium">
        Write token
      </label>
      <div className="flex min-w-0 gap-2">
        <input
          id={id}
          ref={input}
          name="gateway-write-token"
          type="password"
          autoComplete="off"
          spellCheck={false}
          autoFocus={autoFocus}
          value={value}
          onChange={(e) => setValue(e.target.value)}
          aria-describedby={`${described ? `${described} ` : ""}${id}-help ${id}-state`}
          className={`${FIELD} min-w-0 font-mono`}
        />
        <button type="submit" className={outlineButton} disabled={!value.trim()}>
          Use token
        </button>
        {held ? (
          <button type="button" className={outlineButton} onClick={forget}>
            Forget
          </button>
        ) : null}
      </div>
      <p id={`${id}-help`} className="text-muted-foreground text-[12px]">
        {HELP}
      </p>
      <p id={`${id}-state`} role="status" aria-live="polite" className="text-muted-foreground text-[12.5px]">
        {held ? "Held for this tab" : "None held"}
      </p>
    </form>
  );
}

/** The prompt the shell opens when a write is refused for want of the write token (api.ts WRITE_TOKEN_EVENT): the
 *  refusal's words, the field and Cancel. It retries nothing: the person repeats the change, their form still as it was.
 *  Not on a public gateway, and not where the gateway gave the page its token. */
export function WriteTokenPrompt() {
  const info = useNotifications().gateway.data?.info;
  const [said, setSaid] = useState<string | null>(null);
  const [kept, setKept] = useState(false);
  const back = useRef<HTMLElement | null>(null);
  const card = useRef<HTMLDivElement>(null);
  const offered = !!info && !info.public && !(globalThis as { ahtoWriteToken?: string }).ahtoWriteToken;
  useEffect(() => {
    if (!offered) return;
    const on = (e: Event) => {
      if (said === null) back.current = document.activeElement as HTMLElement | null;
      setSaid(String((e as CustomEvent<string>).detail ?? ""));
      setKept(false);
    };
    window.addEventListener(WRITE_TOKEN_EVENT, on);
    return () => window.removeEventListener(WRITE_TOKEN_EVENT, on);
  }, [offered, said]);
  const close = useCallback(() => {
    setSaid(null);
    back.current?.focus();
  }, []);
  if (said === null || !offered) return null;
  // Tab stays inside the dialog while it is open.
  const trap = (e: React.KeyboardEvent) => {
    if (e.key !== "Tab" || !card.current) return;
    const f = [...card.current.querySelectorAll<HTMLElement>("input,button:not(:disabled)")];
    if (!f.length) return;
    const at = f.indexOf(document.activeElement as HTMLElement);
    const next = e.shiftKey ? (at <= 0 ? f.length - 1 : at - 1) : at === f.length - 1 ? 0 : at + 1;
    e.preventDefault();
    f[next].focus();
  };
  return (
    <Dialog title="Write token needed" onClose={close}>
      <div ref={card} onKeyDown={trap} className="flex flex-col gap-3 px-5 py-4">
        <p id="write-token-refusal" role="status" aria-live="polite" className="text-[13px] text-pretty">
          {kept ? SAVED_TEXT : said}
        </p>
        <WriteTokenField autoFocus described="write-token-refusal" onSaved={() => setKept(true)} />
        <div className="flex justify-end">
          <button type="button" className={outlineButton} onClick={close}>
            {kept ? "Close" : "Cancel"}
          </button>
        </div>
      </div>
    </Dialog>
  );
}
