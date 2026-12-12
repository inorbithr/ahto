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
	"sync/atomic"
	"time"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	basev1 "github.com/inorbithr/ahto/sdk/go/ahto/base/v1"
	"github.com/inorbithr/ahto/src/protocol/keyrule"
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

// Retry is how a keyed write is tried again: 3 tries in all, about 250 ms then 500 ms apart
// (retry.Base doubled, each pause cut by a random share up to half so clients that failed
// together do not return together), see retryable for when. A test replaces Sleep.
var Retry = retry.Policy{Attempts: 3, Jitter: true}

// Reason is the ErrorInfo reason of the error a write ends with when the gateway did not
// answer and the change may or may not have been applied. Its code is Unavailable; the
// detail's metadata "idempotency_key" is the key the tries used. OutcomeKey reads it.
const Reason = "OPERATION_OUTCOME_UNKNOWN"

// infoWait is the longest the one GetInfo call at the first keyed write may take.
const infoWait = 5 * time.Second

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
	if k != "" && !keyrule.ValidKey(k) {
		return fmt.Errorf("%s must be 1 to %d printable ASCII characters", name, keyrule.MaxIdempotencyKey)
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
// (callGateway decides when there is one). A call the gateway may key (keyrule.Method,
// the gateway's own read-only table) also carries one Idempotency-Key, made once per call
// and sent again unchanged on every retry; a read carries none and is not retried.
func DialOptions(token string) []grpc.DialOption {
	var kept recordState
	unary := func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
		if token != "" {
			ctx = metadata.AppendToOutgoingContext(ctx, keyrule.WriteHeader, token)
		}
		if !keyrule.Method(method) {
			return invoker(ctx, method, req, reply, cc, opts...)
		}
		notes := NotesOf(ctx)
		key := notes.NextKey()
		ctx = metadata.AppendToOutgoingContext(ctx, keyrule.HeaderIdempotencyKey, key)
		keeps := kept.keeps(ctx, cc)
		err := Retry.Do(ctx, func() (bool, error) {
			var header metadata.MD
			err := invoker(ctx, method, req, reply, cc, append(opts[:len(opts):len(opts)], grpc.Header(&header))...)
			if err == nil {
				if v := header.Get(keyrule.HeaderIdempotencyReplayed); len(v) > 0 && v[0] == "true" {
					notes.replay()
				}
				return false, nil
			}
			return retryable(err, keeps), err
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
			ctx = metadata.AppendToOutgoingContext(ctx, keyrule.WriteHeader, token)
		}
		return streamer(ctx, desc, cc, method, opts...)
	}
	return []grpc.DialOption{grpc.WithChainUnaryInterceptor(unary), grpc.WithChainStreamInterceptor(stream)}
}

// recordState is what one connection knows of its gateway's request record: asked once, at
// the first keyed write, and kept.
type recordState struct{ v atomic.Int32 } // 0 not known yet, 1 kept on disk, 2 not

// keeps says whether the gateway keeps the request record on disk (GetInfo.keeps_request_record),
// so a key survives its restart. A gateway from before the record, or one that keeps it in
// memory, says false (the field is absent or false): the write is then tried again only
// after the gateway's own "ask again" answer. When the question itself fails by a transport
// error the answer is false for this call and the question is asked again at the next one.
func (r *recordState) keeps(ctx context.Context, cc *grpc.ClientConn) bool {
	if v := r.v.Load(); v != 0 {
		return v == 1
	}
	ctx, cancel := context.WithTimeout(ctx, infoWait)
	defer cancel()
	info, err := basev1.NewBaseServiceClient(cc).GetInfo(ctx, &basev1.GetInfoRequest{})
	if err != nil {
		if c := status.Code(err); c == codes.Unimplemented || c == codes.PermissionDenied || c == codes.Unauthenticated {
			r.v.Store(2) // a gateway that will not say, or has no such call, is taken as keeping nothing
		}
		return false
	}
	if info.GetKeepsRequestRecord() {
		r.v.Store(1)
		return true
	}
	r.v.Store(2)
	return false
}

// retryable says whether a failed keyed write may be sent again. The gateway's own "ask
// again" (Unavailable with RetryInfo) says the call was not taken: always. Any other
// Unavailable (a connection reset, a proxy's 502, 503 or 504) may follow a call the gateway
// applied, so it is sent again only when the gateway keeps its request record on disk
// (keeps): then the same key gives the first answer (replayed) or operation_outcome_unknown,
// also across a restart. Against a gateway that does not, a retry after a restart could
// apply the write twice, so the call ends there. A refusal (PermissionDenied,
// InvalidArgument, FailedPrecondition, AlreadyExists, Unauthenticated, ResourceExhausted),
// Aborted (the first request still runs), a deadline and a cancel are final.
func retryable(err error, keeps bool) bool {
	return status.Code(err) == codes.Unavailable && (keeps || gatewayRefused(err))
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
// gateway: the code stays Unavailable, the message says the change may or may not have been
// applied and names the key, and an ErrorInfo detail (Reason, OutcomeKey) carries the key for
// a caller that wants it. The words are the library's; the CLI adds its own hint (dialFailed).
func unknownOutcome(key string) error {
	st := status.Newf(codes.Unavailable, "the gateway did not answer; the change may or may not have been applied (Idempotency-Key %s)", key)
	if d, err := st.WithDetails(&errdetails.ErrorInfo{Reason: Reason, Domain: "ahto.client", Metadata: map[string]string{"idempotency_key": key}}); err == nil {
		st = d
	}
	return st.Err()
}

// OutcomeKey says whether err is the error of a write that may or may not have been applied,
// and the Idempotency-Key it was sent with.
func OutcomeKey(err error) (key string, ok bool) {
	st, isStatus := status.FromError(err)
	if !isStatus {
		return "", false
	}
	for _, d := range st.Details() {
		if i, is := d.(*errdetails.ErrorInfo); is && i.GetReason() == Reason {
			return i.GetMetadata()["idempotency_key"], true
		}
	}
	return "", false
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
