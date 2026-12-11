// A transport for an ahto gateway that sends an Idempotency-Key on every write (atlas/rfc/0049,
// A6), the TypeScript twin of sdk/go/client. It wraps any Connect transport (gRPC, gRPC-web or
// Connect), so it runs where that transport does.
//
// This file is written by hand; unlike sdk/ts/src it is not generated. Which calls are keyed is
// ./keyed.gen.ts, which `mise run proto` writes from the gateway's own rule (src/protocol/keyrule),
// so there is no list here. The rest follows src/protocol/clientidem:
//
//   - a keyed write gets one random key (128 bits), made once and sent again on each retry;
//   - it is tried up to 3 times in all, about 250 ms then 500 ms apart, each pause cut by a
//     random share of up to half;
//   - the gateway's own "ask again" (Unavailable with a RetryInfo detail) is always tried again;
//     any other Unavailable (a reset, a proxy's 502, 503 or 504) only when the gateway says it
//     keeps its request record on disk (GetInfo.keeps_request_record, asked once, at the first
//     keyed write, and kept for this transport);
//   - a write that ends Unavailable without a word from the gateway fails with code Unavailable,
//     "the change may or may not have been applied", and the key (outcomeKey);
//   - a read carries no key and is never tried again; a stream carries none either.
//
//   const transport = idempotent(createGrpcTransport({ baseUrl, httpVersion: "2" }));
//   const tasks = createClient(TaskService, transport);
//   const call = newCall("order-4711");                       // optional: your own key
//   await tasks.addTask(req, { contextValues: call.values }); // call.replayed() afterwards

import { Code, ConnectError, createContextKey, createContextValues } from "@connectrpc/connect";
import type { ContextValues, Transport } from "@connectrpc/connect";
import { BaseService } from "../src/ahto/base/v1/base_pb.ts";
import {
  headerIdempotencyKey,
  headerIdempotencyReplayed,
  headerWriteToken,
  keyedMethods,
  maxIdempotencyKey,
} from "./keyed.gen.ts";

/** The words of a write that ended Unavailable with no answer; the code stays Unavailable. */
export const outcomeUnknownText =
  "the gateway did not answer; the change may or may not have been applied";

const retryInfoType = "google.rpc.RetryInfo";
const attempts = 3;
const baseDelayMs = 250;
const infoWaitMs = 5000;

/** Options of idempotent(). */
export interface Options {
  /** The gateway's write token, sent as the ahto-write header on every call. */
  writeToken?: string;
  /** Replaces the wait between tries (tests). */
  sleep?: (ms: number) => Promise<void>;
  /** Replaces the random share of a pause, 0 to 1 (tests). */
  random?: () => number;
}

/** One operation of the caller's: the key it chose, and whether the gateway answered again. */
export class Call {
  #key: string;
  #n = 0;
  #replayed = false;
  /** Pass as `contextValues` in the call options of the writes that make up the operation. */
  readonly values: ContextValues;

  constructor(key: string) {
    this.#key = key;
    this.values = createContextValues().set(callKey, this);
  }

  /** The key of this operation's next keyed write: the key given, then a derived one for each later write. */
  async nextKey(): Promise<string> {
    if (this.#key === "") return newKey();
    const i = ++this.#n;
    if (i === 1) return this.#key;
    // The hex SHA-256 of key + "/" + n, the same as the Go client: stable across a run, valid for
    // any key length, and never shared by two writes (the gateway refuses one key for two requests).
    const sum = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(`${this.#key}/${i}`));
    return hex(new Uint8Array(sum));
  }

  /** Whether the gateway answered a write of this call again (the first answer, not a second run). */
  replayed(): boolean {
    return this.#replayed;
  }

  /** @internal */
  markReplayed(): void {
    this.#replayed = true;
  }
}

const callKey = createContextKey<Call | undefined>(undefined);

/** A Call that sends key on its first keyed write; "" makes a new random key for each write. A key the gateway would refuse is refused here. */
export function newCall(key = ""): Call {
  if (key !== "" && !validKey(key)) {
    throw new Error(`the idempotency key must be 1 to ${maxIdempotencyKey} printable ASCII characters`);
  }
  return new Call(key);
}

/** Whether k is a key a gateway takes: 1 to 255 printable ASCII characters. */
export function validKey(k: string): boolean {
  return k.length >= 1 && k.length <= maxIdempotencyKey && /^[\x20-\x7e]+$/.test(k);
}

/** A new key for one call: 128 random bits, never derived from the request. */
export function newKey(): string {
  return hex(crypto.getRandomValues(new Uint8Array(16)));
}

/** The reason the Go client puts in the ErrorInfo of the same error (clientidem.Reason). */
export const outcomeReason = "OPERATION_OUTCOME_UNKNOWN";
const reasonHeader = "ahto-error-reason";

/**
 * The error of a write that may or may not have been applied: code Unavailable, the key in its
 * message and in its metadata. (Not a subclass: ConnectError.from and instanceof only know the
 * class itself.)
 */
function outcomeUnknown(key: string): ConnectError {
  const meta = new Headers({ [reasonHeader]: outcomeReason, [headerIdempotencyKey]: key });
  return new ConnectError(`${outcomeUnknownText} (Idempotency-Key ${key})`, Code.Unavailable, meta);
}

/** Says whether err is the error of a write that may or may not have been applied, and its key. */
export function outcomeKey(err: unknown): string | undefined {
  if (!(err instanceof ConnectError) || err.metadata.get(reasonHeader) !== outcomeReason) return undefined;
  return err.metadata.get(headerIdempotencyKey) ?? undefined;
}

/** The gateway's own "ask again": Unavailable with a RetryInfo detail, the one that says the call was not taken. */
function gatewayRefused(err: ConnectError): boolean {
  return err.details.some((d) => ("type" in d ? d.type : d.desc.typeName) === retryInfoType);
}

/**
 * Wraps inner so every keyed write carries an Idempotency-Key and is tried again after a failure
 * that left it unknown (see the top of this file for the rules).
 */
export function idempotent(inner: Transport, opts: Options = {}): Transport {
  const sleep = opts.sleep ?? ((ms: number) => new Promise<void>((r) => setTimeout(r, ms)));
  const random = opts.random ?? Math.random;
  let keeps: boolean | undefined; // undefined: not known yet

  // Whether the gateway keeps the request record on disk, asked once. A gateway that will not
  // say, or has no such call, is taken as keeping nothing; a transport error leaves it unknown,
  // so it is asked again at the next write.
  async function keepsRecord(headers: Headers, signal: AbortSignal | undefined): Promise<boolean> {
    if (keeps !== undefined) return keeps;
    try {
      const res = await inner.unary(BaseService.method.getInfo, signal, infoWaitMs, headers, {});
      return (keeps = res.message.keepsRequestRecord === true);
    } catch (e) {
      const c = ConnectError.from(e).code;
      if (c === Code.Unimplemented || c === Code.PermissionDenied || c === Code.Unauthenticated) keeps = false;
      return false;
    }
  }

  return {
    async unary(method, signal, timeoutMs, header, input, contextValues) {
      const headers = new Headers(header);
      if (opts.writeToken) headers.set(headerWriteToken, opts.writeToken);
      const path = `/${method.parent.typeName}/${method.name}`;
      if (!keyedMethods.has(path)) return inner.unary(method, signal, timeoutMs, headers, input, contextValues);

      const call = contextValues?.get(callKey);
      const key = call ? await call.nextKey() : newKey();
      headers.set(headerIdempotencyKey, key);
      const keep = await keepsRecord(headers, signal);
      let last: ConnectError | undefined;
      for (let i = 0; i < attempts; i++) {
        if (i > 0) {
          if (signal?.aborted) throw ConnectError.from(signal.reason);
          await sleep(pause(i, random()));
        }
        try {
          const res = await inner.unary(method, signal, timeoutMs, headers, input, contextValues);
          if (res.header.get(headerIdempotencyReplayed) === "true") call?.markReplayed();
          return res;
        } catch (e) {
          const err = ConnectError.from(e);
          last = err;
          const retry = err.code === Code.Unavailable && (keep || gatewayRefused(err));
          if (!retry || signal?.aborted) break;
        }
      }
      if (last?.code === Code.Unavailable && !gatewayRefused(last)) throw outcomeUnknown(key);
      throw last;
    },
    stream(method, signal, timeoutMs, header, input, contextValues) {
      // The gateway keeps no answer of a stream, so a stream carries no key and is not tried again.
      const headers = new Headers(header);
      if (opts.writeToken) headers.set(headerWriteToken, opts.writeToken);
      return inner.stream(method, signal, timeoutMs, headers, input, contextValues);
    },
  };
}

/** The wait before try number `try` (the second is 1): 250 ms doubled each time, capped at 5 s, cut by up to half. */
function pause(attempt: number, r: number): number {
  const d = Math.min(baseDelayMs * 2 ** (attempt - 1), 5000);
  return Math.floor(d / 2 + r * (d / 2));
}

function hex(b: Uint8Array): string {
  return Array.from(b, (x) => x.toString(16).padStart(2, "0")).join("");
}
