package protocol

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/protocol/keyrule"
	"github.com/inorbithr/ahto/src/protocol/record"
	"github.com/inorbithr/ahto/src/protocol/record/duck"
	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// The stored request record (atlas/rfc/0049, A2, chunk 2): the record survives a restart, a
// crash between the change and the record is never a second apply, a repeat is scoped by
// the write token, and an excluded rpc has no row.

// recordGateway starts a gateway on a record file and returns it with its REST address.
// The caller closes it to simulate a stop.
func recordGateway(t *testing.T, path string, settle time.Duration, o Options, runs *atomic.Int32) (*Gateway, string) {
	t.Helper()
	s := Settings{}
	s.Limits.Idempotency.SettleWindow = settle
	o.Records = stored(t, path)
	o.Local = []Local{echoCounting(t, "echo", runs)}
	o.Version, o.Environment, o.Logger = "test", "development", zerolog.Nop()
	g, err := New(t.Context(), s, o)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(g.Router())
	t.Cleanup(func() { srv.Close(); g.Close() })
	return g, srv.URL
}

// stored opens the DuckDB table of the record at path; "" is the in-memory table (nil).
func stored(t *testing.T, path string) record.Table {
	t.Helper()
	if path == "" {
		return nil
	}
	tbl, err := duck.Open(t.Context(), path, duckdb.StoreLimits{})
	if err != nil {
		t.Fatal(err)
	}
	return tbl
}

// tables are the two implementations of the record: the same rules run over both.
var tables = []string{"memory", "duck"}

// tableOptions gives Options the table of a kind.
func tableOptions(t *testing.T, kind string, o Options) Options {
	t.Helper()
	if kind == "duck" {
		o.Records = stored(t, recordPath(t))
	}
	return o
}

// recordPath is a record file in a folder of its own: the file is private, so is its folder.
func recordPath(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "protocol")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "requests.duckdb")
}

func say(t *testing.T, url, key, text string, extra ...string) (int, http.Header, string) {
	t.Helper()
	return send(t, "POST", url+"/v1/echo/say", `{"text":"`+text+`"}`, append([]string{HeaderIdempotencyKey, key}, extra...)...)
}

func sayMsg(rpc *transcode.Rpc, text string) *dynamicpb.Message {
	d := rpc.Method.Input()
	m := dynamicpb.NewMessage(d)
	m.Set(d.Fields().ByName("text"), protoreflect.ValueOfString(text))
	return m
}

// A repeat after a restart gets the first answer, and the service runs once. This is the
// case the CLI's retry could not cover while the record was in memory.
func TestRecordReplayAfterRestart(t *testing.T) {
	path := recordPath(t)
	var runs atomic.Int32
	a, url := recordGateway(t, path, 0, Options{}, &runs)
	code, h, first := say(t, url, "k1", "a")
	if code != 200 || h.Get(HeaderIdempotencyReplayed) != "" || runs.Load() != 1 {
		t.Fatalf("first: %d %v %s runs=%d", code, h, first, runs.Load())
	}
	epochA := a.rec.epoch
	a.Close() // the process ends

	b, url := recordGateway(t, path, time.Nanosecond, Options{}, &runs)
	if b.rec.epoch == epochA || len(b.rec.epoch) != 32 {
		t.Errorf("boot epochs: %q then %q", epochA, b.rec.epoch)
	}
	code, h, again := say(t, url, "k1", "a")
	if code != 200 || h.Get(HeaderIdempotencyReplayed) != "true" || again != first || runs.Load() != 1 {
		t.Errorf("after the restart: %d %v %s runs=%d, want the first answer %s", code, h, again, runs.Load(), first)
	}
	if code, _, body := say(t, url, "k1", "other"); code != 400 || !strings.Contains(body, "another request") {
		t.Errorf("another request under the key after a restart: %d %s", code, body)
	}
	st, err := b.RecordStats(t.Context())
	if err != nil || st.Rows != 1 || st.AnswerBytes == 0 {
		t.Errorf("stats: %+v %v", st, err)
	}
}

// crashed leaves a row pending in a file, as a process that stopped after the change and
// before the record: the claim is written, the service ran once, the answer never settled.
func crashed(t *testing.T, path string, runs *atomic.Int32) {
	t.Helper()
	a, _ := recordGateway(t, path, 0, Options{}, runs)
	rpc, _ := a.Lookup("echo.Say")
	c, _, err := a.claim(t.Context(), a.identity(), &visit{key: "k"}, SurfaceREST, "", "", rpc, sayMsg(rpc, "a"))
	if c == nil || err != nil {
		t.Fatalf("claim: %v %v", c, err)
	}
	runs.Add(1) // the change was applied
	a.Close()   // and the process died before finish
}

// A pending row of an older process is answered by the restart rule: in progress inside
// the settle window, then what the service says, else operation_outcome_unknown. The
// service is never run a second time on its own.
func TestRecordCrashRule(t *testing.T) {
	retry := func(g *Gateway) (*idemClaim, proto.Message, error) {
		rpc, _ := g.Lookup("echo.Say")
		return g.claim(t.Context(), g.identity(), &visit{key: "k"}, SurfaceREST, "", "", rpc, sayMsg(rpc, "a"))
	}
	t.Run("inside the settle window", func(t *testing.T) {
		var runs atomic.Int32
		path := recordPath(t)
		crashed(t, path, &runs)
		g, _ := recordGateway(t, path, time.Hour, Options{}, &runs)
		if c, _, err := retry(g); c != nil || status.Code(err) != codes.Aborted {
			t.Errorf("inside the window: %v %v", c, err)
		}
	})
	t.Run("the service cannot tell", func(t *testing.T) {
		var runs atomic.Int32
		path := recordPath(t)
		crashed(t, path, &runs)
		g, url := recordGateway(t, path, time.Nanosecond, Options{}, &runs)
		time.Sleep(time.Millisecond)
		c, _, err := retry(g)
		if c != nil || reasonOf(err) != ReasonOperationOutcomeUnknown || status.Code(err) != codes.FailedPrecondition {
			t.Errorf("after the window: %v %v", c, err)
		}
		// Over REST too, and the same key keeps answering it: a blind retry cannot apply twice.
		for range 2 {
			if code, _, body := say(t, url, "k", "a"); code == 200 && runs.Load() != 1 {
				t.Errorf("applied again: %d %s runs=%d", code, body, runs.Load())
			}
		}
		if runs.Load() != 1 {
			t.Errorf("the service ran %d times", runs.Load())
		}
	})
	t.Run("the service says it happened", func(t *testing.T) {
		var runs atomic.Int32
		path := recordPath(t)
		crashed(t, path, &runs)
		g, _ := recordGateway(t, path, time.Nanosecond, Options{Outcome: func(_ context.Context, rpc *transcode.Rpc, _ proto.Message) (Outcome, proto.Message) {
			return OutcomeHappened, sayMsg(rpc, "echo: a")
		}}, &runs)
		time.Sleep(time.Millisecond)
		c, out, err := retry(g)
		if c != nil || err != nil || out == nil {
			t.Fatalf("happened: %v %v %v", c, out, err)
		}
		if _, again, err := retry(g); err != nil || again == nil {
			t.Errorf("the row is done: the answer replays: %v %v", again, err)
		}
		if runs.Load() != 1 {
			t.Errorf("the service ran %d times", runs.Load())
		}
	})
	t.Run("the service says it did not", func(t *testing.T) {
		var runs atomic.Int32
		path := recordPath(t)
		crashed(t, path, &runs)
		g, _ := recordGateway(t, path, time.Nanosecond, Options{Outcome: func(context.Context, *transcode.Rpc, proto.Message) (Outcome, proto.Message) {
			return OutcomeNotHappened, nil
		}}, &runs)
		time.Sleep(time.Millisecond)
		c, _, err := retry(g)
		if c == nil || err != nil {
			t.Fatalf("not happened: the retry runs as new: %v %v", c, err)
		}
		if _, _, err := retry(g); status.Code(err) != codes.Aborted {
			t.Errorf("the new run is pending under this epoch: %v", err)
		}
		c.finish(sayMsg(mustRpc(t, g), "echo: a"))
		if _, out, err := retry(g); err != nil || out == nil {
			t.Errorf("after it finished: %v %v", out, err)
		}
	})
}

func mustRpc(t *testing.T, g *Gateway) *transcode.Rpc {
	t.Helper()
	rpc, ok := g.Lookup("echo.Say")
	if !ok {
		t.Fatal("echo.Say not found")
	}
	return rpc
}

// With sign-in off the scope holds a keyed hash of the write token: callers behind one
// address with different tokens do not see each other's answers; the same token does.
func TestRecordScopeHoldsWriteToken(t *testing.T) {
	for _, kind := range tables {
		t.Run(kind, func(t *testing.T) {
			var runs atomic.Int32
			_, url := serveWith(t, Settings{}, tableOptions(t, kind, Options{Local: []Local{echoCounting(t, "echo", &runs)}}))
			_, h, one := say(t, url, "k", "a", WriteHeader, "token-one")
			if h.Get(HeaderIdempotencyReplayed) != "" {
				t.Fatal("first call replayed")
			}
			_, h, other := say(t, url, "k", "a", WriteHeader, "token-two")
			if h.Get(HeaderIdempotencyReplayed) != "" || runs.Load() != 2 {
				t.Errorf("another token got the first token's answer: %v runs=%d (%s %s)", h, runs.Load(), one, other)
			}
			if _, h, _ := say(t, url, "k", "a", WriteHeader, "token-one"); h.Get(HeaderIdempotencyReplayed) != "true" || runs.Load() != 2 {
				t.Errorf("the same token: %v runs=%d", h, runs.Load())
			}
		})
	}
}

// Without a stored table the record is in memory: a restart loses it, and the docs say so.
func TestRecordInMemoryIsLostOnRestart(t *testing.T) {
	var runs atomic.Int32
	a, url := recordGateway(t, "", 0, Options{}, &runs)
	say(t, url, "k", "a")
	a.Close()
	_, url = recordGateway(t, "", 0, Options{}, &runs)
	if _, h, _ := say(t, url, "k", "a"); h.Get(HeaderIdempotencyReplayed) != "" || runs.Load() != 2 {
		t.Errorf("an in-memory record survived a restart: %v runs=%d", h, runs.Load())
	}
}

// No rpc that keyrule.Rpc excludes can have a row: the one function that writes one refuses it.
func TestRecordNeverStoresExcludedRPCs(t *testing.T) {
	for _, kind := range tables {
		t.Run(kind, func(t *testing.T) {
			g, _ := serveWith(t, Settings{}, tableOptions(t, kind, Options{Local: []Local{echo(t, "echo")}}))
			var excluded, kept int
			for _, rpc := range g.Rpcs() {
				scope := g.rec.scope("c", "", "", rpc.FullMethod())
				_, _, err := g.rec.claim(t.Context(), scope, "who", rpc, []byte("x"))
				if keyrule.Rpc(rpc) != (err == nil) {
					t.Errorf("%s: keyed=%v, claim error %v", rpc.FullMethod(), keyrule.Rpc(rpc), err)
				}
				if keyrule.Rpc(rpc) {
					kept++
					continue
				}
				excluded++
				if _, found, err := g.rec.tbl.Get(t.Context(), scope); found || err != nil {
					t.Errorf("%s has a row: %v", rpc.FullMethod(), err)
				}
			}
			if excluded == 0 || kept == 0 {
				t.Errorf("the catalog has %d excluded and %d keyed rpcs: the test proves nothing", excluded, kept)
			}
		})
	}
}

// prune clears answers past ttl and rows past key_ttl; pending rows are not touched by ttl.
func TestRecordPrune(t *testing.T) {
	for _, kind := range tables {
		t.Run(kind, func(t *testing.T) {
			g, _ := serveWith(t, Settings{}, tableOptions(t, kind, Options{Local: []Local{echo(t, "echo")}}))
			rpc := mustRpc(t, g)
			claim := func(key string) *idemClaim {
				c, _, err := g.claim(t.Context(), g.identity(), &visit{client: "c", key: key}, SurfaceREST, "", "", rpc, sayMsg(rpc, "a"))
				if c == nil || err != nil {
					t.Fatalf("claim %s: %v %v", key, c, err)
				}
				return c
			}
			claim("done").finish(sayMsg(rpc, "echo: a"))
			claim("running")
			tune(g, func(s *Idempotency) { s.TTL, s.KeyTTL = Keep(time.Millisecond), Keep(time.Hour) })
			time.Sleep(5 * time.Millisecond)
			if err := g.rec.prune(t.Context()); err != nil {
				t.Fatal(err)
			}
			if st, _ := g.RecordStats(t.Context()); st.Rows != 2 || st.AnswerBytes != 0 {
				t.Errorf("after ttl: %+v", st)
			}
			tune(g, func(s *Idempotency) { s.KeyTTL = Keep(time.Millisecond) })
			if err := g.rec.prune(t.Context()); err != nil {
				t.Fatal(err)
			}
			if st, _ := g.RecordStats(t.Context()); st.Rows != 1 { // the call this process still runs stays
				t.Errorf("after key_ttl: %+v", st)
			}
		})
	}
}

// A call that ends and may have applied its change (a deadline, Internal) keeps its row: a
// repeat is operation_outcome_unknown and the service never runs a second time. A refusal
// the service makes before it acts drops the key, so the retry runs.
func TestRecordKeepsKeyOfCallWithUnknownOutcome(t *testing.T) {
	for _, kind := range tables {
		for _, text := range []string{"slow", "internal"} {
			t.Run(kind+"/"+text, func(t *testing.T) {
				var runs atomic.Int32
				l := echoCounting(t, "echo", &runs)
				l.Timeout = 100 * time.Millisecond
				g, url := serveWith(t, Settings{}, tableOptions(t, kind, Options{Local: []Local{l}}))
				if code, _, body := say(t, url, "k", text); code < 500 || runs.Load() != 1 {
					t.Fatalf("first call: %d %s runs=%d", code, body, runs.Load())
				}
				for range 2 {
					code, _, body := say(t, url, "k", text)
					if code != http.StatusBadRequest || !strings.Contains(body, ReasonOperationOutcomeUnknown) || runs.Load() != 1 {
						t.Errorf("repeat: %d %s runs=%d, want operation_outcome_unknown and one run", code, body, runs.Load())
					}
				}
				if st, _ := g.RecordStats(t.Context()); st.Rows != 1 {
					t.Errorf("rows = %d, want the kept one", st.Rows)
				}
			})
		}
		t.Run(kind+"/refused", func(t *testing.T) {
			var runs atomic.Int32
			_, url := serveWith(t, Settings{}, tableOptions(t, kind, Options{Local: []Local{echoCounting(t, "echo", &runs)}}))
			for range 2 { // the service refused before it acted: the key is free again
				if code, _, body := say(t, url, "k", "fail"); code != http.StatusBadRequest || strings.Contains(body, ReasonOperationOutcomeUnknown) {
					t.Errorf("refused call: %d %s", code, body)
				}
			}
			if code, _, _ := say(t, url, "k", "fail"); code == http.StatusConflict {
				t.Error("the key of a refused call stayed in progress")
			}
		})
	}
}

func TestRefusedBeforeEffect(t *testing.T) {
	retry, _ := status.New(codes.Unavailable, "reading").WithDetails(&errdetails.RetryInfo{})
	for name, tc := range map[string]struct {
		err  error
		want bool
	}{
		"nil (never read to the end)": {nil, false},
		"deadline":                    {status.Error(codes.DeadlineExceeded, ""), false},
		"canceled":                    {status.Error(codes.Canceled, ""), false},
		"unavailable":                 {status.Error(codes.Unavailable, ""), false},
		"internal":                    {status.Error(codes.Internal, ""), false},
		"unknown":                     {status.Error(codes.Unknown, ""), false},
		"aborted":                     {status.Error(codes.Aborted, ""), false},
		"not a status":                {errors.New("x"), false},
		"invalid argument":            {status.Error(codes.InvalidArgument, ""), true},
		"not found":                   {status.Error(codes.NotFound, ""), true},
		"permission denied":           {status.Error(codes.PermissionDenied, ""), true},
		"failed precondition":         {status.Error(codes.FailedPrecondition, ""), true},
		"unauthenticated":             {status.Error(codes.Unauthenticated, ""), true},
		"resource exhausted":          {status.Error(codes.ResourceExhausted, ""), true},
		"unavailable with RetryInfo":  {retry.Err(), true},
	} {
		if got := refusedBeforeEffect(tc.err); got != tc.want {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
}

// At the row cap a new key is refused with ResourceExhausted and no row is evicted: a key
// inside key_ttl is the fact that stops a second apply. Rows past key_ttl make room.
func TestRecordFullRefusesNewKeys(t *testing.T) {
	for _, kind := range tables {
		t.Run(kind, func(t *testing.T) {
			g, _ := serveWith(t, Settings{}, tableOptions(t, kind, Options{Local: []Local{echo(t, "echo")}}))
			rpc := mustRpc(t, g)
			tune(g, func(s *Idempotency) { s.MaxKeys, s.MaxKeysPerCaller = 3, 3 })
			claim := func(key string) (*idemClaim, proto.Message, error) {
				return g.claim(t.Context(), g.identity(), &visit{client: "c", key: key}, SurfaceREST, "", "", rpc, sayMsg(rpc, "a"))
			}
			for _, k := range []string{"a", "b", "c"} {
				c, _, err := claim(k)
				if c == nil || err != nil {
					t.Fatalf("claim %s: %v", k, err)
				}
				c.finish(sayMsg(rpc, "echo: a"))
			}
			if c, _, err := claim("d"); c != nil || status.Code(err) != codes.ResourceExhausted {
				t.Fatalf("a new key at the cap: %v %v", c, err)
			}
			for _, k := range []string{"a", "b", "c"} { // nothing was evicted
				if c, out, err := claim(k); c != nil || out == nil || err != nil {
					t.Errorf("key %s after the refusal: %v %v %v", k, c, out, err)
				}
			}
			if st, _ := g.RecordStats(t.Context()); st.Rows != 3 || st.AnswerBytes == 0 {
				t.Errorf("stats: %+v", st)
			}
			tune(g, func(s *Idempotency) { s.TTL, s.KeyTTL = Keep(time.Millisecond), Keep(time.Millisecond) })
			time.Sleep(5 * time.Millisecond)
			g.rec.mu.Lock() // the refusal above pruned: a full record prunes once a minute
			g.rec.clock = func() time.Time { return time.Now().Add(2 * pruneFullEvery) }
			g.rec.mu.Unlock()
			if c, _, err := claim("d"); c == nil || err != nil {
				t.Errorf("a new key once the old ones passed key_ttl: %v", err)
			}
			if st, _ := g.RecordStats(t.Context()); st.Rows != 1 || st.AnswerBytes != 0 {
				t.Errorf("stats after the prune: %+v", st)
			}
		})
	}
}

// Two calls with one key at once: the service runs once; the other call replays the answer
// or is told the first is still running (409).
func TestRecordConcurrentSameKey(t *testing.T) {
	for _, kind := range tables {
		t.Run(kind, func(t *testing.T) {
			var runs atomic.Int32
			_, url := serveWith(t, Settings{}, tableOptions(t, kind, Options{Local: []Local{echoCounting(t, "echo", &runs)}}))
			start := make(chan struct{})
			got := make([]int, 2)
			var wg sync.WaitGroup
			for i := range got {
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					got[i], _, _ = say(t, url, "same", "a")
				}()
			}
			close(start)
			wg.Wait()
			ok := 0
			for _, c := range got {
				switch c {
				case http.StatusOK:
					ok++
				case http.StatusConflict:
				default:
					t.Errorf("status %d", c)
				}
			}
			if ok == 0 || runs.Load() != 1 {
				t.Errorf("codes %v runs=%d, want one apply and a 200", got, runs.Load())
			}
		})
	}
}

// FunctionService.Test runs caller code but keeps nothing: its proto marks it
// NO_SIDE_EFFECTS, ReadOnly reads that, and keyed (the only way to a row) excludes it.
func TestFunctionTestIsNeverKeyed(t *testing.T) {
	if KeyedMethod(functionTest) {
		t.Error("FunctionService.Test is keyed")
	}
	if !KeyedMethod(functionCall) {
		t.Error("FunctionService.Call is not keyed: the check proves nothing")
	}
}

// One caller cannot fill the record: past its share it is refused with ResourceExhausted,
// and another caller (another client, or another person) still gets keys.
func TestRecordCallerShare(t *testing.T) {
	for _, kind := range tables {
		t.Run(kind, func(t *testing.T) {
			g, _ := serveWith(t, Settings{}, tableOptions(t, kind, Options{Local: []Local{echo(t, "echo")}}))
			rpc := mustRpc(t, g)
			tune(g, func(s *Idempotency) { s.MaxKeys, s.MaxKeysPerCaller = 10, 3 })
			claim := func(client, person, key string) (*idemClaim, error) {
				c, _, err := g.claim(t.Context(), g.identity(), &visit{client: client, key: key}, SurfaceREST, person, "", rpc, sayMsg(rpc, "a"))
				return c, err
			}
			for _, k := range []string{"a", "b", "c"} {
				c, err := claim("c1", "", k)
				if c == nil || err != nil {
					t.Fatalf("claim %s: %v", k, err)
				}
				c.finish(sayMsg(rpc, "echo: a"))
			}
			if c, err := claim("c1", "", "d"); c != nil || status.Code(err) != codes.ResourceExhausted || !strings.Contains(err.Error(), "max_keys_per_caller") {
				t.Fatalf("a fourth key of one client: %v %v", c, err)
			}
			if c, err := claim("c2", "", "d"); c == nil || err != nil { // another client is unaffected
				t.Errorf("another client: %v", err)
			}
			if c, err := claim("c1", "ann", "d"); c == nil || err != nil { // a person is not the client
				t.Errorf("a person on the full client: %v", err)
			}
			if c, _, err := g.claim(t.Context(), g.identity(), &visit{client: "c1", key: "a"}, SurfaceREST, "", "", rpc, sayMsg(rpc, "a")); c != nil || err != nil {
				t.Errorf("a key it already holds still replays: %v %v", c, err)
			}
		})
	}
}

// The record logs once when it passes 80 percent of max_keys, reports it in RecordStats,
// and logs again only after it fell under and passed again.
func TestRecordNearFullWarns(t *testing.T) {
	var buf strings.Builder
	var mu sync.Mutex
	w := zerolog.SyncWriter(writerFunc(func(p []byte) (int, error) { mu.Lock(); defer mu.Unlock(); return buf.Write(p) }))
	g, _ := serveWith(t, Settings{}, Options{Local: []Local{echo(t, "echo")}})
	g.rec.log = zerolog.New(w)
	rpc := mustRpc(t, g)
	tune(g, func(s *Idempotency) { s.MaxKeys, s.MaxKeysPerCaller = 10, 10 })
	warns := func() int { mu.Lock(); defer mu.Unlock(); return strings.Count(buf.String(), "over 80 percent") }
	for i := range 10 {
		c, _, err := g.claim(t.Context(), g.identity(), &visit{client: "c", key: string(rune('a' + i))}, SurfaceREST, "", "", rpc, sayMsg(rpc, "a"))
		if c == nil || err != nil {
			t.Fatalf("claim %d: %v", i, err)
		}
		c.finish(sayMsg(rpc, "echo: a"))
		if want := map[bool]int{false: 0, true: 1}[i >= 7]; warns() != want {
			t.Fatalf("after %d rows: %d warnings, want %d", i+1, warns(), want)
		}
	}
	if st, _ := g.RecordStats(t.Context()); !st.NearFull || st.MaxKeys != 10 || st.Rows != 10 {
		t.Errorf("stats: %+v", st)
	}
	tune(g, func(s *Idempotency) { s.TTL, s.KeyTTL = Keep(time.Millisecond), Keep(time.Millisecond) })
	time.Sleep(5 * time.Millisecond)
	if err := g.rec.prune(t.Context()); err != nil {
		t.Fatal(err)
	}
	if st, _ := g.RecordStats(t.Context()); st.NearFull || st.Rows != 0 {
		t.Errorf("stats after the prune: %+v", st)
	}
	tune(g, func(s *Idempotency) { s.TTL, s.KeyTTL = Keep(time.Hour), Keep(time.Hour) })
	for i := range 8 {
		c, _, _ := g.claim(t.Context(), g.identity(), &visit{client: "c", key: string(rune('A' + i))}, SurfaceREST, "", "", rpc, sayMsg(rpc, "a"))
		c.finish(sayMsg(rpc, "echo: a"))
	}
	if warns() != 2 {
		t.Errorf("warnings after crossing again: %d, want 2", warns())
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// The rows of lost calls (a deadline, an Internal) leave the record and the lost set once
// they pass key_ttl, so neither grows without bound.
func TestRecordPrunesLostRows(t *testing.T) {
	for _, kind := range tables {
		t.Run(kind, func(t *testing.T) {
			var runs atomic.Int32
			l := echoCounting(t, "echo", &runs)
			l.Timeout = 50 * time.Millisecond
			g, url := serveWith(t, Settings{}, tableOptions(t, kind, Options{Local: []Local{l}}))
			for _, k := range []string{"k1", "k2", "k3"} {
				if code, _, _ := say(t, url, k, "internal"); code < 500 {
					t.Fatalf("%s: %d", k, code)
				}
			}
			if st, _ := g.RecordStats(t.Context()); st.Rows != 3 || len(g.rec.lost) != 3 {
				t.Fatalf("rows=%d lost=%d, want 3 and 3", st.Rows, len(g.rec.lost))
			}
			if err := g.rec.prune(t.Context()); err != nil || len(g.rec.lost) != 3 { // inside key_ttl: kept
				t.Fatalf("prune inside key_ttl: %v lost=%d", err, len(g.rec.lost))
			}
			tune(g, func(s *Idempotency) { s.TTL, s.KeyTTL = Keep(time.Millisecond), Keep(time.Millisecond) })
			time.Sleep(5 * time.Millisecond)
			if err := g.rec.prune(t.Context()); err != nil {
				t.Fatal(err)
			}
			if st, _ := g.RecordStats(t.Context()); st.Rows != 0 || len(g.rec.lost) != 0 || len(g.rec.callers) != 0 {
				t.Errorf("after the prune: rows=%d lost=%d callers=%d, want 0", st.Rows, len(g.rec.lost), len(g.rec.callers))
			}
		})
	}
}

// A lost row survives a restart: a new process epoch sees it as a stale pending row, and a
// repeat is operation_outcome_unknown, never a second run.
func TestRecordLostRowSurvivesRestart(t *testing.T) {
	path := recordPath(t)
	var runs atomic.Int32
	a, url := recordGateway(t, path, 0, Options{}, &runs)
	if code, _, _ := say(t, url, "k", "internal"); code < 500 || runs.Load() != 1 {
		t.Fatalf("first call: %d runs=%d", code, runs.Load())
	}
	if len(a.rec.lost) != 1 {
		t.Fatalf("lost = %d, want 1", len(a.rec.lost))
	}
	epoch := a.rec.epoch
	a.Close()

	b, url := recordGateway(t, path, time.Nanosecond, Options{}, &runs)
	if b.rec.epoch == epoch || len(b.rec.lost) != 0 {
		t.Fatalf("the new process epoch is %q (was %q), lost %d", b.rec.epoch, epoch, len(b.rec.lost))
	}
	for range 2 {
		code, _, body := say(t, url, "k", "internal")
		if code != http.StatusBadRequest || !strings.Contains(body, ReasonOperationOutcomeUnknown) || runs.Load() != 1 {
			t.Errorf("repeat after the restart: %d %s runs=%d, want operation_outcome_unknown and one run", code, body, runs.Load())
		}
	}
}

// tune changes the record's settings under its lock: the hourly prune reads them.
func tune(g *Gateway, f func(*Idempotency)) {
	g.rec.mu.Lock()
	defer g.rec.mu.Unlock()
	f(&g.rec.set)
}

// GetInfo.keeps_request_record is true only for a table that says it is stored (record.Stored,
// the one `ahto serve` gives), false for no table and for the in-memory one.
type storedTable struct{ *record.Memory }

func (storedTable) Stored() {}

func TestKeepsRecord(t *testing.T) {
	for _, tc := range []struct {
		name string
		tbl  record.Table
		want bool
	}{{"no table", nil, false}, {"memory", record.NewMemory(), false}, {"stored", storedTable{record.NewMemory()}, true}} {
		g, _ := serveWith(t, Settings{}, Options{Records: tc.tbl})
		if got := g.KeepsRecord(); got != tc.want {
			t.Errorf("%s: KeepsRecord() = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// gatedTable is a record whose Insert waits: for gate to close, or, with gate nil, for its
// own context to end (a store that hangs). entered says a write is waiting.
type gatedTable struct {
	record.Table
	gate    chan struct{}
	entered chan struct{}
	ended   chan error // the context error of a write a bound ended
}

func (g *gatedTable) Insert(ctx context.Context, r record.Row) error {
	g.entered <- struct{}{}
	select {
	case <-g.gate:
	case <-ctx.Done():
		g.ended <- ctx.Err()
		return ctx.Err()
	}
	return g.Table.Insert(ctx, r)
}

// A record write that is slower than the call's limit does not end the call: the limit starts
// after the write, so the service runs and the call succeeds (atlas/studies, the claim fix).
func TestSlowRecordWriteDoesNotSpendCallLimit(t *testing.T) {
	var runs atomic.Int32
	l := echoCounting(t, "echo", &runs)
	l.Timeout = 50 * time.Millisecond
	tbl := &gatedTable{Table: record.NewMemory(), gate: make(chan struct{}), entered: make(chan struct{}, 1)}
	_, url := serveWith(t, Settings{}, Options{Local: []Local{l}, Records: tbl})
	type result struct {
		code int
		body string
	}
	done := make(chan result, 1)
	go func() {
		code, _, body := say(t, url, "k", "a")
		done <- result{code, body}
	}()
	<-tbl.entered             // the write is waiting
	time.Sleep(3 * l.Timeout) // longer than the call's whole limit
	if runs.Load() != 0 || len(done) != 0 {
		t.Fatal("the call went on before its key was written")
	}
	close(tbl.gate)
	if r := <-done; r.code != http.StatusOK || runs.Load() != 1 {
		t.Fatalf("call after a slow write: %d %s runs=%d, want 200 and one run", r.code, r.body, runs.Load())
	}
}

// A record write that never returns is ended by the claim's own bound, not by the caller, who
// has no deadline: the call fails, the service never runs and no goroutine is left holding it.
func TestStuckRecordWriteEndsAtItsBound(t *testing.T) {
	var runs atomic.Int32
	tbl := &gatedTable{Table: record.NewMemory(), entered: make(chan struct{}, 1), ended: make(chan error, 1)}
	g, url := serveWith(t, Settings{}, Options{Local: []Local{echoCounting(t, "echo", &runs)}, Records: tbl})
	g.claimLimit = 50 * time.Millisecond
	code, _, body := say(t, url, "k", "a")
	if code < 500 || runs.Load() != 0 {
		t.Fatalf("call over a stuck write: %d %s runs=%d, want a server error and no run", code, body, runs.Load())
	}
	if err := <-tbl.ended; !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("the write ended with %v, want its own deadline", err)
	}
}

// BenchmarkInvoke is one unary call through Gateway.Invoke, unkeyed and keyed, as a client the call
// limiter counts by address ("limited") and, on a gateway that names testers, by person ("tester"), and a method with a time of its
// own ("timed").
func BenchmarkInvoke(b *testing.B) {
	var runs atomic.Int32
	var set Settings
	set.Limits.Idempotency.MaxKeys, set.Limits.Idempotency.MaxKeysPerCaller = 1<<30, 1<<30
	set.Limits.Calls = Rate{PerSecond: 1e9, Burst: 1 << 30}
	set.Limits.Global = Rate{Off: true}
	timed := echoGated(b, "timed", &runs, nil, "timed")
	timed.Times = map[string]time.Duration{"Say": DefaultTimeout}
	g, err := New(b.Context(), set, Options{Local: []Local{echoCounting(b, "echo", &runs), timed}, Version: "test", Environment: "development", Logger: zerolog.Nop()})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(g.Close)
	var seq atomic.Int64
	for _, c := range []struct {
		name           string
		keyed          bool
		client, tester string
	}{{"unkeyed", false, "", ""}, {"keyed", true, "", ""}, {"limited", false, "203.0.113.1", ""}, {"tester", false, "203.0.113.1", "alice"}, {"timed", false, "", ""}} {
		b.Run(c.name, func(b *testing.B) {
			name := "echo.Say"
			if c.name == "timed" {
				name = "timed.Say"
			}
			rpc, ok := g.Lookup(name)
			if !ok {
				b.Fatal(name + " not found")
			}
			req := sayMsg(rpc, "a")
			b.ReportAllocs()
			for b.Loop() {
				ctx := b.Context()
				if c.keyed {
					ctx = context.WithValue(ctx, visitKey{}, &visit{key: strconv.FormatInt(seq.Add(1), 10)})
				} else if c.client != "" {
					ctx = context.WithValue(ctx, visitKey{}, &visit{client: c.client, tester: c.tester})
				}
				s, err := g.Invoke(ctx, SurfaceREST, rpc, req)
				if err != nil {
					b.Fatal(err)
				}
				if _, err := s.Recv(); err != nil {
					b.Fatal(err)
				}
				s.Close()
			}
		})
	}
}
