// Apply the latest of a burst of values once per animation frame. Written for ahto on 2026-12-13 (PR 11).
import { useEffect, useMemo, useRef } from "react";

export type Frame<T> = {
  /** Keep v as the value to apply on the next frame; an earlier one that has not been applied is dropped. */
  push: (v: T) => void;
  /** Apply the waiting value now, if there is one. */
  flush: () => void;
  /** Drop the waiting value. */
  cancel: () => void;
};

type Clock = { request: (f: () => void) => number; cancel: (id: number) => void };

// An animation frame where there is one, a 16 ms timer where there is not (a test, a worker).
const raf: Clock = {
  request: (f) => (typeof requestAnimationFrame === "function" ? requestAnimationFrame(f) : (setTimeout(f, 16) as unknown as number)),
  cancel: (id) => (typeof cancelAnimationFrame === "function" ? cancelAnimationFrame(id) : clearTimeout(id)),
};

/** One frame's worth of coalescing; the clock is a parameter so a test can run it by hand. */
export function perFrame<T>(apply: (v: T) => void, clock: Clock = raf): Frame<T> {
  let id = 0;
  let has = false;
  let last: T;
  const run = () => {
    id = 0;
    if (!has) return;
    has = false;
    const v = last;
    last = undefined as T; // a frame that keeps its last value keeps whatever it points at (a detached element) until the next push
    apply(v);
  };
  return {
    push(v) {
      last = v;
      has = true;
      if (!id) id = clock.request(run);
    },
    flush() {
      if (id) clock.cancel(id);
      run();
    },
    cancel() {
      if (id) clock.cancel(id);
      id = 0;
      has = false;
      last = undefined as T;
    },
  };
}

/** A Frame whose apply may change every render (it reads the latest props and state); stable across renders, dropped on unmount. */
export function useFrame<T>(apply: (v: T) => void, clock?: Clock): Frame<T> {
  const cur = useRef(apply);
  cur.current = apply;
  const f = useMemo(() => perFrame<T>((v) => cur.current(v), clock), [clock]);
  useEffect(() => f.cancel, [f]);
  return f;
}
