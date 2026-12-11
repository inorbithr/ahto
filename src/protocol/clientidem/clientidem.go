// Package clientidem is the client side of the gateway's idempotency keys (atlas/rfc/0032):
// dial options that send one Idempotency-Key on every keyed write, send it again unchanged
// when the call ended Unavailable, and note when the gateway answered again. The CLI uses it
// on its one dial; it knows nothing of the CLI, so an SDK can use it too.
package clientidem

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"strconv"
	"sync"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/retry"
)

// The gateway keeps the answer of a write sent with an Idempotency-Key and gives it again
// for the same key (atlas/rfc/0032). This file is the one place the CLI's gateway client
// sends a key, retries, and says what the gateway answered again. It sits on the one dial
// (gatewayConn) as a unary and a stream interceptor, so no command handles a key.

// Messages for what a person sees.
const (
	ReplayedLine   = "already applied; showing the first result"
	StillRunning   = "the same request is still running; try again shortly"
	KeyReused      = "this key was used for a different request; use a new key"
	gatewayKeyText = "was used for another request" // the gateway's InvalidArgument for a reused key
)

// Retry is how a keyed write is tried again: 3 tries in all, 250 ms then 500 ms apart
// (retry.Base doubled), only when the gateway itself answered that it did not take the call
// (Unavailable with a RetryInfo detail, "still reading"). A test replaces Sleep.
var Retry = retry.Policy{Attempts: 3}

// Notes is what one command run shares with its gateway calls: the key the person
// gave (if any) and whether the gateway answered a call again. It is put in the context
// by Before, and stderr is where the replay line goes.
type Notes struct {
	Key    string // the key the person gave; "" makes a new key for each write call
	Stderr io.Writer

	mu       sync.Mutex
	replayed bool
	calls    int // keyed writes of this run so far, for the ordinal of a derived key
}

type notesCtxKey struct{}

func WithNotes(ctx context.Context, n *Notes) context.Context {
	return context.WithValue(ctx, notesCtxKey{}, n)
}

func NotesOf(ctx context.Context) *Notes {
	n, _ := ctx.Value(notesCtxKey{}).(*Notes)
	return n
}

// NextKey is the key of the next keyed write of this run. With no key given it is a new
// random one. With a key given the first write sends it as it is, and the nth (n >= 2)
// sends the hex SHA-256 of key + "/" + n: stable across a run of the same command, within
// the 1 to 255 printable ASCII rule for any key length, and never shared by two writes
// (the gateway refuses one key for two requests). The ordinal counts writes in the order
// the command makes them.
func (n *Notes) NextKey() string {
	if n == nil || n.Key == "" {
		return NewKey()
	}
	n.mu.Lock()
	n.calls++
	i := n.calls
	n.mu.Unlock()
	if i == 1 {
		return n.Key
	}
	sum := sha256.Sum256([]byte(n.Key + "/" + strconv.Itoa(i)))
	return hex.EncodeToString(sum[:])
}

// replay notes that the gateway answered again, and says so once on stderr.
func (n *Notes) replay() {
	if n == nil {
		return
	}
	n.mu.Lock()
	first := !n.replayed
	n.replayed = true
	n.mu.Unlock()
	if first && n.Stderr != nil {
		_, _ = fmt.Fprintln(n.Stderr, ReplayedLine)
	}
}

// WasReplayed says whether a call of this run was answered again.
func (n *Notes) WasReplayed() bool {
	if n == nil {
		return false
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.replayed
}

// CheckKey refuses a key the gateway would not take, before any call is made.
func CheckKey(k, name string) error {
	if k != "" && !protocol.ValidKey(k) {
		return fmt.Errorf("%s must be 1 to %d printable ASCII characters", name, protocol.MaxIdempotencyKey)
	}
	return nil
}

// NewKey is a key for one call: 128 random bits. It is never derived from the request.
func NewKey() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// DialOptions returns the dial options of the CLI's gateway client. token, when set,
// goes in the Ahto-Write header of every call on the connection: the loopback write token
// (callGateway decides when there is one). A call the gateway may key (protocol.KeyedMethod,
// the gateway's own read-only table) also carries one Idempotency-Key, made once per call
// and sent again unchanged on every retry; a read carries none and is not retried.
func DialOptions(token string) []grpc.DialOption {
	unary := func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
		if token != "" {
			ctx = metadata.AppendToOutgoingContext(ctx, protocol.WriteHeader, token)
		}
		if !protocol.KeyedMethod(method) {
			return invoker(ctx, method, req, reply, cc, opts...)
		}
		notes := NotesOf(ctx)
		key := notes.NextKey()
		ctx = metadata.AppendToOutgoingContext(ctx, protocol.HeaderIdempotencyKey, key)
		err := Retry.Do(ctx, func() (bool, error) {
			var header metadata.MD
			err := invoker(ctx, method, req, reply, cc, append(opts[:len(opts):len(opts)], grpc.Header(&header))...)
			if err == nil {
				if v := header.Get(protocol.HeaderIdempotencyReplayed); len(v) > 0 && v[0] == "true" {
					notes.replay()
				}
				return false, nil
			}
			return retryable(err), err
		})
		if status.Code(err) == codes.Unavailable && !gatewayRefused(err) {
			return unknownOutcome(key)
		}
		return idemError(err)
	}
	stream := func(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string, streamer grpc.Streamer, opts ...grpc.CallOption) (grpc.ClientStream, error) {
		// The gateway keeps no answer of a stream (keyed), so a stream carries no key and
		// is not tried again: a retry of a write could apply it twice.
		if token != "" {
			ctx = metadata.AppendToOutgoingContext(ctx, protocol.WriteHeader, token)
		}
		return streamer(ctx, desc, cc, method, opts...)
	}
	return []grpc.DialOption{grpc.WithChainUnaryInterceptor(unary), grpc.WithChainStreamInterceptor(stream)}
}

// retryable says whether a failed keyed write may be sent again: the gateway itself
// answered that it did not take the call (gatewayRefused). A dropped connection or a bare
// transport Unavailable is not: the gateway may have applied the write, and its key store is
// in memory, so a gateway that restarted would apply it again. Chunk 2 of RFC 0049 (the
// stored record) widens this to every Unavailable. A refusal (PermissionDenied,
// InvalidArgument, FailedPrecondition, AlreadyExists, Unauthenticated, ResourceExhausted)
// and Aborted (the first request still runs) are final.
func retryable(err error) bool {
	return status.Code(err) == codes.Unavailable && gatewayRefused(err)
}

// gatewayRefused says whether err is an Unavailable the gateway sent with a RetryInfo
// detail: its own "still reading, ask again" answer (src/source stillReading), the only
// Unavailable that says the call was not taken. A transport error carries no detail.
func gatewayRefused(err error) bool {
	for _, d := range status.Convert(err).Details() {
		if _, ok := d.(*errdetails.RetryInfo); ok {
			return true
		}
	}
	return false
}

// unknownOutcome is the error of a keyed write that ended Unavailable with no word from the
// gateway: it is not sent again, and the person is told how to do it safely.
func unknownOutcome(key string) error {
	return status.Errorf(codes.Unknown, "the gateway did not answer; the change may or may not have been applied. To be safe, run it again with --idempotency-key %s while the same gateway is running", key)
}

// idemError words the two refusals a key brings, keeping the code.
func idemError(err error) error {
	switch status.Code(err) {
	case codes.Aborted:
		return status.Error(codes.Aborted, StillRunning)
	case codes.InvalidArgument:
		if m := status.Convert(err).Message(); len(m) >= len(gatewayKeyText) && m[len(m)-len(gatewayKeyText):] == gatewayKeyText {
			return status.Error(codes.InvalidArgument, KeyReused)
		}
	}
	return err
}
