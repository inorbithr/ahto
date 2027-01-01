// A hook runtime small enough to read, for tests that must run a hook's effects (a re-run when an outage ends)
// without a browser or a DOM library. A test loads source through Vite's SSR loader with `react` aliased to this
// file (the real react is loaded here by require), then `mount`s a component function: its hooks keep
// state between renders, effects run after each render when their dependencies changed, and a state change
// renders again on the next microtask. Only the hooks the app's data and gate code use are here. Written for
// ahto on 2026-12-08.
import { createRequire } from "node:module";

const Real = createRequire(import.meta.url)("react") as typeof import("react");

type Effect = { fn: () => void | (() => void); deps?: unknown[]; cleanup?: void | (() => void); ran: boolean };
type Slot = { v?: unknown; deps?: unknown[]; effect?: Effect; snap?: unknown };

let current: Instance | null = null;

class Instance {
  slots: Slot[] = [];
  at = 0;
  out: unknown;
  queued = false;
  dead = false;
  fn: (props: never) => unknown;
  props: unknown;
  constructor(fn: (props: never) => unknown, props: unknown) {
    this.fn = fn;
    this.props = props;
  }
  render() {
    current = this;
    this.at = 0;
    try {
      this.out = this.fn(this.props as never);
    } finally {
      current = null;
    }
    for (const s of this.slots) {
      const e = s.effect;
      if (!e || e.ran) continue;
      e.ran = true;
      if (typeof e.cleanup === "function") e.cleanup();
      e.cleanup = e.fn();
    }
  }
  schedule() {
    if (this.queued || this.dead) return;
    this.queued = true;
    queueMicrotask(() => {
      this.queued = false;
      if (!this.dead) this.render();
    });
  }
}

const slot = () => {
  const i = current!;
  return (i.slots[i.at] ??= {}), i.slots[i.at++];
};
const same = (a?: unknown[], b?: unknown[]) => !!a && !!b && a.length === b.length && a.every((x, k) => Object.is(x, b[k]));

export function useState<T>(init: T | (() => T)): [T, (v: T | ((p: T) => T)) => void] {
  const inst = current!;
  const s = slot();
  if (!("v" in s)) s.v = typeof init === "function" ? (init as () => T)() : init;
  return [
    s.v as T,
    (v) => {
      const next = typeof v === "function" ? (v as (p: T) => T)(s.v as T) : v;
      if (Object.is(next, s.v)) return;
      s.v = next;
      inst.schedule();
    },
  ];
}
export function useRef<T>(init?: T): { current: T } {
  const s = slot();
  return (s.v ??= { current: init }) as { current: T };
}
export function useEffect(fn: () => void | (() => void), deps?: unknown[]) {
  const s = slot();
  if (!s.effect) s.effect = { fn, deps, ran: false };
  else if (!same(s.effect.deps, deps)) Object.assign(s.effect, { fn, deps, ran: false });
}
export const useLayoutEffect = useEffect;
export const useId = () => useRef("mini").current;
export function useMemo<T>(fn: () => T, deps: unknown[]): T {
  const s = slot();
  if (!same(s.deps, deps)) (s.v = fn()), (s.deps = deps);
  return s.v as T;
}
export const useCallback = <T>(fn: T, deps: unknown[]): T => useMemo(() => fn, deps);
export function useSyncExternalStore<T>(subscribe: (l: () => void) => () => void, get: () => T): T {
  const inst = current!;
  const value = get();
  useEffect(() => subscribe(() => !Object.is(get(), value) && inst.schedule()), [subscribe, value]);
  return value;
}

// What the rest of the app's modules import from react at load time; only the hooks above are replaced.
export const { Component, PureComponent, Children, Fragment, StrictMode, Suspense, cloneElement, createElement, createRef, forwardRef, isValidElement, lazy, memo, startTransition, use, useDeferredValue, useImperativeHandle, useInsertionEffect, useReducer, useTransition, version } = Real;
export const createContext = Real.createContext;
export const useContext = <T>(c: Parameters<typeof Real.useContext<T>>[0]) => (c as unknown as { _currentValue: T })._currentValue;

export default { ...Real, useId, useState, useRef, useEffect, useLayoutEffect, useMemo, useCallback, useSyncExternalStore };

/** Runs `fn(props)` as a component; `out` is what it returns now. `settle` lets queued renders and promises run. */
export function mount<P, R>(fn: (props: P) => R, props: P) {
  const inst = new Instance(fn as (props: never) => unknown, props);
  inst.render();
  return {
    get out() {
      return inst.out as R;
    },
    rerender(p: P) {
      inst.props = p;
      inst.render();
    },
    unmount() {
      inst.dead = true;
      for (const s of inst.slots) if (typeof s.effect?.cleanup === "function") s.effect.cleanup();
    },
  };
}
