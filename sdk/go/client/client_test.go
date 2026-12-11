package client_test

import (
	"context"
	"os/exec"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"

	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"github.com/inorbithr/ahto/sdk/go/client"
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
		t.Skipf("go list unavailable: %v", err)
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
