// The gateway that does not answer (issue #1174: the public demo restarts, and for the seconds it takes every read
// got a 502 or 503 and each panel drew its own error and stayed that way). One place decides what is worth a
// second try, how long to wait (once, for all the reads of a page), and whether the app is in an outage; `send` in api.ts uses it for every call,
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
// One outage, one schedule: the first read to meet a dead gateway starts it, every read that fails after that
// (or starts meanwhile) waits on the same pending tick, and the budget of MAX_RETRIES ticks (about 28 s) is spent
// once for all of them, not once per read. The first answer ends it and wakes every waiter at once.

let isDown = false;
let spent = false;
let step = 0;
let epoch = 0;
let tick: { done: Promise<void>; wake: () => void; timer: ReturnType<typeof setTimeout> } | null = null;
const listeners = new Set<() => void>();
const emit = () => listeners.forEach((l) => l());

/** A read met a gateway that is not there. */
export function gatewayDown() {
  if (isDown) return;
  isDown = true;
  emit();
}

/** The gateway answered (with anything that is not a retry status). Ends the outage, wakes every read waiting on
 *  it, and counts it, so the reads that gave up in the meantime run again (`useLoad`, api.ts). */
export function gatewayUp() {
  if (!isDown) return;
  isDown = false;
  spent = false;
  step = 0;
  epoch++;
  endTick();
  emit();
}

function endTick() {
  if (!tick) return;
  clearTimeout(tick.timer);
  tick.wake();
  tick = null;
}

/** `p`, or an AbortError when `signal` aborts first; the abort of one waiter leaves the others waiting. */
function abortable(p: Promise<void>, signal?: AbortSignal): Promise<void> {
  if (!signal) return p;
  return new Promise((resolve, reject) => {
    const abort = () => reject(new DOMException("The operation was aborted.", "AbortError"));
    if (signal.aborted) return abort();
    signal.addEventListener("abort", abort, { once: true });
    void p.then(() => {
      signal.removeEventListener("abort", abort);
      resolve();
    });
  });
}

/** A read that failed in an outage asks: wait here for the outage's next shared tick, then true (try again), or
 *  false when the outage's one budget is spent (give the caller its failure). Reads share the tick; the next
 *  tick is scheduled only when none is pending, so N reads cost one step, not N. `rand` is for a test. */
export async function holdForRetry(signal?: AbortSignal, rand: () => number = Math.random): Promise<boolean> {
  if (spent) return false;
  if (!tick) {
    const ms = retryDelay(step, rand);
    if (ms === null) {
      spent = true;
      emit();
      return false;
    }
    step++;
    let wake!: () => void;
    const done = new Promise<void>((r) => (wake = r));
    const timer = setTimeout(() => {
      tick = null;
      wake();
    }, ms);
    tick = { done, wake, timer };
  }
  await abortable(tick.done, signal);
  return true;
}

/** A read that is about to start while the outage has a tick pending waits for it instead of firing a call that
 *  is sure to fail. With no tick pending (or no outage, or a spent one) it goes at once. */
export const waitOutTick = (signal?: AbortSignal): Promise<void> => (tick && !spent ? abortable(tick.done, signal) : Promise.resolve());

const subscribe = (l: () => void) => (listeners.add(l), () => void listeners.delete(l));

/** Whether the app shows an outage now: the gateway is not answering and reads are still trying. When the budget
 *  is spent the panels show their failures and the line goes. */
export const useGatewayDown = () => useSyncExternalStore(subscribe, () => isDown && !spent, () => false);

/** How many outages have ended; a change means "read again what failed". */
export const useOutageEpoch = () => useSyncExternalStore(subscribe, () => epoch, () => 0);

/** The line the shell shows during an outage; empty when the gateway answers. */
export const outageNote = (down: boolean) => (down ? "The server is restarting. Retrying…" : "");

/** For a test: back to no outage. */
export function resetOutage() {
  isDown = false;
  spent = false;
  step = 0;
  epoch = 0;
  endTick();
  emit();
}

/** How long a read may wait for the gateway's answer (its headers) before it counts as no answer: a gateway that
 *  is up but never replies. It is retried like a network error, and when the tries are spent the caller sees
 *  `ReadTimedOut`. The body of a long answer (a stream) is not timed: the timer stops when the answer starts. */
export const REQUEST_TIMEOUT_MS = 30_000;

/** The failure of a read that got no answer within REQUEST_TIMEOUT_MS on every try. */
export class ReadTimedOut extends Error {
  constructor(ms: number = REQUEST_TIMEOUT_MS) {
    super(`The gateway did not answer within ${Math.round(ms / 1000)} s.`);
    this.name = "ReadTimedOut";
  }
}

/** A signal that aborts when `caller` does or after `ms` (a read; a write is not timed), with `stop()` to end the
 *  timer once the answer has started and `timedOut()` to tell the timer's abort from the caller's. */
export function timedSignal(caller: AbortSignal | null | undefined, ms: number = REQUEST_TIMEOUT_MS) {
  const ctl = new AbortController();
  let late = false;
  const onCaller = () => ctl.abort();
  if (caller?.aborted) ctl.abort();
  else caller?.addEventListener("abort", onCaller, { once: true });
  const timer = setTimeout(() => {
    late = !caller?.aborted;
    ctl.abort();
  }, ms);
  return {
    signal: ctl.signal,
    stop: () => {
      clearTimeout(timer);
      caller?.removeEventListener("abort", onCaller);
    },
    timedOut: () => late,
  };
}
