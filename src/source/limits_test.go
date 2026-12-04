package source

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/query"
)

// In public mode a client's SQL query runs at most lake.limits.query_time, whatever
// timeout it asks for, and at most query_running run at once; one more is refused with
// 429 after query_wait, over REST and the Arrow route. Off public mode neither bound holds
// (atlas/rfc/0032).
func TestPublicQueryBounds(t *testing.T) {
	w := searchFixture(t)
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	// A query runs in a worker, which opens the lake first: under the race detector that
	// takes a good part of a second, so query_time is two seconds.
	s.Limits.QueryTime, s.Limits.QueryRunning, s.Limits.QueryWait = 2*time.Second, 1, 0
	crawlInto(t, s, w, true)
	f := serveSettings(t, w, s)
	var repos sourcev1.ListRepositoriesResponse
	f.rest(t, "/v1/source/repositories", nil, &repos)
	repo := repos.GetRepositories()[0].GetId()
	small := &sourcev1.RunQueryRequest{Sql: "SELECT 1"}
	arrow := "/arrow/v1/" + repo + "/query?" + url.Values{"sql": {"SELECT 1"}}.Encode()

	// Off public mode a full gate does not matter.
	f.srv.queries <- struct{}{}
	if resp, _, body := f.runQuery(t, small); resp.StatusCode != http.StatusOK {
		t.Errorf("RunQuery off public mode with the gate full: %d %s", resp.StatusCode, body)
	}

	f.srv.SetPublic(true)
	defer f.srv.SetPublic(false)
	busy := func(code int, body []byte) bool {
		return code == http.StatusTooManyRequests && strings.Contains(string(body), "too many queries are running")
	}
	if resp, _, body := f.runQuery(t, small); !busy(resp.StatusCode, body) {
		t.Errorf("RunQuery in public mode with the gate full: %d %s", resp.StatusCode, body)
	}
	if duckdb.ArrowBuilt {
		if resp, body := f.get(t, arrow); !busy(resp.StatusCode, body) {
			t.Errorf("Arrow query in public mode with the gate full: %d %s", resp.StatusCode, body)
		}
	}
	<-f.srv.queries
	if resp, _, body := f.runQuery(t, small); resp.StatusCode != http.StatusOK {
		t.Errorf("RunQuery in public mode with a free place: %d %s", resp.StatusCode, body)
	}
	if duckdb.ArrowBuilt {
		if resp, body := f.get(t, arrow); resp.StatusCode != http.StatusOK {
			t.Errorf("Arrow query in public mode with a free place: %d %s", resp.StatusCode, body)
		}
	}

	// A minute asked for is cut to query_time, and the place is given back.
	slow := &sourcev1.RunQueryRequest{Sql: "SELECT sum(a.range * b.range) FROM range(100000000) a, range(1000000) b", Timeout: durationpb.New(time.Minute)}
	start := time.Now()
	if resp, _, body := f.runQuery(t, slow); resp.StatusCode != http.StatusGatewayTimeout {
		t.Errorf("slow RunQuery in public mode: %d %s", resp.StatusCode, body)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("slow RunQuery in public mode took %s, want about query_time", took)
	}
	if n := len(f.srv.queries); n != 0 {
		t.Errorf("%d places still taken after the queries ended", n)
	}
}

// A query waits up to query_wait for a place, and takes one given back in that time.
func TestTakePlaceWaits(t *testing.T) {
	srv := &Server{queries: make(chan struct{}, 1)}
	srv.queries <- struct{}{}
	if err := srv.takePlace(t.Context(), srv.queries, 50*time.Millisecond); status.Code(err) != codes.ResourceExhausted {
		t.Errorf("takePlace on a full gate = %v", err)
	}
	go func() { time.Sleep(50 * time.Millisecond); <-srv.queries }()
	if err := srv.takePlace(t.Context(), srv.queries, 5*time.Second); err != nil {
		t.Errorf("takePlace with a place given back = %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := srv.takePlace(ctx, srv.queries, time.Second); status.Code(err) != codes.Canceled {
		t.Errorf("takePlace for a gone client = %v", err)
	}
}

// PublicStatusOf keeps the codes of StatusOf and gives an unexpected error a fixed
// message, so a lake path in the engine's text never reaches a client (#811); StatusOf
// keeps the text for the gateway.
func TestPublicStatusOf(t *testing.T) {
	boom := errors.New("read /srv/lake/tables/x.parquet: boom")
	if got := StatusOf(boom); status.Code(got) != codes.Internal || !strings.Contains(got.Error(), "/srv/lake") {
		t.Fatalf("StatusOf = %v", got)
	}
	got := PublicStatusOf(boom)
	if status.Code(got) != codes.Internal || strings.Contains(got.Error(), "/srv") {
		t.Fatalf("PublicStatusOf = %v", got)
	}
	if got := PublicStatusOf(query.ErrInvalid); status.Code(got) != codes.InvalidArgument {
		t.Fatalf("invalid = %v", got)
	}
	if PublicStatusOf(nil) != nil {
		t.Fatal("nil")
	}
}
