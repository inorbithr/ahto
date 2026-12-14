// A leaf (no imports): outage.ts and api.ts both use it, and api.ts imports outage.ts.
/** `p`, but rejected with an AbortError as soon as `signal` stops (the shared read goes on for the others). */
export function abortable<T>(p: Promise<T>, signal: AbortSignal): Promise<T> {
  if (signal.aborted) return Promise.reject(new DOMException("The operation was aborted.", "AbortError"));
  return new Promise<T>((ok, fail) => {
    const stop = () => fail(new DOMException("The operation was aborted.", "AbortError"));
    signal.addEventListener("abort", stop, { once: true });
    p.then(ok, fail).finally(() => signal.removeEventListener("abort", stop));
  });
}
