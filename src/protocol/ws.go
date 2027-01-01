package protocol

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync"

	"github.com/coder/websocket"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// MaxSocketCalls is how many calls one WebSocket connection may have open at once.
const MaxSocketCalls = 64

// Frame types of the WebSocket surface.
const (
	FrameAuth   = "auth"   // client: the write token, as the first frame
	FrameCall   = "call"   // client: start a call
	FrameCancel = "cancel" // client: stop a call
	FrameData   = "data"   // server: one answer
	FrameEnd    = "end"    // server: the call ended well
	FrameError  = "error"  // server: the call failed, or the frame was refused
)

// Frame is one JSON text message of the WebSocket surface. The client sends "call"
// with an id of its own, the name of an rpc (any name Lookup takes) and the request
// message as Body, and may send "cancel" with the same id. The server answers every
// call with zero or more "data" frames, then one "end" or one "error". Many calls run
// on one connection at the same time; a server stream is not cut by protocol.streams.
//
// A call may name a Format, such as "arrow", that a program gave the rpc (Binary). The
// answer then also has binary frames, [u16 big-endian length of id][id][bytes]; what the
// bytes and the data frames hold is the Binary's to say. A format the rpc lacks is
// refused.
//
// A browser cannot set a header on the upgrade, so a client that has the gateway's write
// token (see WriteHeader) sends it as Token in an "auth" frame, the first frame of the
// connection. Every call on the connection then carries it, as the header does over HTTP;
// a write without it is refused. A client that sets the header on the upgrade needs no
// auth frame. Reads never need the token.
type Frame struct {
	Type   string `json:"type"`
	ID     string `json:"id,omitempty"`
	Rpc    string `json:"rpc,omitempty"`
	Format string `json:"format,omitempty"`
	// Token is the write token of an "auth" frame.
	Token string `json:"token,omitempty"`
	// IdempotencyKey is the Idempotency-Key of a call (see the HTTP header): the same key
	// and the same request again within the store's ttl get the first answer, with no
	// second effect. It is kept per client and signed-in person, as over HTTP.
	IdempotencyKey string          `json:"idempotency_key,omitempty"`
	Body           json.RawMessage `json:"body,omitempty"`
	Error          *Problem        `json:"error,omitempty"`
}

// wsHandler serves the WebSocket surface.
func (g *Gateway) wsHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The guard already checked Host and Origin, or allow_remote turned that off.
		// permessage-deflate when the client offers it: Arrow frames of the time-lapse are
		// large. No context takeover keeps the memory per connection small.
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"ahto"}, InsecureSkipVerify: true, CompressionMode: websocket.CompressionNoContextTakeover})
		if err != nil {
			return // Accept answered
		}
		defer func() { _ = c.CloseNow() }()
		c.SetReadLimit(MaxBodyBytes)

		// Every call on the connection carries the upgrade request's Caller, with the write
		// token the "auth" frame brings. A handler reached without the guard still gets a
		// Caller of its own, one with no token, never none.
		caller := upgradeCaller(r.Context())
		if caller == nil {
			caller = &Caller{}
		}

		// The server does not close a taken-over connection when it stops; the gateway does.
		ctx, cancel := context.WithCancel(WithCaller(r.Context(), caller))
		stop := context.AfterFunc(g.ctx, cancel)
		var (
			mu    sync.Mutex
			calls = map[string]context.CancelFunc{}
			wg    sync.WaitGroup
		)
		defer func() {
			stop()
			cancel()
			wg.Wait()
		}()

		send := func(f Frame) bool {
			raw, err := json.Marshal(f)
			return err == nil && c.Write(ctx, websocket.MessageText, raw) == nil
		}
		write := func(bin bool, p []byte) bool {
			kind := websocket.MessageText
			if bin {
				kind = websocket.MessageBinary
			}
			return c.Write(ctx, kind, p) == nil
		}
		refuse := func(id string, code codes.Code, msg string) {
			p := FromError(status.Error(code, msg))
			send(Frame{Type: FrameError, ID: id, Error: &p})
		}

		for first := true; ; first = false {
			kind, data, err := c.Read(ctx)
			if err != nil {
				return
			}
			var f Frame
			if kind != websocket.MessageText || json.Unmarshal(data, &f) != nil {
				refuse("", codes.InvalidArgument, "a frame is a JSON text message")
				continue
			}
			switch f.Type {
			case FrameAuth:
				// Only before any call, so no running call reads the Caller as it changes.
				switch {
				case !first:
					refuse("", codes.InvalidArgument, "the auth frame is the first frame of a connection")
				default:
					if err := g.checkWriteToken(ctx, SurfaceWS, f.Token); err != nil {
						p := FromError(err)
						send(Frame{Type: FrameError, Error: &p})
					} else {
						caller.WriteToken = f.Token
					}
				}
			case FrameCancel:
				mu.Lock()
				if stopCall := calls[f.ID]; stopCall != nil {
					stopCall()
				}
				mu.Unlock()
			case FrameCall:
				rpc, ok := g.Lookup(f.Rpc)
				if f.ID == "" {
					refuse("", codes.InvalidArgument, "a call needs an id")
					continue
				}
				if !ok {
					refuse(f.ID, codes.NotFound, "no rpc has the name "+f.Rpc)
					continue
				}
				var bin Binary
				if f.Format != "" && f.Format != "json" {
					if bin, ok = g.binaryFor(rpc, f.Format); !ok {
						refuse(f.ID, codes.InvalidArgument, f.Rpc+" has no format "+f.Format)
						continue
					}
				}
				req, err := Decode(rpc, f.Body)
				if err != nil {
					p := FromError(err)
					send(Frame{Type: FrameError, ID: f.ID, Error: &p})
					continue
				}
				kv, err := callVisit(clientKeyOf(ctx), g.testerNow(ctx), f.IdempotencyKey, "idempotency_key")
				if err == nil && f.IdempotencyKey != "" && bin.Serve != nil {
					err = status.Error(codes.InvalidArgument, "idempotency_key does not apply to a binary format")
				}
				if err != nil {
					p := FromError(err)
					send(Frame{Type: FrameError, ID: f.ID, Error: &p})
					continue
				}
				cctx, stopCall := context.WithCancel(withVisit(ctx, kv))
				mu.Lock()
				_, taken := calls[f.ID]
				full := len(calls) >= MaxSocketCalls
				if !taken && !full {
					calls[f.ID] = stopCall
				}
				mu.Unlock()
				if taken || full {
					stopCall()
					if taken {
						refuse(f.ID, codes.AlreadyExists, "a call with this id is open")
					} else {
						refuse(f.ID, codes.ResourceExhausted, "too many calls are open on this connection")
					}
					continue
				}
				wg.Add(1)
				go func() {
					defer wg.Done()
					var err error
					if bin.Serve != nil {
						err = g.serveBinary(cctx, bin, rpc, req, &wsBinary{id: f.ID, write: write})
					} else {
						err = g.relay(cctx, SurfaceWS, rpc, req, func(out []byte) bool {
							return send(Frame{Type: FrameData, ID: f.ID, Body: out})
						})
					}
					// The id is free before the last frame goes out, so the client can reuse it.
					mu.Lock()
					delete(calls, f.ID)
					mu.Unlock()
					stopCall()
					if err != nil {
						p := FromError(err)
						send(Frame{Type: FrameError, ID: f.ID, Error: &p})
						return
					}
					send(Frame{Type: FrameEnd, ID: f.ID})
				}()
			default:
				refuse(f.ID, codes.InvalidArgument, `the type of a frame is "auth", "call" or "cancel"`)
			}
		}
	})
}

// relay forwards one call and hands every answer, as protobuf JSON, to emit, until the
// call ends or emit returns false. It is the streaming twin of Call: nothing is
// collected and no stream limit applies.
func (g *Gateway) relay(ctx context.Context, surface string, rpc *transcode.Rpc, req proto.Message, emit func([]byte) bool) error {
	call, err := g.Invoke(ctx, surface, rpc, req)
	if err != nil {
		return err
	}
	defer call.Close()
	for {
		msg, err := call.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		out, err := transcode.ToJSON(msg)
		if err != nil {
			return err
		}
		if !emit(out) {
			return status.Error(codes.Canceled, "the caller went away")
		}
	}
}
