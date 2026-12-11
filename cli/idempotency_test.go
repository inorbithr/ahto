package cli

import (
	"context"
	"encoding/json"
	"net"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"

	basev1 "github.com/inorbithr/ahto/sdk/go/ahto/base/v1"
	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/protocol/clientidem"
	"github.com/inorbithr/ahto/src/protocol/gatewaytest"
	"github.com/inorbithr/ahto/src/protocol/keyrule"
	"github.com/inorbithr/ahto/src/task"
)

// taskGateway serves a task store through a gateway, as `ahto serve` does.
func taskGateway(t *testing.T) (addr string, st *task.Store) {
	t.Helper()
	return gatewaytest.TaskGateway(t)
}

func taskCount(t *testing.T, st *task.Store) int {
	t.Helper()
	r, err := st.ListTasks(t.Context(), &taskv1.ListTasksRequest{})
	if err != nil {
		t.Fatal(err)
	}
	return len(r.GetTasks())
}

// noPause makes the retry wait nothing.
func noPause(t *testing.T) {
	t.Helper()
	old := clientidem.Retry
	clientidem.Retry.Sleep = func(time.Duration) {}
	t.Cleanup(func() { clientidem.Retry = old })
}

// A write sent twice with one key is applied once, and the second says so on stderr and in
// the json answer; a write with no key made twice is applied twice.
func TestIdempotencyKeyReplay(t *testing.T) {
	addr, st := taskGateway(t)
	add := func(args ...string) (string, string) {
		t.Helper()
		out, errOut, err := runCLI2(t, "", append([]string{"task", "--gateway", addr, "add", "one write", "-o", "json"}, args...)...)
		if err != nil {
			t.Fatal(err)
		}
		return out, errOut
	}
	first, firstErr, err := runCLI2(t, "", "--idempotency-key", "key-2", "task", "--gateway", addr, "add", "one write", "-o", "json")
	if err != nil || strings.Contains(firstErr, clientidem.ReplayedLine) || strings.Contains(first, "replayed") {
		t.Fatalf("first send: %v\nstdout %s\nstderr %s", err, first, firstErr)
	}
	second, secondErr, err := runCLI2(t, "", "--idempotency-key", "key-2", "task", "--gateway", addr, "add", "one write", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(secondErr, clientidem.ReplayedLine) || !strings.Contains(second, `"replayed": true`) {
		t.Errorf("second send says nothing of the replay:\nstdout %s\nstderr %s", second, secondErr)
	}
	if idOf(t, first) != idOf(t, second) {
		t.Errorf("the second send shows another task: %s vs %s", first, second)
	}
	if n := taskCount(t, st); n != 1 {
		t.Errorf("%d tasks after one write sent twice, want 1", n)
	}
	// No key given: each write makes its own, so two writes make two tasks.
	add()
	add()
	if n := taskCount(t, st); n != 3 {
		t.Errorf("%d tasks after two keyless writes, want 3", n)
	}
	// The same key for another request is refused in plain words.
	_, _, err = runCLI2(t, "", "--idempotency-key", "key-2", "task", "--gateway", addr, "add", "a different one")
	if err == nil || err.Error() != clientidem.KeyReused {
		t.Errorf("a reused key: %v, want %q", err, clientidem.KeyReused)
	}
}

// The key can come from AHTO_IDEMPOTENCY_KEY, and a key the gateway would refuse stops the
// command before any call.
func TestIdempotencyKeyEnvAndRefusal(t *testing.T) {
	addr, st := taskGateway(t)
	t.Setenv(EnvPrefix+"IDEMPOTENCY_KEY", "from-env")
	for range 2 {
		if _, _, err := runCLI2(t, "", "task", "--gateway", addr, "add", "by env"); err != nil {
			t.Fatal(err)
		}
	}
	if n := taskCount(t, st); n != 1 {
		t.Errorf("%d tasks after one env-keyed write sent twice, want 1", n)
	}
	for _, bad := range []string{"k\tk", "kä", strings.Repeat("k", protocol.MaxIdempotencyKey+1)} {
		t.Setenv(EnvPrefix+"IDEMPOTENCY_KEY", bad)
		_, _, err := runCLI2(t, "", "task", "--gateway", addr, "add", "never sent")
		if err == nil || !strings.Contains(err.Error(), "printable ASCII") {
			t.Errorf("key %q: %v", bad, err)
		}
	}
	t.Setenv(EnvPrefix+"IDEMPOTENCY_KEY", "")
	_, _, err := runCLI2(t, "", "--idempotency-key", strings.Repeat("k", 300), "task", "--gateway", addr, "add", "never sent")
	if err == nil || !strings.Contains(err.Error(), "printable ASCII") {
		t.Errorf("flag: %v", err)
	}
	if n := taskCount(t, st); n != 1 {
		t.Errorf("a refused key still made a write: %d tasks", n)
	}
}

// recorder is a gRPC server that records the metadata of each call and answers by script.
type recorder struct {
	mu    sync.Mutex
	calls []metadata.MD
	reply func(n int) error
	keeps bool // what GetInfo advertises: the gateway keeps its request record on disk
}

func (r *recorder) serve(t *testing.T) string {
	t.Helper()
	lis, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := grpc.NewServer(grpc.UnknownServiceHandler(func(_ any, stream grpc.ServerStream) error {
		if m, _ := grpc.MethodFromServerStream(stream); m == basev1.BaseService_GetInfo_FullMethodName {
			if err := stream.RecvMsg(&basev1.GetInfoRequest{}); err != nil {
				return err
			}
			return stream.SendMsg(&basev1.GetInfoResponse{KeepsRequestRecord: r.keeps})
		}
		md, _ := metadata.FromIncomingContext(stream.Context())
		r.mu.Lock()
		r.calls = append(r.calls, md)
		n := len(r.calls)
		r.mu.Unlock()
		if r.reply != nil {
			if err := r.reply(n); err != nil {
				return err
			}
		}
		return stream.SendMsg(&taskv1.ListTasksResponse{})
	}))
	go func() { _ = s.Serve(lis) }()
	t.Cleanup(s.Stop)
	return lis.Addr().String()
}

// stillReadingErr is the gateway's own "ask again" answer: Unavailable with a RetryInfo detail
// (src/source stillReading).
func stillReadingErr() error {
	st := status.New(codes.Unavailable, "ahto is still reading the repositories; ask again")
	d, err := st.WithDetails(&errdetails.RetryInfo{RetryDelay: durationpb.New(time.Minute)})
	if err != nil {
		return st.Err()
	}
	return d.Err()
}

// A write sent again after the gateway's own "still reading" answer carries the same key
// each time; a bare Unavailable (a reset) is sent again too and ends as "unknown"; a read carries none and
// is not sent again; a refusal is not sent again.
func TestIdempotencyRetryRules(t *testing.T) {
	noPause(t)
	for _, tc := range []struct {
		name  string
		reply error
		keeps bool       // the gateway advertises its on-disk request record
		code  codes.Code // the code the caller sees
		call  func(context.Context, taskv1.TaskServiceClient) error
		calls int
		keyed bool
	}{
		{"write, gateway still reading", stillReadingErr(), false, codes.Unavailable, func(ctx context.Context, c taskv1.TaskServiceClient) error {
			_, err := c.AddTask(ctx, &taskv1.AddTaskRequest{})
			return err
		}, 3, true},
		// The stored key record (RFC 0049, chunk 2) makes a bare Unavailable safe to send again,
		// when the gateway says it keeps one; with no such word it is not sent again.
		{"write, bare unavailable, record kept", status.Error(codes.Unavailable, "no"), true, codes.Unavailable, func(ctx context.Context, c taskv1.TaskServiceClient) error {
			_, err := c.AddTask(ctx, &taskv1.AddTaskRequest{})
			return err
		}, 3, true},
		{"write, bare unavailable, no record advertised", status.Error(codes.Unavailable, "no"), false, codes.Unavailable, func(ctx context.Context, c taskv1.TaskServiceClient) error {
			_, err := c.AddTask(ctx, &taskv1.AddTaskRequest{})
			return err
		}, 1, true},
		{"read, unavailable", stillReadingErr(), false, codes.Unavailable, func(ctx context.Context, c taskv1.TaskServiceClient) error {
			_, err := c.ListTasks(ctx, &taskv1.ListTasksRequest{})
			return err
		}, 1, false},
		{"write, refused", status.Error(codes.PermissionDenied, "no"), true, codes.PermissionDenied, func(ctx context.Context, c taskv1.TaskServiceClient) error {
			_, err := c.AddTask(ctx, &taskv1.AddTaskRequest{})
			return err
		}, 1, true},
		{"write, in flight", status.Error(codes.Aborted, "no"), true, codes.Aborted, func(ctx context.Context, c taskv1.TaskServiceClient) error {
			_, err := c.AddTask(ctx, &taskv1.AddTaskRequest{})
			return err
		}, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := &recorder{reply: func(int) error { return tc.reply }, keeps: tc.keeps}
			addr := rec.serve(t)
			err := callGateway(t.Context(), Settings{}, addr, false, "", taskv1.NewTaskServiceClient, func(ctx context.Context, c taskv1.TaskServiceClient) error {
				return tc.call(ctx, c)
			})
			if status.Code(err) != tc.code {
				t.Errorf("err = %v, want code %v", err, tc.code)
			}
			if len(rec.calls) != tc.calls {
				t.Fatalf("%d calls, want %d", len(rec.calls), tc.calls)
			}
			keys := map[string]bool{}
			for _, md := range rec.calls {
				k := md.Get(protocol.HeaderIdempotencyKey)
				if tc.keyed && len(k) != 1 || !tc.keyed && len(k) != 0 {
					t.Fatalf("key header %v, keyed = %v", k, tc.keyed)
				}
				if len(k) == 1 {
					keys[k[0]] = true
				}
			}
			if tc.keyed && len(keys) != 1 {
				t.Errorf("the tries used %d different keys, want 1", len(keys))
			}
			if strings.HasPrefix(tc.name, "write, bare") {
				// The library's words name no CLI flag; the CLI adds its own hint on top.
				key, ok := clientidem.OutcomeKey(err)
				if !ok || key == "" || !strings.Contains(err.Error(), "may or may not have been applied") || strings.Contains(err.Error(), "--idempotency-key") {
					t.Errorf("library error %q (key %q, %v)", err, key, ok)
				}
				if hint := plain(err).Error(); !strings.Contains(hint, "--idempotency-key "+key) {
					t.Errorf("CLI hint %q lacks the key flag", hint)
				}
			}
			if tc.code == codes.Aborted && (err == nil || status.Convert(err).Message() != clientidem.StillRunning) {
				t.Errorf("in flight: %v", err)
			}
		})
	}
}

// Keys are 128 random bits: two calls never share one, and a key never shows the request.
func TestIdempotencyKeyIsRandom(t *testing.T) {
	a, b := clientidem.NewKey(), clientidem.NewKey()
	if a == b || len(a) != 32 || !keyrule.ValidKey(a) {
		t.Errorf("keys %q %q", a, b)
	}
}

// A connection that drops after the gateway took the write, before the answer came back,
// leaves the outcome unknown. The gateway keeps each key's record on disk (RFC 0049, chunk 2),
// so the CLI sends the write again with the same key, and the answer is the first one: the
// write is applied once and the second answer is marked replayed.
func TestIdempotencyRetryAfterDrop(t *testing.T) {
	noPause(t)
	addr, st := taskGateway(t)
	proxy, conns := gatewaytest.DropFirstAnswer(t, addr)
	const key = "drop-test-key-1"
	out, errOut, err := runCLI2(t, "", "--idempotency-key", key, "task", "--gateway", proxy, "add", "dropped once", "-o", "json")
	if err != nil {
		t.Fatalf("a lost answer was not retried: %v\n%s\n%s", err, out, errOut)
	}
	if c := conns.Load(); c < 2 {
		t.Errorf("%d connections, want a second one for the retry", c)
	}
	if n := taskCount(t, st); n != 1 {
		t.Errorf("%d tasks after a write whose answer was lost, want 1", n)
	}
	if !strings.Contains(errOut, clientidem.ReplayedLine) || !strings.Contains(out, `"replayed": true`) {
		t.Errorf("the retry was not shown as a replay:\n%s\n%s", out, errOut)
	}
}

// With --idempotency-key a command that makes several keyed writes sends the given key on
// the first and a key derived from it and the call's ordinal on the others, so the gateway
// does not refuse the second as a reused key, and a second run of the same command replays
// every write and applies none twice.
func TestIdempotencyKeyTwoWrites(t *testing.T) {
	addr, st := taskGateway(t)
	run := func() *clientidem.Notes {
		t.Helper()
		notes := &clientidem.Notes{Key: "two-writes-key"}
		ctx := clientidem.WithNotes(t.Context(), notes)
		err := callGateway(ctx, Settings{}, addr, true, "", taskv1.NewTaskServiceClient, func(ctx context.Context, c taskv1.TaskServiceClient) error {
			for _, title := range []string{"first", "second", "third"} {
				if _, err := c.AddTask(ctx, &taskv1.AddTaskRequest{Title: title}); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return notes
	}
	if run().WasReplayed() {
		t.Error("the first run was answered again")
	}
	if n := taskCount(t, st); n != 3 {
		t.Fatalf("%d tasks after three writes, want 3", n)
	}
	if !run().WasReplayed() {
		t.Error("the second run was not answered again")
	}
	if n := taskCount(t, st); n != 3 {
		t.Errorf("%d tasks after the same command ran twice, want 3", n)
	}
}

// A key derived for the nth write is valid, stable and different for each write, whatever
// the length of the key the person gave.
func TestIdempotencyDerivedKeys(t *testing.T) {
	for _, base := range []string{"k", strings.Repeat("k", protocol.MaxIdempotencyKey)} {
		var a, b []string
		for _, out := range []*[]string{&a, &b} {
			n := &clientidem.Notes{Key: base}
			for range 3 {
				*out = append(*out, n.NextKey())
			}
		}
		seen := map[string]bool{}
		for i, k := range a {
			if k != b[i] || !keyrule.ValidKey(k) || seen[k] {
				t.Errorf("key %d of %q: %q (again %q), valid %v, duplicate %v", i+1, base[:1], k, b[i], keyrule.ValidKey(k), seen[k])
			}
			seen[k] = true
		}
		if a[0] != base {
			t.Errorf("the first write sends %q, want the key as given", a[0])
		}
	}
}

// markReplayed adds one "replayed" field, and none when the answer has its own.
func TestMarkReplayed(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{`{"id":"t1"}`, `{"replayed":true,"id":"t1"}`},
		{`{}`, `{"replayed":true}`},
		{`{"id":"t1","replayed":false}`, `{"id":"t1","replayed":false}`},
		{`["a"]`, `["a"]`},
	} {
		var doc any
		if err := json.Unmarshal([]byte(tc.in), &doc); err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(markReplayed(nil, doc))
		var got, want any
		_ = json.Unmarshal(b, &got)
		_ = json.Unmarshal([]byte(tc.want), &want)
		if !reflect.DeepEqual(got, want) || strings.Count(string(b), `"replayed"`) > 1 {
			t.Errorf("%s: got %s, want %s", tc.in, b, tc.want)
		}
	}
}

// The write token goes where it went before the interceptor sent it, and nowhere else: a
// signed-in call to a gateway on loopback sends this machine's token (unless identity is
// on, which resolveWriteToken answers for), one to any other gateway sends none, the admin
// gateway call sends the admin token only when it is set, and an agent-style call with no
// token sends none.
func TestWriteTokenTiming(t *testing.T) {
	cfgWith := func(tok string) Settings {
		var s Settings
		s.Protocol.WriteToken = tok
		return s
	}
	for _, tc := range []struct {
		name   string
		cfg    Settings
		addr   string
		signIn bool
		own    string
		want   string
	}{
		{"signed in, loopback (agent, task, decide, query, tap)", cfgWith("tok"), "127.0.0.1:8088", true, "", "tok"},
		{"signed in, another host", cfgWith("tok"), "gateway.example.com:8088", true, "", ""},
		{"not signed in, loopback, no own token", cfgWith("tok"), "127.0.0.1:8088", false, "", ""},
		{"admin gateway with its token (p2p)", cfgWith("tok"), "127.0.0.1:9", false, "admin", "admin"},
		{"admin gateway, no token set", cfgWith(""), "127.0.0.1:9", false, "", ""},
	} {
		if got := callWriteToken(tc.cfg, tc.addr, tc.signIn, tc.own); got != tc.want {
			t.Errorf("%s: token %q, want %q", tc.name, got, tc.want)
		}
	}
	// And on the wire: the token is in the Ahto-Write header of a call, a read or a write.
	rec := &recorder{}
	addr := rec.serve(t)
	err := callGateway(t.Context(), cfgWith(""), addr, false, "wire-token", taskv1.NewTaskServiceClient, func(ctx context.Context, c taskv1.TaskServiceClient) error {
		_, _ = c.ListTasks(ctx, &taskv1.ListTasksRequest{})
		_, err := c.AddTask(ctx, &taskv1.AddTaskRequest{})
		return err
	})
	if err != nil || len(rec.calls) != 2 {
		t.Fatalf("%v, %d calls", err, len(rec.calls))
	}
	for _, md := range rec.calls {
		if got := md.Get(protocol.WriteHeader); len(got) != 1 || got[0] != "wire-token" {
			t.Errorf("Ahto-Write = %v", got)
		}
	}
	// With a signed-in loopback call the token the config holds reaches the gateway.
	rec2 := &recorder{}
	addr2 := rec2.serve(t)
	err = callGateway(t.Context(), cfgWith("cfg-token"), addr2, true, "", taskv1.NewTaskServiceClient, func(ctx context.Context, c taskv1.TaskServiceClient) error {
		_, err := c.AddTask(ctx, &taskv1.AddTaskRequest{})
		return err
	})
	if err != nil || len(rec2.calls) == 0 {
		t.Fatal(err)
	}
	if got := rec2.calls[len(rec2.calls)-1].Get(protocol.WriteHeader); len(got) != 1 || got[0] != "cfg-token" {
		t.Errorf("signed-in loopback: Ahto-Write = %v", got)
	}
}

// Neither the key nor the write token is ever printed, not even with --debug.
func TestIdempotencyNothingLogged(t *testing.T) {
	addr, _ := taskGateway(t)
	const key = "test-idem-key-0001"
	t.Setenv("AHTO_WRITE_TOKEN", "secret-token-0123456789")
	conf := "protocol:\n  write_token: secret-token-0123456789\n"
	for range 2 { // the second is a replay, which prints its line too
		out, errOut, err := runCLI2(t, conf, "--log-level", "trace", "--idempotency-key", key, "task", "--gateway", addr, "add", "quiet", "-o", "json")
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range []string{key, "secret-token-0123456789"} {
			if strings.Contains(out, s) || strings.Contains(errOut, s) {
				t.Errorf("%q is in the output:\n%s\n%s", s, out, errOut)
			}
		}
	}
}

// An older gateway (no stored record advertised, and it ignores the key) whose connection
// resets after it applied a write is not asked again: the write is applied once, the call ends
// Unavailable with the "may or may not" words. A gateway that keeps the record on disk is asked
// again with the same key and answers with the first result, so the write is still applied once
// and the call succeeds.
func TestIdempotencyRetryNeedsStoredRecord(t *testing.T) {
	noPause(t)
	for _, tc := range []struct {
		name  string
		keeps bool
		calls int32
		fails bool
	}{{"older gateway", false, 1, true}, {"gateway with a stored record", true, 2, false}} {
		t.Run(tc.name, func(t *testing.T) {
			stub := &gatewaytest.Stub{KeepsRecord: tc.keeps, Drops: 1}
			addr := stub.Serve(t)
			_, errOut, err := runCLI2(t, "", "--idempotency-key", "restart-key", "task", "--gateway", addr, "add", "once")
			if got := stub.Applies.Load(); got != 1 {
				t.Errorf("%d applies, want 1", got)
			}
			if got := stub.Calls.Load(); got != tc.calls {
				t.Errorf("%d calls, want %d", got, tc.calls)
			}
			if tc.fails != (err != nil) || tc.fails && !strings.Contains(err.Error(), "may or may not have been applied") {
				t.Errorf("err = %v, want failure %v\n%s", err, tc.fails, errOut)
			}
		})
	}
}
