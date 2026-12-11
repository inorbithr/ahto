// Package client is a gRPC client of an ahto gateway that sends an Idempotency-Key on every
// write (atlas/rfc/0049, A6). A call the gateway may key (a unary write: not a read, a
// stream, a sign-in, or a call that carries a secret) gets one random key, made once and
// sent again unchanged on each retry. A write that ends Unavailable is tried again, up to three
// tries in all with a jittered pause: the gateway's "ask again" always, and a connection reset or a
// proxy's 502, 503 or 504 only when the gateway says it keeps its request record on disk
// (GetInfo.keeps_request_record, asked once at the first keyed write); against an older gateway,
// or one that keeps the record in memory, such a write is not sent again, since a restart
// between the tries could apply it twice. The error then keeps code Unavailable and says the
// change may or may not have been applied; clientidem.OutcomeKey(err) gives the key. A read
// carries no key and is never tried again. The gateway keeps the first answer of a key for 24 h
// and the key for 7 days (both settable), and gives it to a repeat, marked as replayed.
//
// This package is written by hand; unlike the rest of sdk/go it is not generated. The key,
// the retries and the replay mark are src/protocol/clientidem, the same code the ahto CLI
// uses on its one dial, and the rule for which calls are keyed is src/protocol/keyrule, the
// gateway's own. Both stay light: client does not link the gateway (TestDepsStayLight).
//
//	conn, err := client.Dial("127.0.0.1:8080", client.WithWriteToken(token))
//	tasks := taskv1.NewTaskServiceClient(conn)
//
//	// optional: your own key, and whether the gateway answered again
//	call, err := client.NewCall("order-4711")
//	_, err = tasks.AddTask(call.Context(ctx), req)
//	again := call.Replayed()
package client

import (
	"context"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"

	"github.com/inorbithr/ahto/src/protocol/clientidem"
	"github.com/inorbithr/ahto/src/protocol/keyrule"
)

// MaxAnswerBytes is the largest answer the connection takes.
const MaxAnswerBytes = 80 << 20

// Connect is a gRPC client of the gateway at addr (host:port): over TLS with creds, or plain
// gRPC (h2c) when creds is nil, taking answers up to MaxAnswerBytes, with opts as further
// dial options. It sends no key and retries nothing; Dial does. protocol.Dial is this.
func Connect(addr string, creds credentials.TransportCredentials, opts ...grpc.DialOption) (*grpc.ClientConn, error) {
	if creds == nil {
		creds = insecure.NewCredentials()
	}
	return grpc.NewClient(addr,
		append([]grpc.DialOption{grpc.WithTransportCredentials(creds),
			grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(MaxAnswerBytes))}, opts...)...)
}

type config struct {
	creds credentials.TransportCredentials
	token string
	opts  []grpc.DialOption
}

// Option changes how Dial connects.
type Option func(*config)

// WithTLS dials over TLS with creds; the default is plain gRPC (h2c), as on loopback.
func WithTLS(creds credentials.TransportCredentials) Option {
	return func(c *config) { c.creds = creds }
}

// WithWriteToken sends the gateway's write token with every call (a gateway that needs one
// says so in GetInfo.writes_need_token).
func WithWriteToken(token string) Option { return func(c *config) { c.token = token } }

// WithDialOptions adds gRPC dial options.
func WithDialOptions(opts ...grpc.DialOption) Option {
	return func(c *config) { c.opts = append(c.opts, opts...) }
}

// Dial is a client of the gateway at addr that sends an Idempotency-Key on every keyed write
// and tries it again, with the same key, after a failure that left it unknown.
func Dial(addr string, opts ...Option) (*grpc.ClientConn, error) {
	var c config
	for _, o := range opts {
		o(&c)
	}
	return Connect(addr, c.creds, append(clientidem.DialOptions(c.token), c.opts...)...)
}

// Call is one operation of the caller's: the key it chose, and whether the gateway answered
// again. Put it in the context of the writes that make up the operation.
type Call struct{ n *clientidem.Notes }

// NewCall is a Call that sends key on its first keyed write, and a key derived from it and
// the write's number on each later one (the gateway refuses one key for two requests). An
// empty key makes a new random key for each write. A key the gateway would refuse (1 to 255
// printable ASCII characters) is refused here, before any call.
func NewCall(key string) (*Call, error) {
	if err := clientidem.CheckKey(key, "the idempotency key"); err != nil {
		return nil, err
	}
	return &Call{n: &clientidem.Notes{Key: key}}, nil
}

// Context is ctx carrying the call's key.
func (c *Call) Context(ctx context.Context) context.Context {
	return clientidem.WithNotes(ctx, c.n)
}

// Replayed says whether the gateway answered a write of this call again (the first answer,
// not a second run).
func (c *Call) Replayed() bool { return c.n.WasReplayed() }

// Replayed says whether response headers, from grpc.Header, mark the answer as given again.
func Replayed(md metadata.MD) bool {
	v := md.Get(keyrule.HeaderIdempotencyReplayed)
	return len(v) > 0 && v[0] == "true"
}
