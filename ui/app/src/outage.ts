// The gateway that does not answer (issue #1174: the public demo restarts, and for the seconds it takes every read
// got a 502 or 503 and each panel drew its own error and stayed that way). One place decides what is worth a
// second try, how long to wait, and whether the app is in an outage; `send` in api.ts uses it for every call,
// and the shell shows the one state (ServerBanner, notifications.tsx). No other retry exists in the app.
import { useSyncExternalStore } from "react";

/** The statuses that mean "the gateway is not there right now": a proxy with nothing behind it, a server that
 *  is starting or stopping, a gateway that timed out. A 500 or a 4xx is an answer, so it is not retried. */
export const RETRY_STATUS: readonly number[] = [502, 503, 504];

/** The waits before the 1st, 2nd … retry; the last one repeats (the cap). */
export const BACKOFF_MS: readonly number[] = [500, 1000, 2000, 4000];

/** How many times a read is tried again before its panel shows the failure: 0.5 + 1 + 2 + 4 + 4 × 5 is
 *  about 28 s, longer than a restart takes. */
export const MAX_RETRIES = 9;

/** Jitter: each wait is its base times 0.75 to 1.25, so the panels of a page do not ask in step. */
const JITTER = 0.25;

/** Only a read may be tried again; a write is never repeated (it may already have happened). */
export const isRead = (method?: string) => !method || ["GET", "HEAD"].includes(method.toUpperCase());

/** Whether a call that ended in `status` (or, with none, a network error) is worth another try. */
export const retryable = (method: string | undefined, status?: number) => isRead(method) && (status === undefined || RETRY_STATUS.includes(status));

/** The wait in ms before retry number `attempt` (0 is the first retry), or null when the tries are spent.
 *  `rand` is Math.random, replaceable for a test. */
export function retryDelay(attempt: number, rand: () => number = Math.random): number | null {
  if (attempt >= MAX_RETRIES) return null;
  const base = BACKOFF_MS[Math.min(attempt, BACKOFF_MS.length - 1)];
  return Math.round(base * (1 - JITTER + 2 * JITTER * rand()));
}

// ── The app's one outage state ──────────────────────────────────────────────

let isDown = false;
let epoch = 0;
const listeners = new Set<() => void>();
const emit = () => listeners.forEach((l) => l());

/** A read met a gateway that is not there. */
export function gatewayDown() {
  if (isDown) return;
  isDown = true;
  emit();
}

/** The gateway answered (with anything that is not a retry status). Ends an outage and counts it, so the reads
 *  that gave up in the meantime run again (`useLoad`, api.ts). */
export function gatewayUp() {
  if (!isDown) return;
  isDown = false;
  epoch++;
  emit();
}

const subscribe = (l: () => void) => (listeners.add(l), () => void listeners.delete(l));

/** Whether the gateway is in an outage now. */
export const useGatewayDown = () => useSyncExternalStore(subscribe, () => isDown, () => false);

/** How many outages have ended; a change means "read again what failed". */
export const useOutageEpoch = () => useSyncExternalStore(subscribe, () => epoch, () => 0);

/** The line the shell shows during an outage; empty when the gateway answers. */
export const outageNote = (down: boolean) => (down ? "The server is restarting. Retrying…" : "");

/** For a test: back to no outage. */
export function resetOutage() {
  isDown = false;
  epoch = 0;
  emit();
}

/** Waits `ms`, ending early with an AbortError when `signal` aborts. */
export function sleep(ms: number, signal?: AbortSignal): Promise<void> {
  return new Promise((resolve, reject) => {
    if (signal?.aborted) return reject(new DOMException("The operation was aborted.", "AbortError"));
    const stop = () => {
      clearTimeout(t);
      reject(new DOMException("The operation was aborted.", "AbortError"));
    };
    const t = setTimeout(() => {
      signal?.removeEventListener("abort", stop);
      resolve();
    }, ms);
    signal?.addEventListener("abort", stop, { once: true });
  });
}
