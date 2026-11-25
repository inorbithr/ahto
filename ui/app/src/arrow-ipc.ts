// Reads an Arrow IPC stream (https://arrow.apache.org/docs/format/Columnar.html#ipc-streaming-format) as its
// bytes arrive: each `push` returns the record batches its bytes completed, so a page can use the first batch
// while the next is on the wire. It reads the types the gateway's Arrow answers use — integers of every width,
// UTF-8 strings, and dictionaries of them, including dictionary deltas — and refuses any other type, a
// compressed body or big-endian data with an error rather than guess. Written for the time-lapse in the Arrow
// form (StreamTimeLapse with "format":"arrow" on /ws, ahto d82f3b9), where solgo's month answer is 168 KB
// against 486 KB of JSON (atlas/prd/0002, chunk 47).

/** A value of a column: integers as numbers (exact up to 2^53), strings, null for a null. */
export type ArrowValue = number | string | null;
type IntType = { kind: "int"; bits: number; signed: boolean };
type ValueType = IntType | { kind: "utf8"; large: boolean };
/** One column of the schema; `dictionary` when its values are indexes into a dictionary. */
export type ArrowField = { name: string; nullable: boolean; type: ValueType; dictionary?: { id: number; index: IntType } };
/** One record batch: its row count and each column's values, by field name. */
export type ArrowBatch = { length: number; columns: Record<string, ArrowValue[]> };

const CONTINUATION = 0xffffffff;
// MessageHeader and Type union tags from Arrow's Message.fbs and Schema.fbs.
const Header = { Schema: 1, DictionaryBatch: 2, RecordBatch: 3 } as const;
const TypeId = { Int: 2, Utf8: 5, LargeUtf8: 20 } as const;

const utf8 = new TextDecoder();

/** The little of FlatBuffers that Arrow's message headers need: tables, their fields, vectors and strings. */
class Flat {
  private v: DataView;
  constructor(bytes: Uint8Array) {
    this.v = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
  }
  root() {
    return this.v.getUint32(0, true);
  }
  /** Where field `i` of the table at `t` is, or 0 when the table leaves it out. */
  field(t: number, i: number) {
    const vt = t - this.v.getInt32(t, true);
    const at = 4 + 2 * i;
    if (at >= this.v.getUint16(vt, true)) return 0;
    const off = this.v.getUint16(vt + at, true);
    return off ? t + off : 0;
  }
  /** The table, vector or string a field points to. */
  ref(at: number) {
    return at + this.v.getUint32(at, true);
  }
  u8(t: number, i: number, or = 0) {
    const at = this.field(t, i);
    return at ? this.v.getUint8(at) : or;
  }
  i16(t: number, i: number, or = 0) {
    const at = this.field(t, i);
    return at ? this.v.getInt16(at, true) : or;
  }
  i32(t: number, i: number, or = 0) {
    const at = this.field(t, i);
    return at ? this.v.getInt32(at, true) : or;
  }
  i64(t: number, i: number) {
    const at = this.field(t, i);
    return at ? this.i64At(at) : 0;
  }
  i64At(at: number) {
    return this.v.getUint32(at, true) + this.v.getInt32(at + 4, true) * 2 ** 32;
  }
  table(t: number, i: number) {
    const at = this.field(t, i);
    return at ? this.ref(at) : 0;
  }
  /** A vector field: where its first element is and how many there are. */
  vector(t: number, i: number): [start: number, length: number] {
    const at = this.field(t, i);
    if (!at) return [0, 0];
    const p = this.ref(at);
    return [p + 4, this.v.getUint32(p, true)];
  }
  string(t: number, i: number) {
    const [start, n] = this.vector(t, i);
    return n ? utf8.decode(new Uint8Array(this.v.buffer, this.v.byteOffset + start, n)) : "";
  }
}

function intType(f: Flat, t: number): IntType {
  // Int { bitWidth: int; is_signed: bool }; an absent dictionary index type is a signed 32-bit integer.
  if (!t) return { kind: "int", bits: 32, signed: true };
  const bits = f.i32(t, 0);
  if (![8, 16, 32, 64].includes(bits)) throw new Error(`an Arrow integer of ${bits} bits`);
  return { kind: "int", bits, signed: f.u8(t, 1) !== 0 };
}

function fieldOf(f: Flat, t: number): ArrowField {
  // Field { name; nullable; type_type; type; dictionary; children; custom_metadata }
  const name = f.string(t, 0);
  const typeId = f.u8(t, 2);
  let type: ValueType;
  if (typeId === TypeId.Int) type = intType(f, f.table(t, 3));
  else if (typeId === TypeId.Utf8 || typeId === TypeId.LargeUtf8) type = { kind: "utf8", large: typeId === TypeId.LargeUtf8 };
  else throw new Error(`the Arrow column ${name} has type ${typeId}, which this reader does not read`);
  if (f.vector(t, 5)[1]) throw new Error(`the Arrow column ${name} has children, which this reader does not read`);
  const d = f.table(t, 4);
  // DictionaryEncoding { id: long; indexType: Int; isOrdered; dictionaryKind }
  return { name, nullable: f.u8(t, 1) !== 0, type, dictionary: d ? { id: f.i64(d, 0), index: intType(f, f.table(d, 1)) } : undefined };
}

/** The nodes and buffers of one RecordBatch header, read in order as the columns take them. */
class Body {
  private node = 0;
  private buffer = 0;
  private data: DataView;
  private f: Flat;
  private t: number;
  private body: Uint8Array;
  constructor(f: Flat, t: number, body: Uint8Array) {
    this.f = f;
    this.t = t;
    this.body = body;
    // RecordBatch { length; nodes: [FieldNode]; buffers: [Buffer]; compression; variadicBufferCounts }
    if (f.field(t, 3)) throw new Error("a compressed Arrow body, which this reader does not read");
    this.data = new DataView(body.buffer, body.byteOffset, body.byteLength);
  }
  get length() {
    return this.f.i64(this.t, 0);
  }
  /** The next FieldNode: its length and null count. */
  nextNode() {
    const [start, n] = this.f.vector(this.t, 1);
    if (this.node >= n) throw new Error("an Arrow batch with fewer nodes than columns");
    const at = start + 16 * this.node++;
    return { length: this.f.i64At(at), nulls: this.f.i64At(at + 8) };
  }
  /** The next buffer, as an offset into the body and a length. */
  nextBuffer() {
    const [start, n] = this.f.vector(this.t, 2);
    if (this.buffer >= n) throw new Error("an Arrow batch with fewer buffers than its columns need");
    const at = start + 16 * this.buffer++;
    const offset = this.f.i64At(at);
    const length = this.f.i64At(at + 8);
    if (offset + length > this.body.byteLength) throw new Error("an Arrow buffer past the end of its body");
    return { offset, length };
  }
  /** The column of `type` that comes next: its validity bitmap, then its values. */
  column(type: ValueType): ArrowValue[] {
    const { length, nulls } = this.nextNode();
    const validity = this.nextBuffer();
    const d = this.data;
    const valid = (i: number) => nulls === 0 || validity.length === 0 || ((d.getUint8(validity.offset + (i >> 3)) >> (i & 7)) & 1) === 1;
    const out: ArrowValue[] = new Array(length);
    if (type.kind === "int") {
      const { offset, length: bytes } = this.nextBuffer();
      const size = type.bits / 8;
      if (bytes < length * size) throw new Error("an Arrow integer buffer shorter than its column");
      for (let i = 0; i < length; i++) {
        if (!valid(i)) {
          out[i] = null;
          continue;
        }
        const at = offset + i * size;
        if (type.bits === 8) out[i] = type.signed ? d.getInt8(at) : d.getUint8(at);
        else if (type.bits === 16) out[i] = type.signed ? d.getInt16(at, true) : d.getUint16(at, true);
        else if (type.bits === 32) out[i] = type.signed ? d.getInt32(at, true) : d.getUint32(at, true);
        else out[i] = d.getUint32(at, true) + (type.signed ? d.getInt32(at + 4, true) : d.getUint32(at + 4, true)) * 2 ** 32;
      }
      return out;
    }
    const offsets = this.nextBuffer();
    const values = this.nextBuffer();
    const step = type.large ? 8 : 4;
    if (length > 0 && offsets.length < (length + 1) * step) throw new Error("an Arrow offsets buffer shorter than its column");
    const off = (i: number) => (type.large ? d.getUint32(offsets.offset + i * 8, true) + d.getUint32(offsets.offset + i * 8 + 4, true) * 2 ** 32 : d.getInt32(offsets.offset + i * 4, true));
    for (let i = 0; i < length; i++) {
      if (!valid(i)) {
        out[i] = null;
        continue;
      }
      const a = off(i);
      const b = off(i + 1);
      if (a < 0 || b < a || b > values.length) throw new Error("an Arrow string past the end of its buffer");
      out[i] = utf8.decode(this.body.subarray(values.offset + a, values.offset + b));
    }
    return out;
  }
}

/** Reads one Arrow IPC stream. `push` the bytes as they arrive, in order; a message may span pushes. */
export class ArrowStreamReader {
  /** The schema, once its message has arrived. */
  fields: ArrowField[] | null = null;
  /** True once the end-of-stream marker has arrived. */
  ended = false;
  private rest = new Uint8Array(0);
  private dictionaries = new Map<number, ArrowValue[]>();

  /** Takes the next bytes; returns the record batches they completed. */
  push(chunk: Uint8Array): ArrowBatch[] {
    if (this.ended) {
      if (chunk.byteLength) throw new Error("bytes after the end of an Arrow stream");
      return [];
    }
    let buf = chunk;
    if (this.rest.byteLength) {
      buf = new Uint8Array(this.rest.byteLength + chunk.byteLength);
      buf.set(this.rest);
      buf.set(chunk, this.rest.byteLength);
    }
    const v = new DataView(buf.buffer, buf.byteOffset, buf.byteLength);
    const out: ArrowBatch[] = [];
    let pos = 0;
    while (buf.byteLength - pos >= 4) {
      // [0xFFFFFFFF][int32 metadata length][metadata][body]; streams before Arrow 0.15 leave out the marker.
      let p = pos;
      let len = v.getUint32(p, true);
      if (len === CONTINUATION) {
        if (buf.byteLength - p < 8) break;
        len = v.getInt32(p + 4, true);
        p += 8;
      } else p += 4;
      if (len === 0) {
        this.ended = true;
        pos = p;
        if (pos < buf.byteLength) throw new Error("bytes after the end of an Arrow stream");
        break;
      }
      if (len < 0) throw new Error("an Arrow message of negative length");
      if (buf.byteLength - p < len) break;
      const meta = new Flat(buf.subarray(p, p + len));
      const m = meta.root();
      // Message { version; header_type; header; bodyLength; custom_metadata }
      const bodyLength = meta.i64(m, 3);
      if (buf.byteLength - p - len < bodyLength) break;
      const body = buf.subarray(p + len, p + len + bodyLength);
      this.message(meta, meta.u8(m, 1), meta.table(m, 2), body, out);
      pos = p + len + bodyLength;
    }
    // Keep a copy of the unread part only: the chunk's buffer may be reused by the caller.
    this.rest = pos < buf.byteLength ? buf.slice(pos) : new Uint8Array(0);
    return out;
  }

  private message(f: Flat, kind: number, h: number, body: Uint8Array, out: ArrowBatch[]) {
    if (kind === Header.Schema) {
      // Schema { endianness; fields; custom_metadata; features }
      if (f.i16(h, 0) !== 0) throw new Error("a big-endian Arrow stream, which this reader does not read");
      const [start, n] = f.vector(h, 1);
      const fields: ArrowField[] = [];
      for (let i = 0; i < n; i++) fields.push(fieldOf(f, f.ref(start + 4 * i)));
      this.fields = fields;
      return;
    }
    const fields = this.fields;
    if (!fields) throw new Error("an Arrow batch before its schema");
    if (kind === Header.DictionaryBatch) {
      // DictionaryBatch { id: long; data: RecordBatch; isDelta: bool }
      const id = f.i64(h, 0);
      const field = fields.find((x) => x.dictionary?.id === id);
      if (!field) throw new Error(`an Arrow dictionary ${id} that no column uses`);
      const values = new Body(f, f.table(h, 1), body).column(field.type);
      const had = this.dictionaries.get(id);
      this.dictionaries.set(id, f.u8(h, 2) !== 0 && had ? had.concat(values) : values);
      return;
    }
    if (kind !== Header.RecordBatch) throw new Error(`an Arrow message of kind ${kind}, which this reader does not read`);
    const b = new Body(f, h, body);
    const columns: Record<string, ArrowValue[]> = {};
    for (const field of fields) {
      if (!field.dictionary) {
        columns[field.name] = b.column(field.type);
        continue;
      }
      const dict = this.dictionaries.get(field.dictionary.id) ?? [];
      columns[field.name] = b.column(field.dictionary.index).map((i) => {
        if (i === null) return null;
        if (typeof i !== "number" || i < 0 || i >= dict.length) throw new Error(`an Arrow index ${i} past the end of dictionary ${field.dictionary!.id}`);
        return dict[i];
      });
    }
    out.push({ length: b.length, columns });
  }
}
