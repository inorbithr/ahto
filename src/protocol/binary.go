package protocol

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"reflect"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoregistry"

	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// Binary answers one rpc in a binary format on the WebSocket surface, for a call frame
// that names the format. Every other surface, and a call with no format, keeps the
// protobuf JSON answers of the rpc. A program adds them with Options.Binary.
type Binary struct {
	// Rpc is the full method, as the generated _FullMethodName constant has it.
	Rpc string
	// Format is the name a call frame gives, such as "arrow".
	Format string
	// Serve answers req, the decoded request of the rpc, through out. Its error ends the
	// call as an rpc's error does.
	Serve func(ctx context.Context, req proto.Message, out BinaryOut) error
}

// BinaryOut is where a Binary sends its answer. Write and Flush send bytes: everything
// written since the last Flush goes out as one binary frame. Send sends one message as a
// JSON "data" frame, after the bytes already flushed. A Binary flushes before it returns.
type BinaryOut interface {
	Write(p []byte) (int, error)
	Flush() error
	Send(m proto.Message) error
}

// binaryFor is the Binary for rpc in format, if a program gave one.
func (g *Gateway) binaryFor(rpc *transcode.Rpc, format string) (Binary, bool) {
	for _, b := range g.opts.Binary {
		if b.Rpc == rpc.FullMethod() && b.Format == format {
			return b, true
		}
	}
	return Binary{}, false
}

// wsBinary is the BinaryOut of one WebSocket call. A binary frame is the call id with its
// length in front, then the bytes: [u16 big-endian length of id][id, UTF-8][bytes].
type wsBinary struct {
	id    string
	buf   bytes.Buffer
	write func(binary bool, p []byte) bool
	items int
}

func (o *wsBinary) Write(p []byte) (int, error) { return o.buf.Write(p) }

func (o *wsBinary) Flush() error {
	if o.buf.Len() == 0 {
		return nil
	}
	frame := make([]byte, 2+len(o.id)+o.buf.Len())
	binary.BigEndian.PutUint16(frame, uint16(len(o.id)))
	n := 2 + copy(frame[2:], o.id)
	copy(frame[n:], o.buf.Bytes())
	o.buf.Reset()
	o.items++
	if !o.write(true, frame) {
		return status.Error(codes.Canceled, "the caller went away")
	}
	return nil
}

func (o *wsBinary) Send(m proto.Message) error {
	if err := o.Flush(); err != nil {
		return err
	}
	out, err := transcode.ToJSON(m)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(Frame{Type: FrameData, ID: o.id, Body: out})
	if err != nil {
		return err
	}
	o.items++
	if !o.write(false, raw) {
		return status.Error(codes.Canceled, "the caller went away")
	}
	return nil
}

// generated is req as the generated Go type of its message when the program links one,
// as a Binary expects; the gateway decodes a call into a dynamic message.
func generated(req proto.Message) (proto.Message, error) {
	mt, err := protoregistry.GlobalTypes.FindMessageByName(req.ProtoReflect().Descriptor().FullName())
	if err != nil {
		return req, nil //nolint:nilerr // no generated type: the request is used as it is
	}
	out := mt.New().Interface()
	if reflect.TypeOf(out) == reflect.TypeOf(req) {
		return req, nil
	}
	raw, err := proto.Marshal(req)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	if err := proto.Unmarshal(raw, out); err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	return out, nil
}

// serveBinary runs b for one call and writes the log line Stream.Close writes for a
// relayed call.
func (g *Gateway) serveBinary(ctx context.Context, b Binary, rpc *transcode.Rpc, req proto.Message, out *wsBinary) error {
	start := time.Now()
	req, err := generated(req)
	if err == nil {
		err = b.Serve(ctx, req, out)
	}
	if err == nil {
		err = out.Flush()
	}
	code := status.Code(err)
	ev := g.opts.Logger.Info()
	if code != codes.OK {
		ev = g.opts.Logger.Warn()
	}
	ev.Str("surface", SurfaceWS).
		Str("backend", rpc.Backend).
		Str("rpc", rpc.FullMethod()).
		Str("format", b.Format).
		Str("code", transcode.Snake(code.String())).
		Int("items", out.items).
		Dur("duration", time.Since(start)).
		Msg("call")
	return err
}
