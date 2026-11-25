// Watches: a gateway rpc that never ends by itself (WatchSnapshots, WatchSyncJobs, WatchRuns), kept open over
// the tab's stream (`stream` in api.ts: the /ws socket, or SSE), opened again after a drop with a growing wait,
// and given up only when the gateway does not serve it, so the caller can read it another way. One copy of the
// reconnect logic for every watch (it was WatchSnapshots' alone until chunk 41, 2026-11-25).
import type { DescMessage, JsonValue, MessageShape } from "@bufbuild/protobuf";
import { useEffect, useRef, useState } from "react";
import { parse, serverText, stream, unserved, type StreamSpec } from "./api.ts";

/** Opens one stream: `on` gets each message, `fail` is called once when it drops (with why, when known);
 *  returns its close. */
export type Connect<T> = (on: (m: T) => void, fail: (e?: unknown) => void) => () => void;

/** A watch rpc over the tab's stream. A watch never ends by itself, so an end is a drop too. A message that does
 *  not parse drops it as well: the next open starts with the whole state again (`reset`), where skipping it
 *  would leave a change unseen. */
export function connectWatch<D extends DescMessage>(spec: StreamSpec, schema: D): Connect<MessageShape<D>> {
  return (on, fail) => {
    const ctl = new AbortController();
    let bad: unknown = null;
    stream(
      spec,
      (m) => {
        if (bad) return;
        try {
          on(parse(schema, m as JsonValue));
        } catch (e) {
          bad = e;
          ctl.abort();
          fail(e);
        }
      },
      ctl.signal,
    ).then(
      () => !ctl.signal.aborted && fail(new Error("the stream ended")),
      (e: unknown) => !ctl.signal.aborted && fail(e),
    );
    return () => ctl.abort();
  };
}

/** The wait before reconnect number `attempt` (0 first): 1 s, 2 s, 4 s … up to 30 s. */
export const backoffMs = (attempt: number) => Math.min(30_000, 1000 * 2 ** Math.min(attempt, 15));

export type KeepOpen = {
  /** "live" once a message arrives, "retrying" (with why) while it waits to open again. */
  onState?: (s: "live" | "retrying", e?: unknown) => void;
  /** Called instead of retrying when the gateway does not serve the watch (`unserved`); the watch then stops. */
  onUnserved?: (e: unknown) => void;
  wait?: (ms: number, then: () => void) => () => void;
};

const timer = (ms: number, then: () => void) => {
  const t = setTimeout(then, ms);
  return () => clearTimeout(t);
};

/** Keeps a watch open: `on` gets each message. A drop opens it again after `backoffMs`, which starts over once a
 *  message arrives. Returns the stop function. */
export function keepOpen<T>(connect: Connect<T>, on: (m: T) => void, opts: KeepOpen = {}): () => void {
  const wait = opts.wait ?? timer;
  let attempt = 0;
  let stopped = false;
  let close: () => void = () => {};
  const open = () => {
    if (stopped) return;
    close = connect(
      (m) => {
        if (stopped) return;
        attempt = 0;
        opts.onState?.("live");
        on(m);
      },
      (e) => {
        if (stopped) return;
        if (opts.onUnserved && unserved(e)) {
          stopped = true;
          opts.onUnserved(e);
          return;
        }
        opts.onState?.("retrying", e);
        close = wait(backoffMs(attempt++), open);
      },
    );
  };
  open();
  return () => {
    stopped = true;
    close();
  };
}

/** A watch for a page: `fold` makes the state from the last one and each message. While the gateway does not
 *  serve the watch, `load` reads the whole state every `everyMs` instead. `error` says why the last open
 *  dropped while it waits to open again; the last state stays shown. Opens again when `key` changes. */
export function useWatch<T, S>(
  connect: () => Connect<T>,
  fold: (s: S | null, m: T) => S,
  load: (signal: AbortSignal) => Promise<S>,
  key: string,
  everyMs: number,
) {
  const [state, setState] = useState<{ key: string; data: S | null; error: string | null; live: boolean }>({ key, data: null, error: null, live: false });
  const [nudge, setNudge] = useState(0);
  const fns = useRef({ connect, fold, load });
  fns.current = { connect, fold, load };
  useEffect(() => {
    let data: S | null = null;
    let poll: ReturnType<typeof setInterval> | undefined;
    let ctl: AbortController | null = null;
    const put = (next: Partial<typeof state>) => setState((s) => ({ ...(s.key === key ? s : { key, data: null, error: null, live: false }), ...next }));
    const read = () => {
      ctl?.abort();
      const c = (ctl = new AbortController());
      fns.current.load(c.signal).then(
        (d) => !c.signal.aborted && put({ data: (data = d), error: null }),
        (e: unknown) => !c.signal.aborted && put({ error: serverText(e) }),
      );
    };
    const stop = keepOpen(
      fns.current.connect(),
      (m) => put({ data: (data = fns.current.fold(data, m)), error: null, live: true }),
      {
        onState: (s, e) => s === "retrying" && put({ error: serverText(e), live: false }),
        onUnserved: () => {
          read();
          poll = setInterval(read, everyMs);
        },
      },
    );
    return () => {
      stop();
      clearInterval(poll);
      ctl?.abort();
    };
  }, [key, everyMs, nudge]);
  const now = state.key === key ? state : { data: null, error: null, live: false };
  return { data: now.data, error: now.error, live: now.live, reload: () => setNudge((n) => n + 1) };
}
