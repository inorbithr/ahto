// The second part of this page's session secret. The gateway keeps a browser's session under two parts: the first
// is in a cookie no script reads; the second comes once, in the answer of the sign-in (`page_secret`), and stays in
// this page's own storage. A call needs both. Every
// call carries it in a header (api.ts `send`), a WebSocket as an offered subprotocol. It goes to the page's own
// gateway and nowhere else: not a URL, a log, an Error or text the page shows. This is its only reader and writer.
const KEY = "ahto:page-part";
export const PAGE_HEADER = "ahto-page";
const PROTOCOL = "ahto-page.";

let mem = ""; // for a browser that keeps no storage: the page's life
const part = () => {
  try {
    return localStorage.getItem(KEY) ?? ""; // read each time: another tab may have signed in since
  } catch {
    return mem;
  }
};

export function keepPagePart(v: string): void {
  mem = v;
  try {
    if (v) localStorage.setItem(KEY, v);
    else localStorage.removeItem(KEY);
  } catch {
    // memory only
  }
}

/** Whether this browser holds a session in two parts, so a plain link or picture address does not carry it. */
export const holdsPagePart = () => part() !== "";

/** `init` with the header every call of the page has: the second part, or that it is a page and has none. */
export function withPagePart(init?: RequestInit): RequestInit {
  const headers = new Headers(init?.headers);
  headers.set(PAGE_HEADER, part() || "new");
  return { ...init, headers };
}

/** The subprotocols of a WebSocket: `own`, which the gateway answers with, and the second part when there is one. */
export const pageProtocols = (own: string): string[] => (part() ? [own, PROTOCOL + part()] : [own]);
