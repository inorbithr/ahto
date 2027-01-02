package protocol

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"go.yaml.in/yaml/v4"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/inorbithr/ahto/src/protocol/record"
	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// spyTable wraps a table to count prunes and to fail a settle on demand.
type spyTable struct {
	record.Table
	prunes     atomic.Int32
	settleFail atomic.Bool
}

func (s *spyTable) Prune(ctx context.Context, answers, keys time.Time, epoch string) error {
	s.prunes.Add(1)
	return s.Table.Prune(ctx, answers, keys, epoch)
}

func (s *spyTable) Settle(ctx context.Context, scope string, answer []byte, keep bool, at time.Time) (bool, error) {
	if err := ctx.Err(); err != nil { // a table that honours its context, as the stored one does
		return false, err
	}
	if s.settleFail.Load() {
		return false, errors.New("the table is gone")
	}
	return s.Table.Settle(ctx, scope, answer, keep, at)
}

func spied(t *testing.T, kind string) *spyTable {
	t.Helper()
	var tbl record.Table = record.NewMemory()
	if kind == "duck" {
		tbl = stored(t, recordPath(t))
	}
	return &spyTable{Table: tbl}
}

// oldRow plants a pending row of another process for the key, as a crash leaves it, and
// returns the claim call that finds it.
func oldRow(t *testing.T, g *Gateway, key string) func() (*idemClaim, proto.Message, error) {
	t.Helper()
	rpc := mustRpc(t, g)
	call := func() (*idemClaim, proto.Message, error) {
		return g.claim(t.Context(), g.identity(), &visit{client: "c", key: key}, SurfaceREST, "", "", rpc, sayMsg(rpc, "a"))
	}
	c, _, err := call()
	if c == nil || err != nil {
		t.Fatalf("first claim: %v", err)
	}
	row, ok, err := g.rec.tbl.Get(t.Context(), c.scope)
	if !ok || err != nil {
		t.Fatalf("row: %v", err)
	}
	row.Epoch = "an-older-process"
	if err := g.rec.tbl.Delete(t.Context(), c.scope); err != nil {
		t.Fatal(err)
	}
	if err := g.rec.tbl.Insert(t.Context(), row); err != nil {
		t.Fatal(err)
	}
	return call
}

// Two retries of a row an old process left pending: exactly one reclaims it and runs the
// write; the other gets Aborted. A retry that arrives while the reclaimed call runs is
// Aborted too. Both tables.
func TestRecordReclaimOnce(t *testing.T) {
	for _, kind := range tables {
		t.Run(kind, func(t *testing.T) {
			var arrived atomic.Int32
			both := make(chan struct{})
			s := Settings{}
			s.Limits.Idempotency.SettleWindow = time.Nanosecond
			g, _ := serveWith(t, s, tableOptions(t, kind, Options{
				Local: []Local{echo(t, "echo")},
				Outcome: func(context.Context, *transcode.Rpc, proto.Message) (Outcome, proto.Message) {
					if arrived.Add(1) == 2 {
						close(both)
					}
					<-both // both retries have asked the service before either reclaims
					return OutcomeNotHappened, nil
				},
			}))
			retry := oldRow(t, g, "k")
			time.Sleep(time.Millisecond)
			var writes atomic.Int32
			var wg sync.WaitGroup
			codesGot := make([]codes.Code, 2)
			claims := make([]*idemClaim, 2)
			for i := range 2 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					c, _, err := retry()
					if c != nil {
						writes.Add(1)
					}
					claims[i], codesGot[i] = c, status.Code(err)
				}()
			}
			wg.Wait()
			if writes.Load() != 1 {
				t.Fatalf("%d retries ran the write, want 1 (codes %v)", writes.Load(), codesGot)
			}
			if codesGot[0]+codesGot[1] != codes.Aborted || codesGot[0] == codesGot[1] { // one OK (0), one Aborted
				t.Errorf("the loser must be Aborted: %v", codesGot)
			}
			// The reclaimed call still runs: a third retry is Aborted, and no second reclaim.
			if c, _, err := retry(); c != nil || status.Code(err) != codes.Aborted {
				t.Errorf("a retry while the reclaimed call runs: %v %v", c, err)
			}
			if won, err := g.rec.reclaim(t.Context(), mustClaimed(claims).scope); err != nil || won {
				t.Errorf("a row this process holds was reclaimed again: %v %v", won, err)
			}
		})
	}
}

func mustClaimed(cs []*idemClaim) *idemClaim {
	for _, c := range cs {
		if c != nil {
			return c
		}
	}
	return nil
}

// A full record prunes at most once a minute: a burst of refused calls prunes once.
func TestRecordFullPrunesOncePerMinute(t *testing.T) {
	for _, kind := range tables {
		t.Run(kind, func(t *testing.T) {
			spy := spied(t, kind)
			g, _ := serveWith(t, Settings{}, Options{Local: []Local{echo(t, "echo")}, Records: spy})
			rpc := mustRpc(t, g)
			tune(g, func(s *Idempotency) { s.MaxKeys, s.MaxKeysPerCaller = 2, 2 })
			deadline := time.Now().Add(5 * time.Second)
			for spy.prunes.Load() < 1 && time.Now().Before(deadline) { // the prune at start
				time.Sleep(time.Millisecond)
			}
			now := time.Now()
			var mu sync.Mutex
			g.rec.mu.Lock()
			g.rec.clock = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
			g.rec.mu.Unlock()
			claim := func(key string) (*idemClaim, error) {
				c, _, err := g.claim(t.Context(), g.identity(), &visit{client: "c", key: key}, SurfaceREST, "", "", rpc, sayMsg(rpc, "a"))
				return c, err
			}
			for _, k := range []string{"a", "b"} {
				c, err := claim(k)
				if c == nil || err != nil {
					t.Fatalf("claim %s: %v", k, err)
				}
				c.finish(sayMsg(rpc, "echo: a"))
			}
			base := spy.prunes.Load()
			for i := range 20 {
				if c, err := claim("n" + string(rune('a'+i))); c != nil || status.Code(err) != codes.ResourceExhausted {
					t.Fatalf("a new key at the cap: %v %v", c, err)
				}
			}
			if n := spy.prunes.Load() - base; n != 1 {
				t.Errorf("a burst of 20 refused calls pruned %d times, want 1", n)
			}
			mu.Lock()
			now = now.Add(61 * time.Second)
			mu.Unlock()
			if _, err := claim("later"); status.Code(err) != codes.ResourceExhausted {
				t.Fatalf("later: %v", err)
			}
			if n := spy.prunes.Load() - base; n != 2 {
				t.Errorf("a minute later the prune ran %d times in all, want 2", n)
			}
		})
	}
}

// With key_ttl forever a full record never clears: the message says so and names max_keys,
// and the gateway warns at start.
func TestRecordFullForever(t *testing.T) {
	var buf strings.Builder
	var mu sync.Mutex
	w := zerolog.SyncWriter(writerFunc(func(p []byte) (int, error) { mu.Lock(); defer mu.Unlock(); return buf.Write(p) }))
	s := Settings{}
	s.Limits.Idempotency.KeyTTL = Forever
	g, err := New(t.Context(), s, Options{Local: []Local{echo(t, "echo")}, Version: "test", Environment: "development", Logger: zerolog.New(w)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	mu.Lock()
	logged := buf.String()
	mu.Unlock()
	if !strings.Contains(logged, "key_ttl is forever") || !strings.Contains(logged, "max_keys") {
		t.Errorf("no start-up warning for key_ttl forever: %q", logged)
	}
	rpc := mustRpc(t, g)
	tune(g, func(s *Idempotency) { s.MaxKeys, s.MaxKeysPerCaller = 1, 1 })
	c, _, _ := g.claim(t.Context(), g.identity(), &visit{client: "c", key: "a"}, SurfaceREST, "", "", rpc, sayMsg(rpc, "a"))
	c.finish(sayMsg(rpc, "echo: a"))
	_, _, err = g.claim(t.Context(), g.identity(), &visit{client: "c", key: "b"}, SurfaceREST, "", "", rpc, sayMsg(rpc, "a"))
	if status.Code(err) != codes.ResourceExhausted || !strings.Contains(err.Error(), "never clears") || !strings.Contains(err.Error(), "max_keys") || strings.Contains(err.Error(), "age out") {
		t.Errorf("full record, key_ttl forever: %v", err)
	}
	tune(g, func(s *Idempotency) { s.MaxKeys = 10 })
	_, _, err = g.claim(t.Context(), g.identity(), &visit{client: "c", key: "b"}, SurfaceREST, "", "", rpc, sayMsg(rpc, "a"))
	if status.Code(err) != codes.ResourceExhausted || !strings.Contains(err.Error(), "never clears") || !strings.Contains(err.Error(), "max_keys_per_caller") {
		t.Errorf("full share, key_ttl forever: %v", err)
	}
}

// A settle that fails (a table error, or the gateway's context ended right after the row was
// inserted) leaves the row pending under this epoch: it is marked lost, so a repeat is
// operation_outcome_unknown and not Aborted for ever.
func TestRecordFinishLosesRowOnSettleError(t *testing.T) {
	for _, kind := range tables {
		for _, how := range []string{"table error", "context ended"} {
			t.Run(kind+"/"+how, func(t *testing.T) {
				spy := spied(t, kind)
				g, _ := serveWith(t, Settings{}, Options{Local: []Local{echo(t, "echo")}, Records: spy})
				rpc := mustRpc(t, g)
				call := func() (*idemClaim, proto.Message, error) {
					return g.claim(t.Context(), g.identity(), &visit{client: "c", key: "k"}, SurfaceREST, "", "", rpc, sayMsg(rpc, "a"))
				}
				c, _, err := call()
				if c == nil || err != nil {
					t.Fatalf("claim: %v", err)
				}
				if how == "table error" {
					spy.settleFail.Store(true)
				} else {
					g.cancel()
				}
				c.finish(sayMsg(rpc, "echo: a"))
				if c2, _, err := call(); c2 != nil || reasonOf(err) != ReasonOperationOutcomeUnknown {
					t.Errorf("a repeat after the failed settle: %v %v", c2, err)
				}
			})
		}
	}
}

// A call that failed before anything reached the backend frees its key (drop), where a call
// that may have reached it keeps the key (lose).
func TestRecordUnsentCallFreesKey(t *testing.T) {
	for _, kind := range tables {
		t.Run(kind, func(t *testing.T) {
			var runs atomic.Int32
			g, url := serveWith(t, Settings{}, tableOptions(t, kind, Options{Local: []Local{echoCounting(t, "echo", &runs)}}))
			// Make the backend a remote one whose connection is closed: NewStream fails.
			conn, err := grpc.NewClient("passthrough:///gone", grpc.WithTransportCredentials(insecure.NewCredentials()))
			if err != nil {
				t.Fatal(err)
			}
			_ = conn.Close()
			for _, b := range g.backends {
				b.unary, b.conn = nil, conn
			}
			for range 2 {
				code, _, body := say(t, url, "k", "a")
				if code == http.StatusOK || strings.Contains(body, ReasonOperationOutcomeUnknown) {
					t.Errorf("a call that never reached the backend: %d %s", code, body)
				}
			}
			if st, _ := g.RecordStats(t.Context()); st.Rows != 0 || runs.Load() != 0 {
				t.Errorf("rows=%d runs=%d, want the key dropped and no run", st.Rows, runs.Load())
			}
		})
	}
}

// key_ttl below ttl is refused when the settings are loaded and checked, which is what
// New does; the gateway does not start.
func TestIdempotencyKeyTTLBelowTTLRefusedAtLoad(t *testing.T) {
	var s Settings
	if err := yaml.Unmarshal([]byte("limits:\n  idempotency:\n    ttl: 48h\n    key_ttl: 24h\n"), &s); err != nil {
		t.Fatal(err)
	}
	s.SetDefaults()
	if err := s.Validate(); err == nil || !strings.Contains(err.Error(), "key_ttl must be at least ttl") {
		t.Errorf("Validate: %v", err)
	}
	if g, err := New(t.Context(), s, Options{Version: "test", Environment: "development", Logger: zerolog.Nop()}); err == nil {
		g.Close()
		t.Error("New accepted key_ttl below ttl")
	}
}
