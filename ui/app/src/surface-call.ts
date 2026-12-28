// The API explorer's Send over each surface the gateway serves (docs/gateway.md): REST and its server-sent
// events, JSON-RPC, GraphQL and MCP as one POST, WebSocket over the tab's socket (api.ts), and MQTT over
// WebSocket with the small MQTT 3.1.1 client below. Every way reports the same Answer, so the page shows
// them alike. gRPC is not a browser's protocol: its tab sends over REST.
import { API, ApiError, overSocket, sseEvents } from "./api.ts";
import { pageProtocols, withPagePart } from "./page-part.ts";
import { buildUrl, gqlQuery, rpcParams, type Operation, type Sample, type Surface, type Values } from "./openapi.ts";

/** What came back. A stream's events are kept as they arrive, up to CAP. */
export type Answer = {
  status: number;
  ok: boolean;
  type: string;
  ms: number;
  bytes: number;
  text: string;
  events?: { event: string; data: string }[];
  done: boolean;
  /** The request failed before an answer: the network, or the person stopped it. */
  fault?: string;
  /** The surface it went over, as the tab names it ("WebSocket"); left out for REST. */
  via?: string;
  /** When it was sent (Date.now()), for the elapsed time while it runs. */
  started?: number;
};
export const CAP = 500;

type Update = (a: Omit<Answer, "ms">) => void;
export type Way = NonNullable<Sample["surface"]>;

const enc = new TextEncoder();
const dec = new TextDecoder();

/** This page's own address for a surface path, as a WebSocket URL when `ws`. */
function here(path: string, ws = false): string {
  const u = new URL(API + path, location.href);
  if (ws) u.protocol = u.protocol === "https:" ? "wss:" : "ws:";
  return u.toString();
}

/** A fetch whose answer is read whole, or event by event when it is server-sent events. */
async function fetched(url: string, init: RequestInit, update: Update, signal: AbortSignal) {
  const res = await fetch(url, { ...withPagePart(init), signal });
  const type = res.headers.get("content-type") ?? "";
  const head = { status: res.status, ok: res.ok, type };
  if (type.startsWith("text/event-stream") && res.body) {
    const reader = res.body.pipeThrough(new TextDecoderStream()).getReader();
    let buf = "";
    let bytes = 0;
    const events: NonNullable<Answer["events"]> = [];
    // The headers are in: the stream is open, though a watch may say nothing until something changes.
    update({ ...head, bytes, text: "", events: [], done: false });
    for (;;) {
      const { value, done } = await reader.read();
      if (done) break;
      bytes += enc.encode(value).length;
      const got = sseEvents(buf + value);
      buf = got.rest;
      events.push(...got.events);
      const full = events.length >= CAP || got.events.some((e) => e.event === "end");
      update({ ...head, bytes, text: "", events: events.slice(0, CAP), done: false });
      if (full) {
        if (events.length >= CAP) await reader.cancel();
        break;
      }
    }
    update({ ...head, bytes, text: "", events: events.slice(0, CAP), done: true });
  } else {
    const raw = await res.text();
    update({ ...head, bytes: enc.encode(raw).length, text: raw, done: true });
  }
}

const postJSON = (body: unknown, accept = "application/json"): RequestInit => ({
  method: "POST",
  headers: { "content-type": "application/json", accept },
  body: JSON.stringify(body),
});

/** Sends `op` over `way` to this page's gateway; `update` hears the answer as it grows. `surfaces` are the
 *  gateway's own paths (/v1/base/info); a surface it does not list goes over REST. */
export async function sendOver(way: Way, op: Operation, values: Values, body: unknown, surfaces: Surface[], update: Update, signal: AbortSignal): Promise<void> {
  const path = surfaces.find((s) => s.name === way)?.path;
  const params = () => rpcParams(op, values, op.method === "GET" ? undefined : body);
  if (path && way === "jsonrpc") return fetched(here(path), postJSON({ jsonrpc: "2.0", id: 1, method: op.short, params: params() }), update, signal);
  if (path && way === "graphql") return fetched(here(path), postJSON({ query: gqlQuery(op, values, body) }), update, signal);
  if (path && way === "mcp")
    return fetched(
      here(path),
      postJSON({ jsonrpc: "2.0", id: 1, method: "tools/call", params: { name: op.tool, arguments: params() } }, "application/json, text/event-stream"),
      update,
      signal,
    );
  if (path && way === "ws") return socket(op, params(), update, signal);
  if (path && way === "mqtt") return mqttCall(here(path, true), op.short, op.stream, params(), update, signal);
  return fetched(
    API + buildUrl(op, values),
    {
      method: op.method,
      headers: { accept: op.stream ? "text/event-stream" : "application/json", ...(op.method !== "GET" ? { "content-type": "application/json" } : {}) },
      body: op.method !== "GET" ? JSON.stringify(body ?? {}) : undefined,
    },
    update,
    signal,
  );
}

/** Over the tab's WebSocket: each data frame is an event, the end frame the last. */
async function socket(op: Operation, body: Record<string, unknown>, update: Update, signal: AbortSignal) {
  const events: NonNullable<Answer["events"]> = [];
  let bytes = 0;
  const head = { status: 101, ok: true, type: "websocket frames" };
  const push = (event: string, data: string) => {
    bytes += enc.encode(data).length;
    if (events.length < CAP) events.push({ event, data });
  };
  update({ ...head, bytes, text: "", events: [], done: false });
  try {
    await overSocket(
      { rpc: op.short, path: "", body },
      (m) => {
        push("data", JSON.stringify(m));
        update({ ...head, bytes, text: "", events: [...events], done: false });
      },
      signal,
    );
    push("end", "{}");
    update({ ...head, bytes, text: "", events: [...events], done: true });
  } catch (e) {
    if (!(e instanceof ApiError) || e.code === "unavailable") throw e;
    push("error", JSON.stringify({ code: e.code, message: e.message }));
    update({ ...head, ok: false, bytes, text: "", events: [...events], done: true });
  }
}

// ── MQTT 3.1.1 over WebSocket ────────────────────────────────────────────────
// Just what one call needs (MQTT 3.1.1, OASIS 2014): CONNECT, SUBSCRIBE at QoS 0, PUBLISH at QoS 0, PINGREQ and
// DISCONNECT out; CONNACK, SUBACK and PUBLISH in. With no response topic (3.1.1 has none), the gateway answers
// on rpc/<name>/reply, then rpc/<name>/end for a stream, or rpc/<name>/error (src/protocol/mqtt.go).

/** A remaining length as MQTT writes it: 7 bits a byte, the high bit set while more follow. */
export function mqttLength(n: number): number[] {
  const out: number[] = [];
  do {
    let b = n % 128;
    n = Math.floor(n / 128);
    if (n > 0) b |= 0x80;
    out.push(b);
  } while (n > 0);
  return out;
}

const str = (s: string) => {
  const b = enc.encode(s);
  return [b.length >> 8, b.length & 0xff, ...b];
};
const packet = (first: number, rest: number[]) => new Uint8Array([first, ...mqttLength(rest.length), ...rest]);

/** CONNECT with a clean session. */
export const mqttConnect = (clientId: string, keepAlive = 60) => packet(0x10, [...str("MQTT"), 4, 0x02, keepAlive >> 8, keepAlive & 0xff, ...str(clientId)]);
/** SUBSCRIBE to one filter at QoS 0. */
export const mqttSubscribe = (id: number, filter: string) => packet(0x82, [id >> 8, id & 0xff, ...str(filter), 0]);
/** PUBLISH at QoS 0. */
export const mqttPublish = (topic: string, payload: string) => packet(0x30, [...str(topic), ...enc.encode(payload)]);
export const MQTT_PING = new Uint8Array([0xc0, 0]);
export const MQTT_DISCONNECT = new Uint8Array([0xe0, 0]);

export type MqttPacket = { type: number; flags: number; body: Uint8Array };

/** Cuts whole packets out of the bytes as they come: a WebSocket message may hold part of one, or several. */
export class MqttReader {
  private buf = new Uint8Array(0);
  push(chunk: Uint8Array): MqttPacket[] {
    const all = new Uint8Array(this.buf.length + chunk.length);
    all.set(this.buf);
    all.set(chunk, this.buf.length);
    const out: MqttPacket[] = [];
    let at = 0;
    for (;;) {
      if (all.length - at < 2) break;
      let len = 0;
      let mul = 1;
      let i = at + 1;
      let whole = false;
      for (; i < all.length && i < at + 5; i++) {
        len += (all[i] & 0x7f) * mul;
        mul *= 128;
        if (!(all[i] & 0x80)) {
          whole = true;
          i++;
          break;
        }
      }
      if (!whole || all.length - i < len) break;
      out.push({ type: all[at] >> 4, flags: all[at] & 0x0f, body: all.slice(i, i + len) });
      at = i + len;
    }
    this.buf = all.slice(at);
    return out;
  }
}

/** A PUBLISH packet's topic and payload. */
export function mqttMessage(p: MqttPacket): { topic: string; payload: string } {
  const n = (p.body[0] << 8) | p.body[1];
  const qos = (p.flags >> 1) & 3;
  const start = 2 + n + (qos ? 2 : 0);
  return { topic: dec.decode(p.body.subarray(2, 2 + n)), payload: dec.decode(p.body.subarray(start)) };
}

/** One call over MQTT: subscribe to the rpc's answer topics, publish the request, and read until its reply
 *  (unary), its end (stream) or its error. Each message is an event named by its topic's last part. */
function mqttCall(url: string, name: string, stream: boolean, body: Record<string, unknown>, update: Update, signal: AbortSignal): Promise<void> {
  const topic = `rpc/${name}`;
  return new Promise<void>((resolve, reject) => {
    const ws = new WebSocket(url, pageProtocols("mqtt"));
    ws.binaryType = "arraybuffer";
    const reader = new MqttReader();
    const events: NonNullable<Answer["events"]> = [];
    let bytes = 0;
    let finished = false;
    const head = () => ({ status: 101, ok: !events.some((e) => e.event === "error"), type: "mqtt" });
    const ping = setInterval(() => ws.readyState === WebSocket.OPEN && ws.send(MQTT_PING), 30_000);
    const finish = (fault?: unknown) => {
      if (finished) return;
      finished = true;
      clearInterval(ping);
      signal.removeEventListener("abort", stop);
      try {
        if (ws.readyState === WebSocket.OPEN) ws.send(MQTT_DISCONNECT);
        ws.close();
      } catch {
        /* closing anyway */
      }
      if (fault) reject(fault);
      else {
        update({ ...head(), bytes, text: "", events: [...events], done: true });
        resolve();
      }
    };
    const stop = () => finish(new DOMException("The operation was aborted.", "AbortError"));
    signal.addEventListener("abort", stop, { once: true });
    ws.onopen = () => ws.send(mqttConnect(`ahto-docs-${Math.random().toString(36).slice(2, 10)}`));
    ws.onerror = () => finish(new Error("the MQTT socket would not open"));
    ws.onclose = () => finish(events.length ? undefined : new Error("the MQTT socket closed"));
    ws.onmessage = (e) => {
      for (const p of reader.push(new Uint8Array(e.data as ArrayBuffer))) {
        if (p.type === 2) {
          // CONNACK: its second byte is the return code.
          if (p.body[1] !== 0) return finish(new Error(`the MQTT broker refused the connection (code ${p.body[1]})`));
          ws.send(mqttSubscribe(1, `${topic}/+`));
        } else if (p.type === 9) {
          // SUBACK: subscribed, so the answer cannot go by before we listen.
          ws.send(mqttPublish(topic, JSON.stringify(body)));
          update({ ...head(), bytes, text: "", events: [], done: false });
        } else if (p.type === 3) {
          const m = mqttMessage(p);
          const kind = m.topic.slice(topic.length + 1);
          bytes += p.body.length;
          if (events.length < CAP) events.push({ event: kind || m.topic, data: m.payload });
          // A unary rpc answers once on reply; a stream answers on reply once per item, then on end
          // (src/protocol/mqtt.go). Either may answer on error instead.
          if (kind === "error" || kind === "end" || (kind === "reply" && !stream) || events.length >= CAP) return finish();
          update({ ...head(), bytes, text: "", events: [...events], done: false });
        }
      }
    };
  });
}
