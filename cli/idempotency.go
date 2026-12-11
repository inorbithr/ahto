package cli

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"sync"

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

// idemFlag is --idempotency-key, and AHTO_IDEMPOTENCY_KEY.
const idemFlag = "idempotency-key"

// Messages for what a person sees.
const (
	replayedLine   = "already applied; showing the first result"
	stillRunning   = "the same request is still running; try again shortly"
	keyReusedLine  = "this key was used for a different request; use a new key"
	gatewayKeyText = "was used for another request" // the gateway's InvalidArgument for a reused key
)

// idemRetry is how a keyed write is tried again: 3 tries in all, 250 ms then 500 ms apart
// (retry.Base doubled), only when the call ended Unavailable (connection reset, gateway
// restarting, "still reading"). A test replaces Sleep.
var idemRetry = retry.Policy{Attempts: 3}

// callNotes is what one command run shares with its gateway calls: the key the person
// gave (if any) and whether the gateway answered a call again. It is put in the context
// by Before, and stderr is where the replay line goes.
type callNotes struct {
	key    string // from --idempotency-key; "" makes a new key for each write call
	stderr io.Writer

	mu       sync.Mutex
	replayed bool
}

// notesMeta is where the root command's Metadata holds the run's callNotes, for the code
// that prints with a cmd and no context (printRecords).
const notesMeta = "ahto.callnotes"

type notesKey struct{}

func withNotes(ctx context.Context, n *callNotes) context.Context {
	return context.WithValue(ctx, notesKey{}, n)
}

func notesOf(ctx context.Context) *callNotes {
	n, _ := ctx.Value(notesKey{}).(*callNotes)
	return n
}

// replay notes that the gateway answered again, and says so once on stderr.
func (n *callNotes) replay() {
	if n == nil {
		return
	}
	n.mu.Lock()
	first := !n.replayed
	n.replayed = true
	n.mu.Unlock()
	if first && n.stderr != nil {
		_, _ = fmt.Fprintln(n.stderr, replayedLine)
	}
}

// wasReplayed says whether a call of this run was answered again.
func (n *callNotes) wasReplayed() bool {
	if n == nil {
		return false
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.replayed
}

// checkIdemKey refuses a key the gateway would not take, before any call is made.
func checkIdemKey(k string) error {
	if k != "" && !protocol.ValidKey(k) {
		return fmt.Errorf("--%s (or %s%s) must be 1 to %d printable ASCII characters", idemFlag, EnvPrefix, "IDEMPOTENCY_KEY", protocol.MaxIdempotencyKey)
	}
	return nil
}

// newIdemKey is a key for one call: 128 random bits. It is never derived from the request.
func newIdemKey() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// gatewayIntercept returns the dial options of the CLI's gateway client. token, when set,
// goes in the Ahto-Write header of every call on the connection: the loopback write token
// (callGateway decides when there is one). A call the gateway may key (protocol.KeyedMethod,
// the gateway's own read-only table) also carries one Idempotency-Key, made once per call
// and sent again unchanged on every retry; a read carries none and is not retried.
func gatewayIntercept(token string) []grpc.DialOption {
	unary := func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
		if token != "" {
			ctx = metadata.AppendToOutgoingContext(ctx, protocol.WriteHeader, token)
		}
		if !protocol.KeyedMethod(method) {
			return invoker(ctx, method, req, reply, cc, opts...)
		}
		notes := notesOf(ctx)
		key := newIdemKey()
		if notes != nil && notes.key != "" {
			key = notes.key
		}
		ctx = metadata.AppendToOutgoingContext(ctx, protocol.HeaderIdempotencyKey, key)
		err := idemRetry.Do(ctx, func() (bool, error) {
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

// retryable says whether a failed keyed write may be sent again: the call never got an
// answer (Unavailable: connection reset, gateway restarting, "still reading"). A refusal
// (PermissionDenied, InvalidArgument, FailedPrecondition, AlreadyExists, Unauthenticated,
// ResourceExhausted) and Aborted (the first request still runs) are final.
func retryable(err error) bool {
	return status.Code(err) == codes.Unavailable
}

// idemError words the two refusals a key brings, keeping the code.
func idemError(err error) error {
	switch status.Code(err) {
	case codes.Aborted:
		return status.Error(codes.Aborted, stillRunning)
	case codes.InvalidArgument:
		if m := status.Convert(err).Message(); len(m) >= len(gatewayKeyText) && m[len(m)-len(gatewayKeyText):] == gatewayKeyText {
			return status.Error(codes.InvalidArgument, keyReusedLine)
		}
	}
	return err
}
