// This browser's storage, made safe. `localStore`, `Store` and `writeSafe`
// live here, in one place (2026-11-23).

// This browser's localStorage, or null where reading it throws (a private window, blocked site data).
export function localStore(): Storage | null {
  try {
    return window.localStorage;
  } catch {
    return null;
  }
}

export type Store = Pick<Storage, "getItem" | "setItem" | "removeItem">;

/** Writes so a failed write never loses what was there: the old text is kept under `key.prev`, the new one read back. */
export function writeSafe(st: Store, key: string, text: string): boolean {
  let old: string | null = null;
  try {
    old = st.getItem(key);
  } catch {
    /* unreadable: still try to write */
  }
  try {
    if (old !== null && old !== text) st.setItem(`${key}.prev`, old);
  } catch {
    /* no room for the spare copy: the write below decides */
  }
  try {
    st.setItem(key, text);
    return st.getItem(key) === text;
  } catch {
    try {
      if (old !== null) st.setItem(key, old);
    } catch {
      /* nothing more can be done */
    }
    return false;
  }
}
