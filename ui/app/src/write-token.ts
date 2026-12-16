// The write token this browser tab holds (issue 1488). A gateway open to the network with sign-in off takes a
// change only with its write token and does not hand it to the page, so a person enters it once per tab. It is kept
// in tab memory and in sessionStorage under one key: a reload keeps it, a new tab does not have it, closing the tab
// forgets it. This is the only reader and writer of that key. The value goes to the gateway in the Ahto-Write header
// (api.ts `send`) and the WebSocket's auth frame, and nowhere else: not a URL, not localStorage, not a log, not an
// Error, not text the page shows.
import { useSyncExternalStore } from "react";

const KEY = "ahto:write-token";

type Store = Pick<Storage, "getItem" | "setItem" | "removeItem">;

/** A holder over `store` (a function, since a browser may refuse the storage when it is first touched). A storage that
 *  throws leaves the value in memory for the page's life. */
export function makeWriteToken(store: () => Store = () => sessionStorage) {
  let mem: string | undefined;
  let loaded = false;
  const listeners = new Set<() => void>();
  const changed = () => listeners.forEach((l) => l());
  const load = () => {
    if (loaded) return;
    loaded = true;
    try {
      mem = store().getItem(KEY) || undefined;
    } catch {
      /* storage is blocked: memory only */
    }
  };
  return {
    /** The token this tab holds, or undefined. */
    get(): string | undefined {
      load();
      return mem;
    },
    /** Holds `value` for this tab; an empty one forgets. */
    set(value: string) {
      load();
      const v = value.trim();
      if (!v) return this.clear();
      mem = v;
      try {
        store().setItem(KEY, v);
      } catch {
        /* memory only */
      }
      changed();
    },
    clear() {
      load();
      mem = undefined;
      try {
        store().removeItem(KEY);
      } catch {
        /* memory only */
      }
      changed();
    },
    held: () => {
      load();
      return mem !== undefined;
    },
    subscribe(l: () => void) {
      listeners.add(l);
      return () => void listeners.delete(l);
    },
  };
}

/** This tab's token. */
export const writeToken = makeWriteToken();

/** Whether this tab holds a token (never the token itself), for a view. */
export const useWriteTokenHeld = () => useSyncExternalStore(writeToken.subscribe, writeToken.held, writeToken.held);
