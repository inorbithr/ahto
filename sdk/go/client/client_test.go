package client_test

import (
	"context"
	"os/exec"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"github.com/inorbithr/ahto/sdk/go/client"
	"github.com/inorbithr/ahto/src/protocol/clientidem"
	"github.com/inorbithr/ahto/src/protocol/gatewaytest"
	"github.com/inorbithr/ahto/src/task"
)

func count(t *testing.T, st *task.Store) int {
	t.Helper()
	r, err := st.ListTasks(t.Context(), &taskv1.ListTasksRequest{})
	if err != nil {
		t.Fatal(err)
	}
	return len(r.GetTasks())
}

func dial(t *testing.T, addr string) taskv1.TaskServiceClient {
	t.Helper()
	conn, err := client.Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return taskv1.NewTaskServiceClient(conn)
}

// A write sent twice with the caller's key is applied once, and the second answer is marked
// replayed; a write with no key of the caller's is applied each time; the same key for
// another request, and a key the gateway would refuse, are refused.
func TestWriteTwiceAppliedOnce(t *testing.T) {
	addr, st := gatewaytest.TaskGateway(t)
	tasks := dial(t, addr)
	send := func(key, title string) (*client.Call, error) {
		call, err := client.NewCall(key)
		if err != nil {
			return nil, err
		}
		_, err = tasks.AddTask(call.Context(t.Context()), &taskv1.AddTaskRequest{Title: title})
		return call, err
	}
	first, err := send("sdk-key-1", "one write")
	if err != nil || first.Replayed() {
		t.Fatalf("first send: %v, replayed %v", err, first.Replayed())
	}
	second, err := send("sdk-key-1", "one write")
	if err != nil || !second.Replayed() {
		t.Fatalf("second send: %v, replayed %v", err, second.Replayed())
	}
	if n := count(t, st); n != 1 {
		t.Errorf("%d tasks after one write sent twice, want 1", n)
	}
	for range 2 {
		if _, err := send("", "keyless"); err != nil {
			t.Fatal(err)
		}
	}
	if n := count(t, st); n != 3 {
		t.Errorf("%d tasks after two writes with no key, want 3", n)
	}
	if _, err := send("sdk-key-1", "another request"); err == nil {
		t.Error("a reused key for another request was taken")
	}
	if _, err := client.NewCall("bad\nkey"); err == nil {
		t.Error("a key the gateway refuses was taken before the call")
	}
}

// A connection that drops after the gateway took the write leaves the outcome unknown; the
// client sends it again with the same key and the write is applied once.
func TestRetryAfterDroppedConnection(t *testing.T) {
	addr, st := gatewaytest.TaskGateway(t)
	proxy, conns := gatewaytest.DropFirstAnswer(t, addr)
	tasks := dial(t, proxy)
	var md metadata.MD
	if _, err := tasks.AddTask(t.Context(), &taskv1.AddTaskRequest{Title: "dropped once"}, grpc.Header(&md)); err != nil {
		t.Fatalf("a lost answer was not retried: %v", err)
	}
	if conns.Load() < 2 {
		t.Errorf("%d connections, want a second one for the retry", conns.Load())
	}
	if n := count(t, st); n != 1 {
		t.Errorf("%d tasks after a write whose answer was lost, want 1", n)
	}
	if !client.Replayed(md) {
		t.Errorf("the retry's answer is not marked replayed: %v", md)
	}
}

// Against a gateway that does not advertise a stored record (older, or memory only) whose
// connection resets after it applied the write, the client does not send it again: one apply,
// one call, code Unavailable, a message that names no CLI flag, and the key in OutcomeKey. A
// gateway that advertises one is asked again with the same key and the answer is the first.
func TestRetryNeedsStoredRecord(t *testing.T) {
	old := clientidem.Retry
	clientidem.Retry.Sleep = func(time.Duration) {}
	t.Cleanup(func() { clientidem.Retry = old })
	older := &gatewaytest.Stub{Drops: 1}
	_, err := dial(t, older.Serve(t)).AddTask(t.Context(), &taskv1.AddTaskRequest{Title: "x"})
	key, ok := clientidem.OutcomeKey(err)
	if status.Code(err) != codes.Unavailable || !ok || key == "" || strings.Contains(err.Error(), "--") ||
		!strings.Contains(err.Error(), "may or may not have been applied") {
		t.Errorf("older gateway: %v (key %q, %v)", err, key, ok)
	}
	if older.Applies.Load() != 1 || older.Calls.Load() != 1 {
		t.Errorf("older gateway: %d applies in %d calls, want 1 and 1", older.Applies.Load(), older.Calls.Load())
	}
	newer := &gatewaytest.Stub{KeepsRecord: true, Drops: 1}
	var md metadata.MD
	if _, err := dial(t, newer.Serve(t)).AddTask(t.Context(), &taskv1.AddTaskRequest{Title: "x"}, grpc.Header(&md)); err != nil {
		t.Fatal(err)
	}
	if newer.Applies.Load() != 1 || newer.Calls.Load() != 2 || !client.Replayed(md) {
		t.Errorf("stored record: %d applies in %d calls, replayed %v; want 1, 2, true", newer.Applies.Load(), newer.Calls.Load(), client.Replayed(md))
	}
}

// Three tries that all end Unavailable keep the code Unavailable for the caller.
func TestExhaustedRetryStaysUnavailable(t *testing.T) {
	old := clientidem.Retry
	clientidem.Retry.Sleep = func(time.Duration) {}
	t.Cleanup(func() { clientidem.Retry = old })
	stub := &gatewaytest.Stub{KeepsRecord: true, Drops: 10}
	_, err := dial(t, stub.Serve(t)).AddTask(t.Context(), &taskv1.AddTaskRequest{Title: "x"})
	if status.Code(err) != codes.Unavailable || stub.Calls.Load() != 3 {
		t.Errorf("code %v after %d calls, want Unavailable after 3: %v", status.Code(err), stub.Calls.Load(), err)
	}
}

// A read sends no key and is not marked replayed.
func TestReadSendsNoKey(t *testing.T) {
	addr, _ := gatewaytest.TaskGateway(t)
	var seen []string
	conn, err := client.Dial(addr, client.WithDialOptions(grpc.WithChainUnaryInterceptor(
		func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
			md, _ := metadata.FromOutgoingContext(ctx)
			seen = append(seen, md.Get("Idempotency-Key")...)
			return invoker(ctx, method, req, reply, cc, opts...)
		})))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	tasks := taskv1.NewTaskServiceClient(conn)
	if _, err := tasks.ListTasks(t.Context(), &taskv1.ListTasksRequest{}); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 0 {
		t.Errorf("a read carried a key: %v", seen)
	}
}

// The SDK links the client code only: no gateway, no DuckDB, no Arrow.
func TestDepsStayLight(t *testing.T) {
	out, err := exec.CommandContext(t.Context(), "go", "list", "-deps", ".").Output()
	if err != nil {
		t.Fatalf("go list -deps failed (the test cannot check the imports): %v", err)
	}
	deps := strings.Fields(string(out))
	for _, d := range deps {
		for _, bad := range []string{"duckdb", "arrow-go", "graphql-go", "mochi-mqtt", "modelcontextprotocol"} {
			if strings.Contains(d, bad) {
				t.Errorf("sdk/go/client imports %s; keep it light", d)
			}
		}
		if strings.HasSuffix(d, "/ahto/src/protocol") {
			t.Errorf("sdk/go/client imports the gateway (%s)", d)
		}
	}
	if len(deps) > 450 {
		t.Errorf("%d dependencies (about 335 expected); a heavy import came back", len(deps))
	}
}
