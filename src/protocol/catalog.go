package protocol

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync/atomic"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// Rpcs returns the catalog: every rpc the gateway offers, backend by backend. Rpcs that
// protocol.rpcs refuses are not in it. The slice is a snapshot; it changes when a
// backend that was down loads.
func (g *Gateway) Rpcs() []*transcode.Rpc { return g.table.Load().rpcs }

// Lookup finds an rpc of the catalog by its canonical name ("base.BaseService.Ping"),
// its short name ("base.Ping") or its tool name ("base_ping").
func (g *Gateway) Lookup(name string) (*transcode.Rpc, bool) {
	rpc, ok := g.table.Load().names[name]
	return rpc, ok
}

// toolHint rewrites the not_found of function_call when the name it was given is an MCP tool
// (an agent calls function_call with "source_list_authors"): the tool is called directly, and
// function_list names the functions. Any other error, and a name no tool has, pass unchanged.
func (g *Gateway) toolHint(rpc *transcode.Rpc, req proto.Message, err error) error {
	if rpc.FullMethod() != functionCall || status.Code(err) != codes.NotFound {
		return err
	}
	m := req.ProtoReflect()
	f := m.Descriptor().Fields().ByName("name")
	if f == nil {
		return err
	}
	name := m.Get(f).String()
	if tool, ok := g.Lookup(name); !ok || tool.Tool != name {
		return err
	}
	return status.Errorf(codes.NotFound, "%s is a tool, not a function: call it directly; function_list names the functions", name)
}

// maxCollected is the bytes after which a collected answer ends: it is held whole, and each of its items may have
// MaxBodyBytes. A variable for the test.
var maxCollected = 32 << 20

// room is what the answers of one request may still take, for a surface where a request makes many calls. Call collects no
// more of a stream than is left.
type room struct {
	left  atomic.Int64
	calls atomic.Int64 // begun so far, at most MaxBatch
}

type roomKey struct{}

// withRoom gives the calls of a request n bytes together.
func withRoom(ctx context.Context, n int) context.Context {
	r := &room{}
	r.left.Store(int64(n))
	return context.WithValue(ctx, roomKey{}, r)
}

func roomOf(ctx context.Context) *room {
	r, _ := ctx.Value(roomKey{}).(*room)
	return r
}

// errNoRoom refuses a call whose request has its answers full. The call does not run.
var errNoRoom = status.Error(codes.ResourceExhausted, "the answers of this request are too large together; ask for less in one request")

// errManyCalls refuses the calls of a request after the first MaxBatch.
var errManyCalls = status.Errorf(codes.ResourceExhausted, "a request makes at most %d calls", MaxBatch)

// inRoom runs call unless the room of ctx is used up or had MaxBatch calls, and takes the size of its answer from it.
func inRoom(ctx context.Context, call func() ([]byte, error)) ([]byte, error) {
	r := roomOf(ctx)
	if r == nil {
		return call()
	}
	if r.calls.Add(1) > MaxBatch {
		return nil, errManyCalls
	}
	if r.left.Load() <= 0 {
		return nil, errNoRoom
	}
	out, err := call()
	r.left.Add(-int64(len(out)))
	return out, err
}

// Collected is the answer of Call for a server stream.
type Collected struct {
	Items []json.RawMessage `json:"items"`
	// Truncated says the stream had more: Reason is "max_items", "max_bytes" (maxCollected) or "timeout".
	Truncated bool   `json:"truncated"`
	Reason    string `json:"reason,omitempty"`
}

// Decode builds the request message of an rpc from protobuf JSON. Empty input is the
// empty message. A failure is the caller's (InvalidArgument).
func Decode(rpc *transcode.Rpc, args []byte) (proto.Message, error) {
	msg, err := transcode.FromJSON(rpc.Method.Input(), args)
	if err != nil {
		return nil, invalid(err)
	}
	return msg, nil
}

// Call is the one way to call an rpc with JSON on both sides: it forwards req and
// returns the answer as protobuf JSON. For a server stream the answer is a Collected,
// cut at the stream limits of the surface (protocol.streams). The error is a gRPC
// status; FromError turns it into the body every surface answers with.
//
// surface names the caller in the log line ("rest", "mcp", "jsonrpc", or the name of a
// surface from Options.Surfaces).
func (g *Gateway) Call(ctx context.Context, surface string, rpc *transcode.Rpc, req proto.Message) ([]byte, error) {
	if !rpc.Streaming() {
		stream, err := g.Invoke(ctx, surface, rpc, req)
		if err != nil {
			return nil, g.toolHint(rpc, req, err)
		}
		defer stream.Close()
		out, err := stream.Recv()
		if err != nil {
			return nil, g.toolHint(rpc, req, err)
		}
		if surface == SurfaceMCP {
			return mcpJSON(out)
		}
		return transcode.ToJSON(out)
	}

	limits := g.settings.streams(surface)
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, limits.Timeout)
	defer cancel()
	stream, err := g.Invoke(ctx, surface, rpc, req)
	if err != nil {
		return nil, err
	}
	defer stream.Close()

	res, size, most := Collected{Items: []json.RawMessage{}}, 0, maxCollected
	if r := roomOf(ctx); r != nil {
		most = min(most, int(r.left.Load()))
	}
	for {
		if len(res.Items) == limits.MaxItems {
			res.Truncated, res.Reason = true, "max_items"
			break
		}
		if size >= most {
			res.Truncated, res.Reason = true, "max_bytes"
			break
		}
		out, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			// Our own deadline is the collection limit, not a failure. The backend can
			// report it a moment before the local timer fires.
			expired := errors.Is(ctx.Err(), context.DeadlineExceeded) || status.Code(err) == codes.DeadlineExceeded
			if expired && parent.Err() == nil {
				res.Truncated, res.Reason = true, "timeout"
				stream.err = nil
				break
			}
			return nil, err
		}
		raw, err := transcode.ToJSON(out)
		if err != nil {
			return nil, err
		}
		res.Items = append(res.Items, raw)
		size += len(raw)
	}
	return json.Marshal(res)
}
