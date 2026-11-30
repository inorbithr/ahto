package source

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/ipc"
	"github.com/apache/arrow-go/v18/arrow/memory"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/query"
)

// The Arrow form of StreamTimeLapse, for a WebSocket call frame with "format":"arrow"
// (ahto-ui, 2026-11-24: the golang/go month time-lapse was 19 MB of JSON). The buckets
// go as JSON data frames, each a StreamTimeLapseResponse with no changes; the changes go
// as one Arrow IPC stream, cut into binary frames that each hold whole messages. The
// buckets of a record batch are sent before it. A client joins the binary frames of a
// call in order and reads them as one stream.

// FormatArrow is the format name of the Arrow answers.
const FormatArrow = "arrow"

// lapseBatch is about the rows of one record batch after the first window, which is one
// batch; a batch ends at a bucket's end.
const lapseBatch = 16384

// lapseSchema is the schema of the changes. bucket is the frame of the change, as the
// bucket's JSON frame has it; path, status, language and role are dictionary encoded and
// the dictionaries grow by deltas from batch to batch.
var lapseSchema = arrow.NewSchema([]arrow.Field{
	{Name: "bucket", Type: arrow.PrimitiveTypes.Uint32},
	{Name: "path", Type: &arrow.DictionaryType{IndexType: arrow.PrimitiveTypes.Int32, ValueType: arrow.BinaryTypes.String}},
	{Name: "status", Type: &arrow.DictionaryType{IndexType: arrow.PrimitiveTypes.Int8, ValueType: arrow.BinaryTypes.String}},
	{Name: "size", Type: arrow.PrimitiveTypes.Uint64, Nullable: true},
	{Name: "lines", Type: arrow.PrimitiveTypes.Uint32, Nullable: true},
	{Name: "language", Type: &arrow.DictionaryType{IndexType: arrow.PrimitiveTypes.Int16, ValueType: arrow.BinaryTypes.String}, Nullable: true},
	{Name: "role", Type: &arrow.DictionaryType{IndexType: arrow.PrimitiveTypes.Int16, ValueType: arrow.BinaryTypes.String}, Nullable: true},
}, nil)

// Binaries are the rpcs of the server that also answer in a binary format on the
// WebSocket surface.
func (s *Server) Binaries() []protocol.Binary {
	return []protocol.Binary{{
		Rpc:    sourcev1.SourceService_StreamTimeLapse_FullMethodName,
		Format: FormatArrow,
		Serve: func(ctx context.Context, req proto.Message, out protocol.BinaryOut) error {
			return s.timeLapseArrow(ctx, req.(*sourcev1.StreamTimeLapseRequest), out)
		},
	}}
}

// timeLapseArrow answers req as StreamTimeLapse does, in the Arrow form. The answer is
// kept in st.lapses as its pieces, a proto message or the bytes of a binary frame.
func (s *Server) timeLapseArrow(ctx context.Context, req *sourcev1.StreamTimeLapseRequest, out protocol.BinaryOut) error {
	lc, err := s.lapseCall(ctx, req, FormatArrow)
	if err != nil {
		return err
	}
	defer lc.release()
	if v, ok := lc.st.lapses.get(lc.key); ok {
		for _, p := range v.([]any) {
			if err := sendPiece(out, p); err != nil {
				return err
			}
		}
		return nil
	}
	e := newLapseEncoder(out)
	defer e.release()
	var frames int64
	window := func(fr query.Frames, batch int) error {
		n, err := lc.r.TimeLapseQuery(ctx, lc.commit, req.GetPath(), req.GetBucket(), lc.rg, fr)
		if err != nil {
			return grpcError(err)
		}
		defer n.Release()
		rd, err := lc.r.Arrow(ctx, n)
		if err != nil {
			return grpcError(err)
		}
		defer rd.Release()
		for rd.Next() {
			if frames, err = e.add(rd.RecordBatch(), batch); err != nil {
				return err
			}
			if err := s.ctx.Err(); err != nil {
				return err
			}
		}
		if err := rd.Err(); err != nil {
			return grpcError(err)
		}
		return e.flush()
	}
	if err := window(query.Frames{Last: lapseFirst}, 0); err != nil {
		return err
	}
	if frames > lapseFirst {
		if err := window(query.Frames{First: lapseFirst + 1}, lapseBatch); err != nil {
			return err
		}
	}
	if err := e.close(); err != nil {
		return err
	}
	if e.rows <= lapseKept {
		lc.st.lapses.add(lc.key, e.pieces)
	}
	return nil
}

// sendPiece sends one kept piece of an Arrow answer.
func sendPiece(out protocol.BinaryOut, p any) error {
	switch p := p.(type) {
	case proto.Message:
		return out.Send(p)
	case []byte:
		if _, err := out.Write(p); err != nil {
			return err
		}
		return out.Flush()
	}
	return status.Errorf(codes.Internal, "a kept piece of %T", p)
}

// lapseEncoder turns the rows of TimeLapseQuery, as DuckDB's Arrow batches, into the
// buckets and the IPC stream of the changes. It reads the columns as arrays and appends
// to builders: no message per change.
type lapseEncoder struct {
	out     protocol.BinaryOut
	b       *array.RecordBuilder
	w       *ipc.Writer
	ipc     bytes.Buffer
	pending []*sourcev1.StreamTimeLapseResponse // the buckets of the batch being built
	frame   int64                               // the last bucket seen
	pieces  []any
	rows    int
}

func newLapseEncoder(out protocol.BinaryOut) *lapseEncoder {
	e := &lapseEncoder{out: out, b: array.NewRecordBuilder(memory.DefaultAllocator, lapseSchema)}
	e.w = ipc.NewWriter(&e.ipc, ipc.WithSchema(lapseSchema), ipc.WithDictionaryDeltas(true))
	return e
}

func (e *lapseEncoder) release() { e.b.Release() }

// add adds the rows of rec. With batch above 0, a record batch goes out at the first
// bucket end after batch rows. It returns the number of frames.
func (e *lapseEncoder) add(rec arrow.RecordBatch, batch int) (int64, error) {
	if rec.NumCols() < 12 {
		return 0, status.Errorf(codes.Internal, "a time-lapse batch of %d columns", rec.NumCols())
	}
	var c [12]column
	for i := range c {
		var err error
		if c[i], err = columnOf(rec.Column(i)); err != nil {
			return 0, status.Errorf(codes.Internal, "time-lapse column %d: %v", i, err)
		}
	}
	bucket := e.b.Field(0).(*array.Uint32Builder)
	path := e.b.Field(1).(*array.BinaryDictionaryBuilder)
	st := e.b.Field(2).(*array.BinaryDictionaryBuilder)
	size := e.b.Field(3).(*array.Uint64Builder)
	lines := e.b.Field(4).(*array.Uint32Builder)
	lang := e.b.Field(5).(*array.BinaryDictionaryBuilder)
	role := e.b.Field(6).(*array.BinaryDictionaryBuilder)
	var frames int64
	for i := range int(rec.NumRows()) {
		frame := c[4].int(i)
		frames = c[5].int(i)
		if frame != e.frame {
			if batch > 0 && e.b.Field(0).Len() >= batch {
				if err := e.flush(); err != nil {
					return 0, err
				}
			}
			e.frame = frame
			e.pending = append(e.pending, &sourcev1.StreamTimeLapseResponse{
				Start: timestamppb.New(time.Unix(c[0].int(i), 0)), Commit: strings.Clone(c[1].str(i)), Commits: c[2].int(i),
				Authors: c[3].int(i), Frame: frame, Frames: frames, FrameEnd: true, Changes: []*sourcev1.TimeLapseChange{}})
		}
		if c[6].null(i) {
			continue
		}
		e.rows++
		bucket.Append(uint32(frame))
		if err := path.AppendString(c[6].str(i)); err != nil {
			return 0, err
		}
		if err := st.AppendString(c[7].str(i)); err != nil {
			return 0, err
		}
		if c[8].null(i) {
			size.AppendNull()
		} else {
			size.Append(uint64(c[8].int(i)))
		}
		if c[9].null(i) {
			lines.AppendNull()
		} else {
			lines.Append(uint32(c[9].int(i)))
		}
		if err := appendName(lang, c[10], i); err != nil {
			return 0, err
		}
		if err := appendName(role, c[11], i); err != nil {
			return 0, err
		}
	}
	return frames, nil
}

// appendName appends row i of c to b, a null for a null or empty name.
func appendName(b *array.BinaryDictionaryBuilder, c column, i int) error {
	if c.null(i) || c.str(i) == "" {
		b.AppendNull()
		return nil
	}
	return b.AppendString(c.str(i))
}

// flush sends the pending buckets, then the changes since the last flush as a record
// batch in one binary frame.
func (e *lapseEncoder) flush() error {
	for _, m := range e.pending {
		e.pieces = append(e.pieces, m)
		if err := e.out.Send(m); err != nil {
			return err
		}
	}
	e.pending = e.pending[:0]
	if e.b.Field(0).Len() == 0 {
		return nil
	}
	rec := e.b.NewRecordBatch()
	defer rec.Release()
	if err := e.w.Write(rec); err != nil {
		return status.Errorf(codes.Internal, "time-lapse arrow: %v", err)
	}
	return e.send()
}

// close ends the IPC stream; a stream with no change is its schema alone.
func (e *lapseEncoder) close() error {
	if err := e.flush(); err != nil {
		return err
	}
	if err := e.w.Close(); err != nil {
		return status.Errorf(codes.Internal, "time-lapse arrow: %v", err)
	}
	return e.send()
}

// send sends the IPC bytes written since the last send as one binary frame.
func (e *lapseEncoder) send() error {
	if e.ipc.Len() == 0 {
		return nil
	}
	p := bytes.Clone(e.ipc.Bytes())
	e.ipc.Reset()
	e.pieces = append(e.pieces, p)
	return sendPiece(e.out, p)
}

// column reads one column of a DuckDB Arrow batch, whatever integer or string type
// DuckDB gave it. A string points into the batch's memory; whatever outlives the batch
// takes a copy.
type column struct {
	a   arrow.Array
	int func(int) int64
	str func(int) string
}

func (c column) null(i int) bool { return c.a.IsNull(i) }

func columnOf(a arrow.Array) (column, error) {
	c := column{a: a}
	switch a := a.(type) {
	case *array.Int64:
		c.int = func(i int) int64 { return a.Value(i) }
	case *array.Int32:
		c.int = func(i int) int64 { return int64(a.Value(i)) }
	case *array.Int16:
		c.int = func(i int) int64 { return int64(a.Value(i)) }
	case *array.Int8:
		c.int = func(i int) int64 { return int64(a.Value(i)) }
	case *array.Uint64:
		c.int = func(i int) int64 { return int64(a.Value(i)) }
	case *array.Uint32:
		c.int = func(i int) int64 { return int64(a.Value(i)) }
	case interface{ Value(int) string }:
		c.str = a.Value
	case *array.Null:
	default:
		return c, fmt.Errorf("type %s", a.DataType())
	}
	if c.int == nil {
		c.int = func(int) int64 { return 0 }
	}
	if c.str == nil {
		c.str = func(int) string { return "" }
	}
	return c, nil
}
