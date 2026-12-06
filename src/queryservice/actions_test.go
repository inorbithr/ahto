package queryservice

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"

	"github.com/apache/arrow-go/v18/arrow/flight"
	"github.com/apache/arrow-go/v18/arrow/flight/flightsql"
	"github.com/apache/arrow-go/v18/arrow/memory"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/light"
)

// typedClient serves a service with token "t" on loopback and returns a Flight client.
func typedClient(t *testing.T) (*Service, flight.Client) {
	t.Helper()
	var s lake.Settings
	s.SetDefaults()
	s.Dir = t.TempDir()
	svc, err := New(t.Context(), Options{Lake: s, Token: "t"})
	if err != nil {
		t.Fatal(err)
	}
	lis, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- svc.Serve(ctx, lis) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("serve: %v", err)
		}
	})
	cl, err := flight.NewClientWithMiddleware(lis.Addr().String(), nil, nil, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cl.Close() })
	return svc, cl
}

func withToken(ctx context.Context, tok string) context.Context {
	return metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+tok)
}

func doAction(ctx context.Context, cl flight.Client, typ string) error {
	st, err := cl.DoAction(ctx, &flight.Action{Type: typ})
	if err != nil {
		return err
	}
	_, err = st.Recv()
	return err
}

// A wrong token is refused like a missing one, for a typed call and for ListActions.
func TestTypedWrongToken(t *testing.T) {
	_, cl := typedClient(t)
	ctx := withToken(t.Context(), "wrong")
	if err := doAction(ctx, cl, light.ActionPrefix+"ListRepositories"); status.Code(err) != codes.Unauthenticated {
		t.Errorf("wrong token on a typed call: %v", err)
	}
	st, err := cl.ListActions(ctx, &flight.Empty{})
	if err == nil {
		_, err = st.Recv()
	}
	if status.Code(err) != codes.Unauthenticated {
		t.Errorf("wrong token on ListActions: %v", err)
	}
}

// An rpc outside light.Typed is Unimplemented and the message holds only its name.
func TestTypedOutsideAllowList(t *testing.T) {
	_, cl := typedClient(t)
	err := doAction(withToken(t.Context(), "t"), cl, light.ActionPrefix+"AddRepository")
	if status.Code(err) != codes.Unimplemented {
		t.Fatalf("AddRepository: %v", err)
	}
	if m := status.Convert(err).Message(); m != `"AddRepository" is not a typed call of this service` {
		t.Errorf("message = %q", m)
	}
}

// An engine error that is not a client's mistake reaches the client masked, with no path.
func TestTypedInternalMasked(t *testing.T) {
	svc, _ := typedClient(t)
	for name, err := range map[string]error{
		"plain":  errors.New("open /var/lib/ahto/lake/x.parquet: permission denied"),
		"status": status.Error(codes.Internal, "open /var/lib/ahto/lake/x.parquet: permission denied"),
	} {
		_, got := svc.run(t.Context(), func(context.Context, func(any) error) (any, error) { return nil, err }, nil)
		if status.Code(got) != codes.Internal || strings.Contains(got.Error(), "/var/lib") {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// ListActions names the typed calls next to the Flight SQL ones.
func TestTypedListActions(t *testing.T) {
	_, cl := typedClient(t)
	st, err := cl.ListActions(withToken(t.Context(), "t"), &flight.Empty{})
	if err != nil {
		t.Fatal(err)
	}
	have := map[string]bool{}
	for {
		a, err := st.Recv()
		if err != nil {
			break
		}
		have[a.GetType()] = true
	}
	for _, n := range light.Typed {
		if !have[light.ActionPrefix+n] {
			t.Errorf("ListActions lacks %s%s", light.ActionPrefix, n)
		}
	}
	if len(have) <= len(light.Typed) {
		t.Errorf("ListActions lost the Flight SQL actions: %v", have)
	}
}

// A typed call takes a query slot and counts toward its peer's share, and is refused as a
// statement is when they are taken (#903): the same status and the same text.
func TestTypedTakesSlotAndPeerShare(t *testing.T) {
	svc, cl := typedClient(t)
	ctx := withToken(t.Context(), "t")
	typed := func() error { return doAction(ctx, cl, light.ActionPrefix+"ListRepositories") }
	sql := &flightsql.Client{Client: cl, Alloc: memory.DefaultAllocator}

	// Every slot taken: a statement and a typed call get the same refusal.
	for range cap(svc.slots) {
		svc.slots <- struct{}{}
	}
	_, want := sql.Execute(ctx, "SELECT 1")
	if status.Code(want) != codes.ResourceExhausted {
		t.Fatalf("statement with every slot taken: %v", want)
	}
	if err := typed(); status.Code(err) != codes.ResourceExhausted || status.Convert(err).Message() != status.Convert(want).Message() {
		t.Errorf("typed call with every slot taken: %v, want %v", err, want)
	}
	for range cap(svc.slots) {
		<-svc.slots
	}

	// A peer at its share: refused with the text a statement gets when its peer waits too
	// many (keep).
	svc.pmu.Lock()
	svc.parked["127.0.0.1"] = svc.parkCap
	svc.pmu.Unlock()
	_, wantPeer := svc.keep("127.0.0.1", &pending{})
	if status.Code(wantPeer) != codes.ResourceExhausted {
		t.Fatalf("keep of a full peer: %v", wantPeer)
	}
	if err := typed(); status.Code(err) != codes.ResourceExhausted || status.Convert(err).Message() != status.Convert(wantPeer).Message() {
		t.Errorf("typed call of a full peer: %v, want %v", err, wantPeer)
	}
	if len(svc.slots) != 0 {
		t.Errorf("a refused typed call kept %d slots", len(svc.slots))
	}
	svc.pmu.Lock()
	svc.parked = map[string]int{}
	svc.pmu.Unlock()

	// A call that is let in gives both back, whatever it answers.
	_ = typed()
	svc.pmu.Lock()
	parked := len(svc.parked)
	svc.pmu.Unlock()
	if len(svc.slots) != 0 || parked != 0 {
		t.Errorf("after a typed call: %d slots, %d peers parked", len(svc.slots), parked)
	}
}

// The SQL path and the typed calls read through one lake engine (#901): the workers of
// the service are the source server's, and Close ends them with it.
func TestOneEngine(t *testing.T) {
	svc, _ := typedClient(t)
	if svc.workers != svc.src.Workers() {
		t.Error("the SQL path runs on a pool of its own, not the source server's")
	}
}
