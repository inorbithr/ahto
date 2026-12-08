// A read that never answers must end in an error, not in "Reading…" for good: `within` rejects when the promise
// has not settled in `ms`. The late answer, if one comes, is dropped. Used by the Security reads (`cached`).

/** How long a Security read may take before the page says it did not answer (a cold read of a big repository
 *  scans for a while; a gateway that is restarting never answers). */
export const READ_TIMEOUT_MS = 60_000;

/** The error of a read that did not answer in time; `ReadFailed` shows its text under Details. */
export class ReadTimeout extends Error {
  constructor(ms: number) {
    super(`The gateway did not answer within ${Math.round(ms / 1000)} s.`);
    this.name = "ReadTimeout";
  }
}

/** `p`, or a rejection with ReadTimeout when it has not settled within `ms`. */
export function within<T>(p: Promise<T>, ms: number = READ_TIMEOUT_MS): Promise<T> {
  return new Promise<T>((ok, fail) => {
    const t = setTimeout(() => fail(new ReadTimeout(ms)), ms);
    p.then(ok, fail).finally(() => clearTimeout(t));
  });
}
